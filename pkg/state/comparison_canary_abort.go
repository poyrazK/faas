package state

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrComparisonCanaryStageChanged = errors.New("the reviewed comparison rollout or its traffic changed")

var ErrComparisonCanaryAbortStale = ErrComparisonCanaryStageChanged

type comparisonCanaryAbortContextKey struct{}

func ContextWithComparisonCanaryAbort(ctx context.Context, req api.RecoverRolloutRequest) context.Context {
	return context.WithValue(ctx, comparisonCanaryAbortContextKey{}, req)
}

func comparisonCanaryAbortFrom(ctx context.Context) (api.RecoverRolloutRequest, bool) {
	req, ok := ctx.Value(comparisonCanaryAbortContextKey{}).(api.RecoverRolloutRequest)
	return req, ok && req.ComparisonAbort != nil
}

func checkComparisonCanaryAbort(ctx context.Context, tx pgx.Tx, dep Deployment, predecessor string, req api.RecoverRolloutRequest) error {
	if !sameDeploymentID(dep.ID, req.DeploymentID) || !sameDeploymentID(predecessor, req.ExpectedPredecessorDeploymentID) {
		return ErrComparisonCanaryStageChanged
	}
	return checkReviewedComparisonCanary(ctx, tx, dep, predecessor, *req.ComparisonAbort)
}

func checkReviewedComparisonCanary(ctx context.Context, tx pgx.Tx, dep Deployment, predecessor string, g api.ComparisonCanaryStage) error {
	if !g.Valid() || dep.Scope != api.DefaultEnvScope || dep.CanaryPreset != api.ReleaseAutomationBalanced ||
		dep.CanaryStep != g.Step || dep.CanaryTotalSteps <= g.Step || dep.TrafficPercent != g.TrafficPercent {
		return ErrComparisonCanaryStageChanged
	}
	var stage struct {
		AttemptID string `json:"comparison_canary_attempt"`
	}
	if json.Unmarshal(dep.StageState, &stage) != nil || stage.AttemptID != g.PromotionAttemptID {
		return ErrComparisonCanaryStageChanged
	}
	receipt, err := readPromotionReceipt(ctx, tx, dep.AppID, g.PromotionAttemptID)
	if errors.Is(err, ErrNotFound) {
		return ErrComparisonCanaryStageChanged
	}
	if err != nil {
		return err
	}
	if receipt.Scope != api.DefaultEnvScope || receipt.DeploymentID != dep.ID ||
		!sameDeploymentID(receipt.ExpectedServingDeploymentID, predecessor) ||
		receipt.ServingVerification == nil || receipt.ServingVerification.ComparisonCanary == nil ||
		receipt.ServingVerification.ComparisonAbort != nil {
		return ErrComparisonCanaryStageChanged
	}
	check, err := readIncidentRepairCheck(ctx, tx, dep.AppID, g.PromotionAttemptID)
	if errors.Is(err, ErrNotFound) {
		return ErrComparisonCanaryStageChanged
	}
	if err != nil {
		return err
	}
	if check.BalancedComparisonID() != g.ComparisonID || !api.ValidPreviewReviewPath(check.Path) {
		return ErrComparisonCanaryStageChanged
	}
	traffic, err := sqlc.New().LockComparisonCanaryAbortTraffic(ctx, tx, mustPgUUID(dep.AppID))
	if err != nil {
		return err
	}
	if len(traffic) != 2 {
		return ErrComparisonCanaryStageChanged
	}
	for _, row := range traffic {
		if row.DeploymentID != dep.ID && (!sameDeploymentID(row.DeploymentID, predecessor) ||
			int(row.TrafficPercent) != 100-g.TrafficPercent) {
			return ErrComparisonCanaryStageChanged
		}
	}
	return nil
}

func recordComparisonCanaryAbort(ctx context.Context, tx pgx.Tx, updated Deployment, auditID int64, req api.RecoverRolloutRequest) error {
	if updated.RolloutAbortedAt == nil || updated.RolloutState != "aborted" || updated.TrafficPercent != 0 || auditID <= 0 {
		return ErrComparisonCanaryAbortStale
	}
	predecessor, err := parsePgUUID(req.ExpectedPredecessorDeploymentID)
	if err != nil {
		return err
	}
	receipt, err := json.Marshal(api.ComparisonCanaryAbortReceipt{
		ComparisonCanaryAbortGuard: *req.ComparisonAbort,
		AppID:                      updated.AppID, DeploymentID: updated.ID, PredecessorDeploymentID: pgUUIDString(predecessor),
		Reason: normalizeRolloutReason(req.Reason), AuditID: strconv.FormatInt(auditID, 10),
		CommittedAt: *updated.RolloutAbortedAt, RestoredTrafficPercent: 100,
	})
	if err != nil {
		return err
	}
	rows, err := sqlc.New().RecordComparisonCanaryAbort(ctx, tx, sqlc.RecordComparisonCanaryAbortParams{
		AppID: mustPgUUID(updated.AppID), AttemptID: req.ComparisonAbort.PromotionAttemptID,
		DeploymentID: mustPgUUID(updated.ID), Receipt: receipt,
	})
	if err == nil && rows != 1 {
		return ErrComparisonCanaryAbortStale
	}
	return err
}
