package state

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Stage stored workflows (ADR-20261104120000 amendment 2026-11-22): a
// workflow belongs to production (EnvironmentID "") or to one stage of its
// app's project. Production's readers (ListStoredWorkflows, the runnable
// definitions, schedules, events and webhooks) never see a stage's; a stage's
// workflow is reached only through its own environment and stays disabled
// until a later release runs it on the stage's deployment. Since the
// contract release (amendment 2026-11-29) a workflow is identified by app,
// name and environment: a stage may reuse a production name once
// StoredWorkflowMutation.ReuseName allows it.

// storedWorkflowMemKey is a workflow's MemStore key: production keeps
// app/name, so its production-only side paths are unchanged; a stage's adds
// the environment.
func storedWorkflowMemKey(appID, environmentID, name string) string {
	if environmentID == "" {
		return appID + "/" + name
	}
	return appID + "/" + name + "\x00" + environmentID
}

func (m *MemStore) storedWorkflowStageRecordsLocked(appID, environmentID string) []StoredWorkflow {
	records := make([]StoredWorkflow, 0)
	for _, record := range m.storedWorkflows {
		if record.AppID == appID && record.EnvironmentID == environmentID {
			records = append(records, copyStoredWorkflow(record))
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Name < records[j].Name })
	return records
}

// storedWorkflowEnvironmentValidLocked mirrors the PG guard trigger: a stage
// is one of the app's project environments.
func (m *MemStore) storedWorkflowEnvironmentValidLocked(app App, environmentID string) bool {
	if environmentID == "" {
		return true
	}
	env, ok := m.projectEnvironments[environmentID]
	return ok && app.ProjectID != "" && env.ProjectID == app.ProjectID && env.AccountID == app.AccountID
}

func (m *MemStore) ListStageStoredWorkflows(_ context.Context, appID, environmentID string) ([]StoredWorkflow, error) {
	if environmentID == "" {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.storedWorkflowStageRecordsLocked(appID, environmentID), nil
}

func (m *MemStore) StoredWorkflowEnvironments(_ context.Context, appID, name string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.storedWorkflowEnvironmentsLocked(appID, name), nil
}

func (m *MemStore) storedWorkflowEnvironmentsLocked(appID, name string) []string {
	var held []string
	for _, record := range m.storedWorkflows {
		if record.AppID == appID && record.Name == name {
			held = append(held, record.EnvironmentID)
		}
	}
	sort.Strings(held)
	return held
}

func (s *PgStore) ListStageStoredWorkflows(ctx context.Context, appID, environmentID string) ([]StoredWorkflow, error) {
	if environmentID == "" {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListStageStoredWorkflows(ctx, s.pool, sqlc.ListStageStoredWorkflowsParams{AppID: mustPgUUID(appID), EnvironmentID: mustPgUUID(environmentID)})
	if err != nil {
		return nil, err
	}
	records := make([]StoredWorkflow, 0, len(rows))
	for _, row := range rows {
		records = append(records, storedWorkflowFromSQL(row))
	}
	return records, nil
}

func (s *PgStore) StoredWorkflowEnvironments(ctx context.Context, appID, name string) ([]string, error) {
	return storedWorkflowEnvironmentsTx(ctx, s.pool, sqlc.New(), appID, name)
}

func storedWorkflowEnvironmentsTx(ctx context.Context, db sqlc.DBTX, q *sqlc.Queries, appID, name string) ([]string, error) {
	ids, err := q.StoredWorkflowEnvironmentsByName(ctx, db, sqlc.StoredWorkflowEnvironmentsByNameParams{AppID: mustPgUUID(appID), Name: name})
	if err != nil {
		return nil, fmt.Errorf("state: environments of stored workflow %q: %w", name, err)
	}
	held := make([]string, 0, len(ids))
	for _, id := range ids {
		held = append(held, pgUUIDStringOrEmpty(id))
	}
	sort.Strings(held)
	return held, nil
}

// storedWorkflowEnvironmentConflict refuses creating a workflow under a name
// another environment of the app holds, unless the caller may reuse names
// (stage_workflow_name_reuse_enabled). A workflow the addressed environment
// already holds is never a conflict.
func storedWorkflowEnvironmentConflict(held []string, mutation StoredWorkflowMutation) error {
	if len(held) == 0 || slices.Contains(held, mutation.EnvironmentID) || mutation.ReuseName {
		return nil
	}
	return ErrStoredWorkflowNameInOtherEnvironment
}
