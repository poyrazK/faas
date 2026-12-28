package promotion_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestChangeComparesBuildsOfOneRevision(t *testing.T) {
	deployment := func(id, key, path string) state.Deployment {
		return state.Deployment{ID: id, SourceSHA256: "same", RootfsKey: key, RootfsPath: path}
	}
	for _, tt := range []struct {
		name           string
		source, target state.Deployment
		want           string
	}{
		{"same build", deployment("a", "k1", "/a"), deployment("b", "k1", "/b"), "unchanged"},
		{"rebuilt", deployment("a", "k1", "/a"), deployment("b", "k2", "/a"), "update"},
		{"rebuilt without keys", deployment("a", "", "/a"), deployment("b", "", "/b"), "update"},
		{"no recorded build", deployment("a", "", ""), deployment("b", "", ""), "unchanged"},
	} {
		if got := promotion.Change(state.App{Slug: "api"}, tt.source, true, tt.target, true).Kind; got != tt.want {
			t.Errorf("%s: kind %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestReleaseCommandProblem(t *testing.T) {
	sources := map[string]state.Deployment{"api": {ReleaseCommand: []string{"migrate"}}, "web": {}, "worker": {ReleaseCommand: []string{"seed"}}}
	skipped := promotion.SkippedReleaseCommands([]api.ProjectEnvironmentPromotionChange{
		{WorkloadSlug: "api", Kind: "update"}, {WorkloadSlug: "web", Kind: "update"}, {WorkloadSlug: "worker", Kind: "unchanged"}}, sources)
	if strings.Join(skipped, ",") != "api" {
		t.Fatalf("skipped = %v", skipped)
	}
	if problem := promotion.ReleaseCommandProblem(skipped, false); problem == nil || !strings.Contains(problem.Detail, "api") {
		t.Fatalf("problem = %+v", problem)
	}
	if problem := promotion.ReleaseCommandProblem(skipped, true); problem != nil {
		t.Fatalf("accepted skip was refused: %+v", problem)
	}
}

func TestRolloutActive(t *testing.T) {
	for _, tt := range []struct {
		name       string
		deployment state.Deployment
		want       bool
	}{
		{"none", state.Deployment{}, false},
		{"canary with steps left", state.Deployment{CanaryStep: 1, CanaryTotalSteps: 3}, true},
		{"finished canary", state.Deployment{CanaryStep: 3, CanaryTotalSteps: 3}, false},
		{"service rollout", state.Deployment{RolloutState: "rolling_out"}, true},
	} {
		if got := promotion.RolloutActive(tt.deployment); got != tt.want {
			t.Errorf("%s: %t, want %t", tt.name, got, tt.want)
		}
	}
}

func TestInterruptedNeedsAStaleRunningPromotion(t *testing.T) {
	now := time.Now()
	old := now.Add(-api.ProjectEnvironmentPromotionInterruptedAfter - time.Second)
	if api.ProjectEnvironmentPromotionInterruptedAfter <= api.ProjectEnvironmentPromotionTimeout {
		t.Fatal("a promotion that still runs could be called interrupted")
	}
	if !promotion.Interrupted(state.ProjectEnvironmentPromotion{Status: "running", UpdatedAt: old}, now) ||
		promotion.Interrupted(state.ProjectEnvironmentPromotion{Status: "running", UpdatedAt: now}, now) ||
		promotion.Interrupted(state.ProjectEnvironmentPromotion{Status: "failed", UpdatedAt: old}, now) {
		t.Fatal("interrupted verdict is wrong")
	}
}

// A graph into production needs values under "production"; a project serving
// from the default scope keeps them under "default". An unpinned full clone
// has no revision pins, which a graph needs.
func TestUsesReleaseGraph(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	account, err := store.CreateAccount(ctx, "graph-mode@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "graph-mode", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppEnvInScope(ctx, account.ID, app.ID, state.DefaultEnvScope, "A", "1"); err != nil {
		t.Fatal(err)
	}
	release := func(ttl int) *state.ProjectReleaseSet {
		return &state.ProjectReleaseSet{TTLSeconds: ttl, Members: []state.ProjectReleaseMember{{AppID: app.ID}}}
	}
	for _, tt := range []struct {
		name, to     string
		from, target *state.ProjectReleaseSet
		want         bool
	}{
		{"no graphs", "staging", nil, nil, false},
		{"target graph", "production", nil, release(60), true},
		{"unpinned clone", "staging", release(state.UnpinnedCloneReleaseTTLSeconds), nil, false},
		{"pinned source to a stage", "staging", release(3600), nil, true},
		{"pinned source to default-scope production", "production", release(3600), nil, false},
	} {
		got, err := promotion.UsesReleaseGraph(ctx, store, account.ID, tt.to, tt.from, tt.target)
		if err != nil || got != tt.want {
			t.Errorf("%s: %t %v, want %t", tt.name, got, err, tt.want)
		}
	}
}
