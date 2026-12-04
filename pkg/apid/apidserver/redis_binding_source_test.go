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

// A binding records its variable and what made it, cache listings return
// them, and an unbind with unset_env removes the variable the binding set
// (ADR-20261116192126 amendment 3): a deploy uses both to drop the bindings
// its gregale.yaml no longer declares, and only those.
func TestRedisBindingSourceListAndUnsetEnv(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	apidserver.MustSeedApp(t, e, "web")
	apidserver.MustSeedApp(t, e, "worker")
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	bind := func(req api.BindRedisCacheRequest) (int, string) {
		rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", req, nil)
		return rec.Code, rec.Body.String()
	}
	if code, body := bind(api.BindRedisCacheRequest{App: "web", Source: api.RedisBindingSourceCompose}); code != http.StatusBadRequest {
		t.Fatalf("compose source from the API: %d %s, want 400", code, body)
	}
	if code, body := bind(api.BindRedisCacheRequest{App: "web", Source: api.RedisBindingSourceManifest}); code != http.StatusOK {
		t.Fatalf("manifest bind: %d %s", code, body)
	}
	if code, body := bind(api.BindRedisCacheRequest{App: "worker", EnvKey: "CACHE_URL"}); code != http.StatusOK {
		t.Fatalf("hand bind: %d %s", code, body)
	}
	want := []api.RedisCacheBindingInfo{
		{App: "web", EnvKey: "REDIS_URL", Source: api.RedisBindingSourceManifest},
		{App: "worker", EnvKey: "CACHE_URL", Source: api.RedisBindingSourceCLI},
	}
	var listed api.ListRedisCachesResponse
	if rec := e.Do(t, "GET", "/v1/redis", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &listed) != nil ||
		len(listed.Caches) != 1 || !slices.Equal(listed.Caches[0].Bindings, want) {
		t.Fatalf("list: %d %s, want bindings %+v", rec.Code, rec.Body.String(), want)
	}
	var got api.RedisCache
	if rec := e.Do(t, "GET", "/v1/redis/sessions", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
		!slices.Equal(got.Bindings, want) {
		t.Fatalf("get: %d %s, want bindings %+v", rec.Code, rec.Body.String(), want)
	}

	web, err := store.AppBySlug(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	worker, err := store.AppBySlug(t.Context(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	// A plain unbind keeps the variable, as before.
	var unbound api.RedisCacheUnbinding
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/bindings/worker", nil, nil); rec.Code != http.StatusOK ||
		json.Unmarshal(rec.Body.Bytes(), &unbound) != nil || unbound.EnvUnset != "" {
		t.Fatalf("unbind worker: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.GetAppSecretInScope(t.Context(), worker.AccountID, worker.ID, api.DefaultEnvScope, "CACHE_URL"); err != nil {
		t.Fatalf("worker CACHE_URL after a plain unbind: %v", err)
	}
	// unset_env removes the variable that still holds the cache's URL.
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/bindings/web?unset_env=true", nil, nil); rec.Code != http.StatusOK ||
		json.Unmarshal(rec.Body.Bytes(), &unbound) != nil || unbound.EnvUnset != "REDIS_URL" {
		t.Fatalf("unbind web with unset_env: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.GetAppSecretInScope(t.Context(), web.AccountID, web.ID, api.DefaultEnvScope, "REDIS_URL"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("web REDIS_URL after unset_env: %v, want not found", err)
	}
	if rec := e.Do(t, "DELETE", "/v1/redis/sessions/bindings/web?unset_env=true", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second unbind: %d %s, want 404", rec.Code, rec.Body.String())
	}
}

// A bind records a config revision holding its variable. Without one the
// scope's latest revision no longer matched its values, and every env batch
// (MCP plan/apply) was refused as env_batch_revision_conflict until another
// write recorded a revision (agent eval rc.381).
func TestRedisBindRecordsAConfigRevision(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	apidserver.MustSeedApp(t, e, "web")
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "web"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind: %d %s", rec.Code, rec.Body.String())
	}
	web, err := store.AppBySlug(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	revisions, ok := store.(state.ConfigRevisionStore)
	if !ok {
		t.Fatal("store does not record config revisions")
	}
	got, err := revisions.ListConfigRevisions(t.Context(), web.ID, api.DefaultEnvScope, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("bind recorded no config revision")
	}
	latest := slices.MaxFunc(got, func(a, b state.ConfigRevision) int { return int(a.Revision - b.Revision) })
	if _, ok := latest.Secrets["REDIS_URL"]; !ok || latest.Source != state.ConfigSourceSecretSet {
		t.Fatalf("latest revision = %+v, want a secret.set holding REDIS_URL", latest)
	}
}

// unset_env leaves a variable the app has since pointed elsewhere.
func TestRedisUnbindUnsetEnvKeepsAChangedVariable(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	apidserver.MustSeedApp(t, e, "web")
	for _, name := range []string{"first", "second"} {
		if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: name, MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if rec := e.Do(t, "POST", "/v1/redis/first/bindings", api.BindRedisCacheRequest{App: "web", Source: api.RedisBindingSourceManifest}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind first: %d %s", rec.Code, rec.Body.String())
	}
	// REDIS_URL now points at second; first's grant still records it.
	if rec := e.Do(t, "POST", "/v1/redis/second/bindings", api.BindRedisCacheRequest{App: "web", Replace: true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind second over REDIS_URL: %d %s", rec.Code, rec.Body.String())
	}
	var unbound api.RedisCacheUnbinding
	if rec := e.Do(t, "DELETE", "/v1/redis/first/bindings/web?unset_env=true", nil, nil); rec.Code != http.StatusOK ||
		json.Unmarshal(rec.Body.Bytes(), &unbound) != nil || unbound.EnvUnset != "" {
		t.Fatalf("unbind first: %d %s, want no variable removed", rec.Code, rec.Body.String())
	}
	web, err := store.AppBySlug(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetAppSecretInScope(t.Context(), web.AccountID, web.ID, api.DefaultEnvScope, "REDIS_URL"); err != nil {
		t.Fatalf("REDIS_URL (second's) after unbinding first: %v", err)
	}
}

// gregale.yaml binding a cache the app already has by hand keeps it a hand
// binding, so removing the entry later can never unbind it.
func TestRedisManifestBindKeepsAHandBinding(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "web")
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	for _, source := range []string{"", api.RedisBindingSourceManifest} {
		if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "web", Source: source}, nil); rec.Code != http.StatusOK {
			t.Fatalf("bind (source %q): %d %s", source, rec.Code, rec.Body.String())
		}
	}
	var got api.RedisCache
	if rec := e.Do(t, "GET", "/v1/redis/sessions", nil, nil); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
		len(got.Bindings) != 1 || got.Bindings[0].Source != api.RedisBindingSourceCLI || !slices.Equal(got.BoundApps, []string{"web"}) {
		t.Fatalf("get: %d %s, want one hand binding", rec.Code, rec.Body.String())
	}
}
