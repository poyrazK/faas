package gateway

// adr: 20261126190000

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCachePublicationKeepsOldResponseUntilApplied(t *testing.T) {
	const host, path, ruleID = "shop.apps.dom", "/api/pricing", "2cb07271-ee06-4d89-94f7-76aa6ce286ef"
	var price atomic.Value
	price.Store("19")
	var private atomic.Bool
	var requests atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if private.Load() {
			w.Header().Set("Cache-Control", "no-store")
		}
		_, _ = io.WriteString(w, price.Load().(string))
	}))
	t.Cleanup(origin.Close)
	app := App{ID: "app-1", AccountID: "acct-1", Plan: api.PlanPro}
	rule := EdgeRuleCacheResolved{ID: ruleID, PathGlob: path, MaxAgeSeconds: 60}
	gateway := func() (*Handler, *fakeBackend, *ResponseCache) {
		backend := &fakeBackend{app: app, host: host, upstream: origin.Listener.Addr().String()}
		h := NewHandlerWith(backend, NewMetrics(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
		cache := NewResponseCache()
		h.WithResponseCache(cache)
		seedCacheRule(t, h, host, rule)
		return h, backend, cache
	}
	h, backend, cache := gateway()
	peer, _, peerCache := gateway()
	get := func(handler *Handler, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
		if w.Code != http.StatusOK || w.Body.String() != want {
			t.Fatalf("GET %s = %d/%q, want %q", path, w.Code, w.Body.String(), want)
		}
	}
	get(h, "19")
	get(peer, "19")
	fill := cache.beginFill()

	backend.mu.Lock()
	backend.running, backend.targets = false, nil
	backend.mu.Unlock()
	price.Store("29")
	p := state.ResponseCachePublication{AppID: app.ID, RuleID: ruleID, Host: host, Path: path}
	waiting := h.PrepareCachePublication(context.Background(), p)
	if !waiting.Waiting || waiting.WokeApp || requests.Load() != 2 {
		t.Fatalf("warm-only publication = %+v; requests = %d", waiting, requests.Load())
	}
	p.AllowWake = true
	candidate := h.PrepareCachePublication(context.Background(), p)
	if candidate.Reason != "" || len(candidate.Payload) == 0 || !candidate.WokeApp || requests.Load() != 3 {
		t.Fatalf("prepared publication state = %q, bytes = %d, woke = %v, requests = %d",
			candidate.Reason, len(candidate.Payload), candidate.WokeApp, requests.Load())
	}
	_, publishWakes := cacheActivitySample(t, h.metrics, app.ID, ruleID, cacheActivityPublicationWake)
	_, automaticWakes := cacheActivitySample(t, h.metrics, app.ID, ruleID, cacheActivityRefreshWake)
	if publishWakes != 1 || automaticWakes != 0 {
		t.Fatalf("publication recorded %v publish wakes and %v automatic refresh wakes", publishWakes, automaticWakes)
	}
	get(h, "19")
	get(peer, "19")
	for _, tier := range []*ResponseCache{cache, peerCache} {
		if err := tier.ApplyPublication(app.ID, 15, candidate.Payload); err != nil {
			t.Fatal(err)
		}
	}
	key := responseCacheKeyForRequest(httptest.NewRequest(http.MethodGet, "https://"+host+path, nil), app.ID, "", &rule)
	if cache.putWithDeployment(key, http.StatusOK, nil, []byte("old fill"), time.Now().Add(time.Minute),
		time.Now().Add(time.Minute), time.Now().Add(time.Minute), rule.toStateEdgeRuleCacheAction(), nil, "", fill) {
		t.Fatal("an origin fill started before publication overwrote the new response")
	}
	get(h, "29")
	get(peer, "29")
	if requests.Load() != 3 {
		t.Fatalf("an anonymous cache hit reached the origin: %d requests", requests.Load())
	}

	private.Store(true)
	price.Store("39")
	p.AllowWake = false
	failed := h.PrepareCachePublication(context.Background(), p)
	if failed.Reason != "response_ineligible" || len(failed.Payload) != 0 || failed.WokeApp {
		t.Fatalf("private response was eligible: %+v", failed)
	}
	get(h, "29")
}

func TestCachePublicationRejectsDifferentAppBeforeWake(t *testing.T) {
	h, backend, _ := newTestHandler(t)
	h.WithResponseCache(NewResponseCache())
	const path = "/api/pricing"
	seedCacheRule(t, h, backend.host, EdgeRuleCacheResolved{ID: "pricing", PathGlob: path, MaxAgeSeconds: 60})
	out := h.PrepareCachePublication(t.Context(), state.ResponseCachePublication{
		AppID: "wrong-app", RuleID: "pricing", Host: backend.host, Path: path, AllowWake: true,
	})
	if out.Reason != "route_unavailable" || atomic.LoadInt32(backend.Admits()) != 0 {
		t.Fatalf("preparation crossed the app boundary: %+v", out)
	}
}

type pausedPublicationStore struct {
	memorySharedResponseCache
	writing, release chan struct{}
}

func (s *pausedPublicationStore) Put(entry *cacheEntry) error {
	close(s.writing)
	<-s.release
	return s.memorySharedResponseCache.Put(entry)
}

func TestCachePublicationSharedWriteAllowsHitsAndHonorsPurge(t *testing.T) {
	for _, name := range []string{"publish", "purge before activation"} {
		t.Run(name, func(t *testing.T) {
			cache := NewResponseCache()
			other := CacheKey{AppID: "catalog", Method: http.MethodGet, NormalizedPath: "/stock", RuleID: "stock"}
			expiry := time.Now().Add(time.Minute)
			rule := &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}
			if !cache.PutWithWindowsAndTags(other, http.StatusOK, nil, []byte("in stock"), expiry, expiry, expiry, rule, nil) {
				t.Fatal("failed to seed an in-memory hit")
			}
			shared := &pausedPublicationStore{
				memorySharedResponseCache: memorySharedResponseCache{entries: make(map[string]*cacheEntry)},
				writing:                   make(chan struct{}),
				release:                   make(chan struct{}),
			}
			cache.WithSharedStore(shared)
			key := CacheKey{AppID: "shop", Method: http.MethodGet, NormalizedPath: "/pricing", RuleID: "pricing"}
			payload, err := json.Marshal(redisResponseCacheRecord{
				Version: redisResponseCacheVersion, Key: key, StatusCode: http.StatusOK, Body: []byte("pricing"),
				FreshUntil: expiry, RevalidateUntil: expiry, ErrorUntil: expiry, RuleAction: rule,
			})
			if err != nil {
				t.Fatal(err)
			}
			applied := make(chan error, 1)
			go func() { applied <- cache.ApplyPublication(key.AppID, 7, payload) }()
			defer func() {
				select {
				case <-shared.release:
				default:
					close(shared.release)
				}
			}()
			select {
			case <-shared.writing:
			case err := <-applied:
				t.Fatalf("publication finished before the shared write: %v", err)
			case <-time.After(2 * time.Second):
				t.Fatal("publication never started the shared write")
			}
			hit := make(chan string, 1)
			go func() {
				result, _ := cache.Get(other)
				hit <- result
			}()
			select {
			case result := <-hit:
				if result != "fresh" {
					t.Fatalf("unrelated in-memory lookup = %q, want fresh", result)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("the shared write blocked an unrelated in-memory lookup")
			}
			want := "fresh"
			purged := name == "purge before activation"
			if purged {
				purge := make(chan error, 1)
				go func() { purge <- cache.InvalidateByAppPath(key.AppID, key.NormalizedPath) }()
				select {
				case err := <-purge:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("purge did not finish while the new revision was invisible")
				}
				want = ""
			}
			close(shared.release)
			if err := <-applied; (err != nil) != purged {
				t.Fatalf("publication error = %v, purge = %t", err, purged)
			}
			if result, _ := cache.Get(key); result != want {
				t.Fatalf("lookup = %q after publication, want %q", result, want)
			}
		})
	}
}

type partialPublicationStore struct {
	memorySharedResponseCache
	failPath string
}

func (c *partialPublicationStore) Put(entry *cacheEntry) error {
	if entry.key.PublicationRevision > 0 && entry.key.NormalizedPath == c.failPath {
		return errors.New("shared cache unavailable for this write")
	}
	return c.memorySharedResponseCache.Put(entry)
}

func TestCachePublicationGroupStagesAllRoutesBeforeSwitching(t *testing.T) {
	const host, pricing, plans = "shop.apps.dom", "/api/pricing", "/api/plans"
	var newer, private, plansLagging atomic.Bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.CacheRefreshReleaseHeader) != "" {
			t.Error("the expected release ID reached the origin")
		}
		if r.URL.Path == plans && private.Load() {
			w.Header().Set("Cache-Control", "no-store")
		}
		version, release := "old", "pricing-41"
		if newer.Load() && (r.URL.Path != plans || !plansLagging.Load()) {
			version, release = "new", "pricing-42"
		}
		w.Header().Set(api.CacheRefreshReleaseHeader, release)
		_, _ = io.WriteString(w, version+" "+r.URL.Path)
	}))
	t.Cleanup(origin.Close)
	app := App{ID: "app-1", AccountID: "acct-1", Plan: api.PlanPro}
	backend := &fakeBackend{app: app, host: host, upstream: origin.Listener.Addr().String()}
	h := NewHandlerWith(backend, NewMetrics(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	shared := &partialPublicationStore{memorySharedResponseCache: memorySharedResponseCache{entries: make(map[string]*cacheEntry)}}
	cache := NewResponseCache().WithSharedStore(shared)
	h.WithResponseCache(cache)
	h.edgeRules = &cacheOnlyMatcher{rules: map[string][]EdgeRuleCacheResolved{host: {
		{ID: "pricing", PathGlob: pricing, MaxAgeSeconds: 60},
		{ID: "plans", PathGlob: plans, MaxAgeSeconds: 60},
	}}}
	get := func(version string) {
		t.Helper()
		for _, path := range []string{pricing, plans} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
			if w.Code != http.StatusOK || w.Body.String() != version+" "+path {
				t.Fatalf("GET %s = %d/%q, want %q", path, w.Code, w.Body.String(), version+" "+path)
			}
		}
	}
	get("old")
	job := state.ResponseCachePublication{
		AppID: app.ID, RuleID: "pricing", Path: pricing, Host: host,
		AdditionalRoutes:  []state.ResponseCachePublicationRoute{{RuleID: "plans", Path: plans}},
		ExpectedReleaseID: "pricing-41",
	}
	prior := h.PrepareCachePublication(t.Context(), job)
	if prior.Reason != "" || prior.Waiting || len(prior.Payload) == 0 {
		t.Fatalf("prepare prior verified group = %+v", prior)
	}
	backend.mu.Lock()
	backend.running, backend.targets = false, nil
	backend.mu.Unlock()
	admissions := atomic.LoadInt32(backend.Admits())
	newer.Store(true)
	private.Store(true)
	job.AllowWake, job.ExpectedReleaseID = true, ""
	failed := h.PrepareCachePublication(t.Context(), job)
	if failed.FailedPath != plans || failed.Reason != "response_ineligible" || !failed.WokeApp || len(failed.Payload) != 0 {
		t.Fatalf("failed group = %+v", failed)
	}
	if admitted := atomic.LoadInt32(backend.Admits()); admitted != admissions+1 {
		t.Fatalf("group wake admissions = %d, want one", admitted-admissions)
	}
	get("old")

	private.Store(false)
	plansLagging.Store(true)
	job.ExpectedReleaseID = "pricing-42"
	mismatch := h.PrepareCachePublication(t.Context(), job)
	if mismatch.Reason != "release_version_mismatch" || mismatch.FailedPath != plans ||
		mismatch.ObservedReleaseID != "pricing-41" || mismatch.WokeApp || len(mismatch.Payload) != 0 {
		t.Fatalf("release mismatch = %+v", mismatch)
	}
	get("old")

	plansLagging.Store(false)
	candidate := h.PrepareCachePublication(t.Context(), job)
	if candidate.Reason != "" || candidate.WokeApp || len(candidate.Payload) == 0 {
		t.Fatalf("prepared group = %q; woke = %v", candidate.Reason, candidate.WokeApp)
	}
	get("old")
	shared.failPath = plans
	if err := cache.ApplyPublication(app.ID, 20, candidate.Payload); err == nil {
		t.Fatal("second shared write should fail")
	}
	get("old")
	shared.failPath = ""
	if err := cache.ApplyPublication(app.ID, 20, candidate.Payload); err != nil {
		t.Fatal(err)
	}
	get("new")

	// A restored revision keeps the original age while using the short new
	// publication window. It can replay while the origin is parked.
	var snapshot state.CachePublicationBatch
	if err := json.Unmarshal(prior.Payload, &snapshot); err != nil {
		t.Fatal(err)
	}
	for i, member := range snapshot.Members {
		var record redisResponseCacheRecord
		if err := json.Unmarshal(member.Response, &record); err != nil {
			t.Fatal(err)
		}
		record.StoredAt = time.Now().Add(-2 * time.Minute)
		payload, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		snapshot.Members[i].Response = payload
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	backend.mu.Lock()
	backend.running, backend.targets = false, nil
	backend.mu.Unlock()
	if err := cache.ApplyPublication(app.ID, 21, payload); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pricing, plans} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://"+host+path, nil))
		age, err := strconv.Atoi(w.Header().Get("Age"))
		if err != nil || age < 120 || w.Body.String() != "old "+path {
			t.Fatalf("restored GET %s = %q, age %d: %v", path, w.Body.String(), age, err)
		}
	}
	if admitted := atomic.LoadInt32(backend.Admits()); admitted != admissions+1 {
		t.Fatalf("restoring caused an extra wake: %d admissions", admitted-admissions)
	}
}

func TestCheckCachePublicationRelease(t *testing.T) {
	for _, test := range []struct {
		name         string
		headers      []string
		wantReason   string
		wantObserved string
	}{
		{name: "matching", headers: []string{"pricing-42"}},
		{name: "header whitespace", headers: []string{" pricing-42	"}},
		{name: "missing", wantReason: "release_version_missing"},
		{name: "empty", headers: []string{""}, wantReason: "release_version_invalid"},
		{name: "repeated", headers: []string{"pricing-42", "pricing-42"}, wantReason: "release_version_invalid"},
		{name: "folded", headers: []string{"pricing-42, pricing-42"}, wantReason: "release_version_invalid"},
		{name: "too long", headers: []string{strings.Repeat("a", 129)}, wantReason: "release_version_invalid"},
		{name: "whitespace within id", headers: []string{"pricing 42"}, wantReason: "release_version_invalid"},
		{name: "non ASCII", headers: []string{"sürüm-42"}, wantReason: "release_version_invalid"},
		{name: "different", headers: []string{"pricing-41"}, wantReason: "release_version_mismatch", wantObserved: "pricing-41"},
		{name: "case-sensitive", headers: []string{"Pricing-42"}, wantReason: "release_version_mismatch", wantObserved: "Pricing-42"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reason, observed := checkCachePublicationRelease(test.headers, "pricing-42")
			if reason != test.wantReason || observed != test.wantObserved {
				t.Errorf("reason = %q and observed ID = %q, want %q and %q", reason, observed, test.wantReason, test.wantObserved)
			}
		})
	}
}

func TestCachePublicationUsesPromotedDeployment(t *testing.T) {
	const host, path, ruleID = "shop.apps.dom", "/api/pricing", "pricing"
	var requests atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "pricing")
	}))
	t.Cleanup(origin.Close)
	app := App{ID: "shop", AccountID: "acct", Plan: api.PlanPro}
	backend := &fakeBackend{app: app, host: host, upstream: origin.Listener.Addr().String()}
	h := NewHandlerWith(backend, NewMetrics(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	h.WithResponseCache(NewResponseCache())
	h.edgeRules = &cacheOnlyMatcher{rules: map[string][]EdgeRuleCacheResolved{host: {
		{ID: ruleID, PathGlob: path, MaxAgeSeconds: 60},
	}}}
	backend.AddTarget(Target{DeploymentID: "previous", NodeID: backend.upstream, InstanceID: "i-previous"})
	job := state.ResponseCachePublication{AppID: app.ID, Host: host, RuleID: ruleID, Path: path, TargetDeploymentID: "promoted"}
	candidate := h.PrepareCachePublication(t.Context(), job)
	if !candidate.Waiting || candidate.WokeApp || requests.Load() != 0 || len(candidate.Payload) != 0 {
		t.Fatalf("previous deployment was used: %+v, origin requests %d", candidate, requests.Load())
	}
	backend.mu.Lock()
	backend.targets = []Target{{DeploymentID: "promoted", NodeID: backend.upstream, InstanceID: "i-promoted"}}
	backend.mu.Unlock()
	candidate = h.PrepareCachePublication(t.Context(), job)
	var record redisResponseCacheRecord
	if err := json.Unmarshal(candidate.Payload, &record); err != nil || candidate.Waiting || candidate.Reason != "" ||
		candidate.WokeApp || requests.Load() != 1 || record.ServedDeploymentID != "promoted" {
		t.Fatalf("promoted deployment = %+v, requests %d, decode %v", candidate, requests.Load(), err)
	}
}
