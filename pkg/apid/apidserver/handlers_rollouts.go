// handlers_rollouts.go — apid handler for the operator manual
// rollout-recovery surface (issue #976 / ADR-122 / SAFE-RELEASES-R).
//
// Route (registered in server.go::handler):
//
//	POST /v1/apps/{slug}/rollouts/recover
//
// Body:
//
//	{"action": "advance"|"promote"|"abort",
//	 "reason": "<operator-supplied text>" }
//
// Response:
//
//	200 RolloutTransitionResponse{Deployment, AuditID}
//
// Trust model
//
//   - Plan-gate mirrors updateDeploymentTraffic / rollbackApp —
//     traffic-split recovery is Pro+ only
//     (acct.Plan.TrafficSplitAllowed()). Hobby / Free operators
//     running the CLI get a 403 plan_traffic_split_not_allowed
//     before the handler touches the store.
//
//   - State-machine guards run inside store.RecoverRollout so a
//     concurrent canary_progression tick or alert-driven action
//     executor can't interleave a partial state. The handler
//     translates the closed-set errors (ErrInvalidRecoverAction,
//     ErrRolloutNotStuck, ErrRolloutStateInvalid) to the canonical
//     422/409 problem shapes.
//
//   - Audit emit is best-effort after the deployment stamp
//     commits; the store writes the deployment_audit row inside
//     the same tx as the deployment stamp, so the audit chain is
//     always consistent with the deployment row. The handler's
//     post-write audit.Emit logs the operator's actor to the
//     events stream so SOC 2 / GDPR auditors can re-derive who
//     tripped the recovery.

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

type exactDeploymentRolloutRecoverer interface {
	RecoverRolloutForDeployment(ctx context.Context, appID, deploymentID, expectedPredecessorID, action, reason string) (state.Deployment, int64, error)
}

// recoverRollout is the handler body mounted at
// POST /v1/apps/{slug}/rollouts/recover.
//
// Phase order:
//
//  1. Plan-gate (Pro+ only) — same posture as
//     updateDeploymentTraffic. 403 plan_traffic_split_not_allowed.
//  2. Decode body — 400 malformed.
//  3. Action closed-set — 422 invalid_recover_action.
//  4. loadApp — 404 no such app, 403 cross-account.
//  5. Reason trim — empty is legal (the operator might want to
//     trip a default reason; the meterd audit row records "").
//  6. store.RecoverRollout — atomic-tx with state-machine guards
//     (advance/promote/abort). Returns refreshed Deployment +
//     audit row id.
//  7. s.audit.Emit — best-effort events stream side-channel.
//  8. 200 RolloutTransitionResponse.
func (s *server) recoverRollout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	// (2) Decode body.
	var req api.RecoverRolloutRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	// (3) Action closed-set. The store re-validates; this is
	// the primary gate so the operator's 422 surfaces
	// without a Postgres round-trip.
	if !api.AllowedRecoverRolloutAction(req.Action) {
		api.WriteProblem(w, api.ErrInvalidRecoverAction(req.Action))
		return
	}
	// (4) loadApp — IDOR-safe lookup (404 unknown, 403
	// cross-account). This follows request-shape validation so
	// malformed/unknown actions have deterministic client errors
	// even when the slug is stale.
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if req.ComparisonAbort != nil {
		if !api.ValidComparisonCanaryAbortRequest(req) || len(r.Header.Values(api.ServiceAbortAttemptHeader)) != 0 {
			api.WriteProblem(w, api.ErrValidation("comparison recovery requires an exact reviewed canary abort and a valid reason"))
			return
		}
	}
	// (5) Reason trim (allow empty). The cap is in BYTES, not characters —
	// it stands in for a Postgres column width. Cutting with a byte slice
	// would split a multi-byte rune and produce invalid UTF-8, which the
	// text and jsonb writes downstream both reject (SQLSTATE 22021 / 22P02),
	// rolling back the recovery this endpoint exists to perform.
	req.Reason = safetext.Truncate(req.Reason, api.AuditReasonMaxBytes)
	if req.ExpectedReview != nil && (req.DeploymentID == "" || req.ExpectedPredecessorDeploymentID == "" || req.Action != "abort") {
		api.WriteProblem(w, api.ErrValidation("reviewed recovery requires exact abort selectors"))
		return
	}
	if req.ExpectedStep != nil && (*req.ExpectedStep < 0 || req.Action == "abort" || req.DeploymentID != "" || req.ExpectedPredecessorDeploymentID != "") {
		api.WriteProblem(w, api.ErrValidation("expected_step must be non-negative and applies only to advance and promote"))
		return
	}
	attempt, problem := s.serviceAbortAttempt(r.Context(), r, app, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	checkedRequest := r
	if attempt != "" {
		checkedRequest = r.WithContext(state.ContextWithServiceAbortAttempt(r.Context(), attempt))
	}
	// ADR-20261020085706: advance and promote cannot skip an approval wait.
	if p := s.recoverRolloutApprovalProblem(r, app, req.Action); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if req.ComparisonAbort != nil {
		checkedRequest = checkedRequest.WithContext(state.ContextWithComparisonCanaryAbort(checkedRequest.Context(), req))
	}
	if req.DeploymentID != "" || req.ExpectedPredecessorDeploymentID != "" {
		s.recoverPinnedCanaryRollout(w, checkedRequest, acct, app, req, nil)
		return
	}
	if req.ExpectedStep != nil {
		if problem := s.recoverRolloutStepProblem(r.Context(), app, *req.ExpectedStep); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if !acct.Plan.TrafficSplitAllowed() {
		api.WriteProblem(w, api.ErrPlanTrafficSplitNotAllowed(acct.Plan))
		return
	}
	if (api.ApiContractDiffEnabled() || s.durable.ValidatorReleaseGateEnabled) && (req.Action == "promote" || req.Action == "advance") {
		rows, readErr := s.store.LiveDeployments(r.Context(), app.ID)
		if readErr != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read rollout contract target"))
			return
		}
		var selected state.Deployment
		for _, d := range rows {
			rollout := state.NormalizeRolloutState(d.RolloutState)
			if (rollout == "pending" || rollout == "rolling_out") && (selected.ID == "" || d.CreatedAt.After(selected.CreatedAt)) {
				selected = d
			}
		}
		if selected.ID != "" {
			contractCtx, problem := s.contractTrafficContext(r.Context(), app, selected)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			r = r.WithContext(contractCtx)
		}
	}
	// (6) Atomic-tx recovery, recording a person's request as a manual
	// decision (ADR-1447).
	// A route guard whose capability is not released for the account cannot
	// hold an advance or promote (ADR-20261028110044).
	updated, auditID, err := s.recoverRolloutRecordingDecision(r, app, req, s.routeGuardRelease(acct, app))
	if err != nil {
		if problem := routeRemovalBlockedProblem(err); problem != nil {
			api.WriteProblem(w, problem)
			return
		}

		var profileBlocked *state.ProfileGateBlockedError
		var routeBlocked *state.RouteGateBlockedError
		var healthBlocked *state.RouteHealthBlockedError
		switch {
		case state.IsBindingReleaseRequired(err):
			api.WriteProblem(w, bindingReleaseRequiredProblem())
		case errors.As(err, &healthBlocked):
			s.routeHealthError(w, err)
		case errors.As(err, &profileBlocked):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProfileGateBlocked, "Canary profiling gate held", profileBlocked.Decision.Reason))
		case errors.As(err, &routeBlocked):
			s.canaryRouteGateError(w, err)
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no active rollout for this app")
		case errors.Is(err, state.ErrInvalidRecoverAction):
			// Defence-in-depth — the closed-set check above is
			// the primary gate, but a programmatic caller
			// bypassing the handler gets the same 422.
			api.WriteProblem(w, api.ErrInvalidRecoverAction(req.Action))
		case errors.Is(err, state.ErrComparisonCanaryHeld):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "comparison_canary_held", "Comparison canary held", err.Error()))
		case errors.Is(err, state.ErrRolloutNotStuck):
			api.WriteProblem(w, api.ErrRolloutNotStuck())
		case errors.Is(err, state.ErrRolloutStateInvalid):
			api.WriteProblem(w, api.ErrRolloutStateInvalid(updated.RolloutState))
		case errors.Is(err, state.ErrRolloutAmbiguous):
			api.WriteProblem(w, api.ErrRolloutAmbiguous())
		default:
			writeCustomerInternalProblem(w, r, s.log, "recover rollout",
				"Gregale could not recover this rollout.",
				"Retry the request in a moment; if it continues, contact support.", err)
		}
		return
	}
	// (7) Audit emit (events stream). The store already wrote
	// the deployment_audit row inside the same tx; this is the
	// events-stream side-channel so SOC 2 / GDPR auditors can
	// re-derive the post-recovery state via the unified events
	// feed. Best-effort: a failure is logged-and-continued.
	if s.audit != nil {
		s.audit.Emit(r.Context(), "deployment.rollout_recovered", &acct.ID, map[string]any{
			"app":              app.ID,
			"deployment":       updated.ID,
			"action":           req.Action,
			"reason":           req.Reason,
			"deployment_audit": auditID,
			"actor":            acct.ID,
		})
	}
	status := http.StatusOK
	if state.IsServiceRollout(updated) && updated.ServiceRolloutHandoff.ActiveAbort() {
		status = http.StatusAccepted
		if s.notif != nil {
			payload, _ := json.Marshal(map[string]any{
				"kind": "service_rollout_abort", "status": string(updated.Status),
				"app_id": app.ID, "deployment_id": updated.ID,
			})
			if err := s.notif.Notify(r.Context(), db.NotifyDeploymentChanged, string(payload)); err != nil {
				s.log.Warn("apid: notify service rollout abort failed", "app", app.ID, "deployment", updated.ID, "err", err)
			}
		}
	}
	// (8) RolloutTransitionResponse. A service abort is asynchronous and
	// therefore returns 202 while its durable handoff remains rolling_out.
	// audit id on the operator's terminal.
	writeJSON(w, status, api.RolloutTransitionResponse{
		Deployment: s.deploymentResponse(r.Context(), updated, app),
		AuditID:    int64ToAuditIDString(auditID),
	})
}

// recoverDeploymentRollout is the loopback-only exact-target recovery path
// used by meterd's circuit breaker. It checks both the candidate and the
// predecessor observed by the health decision inside the store transaction.
func (s *server) recoverDeploymentRollout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !acct.Plan.TrafficSplitAllowed() {
		api.WriteProblem(w, api.ErrPlanTrafficSplitNotAllowed(acct.Plan))
		return
	}
	var req api.RecoverDeploymentRolloutRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.Action != "abort" || req.ExpectedPredecessorDeploymentID == "" {
		api.WriteProblem(w, api.ErrInvalidRecoverAction(req.Action))
		return
	}
	d, err := s.store.DeploymentByID(r.Context(), r.PathValue("id"))
	if err != nil {
		s.internalSafeDeployLookupError(w, r, err, "deployment")
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return
	}
	decision, err := release.WorkerDecision(req.Decision, api.RolloutDecisionAbort)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid rollout decision", err.Error()))
		return
	}
	s.recoverPinnedCanaryRollout(w, r, acct, app, api.RecoverRolloutRequest{
		Action: req.Action, Reason: req.Reason, DeploymentID: d.ID,
		ExpectedPredecessorDeploymentID: req.ExpectedPredecessorDeploymentID,
	}, decision)
}

// int64ToAuditIDString renders the deployment_audit id the
// store returned into the JSON-safe string the wire DTO
// expects (RolloutTransitionResponse.AuditID). Caller can echo
// this on the operator's terminal as `audit_id=…`. Kept as a
// helper so the json:"audit_id" field stays `string` (wire
// stable across the Go → JS / Go → Python SDK round-trips —
// JSON number → int64 → BigInt drift is a known footgun).
func int64ToAuditIDString(id int64) string {
	if id == 0 {
		return ""
	}
	const digits = "0123456789"
	if id < 0 {
		// Should be unreachable (identity column), but
		// render a stable sentinel so the CLI surfaces the
		// anomaly instead of a silent zero.
		return "invalid"
	}
	var buf [20]byte
	i := len(buf)
	for id > 0 {
		i--
		buf[i] = digits[id%10]
		id /= 10
	}
	return string(buf[i:])
}

// recoverRolloutRecordingDecision runs the app-level recovery. A person's
// request records advance_manual or abort_manual against the in-flight
// candidate; meterd's mirror-drift abort on the internal route records none.
// guards carries which route guards may hold the recovery.
func (s *server) recoverRolloutRecordingDecision(r *http.Request, app state.App, req api.RecoverRolloutRequest, guards state.RouteGuardRelease) (state.Deployment, int64, error) {
	decisions, ok := s.store.(state.RolloutDecisionStore)
	if isInternalSafeDeployRequest(r) {
		ctx := state.WithRolloutRecoveryActor(state.WithRouteGuardRelease(r.Context(), guards), state.RolloutRecoveryActorSafeDeploy)
		return s.store.RecoverRollout(ctx, app.ID, req.Action, req.Reason)
	}
	if !ok {
		return s.store.RecoverRollout(state.WithRouteGuardRelease(r.Context(), guards), app.ID, req.Action, req.Reason)
	}
	var decision json.RawMessage
	if rows, err := s.store.LiveDeployments(r.Context(), app.ID); err == nil {
		var candidate state.Deployment
		for _, d := range rows {
			rollout := state.NormalizeRolloutState(d.RolloutState)
			if (rollout == "pending" || rollout == "rolling_out") && (candidate.ID == "" || d.CreatedAt.After(candidate.CreatedAt)) {
				candidate = d
			}
		}
		if candidate.ID != "" {
			decision = release.ManualDecision(release.RecoveryRule(req.Action), candidate, time.Now())
		}
	}
	return decisions.RecoverRolloutWithDecision(state.WithRouteGuardRelease(r.Context(), guards), app.ID, req.Action, req.Reason, decision)
}
