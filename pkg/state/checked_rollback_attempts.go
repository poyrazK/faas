package state

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var ErrRollbackAttemptAccepted = errors.New("rollback attempt already accepted; inspect its retained operation")
var ErrRollbackAttemptConflict = errors.New("rollback attempt belongs to a different request")

type checkedRollbackAttemptKey struct{}

// ContextWithCheckedRollbackAttempt attaches APID's validated attempt identity.
// CreateCheckedRollback commits the identity as its original operation UUID.
func ContextWithCheckedRollbackAttempt(ctx context.Context, attempt string) context.Context {
	return context.WithValue(ctx, checkedRollbackAttemptKey{}, attempt)
}
func checkedRollbackAttemptID(ctx context.Context) (string, error) {
	id, _ := ctx.Value(checkedRollbackAttemptKey{}).(string)
	if id == "" {
		return "", nil
	}
	if !api.ValidDeploymentAttemptID(id) {
		return "", ErrInvalidArgument
	}
	return uuid.MustParse(id).String(), nil
}
func checkedRollbackAttemptError(ctx context.Context, r api.RollbackOperation, app, target, current, reason string) error {
	source := rollbackVerificationFrom(ctx)
	proposed := api.RollbackRequest{TargetDeploymentID: &target, ExpectedCurrentDeploymentID: &current,
		CutoverWithinSeconds: cutoverWithin(ctx),
		Reason:               reason, PromotionAttemptID: source.attempt, RestoreLastPassing: source.restoreLastPassing, ComparisonID: source.comparison}
	if cfg, ok := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig); ok {
		proposed.Verify, proposed.HealthPolicy = true, &cfg.policy
		proposed.VerifyBeforeCutover = cfg.beforeCutover
		proposed.UndoOnHealthFailure = cfg.undoOnHealthFailure
		proposed.VerifyLiveTraffic, proposed.UndoOnLiveTrafficFailure = cfg.liveTraffic, cfg.undoOnTrafficFailure
		proposed.UndoOnLatencyFailure = cfg.undoOnLatencyFailure
		proposed.VerifyLatency = cfg.verifyLatency
		proposed.Progressive = cfg.progressive
		proposed.GuardRegressions = cfg.guardRegressions
		proposed.TrafficWindowSeconds = cfg.trafficWindowSeconds
	}
	if api.RollbackRequestHash(r.AppID, r.CheckedRequest()) != api.RollbackRequestHash(app, proposed) || r.Scope != api.DefaultEnvScope || r.Trigger != "" {
		return ErrRollbackAttemptConflict
	}
	return ErrRollbackAttemptAccepted
}

// The attempt contract is manual and default-scoped; worker rollback has a
// separate consumer-selection workflow.
func checkedRollbackAttemptMode(mode string) bool {
	return mode == "" || mode == api.ExecutionModeRequest || mode == api.ExecutionModeService
}
