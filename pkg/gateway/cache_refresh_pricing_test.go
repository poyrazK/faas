package gateway

// adr: 20261126190000

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestCacheRefreshOnlyWhenAwakePricing(t *testing.T) {
	const path = "/api/pricing"
	const initialPrice = `{"price":19}`
	const updatedPrice = `{"price":29}`
	const finalPrice = `{"price":39}`

	var price atomic.Value
	price.Store(initialPrice)
	var originCalls atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		originCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, price.Load().(string))
	}))
	t.Cleanup(origin.Close)

	b := &fakeBackend{
		app:      App{ID: "app-1", AccountID: "acct-1", Plan: api.PlanPro},
		host:     "jane-api.apps.dom",
		upstream: origin.Listener.Addr().String(),
	}
	h := NewHandlerWith(b, NewMetrics(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	var clockOffset atomic.Int64
	cache := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time {
		return time.Now().Add(time.Duration(clockOffset.Load()))
	})
	h.WithResponseCache(cache)
	rule := EdgeRuleCacheResolved{
		ID:                          "pricing-cache",
		PathGlob:                    path,
		MaxAgeSeconds:               30,
		StaleWhileRevalidateSeconds: 120,
		RefreshOnlyWhenAwake:        true,
	}
	seedCacheRule(t, h, b.host, rule)
	newRequest := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "http://"+b.host+path, nil)
	}
	request := func(wantBody, wantCache string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, newRequest())
		if got := w.Header().Get("X-Faas-Cache"); w.Code != http.StatusOK || w.Body.String() != wantBody || got != wantCache {
			t.Fatalf("GET pricing: status %d, body %q, cache %q; want 200, %q, %q", w.Code, w.Body.String(), got, wantBody, wantCache)
		}
	}
	park := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.running = false
		b.targets = nil
	}
	refreshes := func(outcome string) float64 {
		return testutil.ToFloat64(h.metrics.responseCacheRefresh.WithLabelValues(b.app.ID, outcome))
	}
	waitFor := func(condition func() bool, message string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for !condition() {
			if time.Now().After(deadline) {
				t.Fatal(message)
			}
			time.Sleep(time.Millisecond)
		}
	}

	request(initialPrice, "")
	park()
	request(initialPrice, "hit")

	clockOffset.Store(int64(time.Minute))
	request(initialPrice, "stale-while-revalidate")
	waitFor(func() bool { return refreshes("deferred") == 1 }, "parked refresh was not deferred")
	if originCalls.Load() != 1 || atomic.LoadInt32(b.Admits()) != 1 || b.HealthyCount(b.app.ID) != 0 {
		t.Fatal("the stale edge response reached the origin or woke the app")
	}

	// Other traffic can make the deployment ready. The next stale hit uses it.
	price.Store(updatedPrice)
	b.setLegacyHot()
	key := responseCacheKeyForRequest(newRequest(), b.app.ID, "", &rule)
	waitFor(func() bool {
		_, refreshing := h.cacheRefreshing.Load(key.String())
		return !refreshing
	}, "parked refresh did not finish")
	request(initialPrice, "stale-while-revalidate")
	waitFor(func() bool {
		_, entry := cache.Get(key)
		return entry != nil && string(entry.body) == updatedPrice
	}, "running app did not refresh pricing")
	clockOffset.Store(0)
	request(updatedPrice, "hit")
	if refreshes("origin_request") != 1 || refreshes("wake") != 0 || atomic.LoadInt32(b.Admits()) != 1 {
		t.Fatal("refresh against the running target did not preserve wake counts")
	}

	park()
	clockOffset.Store(int64(151 * time.Second))
	request(updatedPrice, "")
	if atomic.LoadInt32(b.Admits()) != 2 {
		t.Fatal("hard expiry did not allow the foreground request to wake the app")
	}
	clockOffset.Store(0)
	price.Store(finalPrice)
	request(updatedPrice, "hit")
	if err := cache.InvalidateByAppPath(b.app.ID, path); err != nil {
		t.Fatal(err)
	}
	request(finalPrice, "")
	request(finalPrice, "hit")
	for outcome, want := range map[string]float64{
		cacheActivityEdgeResponse: 6, cacheActivityOriginRequest: 4, cacheActivityRefreshWake: 0,
	} {
		got := testutil.ToFloat64(h.metrics.responseCacheRuleActivity.WithLabelValues(b.app.ID, rule.ID, outcome))
		if got != want {
			t.Errorf("pricing rule %s = %g, want %g", outcome, got, want)
		}
	}
	if got := originCalls.Load(); got != 4 {
		t.Fatalf("origin received %d requests, want 4", got)
	}
}
