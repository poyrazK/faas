package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FeatureFlagReleaseHistoryReader reads immutable publications within one
// environment. Version zero represents an environment before its first publication.
type FeatureFlagReleaseHistoryReader interface {
	FeatureFlagVersionAt(context.Context, FeatureFlagScope, time.Time) (FeatureFlagVersion, error)
	FeatureFlagReleaseVersions(ctx context.Context, scope FeatureFlagScope, after, through int64, limit int) ([]FeatureFlagVersion, error)
}

func (m *MemStore) FeatureFlagVersionAt(_ context.Context, scope FeatureFlagScope, at time.Time) (FeatureFlagVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.featureFlagScopeLocked(scope) {
		return FeatureFlagVersion{}, ErrNotFound
	}
	rows := m.featureFlagVersions[scope.EnvironmentID]
	for i := len(rows) - 1; i >= 0; i-- {
		if !rows[i].CreatedAt.After(at) {
			return cloneFeatureFlags(rows[i]), nil
		}
	}
	return emptyFeatureFlags(scope), nil
}

func (m *MemStore) FeatureFlagReleaseVersions(_ context.Context, scope FeatureFlagScope, after, through int64, limit int) ([]FeatureFlagVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.featureFlagScopeLocked(scope) {
		return nil, ErrNotFound
	}
	var versions []FeatureFlagVersion
	rows := m.featureFlagVersions[scope.EnvironmentID]
	for i := len(rows) - 1; i >= 0 && len(versions) < limit; i-- {
		if rows[i].Version <= after {
			break
		}
		if rows[i].Version <= through {
			versions = append(versions, cloneFeatureFlags(rows[i]))
		}
	}
	return versions, nil
}

const featureFlagVersionAtSQL = `
SELECT e.id, coalesce(v.version, 0), coalesce(v.config, '{}'::jsonb), coalesce(v.actor, ''), v.restored_from, v.created_at
FROM project_environments e
LEFT JOIN LATERAL (
	SELECT version, config, actor, restored_from, created_at
	FROM feature_flag_versions
	WHERE account_id = e.account_id AND project_id = e.project_id AND environment_id = e.id AND created_at <= $4
	ORDER BY version DESC LIMIT 1
) v ON true
WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3`

const featureFlagReleaseVersionsSQL = `
SELECT v.environment_id, v.version, v.config, v.actor, v.restored_from, v.created_at
FROM feature_flag_versions v
WHERE v.account_id = $1 AND v.project_id = $2 AND v.environment_id = $3 AND v.version > $4 AND v.version <= $5
ORDER BY v.version DESC LIMIT $6`

func (s *PgStore) FeatureFlagVersionAt(ctx context.Context, scope FeatureFlagScope, at time.Time) (FeatureFlagVersion, error) {
	p, err := flagPGScope(scope)
	if err != nil {
		return FeatureFlagVersion{}, err
	}
	version, err := scanFeatureFlagReleaseVersion(s.pool.QueryRow(ctx, featureFlagVersionAtSQL, p.AccountID, p.ProjectID, p.EnvironmentID, at))
	return version, mapErr(err)
}

func (s *PgStore) FeatureFlagReleaseVersions(ctx context.Context, scope FeatureFlagScope, after, through int64, limit int) ([]FeatureFlagVersion, error) {
	p, err := flagPGScope(scope)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, featureFlagReleaseVersionsSQL, p.AccountID, p.ProjectID, p.EnvironmentID, after, through, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var versions []FeatureFlagVersion
	for rows.Next() {
		version, err := scanFeatureFlagReleaseVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}

func scanFeatureFlagReleaseVersion(row pgx.Row) (FeatureFlagVersion, error) {
	var v sqlc.FeatureFlagVersion
	if err := row.Scan(&v.EnvironmentID, &v.Version, &v.Config, &v.Actor, &v.RestoredFrom, &v.CreatedAt); err != nil {
		return FeatureFlagVersion{}, err
	}
	return flagPGRow(v)
}
