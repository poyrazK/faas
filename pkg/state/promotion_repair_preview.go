package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type PromotionRepairPreviewClaim struct {
	AppID, App, AccountID, AttemptID string
	PreviewID, Preview, DeploymentID string
	Plan                             PromotionRepairSubmissionPlan
	LeaseUntil                       time.Time
}

type PromotionRepairPreviewProof struct {
	App       string                          `json:"app"`
	AttemptID string                          `json:"attempt_id"`
	Response  api.PreviewVerificationResponse `json:"response"`
}

type PromotionRepairPreviewStore interface {
	ClaimPromotionRepairPreviews(context.Context, int) ([]PromotionRepairPreviewClaim, error)
	CompletePromotionRepairPreview(context.Context, PromotionRepairPreviewClaim, PRPreviewSet, api.PreviewVerificationResponse) error
}

// ClaimPromotionRepairPreviews leases an approved repair once its exact
// private preview is live. A rebuild of the same approved SHA needs new proof.
func (s *PgStore) ClaimPromotionRepairPreviews(ctx context.Context, limit int) ([]PromotionRepairPreviewClaim, error) {
	rows, err := s.pool.Query(ctx, `
		with due as (
		  select r.app_id, r.attempt_id, a.slug, a.account_id, p.root_app_id, child.slug as preview, d.id as deployment_id
		    from deployment_promotion_receipts r
		    join apps a on a.id = r.app_id and a.deleted_at is null
		    join pr_preview_sets p on p.account_id = a.account_id
		      and p.installation_id = (r.repair_submission->>'installation_id')::bigint
		      and p.repo_full_name = r.repair_submission->>'repository'
		      and p.pr_number = (r.repair_submission->>'pr_number')::integer
		      and p.commit_sha = r.repair_submission->>'fix_commit'
		    join apps child on child.id = p.root_app_id and child.account_id = a.account_id
		      and child.org_id is not distinct from a.org_id and child.project_id is not distinct from a.project_id
		      and child.preview_of_slug = a.slug and child.preview_pr_number = p.pr_number
		      and child.preview_pr_state = 'open' and child.require_authn and child.deleted_at is null
		    cross join lateral (
		      select id, status, deleted_at from deployments
		       where app_id = child.id and kind = 'preview' and commit_sha = p.commit_sha
		       order by created_at desc, id desc limit 1
		    ) d
		   where r.repair_preview_verify_after <= now() and r.repair_submission->>'status' = 'draft_registered'
		     and r.repair_draft is not null and r.scope = 'default'
		     and p.closed_at is null and p.setup_error is null and coalesce(p.branch_fallback, '') = ''
		     and p.member_app_ids = array[p.root_app_id::text]
		     and (p.member_pins_head is distinct from p.commit_sha
		          or coalesce(p.member_pins->>p.root_app_id::text, p.commit_sha) = p.commit_sha)
		     and d.status = 'live' and d.deleted_at is null and r.repair_preview_verified_deployment_id is distinct from d.id
		   order by r.repair_preview_verify_after, r.app_id, r.attempt_id
		   limit $1 for update of r skip locked
		)
		update deployment_promotion_receipts r set repair_preview_verify_after = clock_timestamp() + interval '60 seconds'
		  from due where (r.app_id, r.attempt_id) = (due.app_id, due.attempt_id)
		returning r.app_id::text, due.slug, due.account_id::text, r.attempt_id, due.root_app_id::text, due.preview,
		          due.deployment_id::text, r.repair_submission, r.repair_preview_verify_after`, limit)
	if err != nil {
		return nil, fmt.Errorf("state: claim promotion repair previews: %w", err)
	}
	defer rows.Close()
	var claims []PromotionRepairPreviewClaim
	for rows.Next() {
		var claim PromotionRepairPreviewClaim
		var plan []byte
		if err := rows.Scan(&claim.AppID, &claim.App, &claim.AccountID, &claim.AttemptID,
			&claim.PreviewID, &claim.Preview, &claim.DeploymentID, &plan, &claim.LeaseUntil); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(plan, &claim.Plan); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

// CompletePromotionRepairPreview fences the lease and records the exact
// response and check update in the same transaction.
func (s *PgStore) CompletePromotionRepairPreview(ctx context.Context, claim PromotionRepairPreviewClaim, set PRPreviewSet, result api.PreviewVerificationResponse) error {
	if set.RootAppID != claim.PreviewID || set.PRNumber != claim.Plan.PRNumber || set.InstallationID != claim.Plan.InstallationID ||
		set.RepoFullName != claim.Plan.Repository || !result.Matches(claim.Preview, claim.Plan.FixCommit, claim.DeploymentID) ||
		result.CheckedPath != claim.Plan.Path || !api.ValidPreviewReviewPath(result.CheckedPath) {
		return ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	tag, err := tx.Exec(ctx, `
		update deployment_promotion_receipts set repair_preview_verified_deployment_id=$3::uuid, repair_preview_verify_after=now()
		 where app_id=$1::uuid and attempt_id=$2 and repair_preview_verify_after=$4
		   and repair_preview_verify_after>now() and repair_submission->>'review_id'=$5
		   and repair_preview_verified_deployment_id is distinct from $3::uuid`,
		claim.AppID, claim.AttemptID, claim.DeploymentID, claim.LeaseUntil, claim.Plan.ReviewID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	proof := PromotionRepairPreviewProof{App: claim.App, AttemptID: claim.AttemptID, Response: result}
	if err := recordPRPreviewVerification(ctx, tx, claim.AccountID, set, result, &proof); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (d Deployment) PromotionRepairPreviewProof() *PromotionRepairPreviewProof {
	if d.Kind != DeploymentKindPreview || len(d.StageState) == 0 {
		return nil
	}
	var stage struct {
		Proof *PromotionRepairPreviewProof `json:"promotion_repair_preview"`
	}
	if json.Unmarshal(d.StageState, &stage) != nil || stage.Proof == nil {
		return nil
	}
	proof := stage.Proof
	if d.DeletedAt != nil || !api.ValidAppSlug(proof.App) || !api.ValidDeploymentAttemptID(proof.AttemptID) ||
		!api.ValidPreviewReviewPath(proof.Response.CheckedPath) || !api.ValidPreviewAppSlug(proof.Response.RootSlug) ||
		!proof.Response.Matches(proof.Response.RootSlug, d.CommitSHA, d.ID) {
		return nil
	}
	return proof
}
