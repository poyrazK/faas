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
	record(0, "d1", run('a'), 40, 5)                // first sample: no reset, delta 5
	record(time.Minute, "d1", run('a'), 95, 12)     // +7 evictions, 95% used
	record(2*time.Minute, "d1", run('b'), 10, 0)    // restarted empty on d1: reset
	record(3*time.Minute, "d1", run('b'), 20, 3)    // +3
	record(4*time.Minute, "d2", run('c'), 30, 1)    // resize to d2: no reset, delta 1
	record(4*time.Minute, "d2", run('c'), 99, 1000) // same instant: dropped

	got, err := stats.ManagedValkeyCacheWindowStats(ctx, f.appID, t0, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := state.ManagedValkeyCacheWindowStats{MaxUsedPct: 95, EvictedKeys: 5 + 7 + 0 + 3 + 1, Resets: 1, Samples: 5}
	if got != want {
		t.Fatalf("window stats = %+v, want %+v", got, want)
	}
	late, err := stats.ManagedValkeyCacheWindowStats(ctx, f.appID, t0.Add(150*time.Second), t0.Add(10*time.Minute))
	if err != nil || late.Resets != 0 || late.EvictedKeys != 4 || late.MaxUsedPct != 30 {
		t.Fatalf("window after the reset = %+v, %v; want no reset, 4 evictions, 30%%", late, err)
	}
	latest, err := stats.LatestManagedValkeyCacheSample(ctx, f.appID)
	if err != nil || latest.UsedMemoryBytes != 30 || !latest.SampledAt.Equal(t0.Add(4*time.Minute)) {
		t.Fatalf("latest = %+v, %v; want the 4-minute sample", latest, err)
	}
	n, err := stats.DeleteManagedValkeyCacheSamplesBefore(ctx, t0.Add(2*time.Minute), 1000)
	if err != nil || n != 2 {
		t.Fatalf("delete before 2m = %d, %v; want 2", n, err)
	}
}
