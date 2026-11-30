package gateway

// adr: 20261126190000

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCandidateCachePreflightChecksOnlyTheSelectedOrigin(t *testing.T) {
	const host, path, ruleID = "shop.example.test", "/api/pricing", "pricing"
	app := App{ID: "shop", Plan: api.PlanPro}
	target := Target{AppID: app.ID, DeploymentID: "candidate", InstanceID: "running", NodeID: "node", WakeID: "wake"}
	for _, tc := range []struct {
		name   string
		header string
		value  string
		status int
		size   int
		reason string
	}{
		{name: "eligible", status: 200, size: 8},
		{name: "cookie", header: "Set-Cookie", value: "session=private", status: 200, size: 8, reason: "sets_cookie"},
		{name: "private", header: "Cache-Control", value: "max-age=60, private", status: 200, size: 8, reason: "cache_control"},
		{name: "vary", header: "Vary", value: "Accept-Language", status: 200, size: 8, reason: "unsupported_vary"},
		{name: "large", status: 200, size: state.ResponseCachePublicationMaxBytes + 1, reason: "response_too_large"},
		{name: "no body", status: 200, reason: "incomplete_response"},
		{name: "redirect", status: 302, size: 8, reason: "unexpected_status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := NewResponseCache()
			requests := 0
			h := &Handler{responseCache: cache, proxyByNode: func(got Target) http.Handler {
				if got != target {
					t.Fatalf("inspection contacted the wrong target: %+v", got)
				}
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests++
					if r.Host != host || r.URL.Path != path || r.Method != http.MethodGet ||
						r.Header.Get(api.DeploymentIDHeader) != target.DeploymentID ||
						r.Header.Get("X-Forwarded-Proto") != "https" ||
						r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
						t.Errorf("inspection sent a different origin request: method %s host %s", r.Method, r.Host)
					}
					if tc.header != "" {
						w.Header().Set(tc.header, tc.value)
					}
					w.WriteHeader(tc.status)
					if tc.size > 0 {
						_, err := io.Copy(w, bytes.NewReader(bytes.Repeat([]byte("x"), tc.size)))
						if err != nil {
							panic(http.ErrAbortHandler)
						}
					}
				})
			}}
			seedCacheRule(t, h, host, EdgeRuleCacheResolved{ID: ruleID, PathGlob: path, MaxAgeSeconds: 60})
			row := h.InspectCandidateCacheRoute(t.Context(), app, target, host, path, ruleID)
			want := api.CachePreflightEligible
			if tc.reason != "" {
				want = api.CachePreflightNeedsAttention
			}
			if row.Result != want || row.Reason != tc.reason || row.HTTPStatus != tc.status || requests != 1 || cache.Len() != 0 {
				t.Fatalf("inspection=%+v requests=%d entries=%d", row, requests, cache.Len())
			}
			if changed := h.InspectCandidateCacheRoute(t.Context(), app, target, host, path, "changed"); changed.Reason != "rule_changed" || requests != 1 {
				t.Fatalf("changed rule contacted the origin: %+v", changed)
			}
		})
	}
}

func TestPreparedCacheGroupRequiresExactProductionRouting(t *testing.T) {
	const host = "shop.example.test"
	app := App{ID: "shop", Plan: api.PlanPro}
	target := Target{AppID: app.ID, DeploymentID: "candidate", InstanceID: "running"}
	rules := []EdgeRuleCacheResolved{
		{ID: "pricing", PathGlob: "/api/pricing", MaxAgeSeconds: 60},
		{ID: "stock", PathGlob: "/api/stock", MaxAgeSeconds: 45},
	}
	cache := NewResponseCache()
	requests := 0
	h := &Handler{responseCache: cache, edgeRules: &cacheOnlyMatcher{rules: map[string][]EdgeRuleCacheResolved{host: rules}},
		proxyByNode: func(got Target) http.Handler {
			if got != target {
				t.Fatalf("wrong candidate: %+v", got)
			}
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				_, _ = io.WriteString(w, "candidate "+r.URL.Path)
			})
		}}
	input := deploymentcheck.CachePreflightTarget{Host: host}
	for _, rule := range rules {
		input.Routes = append(input.Routes, deploymentcheck.CachePreflightRoute{RuleID: rule.ID, Path: rule.PathGlob})
	}
	rows, payload, deadline, err := h.PrepareCandidateCacheRoutes(t.Context(), app, target, input)
	if err != nil || len(rows) != 2 || len(payload) == 0 || time.Until(deadline) > 45*time.Second || requests != 2 || cache.Len() != 0 {
		t.Fatalf("capture=%+v, bytes=%d, deadline=%s, requests=%d, cache=%d, err=%v", rows, len(payload), deadline, requests, cache.Len(), err)
	}
	var batch state.CachePublicationBatch
	if err := json.Unmarshal(payload, &batch); err != nil {
		t.Fatal(err)
	}
	if err := cache.ApplyPublication(app.ID, 1, payload); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, requestHost, scope, selected string
		release, exclusive, pinned         bool
		weight                             int
		want                               bool
	}{
		{name: "partial", requestHost: host, scope: "production", selected: target.DeploymentID, weight: 20},
		{name: "old local roster", requestHost: host, scope: "production", selected: "old", weight: 100},
		{name: "staging", requestHost: host, scope: "staging", selected: target.DeploymentID, weight: 100},
		{name: "different host", requestHost: "other.example.test", scope: "production", selected: target.DeploymentID, weight: 100},
		{name: "production", requestHost: host, scope: "production", selected: target.DeploymentID, weight: 100, want: true},
		{name: "project canary", requestHost: host, scope: "production", selected: target.DeploymentID, release: true},
		{name: "pinned graph", requestHost: host, scope: "production", selected: target.DeploymentID, release: true, exclusive: true, pinned: true},
		{name: "production graph", requestHost: host, scope: "production", selected: target.DeploymentID, release: true, exclusive: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := PublicRoutingSnapshot{AppID: app.ID, Scope: tc.scope, SelectedDeploymentID: tc.selected, ReleaseExclusive: tc.exclusive}
			if tc.release {
				snapshot.SelectionReason = "release"
			} else {
				snapshot.Weights = []DeploymentWeightsRow{{ID: tc.selected, TrafficPercent: tc.weight}}
			}
			if tc.pinned {
				snapshot.ReleaseRequested = "candidate-graph"
			}
			ctx := context.WithValue(t.Context(), publicRoutingSnapshotKey{}, snapshot)
			var admittedHost string
			if preparedCacheProductionRequest(ctx, app, target.DeploymentID) {
				admittedHost = tc.requestHost
			}
			for _, member := range batch.Members {
				var record redisResponseCacheRecord
				if err := json.Unmarshal(member.Response, &record); err != nil {
					t.Fatal(err)
				}
				got, entry := cache.get(record.Key, admittedHost)
				if tc.want && (got != "fresh" || entry == nil || string(entry.body) != "candidate "+member.Path) ||
					!tc.want && (got != "" || entry != nil) {
					t.Fatalf("route %s eligibility=%v cache result=%q entry=%+v", member.Path, tc.want, got, entry)
				}
				if tc.requestHost == host {
					req := httptest.NewRequest(http.MethodGet, "https://"+host+member.Path, nil)
					req = req.WithContext(context.WithValue(ctx, versionAffinityDeploymentContextKey{}, target.DeploymentID))
					out := httptest.NewRecorder()
					served, _ := h.applyEdgeRuleCache(out, req, app, &statusRecorder{ResponseWriter: out})
					if served != tc.want || served && out.Body.String() != "candidate "+member.Path {
						t.Fatalf("handler served=%v body=%q, want prepared=%v", served, out.Body.String(), tc.want)
					}
				}
				if got, _ := cache.Get(record.Key); got != "" {
					t.Fatal("prepared entry leaked through unscoped cache lookup")
				}
			}
		})
	}
}
