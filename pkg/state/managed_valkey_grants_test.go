package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedValkeyCacheGrantsMem(t *testing.T) {
	managedValkeyGrantsSuite(t, state.NewMemStore())
}

func TestManagedValkeyCacheGrantsPG(t *testing.T) {
	store, _ := pgStore(t)
	managedValkeyGrantsSuite(t, store)
}

// managedValkeyGrantsSuite checks that a grant records its variable and
// source, that the latest grant owns the row, and that the account listing
// and the revoke return them (ADR-20261116192126 amendment 3).
func managedValkeyGrantsSuite(t *testing.T, store state.Store) {
	t.Helper()
	grants, ok := store.(state.ManagedValkeyGrantStore)
	if !ok {
		t.Fatalf("%T does not implement ManagedValkeyGrantStore", store)
	}
	ctx := context.Background()
	f := newRetentionFixture(t, store, "valkeygrants", api.PlanPro)
	limits := api.MustLimitsFor(api.PlanPro)
	apps := map[string]string{}
	for _, slug := range []string{"valkeygrants-web", "valkeygrants-worker"} {
		app, err := store.CreateAppIfUnderQuota(ctx, state.App{AccountID: f.accountID, Slug: slug, Type: state.AppTypeApp,
			Runtime: "node22", RAMMB: limits.RAMMB, MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS}, limits)
		if err != nil {
			t.Fatal(err)
		}
		apps[slug] = app.ID
	}
	grant := func(app, envKey, source string) {
		t.Helper()
		if err := grants.GrantManagedValkeyCache(ctx, state.ManagedValkeyCacheGrant{
			CacheAppID: f.appID, AppID: apps[app], AccountID: f.accountID, EnvKey: envKey, Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	grant("valkeygrants-web", "REDIS_URL", state.ManagedValkeyGrantSourceManifest)
	grant("valkeygrants-web", "CACHE_URL", state.ManagedValkeyGrantSourceManifest)    // a repeat records the new variable
	grant("valkeygrants-worker", "QUEUE_URL", "")                                     // empty source is a hand binding
	grant("valkeygrants-worker", "QUEUE_URL", state.ManagedValkeyGrantSourceManifest) // the manifest never takes a hand binding over

	listed, err := grants.ListAccountManagedValkeyCacheGrants(ctx, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	want := []state.ManagedValkeyCacheGrant{
		{CacheAppID: f.appID, AppSlug: "valkeygrants-web", EnvKey: "CACHE_URL", Source: state.ManagedValkeyGrantSourceManifest},
		{CacheAppID: f.appID, AppSlug: "valkeygrants-worker", EnvKey: "QUEUE_URL", Source: state.ManagedValkeyGrantSourceCLI},
	}
	if len(listed) != len(want) {
		t.Fatalf("listed %+v, want %+v", listed, want)
	}
	for i := range want {
		got := listed[i]
		if got.CacheAppID != want[i].CacheAppID || got.AppSlug != want[i].AppSlug || got.EnvKey != want[i].EnvKey || got.Source != want[i].Source {
			t.Fatalf("listed[%d] = %+v, want %+v", i, got, want[i])
		}
	}
	if other, err := grants.ListAccountManagedValkeyCacheGrants(ctx, "00000000-0000-0000-0000-000000000001"); err != nil || len(other) != 0 {
		t.Fatalf("another account's listing = %+v, %v", other, err)
	}
	perCache, err := grants.ListManagedValkeyCacheGrants(ctx, f.appID)
	if err != nil || len(perCache) != 2 || perCache[0].AppSlug != "valkeygrants-web" || perCache[1].Source != state.ManagedValkeyGrantSourceCLI {
		t.Fatalf("per-cache listing = %+v, %v", perCache, err)
	}
	// `redis connect` loads the carrier app by AppID; Postgres left it empty,
	// so every session on prod answered "not bound" (2026-12-08).
	if perCache[0].AppID != apps["valkeygrants-web"] || perCache[1].AppID != apps["valkeygrants-worker"] {
		t.Fatalf("per-cache listing app ids = %q, %q; want %q, %q", perCache[0].AppID, perCache[1].AppID, apps["valkeygrants-web"], apps["valkeygrants-worker"])
	}
	// Both stores fill the same fields, so a caller tested on MemStore reads
	// the same grant on Postgres.
	for _, g := range perCache {
		if g.AccountID != f.accountID {
			t.Fatalf("per-cache listing account = %q, want %q", g.AccountID, f.accountID)
		}
	}
	if got, err := grants.GetManagedValkeyCacheGrant(ctx, f.appID, apps["valkeygrants-web"]); err != nil || got.EnvKey != "CACHE_URL" || got.AccountID != f.accountID {
		t.Fatalf("get = %+v, %v", got, err)
	}
	// A hand binding takes a manifest one over.
	grant("valkeygrants-web", "CACHE_URL", state.ManagedValkeyGrantSourceCLI)
	if got, err := grants.GetManagedValkeyCacheGrant(ctx, f.appID, apps["valkeygrants-web"]); err != nil || got.Source != state.ManagedValkeyGrantSourceCLI {
		t.Fatalf("after a hand rebind = %+v, %v", got, err)
	}
	grant("valkeygrants-web", "CACHE_URL", state.ManagedValkeyGrantSourceManifest)

	revoked, err := grants.RevokeManagedValkeyCacheGrant(ctx, f.appID, apps["valkeygrants-web"])
	if err != nil || revoked.EnvKey != "CACHE_URL" || revoked.Source != state.ManagedValkeyGrantSourceCLI || revoked.AccountID != f.accountID {
		t.Fatalf("revoke = %+v, %v; want the hand binding of CACHE_URL", revoked, err)
	}
	if _, err := grants.GetManagedValkeyCacheGrant(ctx, f.appID, apps["valkeygrants-web"]); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("get after revoke: %v, want ErrNotFound", err)
	}
	if _, err := grants.RevokeManagedValkeyCacheGrant(ctx, f.appID, apps["valkeygrants-web"]); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second revoke: %v, want ErrNotFound", err)
	}
	if slugs, err := grants.ListManagedValkeyCacheGrantees(ctx, f.appID); err != nil || len(slugs) != 1 || slugs[0] != "valkeygrants-worker" {
		t.Fatalf("grantees after revoke = %v, %v", slugs, err)
	}
}
