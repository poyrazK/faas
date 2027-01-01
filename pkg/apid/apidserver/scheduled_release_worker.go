package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/freeze"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/apid/trafficguard"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

const scheduledCacheCaptureBudget = 28 * time.Second

type scheduledCacheMode int

const (
	scheduledCacheCutover scheduledCacheMode = iota
	scheduledCacheCandidate
	scheduledCachePrestage
)

type scheduledCacheClaims interface {
	ClaimScheduledCachePreparation(context.Context, string, string, time.Time) (bool, error)
	ReleaseScheduledCachePreparationClaim(context.Context, string, string) error
}

// runScheduledReleaseWorker starts due scheduled releases
// (ADR-20261021152201). Concurrent apid processes are safe: a start runs in
// one transaction that rechecks the schedule.
func (s *server) runScheduledReleaseWorker(ctx context.Context) {
	store, ok := s.scheduledReleases()
	if !ok {
		return
	}
	if candidates, ok := optional.As[scheduledCacheCandidates](store); ok {
		go s.runScheduledCacheCandidateWorker(ctx, store, candidates)
	}
	if prestages, ok := store.(scheduledCachePrestages); ok {
		go s.runScheduledCachePrestageWorker(ctx, store, prestages)
	}
	ticker := time.NewTicker(api.ScheduledReleaseCheckInterval)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 40*time.Second)
		s.startDueScheduledReleases(bounded, time.Now().UTC())
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) startDueScheduledReleases(ctx context.Context, now time.Time) {
	s.scheduledReleaseMu.Lock()
	defer s.scheduledReleaseMu.Unlock()
	store, ok := s.scheduledReleases()
	if !ok {
		return
	}
	// ADR 20261022140000: a break-glass pause holds due schedules; they are
	// decided on the first pass after it is lifted.
	if s.platformReleasePaused() {
		s.releaseMetrics.Pass(releasemetrics.WorkerScheduledReleases, now)
		return
	}
	passStarted := time.Now()
	due, err := store.DueScheduledReleasesPage(ctx, now, api.ScheduledReleaseBatch, s.scheduledReleaseCursor)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("scheduled releases: list due", "err", err)
			s.releaseMetrics.Error(releasemetrics.WorkerScheduledReleases)
		}
		return
	}
	s.releaseMetrics.Pass(releasemetrics.WorkerScheduledReleases, now)
	for _, sr := range due {
		if ctx.Err() != nil {
			return
		}
		if deadline, bounded := ctx.Deadline(); sr.CachePreparation.PlanVersion != "" && bounded &&
			time.Until(deadline) < scheduledCacheCaptureBudget+3*time.Second {
			return
		}
		// Advance past attempted rows, including waits and read errors. A
		// cancelled sweep leaves unattempted rows for the next tick.
		s.scheduledReleaseCursor = state.ReleaseScanCursor{At: sr.ReleaseAt, ID: sr.ID}
		if err := s.runScheduledRelease(ctx, store, sr, now.Add(time.Since(passStarted))); err != nil {
			s.log.Warn("scheduled releases: start", "schedule", sr.ID, "deployment", sr.DeploymentID, "err", err)
			s.releaseMetrics.Error(releasemetrics.WorkerScheduledReleases)
		}
	}
	if len(due) < api.ScheduledReleaseBatch {
		s.scheduledReleaseCursor = state.ReleaseScanCursor{}
	}
}

// runScheduledRelease decides one due schedule and acts on it.
func (s *server) runScheduledRelease(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, now time.Time) error {
	return s.runScheduledReleaseAttempt(ctx, store, sr, now, nil, scheduledCacheCutover)
}

func (s *server) runScheduledReleaseAttempt(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, now time.Time, cache *state.ScheduledReleaseCacheStart, mode scheduledCacheMode) error {
	if s.platformReleasePaused() {
		return nil
	}

	evaluatingAt := time.Now()
	early := now.Before(sr.ReleaseAt)
	if mode == scheduledCacheCutover && early ||
		mode == scheduledCacheCandidate && !sr.CachePreparation.StartCandidate ||
		mode == scheduledCachePrestage && (!early || sr.CachePreparation.PlanVersion == "") {
		return nil
	}
	app, err := s.store.AppByID(ctx, sr.AppID)
	if errors.Is(err, state.ErrNotFound) || err == nil && app.Status == state.AppDeleted {
		if mode != scheduledCacheCutover {
			return nil
		}
		_, err := store.FinishScheduledRelease(ctx, sr.ID, state.ScheduledReleaseCancelled, schedule.CodeAppDeleted, "the app was deleted", now)
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return err
	}
	if err != nil {
		return fmt.Errorf("read app: %w", err)
	}
	d, err := s.store.DeploymentByID(ctx, sr.DeploymentID)
	if err != nil {
		return fmt.Errorf("read release: %w", err)
	}
	siblings, err := s.scheduleSiblings(ctx, d)
	if err != nil {
		return err
	}
	decision := schedule.Decide(sr, d, siblings, now)
	delayReason := api.ScheduledCacheDelayReleaseGate
	if d.Status != state.DeployLive {
		delayReason = api.ScheduledCacheDelayCandidate
	}
	if decision.Action == schedule.ActionWait || decision.State == state.ScheduledReleaseExpired {
		// A release waiting for approval before its release command is not
		// a build that did not finish (ADR-20261020085706 amendment 14).
		// imaged closes it if the schedule ends first.
		if wait, err := approval.LoadReleaseCommandWait(ctx, s.store, app, d, now); err == nil && (wait.Pending() || wait.SandboxSuiteWindowOpen(d, now)) {
			decision = schedule.WaitOrExpire(sr, now, "it was still waiting for approval before its release command")
			delayReason = api.ScheduledCacheDelayReleaseGate
		}
	}
	var overridden []string
	if decision.Action == schedule.ActionStart {
		decision, overridden = s.scheduleStartChecks(ctx, sr, app, d, siblings, now)
	}
	if mode != scheduledCacheCutover {
		if decision.Action != schedule.ActionStart {
			return nil
		}
		if early {
			// Leave a worker interval for cutover before a short idle timeout.
			if idle := time.Duration(app.IdleTimeoutS) * time.Second; mode == scheduledCacheCandidate && idle > 0 &&
				now.Add(max(time.Second, idle-api.ScheduledReleaseCheckInterval)).Before(sr.ReleaseAt) {
				return nil
			}
			// A known freeze at release time also makes an early start unnecessary.
			if atRelease, _ := s.scheduleStartChecks(ctx, sr, app, d, siblings, sr.ReleaseAt); atRelease.Action != schedule.ActionStart {
				return nil
			}
		}
		if mode == scheduledCachePrestage {
			return s.prestageScheduledCache(ctx, store, sr, app, now.Add(time.Since(evaluatingAt)))
		}
		return s.startScheduledCacheCandidate(ctx, store, sr, app, now)
	}
	switch decision.Action {
	case schedule.ActionWait:
		s.recordScheduledCacheDelay(ctx, store, sr, delayReason)
		return nil
	case schedule.ActionEnd:
		return s.endSchedule(ctx, store, sr, app, d, decision, now)
	}
	ladder, _ := s.scheduleLadder(sr, siblings)
	if sr.CachePreparation.PlanVersion != "" {
		if ladder.TotalSteps != 0 {
			return s.endSchedule(ctx, store, sr, app, d, schedule.Blocked(
				schedule.CodeStartRefused, "Cache preparation requires an all-traffic-at-once schedule."), now)
		}
		if cache == nil {
			if sr.CachePreparation.StartCandidate {
				switch sr.CacheCandidateStart {
				case "":
					s.recordScheduledCacheDelay(ctx, store, sr, api.ScheduledCacheDelayCandidate)
					return nil // The candidate worker owns start attempts, including overdue releases.
				case api.ScheduledCacheCandidateStarting:
					s.recordScheduledCacheDelay(ctx, store, sr, api.ScheduledCacheDelayCandidate)
					return s.startScheduledCacheCandidate(ctx, store, sr, app, now)
				}
			}
			return s.prepareScheduledCache(ctx, store, sr, app, d, now)
		}
		if cache.Prepared == nil && sr.CachePreparation.FailurePolicy == api.ScheduledCacheHold {
			return s.endSchedule(ctx, store, sr, app, d, schedule.Blocked(api.CodeScheduledCacheHeld, cache.Detail), now)
		}
	}
	return s.startSchedule(ctx, store, sr, app, d, ladder, overridden, now.Add(time.Since(evaluatingAt)), cache)
}

func (s *server) prepareScheduledCache(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, d state.Deployment, now time.Time) error {
	claims, ok := optional.As[scheduledCacheClaims](store)
	if !ok {
		return s.endSchedule(ctx, store, sr, app, d, schedule.Blocked(
			api.CodeScheduledCacheHeld, "Scheduled cache preparation is unavailable."), now)
	}
	claim := uuid.NewString()
	acquired, err := claims.ClaimScheduledCachePreparation(ctx, sr.ID, claim, now)
	if err != nil {
		return err
	}
	if !acquired {
		if sr.CachePrestageInProgress {
			s.recordScheduledCacheDelay(ctx, store, sr, api.ScheduledCacheDelayPreparation)
		}
		return nil
	}
	defer s.releaseScheduledCacheClaim(ctx, claims, sr.ID, claim)

	if stages, ok := optional.As[scheduledCacheStageReader](store); ok && sr.CacheCandidateStart != api.ScheduledCacheCandidateFailed {
		stage, err := stages.ReadScheduledCacheStage(ctx, sr)
		if err != nil {
			return err
		}
		if stage.Prestaged && stage.Progress.AllReady() && stage.Fence.ExpiresAt.After(now.Add(api.CachePreparationMinRemaining)) {
			cache := &state.ScheduledReleaseCacheStart{ClaimID: claim, Prepared: &stage.Fence, Prestaged: true}
			return s.runScheduledReleaseAttempt(ctx, store, sr, now, cache, scheduledCacheCutover)
		}
	}
	return s.prepareScheduledCacheAtCutover(ctx, store, sr, app, d, now, claim)
}

func (s *server) prepareScheduledCacheAtCutover(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, d state.Deployment, now time.Time, claim string) error {
	captureStarted := time.Now()
	cache := &state.ScheduledReleaseCacheStart{ClaimID: claim}
	if sr.CacheCandidateStart == api.ScheduledCacheCandidateFailed {
		cache.Detail = sr.CacheCandidateStartDetail
		if cache.Detail == "" {
			cache.Detail = "The scheduled candidate could not become ready."
		}
	} else {
		cache.PreparedAtCutover = true
		capture, cancel := context.WithTimeout(ctx, scheduledCacheCaptureBudget)
		prepared, p := s.prepareCacheForTrafficChange(capture, app, d.ID, sr.CachePreparation.PlanVersion, claim, sr.ID)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p != nil {
			cache.Detail = schedule.ClipDetail(p.Detail)
		} else {
			cache.Prepared = &prepared
		}
	}
	// Re-read the release and its gates immediately before any cutover.
	return s.runScheduledReleaseAttempt(ctx, store, sr, now.Add(time.Since(captureStarted)), cache, scheduledCacheCutover)
}

// scheduleSiblings are the release's other live releases in its scope.
func (s *server) scheduleSiblings(ctx context.Context, d state.Deployment) ([]state.Deployment, error) {
	live, err := s.store.LiveDeployments(ctx, d.AppID)
	if err != nil {
		return nil, fmt.Errorf("read live releases: %w", err)
	}
	scope := func(v string) string {
		if v == "" {
			return api.DefaultEnvScope
		}
		return v
	}
	var out []state.Deployment
	for _, other := range live {
		if other.ID != d.ID && scope(other.Scope) == scope(d.Scope) {
			out = append(out, other)
		}
	}
	return out, nil
}

// scheduleStartChecks rechecks freezes, approvals and the canary worker
// before a start. It returns the start decision and the freezes the
// schedule's override covers now.
func (s *server) scheduleStartChecks(ctx context.Context, sr state.ScheduledRelease, app state.App, d state.Deployment, siblings []state.Deployment, now time.Time) (schedule.Decision, []string) {
	active, err := freeze.ActiveFor(ctx, s.store, app, d.Scope, now)
	if err != nil {
		s.log.Warn("scheduled releases: read freezes", "schedule", sr.ID, "err", err)
		return schedule.WaitOrExpire(sr, now, "Gregale could not read the deploy freezes"), nil
	}
	if blocking := schedule.UnoverriddenFreezes(active, sr.OverrideFreezeIDs); len(blocking) > 0 {
		return schedule.Blocked(api.CodeReleaseFrozen, freeze.Summary(app.Slug, blocking)), nil
	}
	if decision, ok := schedule.SchedulerStanding(ctx, s.store, sr, app, active, now); !ok {
		if decision.Action == schedule.ActionEnd {
			s.log.Warn("scheduled releases: scheduler may no longer release it", "schedule", sr.ID, "scheduled_by", sr.ScheduledBy)
		}
		return decision, nil
	}
	ladder, p := s.scheduleLadder(sr, siblings)
	if p != nil {
		return schedule.Blocked(schedule.CodeStartRefused, p.Detail), nil
	}
	if ladder.TotalSteps == 0 && schedule.Serving(siblings) {
		required, err := approval.CanaryRequired(ctx, s.store, app, d.Scope, "")
		if err != nil {
			return schedule.WaitOrExpire(sr, now, "Gregale could not read the approval policy"), nil
		}
		if required {
			return schedule.Blocked(api.CodeReleaseApprovalCanaryRequired,
				"the app requires approvals, which wait in a canary, and this release has none"), nil
		}
	}
	if ladder.TotalSteps > 0 {
		// The serving release may have changed its proxy since scheduling.
		if p := s.trafficIngressProblem(ctx, app, d, 1); p != nil {
			if p.Code == api.CodeReleaseIngressMismatch {
				return schedule.Blocked(p.Code, p.Detail), nil
			}
			return schedule.WaitOrExpire(sr, now, "Gregale could not read the serving release's companions"), nil
		}
	}
	if ladder.TotalSteps > 0 && !s.canaryWorkerReady(ctx) {
		return schedule.WaitOrExpire(sr, now, "the canary worker was unavailable"), nil
	}
	covered := make([]string, 0, len(active))
	for _, f := range active {
		covered = append(covered, f.ID)
	}
	return schedule.Decision{Action: schedule.ActionStart}, covered
}

// scheduleLadder is the canary a schedule starts with. Without a serving
// release there is nothing to compare a canary with, so the release takes
// all traffic, as a first deploy does.
func (s *server) scheduleLadder(sr state.ScheduledRelease, siblings []state.Deployment) (state.ScheduledReleaseLadder, *api.Problem) {
	spec, err := schedule.Spec(sr.Canary)
	if err != nil {
		return state.ScheduledReleaseLadder{}, api.ErrValidation("its stored canary could not be read")
	}
	ladder, p := schedule.Ladder(spec)
	if p != nil || !schedule.Serving(siblings) {
		return state.ScheduledReleaseLadder{}, p
	}
	return ladder, nil
}

func (s *server) canaryWorkerReady(ctx context.Context) bool {
	leases, ok := s.store.(state.SafeReleaseWorkerLeaseStore)
	if !ok {
		return false
	}
	ready, err := leases.SafeReleaseWorkerLeaseReady(ctx)
	return err == nil && ready
}

// startSchedule gives the release its first traffic.
func (s *server) startSchedule(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, d state.Deployment, ladder state.ScheduledReleaseLadder, overridden []string, now time.Time, cache *state.ScheduledReleaseCacheStart) error {
	started, err := store.StartScheduledRelease(ctx, state.ScheduledReleaseStart{
		ScheduleID: sr.ID, DeploymentID: d.ID, Ladder: ladder, Now: now, Cache: cache,
	})
	if cache != nil && cache.Prepared != nil && errors.Is(err, state.ErrPreparedCachePromotion) {
		// An invalidated advance preparation gets one fresh capture under
		// the current claim. Both attempts re-enter the ordinary release gates.
		if cache.Prestaged {
			return s.prepareScheduledCacheAtCutover(ctx, store, sr, app, d, now, cache.ClaimID)
		}
		// Traffic and the schedule state both rolled back.
		fallback := &state.ScheduledReleaseCacheStart{
			ClaimID:           cache.ClaimID,
			PreparedAtCutover: cache.PreparedAtCutover,
			Detail:            "The prepared responses were no longer ready at cutover. The plan, cache contents or gateway fleet may have changed.",
		}
		return s.runScheduledReleaseAttempt(ctx, store, sr, now, fallback, scheduledCacheCutover)
	}
	if err != nil {
		return s.scheduleStartFailed(ctx, store, sr, app, d, err, now)
	}
	s.releaseMetrics.Decision(releasemetrics.GuardSchedule, "started")
	if s.notif != nil {
		if err := s.notif.Notify(ctx, db.NotifyDeploymentChanged,
			fmt.Sprintf(`{"kind":"traffic","app_id":"%s","deployment_id":"%s","traffic_percent":%d}`,
				app.ID, started.ID, started.TrafficPercent)); err != nil {
			s.log.Warn("scheduled releases: notify deployment_changed", "deployment", started.ID, "err", err)
		}
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "release.schedule_started", &app.AccountID, map[string]any{
			"app": app.ID, "deployment": started.ID, "schedule": sr.ID, "release_at": sr.ReleaseAt.Format(time.RFC3339),
			"started_at":      now.UTC().Format(time.RFC3339),
			"traffic_percent": started.TrafficPercent, "canary_steps": started.CanaryTotalSteps, "scheduled_by": sr.ScheduledBy,
		})
		if len(overridden) > 0 {
			s.audit.Emit(ctx, "release.freeze_overridden", &app.AccountID, map[string]any{
				"app": app.ID, "freezes": overridden, "reason": sr.OverrideFreeze, "actor": sr.ScheduledBy, "schedule": sr.ID,
			})
		}
	}
	var cacheNotice string
	if cache != nil {
		s.releaseMetrics.ScheduledCacheCutover(now.Sub(sr.ReleaseAt), cache.Prestaged, cache.Prepared != nil)
		if cache.Prepared != nil {
			cacheNotice = "Prepared cache published with the release."
		} else {
			cacheNotice = "Release started with regular cache refresh. " + cache.Detail
		}
	}
	sr.StartedAt = &now
	s.notifySchedule(ctx, app, started, sr, alertchannels.EventScheduleStarted, cacheNotice)
	return nil
}

// scheduleStartFailed handles a start the traffic change refused. A release
// that changed under the worker is decided again on the next pass; a traffic
// gate's refusal ends the schedule; anything else is retried until the
// schedule's grace runs out.
func (s *server) scheduleStartFailed(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, d state.Deployment, err error, now time.Time) error {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil
	case errors.Is(err, state.ErrTrafficChangeDuringCanary), errors.Is(err, state.ErrDeploymentNotLive),
		errors.Is(err, state.ErrScheduledReleaseNotParked), errors.Is(err, state.ErrTrafficPercentSumInvalid):
		s.recordScheduledCacheDelay(ctx, store, sr, api.ScheduledCacheDelayReleaseGate)
		if decision := schedule.WaitOrExpire(sr, now, "it could not take traffic"); decision.Action == schedule.ActionEnd {
			return s.endSchedule(ctx, store, sr, app, d, decision, now)
		}
		return nil
	}
	if detail, refused := scheduleStartRefusal(err); refused {
		return s.endSchedule(ctx, store, sr, app, d, schedule.Blocked(schedule.CodeStartRefused, detail), now)
	}
	if decision := schedule.WaitOrExpire(sr, now, "Gregale could not start it"); decision.Action == schedule.ActionEnd {
		if endErr := s.endSchedule(ctx, store, sr, app, d, decision, now); endErr != nil {
			return endErr
		}
	}
	return err
}

// scheduleStartRefusal names a traffic gate's refusal in words a customer
// sees elsewhere for the same gate.
func scheduleStartRefusal(err error) (string, bool) {
	if p := trafficguard.PromotionProblem(err); p != nil {
		return p.Detail, true
	}
	if errors.Is(err, state.ErrMCPTaskCompatibilityGate) {
		return api.ErrMCPTaskCompatibilityGate(err.Error()).Detail, true
	}
	var drift *state.ReleaseEventHandlerRoutingDriftError
	if errors.As(err, &drift) {
		return drift.Error(), true
	}
	var removal *state.RouteRemovalBlockedError
	if errors.As(err, &removal) {
		return "the route removal guard refused it: " + removal.Error(), true
	}
	if errors.Is(err, state.ErrConflict) {
		return "the app's releases are managed by an environment, so this release cannot take traffic by itself", true
	}
	return "", false
}

// endSchedule ends a schedule without starting it. Blocked and expired
// schedules notify their channels.
func (s *server) endSchedule(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, d state.Deployment, decision schedule.Decision, now time.Time) error {
	ended, err := store.FinishScheduledRelease(ctx, sr.ID, decision.State, decision.Code, schedule.ClipDetail(decision.Detail), now)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("end schedule: %w", err)
	}
	kind, outcome := "release.schedule_cancelled", "ended"
	if decision.State == state.ScheduledReleaseBlocked || decision.State == state.ScheduledReleaseExpired {
		kind, outcome = "release.schedule_blocked", "blocked"
		s.notifySchedule(ctx, app, d, ended, alertchannels.EventScheduleBlocked, ended.OutcomeDetail)
	}
	s.releaseMetrics.Decision(releasemetrics.GuardSchedule, outcome)
	if s.audit != nil {
		s.audit.Emit(ctx, kind, &app.AccountID, map[string]any{
			"app": app.ID, "deployment": d.ID, "schedule": sr.ID, "state": decision.State, "code": decision.Code,
			"detail": ended.OutcomeDetail, "scheduled_by": sr.ScheduledBy,
		})
	}
	return nil
}

// notifySchedule records a schedule outcome for the schedule's channels; a
// failure to record it never changes the outcome.
func (s *server) notifySchedule(ctx context.Context, app state.App, d state.Deployment, sr state.ScheduledRelease, event, detail string) {
	store, ok := s.store.(state.ReleaseApprovalEventStore)
	if !ok || len(sr.NotifyChannelIDs) == 0 {
		return
	}
	payload, err := json.Marshal(schedule.Notice(event, app, d, sr, detail, s.releaseApprovalReviewURL(d.ID)))
	if err != nil {
		s.log.Warn("scheduled releases: encode notice", "deployment", d.ID, "err", err)
		return
	}
	outboxEvent := state.ReleaseApprovalEventScheduleStarted
	if event == alertchannels.EventScheduleBlocked {
		outboxEvent = state.ReleaseApprovalEventScheduleBlocked
	}
	if _, err := store.EnqueueReleaseApprovalEvent(ctx, state.ReleaseApprovalEvent{
		AccountID: app.AccountID, AppID: app.ID, DeploymentID: d.ID, Event: outboxEvent,
		ChannelIDs: sr.NotifyChannelIDs, Payload: payload,
	}, time.Now()); err != nil {
		s.log.Warn("scheduled releases: record notice", "deployment", d.ID, "event", outboxEvent, "err", err)
	}
}
