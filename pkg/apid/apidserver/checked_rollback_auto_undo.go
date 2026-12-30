package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// This is a second, leased job. No probe or preflight runs under the routing
// lock. The store checks the lease and links the new operation atomically.
func (s *server) runRollbackAutoUndo(ctx context.Context, store state.RollbackHealthStore, claim state.RollbackHealthClaim) {
	source := claim.Operation
	auditDecision := func(status, code string) {
		if s.audit != nil {
			s.audit.Emit(ctx, "app.rollback.auto_undo_"+status, &claim.AccountID, map[string]any{"app_id": source.AppID, "operation_id": source.ID, "code": code})
		}
	}
	stop := func(code string) {
		if code == "" {
			code = "rollback_undo_unavailable"
		}
		if err := store.StopRollbackAutoUndo(ctx, claim, code); err != nil {
			if !errors.Is(err, state.ErrConflict) {
				logCustomerFailure(s.log, "record blocked automatic rollback undo", err)
			}
			return
		}
		auditDecision("blocked", code)
	}
	if !time.Now().Before(state.RollbackAutoUndoDeadline(source)) {
		stop("auto_undo_expired")
		return
	}
	app, err := s.store.AppByID(ctx, source.AppID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			stop("rollback_app_changed")
		} else {
			logCustomerFailure(s.log, "load app for automatic rollback undo", err)
		}
		return
	}
	if app.ID != source.AppID || app.AccountID != claim.AccountID || !slices.Equal(state.RollbackHealthPaths(app), source.VerificationPaths) {
		stop("rollback_app_changed")
		return
	}
	run := source.Verification.Current
	if run.ID != source.ID || run.Status != "failed" {
		stop("no_confirmed_5xx")
		return
	}
	req := api.RollbackRequest{TargetDeploymentID: &source.CurrentDeploymentID, ExpectedCurrentDeploymentID: &source.TargetDeploymentID,
		Reason: "Automatic undo of rollback " + source.ID, Verify: true, VerifyBeforeCutover: true, HealthPolicy: &source.Verification.Policy,
		VerifyLiveTraffic: source.LiveTraffic != nil, VerifyLatency: source.LiveTraffic != nil && source.LiveTraffic.VerifyLatency}
	if problem := s.requireRollbackHealth(app, &req); problem != nil {
		stop(problem.Code)
		return
	}

	// Confirm only the opted-in signal. A failing probe and a sustained
	// production budget breach never authorize each other.
	var status int
	var confirmation *state.RollbackTrafficObservation
	switch {
	case run.Code == "live_traffic_violated" && source.UndoOnLiveTrafficFailure,
		run.Code == "live_latency_violated" && source.UndoOnLatencyFailure:
		reader, ok := optional.As[state.RollbackTrafficReader](s.store)
		if !ok {
			stop("auto_undo_traffic_unavailable")
			return
		}
		o, err := reader.ObserveRollbackTraffic(ctx, source)
		if run.Code == "live_latency_violated" {
			result, confirmed, writeErr := store.FinishRollbackLatencyConfirmation(ctx, claim, o, err)
			if writeErr != nil {
				if !errors.Is(writeErr, state.ErrConflict) {
					logCustomerFailure(s.log, "record rollback latency confirmation", writeErr)
				}
				return
			}
			if !confirmed {
				if result.AutoUndoStatus != "pending" {
					auditDecision(result.AutoUndoStatus, result.AutoUndoCode)
				}
				return
			}
		} else if err != nil || !state.ConfirmRollbackTrafficFailure(source, o, time.Now()) {
			stop("auto_undo_traffic_not_confirmed")
			return
		}
		confirmation = &o
	case run.Code == "health_http_error" && source.UndoOnHealthFailure && len(run.Probes) > 0 && slices.Contains(source.VerificationPaths, run.Probes[len(run.Probes)-1].Path):
		probe := s.observeProductionPath(ctx, app, source.TargetDeploymentID, run.Probes[len(run.Probes)-1].Path)
		if probe.Status != api.PromotionServingFailed || !probe.MatchesExpectedDeployment(probe.ObservedDeploymentID) || probe.HTTPStatus < 500 || probe.HTTPStatus > 599 {
			stop("auto_undo_failure_not_reproduced")
			return
		}
		status = probe.HTTPStatus
	default:
		stop("auto_undo_failure_not_reproduced")
		return
	}
	// Use the manual undo preview and admission gates. No release
	// acknowledgement or database operation is inherited from the original.
	review, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		stop("rollback_undo_unavailable")
		return
	}
	_, verified, problem := s.inspectRollbackUndo(review, app, source, req)
	if problem != nil {
		stop(problem.Code)
		return
	}
	resource, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		logCustomerFailure(s.log, "load account for automatic rollback undo", err)
		return
	}
	if !resource.MayDeploy() {
		stop("account_deploy_blocked")
		return
	}
	ctx = state.WithAutomaticRollbackUndo(ctx, claim, verified)
	if confirmation != nil {
		ctx = state.WithRollbackTrafficConfirmation(ctx, *confirmation)
	}
	child, prepared, problem := s.prepareCheckedRollback(ctx, resource, app, req)
	if problem != nil {
		stop(problem.Code)
		return
	}
	s.notifyCheckedRollbackPreparation(ctx, app, child, prepared)
	if s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.auto_undo_started", &claim.AccountID, map[string]any{
			"app_id": app.ID, "operation_id": child.ID, "undo_of": source.ID, "original_audit_id": source.AuditID, "http_status": status, "trigger": run.Code,
		})
	}
}
