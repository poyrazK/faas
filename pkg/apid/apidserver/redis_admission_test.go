package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// Prod hunt 2026-11-28: nine concurrent creates all passed the count check
// and left an account at 12 of 10 caches. Creates now count under the
// account's cache lock.
func TestRedisCacheConcurrentCreatesKeepThePlanCount(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro) // 3 caches
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: fmt.Sprintf("race-%d", i), MemoryMB: 32}, nil)
			codes[i] = rec.Code
		}()
	}
	wg.Wait()
	created := 0
	for _, code := range codes {
		if code == http.StatusCreated {
			created++
		}
	}
	var list api.ListRedisCachesResponse
	rec := e.Do(t, "GET", "/v1/redis", nil, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || created != 3 || len(list.Caches) != 3 {
		t.Fatalf("concurrent creates: %d created (codes %v), %d listed; want 3 of 3", created, codes, len(list.Caches))
	}
}

// A cache's idle timeout follows the cache bounds (5 min to 24 h), not the
// plan's app bounds (ADR-20261116192126): 7200 s became 1200 s on Scale and
// every Hobby cache parked after 120 s. It can be changed without a new VM.
func TestRedisCacheIdleTimeoutIgnoresPlanBounds(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanHobby)
	rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 32, IdleTimeoutS: 7200}, nil)
	var cache api.RedisCache
	if err := json.Unmarshal(rec.Body.Bytes(), &cache); err != nil || rec.Code != http.StatusCreated || cache.IdleTimeoutS != 7200 {
		t.Fatalf("create with 7200 s on Hobby: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, "PATCH", "/v1/redis/sessions", api.UpdateRedisCacheRequest{IdleTimeoutS: 86400}, map[string]string{"Idempotency-Key": "idle"})
	var change api.RedisCacheChange
	if err := json.Unmarshal(rec.Body.Bytes(), &change); err != nil || rec.Code != http.StatusOK ||
		change.Cache.IdleTimeoutS != 86400 || change.DeploymentID != "" {
		t.Fatalf("idle change: %d %s, want 200 with no new deployment", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "PATCH", "/v1/redis/sessions", api.UpdateRedisCacheRequest{IdleTimeoutS: 60}, map[string]string{"Idempotency-Key": "idle-low"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("idle below 300 s: %d %s, want 400", rec.Code, rec.Body.String())
	}
}

// A binding writes a redis:// URL. Binding a system variable broke the app
// (--env PATH), and binding over an existing variable silently replaced
// another cache's URL (prod hunt 2026-11-28).
func TestRedisCacheBindRefusesSystemAndExistingVariables(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "web")
	for _, name := range []string{"first", "second"} {
		if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: name, MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	for _, key := range []string{"PATH", "LD_PRELOAD", "NODE_OPTIONS", "PORT"} {
		if rec := e.Do(t, "POST", "/v1/redis/first/bindings", api.BindRedisCacheRequest{App: "web", EnvKey: key}, nil); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("bind --env %s: %d %s, want a 4xx refusal", key, rec.Code, rec.Body.String())
		}
	}
	if rec := e.Do(t, "POST", "/v1/redis/first/bindings", api.BindRedisCacheRequest{App: "web"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind first: %d %s", rec.Code, rec.Body.String())
	}
	// Binding the same cache again rewrites the same URL.
	if rec := e.Do(t, "POST", "/v1/redis/first/bindings", api.BindRedisCacheRequest{App: "web"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("rebind first: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.Do(t, "POST", "/v1/redis/second/bindings", api.BindRedisCacheRequest{App: "web"}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "redis_binding_env_exists") ||
		!strings.Contains(rec.Body.String(), "--env CACHE_URL") {
		t.Fatalf("bind second over REDIS_URL: %d %s, want 409 redis_binding_env_exists", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "POST", "/v1/redis/second/bindings", api.BindRedisCacheRequest{App: "web", Replace: true}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind second --replace: %d %s", rec.Code, rec.Body.String())
	}
}

// A deleted cache keeps its name until it is purged; the refusal names the
// purge (prod hunt 2026-11-28).
func TestRedisCacheNameTakenByDeletedCacheNamesThePurge(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "gone", MemoryMB: 32}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "DELETE", "/v1/redis/gone", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "gone", MemoryMB: 32}, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "gregale app purge gone") {
		t.Fatalf("recreate deleted name: %d %s, want 409 naming gregale app purge", rec.Code, rec.Body.String())
	}
}
