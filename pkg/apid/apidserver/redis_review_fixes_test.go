// adr: 20261116192126 — a cache binding serves one environment (amendment 5).
package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Code review 2026-12-05: an app holds one binding per cache, so binding a
// second environment moved production's binding and cut production off.
// The second bind is refused and production keeps its binding.
func TestRedisBindSecondEnvironmentRefused(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "shop-web"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind production: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "shop-web", Environment: "stg", EnvKey: "STAGING_REDIS"}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_bound_other_environment") {
		t.Fatalf("bind stg over production: %d %s, want 409 redis_bound_other_environment", rec.Code, rec.Body.String())
	}
	cache, err := store.AppBySlug(t.Context(), "sessions")
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := store.GetManagedValkeyCacheGrant(t.Context(), cache.ID, web.ID); err != nil || !state.IsProductionScope(grant.Scope) || grant.EnvKey != "REDIS_URL" {
		t.Fatalf("production grant after the refused bind = %+v, %v", grant, err)
	}
	if _, err := store.GetAppSecretInScope(t.Context(), web.AccountID, web.ID, "stg", "STAGING_REDIS"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stg variable after the refused bind: %v, want not found", err)
	}
}

// Code review 2026-12-05: a Compose binding keeps the consumer's value shape
// (here a database index), which the copy did not recognise as the cache's.
func TestEnvironmentCopyDropsComposeShapedCacheValue(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	ctx := t.Context()
	cache, err := store.AppBySlug(ctx, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.GrantManagedValkeyCache(ctx, state.ManagedValkeyCacheGrant{CacheAppID: cache.ID, AppID: web.ID, AccountID: web.AccountID,
		EnvKey: "REDIS_URL", Source: api.RedisBindingSourceCompose, Scope: api.DefaultEnvScope}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppEnvInScope(ctx, web.AccountID, web.ID, api.DefaultEnvScope, "REDIS_URL", api.ManagedValkeyURL("sessions")+"/2"); err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, "POST", "/v1/projects/shop/environments", api.CreateProjectEnvironmentRequest{Slug: "qa", FromEnvironment: "production"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("copy: %d %s", rec.Code, rec.Body.String())
	}
	var created api.ProjectEnvironmentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Clone == nil ||
		!slices.Equal(created.Clone.CacheVariablesRemoved, []string{"shop-web REDIS_URL"}) {
		t.Fatalf("copy response %s: want cache_variables_removed [shop-web REDIS_URL]", rec.Body.String())
	}
}

// Code review 2026-12-05: a soft-deleted app kept a deleted environment's
// binding, and restoring it reconnected a new environment of that name.
func TestEnvironmentDeleteRevokesDeletedAppBinding(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	ctx := t.Context()
	if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "shop-web", Environment: "stg"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind stg: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.CompareAndSetAppStatus(ctx, web.ID, state.AppActive, state.AppDeleted); err != nil {
		t.Fatalf("soft-delete: %v", err)
	}
	if rec := e.Do(t, "DELETE", "/v1/projects/shop/environments/stg", nil, nil); rec.Code >= 300 {
		t.Fatalf("delete environment: %d %s", rec.Code, rec.Body.String())
	}
	cache, err := store.AppBySlug(ctx, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := store.GetManagedValkeyCacheGrant(ctx, cache.ID, web.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("deleted app's stg grant after the environment delete = %+v, %v; want not found", grant, err)
	}
}
