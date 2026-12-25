// adr: 20261225153000 — spare instances follow load and never keep an app awake.

package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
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
