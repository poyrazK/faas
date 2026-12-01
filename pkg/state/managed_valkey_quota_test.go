package state_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestManagedValkeyCachesHaveTheirOwnPoolMem(t *testing.T) {
	managedValkeyQuotaSuite(t, state.NewMemStore())
}

func TestManagedValkeyCachesHaveTheirOwnPoolPG(t *testing.T) {
	store, _ := pgStore(t)
	managedValkeyQuotaSuite(t, store)
}

// managedValkeyQuotaSuite checks that a cache's app counts against the
// plan's caches, not its app slots, and that a plan too small for the
// account's caches refuses the newest ones (ADR-20261116192126 amendment 4).
func managedValkeyQuotaSuite(t *testing.T, store state.Store) {
	t.Helper()
	caches, ok := store.(state.ManagedValkeyStore)
	if !ok {
		t.Fatalf("%T does not implement ManagedValkeyStore", store)
	}
	ctx := context.Background()
	f := newRetentionFixture(t, store, "valkeyquota", api.PlanHobby)
	limits := api.MustLimitsFor(api.PlanHobby)
	newApp := func(slug string, cache bool) state.App {
		return state.App{AccountID: f.accountID, Slug: slug, Type: state.AppTypeApp, Runtime: "node22", RAMMB: 256,
			MaxConcurrency: 1, IdleTimeoutS: limits.IdleTimeoutS, ManagedCache: cache}
	}
	createCache := func(slug string) error {
		app, err := store.CreateAppIfUnderQuota(ctx, newApp(slug, true), limits)
		if err != nil {
			return err
		}
		_, err = caches.CreateManagedValkeyCache(ctx, state.ManagedValkeyCache{AppID: app.ID, AccountID: f.accountID,
			MemoryMB: 128, EvictionPolicy: api.ManagedValkeyDefaultEvictionPolicy})
		return err
	}
	if err := createCache("valkeyquota-cache"); err != nil {
		t.Fatalf("first cache: %v", err)
	}
	for i, slug := range []string{"valkeyquota-a", "valkeyquota-b", "valkeyquota-c", "valkeyquota-d", "valkeyquota-e"}[:limits.DeployedApps] {
		if _, err := store.CreateAppIfUnderQuota(ctx, newApp(slug, false), limits); err != nil {
			t.Fatalf("app %d beside a cache: %v", i, err)
		}
	}
	if n, err := store.CountDeployedApps(ctx, f.accountID); err != nil || n != limits.DeployedApps {
		t.Fatalf("CountDeployedApps = %d, %v; want %d (the cache uses no app slot)", n, err, limits.DeployedApps)
	}
	var qe *state.QuotaError
	if err := createCache("valkeyquota-cache2"); !errors.As(err, &qe) || qe.Kind != state.QuotaErrorKindRedisCaches ||
		qe.Limit != api.ManagedValkeyCachesFor(api.PlanHobby) || qe.Observed != 1 {
		t.Fatalf("second Hobby cache: %v, want a redis_caches quota error at 1 of 1", err)
	}

	apps, err := state.PlanSubjectApps(ctx, store, state.Account{ID: f.accountID, Plan: api.PlanHobby})
	if err != nil {
		t.Fatal(err)
	}
	cacheID := ""
	for _, app := range apps {
		if app.Slug == "valkeyquota-cache" {
			cacheID = app.ID
			if !app.ManagedCache {
				t.Fatalf("PlanSubjectApps left the cache unmarked: %+v", app)
			}
		} else if app.ManagedCache {
			t.Fatalf("PlanSubjectApps marked app %s as a cache", app.Slug)
		}
	}
	if over := state.AppsOverPlan(apps, limits); len(over) != 0 {
		t.Fatalf("Hobby with %d apps and a cache: over = %+v, want none", limits.DeployedApps, over)
	}
	if over := state.AppsOverPlan(apps, api.MustLimitsFor(api.PlanFree)); over[cacheID].RedisCaches != 1 {
		t.Fatalf("Free: cache overage = %+v, want RedisCaches 1", over[cacheID])
	}
}
