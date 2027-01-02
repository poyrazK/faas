package state

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReleaseCauseIssue is an error a release raised and the one before it did
// not (ADR-20270101150000). Event holds the newest occurrence's frames,
// causes and route only.
type ReleaseCauseIssue struct {
	ID, Title string
	Events    int64
	Event     api.IssueEvent
}

// ReleaseCauseStore reads a release's new errors. Only Postgres holds issues.
type ReleaseCauseStore interface {
	ReleaseCauseIssues(ctx context.Context, appID, deploymentID, baselineID string, limit int) ([]ReleaseCauseIssue, error)
}

var _ ReleaseCauseStore = (*PgStore)(nil)

// ReleaseCauseIssues implements ReleaseCauseStore.
func (s *PgStore) ReleaseCauseIssues(ctx context.Context, appID, deploymentID, baselineID string, limit int) ([]ReleaseCauseIssue, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	deployment, err := parsePgUUID(deploymentID)
	if err != nil {
		return nil, ErrNotFound
	}
	baseline, err := parsePgUUID(baselineID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := sqlc.New().ReleaseCauseIssues(ctx, s.pool, sqlc.ReleaseCauseIssuesParams{AppID: app, DeploymentID: deployment,
		BaselineID: baseline, RowLimit: int32(min(max(limit, 1), 100))}) //nolint:gosec // bounded here
	if err != nil {
		return nil, fmt.Errorf("state: read a release's new errors: %w", mapErr(err))
	}
	out := make([]ReleaseCauseIssue, 0, len(rows))
	for _, row := range rows {
		issue := ReleaseCauseIssue{ID: operationUUIDString(row.ID), Title: row.Title, Events: row.EventCount}
		if err := json.Unmarshal(row.Evidence, &issue.Event); err != nil {
			return nil, fmt.Errorf("state: read an error's stack: %w", err)
		}
		out = append(out, issue)
	}
	return out, nil
}
