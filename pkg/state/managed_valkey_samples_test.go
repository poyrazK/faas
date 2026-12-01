package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedValkeyCacheSamplesMem(t *testing.T) {
	managedValkeySamplesSuite(t, state.NewMemStore())
}

func TestManagedValkeyCacheSamplesPG(t *testing.T) {
	store, _ := pgStore(t)
	managedValkeySamplesSuite(t, store)
}

// managedValkeySamplesSuite checks the eviction delta and the reset rule:
// a new Valkey run on a deployment that already had one is a reset (the
// cache restarted empty); a new run on a new deployment (resize, update)
// is not, and a memory-snapshot wake keeps the run.
func managedValkeySamplesSuite(t *testing.T, store state.Store) {
	t.Helper()
	stats, ok := store.(state.ManagedValkeyStatsStore)
	if !ok {
		t.Fatalf("%T does not implement ManagedValkeyStatsStore", store)
	}
	ctx := context.Background()
	f := newRetentionFixture(t, store, "valkeysamples", api.PlanPro)
	t0 := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	run := func(c byte) string { return strings.Repeat(string(c), 40) }
	record := func(at time.Duration, deployment string, runID string, used, evicted int64) {
		t.Helper()
		if err := stats.RecordManagedValkeyCacheSample(ctx, state.ManagedValkeyCacheSample{
			AppID: f.appID, SampledAt: t0.Add(at), DeploymentID: deployment, InstanceID: "i-1", RunID: runID,
			UsedMemoryBytes: used, MaxmemoryBytes: 100, Keys: 10, EvictedKeys: evicted,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stats.LatestManagedValkeyCacheSample(ctx, f.appID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("latest of a cache with no samples: %v, want ErrNotFound", err)
	}
	record(0, "d1", run('a'), 40, 5)                // first sample of a run: no baseline, delta 0
	record(time.Minute, "d1", run('a'), 95, 12)     // +7 evictions, 95% used
	record(2*time.Minute, "d1", run('b'), 10, 0)    // restarted empty on d1: reset
	record(3*time.Minute, "d1", run('b'), 20, 3)    // +3
	record(4*time.Minute, "d2", run('c'), 30, 1)    // resize to d2: no reset, delta 0
	record(4*time.Minute, "d2", run('c'), 99, 1000) // same instant: dropped
	// Two gateway nodes writing out of order: the 7-minute sample lands
	// after the 8-minute one, which is re-based on it instead of counting
	// the evictions twice.
	record(6*time.Minute, "d3", run('d'), 25, 20) // first of run d: 0
	record(8*time.Minute, "d3", run('d'), 25, 50) // +30 for now
	record(7*time.Minute, "d3", run('d'), 25, 40) // +20; the 8-minute row becomes +10

	got, err := stats.ManagedValkeyCacheWindowStats(ctx, f.appID, t0, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// Memory counts only the newest deployment (d3, 25%), so the 95% on d1
	// stops counting once the cache moved on.
	want := state.ManagedValkeyCacheWindowStats{MaxUsedPct: 25, EvictedKeys: 7 + 3 + 20 + 10, Resets: 1, Samples: 8}
	if got != want {
		t.Fatalf("window stats = %+v, want %+v", got, want)
	}
	late, err := stats.ManagedValkeyCacheWindowStats(ctx, f.appID, t0.Add(150*time.Second), t0.Add(10*time.Minute))
	if err != nil || late.Resets != 0 || late.EvictedKeys != 3+20+10 || late.MaxUsedPct != 25 {
		t.Fatalf("window after the reset = %+v, %v; want no reset, 33 evictions, 25%%", late, err)
	}
	early, err := stats.ManagedValkeyCacheWindowStats(ctx, f.appID, t0, t0.Add(90*time.Second))
	if err != nil || early.MaxUsedPct != 95 || early.Samples != 2 {
		t.Fatalf("window on d1 = %+v, %v; want 95%% over 2 samples", early, err)
	}
	latest, err := stats.LatestManagedValkeyCacheSample(ctx, f.appID)
	if err != nil || latest.EvictedKeys != 50 || !latest.SampledAt.Equal(t0.Add(8*time.Minute)) {
		t.Fatalf("latest = %+v, %v; want the 8-minute sample", latest, err)
	}
	n, err := stats.DeleteManagedValkeyCacheSamplesBefore(ctx, t0.Add(2*time.Minute), 1000)
	if err != nil || n != 2 {
		t.Fatalf("delete before 2m = %d, %v; want 2", n, err)
	}
}
