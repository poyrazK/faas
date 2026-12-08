package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrComparisonCanaryHeld = errors.New("the comparison GET has not passed on the canary")

type ComparisonCanaryStore interface {
	DeploymentPromotionReceiptStore
	SaveComparisonCanaryCheck(context.Context, PromotionCheckClaim, *api.ComparisonCanaryVerification, bool) (bool, error)
}

func comparisonCanaryRequested(ctx context.Context) bool {
	attempt, ok := ctx.Value(deploymentPromotionKey{}).(deploymentPromotionAttempt)
	return ok && (attempt.Request.ComparisonRepair != nil && attempt.Request.ComparisonRepair.Rollout == api.ReleaseAutomationBalanced ||
		attempt.Request.StagedPreviewRoute != nil && attempt.Request.StagedPreviewRoute.Rollout == api.ReleaseAutomationBalanced)
}

func stampComparisonCanary(ctx context.Context, tx pgx.Tx, receipt api.DeploymentPromotionReceipt, expiresAt time.Time) error {
	q := sqlc.New()
	now, err := q.RouteHealthClock(ctx, tx)
	if err != nil {
		return err
	}
	if !expiresAt.After(now.Time) {
		return ErrSafeReleaseLeaseUnavailable
	}
	ladder := BalancedStagedRollout()
	if err := q.StampScheduledCanaryStart(ctx, tx, sqlc.StampScheduledCanaryStartParams{
		ID: mustPgUUID(receipt.DeploymentID), CanaryPreset: ladder.Preset, CanaryTotalSteps: int32(ladder.TotalSteps), Now: now,
	}); err != nil {
		return err
	}
	return q.StampComparisonCanaryAttempt(ctx, tx, sqlc.StampComparisonCanaryAttemptParams{
		ID: mustPgUUID(receipt.DeploymentID), AttemptID: receipt.AttemptID,
	})
}

func enqueueComparisonCanary(ctx context.Context, tx sqlc.DBTX, receipt api.DeploymentPromotionReceipt, target api.ProductionRepairVerificationTarget, path string) error {
	if err := enqueueProductionRepairCheck(ctx, tx, receipt, target, path); err != nil {
		return err
	}
	return sqlc.New().InitComparisonCanaryCheck(ctx, tx, sqlc.InitComparisonCanaryCheckParams{
		AppID: mustPgUUID(receipt.AppID), AttemptID: receipt.AttemptID,
	})
}

// Check the persisted proof under the deployment lock, including when a
// person asks for a manual advance or promotion.
func checkComparisonCanaryAdvance(ctx context.Context, tx pgx.Tx, d Deployment) error {
	if d.CanaryPreset != api.ReleaseAutomationBalanced || d.CanaryStep != 0 {
		return nil
	}
	var stage struct {
		AttemptID string `json:"comparison_canary_attempt"`
	}
	if len(d.StageState) != 0 {
		if err := json.Unmarshal(d.StageState, &stage); err != nil {
			return fmt.Errorf("read comparison canary stage: %w", err)
		}
	}
	if stage.AttemptID == "" {
		return nil
	}
	receipt, err := readPromotionReceipt(ctx, tx, d.AppID, stage.AttemptID)
	if err != nil {
		return err
	}
	proofs := receipt.ServingVerification
	if receipt.DeploymentID != d.ID || proofs == nil || proofs.ComparisonCanary == nil {
		return ErrComparisonCanaryHeld
	}
	check := proofs.ComparisonCanary
	if check.Status != api.PromotionServingVerified || check.Candidate == nil ||
		!check.Candidate.VerifiesExpectedDeployment() || !check.Candidate.MatchesExpectedDeployment(d.ID) {
		return ErrComparisonCanaryHeld
	}
	return nil
}

func (s *PgStore) SaveComparisonCanaryCheck(ctx context.Context, claim PromotionCheckClaim, proof *api.ComparisonCanaryVerification, finished bool) (bool, error) {
	var raw []byte
	if proof != nil {
		var err error
		raw, err = json.Marshal(proof)
		if err != nil {
			return false, err
		}
	}
	if claim.StagedPreviewRoute {
		tag, err := s.pool.Exec(ctx, `
			update deployment_promotion_receipts
			set serving_verification = case when $3::jsonb is null then serving_verification
				else jsonb_set(serving_verification, '{comparison_canary}', $3::jsonb) end,
				production_verify_after = case when $4::boolean then null else clock_timestamp() + interval '5 seconds' end
			where app_id=$1::uuid and attempt_id=$2 and production_verify_after=$5 and production_verify_after > clock_timestamp()
			  and serving_verification ? 'staged_preview_check_id' and serving_verification ? 'comparison_canary'`,
			claim.AppID, claim.AttemptID, raw, finished, claim.LeaseUntil)
		return tag.RowsAffected() == 1, err
	}
	rows, err := sqlc.New().SaveComparisonCanaryCheck(ctx, s.pool, sqlc.SaveComparisonCanaryCheckParams{
		AppID: mustPgUUID(claim.AppID), AttemptID: claim.AttemptID, Proof: raw, Finished: finished,
		LeaseUntil: pgtype.Timestamptz{Time: claim.LeaseUntil, Valid: true},
	})
	return rows == 1, err
}
