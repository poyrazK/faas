package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) preparedRollbackProbesAvailable() bool {
	_, ok := s.routeProbes.(routeProbeStatusSender)
	return ok && s.routeProbes.Configured() && s.notif != nil
}

// The gateway sends a challenge-bound GET to the named deployment even
// while its traffic weight is zero. Only attributed responses count.
func (s *server) probePreparedRollback(ctx context.Context, app state.App, op api.RollbackOperation) ([]api.DatabaseSwitchProbe, string) {
	if !s.preparedRollbackProbesAvailable() {
		return nil, "rollback_pre_cutover_unavailable"
	}
	sender := s.routeProbes.(routeProbeStatusSender)
	token, err := s.preparedRollbackChallenge(ctx, op.Scope, op.AppID, op.TargetDeploymentID)
	if err != nil {
		return nil, "rollback_pre_cutover_unavailable"
	}
	var probes []api.DatabaseSwitchProbe
	for _, path := range op.VerificationPaths {
		start := time.Now()
		code, attributed, err := sender.ProbeStatus(ctx, app.Slug, op.TargetDeploymentID, token, http.MethodGet, path)
		p := api.DatabaseSwitchProbe{Path: path, Status: api.PromotionServingUnavailable, DurationMS: time.Since(start).Milliseconds(), CheckedAt: time.Now().UTC()}
		if err != nil || ctx.Err() != nil || !attributed || code < 200 || code > 599 {
			return append(probes, p), "rollback_pre_cutover_unavailable"
		}
		p.HTTPStatus, p.ObservedDeploymentID = code, op.TargetDeploymentID
		if code >= 300 {
			p.Status = api.PromotionServingFailed
			return append(probes, p), "rollback_pre_cutover_http_error"
		}
		p.Status = api.PromotionServingVerified
		probes = append(probes, p)
	}
	return probes, ""
}

// Save the result first. The next sweep repeats the normal release gates
// and commits only a still-current, passing receipt under the routing lock.
func (s *server) checkPreparedRollback(ctx context.Context, store state.CheckedRollbackStore, app state.App, target state.Deployment, op api.RollbackOperation) error {
	if target.Status != state.DeployLive || target.TrafficPercent != 0 || target.DeletedAt != nil || !slices.Equal(state.RollbackHealthPaths(app), op.VerificationPaths) || len(op.VerificationPaths) == 0 {
		return store.UpdateCheckedRollback(ctx, op, "failed", "rollback_pre_cutover_changed", nil)
	}
	claimed, err := state.StartRollbackPreCutover(ctx, store, app.AccountID, op)
	if errors.Is(err, state.ErrCheckedRollbackChanged) {
		return nil
	}
	if err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, api.RollbackProbeRoundTimeout(len(claimed.VerificationPaths)))
	probes, code := s.probePreparedRollback(probeCtx, app, claimed)
	if probeCtx.Err() != nil {
		code = "rollback_pre_cutover_timeout"
	}
	cancel()
	if err = state.FinishRollbackPreCutover(ctx, store, claimed, probes, code); errors.Is(err, state.ErrCheckedRollbackChanged) {
		return nil
	}
	return err
}
