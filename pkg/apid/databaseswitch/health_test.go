package databaseswitch_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/databaseswitch"
	"github.com/onebox-faas/faas/pkg/state"
)

func checkingSwitch(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		t.Fatal("probed before saving the health window")
		return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
	}
	h.databases.target.State = "ready"
	h.runUntil(state.DatabaseSwitchDraining, 12)
	h.completeDrain()
	h.runUntil(state.DatabaseSwitchResuming, 6)
	sw := h.tick()
	view := databaseswitch.View(sw, nil)
	if !h.cutovers.resumed || h.cutovers.fenced || h.snapshots != 1 || sw.ActivatedAt == nil ||
		view.Phase != "checking_health" || view.HealthStatus != "checking" || api.DatabaseSwitchFinished(view.Phase) {
		t.Fatalf("expected a resumed app awaiting health, got %+v", view)
	}
	if _, err := h.store.RequestDatabaseSwitchCancel(t.Context(), sw.AccountID, sw.AppID, sw.ID, h.clock); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted cancellation after activation: %v", err)
	}
	return h
}

func TestDatabaseSwitchHealthSurvivesRestart(t *testing.T) {
	h := checkingSwitch(t)
	h.worker.Ownership = func(ctx context.Context, sw state.DatabaseSwitch) (context.Context, error) {
		t.Fatal("HTTP verification re-entered managed database ownership retries")
		return ctx, nil
	}
	start := h.sw.PhaseStartedAt
	calls := slices.Clone(h.cutovers.calls)
	if undone, err := h.store.ReleasesUndoneByDatabaseSwitches(t.Context(), h.sw.AppID, h.sw.Scope); err != nil || !slices.Contains(undone, h.sw.FromDeploymentID) {
		t.Fatalf("pending check lost the migration guard: %v, %v", undone, err)
	}
	h.worker.CheckHealth = func(ctx context.Context, sw state.DatabaseSwitch) databaseswitch.HealthReport {
		deadline, ok := ctx.Deadline()
		if !ok || sw.ID != h.sw.ID {
			t.Fatal("unbounded or unrelated probe")
		}
		if time.Until(deadline) <= 2*api.RouteHealthProbeRequestTimeout {
			t.Fatal("database switch worker cut the configured multi-path round short")
		}
		return databaseswitch.HealthReport{Result: databaseswitch.HealthHTTPError}
	}
	if sw := h.tick(); sw.HealthStatus != "checking" || sw.LastErrorCode != "health_http_error" || !sw.PhaseStartedAt.Equal(start) {
		t.Fatalf("cold start did not retry: %+v", sw)
	}
	restarted := *h.worker
	h.worker = &restarted
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	for i := 1; i <= 3; i++ {
		if sw := h.tick(); sw.HealthStatus != "checking" || sw.Verification.Current.Successes != i || sw.LastErrorCode != "" {
			t.Fatalf("unstable result after round %d: %+v", i, sw)
		}
	}
	sw := h.tick()
	view := databaseswitch.View(sw, nil)
	if view.Phase != "completed" || view.HealthStatus != "passed" || view.LastErrorCode != "" || view.FinishedAt == "" {
		t.Fatalf("failed verification: %+v", view)
	}
	if !slices.Equal(calls, h.cutovers.calls) || h.snapshots != 1 || h.databases.restores != 1 {
		t.Fatalf("a retry repeated the cutover: %v", h.cutovers.calls)
	}
	if !slices.Equal(h.events[len(h.events)-2:], []databaseswitch.Event{databaseswitch.EventCheckingHealth, databaseswitch.EventCompleted}) {
		t.Fatalf("wrong verification events: %v", h.events)
	}
}

func TestDatabaseSwitchVerifierRecoversAbandonedLease(t *testing.T) {
	h := checkingSwitch(t)
	start := h.sw.Verification.Current.StartedAt
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		stop()
		return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
	}
	h.worker.Tick(ctx)

	restarted := *h.worker
	probes := 0
	restarted.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		probes++
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	h.clock = start.Add(api.DatabaseSwitchCheckInterval)
	restarted.Tick(t.Context())
	if probes != 0 {
		t.Fatal("reclaimed a live lease")
	}

	h.clock = start.Add(4 * api.DatabaseSwitchCheckInterval)
	restarted.Tick(t.Context())
	sw, err := h.store.DatabaseSwitch(t.Context(), h.sw.AccountID, h.sw.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run := sw.Verification.Current; probes != 1 || run.Status != "checking" || run.Rounds != 1 || run.Successes != 1 || !run.StartedAt.Equal(start) {
		t.Fatalf("new worker did not continue the original window: %+v, %d probes", run, probes)
	}
}

func TestDatabaseSwitchVerifierRenewsLeaseDuringSlowRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := checkingSwitch(t)
		anchor := time.Now()
		h.worker.Now = func() time.Time { return h.clock.Add(time.Since(anchor)) }
		h.worker.CheckHealth = func(ctx context.Context, sw state.DatabaseSwitch) databaseswitch.HealthReport {
			delay := 4 * api.DatabaseSwitchCheckInterval
			time.Sleep(delay)
			if ctx.Err() != nil || !h.worker.Now().After(*sw.LeaseUntil) {
				t.Fatal("probe did not survive beyond the original lease")
			}
			now := h.worker.Now()
			claimed, err := h.store.ClaimDueDatabaseSwitchChecks(ctx, "competing", now, now.Add(time.Minute), 1)
			if err != nil || len(claimed) != 0 {
				t.Fatalf("active probe lost its lease: %+v %v", claimed, err)
			}
			return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
		}
		if run := h.tick().Verification.Current; run.Rounds != 1 || run.Successes != 1 {
			t.Fatalf("renewed probe did not save: %+v", run)
		}
	})
}

type checkSaveFailure struct {
	state.DatabaseSwitchStore
	attempts          int
	commitBeforeError bool
}

func (s *checkSaveFailure) SaveDatabaseSwitch(ctx context.Context, sw state.DatabaseSwitch, now time.Time) (state.DatabaseSwitch, error) {
	s.attempts++
	if s.attempts == 1 {
		if s.commitBeforeError {
			if _, err := s.DatabaseSwitchStore.SaveDatabaseSwitch(ctx, sw, now); err != nil {
				return state.DatabaseSwitch{}, err
			}
		}
		return state.DatabaseSwitch{}, errors.New("temporary save failure")
	}
	return s.DatabaseSwitchStore.SaveDatabaseSwitch(ctx, sw, now)
}

func TestDatabaseSwitchVerifierRetriesSaveWithoutReprobing(t *testing.T) {
	h := checkingSwitch(t)
	store := &checkSaveFailure{DatabaseSwitchStore: h.store}
	h.worker.Store = store
	probes := 0
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		probes++
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	if run := h.tick().Verification.Current; store.attempts != 2 || probes != 1 || run.Successes != 1 {
		t.Fatalf("observation not retried: %d saves, %d probes, %+v", store.attempts, probes, run)
	}
}

func TestDatabaseSwitchVerifierObservesCommittedSaveAfterLostReply(t *testing.T) {
	h := checkingSwitch(t)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	for range 3 {
		h.tick()
	}
	store := &checkSaveFailure{DatabaseSwitchStore: h.store, commitBeforeError: true}
	h.worker.Store = store
	before := len(h.events)
	if sw := h.tick(); sw.HealthStatus != "passed" || store.attempts != 2 {
		t.Fatalf("expected terminal save and fenced retry: %+v, %d attempts", sw, store.attempts)
	}
	if events := h.events[before:]; !slices.Equal(events, []databaseswitch.Event{databaseswitch.EventCompleted}) {
		t.Fatalf("committed verification did not emit exactly one completion: %v", events)
	}
	h.tick()
	if len(h.events) != before+1 {
		t.Fatalf("completion repeated: %v", h.events)
	}
}

func TestDatabaseSwitchHealthSharesBatchWithoutBlocking(t *testing.T) {
	h := checkingSwitch(t)
	other := checkingSwitch(t).sw
	ctx := t.Context()
	if _, err := h.store.CreateApp(ctx, state.App{ID: other.AppID, AccountID: other.AccountID, Slug: "second"}); err != nil {
		t.Fatal(err)
	}
	initial := other
	initial.Verification = nil
	if _, err := h.store.CreateDatabaseSwitch(ctx, initial); err != nil {
		t.Fatal(err)
	}
	// Only the second switch is due at its original creation time. Copy
	// its progress so both checks become due together on the next tick.
	rows, err := h.store.ClaimDueDatabaseSwitches(ctx, "setup", other.CreatedAt, h.clock.Add(time.Minute), 2)
	if err != nil || len(rows) != 1 || rows[0].ID != other.ID {
		t.Fatalf("claim second switch: %+v %v", rows, err)
	}
	other.LeaseToken = rows[0].LeaseToken
	if _, err := h.store.SaveDatabaseSwitch(ctx, other, h.clock); err != nil {
		t.Fatal(err)
	}
	h.worker.Observe = nil
	first, second := make(chan struct{}), make(chan struct{})
	h.worker.CheckHealth = func(ctx context.Context, sw state.DatabaseSwitch) databaseswitch.HealthReport {
		started, peer := first, second
		if sw.ID == other.ID {
			started, peer = second, first
		}
		close(started)
		select {
		case <-peer:
			return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
		case <-ctx.Done():
			t.Error("a gateway wait blocked the other app's check")
			return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
		}
	}
	if got := h.tick(); got.Verification.Current.Successes != 1 {
		t.Fatalf("first switch: %+v", got)
	}
	if got, err := h.store.DatabaseSwitch(ctx, other.AccountID, other.ID); err != nil || got.Verification.Current.Successes != 1 {
		t.Fatalf("second switch: %+v %v", got, err)
	}
}

func TestDatabaseSwitchRunVerifiesWhileLifecycleStepIsBlocked(t *testing.T) {
	h := checkingSwitch(t)
	slow := newHarness(t).sw
	slow.CreatedAt = h.sw.RetryAt.Add(-time.Second)
	ctx := t.Context()
	if _, err := h.store.CreateApp(ctx, state.App{ID: slow.AppID, AccountID: slow.AccountID, Slug: "slow"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.CreateDatabaseSwitch(ctx, slow); err != nil {
		t.Fatal(err)
	}
	// The older lifecycle step is due first. Its provider work will only
	// return on shutdown, so it must not hold up another app's probe.
	h.clock = h.clock.Add(api.DatabaseSwitchCheckInterval)
	databaseStarted := make(chan struct{})
	probeStarted := make(chan struct{})
	h.worker.Ownership = func(ctx context.Context, sw state.DatabaseSwitch) (context.Context, error) {
		if sw.ID != slow.ID {
			t.Errorf("verification entered the database lifecycle: %s", sw.ID)
			return ctx, errors.New("unexpected lifecycle step")
		}
		close(databaseStarted)
		<-ctx.Done()
		return ctx, ctx.Err()
	}
	h.worker.CheckHealth = func(ctx context.Context, sw state.DatabaseSwitch) databaseswitch.HealthReport {
		if sw.ID != h.sw.ID {
			t.Errorf("unexpected switch in verification: %s", sw.ID)
			return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
		}
		select {
		case <-databaseStarted:
			close(probeStarted)
			return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
		case <-ctx.Done():
			return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
		}
	}
	runCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.worker.Run(runCtx)
	}()
	defer func() {
		stop()
		<-done
	}()
	select {
	case <-probeStarted:
	case <-runCtx.Done():
		t.Fatal("another app's database step prevented the probe from starting")
	}
}

func TestDatabaseSwitchHealthFailurePreservesActivation(t *testing.T) {
	for _, tc := range []struct {
		result databaseswitch.HealthResult
		code   string
	}{
		{databaseswitch.HealthUnavailable, "health_timeout"},
		{databaseswitch.HealthHTTPError, "health_http_error"},
		{databaseswitch.HealthWrongRevision, "health_wrong_revision"},
		{databaseswitch.HealthSuperseded, "health_release_changed"},
		{databaseswitch.HealthDatabaseChanged, "health_database_changed"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h := checkingSwitch(t)
			h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
				return databaseswitch.HealthReport{Result: tc.result}
			}
			sw := h.runUntil(state.DatabaseSwitchCompleted, 12)
			view := databaseswitch.View(sw, nil)
			if view.Phase != "health_failed" || !api.DatabaseSwitchFinished(view.Phase) || view.FailureCode != tc.code ||
				view.HealthStatus != "failed" || view.ActivatedAt == "" || view.FinishedAt == "" {
				t.Fatalf("health failure not surfaced: %+v", view)
			}
			if h.releases.live[sw.Scope] != sw.TargetDeploymentID || slices.Contains(h.cutovers.calls, "cancel") ||
				slices.Contains(h.events, databaseswitch.EventCompleted) || h.events[len(h.events)-1] != databaseswitch.EventHealthFailed {
				t.Fatalf("post-commit failure compensated or reported success: %v %v", h.events, h.cutovers.calls)
			}
			if undone, err := h.store.ReleasesUndoneByDatabaseSwitches(t.Context(), sw.AppID, sw.Scope); err != nil || !slices.Contains(undone, sw.FromDeploymentID) {
				t.Fatalf("lost migration guard: %v, %v", undone, err)
			}
		})
	}
}

func TestDatabaseSwitchHealthLateProofCannotPass(t *testing.T) {
	h := checkingSwitch(t)
	deadline := h.sw.Verification.Current.StartedAt.Add(2 * time.Minute)
	h.clock = deadline.Add(-15 * time.Second)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		// Expire the health window while this step still owns its lease.
		h.clock = deadline
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	if sw := h.tick(); sw.HealthStatus != "failed" || sw.FailureCode != "health_timeout" {
		t.Fatalf("accepted expired response: %+v", sw)
	}
}

func TestDatabaseSwitchHealthDeadlineKeepsCompletedFailure(t *testing.T) {
	h := checkingSwitch(t)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthHTTPError, Probes: []api.DatabaseSwitchProbe{{
			Path: "/ready", Status: api.PromotionServingFailed, HTTPStatus: 503, ObservedDeploymentID: h.sw.TargetDeploymentID, CheckedAt: h.clock,
		}}}
	}
	previous := h.tick().Verification.Current
	deadline := previous.StartedAt.Add(2 * time.Minute)
	h.clock = deadline.Add(-15 * time.Second)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		h.clock = deadline
		return databaseswitch.HealthReport{Result: databaseswitch.HealthUnavailable}
	}
	sw := h.tick()
	run := sw.Verification.Current
	if sw.FailureCode != "health_http_error" || run.Rounds != previous.Rounds || !slices.Equal(run.Probes, previous.Probes) {
		t.Fatalf("deadline discarded the last completed failure: %+v", run)
	}
}

func TestDatabaseSwitchHealthSkippedIsExplicit(t *testing.T) {
	h := checkingSwitch(t)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthSkipped}
	}
	if sw := h.tick(); sw.Phase != state.DatabaseSwitchCompleted || sw.HealthStatus != "skipped" {
		t.Fatalf("unsupported workload: %+v", sw)
	}
}

func TestDatabaseSwitchHealthStreakResets(t *testing.T) {
	h := checkingSwitch(t)
	result, path := databaseswitch.HealthPassed, "/ready"
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		probe := api.DatabaseSwitchProbe{Path: path, Status: api.PromotionServingVerified, HTTPStatus: 200, CheckedAt: h.clock}
		if result == databaseswitch.HealthHTTPError {
			probe.HTTPStatus = 503
			probe.Status = api.PromotionServingFailed
		}
		return databaseswitch.HealthReport{Result: result, Probes: []api.DatabaseSwitchProbe{probe}}
	}
	h.tick()
	h.tick()
	result = databaseswitch.HealthHTTPError
	failed := h.tick().Verification.Current
	if failed.StableSince != nil || failed.Successes != 0 || failed.LastFailure == nil || failed.LastFailure.HTTPStatus != 503 {
		t.Fatalf("failure: %+v", failed)
	}
	result = databaseswitch.HealthPassed
	h.tick()
	h.tick()
	path = "/new"
	if run := h.tick().Verification.Current; run.Successes != 1 || run.Status != "checking" {
		t.Fatalf("changed paths: %+v", run)
	}
	old := *h.worker
	h.worker = &old
	sw := h.runUntil(state.DatabaseSwitchCompleted, 3)
	run := sw.Verification.Current
	if run.Status != "passed" || run.Successes != 4 || run.Rounds != 9 || run.LastFailure == nil || run.LastFailure.Path != "/ready" {
		t.Fatalf("lost history or success: %+v", run)
	}
}

func TestDatabaseSwitchRecheckNeverRepeatsCutover(t *testing.T) {
	h := checkingSwitch(t)
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthSuperseded}
	}
	failed := h.tick()
	calls := slices.Clone(h.cutovers.calls)
	queued, err := h.store.QueueDatabaseSwitchVerification(t.Context(), failed, h.clock)
	if err != nil || !queued.RecheckingHealth() {
		t.Fatalf("queue: %+v %v", queued, err)
	}
	if _, err := h.store.QueueDatabaseSwitchVerification(t.Context(), failed, h.clock); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("second queue: %v", err)
	}
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	// There must be no way to restore, refence, promote or resume from this path.
	h.worker.Databases, h.worker.Cutovers, h.worker.Releases = nil, nil, nil
	for range 4 {
		h.tick()
	}
	got := h.sw
	if got.WorkPending() || got.HealthStatus != "failed" || got.FailureCode != failed.FailureCode || !got.FinishedAt.Equal(*failed.FinishedAt) ||
		got.Verification.Current.Status != "passed" || got.Verification.Current.ID != queued.Verification.Current.ID ||
		len(got.Verification.History) != 1 || got.Verification.History[0].Code != "health_release_changed" ||
		!slices.Equal(calls, h.cutovers.calls) || h.events[len(h.events)-1] != databaseswitch.EventRecheckPassed {
		t.Fatalf("recovery: %+v events %v", got, h.events)
	}
	if _, err := h.store.QueueDatabaseSwitchVerification(t.Context(), got, h.clock); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("passed check accepted: %v", err)
	}
}

func TestDatabaseSwitchHealthUsesBothPolicyThresholds(t *testing.T) {
	h := newHarnessWithSwitch(t, false, func(_ *harness, sw *state.DatabaseSwitch) {
		sw.Verification = &api.DatabaseSwitchVerification{Policy: api.DatabaseSwitchHealthPolicy{TimeoutSeconds: 100, StabilizeSeconds: 5, ConsecutiveSuccesses: 5}}
	})
	h.worker.CheckHealth = func(context.Context, state.DatabaseSwitch) databaseswitch.HealthReport {
		return databaseswitch.HealthReport{Result: databaseswitch.HealthPassed}
	}
	h.databases.target.State = "ready"
	h.runUntil(state.DatabaseSwitchDraining, 12)
	h.completeDrain()
	sw := h.runUntil(state.DatabaseSwitchCompleted, 12)
	if sw.Verification.Current.Successes != 5 {
		t.Fatalf("ignored required rounds: %+v", sw.Verification.Current)
	}
}
