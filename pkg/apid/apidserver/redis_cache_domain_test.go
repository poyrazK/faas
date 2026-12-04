package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod rc.391 (2026-12-04): `gregale domains add --app <cache>` attached a
// domain to a managed cache, because the domain routes name the app in the
// body and the cache guard reads the URL; `gregale domain delete` was then
// refused, so the domain stuck. A cache takes no domain now, and one
// attached before the refusal still comes off.
func TestManagedCacheTakesNoCustomDomain(t *testing.T) {
	e := apidserver.SetupSecrets(t, api.PlanPro)
	store := *e.Store()
	if rec := e.Do(t, "POST", "/v1/redis", api.CreateRedisCacheRequest{Name: "sessions", MemoryMB: 64}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create cache: %d %s", rec.Code, rec.Body.String())
	}
	cache, err := store.AppBySlug(t.Context(), "sessions")
	if err != nil {
		t.Fatal(err)
	}

	refused := func(name string, body []byte, code int) {
		t.Helper()
		var problem api.Problem
		if err := json.Unmarshal(body, &problem); err != nil || code != http.StatusConflict || problem.Code != "managed_cache_app" ||
			!strings.Contains(problem.Hint, "sessions.svc.gregale:6379") {
			t.Fatalf("%s = %d %s; want 409 managed_cache_app naming the cache address", name, code, body)
		}
	}
	add := e.Do(t, "POST", "/v1/domains", api.CreateCustomDomainRequest{Domain: "cache.example.com", AppID: "sessions"},
		map[string]string{"Idempotency-Key": "cache-domain"})
	refused("POST /v1/domains", add.Body.Bytes(), add.Code)
	manifest := api.DomainManifest{Version: 1, Domains: []api.DomainBindingSpec{{Domain: "cache.example.com", App: "sessions"}}}
	plan := e.Do(t, "POST", "/v1/domains/plan", manifest, nil)
	refused("POST /v1/domains/plan", plan.Body.Bytes(), plan.Code)
	if _, err := store.DomainByName(t.Context(), "cache.example.com"); err == nil {
		t.Fatal("a refused domain was stored on the cache")
	}

	// A domain attached before the refusal shipped comes off.
	creator, ok := store.(interface {
		CreateCustomDomainIfUnderQuota(ctx context.Context, domain, appID, token string, appLimit, accountLimit int) (state.CustomDomain, error)
	})
	if !ok {
		t.Fatal("store cannot create custom domains")
	}
	if _, err := creator.CreateCustomDomainIfUnderQuota(t.Context(), "stuck.example.com", cache.ID, "token", 10, 10); err != nil {
		t.Fatalf("seed a domain on the cache: %v", err)
	}
	if rec := e.Do(t, "DELETE", "/v1/domains/stuck.example.com", nil, nil); rec.Code >= 300 {
		t.Fatalf("delete a domain stuck on a cache = %d %s, want success", rec.Code, rec.Body.String())
	}
}
