// adr: 20261116192126 — a cache binding serves one environment (amendment 5).
package apidserver_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Deleting an environment removes its cache bindings: a grant left behind
// would let a later environment of the same name connect without a bind.
func TestEnvironmentDeleteRevokesCacheBinding(t *testing.T) {
	e, store, web := redisEnvironmentFixture(t)
	if rec := e.Do(t, "POST", "/v1/redis/sessions/bindings", api.BindRedisCacheRequest{App: "shop-web", Environment: "stg"}, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind stg: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.Do(t, "DELETE", "/v1/projects/shop/environments/stg", nil, nil); rec.Code >= 300 {
		t.Fatalf("delete environment: %d %s", rec.Code, rec.Body.String())
	}
	cache, err := store.AppBySlug(t.Context(), "sessions")
	if err != nil {
		t.Fatal(err)
	}
	if grant, err := store.GetManagedValkeyCacheGrant(t.Context(), cache.ID, web.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stg grant after the environment delete = %+v, %v; want not found", grant, err)
	}
}

// Prod hunt 2026-12-05: an invalid cache name was refused as an "app slug".
func TestRedisCreateNamesTheCache(t *testing.T) {
	e, _, _ := redisEnvironmentFixture(t)
	rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "No_Good"}, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "cache name") || strings.Contains(rec.Body.String(), "slug") {
		t.Fatalf("create: %d %s, want a 400 about the cache name", rec.Code, rec.Body.String())
	}
}
