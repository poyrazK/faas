package apidserver

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type scheduledCacheWorkerTestStore struct {
	MemStore        *state.MemStore
	onCapture       func(context.Context)
	start           *state.ScheduledReleaseCacheStart
	candidateClaims int
	candidateResult string
	stage           state.ScheduledCacheStage
	rejectPrestage  bool
	startCalls      int
}

func (s *scheduledCacheWorkerTestStore) ClaimScheduledCachePreparation(context.Context, string, string, time.Time) (bool, error) {
	return true, nil
}

func (s *scheduledCacheWorkerTestStore) ReleaseScheduledCachePreparationClaim(context.Context, string, string) error {
	return nil
}

func (s *scheduledCacheWorkerTestStore) GetCacheDeployPlanSnapshot(ctx context.Context, _ string) (api.CacheDeployPlan, []state.ResponseCachePublicationRoute, error) {
	s.onCapture(ctx)
	return api.CacheDeployPlan{}, nil, nil
}

func (s *scheduledCacheWorkerTestStore) ReadScheduledCacheStage(context.Context, state.ScheduledRelease) (state.ScheduledCacheStage, error) {
	return s.stage, nil
}

func (s *scheduledCacheWorkerTestStore) StartScheduledRelease(ctx context.Context, start state.ScheduledReleaseStart) (state.Deployment, error) {
	s.startCalls++
	if s.rejectPrestage && start.Cache != nil && start.Cache.Prestaged {
		return state.Deployment{}, state.ErrPreparedCachePromotion
	}
	s.start = start.Cache
	return s.MemStore.DeploymentByID(ctx, start.DeploymentID)
}

func (s *scheduledCacheWorkerTestStore) ListScheduledCacheCandidateStarts(context.Context, time.Time, int) ([]state.ScheduledRelease, error) {
	return nil, nil
}

func (s *scheduledCacheWorkerTestStore) ClaimScheduledCacheCandidateStart(context.Context, string, string, time.Time) (bool, error) {
	s.candidateClaims++
	return true, nil
}

func (s *scheduledCacheWorkerTestStore) RecordScheduledCacheCandidateStart(_ context.Context, _, _, result, _ string) (bool, error) {
	s.candidateResult = result
	return true, nil
}

func (s *scheduledCacheWorkerTestStore) ExpireScheduledCacheCandidateStart(context.Context, string, string) (bool, error) {
	return false, nil
}

func TestScheduledCacheWorkerFailurePolicies(t *testing.T) {
	for _, tc := range []struct {
		name, policy, blockedCode string
		freezeDuringCapture       bool
		candidateStartFailed      bool
		prestaged, invalidated    bool
	}{
		{name: "hold", policy: api.ScheduledCacheHold, blockedCode: api.CodeScheduledCacheHeld},
		{name: "regular refresh", policy: api.ScheduledCacheRegularRefresh},
		{name: "failed start holds", policy: api.ScheduledCacheHold, blockedCode: api.CodeScheduledCacheHeld, candidateStartFailed: true},
		{name: "failed start falls back", policy: api.ScheduledCacheRegularRefresh, candidateStartFailed: true},
		{name: "use ready prestage", policy: api.ScheduledCacheHold, prestaged: true},
		{name: "retry once after invalidated stage", policy: api.ScheduledCacheRegularRefresh, prestaged: true, invalidated: true},
		{name: "recheck release gates", policy: api.ScheduledCacheRegularRefresh, blockedCode: api.CodeReleaseFrozen, freezeDuringCapture: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, now := t.Context(), time.Now().UTC()
			store := &scheduledCacheWorkerTestStore{MemStore: state.NewMemStore()}
			account, err := store.MemStore.CreateAccount(ctx, "cache-schedule@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.MemStore.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "cache-schedule", Type: state.AppTypeApp, Status: state.AppActive})
			if err != nil {
				t.Fatal(err)
			}
			d, err := store.MemStore.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
				ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: state.DeployPending, TrafficPercentExplicit: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MemStore.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			sr, _, err := store.MemStore.ScheduleRelease(ctx, state.ScheduledRelease{AccountID: account.ID, AppID: app.ID,
				DeploymentID: d.ID, ReleaseAt: now, CachePreparation: api.ScheduledCachePreparation{
					PlanVersion: now.Format(time.RFC3339Nano), FailurePolicy: tc.policy,
				}}, "", "", now)
			if err != nil {
				t.Fatal(err)
			}
			expectedReason := "saved cache plan changed"
			if tc.candidateStartFailed {
				expectedReason = "candidate start timed out"
				sr.CachePreparation.StartCandidate = true
				sr.CacheCandidateStart = api.ScheduledCacheCandidateFailed
				sr.CacheCandidateStartDetail = expectedReason
			}
			captures := 0
			if tc.prestaged {
				store.stage = state.ScheduledCacheStage{
					Fence:     state.PreparedCacheFence{StageID: "prestage", PlanVersion: sr.CachePreparation.PlanVersion, ExpiresAt: now.Add(time.Minute)},
					Progress:  api.CacheStagingProgress{Prepared: true, ReadyGateways: 2, ServingGateways: 2},
					Prestaged: true,
				}
				store.rejectPrestage = tc.invalidated
			}
			store.onCapture = func(ctx context.Context) {
				captures++
				if tc.candidateStartFailed {
					t.Fatal("a failed start must use the selected fallback policy")
				}
				if tc.freezeDuringCapture {
					_, err := store.MemStore.CreateReleaseFreeze(ctx, state.ReleaseFreeze{AccountID: account.ID, AppID: app.ID,
						Kind: state.ReleaseFreezeWindow, StartsAt: &now, Reason: "hold production"}, 1, now)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			wrapped := statetest.NewMem(store)
			s := &server{store: wrapped, log: slog.Default()}
			if err := s.runScheduledRelease(ctx, wrapped, sr, now); err != nil {
				t.Fatal(err)
			}
			if tc.prestaged && !tc.invalidated {
				if captures != 0 || store.startCalls != 1 || store.start == nil || !store.start.Prestaged {
					t.Fatalf("ready stage was not reused: %d captures, %d starts, %+v", captures, store.startCalls, store.start)
				}
				return
			}
			if tc.invalidated && (captures != 1 || store.startCalls != 2 || store.start == nil || !store.start.PreparedAtCutover) {
				t.Fatalf("invalid stage should be retried once before fallback: %d captures, %d starts, %+v", captures, store.startCalls, store.start)
			}
			sr, err = store.MemStore.ScheduledRelease(ctx, sr.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.blockedCode != "" {
				if sr.State != state.ScheduledReleaseBlocked || sr.OutcomeCode != tc.blockedCode || store.start != nil {
					t.Fatalf("blocked decision = %+v, start = %+v", sr, store.start)
				}
			} else if store.start == nil || store.start.Prepared != nil || !strings.Contains(store.start.Detail, expectedReason) {
				t.Fatalf("regular refresh decision = %+v", store.start)
			}
		})
	}
}

func TestScheduledCacheCandidateWorkerRespectsOptInAndCutoverGates(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		optedIn, futureFreeze, wantClaim bool
		idleTimeout                      int
	}{
		{name: "no opt-in"},
		{name: "opted-in", optedIn: true, wantClaim: true},
		{name: "freeze starts before cutover", optedIn: true, futureFreeze: true},
		{name: "wait until closer with a short idle timeout", optedIn: true, idleTimeout: 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, now := t.Context(), time.Now().UTC()
			store := &scheduledCacheWorkerTestStore{MemStore: state.NewMemStore(), onCapture: func(context.Context) {}}
			account, err := store.MemStore.CreateAccount(ctx, "candidate-schedule@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.MemStore.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "candidate-schedule", Type: state.AppTypeApp,
				Status: state.AppActive, IdleTimeoutS: tc.idleTimeout})
			if err != nil {
				t.Fatal(err)
			}
			d, err := store.MemStore.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
				ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: state.DeployPending, TrafficPercentExplicit: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.MemStore.MarkDeploymentLive(ctx, d.ID); err != nil {
				t.Fatal(err)
			}
			releaseAt := now.Add(30 * time.Second)
			sr, _, err := store.MemStore.ScheduleRelease(ctx, state.ScheduledRelease{AccountID: account.ID, AppID: app.ID,
				DeploymentID: d.ID, ReleaseAt: releaseAt, CachePreparation: api.ScheduledCachePreparation{
					PlanVersion: now.Format(time.RFC3339Nano), FailurePolicy: api.ScheduledCacheHold, StartCandidate: tc.optedIn,
				}}, "", "", now)
			if err != nil {
				t.Fatal(err)
			}
			if tc.futureFreeze {
				freezeAt := now.Add(10 * time.Second)
				if _, err := store.MemStore.CreateReleaseFreeze(ctx, state.ReleaseFreeze{AccountID: account.ID, AppID: app.ID,
					Kind: state.ReleaseFreezeWindow, StartsAt: &freezeAt, Reason: "hold at cutover"}, 1, now); err != nil {
					t.Fatal(err)
				}
			}
			wrapped := statetest.NewMem(store)
			s := &server{store: wrapped, log: slog.Default()}
			if err := s.runScheduledRelease(ctx, wrapped, sr, now); err != nil || store.candidateClaims != 0 || store.start != nil {
				t.Fatalf("normal worker ran before cutover: %v, %d claims, %+v start", err, store.candidateClaims, store.start)
			}
			if err := s.runScheduledReleaseAttempt(ctx, wrapped, sr, now, nil, scheduledCacheCandidate); err != nil {
				t.Fatal(err)
			}
			if (store.candidateClaims == 1) != tc.wantClaim || store.start != nil {
				t.Fatalf("candidate worker made %d claims and traffic start %+v", store.candidateClaims, store.start)
			}
			if tc.wantClaim && store.candidateResult != api.ScheduledCacheCandidateFailed {
				t.Fatalf("candidate worker did not record a rejected cache plan: %q", store.candidateResult)
			}
		})
	}
}

func TestScheduledCacheStagingViewRequiresFreshnessThroughCutover(t *testing.T) {
	now := time.Now()
	sr := state.ScheduledRelease{ReleaseAt: now.Add(20 * time.Second)}
	stage := state.ScheduledCacheStage{
		Fence:     state.PreparedCacheFence{StageID: "prestage", ExpiresAt: now.Add(25 * time.Second)},
		Progress:  api.CacheStagingProgress{Prepared: true, ReadyGateways: 2, ServingGateways: 2},
		Prestaged: true,
	}
	if got := scheduledCacheStagingView(sr, stage); got.State != "refresh_needed" || got.FreshUntil != nil {
		t.Fatalf("short-lived preparation advertised as ready: %+v", got)
	}
	stage.Fence.ExpiresAt = now.Add(time.Minute)
	stage.Progress.ReadyGateways = 1
	if got := scheduledCacheStagingView(sr, stage); got.State != "staging" || got.ReadyGateways != 1 || got.ServingGateways != 2 {
		t.Fatalf("partial gateway readiness = %+v", got)
	}
	stage.Progress.ReadyGateways = 2
	if got := scheduledCacheStagingView(sr, stage); got.State != "ready" {
		t.Fatalf("ready through cutover = %+v", got)
	}
}
