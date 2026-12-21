package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// PreviewProductionReader resolves recorded evidence without updating the
// preview, production release, or traffic.
type PreviewProductionReader interface {
	PreviewProductionCandidate(context.Context, PRPreviewSet, GitHubBinding, string) (Deployment, error)
	PassedPreviewRootBrowserCheck(context.Context, string, string, string) (string, error)
}

func (s *PgStore) PreviewProductionCandidate(ctx context.Context, set PRPreviewSet, binding GitHubBinding, mergeSHA string) (Deployment, error) {
	// Recheck the recorded head and binding, which could change during the
	// GitHub lookup. Include deleted deployment rows so a later attempt for
	// the same merge cannot take the place of the original candidate.
	var id string
	err := s.pool.QueryRow(ctx, `
		select d.id::text
		  from deployments d
		  join apps a on a.id = d.app_id
		  join pr_preview_sets p on p.root_app_id = $1
		  join apps preview on preview.id = p.root_app_id and preview.preview_of_slug = a.slug
		 where a.id = $2 and a.status <> 'deleted' and preview.account_id = a.account_id
		   and preview.status <> 'deleted' and preview.org_id is not distinct from a.org_id
		   and p.installation_id = $3 and lower(p.repo_full_name) = lower($4)
		   and p.pr_number = $5 and p.commit_sha = $6 and coalesce(p.branch_fallback, '') = ''
		   and a.github_install_id = $3 and lower(a.github_repo_full_name) = lower($4)
		   and a.github_production_branch = $7 and coalesce(a.github_install_binding_id, '') = $8
		   and coalesce(a.github_repo_id, 0) = $9
		   and d.commit_sha = $10 and d.kind = 'github' and d.scope = 'default'
		   and d.github_installation_id = $3 and d.github_source_ref = $7
		   and lower(d.source_url) = lower('github://' || $4 || '@' || $10)
		   and coalesce(d.stage_state->>'staged_response_path', '') <> ''
		 order by d.revision, d.id
		 limit 1`, set.RootAppID, binding.AppID, set.InstallationID, set.RepoFullName, set.PRNumber,
		set.CommitSHA, binding.ProductionBranch, binding.BindingID, binding.RepoID, mergeSHA).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deployment{}, ErrNotFound
	}
	if err != nil {
		return Deployment{}, err
	}
	return s.DeploymentByID(ctx, id)
}

// PassedPreviewRootBrowserCheck returns only a single-workload check ID. A
// caller authorized for the root app may not have access to sibling workloads.
func (s *PgStore) PassedPreviewRootBrowserCheck(ctx context.Context, rootID, commit, deploymentID string) (string, error) {
	return passedPreviewRootBrowserCheck(ctx, s.pool, rootID, commit, deploymentID)
}

func passedPreviewRootBrowserCheck(ctx context.Context, db sqlc.DBTX, rootID, commit, deploymentID string) (string, error) {
	workloads, err := json.Marshal([]map[string]string{{"deployment_id": deploymentID}})
	if err != nil {
		return "", err
	}
	var id string
	err = db.QueryRow(ctx, `
		select id::text from pr_preview_environment_browser_checks
		 where root_app_id = $1 and commit_sha = $2 and trigger_deployment_id = $3
		   and outcome = 'passed' and expires_at > now()
		   and report->'workloads' @> $4::jsonb
		   and report->'workloads'->1 is null
		   and report->'observed_workloads' ? $3::uuid::text
		 order by created_at desc, id desc limit 1`, rootID, commit, deploymentID, workloads).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}
