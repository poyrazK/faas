package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubrepair"
	"github.com/onebox-faas/faas/pkg/repairpatch"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PromotionRepairPatchPlan struct {
	api.PromotionRepairPatchRun
	AppID          string `json:"app_id"`
	AccountID      string `json:"account_id"`
	Repository     string `json:"repository"`
	SourceRoot     string `json:"source_root"`
	BindingID      string `json:"binding_id"`
	InstallationID int64  `json:"installation_id"`
	BaseBranch     string `json:"base_branch"`
	FailedTree     string `json:"failed_tree"`
	BaseTree       string `json:"base_tree"`
	PassingTree    string `json:"passing_tree,omitempty"`
	ExpectedHTTP   int    `json:"expected_http"`
}

type PromotionRepairPatchClaim struct {
	Plan       PromotionRepairPatchPlan
	Input      api.PromotionRepairPatchRequest
	LeaseUntil time.Time
}

type RepairPatchPublication struct {
	Patch   string               `json:"patch"`
	Changes []repairpatch.Change `json:"changes"`
}

type PromotionRepairPatchStore interface {
	QueuePromotionRepairPatch(context.Context, api.DeploymentPromotionReceipt, PromotionRepairPatchPlan, api.PromotionRepairPatchRequest) (api.PromotionRepairPatchRun, error)
	PromotionRepairPatch(context.Context, api.DeploymentPromotionReceipt, string) (PromotionRepairPatchPlan, error)
	ClaimPromotionRepairPatch(context.Context) (PromotionRepairPatchClaim, error)
	FinishPromotionRepairPatch(context.Context, PromotionRepairPatchClaim, api.PromotionRepairPatchRun, []repairpatch.Change) error
	ReadRepairPatchPublication(context.Context, api.DeploymentPromotionReceipt, string) (RepairPatchPublication, error)
	PurgeExpiredRepairPatchPublications(context.Context) error
}

type GitHubRepairRevalidationStore interface {
	GitHubRepairSourceRun(context.Context, api.DeploymentPromotionReceipt, PromotionRepairSubmissionPlan) (string, error)
	QueueGitHubRepairRevalidation(context.Context, api.DeploymentPromotionReceipt, PromotionRepairSubmissionPlan, PromotionRepairPatchPlan, api.PromotionRepairPatchRequest) (api.PromotionRepairPatchRun, error)
}

func (s *PgStore) GitHubRepairSourceRun(ctx context.Context, receipt api.DeploymentPromotionReceipt, review PromotionRepairSubmissionPlan) (string, error) {
	var run string
	err := s.pool.QueryRow(ctx, `
		select plan->>'id' from github_repair_requests
		 where installation_id=$1 and repository_id=$2 and app_id=$3::uuid and attempt_id=$4
		   and created_at > now()-make_interval(secs => $5)
		   and plan->>'binding_id'=$6
		 limit 1`,
		review.InstallationID, review.RepositoryID, receipt.AppID, receipt.AttemptID, githubrepair.Lifetime.Seconds(), review.BindingID).Scan(&run)
	return run, mapErr(err)
}

// QueueGitHubRepairRevalidation associates the run with the saved review and
// wakes the original comment's worker in the same transaction as the enqueue.
func (s *PgStore) QueueGitHubRepairRevalidation(ctx context.Context, receipt api.DeploymentPromotionReceipt, review PromotionRepairSubmissionPlan,
	plan PromotionRepairPatchPlan, input api.PromotionRepairPatchRequest) (api.PromotionRepairPatchRun, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			update deployment_promotion_receipts
			   set repair_submission=jsonb_set(repair_submission,'{github_revalidation_run_id}',to_jsonb($5::text))
			 where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
			   and repair_submission->>'review_id'=$4 and repair_submission->>'status'='review'
			   and repair_submission->>'publish_branch'='true' and repair_submission->>'fix_commit' is null and repair_draft is null`,
			receipt.AppID, receipt.AttemptID, receipt.RequestHash, review.ReviewID, plan.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrReleaseReviewChanged
		}
		tag, err = tx.Exec(ctx, `
			update github_repair_requests set next_attempt_at=clock_timestamp()
			 where installation_id=$1 and repository_id=$2 and app_id=$3::uuid and attempt_id=$4
			   and created_at > now()-make_interval(secs => $5)
			   and plan->>'binding_id'=$6`,
			review.InstallationID, review.RepositoryID, receipt.AppID, receipt.AttemptID, githubrepair.Lifetime.Seconds(), review.BindingID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrReleaseReviewChanged
		}
		return enqueuePromotionRepairPatch(ctx, tx, receipt, plan, input)
	})
	if err != nil {
		return api.PromotionRepairPatchRun{}, err
	}
	run, err := s.PromotionRepairPatch(ctx, receipt, plan.ID)
	return run.PromotionRepairPatchRun, err
}

func (s *PgStore) QueuePromotionRepairPatch(ctx context.Context, receipt api.DeploymentPromotionReceipt, plan PromotionRepairPatchPlan, input api.PromotionRepairPatchRequest) (api.PromotionRepairPatchRun, error) {
	if err := enqueuePromotionRepairPatch(ctx, s.pool, receipt, plan, input); err != nil {
		return api.PromotionRepairPatchRun{}, err
	}
	run, err := s.PromotionRepairPatch(ctx, receipt, plan.ID)
	return run.PromotionRepairPatchRun, err
}

func enqueuePromotionRepairPatch(ctx context.Context, db sqlc.DBTX, receipt api.DeploymentPromotionReceipt, plan PromotionRepairPatchPlan, input api.PromotionRepairPatchRequest) error {
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	// The first copy owns the immutable input. Editing the patch, fixture or
	// reviewed base produces a different run ID.
	_, err = db.Exec(ctx, `
		insert into promotion_repair_patch_runs (app_id, attempt_id, id, plan, input)
		select app_id, attempt_id, $4, $5::jsonb, $6::jsonb from deployment_promotion_receipts
		 where app_id=$1::uuid and attempt_id=$2 and request_hash=$3 and scope='default'
		on conflict (app_id, attempt_id, id) do update
		   set status='queued', input=excluded.input, result=null, publication=null, publication_expires_at=null
		 where promotion_repair_patch_runs.status='verified'
		   and promotion_repair_patch_runs.publication_expires_at <= now()`,
		receipt.AppID, receipt.AttemptID, receipt.RequestHash, plan.ID, data, payload)
	return err
}

func (s *PgStore) PromotionRepairPatch(ctx context.Context, receipt api.DeploymentPromotionReceipt, id string) (PromotionRepairPatchPlan, error) {
	var plan PromotionRepairPatchPlan
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		select plan || coalesce(result,'{}'::jsonb) || jsonb_build_object(
		  'status', status, 'publication_expires_at', case when publication_expires_at > now() then publication_expires_at end)
		  from promotion_repair_patch_runs where app_id=$1::uuid and attempt_id=$2 and id=$3`,
		receipt.AppID, receipt.AttemptID, id).Scan(&raw)
	if err != nil {
		return plan, mapErr(err)
	}
	err = json.Unmarshal(raw, &plan)
	return plan, err
}

func (s *PgStore) ClaimPromotionRepairPatch(ctx context.Context) (PromotionRepairPatchClaim, error) {
	var claim PromotionRepairPatchClaim
	var plan, input []byte
	err := s.pool.QueryRow(ctx, `
		with due as (
		  select app_id, attempt_id, id from promotion_repair_patch_runs
		   where status in ('queued','running') and (lease_until is null or lease_until <= now())
		   order by created_at, id limit 1 for update skip locked
		)
		update promotion_repair_patch_runs r set status='running', lease_until=clock_timestamp()+interval '7 minutes'
		  from due where (r.app_id,r.attempt_id,r.id)=(due.app_id,due.attempt_id,due.id)
		returning r.plan,r.input,r.lease_until`).Scan(&plan, &input, &claim.LeaseUntil)
	if err != nil {
		return claim, mapErr(err)
	}
	return claim, errors.Join(json.Unmarshal(plan, &claim.Plan), json.Unmarshal(input, &claim.Input))
}

func (s *PgStore) FinishPromotionRepairPatch(ctx context.Context, claim PromotionRepairPatchClaim, result api.PromotionRepairPatchRun, changes []repairpatch.Change) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var publication []byte
	if result.Status == "verified" && len(changes) > 0 {
		publication, err = json.Marshal(RepairPatchPublication{Patch: claim.Input.Patch, Changes: changes})
		if err != nil {
			return err
		}
	}
	tag, err := s.pool.Exec(ctx, `
		update promotion_repair_patch_runs set status=$4, result=$5::jsonb, input=null, lease_until=null,
		  publication=$7::jsonb, publication_expires_at=case when $7::jsonb is not null then now() + interval '7 days' end
		 where app_id=$1::uuid and attempt_id=$2 and id=$3 and status='running' and lease_until=$6 and lease_until > now()`,
		claim.Plan.AppID, claim.Plan.PromotionAttempt, claim.Plan.ID, result.Status, raw, claim.LeaseUntil, publication)
	if err != nil {
		return fmt.Errorf("finish repair patch run: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *PgStore) ReadRepairPatchPublication(ctx context.Context, receipt api.DeploymentPromotionReceipt, id string) (RepairPatchPublication, error) {
	var publication RepairPatchPublication
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		select publication from promotion_repair_patch_runs
		where app_id=$1::uuid and attempt_id=$2 and id=$3 and status='verified'
		  and publication_expires_at > now() and publication is not null`,
		receipt.AppID, receipt.AttemptID, id).Scan(&raw)
	if err != nil {
		return publication, mapErr(err)
	}
	err = json.Unmarshal(raw, &publication)
	return publication, err
}

func (s *PgStore) PurgeExpiredRepairPatchPublications(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		with expired as (
		  select app_id, attempt_id, id from promotion_repair_patch_runs
		    where publication is not null and publication_expires_at <= now()
		    order by publication_expires_at limit 32 for update skip locked
		)
		update promotion_repair_patch_runs r set publication=null
		  from expired where (r.app_id,r.attempt_id,r.id)=(expired.app_id,expired.attempt_id,expired.id)`)
	return mapErr(err)
}
