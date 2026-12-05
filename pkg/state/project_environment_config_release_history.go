package state

import (
	"context"
	"time"
)

// ProjectEnvironmentConfigReleaseHistoryReader reads immutable publications
// for a specific environment. Version zero denotes the initial empty config.
type ProjectEnvironmentConfigReleaseHistoryReader interface {
	ProjectEnvironmentConfigAt(ctx context.Context, env ProjectEnvironment, at time.Time) (ProjectEnvironmentConfig, error)
	ProjectEnvironmentConfigReleaseVersions(ctx context.Context, env ProjectEnvironment, after, through int64, limit int) ([]ProjectEnvironmentConfig, error)
}

func (m *MemStore) ProjectEnvironmentConfigAt(_ context.Context, env ProjectEnvironment, at time.Time) (ProjectEnvironmentConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.projectEnvironmentBySlugLocked(env.ProjectID, env.Slug)
	if err != nil || current.ID != env.ID || current.AccountID != env.AccountID || at.Before(current.CreatedAt) {
		return ProjectEnvironmentConfig{}, ErrNotFound
	}
	versions := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(env.ProjectID, env.Slug)]
	for i := len(versions) - 1; i >= 0; i-- {
		if !versions[i].CreatedAt.After(at) {
			return cloneProjectEnvironmentConfig(versions[i]), nil
		}
	}
	return ProjectEnvironmentConfig{}, nil
}

func (m *MemStore) ProjectEnvironmentConfigReleaseVersions(_ context.Context, env ProjectEnvironment, after, through int64, limit int) ([]ProjectEnvironmentConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.projectEnvironmentBySlugLocked(env.ProjectID, env.Slug)
	if err != nil || current.ID != env.ID || current.AccountID != env.AccountID {
		return nil, ErrNotFound
	}
	versions := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(env.ProjectID, env.Slug)]
	var out []ProjectEnvironmentConfig
	for i := len(versions) - 1; i >= 0 && len(out) < limit; i-- {
		if versions[i].Version <= after {
			break
		}
		if versions[i].Version <= through {
			out = append(out, cloneProjectEnvironmentConfig(versions[i]))
		}
	}
	return out, nil
}

const projectEnvironmentConfigAtSQL = `
SELECT coalesce(c.version, 0), coalesce(c.config_json, '{}'::jsonb), c.created_at
FROM project_environments e
LEFT JOIN LATERAL (
	SELECT v.version, v.config_json, v.created_at
	FROM project_environment_config_versions v
	WHERE v.account_id = e.account_id AND v.project_id = e.project_id AND v.environment_slug = e.slug
	  AND v.created_at <= $5
	ORDER BY v.version DESC LIMIT 1
) c ON true
WHERE e.account_id = $1 AND e.project_id = $2 AND e.slug = $3 AND e.id = $4 AND e.created_at <= $5`

const projectEnvironmentConfigReleaseVersionsSQL = `
SELECT v.version, v.config_json, v.created_at
FROM project_environment_config_versions v
JOIN project_environments e ON e.account_id = v.account_id AND e.project_id = v.project_id AND e.slug = v.environment_slug
WHERE e.account_id = $1 AND e.project_id = $2 AND e.slug = $3 AND e.id = $4
  AND v.version > $5 AND v.version <= $6
ORDER BY v.version DESC LIMIT $7`

func (s *PgStore) ProjectEnvironmentConfigAt(ctx context.Context, env ProjectEnvironment, at time.Time) (ProjectEnvironmentConfig, error) {
	var config ProjectEnvironmentConfig
	var createdAt *time.Time
	err := s.pool.QueryRow(ctx, projectEnvironmentConfigAtSQL, env.AccountID, env.ProjectID, env.Slug, env.ID, at).
		Scan(&config.Version, &config.Values, &createdAt)
	if createdAt != nil {
		config.CreatedAt = *createdAt
	}
	return config, mapErr(err)
}

func (s *PgStore) ProjectEnvironmentConfigReleaseVersions(ctx context.Context, env ProjectEnvironment, after, through int64, limit int) ([]ProjectEnvironmentConfig, error) {
	rows, err := s.pool.Query(ctx, projectEnvironmentConfigReleaseVersionsSQL, env.AccountID, env.ProjectID, env.Slug, env.ID, after, through, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProjectEnvironmentConfig
	for rows.Next() {
		var config ProjectEnvironmentConfig
		if err := rows.Scan(&config.Version, &config.Values, &config.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, config)
	}
	return out, rows.Err()
}
