// adr: 20261128195037
package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectEnvironmentConfigVersionLister lists an environment's configuration
// versions, newest first, at most limit of them (ADR-20261128195037 §1.6).
// A missing project or environment is ErrNotFound; an environment without
// configuration lists none.
type ProjectEnvironmentConfigVersionLister interface {
	ListProjectEnvironmentConfigVersions(ctx context.Context, accountID, projectID, environmentSlug string, limit int) ([]ProjectEnvironmentConfig, error)
}

func (m *MemStore) ListProjectEnvironmentConfigVersions(_ context.Context, accountID, projectID, environmentSlug string, limit int) ([]ProjectEnvironmentConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	project, ok := m.projects[projectID]
	if !ok || project.AccountID != accountID {
		return nil, ErrNotFound
	}
	if _, err := m.projectEnvironmentBySlugLocked(projectID, environmentSlug); err != nil {
		return nil, err
	}
	versions := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(projectID, environmentSlug)]
	out := make([]ProjectEnvironmentConfig, 0, min(limit, len(versions)))
	for i := len(versions) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, cloneProjectEnvironmentConfig(versions[i]))
	}
	return out, nil
}

func (s *PgStore) ListProjectEnvironmentConfigVersions(ctx context.Context, accountID, projectID, environmentSlug string, limit int) ([]ProjectEnvironmentConfig, error) {
	q := new(sqlc.Queries)
	if _, err := q.ProjectEnvironmentConfigVersionsTarget(ctx, s.pool, sqlc.ProjectEnvironmentConfigVersionsTargetParams{
		AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), EnvironmentSlug: environmentSlug}); err != nil {
		return nil, mapErr(err)
	}
	rows, err := q.ListProjectEnvironmentConfigVersions(ctx, s.pool, sqlc.ListProjectEnvironmentConfigVersionsParams{
		ProjectID: mustPgUUID(projectID), EnvironmentSlug: environmentSlug, RowLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list environment config versions: %w", mapErr(err))
	}
	out := make([]ProjectEnvironmentConfig, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProjectEnvironmentConfig{ID: uuidString(row.ID), AccountID: uuidString(row.AccountID), ProjectID: uuidString(row.ProjectID),
			EnvironmentSlug: row.EnvironmentSlug, Version: row.Version, ConfigHash: row.ConfigHash, Values: row.ConfigJson,
			CreatedAt: timestamptzToTime(row.CreatedAt)})
	}
	return out, nil
}
