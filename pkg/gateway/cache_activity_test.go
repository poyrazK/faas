package gateway

// adr: 20261126190000

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCacheActivitySeparatesResponsesAndDispatches(t *testing.T) {
	h, backend, _ := newTestHandler(t)
	h.WithResponseCache(NewResponseCache())
	const rule = "cache-pricing"
	seedCacheRule(t, h, backend.host, EdgeRuleCacheResolved{
		ID: rule, PathGlob: "/api/pricing", MaxAgeSeconds: 60,
	})

	request := func(path, cookie, check string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+backend.host+path, nil)
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		if check != "" {
			req.Header.Set(routeprobe.CacheCheckHeader, check)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, rec.Code)
		}
	}
	request("/api/pricing", "", "")
	request("/api/pricing", "", "")
	request("/api/pricing", "session=fixture", "")
	request("/api/other", "", "")
	request("/api/pricing", "", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef "+rule)

	for _, want := range []struct {
		outcome string
		count   float64
	}{
		{cacheActivityEdgeResponse, 1},
		{cacheActivityOriginRequest, 2},
		{cacheActivityRefreshWake, 0},
		{cacheActivityBypassCredentials, 1},
		{cacheActivityBypassRequest, 0},
	} {
		got := testutil.ToFloat64(h.metrics.responseCacheRuleActivity.WithLabelValues(backend.app.ID, rule, want.outcome))
		if got != want.count {
			t.Errorf("%s = %g, want %g", want.outcome, got, want.count)
		}
	}
}

func TestCacheCutoverActivityCountsEligibleGETAndWakeAdmissions(t *testing.T) {
	m := NewMetrics()
	rec := &statusRecorder{cacheActivityAppID: "app", cacheActivityRuleID: "rule",
		cacheCutoverHost: "shop.example.test", cacheCutoverDeployment: "candidate"}
	m.observeCacheCutoverResponse(rec, trafficDecisionSnapshot{cache: "hit"})
	m.observeCacheCutoverResponse(rec, trafficDecisionSnapshot{cache: "stale_while_revalidate_served"})
	rec.cacheCutoverWoke = true
	m.observeCacheCutoverResponse(rec, trafficDecisionSnapshot{cache: "miss"})
	m.observeCacheCutoverResponse(rec, trafficDecisionSnapshot{cache: "bypass_authed"})
	rec.cacheCutoverDeployment = ""
	m.observeCacheCutoverResponse(rec, trafficDecisionSnapshot{cache: "hit"})
	for outcome, want := range map[string]float64{"eligible": 3, "hit": 1, "wake": 1} {
		value := testutil.ToFloat64(m.responseCacheCutover.WithLabelValues("app", "candidate", "shop.example.test", "rule", outcome))
		if value != want {
			t.Fatalf("%s = %v, want %v", outcome, value, want)
		}
	}
}
