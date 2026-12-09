package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type PromotionRepairSubmissionPlan struct {
	api.PromotionRepairSubmission
	BindingID               string `json:"binding_id"`
	InstallationID          int64  `json:"installation_id"`
	RepositoryID            int64  `json:"repository_id"`
	GitHubRevalidationRunID string `json:"github_revalidation_run_id,omitempty"`
}

func (p PromotionRepairSubmissionPlan) AwaitingRevalidation() bool {
	return p.GitHubRevalidationRunID != "" && p.GitHubRevalidationRunID != p.ValidationRunID
}

type PromotionRepairSubmissionStore interface {
	LockPromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt) (func(context.Context), error)
	ReadPromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt) (PromotionRepairSubmissionPlan, error)
	SavePromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt, PromotionRepairSubmissionPlan) error
	StartPromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt, string) error
	RecordPromotionRepairCommit(context.Context, api.DeploymentPromotionReceipt, string, string, string) error
	ResetPromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt, string) error
	FinishPromotionRepairSubmission(context.Context, api.DeploymentPromotionReceipt, PromotionRepairSubmissionPlan, api.RegressionIncidentRepair) error
}

func (s *PgStore) LockPromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt) (func(context.Context), error) {
	return s.acquireSessionAdvisoryLock(ctx, sessionAdvisoryLock{
		what:      "promotion repair submission",
		tryLock:   `select pg_try_advisory_lock(hashtextextended('promotion-repair-submission:' || $1, 0))`,
		unlock:    `select pg_advisory_unlock(hashtextextended('promotion-repair-submission:' || $1, 0))`,
		keyArg:    r.AppID + ":" + r.AttemptID,
		retryWait: 50 * time.Millisecond,
	})
}

func (s *PgStore) ReadPromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt) (PromotionRepairSubmissionPlan, error) {
	var plan PromotionRepairSubmissionPlan
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		select repair_submission from deployment_promotion_receipts
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_submission is not null`, r.AppID, r.AttemptID, r.RequestHash).Scan(&raw)
	if err != nil {
		return plan, mapErr(err)
	}
	err = json.Unmarshal(raw, &plan)
	return plan, err
}

func (s *PgStore) SavePromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt, plan PromotionRepairSubmissionPlan) error {
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		update deployment_promotion_receipts set repair_submission=$4::jsonb
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_draft is null
		  and (repair_submission is null or repair_submission->>'status'='review')`,
		r.AppID, r.AttemptID, r.RequestHash, raw)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrReleaseReviewChanged
	}
	return nil
}

func (s *PgStore) StartPromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt, review string) error {
	tag, err := s.pool.Exec(ctx, `
		update deployment_promotion_receipts
		set repair_submission=jsonb_set(repair_submission,'{status}',to_jsonb($5::text))
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_draft is null and repair_submission->>'review_id'=$4
		  and repair_submission->>'status' in ('review','publication_pending')`,
		r.AppID, r.AttemptID, r.RequestHash, review, api.RepairSubmissionPending)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrReleaseReviewChanged
	}
	return nil
}

// RecordPromotionRepairCommit pins the checked commit before a branch can expose it.
func (s *PgStore) RecordPromotionRepairCommit(ctx context.Context, r api.DeploymentPromotionReceipt, review, commit, compareURL string) error {
	tag, err := s.pool.Exec(ctx, `
		update deployment_promotion_receipts
		set repair_submission=repair_submission || jsonb_build_object('fix_commit',$5::text,'compare_url',$6::text)
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_draft is null and repair_submission->>'review_id'=$4
		  and repair_submission->>'status'='publication_pending' and repair_submission->>'publish_branch'='true'
		  and (repair_submission->>'fix_commit' is null or repair_submission->>'fix_commit'=$5)`,
		r.AppID, r.AttemptID, r.RequestHash, review, commit, compareURL)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrReleaseReviewChanged
	}
	return nil
}

// ResetPromotionRepairSubmission allows a fresh attempt only after GitHub
// explicitly refused to create the pull request.
func (s *PgStore) ResetPromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt, review string) error {
	_, err := s.pool.Exec(ctx, `
		update deployment_promotion_receipts
		set repair_submission=jsonb_set(repair_submission,'{status}',to_jsonb($5::text))
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_draft is null and repair_submission->>'review_id'=$4
		  and repair_submission->>'status'='publication_pending'`,
		r.AppID, r.AttemptID, r.RequestHash, review, api.RepairSubmissionReview)
	return mapErr(err)
}

func (s *PgStore) FinishPromotionRepairSubmission(ctx context.Context, r api.DeploymentPromotionReceipt, plan PromotionRepairSubmissionPlan, draft api.RegressionIncidentRepair) error {
	planBytes, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	draftBytes, err := json.Marshal(draft)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		update deployment_promotion_receipts set repair_submission=$5::jsonb, repair_draft=$6::jsonb,
		    repair_preview_verify_after=case when $7 then now() end
		where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		  and repair_submission->>'review_id'=$4 and repair_submission->>'status'='publication_pending'
		  and (repair_draft is null or repair_draft=$6::jsonb)`,
		r.AppID, r.AttemptID, r.RequestHash, plan.ReviewID, planBytes, draftBytes,
		r.CanHaveSavedPreviewRepair(r.AppID, r.AttemptID) && api.ValidPreviewReviewPath(plan.Path))
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrReleaseReviewChanged
	}
	return nil
}
