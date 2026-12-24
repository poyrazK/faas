package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

const (
	checkedRollbackCheckTimeout             = 15 * time.Second
	checkedRollbackRestorationFinishTimeout = 5 * time.Second
	rollbackProgressiveScopeMismatch        = "rollback_progressive_scope_mismatch"
)

func checkedRollbackSweepTimeout() time.Duration {
	// Leave time for both the longest prepared round and its progress or
	// withdrawal write before the sweep's context expires.
	return 2*checkedRollbackCheckTimeout + api.RollbackProbeRoundTimeout(api.ReleaseProbePathsMax)
}

func rollbackStageExpired(stage *api.RollbackStage, now time.Time) bool {
	return stage.Traffic.Deadline == nil || !now.Before(*stage.Traffic.Deadline)
}

func (s *server) checkedRollbackCheck(ctx context.Context, operation api.RollbackOperation) (string, string, []api.BindingCheckFinding, error) {
	stage := operation.ActiveRollbackStage()
	if checkedRollbackNeedsRestore(operation) {
		return "failed", operation.Code, operation.Blockers, nil
	}
	if operation.CutoverExpired(time.Now()) {
		return "failed", api.CodeRollbackCutoverExpired, nil, nil
	}
	expectedCurrent := 100
	if stage != nil {
		if rollbackStageExpired(stage, time.Now()) {
			return "failed", stage.TimeoutCode(), nil, nil
		}
		if stage.LastHealthyAt != nil && time.Since(*stage.LastHealthyAt) < api.DatabaseSwitchCheckInterval {
			return "", "", nil, nil
		}
		expectedCurrent -= stage.TrafficPercent
	}
	timeout := checkedRollbackCheckTimeout
	if h := operation.PreCutoverHealth; h != nil && h.Status == "pending" || stage != nil && stage.Routing.Confirmed() {
		timeout += api.RollbackProbeRoundTimeout(len(operation.VerificationPaths))
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	store := s.store.(state.CheckedRollbackStore)
	target, err := s.store.DeploymentByID(ctx, operation.TargetDeploymentID)
	if err != nil {
		return "", "", nil, err
	}
	if target.AppID != operation.AppID {
		return "failed", "rollback_deployment_changed", nil, nil
	}
	if state.CheckedRollbackCompleted(operation, target) {
		return "complete", "", nil, nil
	}
	if target.Status == state.DeployFailed || target.Status == state.DeployCancelled || target.Status == state.DeploySuperseded {
		return "failed", "rollback_readiness_failed", nil, nil
	}
	if operation.Status != "routing" {
		current, readErr := s.store.DeploymentByID(ctx, operation.CurrentDeploymentID)
		if readErr != nil {
			return "", "", nil, readErr
		}
		if current.AppID != operation.AppID || current.Status != state.DeployLive || current.TrafficPercent != expectedCurrent || current.CanaryTotalSteps > 0 && current.CanaryStep < current.CanaryTotalSteps || state.IsServiceRollout(current) {
			return "failed", "rollback_deployment_changed", nil, nil
		}
		if stage != nil && (target.Status != state.DeployLive || target.TrafficPercent != stage.TrafficPercent) {
			return "failed", "rollback_deployment_changed", nil, nil
		}
	}

	if operation.Status == "preparing" && operation.ProjectRollbackID == "" {
		return "preparing", "", nil, nil
	}
	if operation.Status == "routing" {
		h := target.ServiceRolloutHandoff
		if h.Phase == state.ServiceRolloutPhaseComplete {
			if h.Action != state.ServiceRolloutActionPromote || target.RolloutState != "complete" {
				return "failed", "rollback_handoff_aborted", nil, nil
			}
			return "complete", "", nil, nil
		}
		if target.TrafficPercent != 100 && !h.ActiveAbort() {
			return "failed", "rollback_deployment_changed", nil, nil
		}
		return "routing", h.LastError, nil, nil
	}
	app, err := s.store.AppByID(ctx, operation.AppID)
	if err != nil {
		return "", "", nil, err
	}
	if operation.ProjectRollbackID != "" && app.ProjectID == "" {
		return "failed", api.CodeProjectRollbackPreparationReleased, operation.Blockers, nil
	}
	if operation.Status == "preparing" {
		return "preparing", "", nil, nil
	}
	if operation.Service != (app.Manifest.ExecutionMode == api.ExecutionModeService) ||
		operation.Progressive && app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest {
		return "failed", "rollback_execution_mode_changed", nil, nil
	}
	if h := operation.PreCutoverHealth; h != nil && h.Status != "pending" {
		if h.StartedAt == nil || stage == nil && !time.Now().Before(h.StartedAt.Add(state.RollbackPreCutoverWindow)) {
			return "failed", "rollback_pre_cutover_timeout", nil, nil
		}
		if h.Status == "checking" {
			return "", "", nil, nil
		}
		if !operation.PassedPreCutover() {
			return "failed", "rollback_pre_cutover_invalid", nil, nil
		}
	}
	if problem := s.verifyRollbackTargetArtifact(ctx, target); problem != nil {
		if problem.Status >= 500 {
			return rollbackProblemStatus(problem)
		}
		return "failed", problem.Code, nil, nil
	}

	if operation.UndoOf != "" {
		inventory, ok := s.store.(state.AppRollbackTargetStore)
		if !ok {
			return "failed", "rollback_undo_unavailable", nil, nil
		}
		layers, readErr := inventory.AppRollbackArtifacts(ctx, app.AccountID, app.ID, target.ID)
		if readErr != nil {
			p := appRollbackArtifactProblem(readErr)
			if p.Status >= 500 {
				return rollbackProblemStatus(p)
			}
			return "failed", p.Code, nil, nil
		}
		if p := s.verifyAppRollbackLayers(ctx, layers, target.RootfsKey); p != nil {
			if p.Status >= 500 {
				return rollbackProblemStatus(p)
			}
			return "failed", p.Code, nil, nil
		}
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return "", "", nil, err
	}
	if !acct.MayDeploy() {
		return "blocked", "account_deploy_blocked", nil, nil
	}
	ctx = context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return "", "", nil, err
	}
	observations, problem := s.serviceRecipientBindingObservation(r, acct, app, target)
	if problem != nil {
		return rollbackProblemStatus(problem)
	}
	// Readiness may take minutes. Use serving history to distinguish a
	// known-good rollback from a never-served release, then recheck current
	// pause, freeze and approval controls immediately before routing.
	if problem := s.supersededRollbackTargetProblem(ctx, app, target); problem != nil {
		return rollbackProblemStatus(problem)
	}
	if api.ApiContractDiffEnabled() && openapidiff.IsProductionScope(target.Scope) {
		check, err := openapidiff.CheckDeploymentRollback(ctx, s.store, app.ID, target.ID, operation.CurrentDeploymentID, target.Scope)
		if err != nil && !errors.Is(err, openapidiff.ErrSnapshotBaselineMissing) {
			return "", "", nil, err
		}
		if check.Diff.Blocking() {
			return "failed", contractGateProblem(check.Diff).Code, nil, nil
		}
	}
	if h := operation.PreCutoverHealth; h != nil && h.Status == "pending" {
		return "", "", nil, s.checkPreparedRollback(ctx, store, app, target, operation)
	}
	var probes []api.DatabaseSwitchProbe
	progressive, supported := optional.As[state.ProgressiveRollbackStore](store)
	if operation.Progressive {
		if !supported || operation.PreCutoverHealth == nil || !operation.PassedPreCutover() {
			return "failed", "rollback_stage_unavailable", nil, nil
		}
		// Verify that the predecessor can receive traffic back as well.
		back, problem, err := s.rollbackRestoreObservations(r, acct, app, operation)
		if err != nil {
			return "", "", nil, err
		}
		if problem != nil {
			return rollbackProblemStatus(problem)
		}
		observations = append(observations, back...)
		if stage != nil && stage.Routing.Confirmed() {
			var code string
			probes, code = s.probePreparedRollback(ctx, app, operation)
			if code != "" {
				return "failed", state.CodeRollbackStageHealthFailed, nil, nil
			}
		}
	}
	var updated api.RollbackOperation
	problem, err = s.withBindingReleaseObservations(r, acct, app, observations, func(writeCtx context.Context) error {
		var writeErr error
		if stage != nil {
			updated, writeErr = progressive.CommitRollbackStage(state.WithDeferredRollbackStageRestore(writeCtx), operation, probes)
		} else {
			updated, writeErr = store.CommitCheckedRollback(writeCtx, operation)
		}
		return writeErr
	})
	if problem != nil {
		return rollbackProblemStatus(problem)
	}
	if errors.Is(err, state.ErrRollbackCutoverExpired) {
		return "failed", api.CodeRollbackCutoverExpired, nil, nil
	}
	if stage != nil && errors.Is(err, state.ErrRollbackStageCutoverExpired) {
		return "failed", stage.TimeoutCode(), nil, nil
	}
	if errors.Is(err, state.ErrProgressiveRollbackScopeMismatch) {
		return "failed", rollbackProgressiveScopeMismatch, nil, nil
	}
	if errors.Is(err, state.ErrProgressiveRollbackGatewaysUnavailable) {
		return "failed", api.CodeRollbackProgressiveGatewaysUnavailable, []api.BindingCheckFinding{{
			Code: api.CodeRollbackProgressiveGatewaysUnavailable, DeploymentID: target.ID,
			Message: "Progressive rollback requires a current capability report from every serving gateway.",
		}}, nil
	}
	if errors.Is(err, state.ErrRollbackMonitorChanged) {
		return "failed", "rollback_monitor_changed", nil, nil
	}
	if errors.Is(err, state.ErrProjectRollbackHeld) {
		return "ready", api.CodeProjectRollbackPrepared, nil, nil
	}
	if errors.Is(err, state.ErrRollbackPreCutoverRequired) {
		return "failed", "rollback_pre_cutover_changed", nil, nil
	}
	if errors.Is(err, state.ErrProjectRollbackPaused) {
		return "failed", api.CodeProjectRollbackPaused, operation.Blockers, nil
	}
	if errors.Is(err, state.ErrProjectRollbackPreparationEnded) {
		return "failed", api.CodeProjectRollbackPreparationExpired, operation.Blockers, nil
	}
	if errors.Is(err, state.ErrProjectRollbackUndoArtifactsUnavailable) {
		return "failed", api.CodeProjectRollbackUndoArtifactsUnavailable, nil, nil
	}
	if errors.Is(err, state.ErrRollbackCrossesRelease) {
		return "failed", api.CodeRollbackCrossesRelease, nil, nil
	}
	if errors.Is(err, state.ErrProjectReleaseRollbackRequired) {
		return "failed", api.CodeProjectReleaseRollbackRequired, nil, nil
	}
	if errors.Is(err, state.ErrRollbackTargetDatabaseRestored) {
		return "failed", api.CodeRollbackTargetDatabaseRestored, nil, nil
	}
	if errors.Is(err, state.ErrAppRollbackUndoChanged) || operation.UndoOf != "" && errors.Is(err, state.ErrLayerArtifactRetired) {
		return "failed", "rollback_undo_changed", nil, nil
	}
	if errors.Is(err, state.ErrCheckedRollbackChanged) {
		return "failed", "rollback_deployment_changed", nil, nil
	}
	var refused *state.ReleaseEventLossRollbackRefusal
	if errors.As(err, &refused) {
		return "failed", refused.Code, nil, nil
	}
	if errors.Is(err, state.ErrServiceRolloutNotReady) {
		return "blocked", "service_rollout_not_ready", []api.BindingCheckFinding{{Code: "service_rollout_not_ready", DeploymentID: target.ID, Message: "The rollback target needs ready service capacity before traffic can move."}}, nil
	}
	if errors.Is(err, state.ErrWorkerRollbackNotReady) {
		return "blocked", "worker_rollback_not_ready", []api.BindingCheckFinding{{Code: "worker_rollback_not_ready", DeploymentID: target.ID, Message: "The rollback target needs a running worker with the current configuration before it can become active."}}, nil
	}
	if state.IsMCPReadinessRequired(err) {
		return "blocked", api.CodeMCPReadinessRequired, []api.BindingCheckFinding{{Code: api.CodeMCPReadinessRequired, DeploymentID: target.ID, Message: "Refresh platform MCP readiness or create an audited emergency override before moving traffic."}}, nil
	}
	if errors.Is(err, state.ErrMCPTaskCompatibilityGate) {
		problem := api.ErrMCPTaskCompatibilityGate(err.Error())
		return "blocked", problem.Code, []api.BindingCheckFinding{{Code: problem.Code, DeploymentID: target.ID, Message: problem.Detail}}, nil
	}
	if err != nil {
		return "", "", nil, err
	}
	// Partial shifts and withdrawals already notified both routes in the
	// transaction. A waiting round must not trigger a routing refresh.
	if !updated.Progressive || updated.Status == "complete" {
		s.notifyCheckedRollback(ctx, updated)
	}
	return "", "", nil, nil // Routing and its receipt committed together; avoid a stale follow-up write.
}
func rollbackProblemStatus(problem *api.Problem) (string, string, []api.BindingCheckFinding, error) {
	var blockers []api.BindingCheckFinding
	if problem.BindingsCheck != nil {
		blockers = problem.BindingsCheck.Blockers
	}
	return "blocked", problem.Code, blockers, nil
}
func (s *server) notifyCheckedRollback(ctx context.Context, r api.RollbackOperation) {
	if s.notif == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{"kind": "service_rollout", "app_id": r.AppID, "deployment_id": r.TargetDeploymentID, "status": "live"})
	if err := s.notif.Notify(ctx, db.NotifyDeploymentChanged, string(payload)); err != nil {
		s.log.Warn("notify checked rollback routing", "request_id", r.ID, "err", err)
	}
	if !r.Service {
		payload, _ = json.Marshal(map[string]string{"app_id": r.AppID, "deployment_id": r.CurrentDeploymentID, "status": "superseded"})
		previous, err := s.store.DeploymentByID(ctx, r.CurrentDeploymentID)
		if err == nil && previous.Status == state.DeploySuperseded {
			if err := s.notif.Notify(ctx, db.NotifyDeploymentChanged, string(payload)); err != nil {
				s.log.Warn("notify rollback predecessor", "request_id", r.ID, "err", err)
			}
		}
	}
}

type checkedRollbackPool struct {
	timeout  time.Duration
	mu       sync.Mutex
	inFlight map[string]bool
	workers  sync.WaitGroup
}

func (p *checkedRollbackPool) available() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return promotionCheckBatch - len(p.inFlight)
}

func (p *checkedRollbackPool) start(ctx context.Context, operation api.RollbackOperation, check func(context.Context, context.Context, api.RollbackOperation)) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inFlight[operation.ID] {
		return true
	}
	if ctx.Err() != nil || len(p.inFlight) >= promotionCheckBatch {
		return false
	}
	if p.inFlight == nil {
		p.inFlight = make(map[string]bool)
	}
	p.inFlight[operation.ID] = true
	p.workers.Go(func() {
		defer func() {
			p.mu.Lock()
			delete(p.inFlight, operation.ID)
			p.mu.Unlock()
		}()
		work, cancel := context.WithTimeout(ctx, p.timeout)
		defer cancel()
		check(ctx, work, operation)
	})
	return true
}

type checkedRollbackWorkers struct {
	probes, restorations checkedRollbackPool
	progress, recovery   checkedRollbackScan
	deadlineRecovery     checkedRollbackScan
}

func newCheckedRollbackWorkers() *checkedRollbackWorkers {
	return &checkedRollbackWorkers{
		probes:       checkedRollbackPool{timeout: checkedRollbackSweepTimeout()},
		restorations: checkedRollbackPool{timeout: 2 * checkedRollbackCheckTimeout},
	}
}

func (w *checkedRollbackWorkers) wait() {
	w.probes.workers.Wait()
	w.restorations.workers.Wait()
}

func (s *server) checkedRollbackSweep(ctx context.Context) error {
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	return s.sweepCheckedRollbacks(ctx, ctx, workers)
}

type checkedRollbackScan struct {
	after   state.PendingCheckedRollbackCursor
	through time.Time
}

func (q *checkedRollbackScan) sweep(ctx context.Context, pager state.PendingCheckedRollbackPageStore, queue state.PendingCheckedRollbackQueue, schedule func(api.RollbackOperation) bool) error {
	if q.through.IsZero() {
		// Bound the scan so it wraps even when more work is requeued.
		q.through = time.Now()
	}
	rows, err := pager.ListPendingCheckedRollbackPage(ctx, q.after, q.through, queue)
	if err != nil {
		return err
	}
	waiting := false
	for _, row := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !schedule(row.Operation) {
			waiting = true
		}
		// Leave the cursor before the first operation still awaiting a slot.
		if !waiting {
			q.after = row.Cursor
		}
	}
	if !waiting && len(rows) < api.ServiceBindingCheckBatchSize {
		*q = checkedRollbackScan{}
	}
	return nil
}

func checkedRollbackNeedsRestore(operation api.RollbackOperation) bool {
	return operation.Status == "blocked" && operation.ActiveRollbackStage() != nil
}

func checkedRollbackQueue(operation api.RollbackOperation) state.PendingCheckedRollbackQueue {
	if !checkedRollbackNeedsRestore(operation) {
		return state.PendingRollbackProgress
	}
	if state.RollbackDeadlineStop(operation.Code) {
		return state.PendingRollbackDeadlineRestoration
	}
	return state.PendingRollbackRestoration
}

func (s *server) startCheckedRollbackRestorations(ctx, workerCtx context.Context, workers *checkedRollbackWorkers, store state.CheckedRollbackRestorationStore, check func(context.Context, context.Context, api.RollbackOperation)) error {
	available := workers.restorations.available()
	if available == 0 {
		return nil
	}
	claims, err := store.ClaimCheckedRollbackRestorations(ctx, available)
	if err != nil {
		return err
	}
	for _, claim := range claims {
		workers.restorations.start(workerCtx, claim.Operation, func(parent, work context.Context, operation api.RollbackOperation) {
			defer s.finishCheckedRollbackRestoration(parent, store, claim)
			work, cancel := context.WithDeadline(work, claim.LeaseUntil.Add(-checkedRollbackRestorationFinishTimeout))
			defer cancel()
			check(parent, state.WithCheckedRollbackRestorationClaim(work, claim), operation)
		})
	}
	return nil
}

func (s *server) finishCheckedRollbackRestoration(ctx context.Context, store state.CheckedRollbackRestorationStore, claim state.CheckedRollbackRestorationClaim) {
	finish, cancel := context.WithTimeout(ctx, checkedRollbackRestorationFinishTimeout)
	defer cancel()
	if err := store.FinishCheckedRollbackRestoration(finish, claim); err != nil && ctx.Err() == nil {
		s.log.Warn("schedule checked rollback restoration retry", "request_id", claim.Operation.ID, "err", err)
	}
}

func (s *server) sweepCheckedRollbacks(ctx, workerCtx context.Context, workers *checkedRollbackWorkers) error {
	store, ok := s.store.(state.CheckedRollbackStore)
	if !ok {
		return nil
	}
	check := func(parent, work context.Context, operation api.RollbackOperation) {
		status, code, blockers, err := s.checkedRollbackCheck(work, operation)
		if err != nil {
			status = operation.Status
			code = "rollback_check_unavailable"
			if operation.ActiveRollbackStage() != nil {
				status = "failed"
			}
		}
		if status == "" {
			return
		}
		update := func(writeCtx context.Context) error {
			return store.UpdateCheckedRollback(writeCtx, operation, status, code, blockers)
		}
		if operation.ActiveRollbackStage() != nil {
			if operation.Status != "blocked" {
				// Keep a separate write budget even if the stage check ran out
				// of time. Only a durable stop can enter the restoration pool.
				latch, cancel := context.WithTimeout(parent, checkedRollbackCheckTimeout)
				defer cancel()
				err = state.DeferRollbackStageRestore(latch, store, operation, code, blockers)
				if err != nil && !errors.Is(err, state.ErrCheckedRollbackChanged) && parent.Err() == nil {
					s.log.Warn("block progressive rollback while awaiting recovery", "request_id", operation.ID, "err", err)
				}
				return
			}
			err = s.withRollbackRestore(work, operation, update)
		} else {
			err = update(work)
		}
		if err != nil && !errors.Is(err, state.ErrCheckedRollbackChanged) && work.Err() == nil {
			s.log.Warn("persist checked rollback progress", "request_id", operation.ID, "err", err)
		}
	}
	expiryStore, hasExpiryScan := optional.As[state.CheckedRollbackExpiryStore](store)
	var sweepErr error
	if hasExpiryScan {
		sweepErr = expiryStore.StopExpiredCheckedRollbackStages(ctx)
	}

	// Both queues can schedule work before synchronous checks take app locks.
	now := time.Now()
	var inline []api.RollbackOperation
	progress := func(operation api.RollbackOperation) bool {
		stage := operation.ActiveRollbackStage()
		h := operation.PreCutoverHealth
		expired := operation.CutoverExpired(now) || (stage != nil && rollbackStageExpired(stage, now))
		if hasExpiryScan && stage != nil && expired {
			return true
		}
		if h != nil && (operation.Status == "ready" || operation.Status == "blocked") &&
			!expired && (stage != nil || h.Status == "pending") {
			return workers.probes.start(workerCtx, operation, check)
		}
		inline = append(inline, operation)
		return true
	}
	restore := func(operation api.RollbackOperation) bool {
		return workers.restorations.start(workerCtx, operation, check)
	}
	restorationStore, useClaims := optional.As[state.CheckedRollbackRestorationStore](store)
	if useClaims {
		sweepErr = errors.Join(sweepErr, s.startCheckedRollbackRestorations(ctx, workerCtx, workers, restorationStore, check))
	}
	if pager, ok := optional.As[state.PendingCheckedRollbackPageStore](store); ok {
		if !useClaims {
			deadline := &workers.deadlineRecovery
			continuing := !deadline.through.IsZero()
			deadlineErr := deadline.sweep(ctx, pager, state.PendingRollbackDeadlineRestoration, restore)
			if deadlineErr == nil && continuing && deadline.through.IsZero() {
				// An expiry can be recorded after the previous scan's boundary.
				deadlineErr = deadline.sweep(ctx, pager, state.PendingRollbackDeadlineRestoration, restore)
			}
			sweepErr = errors.Join(sweepErr, deadlineErr)
			if deadline.through.IsZero() || deadlineErr != nil {
				sweepErr = errors.Join(sweepErr, workers.recovery.sweep(ctx, pager, state.PendingRollbackRestoration, restore))
			}
		}
		sweepErr = errors.Join(sweepErr, workers.progress.sweep(ctx, pager, state.PendingRollbackProgress, progress))
	} else {
		operations, err := store.ListPendingCheckedRollbacks(ctx)
		if err != nil {
			return errors.Join(sweepErr, err)
		}
		var retries []api.RollbackOperation
		waitingForDeadline := false
		for _, operation := range operations {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			switch checkedRollbackQueue(operation) {
			case state.PendingRollbackDeadlineRestoration:
				if !useClaims && !restore(operation) {
					waitingForDeadline = true
				}
			case state.PendingRollbackRestoration:
				if !useClaims {
					retries = append(retries, operation)
				}
			case state.PendingRollbackProgress:
				progress(operation)
			}
		}
		if !waitingForDeadline {
			for _, operation := range retries {
				restore(operation)
			}
		}
	}
	for _, operation := range inline {
		if ctx.Err() != nil {
			break
		}
		check(workerCtx, ctx, operation)
	}
	return errors.Join(sweepErr, ctx.Err())
}

func (s *server) runCheckedRollbackWorker(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(api.ServiceBindingCheckIntervalSeconds) * time.Second)
	defer ticker.Stop()
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	for {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := s.sweepCheckedRollbacks(bounded, ctx, workers); err != nil && ctx.Err() == nil {
			s.log.Warn("checked rollback sweep", "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
