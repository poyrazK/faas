package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/db"
)

type environmentDeleteRetiresKey struct{}

// WithEnvironmentDeleteRetiresDeployments makes a project environment delete
// end the environment's deployments first, as a branch delete does
// (ADR-20261031193635): in-flight rows are cancelled and live rows
// superseded, inside the delete, so a refusal leaves them serving. Without
// it a delete refuses while the environment has a live deployment. Prod hunt
// r89: `environment delete staging` refused while `app delete` of the same
// service removed it, so the caller confirms (--yes) and the delete tears
// the environment down.
func WithEnvironmentDeleteRetiresDeployments(ctx context.Context) context.Context {
	return context.WithValue(ctx, environmentDeleteRetiresKey{}, true)
}

func environmentDeleteRetiresDeployments(ctx context.Context) bool {
	retire, _ := ctx.Value(environmentDeleteRetiresKey{}).(bool)
	return retire
}

// retireProjectEnvironmentDeploymentsTx ends every deployment of the
// project's apps in the environment's scope. Each retired row notifies
// deployment_changed on commit, as a promote's supersede does, so schedd
// drains its instances at once instead of leaving them to the reaper (prod
// 2026-12-02: instances of deleted branches stayed running).
func retireProjectEnvironmentDeploymentsTx(ctx context.Context, tx pgx.Tx, accountID, projectID, slug, principal string) error {
	if _, err := tx.Exec(ctx, `
		with retired as (
			update deployments d
			   set status = 'cancelled', cancelled_at = clock_timestamp(),
			       cancelled_by_principal = $4, cancel_reason = 'system'
			  from apps a
			 where d.app_id = a.id and a.account_id = $1 and a.project_id = $2 and d.scope = $3
			   and d.status in ('pending', 'building', 'imaging', 'snapshotting')
			returning d.app_id, d.id, d.status
		)
		select pg_notify($5, jsonb_build_object('app_id', app_id, 'deployment_id', id, 'status', status)::text)
		  from retired
	`, accountID, projectID, slug, principal, db.NotifyDeploymentChanged); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		with retired as (
			update deployments d
			   set status = 'superseded', traffic_percent = 0
			  from apps a
			 where d.app_id = a.id and a.account_id = $1 and a.project_id = $2 and d.scope = $3
			   and d.status = 'live'
			returning d.app_id, d.id, d.status
		)
		select pg_notify($4, jsonb_build_object('app_id', app_id, 'deployment_id', id, 'status', status)::text)
		  from retired
	`, accountID, projectID, slug, db.NotifyDeploymentChanged); err != nil {
		return mapErr(err)
	}
	return nil
}

// retireProjectEnvironmentDeploymentsLocked is the in-memory counterpart.
func (m *MemStore) retireProjectEnvironmentDeploymentsLocked(projectID, slug string) {
	now := time.Now().UTC()
	for id, d := range m.deployments {
		app, ok := m.apps[d.AppID]
		if !ok || app.ProjectID != projectID || normalizedDeploymentScope(d.Scope) != slug {
			continue
		}
		switch d.Status {
		case DeployPending, DeployBuilding, DeployImaging, DeploySnapshotting:
			d.Status = DeployCancelled
			d.CancelledAt = &now
		case DeployLive:
			d.Status, d.TrafficPercent = DeploySuperseded, 0
		default:
			continue
		}
		m.putDeploymentLocked(id, d)
	}
}
