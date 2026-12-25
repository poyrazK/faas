// adr: 20261225153000 — spare instances follow load and never keep an app awake.

package sched_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/sched/recentload"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSpareDemandNeeded(t *testing.T) {
	type reading struct {
		inflight int64
		requests uint64
	}
	start := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		name     string
		readings []reading
		after    time.Duration
		want     int
	}{
		{"no traffic", []reading{{}, {}, {}}, 0, 0},
		{"one probe is not load", []reading{{}, {1, 0}, {0, 1}}, 0, 0},
		{"a running app's past is not load", []reading{{0, 5000}, {0, 5000}}, 0, 0},
		{"two short requests", []reading{{0, 10}, {0, 12}}, 0, 1},
		{"one long request", []reading{{1, 0}, {1, 0}, {1, 0}}, 0, 1},
		{"peak over the window", []reading{{25, 0}, {3, 40}}, 0, 3},
		{"an instance leaving is not negative load", []reading{{2, 100}, {2, 40}}, 0, 1},
		{"load ages out", []reading{{25, 0}}, api.SpareInstancesWindow + time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d sched.SpareDemand
			now := start
			for _, r := range tc.readings {
				now = now.Add(time.Second)
				d.Observe(now, r.inflight, r.requests, true)
			}
			if got := d.Needed(now.Add(tc.after), 10); got != tc.want {
				t.Fatalf("needed = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestSpareAppFor(t *testing.T) {
	policy := func(p state.ScalingPolicy) *state.ScalingPolicy { return &p }
	for _, tc := range []struct {
		name                   string
		app                    state.App
		plan                   api.Plan
		spare, perInstance, mx int
	}{
		{"off", state.App{MaxConcurrency: 5, ScalingPolicy: policy(state.ScalingPolicy{})}, api.PlanPro, 0, 0, 0},
		{"hobby has none", state.App{MaxConcurrency: 2, ScalingPolicy: policy(state.ScalingPolicy{SpareInstances: 1})}, api.PlanHobby, 0, 0, 0},
		{"downgrade caps a stored value", state.App{MaxConcurrency: 20, ScalingPolicy: policy(state.ScalingPolicy{SpareInstances: 10, PerInstanceConcurrency: 4})}, api.PlanPro, 3, 4, 5},
		{"target and max_instances", state.App{MaxConcurrency: 5, ScalingPolicy: policy(state.ScalingPolicy{
			SpareInstances: 1, MaxInstances: 3, Target: &state.ScalingTarget{Metric: api.ScalingMetricConcurrentRequests, Value: 6},
		})}, api.PlanPro, 1, 6, 3},
		{"workers have none", state.App{MaxConcurrency: 5, WorkloadClass: state.WorkloadClassWorker, ScalingPolicy: policy(state.ScalingPolicy{SpareInstances: 1})}, api.PlanPro, 0, 0, 0},
		{"evicted app is not served", state.App{Status: state.AppEvictedCold, MaxConcurrency: 5, ScalingPolicy: policy(state.ScalingPolicy{SpareInstances: 1})}, api.PlanPro, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spare, perInstance, mx := sched.SpareAppFor(tc.app, tc.plan)
			if spare != tc.spare || perInstance != tc.perInstance || mx != tc.mx {
				t.Fatalf("got spare=%d perInstance=%d max=%d, want %d %d %d", spare, perInstance, mx, tc.spare, tc.perInstance, tc.mx)
			}
		})
	}
}

// spareLoad reports a fixed load and no per-instance activity.
type spareLoad struct {
	inflight int64
	requests uint64
}

func (s *spareLoad) SnapshotActivity(time.Time) map[string]sched.InstanceActivity { return nil }

func (s *spareLoad) AppLoad(string, map[string]struct{}, time.Time) (int64, uint64, bool) {
	return s.inflight, s.requests, true
}

// The tick admits demand plus the spare count, the reaper keeps those
// instances past their idle timeout, and once the load ages out it parks them
// all: spare instances never hold an app awake.
func TestSpareInstancesFollowLoad(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, store, api.PlanPro, 512, 5)
	if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{
		SetScalingPolicy: true,
		ScalingPolicy: &state.ScalingPolicy{
			SpareInstances: 2, Target: &state.ScalingTarget{Metric: api.ScalingMetricConcurrentRequests, Value: 10},
		},
	}); err != nil {
		t.Fatal(err)
	}
	engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	now := time.Now()
	load := &spareLoad{}
	loop := sched.NewLoop(nil, engine, sched.TestLog()).
		WithClock(func() time.Time { return now }).
		WithInstanceActivity(load)
	tick := func(d time.Duration) {
		now = now.Add(d)
		loop.RunSpareInstances(ctx)
	}

	loop.RunReaper(ctx)
	tick(time.Second)
	if n := sched.LiveCount(t, store, app.ID); n != 0 {
		t.Fatalf("quiet app runs %d instances, want 0", n)
	}

	load.inflight = 11 // two instances' worth, plus two spare
	tick(time.Second)
	if n := sched.LiveCount(t, store, app.ID); n != 4 {
		t.Fatalf("under load %d instances run, want 4", n)
	}
	load.inflight = 45 // five instances' worth: the plan's maximum holds
	tick(time.Second)
	if n := sched.LiveCount(t, store, app.ID); n != 5 {
		t.Fatalf("at the maximum %d instances run, want 5", n)
	}

	// Past the idle timeout with load still in the window: nothing parks.
	now = now.Add(10 * time.Minute)
	loop.RunSpareInstances(ctx)
	loop.RunReaper(ctx)
	if n := sched.LiveCount(t, store, app.ID); n != 5 {
		t.Fatalf("the reaper left %d instances under load, want 5", n)
	}

	load.inflight = 0
	tick(api.SpareInstancesWindow + time.Second)
	loop.RunReaper(ctx)
	if n := sched.LiveCount(t, store, app.ID); n != 0 {
		t.Fatalf("a quiet app kept %d instances, want 0", n)
	}
}

type spareGateway struct {
	appID    string
	inflight int64
}

func (g *spareGateway) Scrape(context.Context) (map[string]int64, error) { return nil, nil }

func (g *spareGateway) ScrapeLoad(context.Context) (map[string]int64, map[string]int64, error) {
	return nil, map[string]int64{g.appID: g.inflight}, nil
}

func spareTestApp(t *testing.T, store *state.MemStore, policy state.ScalingPolicy) state.App {
	t.Helper()
	name := uuid.NewString()
	account, err := store.CreateAccount(t.Context(), name+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: account.ID, Slug: "app-" + name, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(t.Context(), state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployLive,
	}); err != nil {
		t.Fatal(err)
	}
	policy.Target = &state.ScalingTarget{Metric: api.ScalingMetricConcurrentRequests, Value: 10}
	if _, err := store.UpdateApp(t.Context(), app.ID, state.UpdateAppParams{SetScalingPolicy: true, ScalingPolicy: &policy}); err != nil {
		t.Fatal(err)
	}
	return app
}

// min_instances and the scale-out cooldown are gates for a request's wake.
// Neither may stop a spare instance, and a spare instance must not start the
// cooldown that real traffic would then wait for.
func TestSpareInstancesPassTheRequestGates(t *testing.T) {
	for name, policy := range map[string]state.ScalingPolicy{
		"min_instances": {SpareInstances: 1, MinInstances: 1},
		"cooldown":      {SpareInstances: 1, ScaleOutCooldownS: 60},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			store := state.NewMemStore()
			app := spareTestApp(t, store, policy)
			engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			now := time.Now()
			load := &spareLoad{}
			loop := sched.NewLoop(nil, engine, sched.TestLog()).WithClock(func() time.Time { return now }).WithInstanceActivity(load)
			loop.RunReaper(ctx)
			for _, step := range []struct {
				inflight int64
				want     int
			}{{5, 2}, {15, 3}} {
				load.inflight = step.inflight
				now = now.Add(time.Second)
				loop.RunSpareInstances(ctx)
				if n := sched.LiveCount(t, store, app.ID); n != step.want {
					t.Fatalf("%d in flight: %d instances, want %d", step.inflight, n, step.want)
				}
			}
			got, err := store.AppByID(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.LastScaleOutAt != nil {
				t.Error("a spare instance started the scale-out cooldown")
			}
		})
	}
}

// The gateway's in-flight count covers every environment of an app, so
// requests to staging must not start production instances.
func TestSpareInstancesIgnoreOtherEnvironments(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	app := spareTestApp(t, store, state.ScalingPolicy{SpareInstances: 1})
	engine := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	now := time.Now()
	gateway := recentload.New(&spareGateway{appID: app.ID, inflight: 30}, 5, time.Second)
	loop := sched.NewLoop(nil, engine, sched.TestLog()).WithClock(func() time.Time { return now }).
		WithInstanceActivity(&spareLoad{}).WithRecentLoad(gateway)
	loop.RunReaper(ctx)
	tick := func() int {
		now = now.Add(time.Second)
		gateway.Touch(ctx, now)
		loop.RunSpareInstances(ctx)
		return sched.LiveCount(t, store, app.ID)
	}
	if n := tick(); n != 0 {
		t.Fatalf("production asleep: %d instances, want 0", n)
	}
	if err := engine.Ledger().Admit(sched.Request{Instance: "stage", AppID: app.ID, DeploymentID: "stage-release",
		DeploymentScope: "staging", EnvironmentKey: "scope:staging", Plan: api.PlanPro, RAMMB: 128, VCPU: 1}); err != nil {
		t.Fatal(err)
	}
	if n := tick(); n != 0 {
		t.Fatalf("only staging serves: %d production instances, want 0", n)
	}
	engine.Ledger().Release("stage")
	if _, err := engine.EnsureWake(ctx, app.ID, sched.TriggerGateway); err != nil {
		t.Fatal(err)
	}
	if n := tick(); n != 4 {
		t.Fatalf("production alone serves 30 waiting requests with %d instances, want 4", n)
	}
}

// One app's slow boot must not hold up another app's spare instances.
func TestSpareInstancesBootAppsIndependently(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	for range 2 {
		spareTestApp(t, store, state.ScalingPolicy{SpareInstances: 1})
	}
	release, boots := make(chan struct{}), make(chan struct{}, 8)
	var calls atomic.Int32
	vmm := &sched.FakeVMM{}
	vmm.SetColdBootHook(func() {
		first := calls.Add(1) == 1
		boots <- struct{}{}
		if first {
			<-release
		}
	})
	engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	loop := sched.NewLoop(nil, engine, sched.TestLog()).WithInstanceActivity(&spareLoad{inflight: 5})
	loop.RunReaper(ctx)
	loop.StartSpareInstances(ctx)
	for i := range 4 {
		select {
		case <-boots:
		case <-time.After(10 * time.Second):
			close(release)
			t.Fatalf("%d boots started while one was held, want 4", i)
		}
	}
	close(release)
	loop.RunSpareInstances(ctx)
}
