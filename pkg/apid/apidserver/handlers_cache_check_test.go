package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheCheckLimitsRequestsToOwnedRuleAndHost(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, env, "shop")
	otherID := apidserver.MustSeedApp(t, env, "other")
	store := *env.Store()
	rule, err := store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID: (*env.Acct()).ID, AppID: appID, Enabled: true,
		Kind: state.EdgeRuleKindCache, MatchHost: "*", MatchPath: "/api/pricing",
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for host, app := range map[string]string{"prices.example.com": appID, "other.example.com": otherID} {
		if _, err := store.CreateCustomDomain(t.Context(), host, app, "challenge"); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDomainVerified(t.Context(), host); err != nil {
			t.Fatal(err)
		}
	}

	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Host != "prices.example.com" || r.URL.RequestURI() != "/api/pricing?currency=USD" {
			t.Errorf("unexpected live target %s%s", r.Host, r.URL.RequestURI())
		}
		token, id := routeprobe.TakeCacheCheck(r.Header)
		if token == "" || id != rule.ID {
			t.Error("missing proof challenge for the owned rule")
		}
		w.Header().Set(routeprobe.CacheCheckProofHeader, token+" hit - 0")
		w.WriteHeader(http.StatusOK)
	}))
	defer gateway.Close()
	(*env.S()).WithRouteProbes(routeprobe.Client{
		BaseURL: gateway.URL, AppsDomain: "apps.gregale.dev",
		AuthorizeCacheCheck: func(context.Context, string, string, string, string, string) error { return nil },
	})

	base := "/v1/apps/shop/edge-rules/" + rule.ID + "/cache-check"
	for _, test := range []struct {
		endpoint, host, path, method string
		status                       int
	}{
		{base, "other.example.com", "/api/pricing", "GET", http.StatusUnprocessableEntity},
		{base, "public.example.com", "/api/pricing", "GET", http.StatusUnprocessableEntity},
		{base, "prices.example.com", "//public.example.com/api/pricing", "GET", http.StatusUnprocessableEntity},
		{base, "prices.example.com", "/api/pricing?_method=DELETE", "GET", http.StatusUnprocessableEntity},
		{base, "prices.example.com", "/api/elsewhere", "GET", http.StatusUnprocessableEntity},
		{base, "prices.example.com", "/api/pricing", "POST", http.StatusUnprocessableEntity},
		{"/v1/apps/other/edge-rules/" + rule.ID + "/cache-check", "other.example.com", "/api/pricing", "GET", http.StatusNotFound},
	} {
		rec := env.Do(t, "POST", test.endpoint, map[string]string{"host": test.host, "method": test.method, "path": test.path}, nil)
		if rec.Code != test.status {
			t.Fatalf("%s %s %s: %d, want %d: %s", test.method, test.host, test.path, rec.Code, test.status, rec.Body)
		}
	}

	rec := env.Do(t, "POST", base, map[string]string{"host": "prices.example.com", "path": "/api/pricing?currency=USD"}, nil)
	var out api.CacheCheckResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil ||
		out.Outcome != "hit" || out.AgeSeconds == nil || *out.AgeSeconds != 0 || calls.Load() != 1 {
		t.Fatalf("cache check: %d %s, live requests %d", rec.Code, rec.Body, calls.Load())
	}

	var inspections atomic.Int32
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inspections.Add(1)
		var input api.CacheInspectControlRequest
		if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/apps/shop/cache-inspect" ||
			json.NewDecoder(r.Body).Decode(&input) != nil || input.AppID != appID || input.RuleID != rule.ID ||
			input.Host != "prices.example.com" || input.Path != "/api/pricing?currency=USD" {
			t.Errorf("unexpected metadata request: %s %s %+v", r.Method, r.URL, input)
		}
		zero, seconds := int64(0), int64(60)
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{AppID: appID, RuleID: rule.ID,
			Result: api.CacheInspectResult{State: "fresh", Tier: "local", AgeSeconds: &zero, FreshForSeconds: &seconds},
		})
	}))
	defer control.Close()
	(*env.S()).WithGatewaydControlURL(control.URL)
	inspectPath := "/v1/apps/shop/edge-rules/" + rule.ID + "/cache-inspect"
	bad := env.Do(t, "POST", inspectPath, api.CacheInspectRequest{Host: "other.example.com", Path: "/api/pricing"}, nil)
	if bad.Code != http.StatusUnprocessableEntity || inspections.Load() != 0 {
		t.Fatalf("inspection crossed the app's hostname boundary: %d %s", bad.Code, bad.Body)
	}
	rec = env.Do(t, "POST", inspectPath, api.CacheInspectRequest{Host: "prices.example.com", Path: "/api/pricing?currency=USD"}, nil)
	var inspection api.CacheInspectResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &inspection) != nil ||
		inspection.State != "fresh" || inspection.FreshForSeconds == nil || *inspection.FreshForSeconds != 60 ||
		rec.Header().Get("Cache-Control") != "no-store" || inspections.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("inspection: %d %s, metadata requests %d, live requests %d", rec.Code, rec.Body, inspections.Load(), calls.Load())
	}
}
