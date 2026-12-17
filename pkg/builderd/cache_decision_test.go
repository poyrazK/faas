package builderd

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProcessOneDistinguishesImageAndDependencyReuse(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	source := filepath.Join(t.TempDir(), "source.tar.gz")
	makeTarballWithName(t, source, []string{"package.json", "index.js"})
	output := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(output, []byte("image"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm := &fakeVM{
		handle: BuildHandle{Instance: "build-test", DependencyCacheKey: strings.Repeat("a", 64), DependencyCacheRestored: true},
		out:    BuildOutcome{OCIImage: output},
	}
	b := New(store, &fakeNotifier{}, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.DiscardHandler))
	first, depID, _ := seedDeploymentWithSlugContext(t, ctx, store, source, "cache-first")
	run := func(buildID, deploymentID string) *api.DeploymentBuildCache {
		t.Helper()
		if _, err := b.ProcessOne(ctx, buildID); err != nil {
			t.Fatal(err)
		}
		dep, err := store.DeploymentByID(ctx, deploymentID)
		if err != nil {
			t.Fatal(err)
		}
		build, err := store.BuildByID(ctx, buildID)
		if err != nil {
			t.Fatal(err)
		}
		return state.DeploymentCacheDecision(dep, build)
	}
	if c := run(first, depID); c == nil || c.Status != "miss" || c.Reason != api.CacheReasonEntryMissing ||
		c.DependenciesRestored == nil || !*c.DependenciesRestored {
		t.Fatalf("expected an image miss with restored dependencies, got %+v", c)
	}
	second, next, _ := seedDeploymentForAccount(t, ctx, store, source, buildAccount(t, store, first), "cache-second")
	if c := run(second, next); c == nil || c.Status != "hit" || c.Reason != api.CacheReasonExactMatch ||
		c.DependenciesRestored != nil || vm.spawnCalls != 1 {
		t.Fatalf("expected whole image reuse with no second VM, got %+v spawns=%d", c, vm.spawnCalls)
	}
}

func TestCacheComparisonRequiresMatchingLiveScope(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "cache-diff@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "cache-diff", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	digest, key := strings.Repeat("a", 64), strings.Repeat("b", 64)
	prev, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployLive, SourceSHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	build, err := store.CreateBuild(ctx, prev.ID, prev.Kind, 32, "")
	if err != nil {
		t.Fatal(err)
	}
	if build, err = store.ClaimQueuedBuild(ctx, build.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetBuildCacheOutcome(ctx, build, "miss", key); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateBuildStatus(ctx, build.ID, state.BuildSucceeded, "", false, true); err != nil {
		t.Fatal(err)
	}
	b := &Builderd{store: store}
	for _, tc := range []struct{ scope, source, key, reason, compare string }{
		{prev.Scope, key, digest, api.CacheReasonSourceChanged, prev.ID},
		{prev.Scope, digest, digest, api.CacheReasonRecipeChanged, prev.ID},
		{prev.Scope, digest, key, api.CacheReasonEntryMissing, ""},
		{"other", key, digest, api.CacheReasonEntryMissing, ""},
		{prev.Scope, "", key, api.CacheReasonEntryMissing, ""},
	} {
		d := state.Deployment{ID: "next", AppID: prev.AppID, Scope: tc.scope, CreatedAt: prev.CreatedAt.Add(time.Second)}
		c := api.DeploymentBuildCache{Status: "miss", Reason: api.CacheReasonEntryMissing}
		b.compareBuildInputs(ctx, d, tc.source, tc.key, &c)
		if c.Reason != tc.reason || c.PreviousDeployment != tc.compare {
			t.Errorf("comparison %+v returned %+v", tc, c)
		}
	}
}

func TestCacheLookupReportsLeaseAndIntegrityFailures(t *testing.T) {
	cache := NewCache(t.TempDir())
	b := &Builderd{cache: cache, vm: &fakeVM{}, log: slog.New(slog.DiscardHandler)}
	r := testBuildCacheRecipe("source", FrameworkNode, api.PlanPro, "base")
	lookup := func(available bool, id, status, reason string) {
		t.Helper()
		entry, c := b.lookupCurrentCacheEntry(r, testBuildEnvironment, available, id)
		if c.Status != status || c.Reason != reason || entry.Path != "" {
			t.Fatalf("decision=%+v path=%q want %s/%s", c, entry.Path, status, reason)
		}
	}
	lookup(false, "dep", "miss", api.CacheReasonBuilderUnavailable)
	lookup(true, "dep", "miss", api.CacheReasonEntryMissing)
	f := filepath.Join(t.TempDir(), "layer")
	if err := os.WriteFile(f, []byte("layer"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cache.StoreBuild(r, f, 5); err != nil {
		t.Fatal(err)
	}
	lookup(true, "../bad", "miss", api.CacheReasonLeaseFailed)
	b.vm = &fakeVM{environmentErr: errors.New("restaged")}
	lookup(true, "dep", "invalidated", api.CacheReasonBuilderChanged)
	if err := os.Remove(filepath.Join(filepath.Dir(cache.entryPath(mustRecipeKey(t, r), r.Framework, r.Plan)), "artifact.sha256")); err != nil {
		t.Fatal(err)
	}
	lookup(true, "dep", "invalidated", api.CacheReasonEntryInvalid)
}
