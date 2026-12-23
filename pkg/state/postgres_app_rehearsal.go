package state

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const recentPostgresAppRehearsalLimit = 5

// PostgresAppRehearsalHistoryStore reads recent private rehearsal apps for an
// already authorized source database in the selected workspace.
type PostgresAppRehearsalHistoryStore interface {
	RecentPostgresAppRehearsals(ctx context.Context, accountID, orgID, databaseID string) ([]App, error)
}

func (s *PgStore) RecentPostgresAppRehearsals(ctx context.Context, accountID, orgID, databaseID string) ([]App, error) {
	rows, err := s.pool.Query(ctx, "select "+appsSelectColumns+`
		from apps where account_id = $1 and org_id = $2 and preview_of_slug like 'api-sandbox:%'
			and manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,source_database_id}' = $3
		order by created_at desc, id desc limit $4`, uuidToPgtype(accountID), uuidToPgtype(orgID), databaseID, recentPostgresAppRehearsalLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		app, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

func (m *MemStore) RecentPostgresAppRehearsals(_ context.Context, accountID, orgID, databaseID string) ([]App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var rows []App
	for _, app := range m.apps {
		if IsPostgresAppRehearsal(app) && app.AccountID == accountID && app.OrgID == orgID &&
			app.Manifest.APISandboxReplay.PostgresRehearsal.Request.SourceDatabaseID == databaseID {
			rows = append(rows, app)
		}
	}
	slices.SortFunc(rows, func(a, b App) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return rows[:min(len(rows), recentPostgresAppRehearsalLimit)], nil
}

// PostgresAppRehearsalEvidenceStore selects the latest attempt and latest
// passing deleted sandbox for one app, database and environment lifetime.
// The sandbox's parent tag records its original slug. Both manifest app IDs
// identify the parent across renames.
// The caller still verifies the HTTP receipt, cleanup and current source.
type PostgresAppRehearsalEvidenceStore interface {
	PostgresAppRehearsalEvidence(ctx context.Context, parent App, databaseID string, review api.AppReleaseReview) ([]App, error)
}

func (s *PgStore) PostgresAppRehearsalEvidence(ctx context.Context, parent App, databaseID string, review api.AppReleaseReview) ([]App, error) {
	rows, err := s.pool.Query(ctx, `
		with scoped as (
			select id, status, created_at from apps
			where account_id = $1 and org_id is not distinct from $2::uuid and preview_of_slug like 'api-sandbox:%'
				and manifest #>> '{api_sandbox_replay,parent_app_id}' = $3
				and manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,app_id}' = $3
				and manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,source_database_id}' = $4
				and coalesce(nullif(manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,scope}', ''), 'default') = $5
				and coalesce(manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,project_id}', '') = $6
				and coalesce(manifest #>> '{api_sandbox_replay,postgres_rehearsal,request,environment_id}', '') = $7
		), latest as (
			select id from scoped order by created_at desc, id desc limit 1
		), last_pass as (
			select a.id from scoped a join api_sandbox_runs r on r.sandbox_app_id = a.id
			where a.status = 'deleted' and r.status = 'passed' and r.finished_at is not null
			order by a.created_at desc, a.id desc limit 1
		)
		select `+appsSelectColumns+` from apps where id in (select id from latest union select id from last_pass)
		order by created_at desc, id desc`, uuidToPgtype(parent.AccountID), uuidToPgtype(parent.OrgID),
		parent.ID, databaseID, review.Scope, review.ProjectID, review.EnvironmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		app, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

func (m *MemStore) PostgresAppRehearsalEvidence(_ context.Context, parent App, databaseID string, review api.AppReleaseReview) ([]App, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest, lastPass App
	newer := func(a, b App) bool {
		return b.ID == "" || a.CreatedAt.After(b.CreatedAt) || a.CreatedAt.Equal(b.CreatedAt) && a.ID > b.ID
	}
	for _, app := range m.apps {
		if !IsPostgresAppRehearsal(app) || app.AccountID != parent.AccountID || app.OrgID != parent.OrgID ||
			!strings.HasPrefix(app.PreviewOfSlug, apiSandboxParentPrefix) {
			continue
		}
		replay := app.Manifest.APISandboxReplay
		req := replay.PostgresRehearsal.Request
		if replay.ParentAppID != parent.ID || req.AppID != parent.ID || req.SourceDatabaseID != databaseID ||
			!req.MatchesSourceEnvironment(review) {
			continue
		}
		if newer(app, latest) {
			latest = app
		}
		if app.Status == AppDeleted && newer(app, lastPass) {
			id, err := uuid.Parse(strings.TrimPrefix(app.Slug, api.APISandboxSlugPrefix))
			if err == nil {
				run := m.apiSandboxRuns[id.String()]
				if run.AppID == app.ID && run.Status == api.APISandboxRunPassed && run.FinishedAt != nil {
					lastPass = app
				}
			}
		}
	}
	if latest.ID == "" {
		return nil, nil
	}
	if lastPass.ID != "" && lastPass.ID != latest.ID {
		return []App{latest, lastPass}, nil
	}
	return []App{latest}, nil
}
