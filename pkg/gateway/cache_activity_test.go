package gateway

// adr: 20261126190000

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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

	const issued = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	h.WithCacheCheckVerifier(func(_ context.Context, token, ruleID, host, method, uri string) (bool, error) {
		return token == issued && ruleID == rule && host == backend.host && method == http.MethodGet && uri == "/api/pricing", nil
	})
	request := func(path, cookie, check string) http.Header {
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
		if rec.Code != http.StatusOK || req.Header.Get(routeprobe.CacheCheckHeader) != "" {
			t.Fatalf("GET %s: status %d, headers %v", path, rec.Code, req.Header)
		}
		return rec.Header()
	}
	request("/api/pricing", "", "")
	request("/api/pricing", "", "")
	request("/api/pricing", "session=fixture", "")
	request("/api/other", "", "")
	if header := request("/api/pricing", "", issued+" "+rule); header.Get(routeprobe.CacheCheckProofHeader) == "" {
		t.Fatal("authorized cache check did not receive a proof")
	}
	if header := request("/api/pricing", "", strings.Repeat("0", 64)+" "+rule); header.Get(routeprobe.CacheCheckProofHeader) != "" ||
		header.Get("Cache-Control") == "no-store" {
		t.Fatalf("unverified request received diagnostic treatment: %v", header)
	}

	for _, want := range []struct {
		outcome string
		count   float64
	}{
		{cacheActivityEdgeResponse, 2},
		{cacheActivityOriginRequest, 2},
		{cacheActivityRefreshWake, 0},
		{cacheActivityBypassCredentials, 1},
		{cacheActivityBypassRequest, 0},
	} {
		_, got := cacheActivitySample(t, h.metrics, backend.app.ID, rule, want.outcome)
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

func TestCacheActivityStartsNewGenerationAfterIdleEviction(t *testing.T) {
	m := NewMetrics()
	m.recordCacheActivity("app", "rule", cacheActivityRefreshWake, 1)
	before, count := cacheActivitySample(t, m, "app", "rule", cacheActivityRefreshWake)
	if count != 1 {
		t.Fatalf("first generation reported %g wakes", count)
	}

	idleAt := time.Now().Add(time.Duration(m.cacheActivitySeries.idleAfter.Load()) + time.Second)
	if n := m.cacheActivitySeries.sweep(idleAt, m.dropCacheActivitySeries); n != 1 {
		t.Fatalf("evicted %d apps, want 1", n)
	}
	m.recordCacheActivity("app", "rule", cacheActivityRefreshWake, 1)
	m.recordCacheActivity("app", "rule", cacheActivityRouteWake, 1)
	after, count := cacheActivitySample(t, m, "app", "rule", cacheActivityRefreshWake)
	requestGeneration, requestCount := cacheActivitySample(t, m, "app", "rule", cacheActivityRouteWake)
	if after == before || count != 1 || requestGeneration != after || requestCount != 1 {
		t.Fatalf("recreated generation = %q (was %q), refresh wakes = %g, request generation = %q, request wakes = %g",
			after, before, count, requestGeneration, requestCount)
	}
}

func cacheActivitySample(t *testing.T, m *Metrics, app, rule, outcome string) (string, float64) {
	t.Helper()
	families, err := m.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	var generation string
	var count float64
	for _, family := range families {
		if family.GetName() != "gateway_response_cache_rule_activity_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := make(map[string]string, len(metric.GetLabel()))
			for _, pair := range metric.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}
			if labels["app"] != app || labels["rule"] != rule || labels["outcome"] != outcome {
				continue
			}
			if generation != "" || labels["cache_activity_generation"] == "" {
				t.Fatalf("expected one labelled activity series for %s/%s/%s", app, rule, outcome)
			}
			generation, count = labels["cache_activity_generation"], metric.GetCounter().GetValue()
		}
	}
	if generation == "" {
		t.Fatalf("no activity series for %s/%s/%s", app, rule, outcome)
	}
	return generation, count
}

func TestCacheAutomaticWakeTelemetryAdvertisedBeforeTraffic(t *testing.T) {
	families, err := NewMetrics().Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "gateway_response_cache_automatic_wake_telemetry_supported" {
			continue
		}
		series := family.GetMetric()
		if len(series) != 1 || len(series[0].GetLabel()) != 0 || series[0].GetGauge().GetValue() != 1 {
			t.Fatalf("unexpected automatic-wake telemetry marker: %v", family)
		}
		return
	}
	t.Fatal("automatic-wake telemetry marker is missing")
}

func TestCacheActivityRecordsRejectedUpdateAtSeriesLimit(t *testing.T) {
	m := NewMetrics()
	m.cacheActivitySeries.configure(1, time.Hour)
	m.recordCacheActivity("shop", "existing", cacheActivityEligibleGET, 1)
	if len(m.cacheActivityDrops.latest) != 0 {
		t.Fatal("admitted cache activity allocated a drop marker")
	}
	before := float64(time.Now().UnixNano()) / float64(time.Second)
	m.recordCacheActivity("shop", "over-budget", cacheActivityRefreshWake, 1)
	after := float64(time.Now().UnixNano()) / float64(time.Second)
	dropped := testutil.ToFloat64(m.cacheActivityDrops.byApp.WithLabelValues("shop"))
	if dropped < before || dropped > after || m.cacheActivitySeries.live() != 1 {
		t.Fatalf("unexpected cache activity drop timestamp %g or series count %d", dropped, m.cacheActivitySeries.live())
	}
	if dropped := testutil.ToFloat64(m.cacheActivityDrops.overflow); dropped != 0 {
		t.Fatalf("app-specific drop also marked all apps at %g", dropped)
	}
}

func TestCacheActivityDropTrackingIsBoundedAndExpires(t *testing.T) {
	drops := newCacheActivityDrops(1)
	drops.record("shop")
	drops.record("catalog")
	if testutil.CollectAndCount(drops.byApp) != 1 || testutil.ToFloat64(drops.overflow) <= 0 {
		t.Fatal("overflow must record an unscoped drop without allocating a second app series")
	}

	drops.sweep(drops.latest["shop"].Add(api.RouteMetricsObservedWindow - time.Second))
	if testutil.CollectAndCount(drops.byApp) != 1 {
		t.Fatal("app drop expired while still inside the longest activity window")
	}
	drops.sweep(drops.latest["shop"].Add(api.RouteMetricsObservedWindow))
	if testutil.CollectAndCount(drops.byApp) != 0 {
		t.Fatal("expired app drop still uses a series")
	}
	drops.record("catalog")
	if testutil.CollectAndCount(drops.byApp) != 1 || testutil.ToFloat64(drops.byApp.WithLabelValues("catalog")) <= 0 {
		t.Fatal("a new app could not use the reclaimed tracking slot")
	}
}
