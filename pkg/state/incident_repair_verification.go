package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type IncidentRepairCheck struct {
	StagedPreviewCheckID string                                 `json:"staged_preview_check_id,omitempty"`
	Target               api.ProductionRepairVerificationTarget `json:"target"`
	Path                 string                                 `json:"path"`
}

func (c IncidentRepairCheck) BalancedComparisonID() string {
	if c.StagedPreviewCheckID != "" {
		return c.StagedPreviewCheckID
	}
	if c.Target.Rollout == api.ReleaseAutomationBalanced && c.Target.Valid() {
		return c.Target.FromComparison
	}
	return ""
}

type PromotionCheckClaim struct {
	ComparisonCanary   bool
	StagedPreviewRoute bool
	Path               string
	Repair             *api.ProductionRepairVerificationTarget
	PredecessorID      string
	AppID              string
	AttemptID          string
	DeploymentID       string
	AcceptedAt         time.Time
	LeaseUntil         time.Time
}

type PromotionCheckStore interface {
	ReadIncidentRepairCheck(context.Context, string, string) (IncidentRepairCheck, error)
	ClaimPromotionChecks(context.Context, int) ([]PromotionCheckClaim, error)
	CompletePromotionCheck(context.Context, PromotionCheckClaim, api.PromotionServingVerification) error
}

type reviewedProductionCheckKey struct{}

func ContextWithReviewedProductionCheck(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, reviewedProductionCheckKey{}, path)
}

func enqueueReviewedProductionCheck(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, path, stagedCheckID, stagedComparisonURL string) error {
	_, err := tx.Exec(ctx, `
		update deployment_promotion_receipts
		set production_check_path=$3, production_verify_after=clock_timestamp(),
		    serving_verification=jsonb_build_object('production',
		      jsonb_build_object('status', 'pending', 'expected_deployment_id', deployment_id, 'checked_at', accepted_at)) ||
		      case when $4::text = '' then '{}'::jsonb else jsonb_build_object('staged_preview_check_id', $4::text) end ||
		      case when $5::text = '' then '{}'::jsonb else jsonb_build_object('staged_preview_comparison_url', $5::text) end
		where app_id=$1::uuid and attempt_id=$2`, receipt.AppID, receipt.AttemptID, path, stagedCheckID, stagedComparisonURL)
	return err
}

// enqueueIncidentRepairVerification runs under the traffic transaction's app
// lock. Lock the incident so a concurrent draft registration can't replace
// the approved head between selection and acceptance.
func enqueueIncidentRepairVerification(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, target api.ProductionRepairVerificationTarget) error {
	id, ok := api.RegressionIncidentKey(target.FromIncident)
	if !ok || !target.Valid() || receipt.Scope != api.DefaultEnvScope {
		return ErrReleaseReviewChanged
	}
	var route string
	var raw []byte
	err := tx.QueryRow(ctx, `
		select route, evidence from debug_regression_incidents
		where id=$1::uuid and app_id=$2::uuid for share`, id, receipt.AppID).Scan(&route, &raw)
	if err != nil {
		if errors.Is(mapErr(err), ErrNotFound) {
			return ErrReleaseReviewChanged
		}
		return err
	}
	var incident api.RegressionIncident
	if err := json.Unmarshal(raw, &incident); err != nil {
		return err
	}
	incident.Route = route
	path := incident.RollbackPath()
	registered := incident.Repair
	if path == "" || registered == nil || !api.ValidAgentRepository(registered.Repository) ||
		registered.PRNumber != target.PRNumber || registered.FixCommit != target.FixCommitSHA {
		return ErrReleaseReviewChanged
	}
	var exact bool
	err = tx.QueryRow(ctx, `
		select exists (
			select 1 from pr_preview_production_reviews p
			join apps a on a.id=p.app_id and a.account_id=p.account_id and a.org_id is not distinct from p.org_id
			where p.app_id=$1::uuid and p.candidate_deployment_id=$2::uuid
			  and lower(p.repository)=lower($3) and p.pr_number=$4
			  and p.preview_commit_sha=$5 and p.preview_verified_path=$6
			  and p.preview_verified_at is not null
		)`, receipt.AppID, receipt.DeploymentID, registered.Repository, target.PRNumber, target.FixCommitSHA, path).Scan(&exact)
	if err != nil {
		return err
	}
	if !exact {
		return ErrReleaseReviewChanged
	}
	return enqueueProductionRepairCheck(ctx, tx, receipt, target, path)
}

func enqueueProductionRepairCheck(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, target api.ProductionRepairVerificationTarget, path string) error {
	check, err := json.Marshal(IncidentRepairCheck{Target: target, Path: path})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		update deployment_promotion_receipts
		set incident_repair_check=$3::jsonb, incident_repair_verify_after=clock_timestamp(),
		    serving_verification=jsonb_build_object('repairs', jsonb_build_object($4::text,
		      jsonb_build_object('status', 'pending', 'expected_deployment_id', deployment_id, 'checked_at', accepted_at)))
		where app_id=$1::uuid and attempt_id=$2`, receipt.AppID, receipt.AttemptID, check, target.ProofKey())
	return err
}

func (s *PgStore) ReadIncidentRepairCheck(ctx context.Context, appID, attemptID string) (IncidentRepairCheck, error) {
	return readIncidentRepairCheck(ctx, s.pool, appID, attemptID)
}

func readIncidentRepairCheck(ctx context.Context, db sqlc.DBTX, appID, attemptID string) (IncidentRepairCheck, error) {
	var raw []byte
	var check IncidentRepairCheck
	err := db.QueryRow(ctx, `
		select coalesce(incident_repair_check, jsonb_build_object(
			'staged_preview_check_id', serving_verification->>'staged_preview_check_id', 'path', production_check_path))
		from deployment_promotion_receipts where app_id=$1::uuid and attempt_id=$2
		  and (incident_repair_check is not null or
		       (serving_verification ? 'staged_preview_check_id' and serving_verification ? 'comparison_canary'))`, appID, attemptID).Scan(&raw)
	if err != nil {
		return check, mapErr(err)
	}
	err = json.Unmarshal(raw, &check)
	return check, err
}

// A lease survives process exit and allows another verifier to retry.
func (s *PgStore) ClaimPromotionChecks(ctx context.Context, limit int) ([]PromotionCheckClaim, error) {
	rows, err := s.pool.Query(ctx, `
		with due as (
			select app_id, attempt_id from deployment_promotion_receipts
			where incident_repair_verify_after <= now() or production_verify_after <= now()
			order by least(incident_repair_verify_after, production_verify_after), app_id, attempt_id
			limit $1 for update skip locked
		)
		update deployment_promotion_receipts r
		set incident_repair_verify_after=case when r.incident_repair_verify_after is not null then now()+interval '45 seconds' end,
		    production_verify_after=case when r.production_verify_after is not null then now()+interval '45 seconds' end
		from due where r.app_id=due.app_id and r.attempt_id=due.attempt_id
		returning r.app_id::text, r.attempt_id, r.deployment_id::text, r.accepted_at,
		          least(r.incident_repair_verify_after, r.production_verify_after),
		          coalesce(r.production_check_path, r.incident_repair_check->>'path'),
		          r.incident_repair_check->'target', coalesce(r.expected_serving_deployment_id::text, ''),
		          coalesce(r.serving_verification ? 'staged_preview_check_id', false),
		          coalesce(r.serving_verification ? 'comparison_canary', false)`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []PromotionCheckClaim
	for rows.Next() {
		var claim PromotionCheckClaim
		var raw []byte
		if err := rows.Scan(&claim.AppID, &claim.AttemptID, &claim.DeploymentID, &claim.AcceptedAt, &claim.LeaseUntil, &claim.Path, &raw, &claim.PredecessorID, &claim.StagedPreviewRoute, &claim.ComparisonCanary); err != nil {
			return nil, err
		}
		if len(raw) != 0 {
			if err := json.Unmarshal(raw, &claim.Repair); err != nil {
				return nil, err
			}
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

// CompletePromotionCheck fences stale workers and replaces only the
// pending slot. Other serving proofs on this receipt remain immutable.
func (s *PgStore) CompletePromotionCheck(ctx context.Context, claim PromotionCheckClaim, result api.PromotionServingVerification) error {
	if !result.MatchesExpectedDeployment(claim.DeploymentID) ||
		result.CheckedAt.Before(claim.AcceptedAt) || result.Status == api.PromotionServingPending {
		return ErrInvalidArgument
	}
	slot := []string{"production"}
	if claim.Repair != nil {
		if !claim.Repair.QueuesVerification() || !claim.Repair.Valid() {
			return ErrInvalidArgument
		}
		slot = []string{"repairs", claim.Repair.ProofKey()}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	params := sqlc.CompleteProductionPromotionCheckParams{
		AppID: mustPgUUID(claim.AppID), AttemptID: claim.AttemptID, ProofSlot: slot, Proof: raw,
		LeaseUntil: pgtype.Timestamptz{Time: claim.LeaseUntil, Valid: true},
	}
	if claim.Repair != nil && claim.Repair.Rollout == api.ReleaseAutomationBalanced {
		return s.completeComparisonRolloutCheck(ctx, params, result)
	}
	_, err = sqlc.New().CompleteProductionPromotionCheck(ctx, s.pool, params)
	return err
}
