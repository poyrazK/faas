// handlers_canary.go — APID-owned automatic canary transitions
// (issue #976 / ADR-122).

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	canarycatalog "github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

const canaryProgressionActor = "meterd:canary_progression"

// advanceCanary handles a customer-requested step. meterd uses the same
// transition handler through advanceCanaryByWorker, which adds a durable
// worker-lease requirement.
func (s *server) advanceCanary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.advanceCanaryWithLeasePolicy(w, r, acct, false, nil)
}

// advanceCanaryByWorker is used only by meterd's loopback operator route. Its
// state transaction rechecks the durable lease and configured stage dwell
// before any persisted traffic advance.
func (s *server) advanceCanaryByWorker(w http.ResponseWriter, r *http.Request, acct state.Account) {
	r = r.WithContext(context.WithValue(r.Context(), bindingReleaseWorkerReadsKey{}, true))
	s.advanceCanaryWithLeasePolicy(w, r, acct, true, nil)
}

func (s *server) advanceCanaryWithLeasePolicy(w http.ResponseWriter, r *http.Request, acct state.Account, requireWorkerLease bool, claim *state.ComparisonAdvanceExecutionClaim) {
	if !acct.Plan.TrafficSplitAllowed() {
		api.WriteProblem(w, api.ErrPlanTrafficSplitNotAllowed(acct.Plan))
		return
	}
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	var req api.AdvanceCanaryRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if g := req.ComparisonAdvance; g != nil {
		if requireWorkerLease || req.ProfileGateRollback || req.ProfileGateOverride != nil || !g.Valid() ||
			req.ExpectedStep != g.Step || api.ComparisonAbortSameDeployment(g.PredecessorDeploymentID, d.ID) {
			api.WriteProblem(w, api.ErrValidation("comparison advancement requires an exact reviewed step and predecessor"))
			return
		}
		if _, ok := s.store.(state.ComparisonCanaryStore); !ok {
			api.WriteProblem(w, api.ErrCapacity("reviewed comparison advancement is unavailable"))
			return
		}
		if d.CanaryStep != g.Step || d.TrafficPercent != g.TrafficPercent || d.CanaryPreset != api.ReleaseAutomationBalanced ||
			(d.RolloutState != "pending" && d.RolloutState != "rolling_out") {
			api.WriteProblem(w, api.ComparisonCanaryAdvanceChanged())
			return
		}
	}
	decision, problem := advanceDecision(req, d, requireWorkerLease)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if recovery := req.CacheRecovery; recovery != nil {
		id, err := uuid.Parse(recovery.HoldID)
		if requireWorkerLease || err != nil || id == uuid.Nil ||
			(recovery.Action != api.CanaryCacheRecoveryRetry && recovery.Action != api.CanaryCacheRecoveryRefresh) {
			api.WriteProblem(w, api.ErrValidation("Cache recovery requires a current hold_id and an action of retry or regular_refresh."))
			return
		}
		recovery.HoldID = id.String()
	}
	current, next, problem := s.canaryStagesForAdvance(d, req.ExpectedStep)
	if problem == nil && requireWorkerLease {
		problem = release.AudienceAdvanceProblem(current, req.Decision)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// ADR-20261020085706: the release waits in its stage until approved.
	if p := s.releaseApprovalAdvanceProblem(r, app, d, req.ExpectedStep, requireWorkerLease); p != nil {
		api.WriteProblem(w, p)
		return
	}
	advancer, ok := s.store.(state.CanaryAdvancer)
	if !ok {
		writeCustomerInternalProblem(w, r, s.log, "advance canary",
			"Gregale could not advance this canary rollout.",
			"Retry the request in a moment; if it continues, contact support.", errors.New("configured store does not support atomic canary transitions"))
		return
	}
	actor := canaryProgressionActor
	if !requireWorkerLease {
		actor = "account:" + acct.ID
	}
	if claim != nil {
		actor = "account:" + claim.Approval.DecidedBy
	}
	audit, err := canaryAdvanceAudit(d, app, acct, req.ExpectedStep, next, actor)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "prepare canary audit",
			"Gregale could not advance this canary rollout.",
			"Retry the request in a moment; if it continues, contact support.", err)
		return
	}
	audit.Data = state.WithAuditDecision(audit.Data, decision)
	profileIntent, problem := s.profileGateAdvanceIntent(r, acct, app, d, req, requireWorkerLease, next.Percent)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Route guards run only where their capability is released
	// (ADR-20261028110044).
	if g := req.ComparisonAdvance; g != nil && profileIntent != g.NextTrafficPercent {
		api.WriteProblem(w, api.ComparisonCanaryAdvanceChanged())
		return
	}
	guards := s.routeGuardRelease(acct, app)
	// Best-effort and report-only: an unconfigured app gets observed critical
	// routes before its first stage advances (ADR-844).
	if guards.Health {
		s.seedDefaultRouteHealthGate(r.Context(), acct, app, d)
	}
	var profileDecision api.ProfileCanaryGateDecision
	// An idle app's later stages advance without their dwell: the worker's
	// record must itself show the app idle since before the rollout began
	// (ADR-1321 amendment 1), and APID checks it rather than trusting a flag.
	idleSkip := requireWorkerLease && d.RolloutStartedAt != nil &&
		api.IdleAppRolloutDecision(req.Decision, req.ExpectedStep, *d.RolloutStartedAt)
	var gateDecision api.RouteGateDecision
	var healthDecision api.RouteHealthDecision
	var updated state.Deployment
	var auditID int64
	var eventLoss *api.EventLossPromotionReport
	if profileIntent == 100 && state.IsProductionScope(d.Scope) {
		ctx, report := state.WithStoredEventLossPromotion(r.Context(), acct.ID, d.ID)
		r, eventLoss = r.WithContext(ctx), report
	}
	var cacheCutover api.CanaryCachePreparation
	gateProblem, err := s.withBindingReleaseTraffic(r, acct, app, d, profileIntent, func(ctx context.Context) error {
		if profileIntent > d.TrafficPercent && d.IsAutomaticStagedCanary() {
			if p, _ := s.checkReleaseFreeze(r.WithContext(ctx), acct, app, api.DefaultEnvScope, ""); p != nil {
				return p
			}
		}
		var writeErr error
		updated, auditID, writeErr = advancer.AdvanceCanary(state.WithRouteGuardRelease(ctx, guards), d.ID, state.CanaryAdvanceParams{
			ExpectedStep: req.ExpectedStep, TrafficPercent: next.Percent,
			ComparisonAdvance:   req.ComparisonAdvance,
			ComparisonApproval:  claim,
			ProfileGateDecision: &profileDecision, ProfileGateOverride: req.ProfileGateOverride, ProfileGateRollback: profileIntent == 0,
			RequireSafeReleaseLease:   requireWorkerLease,
			RequireCanaryStageElapsed: requireWorkerLease && !idleSkip,
			CanaryStageDuration:       release.StageDwell(current, req.Decision),
			Audit:                     audit,
			RouteCheckFingerprint:     s.routeGateFingerprint,
			RouteGateDecision:         &gateDecision,
			RouteHealthDecision:       &healthDecision,
			Decision:                  decision,
			RetryCachePreparation:     !requireWorkerLease,
			CacheRecovery:             req.CacheRecovery,
			CacheCutover:              &cacheCutover,
		})
		return writeErr
	})
	if gateProblem != nil {
		api.WriteProblem(w, gateProblem)
		return
	}
	if problem := api.AsProblem(err); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := releaseevents.LossPromotionProblem(err, eventLoss); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if requireWorkerLease && err != nil {
		s.abortRouteHealthHoldPastDeadline(r.Context(), err, app, d)
	}
	if req.ComparisonAdvance != nil && (errors.Is(err, state.ErrComparisonCanaryStageChanged) ||
		errors.Is(err, state.ErrCanaryStepConflict) || errors.Is(err, state.ErrCanaryStateInvalid) || errors.Is(err, state.ErrNotFound)) {
		api.WriteProblem(w, api.ComparisonCanaryAdvanceChanged())
		return
	}
	if !s.writeCanaryAdvanceError(r.Context(), w, err, d.ID, req.ExpectedStep, d.CanaryStep) {
		return
	}
	if req.CacheRecovery != nil {
		s.releaseMetrics.CanaryCacheRecoveryChoice(cacheCutover.RecoveryAction)
		deployment := s.deploymentResponse(r.Context(), updated, app)
		deployment.CanaryCachePreparation = &cacheCutover
		writeJSON(w, http.StatusAccepted, struct {
			Deployment api.DeploymentResponse `json:"deployment"`
		}{Deployment: deployment})
		return
	}
	if claim == nil { // an approved operation publishes its notification with the commit
		s.notifyCanaryTraffic(r, app, updated)
	}
	if cacheCutover.CutoverAt != nil {
		prepared := cacheCutover.State == "prepared"
		s.releaseMetrics.CanaryCacheCutover(cacheCutover.CutoverAt.Sub(cacheCutover.RequestedAt), prepared)
		if passed := cacheCutover.ChecksPassedAt; passed != nil {
			readyInAdvance := cacheCutover.Prestaged && cacheCutover.ReadyAt != nil && !cacheCutover.ReadyAt.After(*passed)
			s.releaseMetrics.CanaryCachePostCheckWait(cacheCutover.CutoverAt.Sub(*passed), prepared, readyInAdvance)
		}
		if cacheCutover.HeldAt != nil {
			action := api.CanaryCacheRecoveryRetry
			if cacheCutover.RecoveryAction == api.CanaryCacheRecoveryRefresh {
				action = api.CanaryCacheRecoveryRefresh
			}
			s.releaseMetrics.CanaryCacheHoldRecovery(cacheCutover.CutoverAt.Sub(*cacheCutover.HeldAt), action)
		}
	}
	response := api.CanaryAdvanceResponse{
		Deployment: s.deploymentResponse(r.Context(), updated, app), AuditID: int64ToAuditIDString(auditID), RouteGate: &gateDecision, RouteHealth: &healthDecision, ProfileGate: &profileDecision,
	}
	response.Deployment.EventLossPromotion = releaseevents.LossPromotionReceipt(eventLoss)
	releaseevents.RecordLossPromotion(r.Context(), s.audit, acct, app, eventLoss)
	if cacheCutover.CutoverAt != nil {
		response.Deployment.CanaryCachePreparation = &cacheCutover
	}
	// An unreleased guard made no decision; the response does not name it.
	if !guards.Requirements {
		response.RouteGate = nil
	}
	if !guards.Health {
		response.RouteHealth = nil
	}
	writeJSON(w, http.StatusOK, response)
}

// advanceDecision is the ADR-1447 record for an advance: meterd's validated
// evidence on the worker route, or advance_manual for a person's request.
// Customer requests cannot supply evidence.
func advanceDecision(req api.AdvanceCanaryRequest, d state.Deployment, worker bool) (json.RawMessage, *api.Problem) {
	if !worker {
		if req.Decision != nil {
			return nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid canary advance", "decision is reserved for Gregale's Safe Deploy worker")
		}
		return release.ManualDecision(api.RolloutRuleAdvanceManual, d, time.Now()), nil
	}
	decision, err := release.WorkerDecision(req.Decision, api.RolloutDecisionAdvance)
	if err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid rollout decision", err.Error())
	}
	return decision, nil
}

func (s *server) loadCanaryDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Deployment, state.App, bool) {
	id := r.PathValue("id")
	d, err := s.store.DeploymentByID(r.Context(), id)
	if errors.Is(err, state.ErrNotFound) && len(id) == 32 && api.ValidDeploymentResponseCheckID(id) {
		d, err = s.store.DeploymentByID(r.Context(), uuid.MustParse(id).String())
	}
	if err != nil {
		s.notFound(w, "no such deployment")
		return state.Deployment{}, state.App{}, false
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return state.Deployment{}, state.App{}, false
	}
	return d, app, true
}

func (s *server) canaryStagesForAdvance(d state.Deployment, expected int) (canarycatalog.Stage, canarycatalog.Stage, *api.Problem) {
	if expected < 0 || d.CanaryStep != expected {
		return canarycatalog.Stage{}, canarycatalog.Stage{}, api.ErrCanaryStepConflict(expected, d.CanaryStep)
	}
	preset, err := persistedCanaryPreset(d)
	if err != nil {
		logCustomerFailure(s.log, "read persisted canary configuration", err)
		return canarycatalog.Stage{}, canarycatalog.Stage{}, api.NewProblem(http.StatusInternalServerError, api.CodeInternal, "invalid persisted canary",
			"Gregale could not read this rollout's configuration.").
			WithHint("Retry the request in a moment; if it continues, contact support.")
	}
	if d.CanaryTotalSteps != preset.TotalSteps() || expected >= preset.TotalSteps()-1 {
		return canarycatalog.Stage{}, canarycatalog.Stage{}, api.ErrRolloutStateInvalid(d.RolloutState)
	}
	current, ok := preset.StageAt(expected)
	if !ok {
		return canarycatalog.Stage{}, canarycatalog.Stage{}, api.ErrRolloutStateInvalid(d.RolloutState)
	}
	next, ok := preset.StageAt(expected + 1)
	if !ok {
		return canarycatalog.Stage{}, canarycatalog.Stage{}, api.ErrRolloutStateInvalid(d.RolloutState)
	}
	return current, next, nil
}

func persistedCanaryPreset(d state.Deployment) (canarycatalog.Preset, error) {
	if d.CanaryPreset == "custom" {
		var stages []canarycatalog.CustomStage
		if err := json.Unmarshal(d.CanaryStages, &stages); err != nil {
			return canarycatalog.Preset{}, fmt.Errorf("custom stages: %w", err)
		}
		return canarycatalog.LookupCustomPreset(stages)
	}
	preset, ok := canarycatalog.LookupPreset(d.CanaryPreset)
	if !ok {
		return canarycatalog.Preset{}, fmt.Errorf("unknown preset %q", d.CanaryPreset)
	}
	return preset, nil
}

func canaryAdvanceAudit(d state.Deployment, app state.App, acct state.Account, expected int, next canarycatalog.Stage, actor string) (state.DeploymentAudit, error) {
	depID, err := uuid.Parse(d.ID)
	if err != nil {
		return state.DeploymentAudit{}, fmt.Errorf("deployment id %q: %w", d.ID, err)
	}
	acctID, err := uuid.Parse(acct.ID)
	if err != nil {
		return state.DeploymentAudit{}, fmt.Errorf("account id %q: %w", acct.ID, err)
	}
	now := time.Now().UTC()
	data, err := json.Marshal(map[string]any{
		"deployment_id": d.ID, "app_id": app.ID, "from_percent": d.TrafficPercent,
		"to_percent": next.Percent, "from_step": expected, "to_step": expected + 1,
		"canary_preset": d.CanaryPreset, "actor": actor,
		"at": now.Format(time.RFC3339Nano),
	})
	if err != nil {
		return state.DeploymentAudit{}, err
	}
	return state.DeploymentAudit{
		DeploymentID: depID, AccountID: &acctID, Kind: state.DeployTrafficChanged,
		Actor: actor, At: now, Data: data,
	}, nil
}

func (s *server) writeCanaryAdvanceError(ctx context.Context, w http.ResponseWriter, err error, id string, expected, observed int) bool {
	if err == nil {
		return true
	}
	var cacheHeld *state.CanaryCacheHeldError
	var profileBlocked *state.ProfileGateBlockedError
	var routeBlocked *state.RouteGateBlockedError
	var healthBlocked *state.RouteHealthBlockedError
	switch {
	case errors.Is(err, state.ErrCanaryCachePreparing):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeCanaryCachePreparing, "Preparing cache for 100% traffic",
			"The canary stays at its current split while Gregale prepares and checks the saved GET responses."))
	case errors.Is(err, state.ErrCanaryCacheHoldChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeCanaryCacheHoldChanged, "The cache hold changed",
			"Refresh the rollout to see the current cache status and available actions."))
	case errors.As(err, &cacheHeld):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeCanaryCacheHeld, "Canary held for cache preparation", cacheHeld.Detail).
			WithHint("Open the rollout to retry cache preparation or choose regular refresh for this release."))
	case state.IsMCPReadinessRequired(err):
		api.WriteProblem(w, api.NewProblem(409, api.CodeMCPReadinessRequired, "MCP readiness required", "Refresh deployment readiness before increasing traffic."))
	case errors.As(err, &profileBlocked):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProfileGateBlocked, "Canary profiling gate held", profileBlocked.Decision.Reason).WithHint("Inspect GET /v1/deployments/"+id+"/canary/profile-gate for the exact stage, baseline, route and code evidence. A customer may explicitly override this profile gate with the current policy revision and a reason."))
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation(err.Error()))
	case errors.As(err, &healthBlocked):
		s.routeHealthError(w, err)
	case errors.As(err, &routeBlocked):
		s.canaryRouteGateError(w, err)
	case errors.Is(err, state.ErrSafeReleaseLeaseUnavailable):
		api.WriteProblem(w, api.ErrSafeReleaseUnavailable())
	case errors.Is(err, state.ErrComparisonCanaryHeld):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "comparison_canary_held", "Comparison canary held", err.Error()))
	case errors.Is(err, state.ErrCanaryStageNotElapsed):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Canary stage has not elapsed",
			"The current stage must run for its configured duration before the worker can advance the rollout."))
	case errors.Is(err, state.ErrCanaryStepConflict):
		// The losing request may have loaded the same step as the
		// winner before the store CAS ran. Re-read for an accurate
		// problem detail; the response must not claim the deployment
		// is still at the stale step.
		if current, readErr := s.store.DeploymentByID(ctx, id); readErr == nil {
			observed = current.CanaryStep
		}
		api.WriteProblem(w, api.ErrCanaryStepConflict(expected, observed))
	case errors.Is(err, state.ErrCanaryStateInvalid):
		api.WriteProblem(w, api.ErrRolloutStateInvalid("current"))
	case errors.Is(err, state.ErrMCPTaskCompatibilityGate):
		api.WriteProblem(w, api.ErrMCPTaskCompatibilityGate(err.Error()))
	case errors.Is(err, state.ErrTrafficPercentSumInvalid):
		api.WriteProblem(w, api.ErrTrafficPercentSumInvalid(0))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such deployment"))
	default:
		logCustomerFailure(s.log, "advance canary", err)
		api.WriteProblem(w, api.ErrInternal("Gregale could not advance this canary rollout.").
			WithHint("Retry the request in a moment; if it continues, contact support."))
	}
	return false
}

func (s *server) notifyCanaryTraffic(r *http.Request, app state.App, d state.Deployment) {
	if s.notif == nil {
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"kind": "traffic", "app_id": app.ID, "deployment_id": d.ID,
		"traffic_percent": d.TrafficPercent,
	})
	if err := s.notif.Notify(r.Context(), db.NotifyDeploymentChanged, string(payload)); err != nil {
		s.log.Warn("apid: notify deployment_changed (canary) failed", "err", err)
	}
}
