package state

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// DeploymentTrafficChangeFilter narrows a list of deploys. Zero values match
// everything; Until is exclusive.
type DeploymentTrafficChangeFilter struct {
	ID, App, DeploymentID string
	Since, Until          time.Time
	Limit                 int
}

// DeploymentTrafficChangeStore reads when each app's traffic moved from one
// deployment to another (ADR-20261225220000), newest first.
type DeploymentTrafficChangeStore interface {
	ListDeploymentTrafficChanges(ctx context.Context, accountID, projectID, environment string, filter DeploymentTrafficChangeFilter) ([]api.DeploymentTrafficChange, error)
}

func (s *PgStore) ListDeploymentTrafficChanges(ctx context.Context, accountID, projectID, environment string, filter DeploymentTrafficChangeFilter) ([]api.DeploymentTrafficChange, error) {
	if (filter.ID != "" && !mustPgUUID(filter.ID).Valid) || (filter.DeploymentID != "" && !mustPgUUID(filter.DeploymentID).Valid) || filter.Limit < 1 {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListDeploymentTrafficChanges(ctx, s.pool, sqlc.ListDeploymentTrafficChangesParams{
		AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), Environment: environment,
		ID: mustPgUUID(filter.ID), App: filter.App, DeploymentID: mustPgUUID(filter.DeploymentID),
		Since:    pgtype.Timestamptz{Time: filter.Since, Valid: !filter.Since.IsZero()},
		Until:    pgtype.Timestamptz{Time: filter.Until, Valid: !filter.Until.IsZero()},
		RowLimit: int32(filter.Limit), //nolint:gosec // bounded by the callers' API limits
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]api.DeploymentTrafficChange, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.DeploymentTrafficChange{
			ID: row.ID, App: row.App, DeploymentID: row.DeploymentID, Revision: int(row.Revision),
			PreviousDeploymentID: row.PreviousDeploymentID, PreviousRevision: int(row.PreviousRevision),
			RolloutStartedAt: timestamptzToTimePtr(row.RolloutStartedAt), StartedAt: row.StartedAt.Time.UTC(),
			EndedAt: timestamptzToTimePtr(row.EndedAt),
		})
	}
	return out, nil
}

type memDeploymentTrafficChange struct {
	accountID, projectID, environment string
	change                            api.DeploymentTrafficChange
}

// RecordDeploymentTrafficChange adds a deploy that Postgres would derive from
// its rollout triggers, which MemStore does not have.
func (m *MemStore) RecordDeploymentTrafficChange(accountID, projectID, environment string, change api.DeploymentTrafficChange) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.deploymentTrafficChanges = append(m.deploymentTrafficChanges, memDeploymentTrafficChange{accountID, projectID, environment, change})
}

func (m *MemStore) ListDeploymentTrafficChanges(_ context.Context, accountID, projectID, environment string, filter DeploymentTrafficChangeFilter) ([]api.DeploymentTrafficChange, error) {
	if filter.Limit < 1 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []api.DeploymentTrafficChange{}
	for _, row := range m.deploymentTrafficChanges {
		c := row.change
		if row.accountID != accountID || row.projectID != projectID || row.environment != environment ||
			(filter.ID != "" && c.ID != filter.ID) || (filter.App != "" && c.App != filter.App) ||
			(filter.DeploymentID != "" && c.DeploymentID != filter.DeploymentID) ||
			c.StartedAt.Before(filter.Since) || (!filter.Until.IsZero() && !c.StartedAt.Before(filter.Until)) {
			continue
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b api.DeploymentTrafficChange) int {
		if order := b.StartedAt.Compare(a.StartedAt); order != 0 {
			return order
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out[:min(len(out), filter.Limit)], nil
}
