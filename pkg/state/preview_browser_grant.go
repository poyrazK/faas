package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type PreviewBrowserGrant struct {
	AppID        string
	DeploymentID string
	TokenDigest  string
	ExpiresAt    time.Time
}

type PreviewBrowserGrantStore interface {
	PutPreviewBrowserGrant(context.Context, PreviewBrowserGrant) error
	PreviewBrowserGrantExpiry(context.Context, string, string) (time.Time, error)
	AuthorizePreviewBrowserGrant(context.Context, string, string, string, time.Time) (time.Time, error)
	RevokePreviewBrowserGrant(context.Context, string, string) error
}

func (s *PgStore) PutPreviewBrowserGrant(ctx context.Context, grant PreviewBrowserGrant) error {
	tag, err := s.pool.Exec(ctx, `
		insert into pr_preview_browser_grants (deployment_id, app_id, token_digest, expires_at)
		select d.id, a.id, $3, $4
		from deployments d join apps a on a.id = d.app_id
		where d.id = $1::uuid and a.id = $2::uuid and d.kind = 'preview' and d.status = 'live'
		  and d.deleted_at is null and a.deleted_at is null and a.preview_pr_state = 'open'
		on conflict (deployment_id) do update
		set token_digest = excluded.token_digest, expires_at = excluded.expires_at`,
		grant.DeploymentID, grant.AppID, grant.TokenDigest, grant.ExpiresAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PgStore) PreviewBrowserGrantExpiry(ctx context.Context, appID, deploymentID string) (time.Time, error) {
	return scanPreviewBrowserExpiry(s.pool.QueryRow(ctx, `
		select expires_at from pr_preview_browser_grants
		where app_id = $1::uuid and deployment_id = $2::uuid`, appID, deploymentID))
}

func (s *PgStore) AuthorizePreviewBrowserGrant(ctx context.Context, appID, deploymentID, digest string, now time.Time) (time.Time, error) {
	return scanPreviewBrowserExpiry(s.pool.QueryRow(ctx, `
		select grants.expires_at
		from deployments d join apps a on a.id = d.app_id
		join lateral (
		  select expires_at from pr_preview_browser_grants
		    where deployment_id = d.id and app_id = a.id and token_digest = $3 and d.kind = 'preview'
		  union all
		  select expires_at from deployment_browser_checks
		    where deployment_id = d.id and token_digest = $3 and outcome = 'running'
		  union all
		  select grant_check.expires_at from staged_deployment_check_grants grant_check
		    where grant_check.deployment_id = d.id and grant_check.token_digest = $3
		      and d.stage_state #>> '{staged_github_check,deployment_scoped}' = 'true'
		      and coalesce(d.stage_state->'staged_check_policy_revision', '0'::jsonb) = to_jsonb(coalesce(
		        (select p.revision from deployment_check_policies p where p.app_id = a.id), 0))
		      and not exists (
		        select 1 from deployments newer where newer.app_id = d.app_id and newer.scope = d.scope
		          and newer.deleted_at is null and (newer.created_at, newer.id) > (d.created_at, d.id)
		      )
		  union all
		  select grant_check.expires_at from staged_deployment_policy_grants grant_check
		    join deployment_check_policies p on p.app_id = a.id
		    where grant_check.deployment_id = d.id and grant_check.token_digest = $3
		      and d.stage_state #> '{staged_github_check,policy,revision}' = to_jsonb(p.revision)
		      and d.stage_state #> '{staged_github_check,policy,required_checks}' = to_jsonb(p.required_checks)
		      and not exists (
		        select 1 from deployments newer where newer.app_id = d.app_id and newer.scope = d.scope
		          and newer.deleted_at is null and (newer.created_at, newer.id) > (d.created_at, d.id)
		      )
          union all
          select g.expires_at from pr_preview_environment_browser_grants g
          join pr_preview_environment_browser_checks b on b.id = g.check_id and b.outcome = 'running'
          join pr_preview_sets p on p.root_app_id = b.root_app_id and p.commit_sha = b.commit_sha
            and p.closed_at is null and p.setup_error is null
          join apps root on root.id = p.root_app_id
          join github_deploy_policies policy on policy.project_id = root.project_id
            and policy.preview_browser_spec = b.report->>'spec'
            and policy.preview_browser_generation = b.policy_generation
          where g.deployment_id = d.id and g.token_digest = $3 and d.kind = 'preview'
            and p.member_app_ids @> array[a.id::text]

		) grants on grants.expires_at > $4
		where a.id = $1::uuid and d.id = $2::uuid
		  and d.status = 'live' and d.deleted_at is null and a.deleted_at is null
		  and ((d.kind = 'preview' and a.preview_pr_state = 'open'
		        and (a.preview_expires_at is null or a.preview_expires_at > $4))
		    or (d.kind = 'github' and d.scope = 'default' and d.traffic_percent = 0
		        and a.preview_of_slug is null and (coalesce(d.stage_state->>'staged_browser_check_spec', '') <> ''
		          or d.stage_state #>> '{staged_github_check,deployment_scoped}' = 'true')))
		limit 1`, appID, deploymentID, digest, now))
}

func scanPreviewBrowserExpiry(row pgx.Row) (time.Time, error) {
	var expires time.Time
	err := row.Scan(&expires)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return expires, err
}

func (s *PgStore) RevokePreviewBrowserGrant(ctx context.Context, appID, deploymentID string) error {
	_, err := s.pool.Exec(ctx, `delete from pr_preview_browser_grants where app_id = $1::uuid and deployment_id = $2::uuid`, appID, deploymentID)
	return err
}

func (m *MemStore) PutPreviewBrowserGrant(_ context.Context, grant PreviewBrowserGrant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.previewBrowserDeploymentAvailable(grant.AppID, grant.DeploymentID, time.Time{}) {
		return ErrNotFound
	}
	if m.previewBrowserGrants == nil {
		m.previewBrowserGrants = make(map[string]PreviewBrowserGrant)
	}
	m.previewBrowserGrants[grant.DeploymentID] = grant
	return nil
}

func (m *MemStore) PreviewBrowserGrantExpiry(_ context.Context, appID, deploymentID string) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	grant, ok := m.previewBrowserGrants[deploymentID]
	if !ok || grant.AppID != appID {
		return time.Time{}, ErrNotFound
	}
	return grant.ExpiresAt, nil
}

func (m *MemStore) AuthorizePreviewBrowserGrant(_ context.Context, appID, deploymentID, digest string, now time.Time) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	grant, ok := m.previewBrowserGrants[deploymentID]
	if !ok || grant.AppID != appID || grant.TokenDigest != digest || !now.Before(grant.ExpiresAt) ||
		!m.previewBrowserDeploymentAvailable(appID, deploymentID, now) {
		return time.Time{}, ErrNotFound
	}
	return grant.ExpiresAt, nil
}

func (m *MemStore) RevokePreviewBrowserGrant(_ context.Context, appID, deploymentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if grant, ok := m.previewBrowserGrants[deploymentID]; ok && grant.AppID == appID {
		delete(m.previewBrowserGrants, deploymentID)
	}
	return nil
}

// Caller holds m.mu.
func (m *MemStore) previewBrowserDeploymentAvailable(appID, deploymentID string, now time.Time) bool {
	dep, exists := m.deployments[deploymentID]
	app := m.apps[appID]
	return exists && dep.AppID == appID && dep.Kind == DeploymentKindPreview && dep.Status == DeployLive &&
		dep.DeletedAt == nil && app.Status != AppDeleted && app.PreviewPrState == PreviewPrStateOpen &&
		(app.PreviewExpiresAt == nil || now.Before(*app.PreviewExpiresAt))
}
