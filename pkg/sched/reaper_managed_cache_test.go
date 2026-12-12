package sched_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// A managed cache's idle timeout follows the cache bounds, not the plan's
// app bounds (ADR-20261116192126). The plan clamp parked a Hobby cache after
// 120 s and a Scale cache asked for 7200 s after 1200 s (prod hunt
// 2026-11-28).
func TestReapIdleManagedCacheUsesCacheBounds(t *testing.T) {
	now := time.Now()
	instances := []sched.InstanceInfo{
		// Hobby cache with the 900 s default, idle 200 s: an app would reap.
		{Instance: "cache-default", AppID: "c1", Plan: api.PlanHobby, ManagedCache: true,
			State: state.StateRunning, LastRequest: now.Add(-200 * time.Second)},
		// Scale cache asked for 7200 s, idle 1500 s: keep.
		{Instance: "cache-long", AppID: "c2", Plan: api.PlanScale, ManagedCache: true, IdleTimeoutS: 7200,
			State: state.StateRunning, LastRequest: now.Add(-1500 * time.Second)},
		// Same cache idle past its 7200 s: reap.
		{Instance: "cache-expired", AppID: "c3", Plan: api.PlanScale, ManagedCache: true, IdleTimeoutS: 7200,
			State: state.StateRunning, LastRequest: now.Add(-7300 * time.Second)},
		// An ordinary Hobby app idle 200 s still reaps at its plan default.
		{Instance: "app", AppID: "a1", Plan: api.PlanHobby,
			State: state.StateRunning, LastRequest: now.Add(-200 * time.Second)},
	}
	got := sched.ReapIdle(now, instances, nil, nil)
	if !equalSet(got, []string{"cache-expired", "app"}) {
		t.Fatalf("ReapIdle = %v, want [cache-expired app]", got)
	}
}
