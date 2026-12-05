package gateway

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type failedInspectionSharedCache struct{ memorySharedResponseCache }

func (*failedInspectionSharedCache) Get(CacheKey) (*cacheEntry, error) {
	return nil, errors.New("shared cache is unavailable")
}

type cacheInspectionHeaderMatcher struct {
	EdgeRuleMatcher
	headers EdgeRuleHeadersResolved
}

func (m *cacheInspectionHeaderMatcher) MatchHeaders(context.Context, string, string, string) *EdgeRuleHeadersResolved {
	return &m.headers
}

func TestInspectCachePreservesKeyAndKeepsAppParked(t *testing.T) {
	h, backend, _ := newTestHandler(t)
	rule := EdgeRuleCacheResolved{ID: "pricing", PathGlob: "/api/pricing", MaxAgeSeconds: 60}
	seedCacheRule(t, h, backend.host, rule)
	now := time.Now()
	cache := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time { return now })
	h.WithResponseCache(cache)
	weights := []DeploymentWeightsRow{{ID: "production", TrafficPercent: 100}}
	var stageID string
	var routingErr error
	h.WithPublicRoutingPolicy(func(_ context.Context, app App, inputs PublicRoutingInputs) (PublicRoutingSnapshot, error) {
		snapshot := PublicRoutingSnapshot{AppID: app.ID, AccountID: app.AccountID, Scope: inputs.Scope, Weights: weights}
		if stageID != "" {
			snapshot.CacheStageID, snapshot.CacheStageRevision = stageID, 42
		}
		return snapshot, routingErr
	})
	backend.app.Slug = "shop"
	const path = "/api/%70ricing?currency=USD&currency=CAD"
	target, err := api.ParseCacheCheckPath(path, http.MethodGet)
	if err != nil {
		t.Fatal(err)
	}
	req := &http.Request{Method: http.MethodGet, Host: backend.host, URL: target}
	key := responseCacheKeyForRequest(req, backend.app.ID, "production", &rule)
	header := http.Header{api.CacheRefreshReleaseHeader: {"pricing-42"}}
	if !cache.Put(key, http.StatusOK, header, []byte("pricing"), now.Add(time.Minute), now.Add(2*time.Minute), rule.toStateEdgeRuleCacheAction()) {
		t.Fatal("could not store test response")
	}
	h.responseCache.WithSharedStore(&memorySharedResponseCache{entries: map[string]*cacheEntry{}})
	input := api.CacheInspectControlRequest{
		AppID: backend.app.ID, RuleID: rule.ID,
		CacheInspectRequest: api.CacheInspectRequest{Host: backend.host, Path: path},
	}
	inspect := func() api.CacheInspectResult { return h.InspectResponseCache(t.Context(), "shop", input).Result }
	now = now.Add(10 * time.Second)
	observation := h.InspectResponseCache(t.Context(), "shop", input)
	if !observation.FreshUntil.Equal(now.Add(50 * time.Second)) {
		t.Fatalf("fresh deadline = %v, want %v", observation.FreshUntil, now.Add(50*time.Second))
	}
	if !observation.UsableUntil.Equal(now.Add(110 * time.Second)) {
		t.Fatalf("usable deadline = %v, want %v", observation.UsableUntil, now.Add(110*time.Second))
	}
	if out := observation.Result; out.State != "fresh" || out.Tier != "local" || out.AgeSeconds == nil ||
		*out.AgeSeconds != 10 || out.FreshForSeconds == nil || *out.FreshForSeconds != 50 || out.ContentVersion != "pricing-42" {
		t.Fatalf("local fresh metadata = %+v", out)
	}
	matcher := &cacheInspectionHeaderMatcher{
		EdgeRuleMatcher: h.edgeRules,
		headers: EdgeRuleHeadersResolved{
			ResponseHeaders: []EdgeRuleHeaderOp{{Name: "Strict-Transport-Security", Value: "max-age=31536000", Action: "set"}},
		},
	}
	h.edgeRules = matcher
	if out := inspect(); out.State != "fresh" || out.ContentVersion != "pricing-42" {
		t.Fatalf("response-only headers hid the cached copy: %+v", out)
	}
	matcher.headers.RequestHeaders = []EdgeRuleHeaderOp{{Name: "Accept-Language", Value: "en", Action: "set"}}
	if out := inspect(); out.State != "unavailable" || out.Reason != "request_policy" {
		t.Fatalf("inspection ignored a request header rewrite: %+v", out)
	}
	h.edgeRules = matcher.EdgeRuleMatcher
	stageID = "committed-stage"
	if out := inspect(); out.State != "unavailable" || out.Reason != "prepared_cache_unavailable" || out.ContentVersion != "" {
		t.Fatalf("ordinary cache copy masked the committed stage: %+v", out)
	}
	stageID = ""
	input.Path = "/api/%70ricing?currency=CAD&currency=USD"
	if out := inspect(); out.State != "missing" || out.Tier != "shared" || out.ContentVersion != "" {
		t.Fatalf("reordered query used existing entry: %+v", out)
	}
	input.Path = path
	now = now.Add(55 * time.Second)
	if out := inspect(); out.State != "stale" || out.FreshForSeconds == nil || *out.FreshForSeconds != 0 {
		t.Fatalf("stale metadata = %+v", out)
	}
	shared := &memorySharedResponseCache{entries: map[string]*cacheEntry{
		key.String(): cache.data[key.String()].Value.(*cacheEntry),
	}}
	h.WithResponseCache(NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time { return now }).WithSharedStore(shared))
	if out := inspect(); out.State != "stale" || out.Tier != "shared" || out.ContentVersion != "pricing-42" || h.responseCache.Len() != 0 {
		t.Fatalf("shared inspection hydrated the local tier or returned wrong metadata: %+v", out)
	}
	h.responseCache.WithSharedStore(&failedInspectionSharedCache{})
	if out := inspect(); out.State != "unavailable" || out.Reason != "shared_cache_unavailable" {
		t.Fatalf("failed shared read was reported as a miss: %+v", out)
	}
	routingErr = context.DeadlineExceeded
	if out := inspect(); out.State != "unavailable" || out.Reason != "gateway_unavailable" {
		t.Fatalf("routing timeout was not reported as a retryable gateway failure: %+v", out)
	}
	routingErr = nil
	weights = []DeploymentWeightsRow{{ID: "production", TrafficPercent: 95}, {ID: "candidate", TrafficPercent: 5}}
	if out := inspect(); out.State != "unavailable" || out.Reason != "routing_unavailable" {
		t.Fatalf("a split did not fail closed: %+v", out)
	}
	if backend.admits != 0 || h.responseCache.Len() != 0 {
		t.Fatalf("inspection admitted %d wakes or wrote entries", backend.admits)
	}
}

func TestInspectPreparedCacheReportsConcurrentPurge(t *testing.T) {
	const host = "shop.example.test"
	const stage = "active-stage"
	now := time.Now()
	beforeClassify := make(chan struct{})
	resume := make(chan struct{})
	var samples atomic.Int32
	cache := NewResponseCacheWithClock(DefaultResponseCacheMaxBytes, func() time.Time {
		if samples.Add(1) == 2 {
			close(beforeClassify)
			<-resume
		}
		return now
	})
	key := CacheKey{AppID: "shop", DeploymentID: "prod", RuleID: "pricing", NormalizedPath: "/pricing"}
	expiry := now.Add(time.Minute)
	cache.stages = map[cacheStageKey]stagedCacheResponses{
		{app: key.AppID, id: stage}: {
			entries: map[CacheKey]*cacheEntry{key: {
				key: key, productionHost: host, freshUntil: expiry, storedAt: now,
				header: map[string][]string{api.CacheRefreshReleaseHeader: {"before-purge"}},
			}},
			expiresAt: expiry,
		},
	}
	routing := PublicRoutingSnapshot{CacheStageID: stage, CacheStageRevision: 1}
	done := make(chan api.CacheInspectControlResponse, 1)
	go func() { done <- cache.inspect(t.Context(), key, host, routing) }()
	select {
	case <-beforeClassify:
	case <-time.After(3 * time.Second):
		close(resume)
		t.Fatal("inspection did not reach classification")
	}
	err := cache.InvalidateByAppStrict(key.AppID)
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-done:
		want := api.CacheInspectResult{State: "unavailable", Reason: "cache_changed"}
		if response.Result != want {
			t.Fatalf("inspected entry after purge = %+v, want %+v", response.Result, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inspection did not complete after the purge")
	}
}
