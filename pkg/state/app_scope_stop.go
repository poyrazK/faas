// adr: 20261219113705 — adopt standalone apps into projects, amendment 1
// (stop serving a non-production scope).
package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/db"
)

// AppScopeStopper ends a standalone app's deployments in one non-production
// scope (ADR-20261219113705 amendment 1). It is optional on the large Store
// interface.
type AppScopeStopper interface {
	StopAppScope(ctx context.Context, stop AppScopeStop) (StoppedAppScope, error)
}

// AppScopeStop names the app and the scope whose deployments end. AccountID
// and OrgID are the caller's resolved owner. Principal is recorded on the
// cancelled rows.
type AppScopeStop struct {
	AccountID string
	OrgID     string
	AppID     string
	Scope     string
	Principal string
}

// StoppedAppScope counts the rows a stop ended: in-flight deployments
// cancelled and live deployments superseded. Both are zero when nothing in
// the scope was serving or building.
type StoppedAppScope struct {
	Cancelled  int
	Superseded int
}

var (
	// ErrAppScopeProduction: production ("", default, production) is the
	// app's own lane; it is replaced by a deploy or the app is deleted.
	ErrAppScopeProduction = errors.New("the production scope cannot be stopped")
	// ErrAppScopeInProject: a project app's scopes are the project's
	// environments, which `environment delete` ends.
	ErrAppScopeInProject = errors.New("the app is in a project; its scopes are project environments")
)

// StopAppScope ends the scope's deployments the way a project environment
// delete does (retireProjectEnvironmentDeploymentsTx): in-flight rows are
// cancelled, live rows superseded, and each one notifies deployment_changed
// on commit so schedd drains its instances and the gateways drop the route.
// The scope's settings (variables, secrets, crons, policies) stay, so a
// later deploy to it serves again.
func (s *PgStore) StopAppScope(ctx context.Context, stop AppScopeStop) (StoppedAppScope, error) {
	if IsProductionScope(stop.Scope) {
		return StoppedAppScope{}, ErrAppScopeProduction
	}
	return retryTrafficSerialization(ctx, func() (StoppedAppScope, error) {
		// The traffic-mutation transaction a project environment delete opens:
		// the deployment traffic guards read its policy snapshot.
		tx, err := s.beginAccountAppTrafficMutation(ctx, stop.AccountID, "")
		if err != nil {
			return StoppedAppScope{}, fmt.Errorf("state: begin app scope stop: %w", err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		var projectID string
		err = tx.QueryRow(ctx, `select coalesce(project_id::text, '') from apps
			where id = $1 and account_id = $2 and org_id is not distinct from $3::uuid and status <> 'deleted'
			for update`, stop.AppID, stop.AccountID, nullString(stop.OrgID)).Scan(&projectID)
		if err != nil {
			return StoppedAppScope{}, fmt.Errorf("state: lock app for scope stop: %w", mapErr(err))
		}
		if projectID != "" {
			return StoppedAppScope{}, ErrAppScopeInProject
		}
		stopped, err := stopAppScopeDeploymentsTx(ctx, tx, stop.AppID, stop.Scope, stop.Principal)
		if err != nil {
			return StoppedAppScope{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return StoppedAppScope{}, fmt.Errorf("state: commit app scope stop: %w", err)
		}
		return stopped, nil
	})
}

// stopAppScopeDeploymentsTx is retireProjectEnvironmentDeploymentsTx for one
// app's scope. The caller holds the app row lock.
func stopAppScopeDeploymentsTx(ctx context.Context, tx pgx.Tx, appID, scope, principal string) (StoppedAppScope, error) {
	cancelled, err := tx.Exec(ctx, `
		with retired as (
			update deployments
			   set status = 'cancelled', cancelled_at = clock_timestamp(),
			       cancelled_by_principal = $3, cancel_reason = 'user'
			 where app_id = $1 and scope = $2
			   and status in ('pending', 'building', 'imaging', 'snapshotting')
			returning app_id, id, status
		)
		select pg_notify($4, jsonb_build_object('app_id', app_id, 'deployment_id', id, 'status', status)::text)
		  from retired
	`, appID, scope, principal, db.NotifyDeploymentChanged)
	if err != nil {
		return StoppedAppScope{}, fmt.Errorf("state: cancel scope deployments: %w", mapErr(err))
	}
	superseded, err := tx.Exec(ctx, `
		with retired as (
			update deployments
			   set status = 'superseded', traffic_percent = 0
			 where app_id = $1 and scope = $2 and status = 'live'
			returning app_id, id, status
		)
		select pg_notify($3, jsonb_build_object('app_id', app_id, 'deployment_id', id, 'status', status)::text)
		  from retired
	`, appID, scope, db.NotifyDeploymentChanged)
	if err != nil {
		return StoppedAppScope{}, fmt.Errorf("state: supersede scope deployments: %w", mapErr(err))
	}
	return StoppedAppScope{Cancelled: int(cancelled.RowsAffected()), Superseded: int(superseded.RowsAffected())}, nil
}

// StopAppScope is the in-memory twin of PgStore.StopAppScope.
func (m *MemStore) StopAppScope(_ context.Context, stop AppScopeStop) (StoppedAppScope, error) {
	if IsProductionScope(stop.Scope) {
		return StoppedAppScope{}, ErrAppScopeProduction
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.apps[stop.AppID]
	if !ok || app.AccountID != stop.AccountID || app.OrgID != stop.OrgID || app.Status == AppDeleted {
		return StoppedAppScope{}, ErrNotFound
	}
	if app.ProjectID != "" {
		return StoppedAppScope{}, ErrAppScopeInProject
	}
	return m.stopAppScopeLocked(stop.AppID, stop.Scope), nil
}

func (m *MemStore) stopAppScopeLocked(appID, scope string) StoppedAppScope {
	var stopped StoppedAppScope
	for id, d := range m.deployments {
		if d.AppID != appID || d.Scope != scope {
			continue
		}
		switch {
		case d.Status.IsCancelEligible():
			d.Status, d.TrafficPercent = DeployCancelled, 0
			stopped.Cancelled++
		case d.Status == DeployLive:
			d.Status, d.TrafficPercent = DeploySuperseded, 0
			stopped.Superseded++
		default:
			continue
		}
		m.deployments[id] = d
	}
	return stopped
}
