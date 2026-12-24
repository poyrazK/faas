package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/databaseswitch"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) requireRollbackHealth(app state.App, req *api.RollbackRequest) *api.Problem {
	if !api.ValidRollbackTrafficWindow(req.TrafficWindowSeconds, req.Progressive, req.GuardRegressions) {
		return api.ErrValidation("traffic_window_seconds must be 180 and requires progressive rollback with guard_regressions")
	}
	if req.GuardRegressions && !req.Progressive {
		return api.ErrValidation("guard_regressions requires progressive rollback")
	}
	if req.UndoOnLatencyFailure && (!req.Progressive || !req.GuardRegressions) {
		return api.ErrValidation("undo_on_latency_failure requires progressive rollback with guard_regressions")
	}
	if req.Progressive {
		if mode := app.Manifest.ExecutionMode; mode != "" && mode != api.ExecutionModeRequest {
			return api.ErrValidation("progressive rollback requires a request-mode app")
		}
		req.Verify, req.VerifyBeforeCutover, req.VerifyLiveTraffic, req.VerifyLatency = true, true, true, true
	}
	if req.VerifyLatency && !req.VerifyLiveTraffic {
		return api.ErrValidation("verify_latency requires verify_live_traffic")
	}
	if req.UndoOnLiveTrafficFailure && !req.VerifyLiveTraffic {
		return api.ErrValidation("undo_on_live_traffic_failure requires verify_live_traffic")
	}
	if req.VerifyLiveTraffic && !req.Verify {
		return api.ErrValidation("verify_live_traffic requires verify")
	}
	if req.UndoOnHealthFailure && !req.Verify {
		return api.ErrValidation("undo_on_health_failure requires verify")
	}
	if !req.Verify {
		return api.ErrValidation("verify_before_cutover requires verify")
	}
	if req.TargetDeploymentID == nil || req.ExpectedCurrentDeploymentID == nil || req.RestoreDatabases || req.PromotionAttemptID != "" || req.ComparisonID != "" || req.RestoreLastPassing || req.AlertRuleID != nil {
		return api.ErrValidation("verify requires an exact checked code rollback without a database restore or promotion selector")
	}
	if len(state.RollbackHealthPaths(app)) == 0 {
		return api.ErrValidation("verification requires a public production HTTP app with valid release probe paths")
	}
	if _, ok := optional.As[state.RollbackTrafficReader](s.store); req.VerifyLiveTraffic && !ok {
		return api.ErrCapacity("production route monitoring is unavailable")
	}
	if _, ok := optional.As[state.ProgressiveRollbackStore](s.store); req.Progressive && !ok {
		return api.ErrCapacity("progressive rollback routing is unavailable")
	}
	autoUndo := req.UndoOnHealthFailure || req.UndoOnLiveTrafficFailure || req.UndoOnLatencyFailure
	if (req.VerifyBeforeCutover || autoUndo) && !s.preparedRollbackProbesAvailable() {
		return api.ErrCapacity("prepared deployment probes are unavailable")
	}
	if _, ok := s.store.(state.AppRollbackTargetStore); autoUndo && !ok {
		return api.ErrCapacity("rollback undo is unavailable")
	}
	if _, ok := s.store.(state.RollbackHealthStore); !ok || s.notif == nil {
		return api.ErrCapacity("production rollback checks are unavailable")
	}
	if req.HealthPolicy == nil {
		p := api.DefaultDatabaseSwitchHealthPolicy()
		req.HealthPolicy = &p
	}
	return nil
}

// A separate work loop prevents slow production requests from holding up
// readiness and routing. Each worker holds a lease for just one observation.
func (s *server) runRollbackHealthWorker(ctx context.Context) {
	store, ok := s.store.(state.RollbackHealthStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	pool := rollbackHealthPool{active: make(chan struct{}, promotionCheckBatch)}
	defer pool.workers.Wait()
	for ctx.Err() == nil {
		err := pool.fill(ctx, store.ClaimRollbackHealth, func(work context.Context, claim state.RollbackHealthClaim) {
			s.runRollbackHealthRound(work, store, claim)
		})
		if err != nil && ctx.Err() == nil {
			logCustomerFailure(s.log, "claim production rollback health checks", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type rollbackHealthPool struct {
	active  chan struct{}
	workers sync.WaitGroup
}

// Claim only work that can start immediately. A slow round holds its slot
// and lease while later ticks can use the slots that have already freed up.
func (p *rollbackHealthPool) fill(ctx context.Context, claimWork func(context.Context, int) ([]state.RollbackHealthClaim, error), check func(context.Context, state.RollbackHealthClaim)) error {
	available := cap(p.active) - len(p.active)
	if available == 0 {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	claims, err := claimWork(readCtx, available)
	cancel()
	if err != nil {
		return err
	}
	for _, claim := range claims {
		p.active <- struct{}{}
		p.workers.Go(func() {
			defer func() { <-p.active }()
			deadline := time.Now().Add(40 * time.Second)
			if !claim.CheckingProbes() {
				// Preserve the save margin for jobs that do not renew.
				if lease := claim.LeaseUntil.Add(-5 * time.Second); lease.Before(deadline) {
					deadline = lease
				}
			}
			work, cancel := context.WithDeadline(ctx, deadline)
			defer cancel()
			check(work, claim)
		})
	}
	return nil
}

func (s *server) runRollbackHealthRound(ctx context.Context, store state.RollbackHealthStore, claim state.RollbackHealthClaim) {
	op := claim.Operation
	if op.AutoUndoStatus == "pending" {
		s.runRollbackAutoUndo(ctx, store, claim)
		return
	}
	if op.LiveTraffic != nil && op.LiveTraffic.Status == "checking" {
		var observation state.RollbackTrafficObservation
		if reader, ok := optional.As[state.RollbackTrafficReader](s.store); ok {
			got, err := reader.ObserveRollbackTraffic(ctx, op)
			if err == nil {
				observation = got
			} else if !errors.Is(err, state.ErrNotFound) && !errors.Is(err, state.ErrRollbackMonitorChanged) {
				logCustomerFailure(s.log, "observe production rollback traffic", err)
			}
		}
		if ctx.Err() != nil {
			return
		}
		saved, err := store.FinishRollbackTraffic(ctx, claim, observation)
		s.recordRollbackHealthResult(ctx, claim, saved, err)
		return
	}
	v := op.Verification
	if v == nil || v.Current == nil || v.Current.Status != "checking" || v.Policy.Validate() != nil {
		return
	}
	if claim.GatewayTimeout {
		run := *v.Current
		now := time.Now().UTC()
		run.Status, run.Code, run.FinishedAt = "failed", "rollback_gateway_timeout", &now
		saved, err := store.FinishRollbackHealth(ctx, claim, run)
		s.recordRollbackHealthResult(ctx, claim, saved, err)
		return
	}
	deadline := state.RollbackHealthProbeDeadline(op)
	report := databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
	if time.Now().Before(deadline) && (!op.Progressive || op.Routing == nil || claim.GatewayAppliedAt != nil) {
		report, claim.LeaseUntil = s.observeCodeRollbackHealth(ctx, store, claim, deadline)
	}
	if ctx.Err() != nil || !claim.LeaseUntil.After(time.Now()) {
		return
	}
	run := databaseswitch.AdvanceRollbackHealth(*v.Current, v.Policy, report, time.Now().UTC(), deadline)
	saveCtx, cancel := context.WithDeadline(ctx, claim.LeaseUntil)
	defer cancel()
	saved, err := store.FinishRollbackHealth(saveCtx, claim, run)
	s.recordRollbackHealthResult(ctx, claim, saved, err)
}

// Only the GET round renews its lease. Join the renewer before saving since
// it can change the lease timestamp used to authorize the save.
func (s *server) observeCodeRollbackHealth(ctx context.Context, store state.RollbackHealthStore, claim state.RollbackHealthClaim, deadline time.Time) (databaseswitch.HealthReport, time.Time) {
	probeCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	done := make(chan struct{})
	lease := make(chan time.Time, 1)
	go func(c state.RollbackHealthClaim) {
		defer func() { lease <- c.LeaseUntil }()
		ticker := time.NewTicker(api.DatabaseSwitchCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
			}
			until, err := renewCodeRollbackProbe(ctx, store, c)
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, state.ErrConflict) {
					logCustomerFailure(s.log, "renew production rollback health check", err)
				}
				c.LeaseUntil = time.Time{}
				cancel()
				return
			}
			c.LeaseUntil = until
		}
	}(claim)

	op := claim.Operation
	var report databaseswitch.HealthReport
	app, err := s.store.AppByID(probeCtx, op.AppID)
	if err == nil && app.ID == op.AppID && app.AccountID == claim.AccountID {
		if len(op.VerificationPaths) == 0 || !slices.Equal(state.RollbackHealthPaths(app), op.VerificationPaths) {
			report.Result = databaseswitch.HealthSkipped
		} else {
			report = s.observeRollbackPaths(probeCtx, app, op.TargetDeploymentID, op.VerificationPaths, nil)
		}
	}
	close(done)
	return report, <-lease
}

func renewCodeRollbackProbe(ctx context.Context, store state.RollbackHealthStore, claim state.RollbackHealthClaim) (time.Time, error) {
	ctx, cancel := context.WithDeadline(ctx, claim.LeaseUntil)
	defer cancel()
	var until time.Time
	var err error
	for range 2 {
		request, stop := context.WithTimeout(ctx, 2*time.Second)
		until, err = store.RenewRollbackHealthProbe(request, claim)
		stop()
		if err == nil || errors.Is(err, state.ErrConflict) || ctx.Err() != nil {
			break
		}
	}
	return until, err
}

func (s *server) recordRollbackHealthResult(ctx context.Context, claim state.RollbackHealthClaim, saved api.RollbackOperation, err error) {
	op := claim.Operation
	if err != nil {
		if !errors.Is(err, state.ErrConflict) {
			logCustomerFailure(s.log, "save production rollback health check", err)
		}
		return
	}
	result := saved.Verification.Current
	if result.Status == "checking" || saved.LiveTraffic != nil && saved.LiveTraffic.Status == "checking" {
		return
	}
	healthy, observed := state.CheckedRollbackRetentionEvidence(saved)
	if !observed.IsZero() {
		s.recordAppRollbackHealth(ctx, claim.AccountID, op.AppID, op.TargetDeploymentID, "rollback", healthy, observed)
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.health_"+result.Status, &claim.AccountID, map[string]any{
			"app_id": op.AppID, "operation_id": op.ID, "deployment_id": op.TargetDeploymentID, "verification_id": result.ID, "code": result.Code, "rounds": result.Rounds,
			"auto_undo_status": saved.AutoUndoStatus, "auto_undo_code": saved.AutoUndoCode,
			"live_traffic": saved.LiveTraffic,
		})
	}
}

func (s *server) recheckRollbackHealth(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("operation"))
	var req api.RollbackHealthRecheckRequest
	if err != nil || id == uuid.Nil || decodeJSON(r, &req) != nil {
		api.WriteProblem(w, api.ErrValidation("provide a rollback operation and expected_run_id"))
		return
	}
	run, err := uuid.Parse(req.ExpectedRunID)
	if err != nil || run == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("expected_run_id must identify the failed verification"))
		return
	}
	store, ok := s.store.(state.RollbackHealthStore)
	reader, canRead := s.store.(state.CheckedRollbackStore)
	if !ok || !canRead || s.notif == nil {
		api.WriteProblem(w, api.ErrCapacity("production rollback checks are unavailable"))
		return
	}
	ctx := r.Context()
	op, err := reader.GetCheckedRollback(ctx, app.AccountID, app.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Rollback not found", "No such checked rollback for this app."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read rollback operation"))
		return
	}
	conflict := func() {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "rollback_verification_conflict", "Cannot recheck rollback", "The latest verification must have failed with no pending or accepted undo. The same release must still serve all production traffic with the original probe paths."))
	}
	if op.Verification == nil || op.Verification.Current == nil || len(op.VerificationPaths) == 0 || !slices.Equal(state.RollbackHealthPaths(app), op.VerificationPaths) {
		conflict()
		return
	}
	next, err := store.RecheckRollbackHealth(ctx, app.AccountID, app.ID, op.ID, run.String())
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
		conflict()
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not queue rollback verification"))
		return
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.recheck_requested", &acct.ID, map[string]any{"app_id": app.ID, "operation_id": op.ID, "verification_id": next.Verification.Current.ID, "requested_by": releaseApprovalActorLabel(r, acct)})
	}
	writeJSON(w, http.StatusAccepted, next)
}
