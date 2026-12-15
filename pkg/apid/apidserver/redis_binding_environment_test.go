// adr: 20261116192126 — a cache binding serves one environment (amendment 5).
package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// redisEnvironmentFixture is a Pro account with a project "shop" that has a
// "stg" environment, a project app "shop-web", a standalone app "solo" and a
// cache "sessions".
func redisEnvironmentFixture(t *testing.T) (apidserver.TestEnv, *state.MemStore, state.App) {
	t.Helper()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	acct := *e.Acct()
	ctx := t.Context()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "stg"}); err != nil {
		t.Fatal(err)
	}
	web, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-web", WorkloadName: "web",
		Type: state.AppTypeApp, Status: state.AppActive, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	apidserver.MustSeedApp(t, e, "solo")
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	return e, store, web
}

// Prod hunt 2026-12-05: a binding served every environment of its app.
// `--environment` binds one environment: the variable lands in that scope
// only and the grant records it, which the service proxy enforces.
func TestRedisBindEnvironment(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	ctx := t.Context()
	bind := func(req api.BindRedisCacheRequest) (int, api.RedisCacheBinding, string) {
		rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", req, nil)
		var out api.RedisCacheBinding
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	if code, _, body := bind(api.BindRedisCacheRequest{App: "shop-web", Environment: "nope"}); code != http.StatusNotFound {
		t.Fatalf("unknown environment: %d %s, want 404", code, body)
	}
	if code, _, body := bind(api.BindRedisCacheRequest{App: "solo", Environment: "stg"}); code != http.StatusBadRequest {
		t.Fatalf("standalone app with an environment: %d %s, want 400", code, body)
	}
	code, binding, body := bind(api.BindRedisCacheRequest{App: "shop-web", Environment: "stg"})
	if code != http.StatusOK || binding.Environment != "stg" {
		t.Fatalf("bind stg: %d %s", code, body)
	}
	if _, err := store.GetAppSecretInScope(ctx, web.AccountID, web.ID, "stg", "REDIS_URL"); err != nil {
		t.Fatalf("stg REDIS_URL: %v", err)
	}
	if _, err := store.GetAppSecretInScope(ctx, web.AccountID, web.ID, api.DefaultEnvScope, "REDIS_URL"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("production REDIS_URL after a stg bind: %v, want not found", err)
	}
	cache, err := store.AppBySlug(ctx, "sessions")
	if err != nil {
		t.Fatal(err)
	}
	grant, err := store.GetManagedValkeyCacheGrant(ctx, cache.ID, web.ID)
	if err != nil || grant.Scope != "stg" {
		t.Fatalf("grant = %+v, %v; want scope stg", grant, err)
	}
	var got api.RedisCache
	if rec := e.Do(t, "GET", "/v1/redis/sessions", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
		len(got.Bindings) != 1 || got.Bindings[0].Environment != "stg" {
		t.Fatalf("get: %d %s, want one stg binding", rec.Code, rec.Body.String())
	}
	// Unbinding with unset_env removes the variable from the bound scope.
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/bindings/shop-web?unset_env=true", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("unbind: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.GetAppSecretInScope(ctx, web.AccountID, web.ID, "stg", "REDIS_URL"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stg REDIS_URL after unbind: %v, want not found", err)
	}
	// Without an environment the binding is production's, as before.
	if code, binding, body := bind(api.BindRedisCacheRequest{App: "shop-web"}); code != http.StatusOK || binding.Environment != "" {
		t.Fatalf("bind production: %d %s", code, body)
	}
	if grant, err := store.GetManagedValkeyCacheGrant(ctx, cache.ID, web.ID); err != nil || grant.Scope != api.DefaultEnvScope {
		t.Fatalf("production grant = %+v, %v", grant, err)
	}
}

// Prod hunt 2026-12-05: `environment create --from production` copied the
// production cache's URL into the new environment. The copy now drops it and
// says so; the new environment gets a cache when one is bound to it.
func TestEnvironmentCopyDropsCacheURL(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	ctx := t.Context()
	if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "shop-web"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind: %d %s", rec.Code, rec.Body.String())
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
	if _, err := store.GetAppSecretInScope(ctx, web.AccountID, web.ID, "qa", "REDIS_URL"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("qa REDIS_URL after the copy: %v, want not found", err)
	}
	if _, err := store.GetAppSecretInScope(ctx, web.AccountID, web.ID, api.DefaultEnvScope, "REDIS_URL"); err != nil {
		t.Fatalf("production REDIS_URL after the copy: %v", err)
	}
}
