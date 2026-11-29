package apidserver_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// An app already bound to a cache was let through under any variable name:
// binding it again with --env DATABASE_URL replaced the database URL. A
// plain variable was not seen at all. Only a variable that already holds
// this cache's URL is rewritten without --replace.
func TestRedisCacheBindOverwriteGuardChecksTheValue(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	apidserver.MustSeedApp(t, e, "web")
	for _, name := range []string{"first", "second"} {
		if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: name, MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	bind := func(cache string, req api.BindRedisCacheRequest) (int, string) {
		req.App = "web"
		rec := e.Do(t, "POST", "/v1/redis/"+cache+"/bindings", req, nil)
		return rec.Code, rec.Body.String()
	}
	if code, body := bind("first", api.BindRedisCacheRequest{}); code != http.StatusOK {
		t.Fatalf("bind first: %d %s", code, body)
	}
	if code, body := bind("second", api.BindRedisCacheRequest{EnvKey: "DATABASE_URL"}); code != http.StatusOK {
		t.Fatalf("bind second as DATABASE_URL: %d %s", code, body)
	}
	if code, body := bind("first", api.BindRedisCacheRequest{EnvKey: "DATABASE_URL"}); code != http.StatusConflict || !strings.Contains(body, "redis_binding_env_exists") {
		t.Fatalf("bound app, other variable: %d %s, want 409 redis_binding_env_exists", code, body)
	}
	if code, body := bind("first", api.BindRedisCacheRequest{}); code != http.StatusOK {
		t.Fatalf("rebind first under its own REDIS_URL: %d %s", code, body)
	}

	web, err := store.AppBySlug(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppEnvInScope(t.Context(), web.AccountID, web.ID, api.DefaultEnvScope, "CACHE_URL", "redis://elsewhere:6379"); err != nil {
		t.Fatal(err)
	}
	if code, body := bind("first", api.BindRedisCacheRequest{EnvKey: "CACHE_URL"}); code != http.StatusConflict {
		t.Fatalf("plain CACHE_URL: %d %s, want 409", code, body)
	}
	if code, body := bind("first", api.BindRedisCacheRequest{EnvKey: "CACHE_URL", Replace: true}); code != http.StatusOK {
		t.Fatalf("plain CACHE_URL --replace: %d %s", code, body)
	}
	envs, err := store.ListAppEnvInScope(t.Context(), web.AccountID, web.ID, api.DefaultEnvScope)
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range envs {
		if env.Key == "CACHE_URL" {
			t.Fatalf("plain CACHE_URL kept after --replace; the app would have two values")
		}
	}
}

// A Hobby cache created at 448 MB, the maximum before the VM reserved
// fragmentation room, could not change its idle timeout (the unchanged size
// failed the new 384 MB check), and an update asked for a 568 MB VM on a
// 512 MB plan.
func TestRedisCacheAboveTheNewPlanMaximum(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanHobby)
	store := *e.Store()
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "big", MemoryMB: 384}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	app, err := store.AppBySlug(t.Context(), "big")
	if err != nil {
		t.Fatal(err)
	}
	if dep, err := store.LatestDeployment(t.Context(), app.ID); err == nil {
		if err := store.UpdateDeploymentStatus(t.Context(), dep.ID, state.DeployLive, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.UpdateManagedValkeyCache(t.Context(), app.ID, 448, api.ManagedValkeyDefaultEvictionPolicy); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, "PATCH", "/v1/redis/big", api.UpdateRedisCacheRequest{IdleTimeoutS: 1800}, map[string]string{"Idempotency-Key": "idle"}); rec.Code != http.StatusOK {
		t.Fatalf("idle change on a 448 MB Hobby cache: %d %s, want 200", rec.Code, rec.Body.String())
	}
	rec := e.Do(t, "PATCH", "/v1/redis/big", api.UpdateRedisCacheRequest{EvictionPolicy: "allkeys-lfu", IdleTimeoutS: 3600}, map[string]string{"Idempotency-Key": "policy"})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_cache_exceeds_plan") ||
		!strings.Contains(rec.Body.String(), "--memory 384 --evict") {
		t.Fatalf("policy change on a 448 MB Hobby cache: %d %s, want 409 redis_cache_exceeds_plan", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "POST", "/v1/redis/big/upgrade", nil, map[string]string{"Idempotency-Key": "upgrade"}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_cache_exceeds_plan") {
		t.Fatalf("update of a 448 MB Hobby cache: %d %s, want 409 redis_cache_exceeds_plan", rec.Code, rec.Body.String())
	}
	// The refused change kept the idle timeout it had.
	if after, err := store.AppBySlug(t.Context(), "big"); err != nil || after.IdleTimeoutS != 1800 {
		t.Fatalf("idle timeout after a refused change = %d, %v; want 1800", after.IdleTimeoutS, err)
	}
}

// A deleted cache can be purged (the name-taken refusal sends customers
// there) and restored through the deleted-apps routes.
func TestDeletedManagedCacheReachesDeletedAppRoutes(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "gone", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	app, err := store.AppBySlug(t.Context(), "gone")
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, "DELETE", "/v1/redis/gone", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/v1/deleted-apps/" + app.ID + "/restore", "/v1/deleted-apps/" + app.ID + "/purge"} {
		if rec := e.Do(t, "POST", path, nil, nil); strings.Contains(rec.Body.String(), "managed_cache_app") {
			t.Errorf("POST %s: %d %s, want it to reach the deleted-apps handler", path, rec.Code, rec.Body.String())
		}
	}
}
