package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrRollbackVerificationChanged = errors.New("state: rollback verification does not match the retained promotion failure")

type rollbackVerificationKey struct{}
type rollbackVerificationSource struct {
	attempt            string
	comparison         string
	restoreLastPassing bool
}

func ContextWithRollbackVerification(ctx context.Context, attempt string, restoreLastPassing bool) context.Context {
	return context.WithValue(ctx, rollbackVerificationKey{}, rollbackVerificationSource{attempt: attempt, restoreLastPassing: restoreLastPassing})
}

func ContextWithComparisonRollbackVerification(ctx context.Context, attempt, comparison string) context.Context {
	return context.WithValue(ctx, rollbackVerificationKey{}, rollbackVerificationSource{attempt: attempt, comparison: comparison})
}

func rollbackVerificationFrom(ctx context.Context) rollbackVerificationSource {
	source, _ := ctx.Value(rollbackVerificationKey{}).(rollbackVerificationSource)
	return source
}

func bindRollbackVerification(ctx context.Context, tx sqlc.DBTX, op *api.RollbackOperation, selected rollbackVerificationSource) error {
	if op.Scope != api.DefaultEnvScope || op.Service || !api.ValidDeploymentAttemptID(selected.attempt) {
		return ErrRollbackVerificationChanged
	}
	source, err := readPromotionReceipt(ctx, tx, op.AppID, selected.attempt)
	if errors.Is(err, ErrNotFound) {
		return ErrRollbackVerificationChanged
	}
	if err != nil {
		return err
	}
	path := source.RollbackVerificationPath()
	if selected.comparison != "" {
		path = source.ComparisonRollbackVerificationPath(selected.comparison)
		check, err := readIncidentRepairCheck(ctx, tx, op.AppID, selected.attempt)
		if errors.Is(err, ErrNotFound) {
			return ErrRollbackVerificationChanged
		}
		if err != nil {
			return err
		}
		if !check.Target.Valid() || check.Target.FromComparison != selected.comparison ||
			check.Path != path || selected.restoreLastPassing {
			return ErrRollbackVerificationChanged
		}
	}
	if path == "" || !sameDeploymentID(source.DeploymentID, op.CurrentDeploymentID) {
		return ErrRollbackVerificationChanged
	}
	if selected.restoreLastPassing {
		proof, err := source.PromotionFailure(op.AppID, selected.attempt)
		if err != nil {
			return ErrRollbackVerificationChanged
		}
		result := productionregression.FindRetained(ctx, source, proof, func(ctx context.Context, id string) (*api.ReleasePromotionEvidence, error) {
			r, err := latestDefaultDeploymentPromotion(ctx, tx, op.AppID, id)
			if errors.Is(err, ErrNotFound) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			return &api.ReleasePromotionEvidence{AttemptID: r.AttemptID, AcceptedAt: r.AcceptedAt,
				PredecessorDeploymentID: r.ExpectedServingDeploymentID, Verification: r.ServingVerification}, nil
		})
		target := result.RollbackTarget()
		if target == nil || !sameDeploymentID(target.DeploymentID, op.TargetDeploymentID) {
			return ErrRollbackVerificationChanged
		}
	} else if !sameDeploymentID(source.ExpectedServingDeploymentID, op.TargetDeploymentID) {
		return ErrRollbackVerificationChanged
	}
	op.PromotionAttemptID, op.VerificationPath = source.AttemptID, path
	op.ComparisonID, op.RestoreLastPassing = selected.comparison, selected.restoreLastPassing
	return nil
}

func scheduleRollbackCheck(ctx context.Context, tx sqlc.DBTX, id string) error {
	_, err := tx.Exec(ctx, `
		update deployment_rollback_operations set production_verify_after=clock_timestamp()
		where id=$1::uuid`, id)
	return err
}

type RollbackCheckClaim struct {
	OperationID string
	AppID       string
	TargetID    string
	Path        string
	CompletedAt time.Time
	LeaseUntil  time.Time
}

type RollbackCheckStore interface {
	ClaimRollbackChecks(context.Context, int) ([]RollbackCheckClaim, error)
	CompleteRollbackCheck(context.Context, RollbackCheckClaim, api.PromotionServingVerification) error
}

// PromotionRollbackReader recovers the checked operation for the precise
// default-scope cutover and its captured predecessor.
type PromotionRollbackReader interface {
	LatestPromotionRollback(ctx context.Context, appID, candidateID, predecessorID, attemptID string) (api.RollbackOperation, error)
}

func (s *PgStore) LatestPromotionRollback(ctx context.Context, appID, candidateID, predecessorID, attemptID string) (api.RollbackOperation, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT receipt
		  FROM deployment_rollback_operations
		 WHERE app_id = $1::uuid AND current_deployment_id = $2::uuid AND target_deployment_id = $3::uuid
		   AND scope = 'default' AND receipt ? 'promotion_attempt_id' AND receipt->>'promotion_attempt_id' = $4
		   AND COALESCE(receipt->>'comparison_id', '') = ''
		   AND receipt->>'restore_last_passing' IS DISTINCT FROM 'true'
		 ORDER BY updated_at DESC, id DESC
		 LIMIT 1`, appID, candidateID, predecessorID, attemptID).Scan(&raw)
	return decodeCheckedRollback(raw, err)
}

func (m *MemStore) LatestPromotionRollback(_ context.Context, appID, candidateID, predecessorID, attemptID string) (api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest api.RollbackOperation
	for _, op := range m.checkedRollbacks {
		if op.AppID != appID || op.Scope != api.DefaultEnvScope || op.CurrentDeploymentID != candidateID ||
			op.TargetDeploymentID != predecessorID || op.PromotionAttemptID != attemptID || op.ComparisonID != "" || op.RestoreLastPassing {
			continue
		}
		if latest.ID == "" || op.UpdatedAt.After(latest.UpdatedAt) || (op.UpdatedAt.Equal(latest.UpdatedAt) && op.ID > latest.ID) {
			latest = op
		}
	}
	if latest.ID == "" {
		return latest, ErrNotFound
	}
	return cloneRollback(latest), nil
}

func (s *PgStore) ClaimRollbackChecks(ctx context.Context, limit int) ([]RollbackCheckClaim, error) {
	rows, err := s.pool.Query(ctx, `
		with due as (
			select id from deployment_rollback_operations
			where status='complete' and production_verify_after <= now() and not (receipt ? 'verification')
			order by production_verify_after, id
			limit $1 for update skip locked
		)
		update deployment_rollback_operations r
		set production_verify_after=now()+interval '45 seconds'
		from due where r.id=due.id
		returning r.id::text, r.app_id::text, r.target_deployment_id::text,
		          r.receipt->>'verification_path', (r.receipt->>'completed_at')::timestamptz,
		          r.production_verify_after`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []RollbackCheckClaim
	for rows.Next() {
		var claim RollbackCheckClaim
		if err := rows.Scan(&claim.OperationID, &claim.AppID, &claim.TargetID, &claim.Path, &claim.CompletedAt, &claim.LeaseUntil); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (s *PgStore) CompleteRollbackCheck(ctx context.Context, claim RollbackCheckClaim, proof api.PromotionServingVerification) error {
	if !proof.MatchesExpectedDeployment(claim.TargetID) || proof.CheckedAt.Before(claim.CompletedAt) ||
		proof.Status == api.PromotionServingPending {
		return ErrInvalidArgument
	}
	raw, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		update deployment_rollback_operations
		set production_verify_after=null, receipt=jsonb_set(receipt, '{serving_verification}', $5::jsonb)
		where id=$1::uuid and app_id=$2::uuid and target_deployment_id=$3::uuid and status='complete'
		  and production_verify_after=$4 and production_verify_after > clock_timestamp()
		  and receipt->'serving_verification'->>'status'='pending'`,
		claim.OperationID, claim.AppID, claim.TargetID, claim.LeaseUntil, raw)
	return err
}
