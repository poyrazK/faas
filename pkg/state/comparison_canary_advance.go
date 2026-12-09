package state

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func recordComparisonCanaryAdvance(ctx context.Context, tx pgx.Tx, updated Deployment, auditID int64, guard api.ComparisonCanaryAdvanceGuard) error {
	if updated.CanaryStepStartedAt == nil || updated.CanaryStep <= guard.Step || updated.TrafficPercent != guard.NextTrafficPercent || auditID <= 0 {
		return ErrComparisonCanaryStageChanged
	}
	receipt := api.ComparisonCanaryAdvanceReceipt{
		ComparisonCanaryAdvanceGuard: guard, AppID: updated.AppID, DeploymentID: updated.ID,
		AuditID: strconv.FormatInt(auditID, 10), CommittedAt: *updated.CanaryStepStartedAt,
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().RecordComparisonCanaryAdvance(ctx, tx, sqlc.RecordComparisonCanaryAdvanceParams{
		Receipt: raw, AppID: mustPgUUID(updated.AppID), DeploymentID: mustPgUUID(updated.ID),
		AttemptID: guard.PromotionAttemptID, Step: int32(guard.Step),
	})
	if err == nil && rows != 1 {
		return ErrComparisonCanaryStageChanged
	}
	return err
}
