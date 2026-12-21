package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

// PreviewProductionMerge is the identity trusted by githubd from a signed
// merge event for the recorded PR head.
type PreviewProductionMerge struct {
	AppID, PreviewSlug, Repository, Branch, HeadSHA, MergeSHA string
	InstallationID, RepositoryID                              int64
	PRNumber                                                  int
}

type PreviewProductionReviewWriter interface {
	RecordPreviewProductionMerge(context.Context, PreviewProductionMerge) (string, error)
}

type PreviewProductionReview struct {
	ID, CandidateID, PreviewAppID string
	CandidateRevision             int
	Handoff                       api.PreviewProductionHandoff
	VerifiedPath                  string
}

type PreviewProductionReviewReader interface {
	PreviewProductionReviewForPullRequest(context.Context, App, int, string) (PreviewProductionReview, error)
	PreviewProductionReviewByID(context.Context, App, string) (PreviewProductionReview, error)
}

func (s *PgStore) RecordPreviewProductionMerge(ctx context.Context, merge PreviewProductionMerge) (string, error) {
	m := merge
	if m.InstallationID <= 0 || m.RepositoryID <= 0 || !api.ValidAgentRepository(m.Repository) ||
		!api.ValidSourceConfigurationCommit(m.HeadSHA) || !api.ValidSourceConfigurationCommit(m.MergeSHA) ||
		m.MergeSHA == strings.Repeat("0", 40) || api.PRPreviewParentSlug(m.PreviewSlug, m.PRNumber) == "" {
		return "", ErrNotFound
	}
	tx, err := s.beginAppTrafficMutation(ctx, m.AppID)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// Deployment admission takes this same row lock. Whichever transaction
	// commits second can see the other side and record the original candidate.
	var bindingID string
	err = tx.QueryRow(ctx, `
		select github_install_binding_id from apps
		 where id = $1 and slug = $2 and status <> 'deleted' and type = 'app'
		   and coalesce(preview_of_slug, '') = '' and visibility = 'public' and app_protocol <> 'grpc'
		   and workload_class not in ('worker','job') and coalesce(manifest->>'execution_mode','') not in ('worker','job')
		   and github_install_id = $3 and lower(github_repo_full_name) = lower($4)
		   and (github_repo_id is null or github_repo_id = $5) and github_production_branch = $6
		   and coalesce(github_install_binding_id,'') <> ''
		 for update`, m.AppID, api.PRPreviewParentSlug(m.PreviewSlug, m.PRNumber),
		m.InstallationID, m.Repository, m.RepositoryID, m.Branch).Scan(&bindingID)
	if err != nil {
		return "", mapErr(err)
	}

	var existing, head, merged string
	err = tx.QueryRow(ctx, `
		select id::text, preview_commit_sha, merge_commit_sha from pr_preview_production_reviews
		where app_id = $1 and repository_id = $2 and pr_number = $3`,
		m.AppID, m.RepositoryID, m.PRNumber).Scan(&existing, &head, &merged)
	if err == nil {
		if head == m.HeadSHA && merged == m.MergeSHA {
			return existing, nil
		}
		return "", ErrNotFound
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	var previewID, deploymentID string
	var raw []byte
	err = tx.QueryRow(ctx, `
		select preview.id::text, release.id::text, p.response_verification
		from pr_preview_sets p
		join apps parent on parent.id = $1 and parent.account_id = p.account_id
		join apps preview on preview.id = p.root_app_id and preview.slug = $2
		 and preview.preview_of_slug = parent.slug and preview.account_id = parent.account_id
		 and preview.org_id is not distinct from parent.org_id and preview.status <> 'deleted'
		 and preview.preview_pr_number = p.pr_number
		join lateral (
			select id from deployments
			where app_id = preview.id and kind = 'preview' and commit_sha = p.commit_sha
			order by created_at desc, id desc limit 1
		) release on true
		where p.installation_id = $3 and lower(p.repo_full_name) = lower($4)
		  and p.pr_number = $5 and p.commit_sha = $6
		  and p.member_app_ids = array[p.root_app_id::text]
		  and coalesce(p.branch_fallback,'') = ''
		  and (p.member_pins_head is distinct from p.commit_sha or
		       coalesce(p.member_pins->>(p.root_app_id::text), p.commit_sha) = p.commit_sha)
		for share of p, preview`, m.AppID, m.PreviewSlug, m.InstallationID,
		m.Repository, m.PRNumber, m.HeadSHA).Scan(&previewID, &deploymentID, &raw)
	if err != nil {
		return "", mapErr(err)
	}
	var proof api.PreviewVerificationResponse
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &proof); err != nil {
			return "", err
		}
	}
	var verifiedAt any
	var verifiedPath string
	if proof.Verified && proof.Matches(m.PreviewSlug, m.HeadSHA, deploymentID) {
		verifiedAt = proof.CheckedAt
		if api.ValidPreviewReviewPath(proof.CheckedPath) {
			verifiedPath = proof.CheckedPath
		}
	}
	browserID, err := passedPreviewRootBrowserCheck(ctx, tx, previewID, m.HeadSHA, deploymentID)
	if err != nil {
		return "", err
	}

	id := uuid.NewString()
	_, err = tx.Exec(ctx, `
		insert into pr_preview_production_reviews(
		  id, app_id, account_id, org_id, installation_id, repository_id, repository, pr_number,
		  preview_app_id, preview_slug, preview_deployment_id, preview_commit_sha, preview_verified_at,
		  preview_browser_check_id, production_branch, binding_id, merge_commit_sha, candidate_deployment_id, candidate_revision, preview_verified_path)
		select $1, a.id, a.account_id, a.org_id, $2, $3, $4, $5, $6, $7, $8, $9, $10,
		       nullif($11, '')::uuid, $12, $13, $14, candidate.id, candidate.revision, $16
		from apps a left join lateral (
		  select d.id, d.revision from deployments d
		   where d.app_id = a.id and d.kind = 'github' and d.scope = 'default' and d.commit_sha = $14
		     and d.github_installation_id = $2 and d.github_source_ref = $12
		     and lower(d.source_url) = lower('github://' || $4 || '@' || $14)
		     and coalesce(d.stage_state->>'staged_response_path','') <> ''
		   order by d.revision, d.id limit 1
		) candidate on true
		where a.id = $15`, id, m.InstallationID, m.RepositoryID, m.Repository, m.PRNumber, previewID,
		m.PreviewSlug, deploymentID, m.HeadSHA, verifiedAt, browserID, m.Branch, bindingID, m.MergeSHA, m.AppID, verifiedPath)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

// Deployment admission invokes this after assigning the deployment revision
// and while it still holds the production app lock.
func pinPreviewProductionReviewCandidate(ctx context.Context, tx pgx.Tx, d Deployment) error {
	if d.Kind != DeploymentKindGitHub || d.Scope != api.DefaultEnvScope || d.GitHubInstallationID <= 0 ||
		d.GitHubSourceRef == "" || !api.ValidSourceConfigurationCommit(d.CommitSHA) || d.StagedResponsePath() == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `
		update pr_preview_production_reviews p
		   set candidate_deployment_id = $1, candidate_revision = $2
		  from apps a
		 where a.id = $3 and p.app_id = a.id and p.candidate_deployment_id is null
		   and p.account_id = a.account_id and p.org_id is not distinct from a.org_id
		   and p.binding_id = a.github_install_binding_id and p.installation_id = a.github_install_id
		   and p.production_branch = a.github_production_branch
		   and (a.github_repo_id is null or p.repository_id = a.github_repo_id)
		   and lower(p.repository) = lower(a.github_repo_full_name)
		   and p.installation_id = $4 and p.production_branch = $5 and p.merge_commit_sha = $6
		   and lower($7) = lower('github://' || p.repository || '@' || p.merge_commit_sha)`,
		d.ID, d.Revision, d.AppID, d.GitHubInstallationID, d.GitHubSourceRef, d.CommitSHA, d.SourceURL)
	if err != nil {
		return fmt.Errorf("state: retain preview production candidate: %w", err)
	}
	return nil
}

const previewProductionReviewColumns = `p.id::text, p.preview_app_id::text, p.preview_slug, p.repository, p.pr_number, p.preview_commit_sha,
	p.preview_deployment_id::text, p.preview_verified_at, p.preview_verified_path, coalesce(p.preview_browser_check_id::text, ''),
	p.production_branch, p.merge_commit_sha, coalesce(p.candidate_deployment_id::text, ''), coalesce(p.candidate_revision, 0),
	not exists (select 1 from pr_preview_sets live join apps preview on preview.id = live.root_app_id
	             where live.root_app_id = p.preview_app_id and live.commit_sha = p.preview_commit_sha
	               and preview.status <> 'deleted' and coalesce(preview.preview_pr_state,'') not in ('tearing_down','torn_down'))`

func (s *PgStore) PreviewProductionReviewForPullRequest(ctx context.Context, app App, number int, repo string) (PreviewProductionReview, error) {
	// If a name was reused by another repository, only a single matching
	// identity is safe to return for the textual PR selector.
	row := s.pool.QueryRow(ctx, `
		select `+previewProductionReviewColumns+`
		from pr_preview_production_reviews p
		where p.app_id = $1 and p.account_id = $2 and p.org_id is not distinct from nullif($3,'')::uuid
		  and p.pr_number = $4 and ($5 = '' or lower(p.repository) = lower($5))
		  and not exists (
		    select 1 from pr_preview_production_reviews other
		     where other.app_id = p.app_id and other.account_id = p.account_id
		       and other.org_id is not distinct from p.org_id and other.pr_number = p.pr_number and other.id <> p.id
		       and ($5 = '' or lower(other.repository) = lower($5)))`, app.ID, app.AccountID, app.OrgID, number, repo)
	return scanPreviewProductionReview(row, app)
}

func (s *PgStore) PreviewProductionReviewByID(ctx context.Context, app App, id string) (PreviewProductionReview, error) {
	row := s.pool.QueryRow(ctx, `
		select `+previewProductionReviewColumns+`
		from pr_preview_production_reviews p
		where p.app_id = $1 and p.account_id = $2 and p.org_id is not distinct from nullif($3,'')::uuid and p.id = $4`,
		app.ID, app.AccountID, app.OrgID, id)
	return scanPreviewProductionReview(row, app)
}

func scanPreviewProductionReview(row pgx.Row, app App) (PreviewProductionReview, error) {
	var review PreviewProductionReview
	out := &review.Handoff
	out.AppID, out.App = app.ID, app.Slug
	err := row.Scan(&review.ID, &review.PreviewAppID, &out.Preview, &out.Repository, &out.PRNumber, &out.PreviewCommitSHA, &out.PreviewDeploymentID,
		&out.PreviewVerifiedAt, &review.VerifiedPath, &out.PreviewBrowserCheckID, &out.ProductionBranch, &out.MergeCommitSHA,
		&review.CandidateID, &review.CandidateRevision, &out.PreviewRetired)
	return review, mapErr(err)
}
