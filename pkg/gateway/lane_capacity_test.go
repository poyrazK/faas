// adr: 590
package gateway

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// prod 2026-11-19: a warm staging instance of an app with max_concurrency 1
// made every production request answer 429 app_concurrency_reached ("1
// already live") until the stage instance idled out. Each lane counts only
// its own instances against its limit.
func TestLaneCapacityCountSeparatesProductionFromStages(t *testing.T) {
	b := NewPGBackend(nil, nil, nil)
	b.appsPicker["app-1"] = &appPicker{
		weights: []deploymentWeight{{DeploymentID: "prod-new", Percent: 100}},
		sets: map[string]*targetSet{
			"stage": {entries: []Target{{NodeID: "node-a", InstanceID: "s1"}}},
		},
	}
	if got := b.LaneCapacityCount("app-1", ""); got != 0 {
		t.Fatalf("production lane counted %d instances, want 0 (the stage instance is not production's)", got)
	}
	if got := b.LaneCapacityCount("app-1", "prod-new"); got != 0 {
		t.Fatalf("exact production deployment counted %d, want 0", got)
	}
	if got := b.LaneCapacityCount("app-1", "stage"); got != 1 {
		t.Fatalf("stage lane counted %d, want 1", got)
	}
	if got := b.CapacityCount("app-1"); got != 1 {
		t.Fatalf("app-wide count=%d, want 1", got)
	}

	h := NewHandlerWith(b, NewMetrics(), nil)
	app := App{ID: "app-1", Plan: api.PlanScale, MaxConcurrency: 1}
	_, err := h.settleAtCapacity(t.Context(), app, "", api.MustLimitsFor(app.Plan), 1, func() PickResult { return PickResult{} })
	var problem *api.Problem
	if errors.As(err, &problem) && problem.Code == api.CodeAppConcurReached {
		t.Fatalf("a stage instance answered production 429 app_concurrency_reached: %v", err)
	}
	if !errors.Is(err, ErrInstanceSlotsSettling) {
		t.Fatalf("err=%v, want the retryable ErrInstanceSlotsSettling", err)
	}
}

// prod 2026-12-23: after an atomic release an app with max_concurrency 1 had
// two warm production releases. The admit fast path counted both against its
// stage, so a full clone answered 503 and schedd was never asked.
func TestAdmitFastPathCountsOnlyTheRequestedLane(t *testing.T) {
	const limit = 1 + api.RolloutConcurrencyGrant
	warm := func(ids ...string) *targetSet {
		set := &targetSet{}
		for _, id := range ids {
			set.entries = append(set.entries, Target{NodeID: "node-a", InstanceID: id})
		}
		return set
	}
	production := []deploymentWeight{{DeploymentID: "old", Percent: 100}, {DeploymentID: "new", Percent: 0}}
	for _, tc := range []struct {
		name, deployment, scope string
		weights                 []deploymentWeight
		sets                    map[string]*targetSet
		asksSchedd              bool
	}{
		{name: "stage beside two production releases", deployment: "stage", scope: "staging", weights: production,
			sets: map[string]*targetSet{"old": warm("p1"), "new": warm("p2")}, asksSchedd: true},
		{name: "production beside two stages", weights: production,
			sets: map[string]*targetSet{"stage": warm("s1"), "other": warm("s2")}, asksSchedd: true},
		{name: "full production", weights: production,
			sets: map[string]*targetSet{"old": warm("p1"), "new": warm("p2")}},
		{name: "full stage", deployment: "stage", scope: "staging", weights: production,
			sets: map[string]*targetSet{"stage": warm("s1", "s2")}},
		{name: "stage before the weights load", deployment: "stage", scope: "staging",
			sets: map[string]*targetSet{"old": warm("p1"), "new": warm("p2")}, asksSchedd: true},
		{name: "exact production revision outside the weights", deployment: "candidate", scope: "production", weights: production,
			sets: map[string]*targetSet{"old": warm("p1"), "new": warm("p2")}},
		{name: "weights not loaded", sets: map[string]*targetSet{"old": warm("p1"), "new": warm("p2")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheduler := NewFakeScheduler("node-a")
			b := NewPGBackend(nil, scheduler, nil)
			b.appsPicker["app-1"] = &appPicker{weights: tc.weights, sets: tc.sets}
			_, _, atCapacity, err := b.Admit(t.Context(), "app-1", tc.deployment, tc.scope, "", limit)
			if err != nil {
				t.Fatal(err)
			}
			if asked := scheduler.Calls() == 1; asked != tc.asksSchedd || atCapacity == tc.asksSchedd {
				t.Fatalf("asked schedd = %v, at capacity = %v; want asked = %v", asked, atCapacity, tc.asksSchedd)
			}
		})
	}
}
