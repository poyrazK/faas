package state

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"
)

// ProjectReleasePublicationRange scans publications by recorded time, using
// version as the tie-breaker. BeforeAt and BeforeVersion are an exclusive pair.
type ProjectReleasePublicationRange struct {
	After, Through, BeforeAt time.Time
	BeforeVersion            int64
	Limit                    int
}

// ProjectReleasePublication carries one publication and its exact predecessor
// for redacted comparison. An absent previous document indicates a history gap.
type ProjectReleasePublication struct {
	Version, RestoredFrom  int64
	RecordedAt, PreviousAt time.Time
	Document, Previous     json.RawMessage
}

type ProjectReleasePublicationReader interface {
	ListProjectReleaseFlagPublications(context.Context, ProjectEnvironment, ProjectReleasePublicationRange) ([]ProjectReleasePublication, error)
	ListProjectReleaseConfigPublications(context.Context, ProjectEnvironment, ProjectReleasePublicationRange) ([]ProjectReleasePublication, error)
}

func (r ProjectReleasePublicationRange) includes(at time.Time, version int64) bool {
	return at.After(r.After) && !at.After(r.Through) &&
		(r.BeforeAt.IsZero() || at.Before(r.BeforeAt) || at.Equal(r.BeforeAt) && version < r.BeforeVersion)
}

func (m *MemStore) ListProjectReleaseFlagPublications(_ context.Context, env ProjectEnvironment, r ProjectReleasePublicationRange) ([]ProjectReleasePublication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scope := FeatureFlagScope{AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID}
	if !m.featureFlagScopeLocked(scope) {
		return nil, ErrNotFound
	}
	rows := m.featureFlagVersions[env.ID]
	var indices []int
	for i, row := range rows {
		if r.includes(row.CreatedAt, row.Version) {
			indices = append(indices, i)
		}
	}
	slices.SortFunc(indices, func(i, j int) int {
		return cmp.Or(rows[j].CreatedAt.Compare(rows[i].CreatedAt), cmp.Compare(rows[j].Version, rows[i].Version))
	})
	limit := min(len(indices), r.Limit)
	out := make([]ProjectReleasePublication, 0, limit)
	for _, i := range indices[:limit] {
		row := rows[i]
		document, err := json.Marshal(row.Config)
		if err != nil {
			return nil, err
		}
		p := ProjectReleasePublication{Version: row.Version, RestoredFrom: row.RestoredFrom, RecordedAt: row.CreatedAt, Document: document}
		if row.Version == 1 {
			p.Previous = json.RawMessage(`{}`)
		} else if i > 0 && rows[i-1].Version == row.Version-1 {
			p.PreviousAt = rows[i-1].CreatedAt
			p.Previous, err = json.Marshal(rows[i-1].Config)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func (m *MemStore) ListProjectReleaseConfigPublications(_ context.Context, env ProjectEnvironment, r ProjectReleasePublicationRange) ([]ProjectReleasePublication, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.projectEnvironments[env.ID]
	if !ok || current.AccountID != env.AccountID || current.ProjectID != env.ProjectID || current.Slug != env.Slug {
		return nil, ErrNotFound
	}
	rows := m.projectEnvironmentConfigs[projectEnvironmentConfigKey(env.ProjectID, env.Slug)]
	var indices []int
	for i, row := range rows {
		if r.includes(row.CreatedAt, row.Version) {
			indices = append(indices, i)
		}
	}
	slices.SortFunc(indices, func(i, j int) int {
		return cmp.Or(rows[j].CreatedAt.Compare(rows[i].CreatedAt), cmp.Compare(rows[j].Version, rows[i].Version))
	})
	limit := min(len(indices), r.Limit)
	out := make([]ProjectReleasePublication, 0, limit)
	for _, i := range indices[:limit] {
		row := rows[i]
		p := ProjectReleasePublication{Version: row.Version, RecordedAt: row.CreatedAt, Document: slices.Clone(row.Values)}
		if row.Version == 1 {
			p.Previous = json.RawMessage(`{}`)
		} else if i > 0 && rows[i-1].Version == row.Version-1 {
			p.PreviousAt, p.Previous = rows[i-1].CreatedAt, slices.Clone(rows[i-1].Values)
		}
		out = append(out, p)
	}
	return out, nil
}

const projectReleaseFlagPublicationsSQL = `
SELECT v.version, v.created_at, coalesce(v.restored_from, 0), v.config,
       CASE WHEN v.version = 1 THEN '{}'::jsonb ELSE p.config END, p.created_at
FROM project_environments e
JOIN LATERAL (
	SELECT * FROM feature_flag_versions v
	WHERE v.account_id = e.account_id AND v.project_id = e.project_id AND v.environment_id = e.id
	  AND v.created_at > $4 AND v.created_at <= $5
	  AND ($6::timestamptz IS NULL OR (v.created_at, v.version) < ($6, $7::bigint))
	ORDER BY v.created_at DESC, v.version DESC LIMIT $8
) v ON true
LEFT JOIN feature_flag_versions p ON p.account_id = v.account_id AND p.project_id = v.project_id AND p.environment_id = v.environment_id AND p.version = v.version - 1
WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3
ORDER BY v.created_at DESC, v.version DESC`

const projectReleaseConfigPublicationsSQL = `
SELECT v.version, v.created_at, 0::bigint, v.config_json,
       CASE WHEN v.version = 1 THEN '{}'::jsonb ELSE p.config_json END, p.created_at
FROM project_environments e
JOIN LATERAL (
	SELECT * FROM project_environment_config_versions v
	WHERE v.account_id = e.account_id AND v.project_id = e.project_id AND v.environment_slug = e.slug
	  AND v.created_at > $4 AND v.created_at <= $5
	  AND ($6::timestamptz IS NULL OR (v.created_at, v.version) < ($6, $7::bigint))
	ORDER BY v.created_at DESC, v.version DESC LIMIT $8
) v ON true
LEFT JOIN project_environment_config_versions p ON p.account_id = v.account_id AND p.project_id = v.project_id AND p.environment_slug = v.environment_slug AND p.version = v.version - 1
WHERE e.account_id = $1 AND e.project_id = $2 AND e.id = $3
ORDER BY v.created_at DESC, v.version DESC`

func (s *PgStore) ListProjectReleaseFlagPublications(ctx context.Context, env ProjectEnvironment, r ProjectReleasePublicationRange) ([]ProjectReleasePublication, error) {
	return s.listProjectReleasePublications(ctx, projectReleaseFlagPublicationsSQL, env, r)
}

func (s *PgStore) ListProjectReleaseConfigPublications(ctx context.Context, env ProjectEnvironment, r ProjectReleasePublicationRange) ([]ProjectReleasePublication, error) {
	return s.listProjectReleasePublications(ctx, projectReleaseConfigPublicationsSQL, env, r)
}

func (s *PgStore) listProjectReleasePublications(ctx context.Context, query string, env ProjectEnvironment, r ProjectReleasePublicationRange) ([]ProjectReleasePublication, error) {
	var beforeAt *time.Time
	if !r.BeforeAt.IsZero() {
		beforeAt = &r.BeforeAt
	}
	rows, err := s.pool.Query(ctx, query, env.AccountID, env.ProjectID, env.ID, r.After, r.Through, beforeAt, r.BeforeVersion, r.Limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []ProjectReleasePublication
	for rows.Next() {
		var p ProjectReleasePublication
		var previousAt *time.Time
		if err := rows.Scan(&p.Version, &p.RecordedAt, &p.RestoredFrom, &p.Document, &p.Previous, &previousAt); err != nil {
			return nil, mapErr(err)
		}
		if previousAt != nil {
			p.PreviousAt = *previousAt
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
