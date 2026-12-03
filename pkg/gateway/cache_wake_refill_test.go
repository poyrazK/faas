package gateway

// adr: 20261126190000

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type testCacheWakeRefillStore struct {
	plan      api.CacheDeployPlan
	routes    []state.ResponseCachePublicationRoute
	claims    atomic.Int32
	uses      atomic.Int32
	completed atomic.Int32
	demand    map[string]int64
	demandErr error
	check     func(route state.ResponseCachePublicationRoute) (int64, bool)
}

func (s *testCacheWakeRefillStore) ClaimCacheWakeRefill(ctx context.Context, target state.CacheWakeRefillTarget) (api.CacheDeployPlan, []state.ResponseCachePublicationRoute, error) {
	s.claims.Add(1)
	if target.InstanceID != "instance" || target.WakeID != "wake" || target.DeploymentID != "production-release" ||
		target.RequestRuleID != "checkout" || target.RequestHost != "jane-api.apps.dom" {
		return api.CacheDeployPlan{}, nil, fmt.Errorf("unexpected refill target: %+v", target)
	}
	return s.plan, s.routes, nil
}

func (s *testCacheWakeRefillStore) CacheWakeRefillCurrent(_ context.Context, _ state.CacheWakeRefillTarget, _ time.Time, route state.ResponseCachePublicationRoute) (int64, bool, error) {
	revision, current := s.check(route)
	return revision, current, nil
}

func (s *testCacheWakeRefillStore) ListCacheWakeRefillDemand(context.Context, string, []string) (map[string]int64, error) {
	return s.demand, s.demandErr
}

func (s *testCacheWakeRefillStore) RecordCacheWakeRefillUse(_ context.Context, app, rule, wake string, _ time.Time) (bool, error) {
	if app != "app-1" || rule != "pricing" || wake != "wake" {
		return false, fmt.Errorf("unexpected use identity: %s/%s/%s", app, rule, wake)
	}
	return s.uses.CompareAndSwap(0, 1), nil
}

func (s *testCacheWakeRefillStore) RecordCacheWakeRefillCompletion(_ context.Context, app, rule, wake string, storedAt, freshUntil time.Time) error {
	if app != "app-1" || rule != "pricing" || wake != "wake" || freshUntil.Sub(storedAt) != time.Minute {
		return fmt.Errorf("unexpected refill completion: %s/%s/%s %v–%v", app, rule, wake, storedAt, freshUntil)
	}
	s.completed.Add(1)
	return nil
}

func TestCacheWakeRefillPriorityKeepsSavedOrderWithSparseDataAndTies(t *testing.T) {
	routes := []state.ResponseCachePublicationRoute{{RuleID: "first"}, {RuleID: "second"}, {RuleID: "third"}}
	for _, tc := range []struct {
		name  string
		wakes map[string]int64
		err   error
		want  []string
	}{
		{"sparse", map[string]int64{"third": 2}, nil, []string{"first", "second", "third"}},
		{"observed wakes and ties", map[string]int64{"first": 2, "second": 2, "third": 6}, nil, []string{"third", "first", "second"}},
		{"unavailable store", map[string]int64{"third": 6}, context.DeadlineExceeded, []string{"first", "second", "third"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refills := &cacheWakeRefills{store: &testCacheWakeRefillStore{demand: tc.wakes, demandErr: tc.err}}
			ordered := refills.prioritizeRoutes(t.Context(), "app", routes)
			got := make([]string, 0, len(ordered))
			for _, route := range ordered {
				got = append(got, route.RuleID)
			}
			if !slices.Equal(got, tc.want) || routes[0].RuleID != "first" {
				t.Fatalf("order = %v, want %v, saved plan = %+v", got, tc.want, routes)
			}
		})
	}
}

func TestCacheWakeRefillUsesNaturalWakeWithoutTouchingIdleTime(t *testing.T) {
	const deployment = "production-release"
	h, fixture, _ := newTestHandler(t)
	fixture.app.IdleTimeoutS = 20
	backend := &publicSnapshotBackend{fakeBackend: fixture}
	h.backend = backend
	h.WithPublicRoutingPolicy(func(_ context.Context, app App, inputs PublicRoutingInputs) (PublicRoutingSnapshot, error) {
		snapshot := publicSnapshotFixture(app, inputs)
		snapshot.Weights = []DeploymentWeightsRow{{ID: deployment, TrafficPercent: 100}}
		return snapshot, nil
	})
	var admissions atomic.Int32
	backend.onAdmit = func(context.Context, string, string, int) error {
		admissions.Add(1)
		fixture.AddTarget(Target{AppID: fixture.app.ID, InstanceID: "instance", NodeID: "node", DeploymentID: deployment, WakeID: "wake"})
		return nil
	}
	cache := NewResponseCache()
	h.WithResponseCache(cache)
	seen := NewMemoryLastSeen()
	h.WithLastSeenSink(seen)
	pricing := EdgeRuleCacheResolved{ID: "pricing", PathGlob: "/api/pricing", MaxAgeSeconds: 60}
	catalog := EdgeRuleCacheResolved{ID: "catalog", PathGlob: "/api/catalog", MaxAgeSeconds: 60}
	changed := EdgeRuleCacheResolved{ID: "changed", PathGlob: "/api/changed", MaxAgeSeconds: 60}
	checkout := EdgeRuleCacheResolved{ID: "checkout", PathGlob: "/checkout", MaxAgeSeconds: 60}
	h.edgeRules = &cacheOnlyMatcher{rules: map[string][]EdgeRuleCacheResolved{fixture.host: {pricing, catalog, changed, checkout}}}
	request := func(path string) *http.Request {
		return httptest.NewRequest(http.MethodGet, "https://"+fixture.host+path, nil)
	}
	keyFor := func(rule *EdgeRuleCacheResolved) CacheKey {
		return responseCacheKeyForRequest(request(rule.PathGlob), fixture.app.ID, deployment, rule)
	}
	now := time.Now()
	cache.Put(keyFor(&catalog), http.StatusOK, nil, []byte("already fresh"), now.Add(time.Minute), now.Add(time.Minute), catalog.toStateEdgeRuleCacheAction())
	var checkoutDone atomic.Bool
	var originGETs, changedChecks atomic.Int32
	originOrder := make(chan string, 3)
	h.WithForwarding(func(target Target) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/checkout" {
				_, _ = w.Write([]byte("checkout"))
				checkoutDone.Store(true)
				return
			}
			if !checkoutDone.Load() || target.WakeID != "" || target.InstanceID != "instance" {
				t.Errorf("refill forwarded before checkout or with the wrong target: %+v", target)
			}
			originGETs.Add(1)
			originOrder <- r.URL.Path
			_, _ = w.Write([]byte(r.URL.Path))
		})
	})
	store := &testCacheWakeRefillStore{
		plan: api.CacheDeployPlan{Host: fixture.host, Enabled: true, RefillAfterWake: true, Version: now.UTC().Format(time.RFC3339Nano)},
		routes: []state.ResponseCachePublicationRoute{
			{RuleID: changed.ID, Path: changed.PathGlob},
			{RuleID: catalog.ID, Path: catalog.PathGlob},
			{RuleID: pricing.ID, Path: pricing.PathGlob},
		},
		demand: map[string]int64{pricing.ID: 5, changed.ID: 1},
		check: func(route state.ResponseCachePublicationRoute) (int64, bool) {
			if route.RuleID == changed.ID {
				return int64(changedChecks.Add(1)), true
			}
			return 10, true
		},
	}
	h.WithCacheWakeRefill(t.Context(), store)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, request("/checkout"))
	if rec.Code != http.StatusOK || rec.Body.String() != "checkout" {
		t.Fatalf("normal wake request = %d/%q", rec.Code, rec.Body.String())
	}
	lastUserActivity, ok := seen.Get("instance")
	if !ok {
		t.Fatal("normal request did not touch instance activity")
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(h.cacheWakeRefills.slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(h.cacheWakeRefills.slots) != 0 {
		t.Fatal("bounded refill did not finish")
	}
	if seenAt, ok := seen.Get("instance"); !ok || !seenAt.Equal(lastUserActivity) {
		t.Fatalf("refill reset the idle clock from %v to %v", lastUserActivity, seenAt)
	}
	if originGETs.Load() != 2 || admissions.Load() != 1 || store.claims.Load() != 1 {
		t.Fatalf("origin GETs=%d admissions=%d claims=%d", originGETs.Load(), admissions.Load(), store.claims.Load())
	}
	if first, second := <-originOrder, <-originOrder; first != pricing.PathGlob || second != changed.PathGlob {
		t.Fatalf("refill origin order = %s, %s", first, second)
	}
	if slot, entry := cache.Get(keyFor(&pricing)); slot != "fresh" || string(entry.body) != pricing.PathGlob || entry.wakeRefillUse == nil {
		t.Fatalf("pricing refill = %q/%+v", slot, entry)
	}
	if slot, entry := cache.Get(keyFor(&catalog)); slot != "fresh" || string(entry.body) != "already fresh" {
		t.Fatalf("fresh catalog replaced = %q/%+v", slot, entry)
	}
	if slot, _ := cache.Get(keyFor(&changed)); slot != "" {
		t.Fatalf("purge revision advanced but response was stored: %q", slot)
	}
	if store.completed.Load() != 1 {
		t.Fatalf("logged %d successfully stored refills", store.completed.Load())
	}
	if store.uses.Load() != 0 {
		t.Fatal("a stored response was counted as used before serving")
	}
	for range 2 {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, request(pricing.PathGlob))
		if rec.Code != http.StatusOK || rec.Header().Get("X-Faas-Cache") != "hit" {
			t.Fatalf("visitor response = %d/%s", rec.Code, rec.Header().Get("X-Faas-Cache"))
		}
	}
	useDeadline := time.Now().Add(time.Second)
	for len(h.cacheWakeRefills.useSlots) != 0 && time.Now().Before(useDeadline) {
		time.Sleep(time.Millisecond)
	}
	if len(h.cacheWakeRefills.useSlots) != 0 || store.uses.Load() != 1 || originGETs.Load() != 2 {
		t.Fatalf("use count = %d, origin GETs = %d", store.uses.Load(), originGETs.Load())
	}
	h.ServeHTTP(httptest.NewRecorder(), request("/checkout"))
	if len(h.cacheWakeRefills.slots) != 0 || store.claims.Load() != 1 {
		t.Fatal("warm request started another wake refill")
	}
}
