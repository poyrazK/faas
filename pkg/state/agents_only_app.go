package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentsOnlyAppStore turns an app into one that only releases hosted agents,
// or back (ADR-20261223120000 §9). ErrConflict: the app already has a release
// of the other kind, or asks for another execution mode.
type AgentsOnlyAppStore interface {
	SettleAgentsOnlyApp(ctx context.Context, appID string, agentsOnly bool) (App, error)
}

var (
	_ AgentsOnlyAppStore = (*PgStore)(nil)
	_ AgentsOnlyAppStore = (*MemStore)(nil)
)

func (s *PgStore) SettleAgentsOnlyApp(ctx context.Context, appID string, agentsOnly bool) (App, error) {
	_, err := sqlc.New().SettleAgentsOnlyApp(ctx, s.pool, sqlc.SettleAgentsOnlyAppParams{AgentsOnly: agentsOnly, AppID: mustPgUUID(appID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return App{}, ErrConflict
	}
	if err != nil {
		return App{}, fmt.Errorf("state: settle agents-only app: %w", mapErr(err))
	}
	return s.AppByID(ctx, appID)
}

func (m *MemStore) SettleAgentsOnlyApp(_ context.Context, appID string, agentsOnly bool) (App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.apps[appID]
	if !ok || app.Status == AppDeleted {
		return App{}, ErrConflict
	}
	from, to, class, mode := AppTypeAgents, AppTypeApp, WorkloadClassHTTP, ""
	if agentsOnly {
		from, to, class, mode = AppTypeApp, AppTypeAgents, WorkloadClassJob, api.ExecutionModeJob
		if mode := app.Manifest.ExecutionMode; mode != "" && mode != api.ExecutionModeRequest || app.WorkloadClass != "" && app.WorkloadClass != WorkloadClassHTTP {
			return App{}, ErrConflict
		}
	}
	if app.Type != from && (from != AppTypeApp || app.Type != "") {
		return App{}, ErrConflict
	}
	for _, d := range m.deployments {
		if d.AppID == appID && d.Status != DeployFailed && d.Status != DeployCancelled {
			return App{}, ErrConflict
		}
	}
	app.Type, app.WorkloadClass, app.Manifest.ExecutionMode = to, class, mode
	m.apps[appID] = app
	return app, nil
}
