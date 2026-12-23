package mcpmanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

type incidentSignalsFixture struct {
	mode            atomic.Value
	reads, captures atomic.Int32
}

func newIncidentSignalsFixture(t *testing.T, named bool) (*incidentSignalsFixture, *httptest.Server) {
	t.Helper()
	return newIncidentSignalsFixtureWithRollout(t, named, nil)
}

func newIncidentSignalsFixtureWithRollout(t *testing.T, named bool, adjust func(*api.DebugRouteRolloutComparison)) (*incidentSignalsFixture, *httptest.Server) {
	t.Helper()
	f := new(incidentSignalsFixture)
	f.mode.Store("clear")
	selector := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s", r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mode := f.mode.Load().(string)
		health := recoveryHealthFixture(time.Now().UTC(), "current-release", 10000, 0)
		if !named {
			health.Scope, health.EnvironmentID, health.ProjectID = "default", "", ""
		}
		enc := json.NewEncoder(w)
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/apps/alpha":
			if mode == "recreated" {
				health.AppID = "replacement"
			}
			_ = enc.Encode(api.AppResponse{ID: health.AppID, Slug: "alpha", ProjectID: health.ProjectID})
		case "/v1/projects/shop":
			_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: "shop"},
				Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}})
		case "/v1/projects/shop/environments/staging":
			_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
		case "/v1/apps/alpha/health":
			if mode == "stale" {
				health.EvaluatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339)
			}
			if mode == "failed" {
				health.LatestDeploymentID = "failed-release"
				health.Checks = []api.AppHealthCheck{{Code: "latest_deployment", DeploymentID: health.LatestDeploymentID, Status: "fail"}}
			}
			_ = enc.Encode(health)
		case "/v1/apps/alpha/debug/requests/route-discovery":
			f.reads.Add(1)
			end, err := time.Parse(time.RFC3339, q.Get("until"))
			if err != nil || named && q.Get("environment") != "staging" || !named && q.Get("environment") != "" {
				t.Errorf("unscoped discovery: %s", r.URL)
			}
			start := end.Add(-api.AppHealthMetricsWindow)
			report := api.DebugRouteDiscovery{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID,
				EnvironmentID: health.EnvironmentID, WindowStart: start, WindowEnd: end, ServingDeploymentIDs: health.ServingDeploymentIDs, Coverage: "observed_only"}
			if mode == "foreign" {
				report.AppID = "other"
			}
			if q.Get("signal") == "latency" {
				report.Reason = "no_latency_regression"
				if mode == "latency_denied" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if mode == "latency_backoff" {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				if mode == "sparse" {
					report.Reason = "latency_samples_insufficient"
				}
				if mode == "both" || mode == "surge" {
					report.Reason = ""
					report.Latency = &api.DebugRouteLatencyFinding{Route: api.DebugRouteSelector{Method: "GET", Path: "/catalog"}, BaselineBasis: "preceding_window",
						Baseline: api.DebugRouteLatencyWindow{WindowStart: start.Add(-api.AppHealthMetricsWindow), WindowEnd: start, DeploymentID: "current-release", RequestCount: 150, P95MS: 90},
						Current:  api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: "current-release", RequestCount: 180, P95MS: 300}}
				}
			} else if mode == "truncated" {
				report.Truncated = true
				for i := range api.DebugRouteDiscoveryLimit {
					route := api.DebugRouteSelector{Method: "GET", Path: fmt.Sprintf("/sparse/%d", i)}
					report.Findings = append(report.Findings, api.DebugRouteFinding{Route: route, RequestCount: 1, Reason: "insufficient_traffic"})
				}
			} else if mode == "sparse_errors" {
				report.Findings = []api.DebugRouteFinding{{Route: selector, RequestCount: 10, Reason: "insufficient_traffic"}}
			} else if mode == "both" || mode == "foreign" || mode == "surge" {
				failures := int64(18)
				if mode == "surge" {
					failures = 54
				}
				report.Findings = []api.DebugRouteFinding{{Route: selector, RequestCount: 100, ServerErrors: failures, Reason: "http_5xx_threshold_met"}}
			}
			_ = enc.Encode(report)
		case "/v1/apps/alpha/debug/requests/route-recovery":
			f.captures.Add(1)
			end, _ := time.Parse(time.RFC3339, q.Get("until"))
			if mode == "sparse" || mode == "sparse_errors" || mode == "truncated" {
				e := api.DebugRouteRecoveryEvidence{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
					Route: selector, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: health.ServingDeploymentIDs,
					RequestCount: 75, Coverage: "observed_only"}
				if mode == "sparse_errors" && q.Get("path") == "/orders" {
					e.Route = api.DebugRouteSelector{Method: "GET", Path: "/orders"}
				} else if mode == "sparse_errors" || mode == "truncated" && q.Get("signal") == "latency" {
					e.Route = api.DebugRouteSelector{Method: "GET", Path: "/catalog"}
					e.RequestCount = 150
					e.Latency = &api.DebugRouteLatencyWindow{WindowStart: e.WindowStart, WindowEnd: end, DeploymentID: "current-release", RequestCount: e.RequestCount, P95MS: 100}
				}
				if (q.Get("signal") == "latency") != (e.Latency != nil) || q.Get("path") != e.Route.Path {
					t.Errorf("unexpected follow-up: %s", r.URL)
				}
				_ = enc.Encode(e)
				return
			}
			comparison := rolloutComparisonFixture(end, "current-release")
			if adjust != nil {
				adjust(comparison)
			}
			_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
				Route: selector, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: health.ServingDeploymentIDs,
				RequestCount: 100, ServerErrors: 18, Coverage: "observed_only", RolloutComparison: comparison})
		case "/v1/deployments/current-release", "/v1/deployments/previous-release":
			_ = enc.Encode(api.DeploymentResponse{ID: strings.TrimPrefix(r.URL.Path, "/v1/deployments/"), AppID: health.AppID, Scope: health.Scope})
		case "/v1/deployments/current-release/diff":
			w.WriteHeader(http.StatusNotFound)
		case "/v1/unfinished":
			_ = enc.Encode(api.UnfinishedWork{})
		default:
			t.Errorf("unexpected request: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return f, server
}

func TestIncidentSignalsSparseNeighbour(t *testing.T) {
	f, server := newIncidentSignalsFixture(t, false)
	f.mode.Store("sparse_errors") // POST /checkout has only ten requests.
	m := &management{client: api.NewClient(server.URL, testToken)}
	end := api.DebugRouteClientWindowEnd(time.Now())
	previous := lifecycleScan(end.Add(-api.AppHealthMetricsWindow), 18, 0)
	previous.ProjectID = ""
	orders := previous.Findings[0]
	orders.Route = &api.DebugRouteSelector{Method: "GET", Path: "/orders"}
	previous.Findings = append(previous.Findings, orders)
	recordSignals(t, m, previous)
	read, err := m.readIncidentSignals(t.Context(), appArgs{App: "alpha"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := read.check(t.Context()); err != nil {
		t.Fatal(err)
	}
	out := read.value.(*incidentSignals)
	if !out.Partial || f.captures.Load() != 1 || len(out.FollowUp) != 1 ||
		out.FollowUp[0].IncidentID != previous.Findings[1].IncidentID ||
		out.FollowUp[0].Trend != "resolved" || out.FollowUp[0].RequestCount != 75 {
		t.Fatalf("expected one exact /orders recovery read, got %d reads and %+v", f.captures.Load(), out.FollowUp)
	}
	frame := m.incidentHistory.load(incidentScope{AppID: previous.AppID, Scope: previous.Scope})
	if frame == nil || len(frame.current) != 1 || frame.current[previous.Findings[0].IncidentID].last.ServerErrors != 18 {
		t.Fatal("lost the unresolved sparse /checkout incident")
	}
}

func TestIncidentSignalsIndependentRecovery(t *testing.T) {
	for _, mode := range []string{"sparse", "sparse_errors", "truncated", "latency_denied", "latency_backoff", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			f, server := newIncidentSignalsFixture(t, false)
			f.mode.Store(mode)
			m := &management{client: api.NewClient(server.URL, testToken)}
			end := api.DebugRouteClientWindowEnd(time.Now())
			previous := lifecycleScan(end.Add(-api.AppHealthMetricsWindow), 18, 300)
			previous.ProjectID = ""
			recordSignals(t, m, previous)
			read, err := m.readIncidentSignals(t.Context(), appArgs{App: "alpha"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := read.check(t.Context()); err != nil {
				t.Fatal(err)
			}
			out := read.value.(*incidentSignals)
			if !out.Partial {
				t.Fatal("lost partial coverage")
			}
			resolved, outstanding, requests := 0, 1, int64(75)
			switch mode {
			case "truncated":
				if f.captures.Load() != 2 || len(out.FollowUp) != 2 || out.FollowUp[0].Trend != "resolved" || out.FollowUp[1].Trend != "resolved" {
					t.Fatalf("expected both exact reads despite truncated discovery, got %d reads and %+v", f.captures.Load(), out.FollowUp)
				}
				return
			case "sparse":
				// Enough requests to confirm 5xx recovery only.
			case "sparse_errors":
				resolved, outstanding, requests = 1, 0, 150
			default:
				if len(out.FollowUp) != 0 || f.captures.Load() != 0 {
					t.Fatalf("unexpected follow-up during %s: %+v", mode, out.FollowUp)
				}
				return
			}
			if f.captures.Load() != 1 || len(out.FollowUp) != 1 || out.FollowUp[0].IncidentID != previous.Findings[resolved].IncidentID ||
				out.FollowUp[0].Trend != "resolved" || out.FollowUp[0].RequestCount != requests {
				t.Fatalf("expected independent resolution, got %+v, checks %+v", out.FollowUp, out.Checks)
			}
			frame := m.incidentHistory.load(incidentScope{AppID: previous.AppID, Scope: previous.Scope})
			if frame == nil || len(frame.current) != 1 || frame.current[previous.Findings[outstanding].IncidentID].kind != previous.Findings[outstanding].Kind {
				t.Fatal("resolution lost the outstanding incident")
			}
		})
	}
}

func TestIncidentSignalsScanAndCapture(t *testing.T) {
	f, b := newIncidentSignalsFixture(t, true)
	f.mode.Store("both")
	c, ctx := connectConfiguredTestServer(t, b, Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := appArgs{App: "alpha", Project: "shop", Environment: "staging"}
	result := callTool(t, ctx, c, scanIncidentSignalsTool, args, false)
	var findings []incidentSignal
	if json.Unmarshal(result["findings"], &findings) != nil || len(findings) != 2 || string(result["status"]) != `"detected"` ||
		string(result["partial"]) != "false" || string(result["resource_uri"]) != `"gregale://projects/shop/environments/staging/apps/alpha/incident-signals"` ||
		f.reads.Load() != 2 || f.captures.Load() != 0 {
		t.Fatalf("incomplete or costly scan: %s", result)
	}
	if findings[0].ServerErrors != 18 || findings[1].P95MS != 300 || findings[1].BeforeP95MS != 90 ||
		findings[1].Capture.Arguments["signal"] != "latency" {
		t.Fatalf("incorrect findings: %+v", findings)
	}
	for _, finding := range findings {
		if finding.Capture.Arguments["finding_environment_id"] != "env-stage" || finding.Capture.Arguments["window_end"] != strings.Trim(string(result["window_end"]), `"`) {
			t.Fatalf("unbound capture: %+v", finding)
		}
		bundle := callTool(t, ctx, c, finding.Capture.Tool, finding.Capture.Arguments, false)
		var diagnosis incidentDiagnosis
		if json.Unmarshal(bundle["diagnosis"], &diagnosis) != nil || diagnosis.Symptom != finding.Kind ||
			bundle["verification_baseline"] == nil || bundle["rollback_review"] != nil {
			t.Fatalf("capture lost diagnosis or scope: %s", bundle)
		}
		if finding.Kind == "route_5xx" && diagnosis.ReleaseRelation != "crossed_threshold_after_rollout" ||
			finding.Kind == "route_latency" && diagnosis.ReleaseRelation != "same_release" {
			t.Fatalf("bad release attribution: %+v", diagnosis)
		}
	}
}

func TestIncidentSignalsCoverageAndIdentity(t *testing.T) {
	f, b := newIncidentSignalsFixture(t, false)
	opts := Options{APIBase: b.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}
	c, ctx := connectConfiguredTestServer(t, b, opts, "2025-11-25")
	args := appArgs{App: "alpha"}
	for _, tc := range []struct {
		mode, status string
		reads        int32
	}{
		{"clear", "no_signals", 2}, {"sparse", "inconclusive", 2}, {"stale", "inconclusive", 0}, {"foreign", "inconclusive", 1}, {"failed", "detected", 2},
	} {
		f.mode.Store(tc.mode)
		before := f.reads.Load()
		result := callTool(t, ctx, c, scanIncidentSignalsTool, args, false)
		if string(result["status"]) != `"`+tc.status+`"` || f.reads.Load()-before != tc.reads ||
			tc.status == "inconclusive" && (string(result["findings"]) != "[]" || string(result["partial"]) != "true") {
			t.Fatalf("mode %s: %s", tc.mode, result)
		}
	}
	opts.Environments = &EnvironmentConsent{}
	_, m, err := newManagementServer(api.NewClient(b.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	before := f.reads.Load()
	if _, err = m.readIncidentSignals(ctx, args, nil); err == nil || f.reads.Load() != before {
		t.Fatal("read telemetry without consent")
	}
	m.opts.Environments.RequestReadApps = map[string]string{"alpha": "app-one"}
	read, err := m.readIncidentSignals(ctx, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	delete(m.opts.Environments.RequestReadApps, "alpha")
	if read.check(ctx) == nil {
		t.Fatal("released results after diagnostic access changed")
	}
}

func TestIncidentSignalsSubscriptionRetriesBusyDelivery(t *testing.T) {
	const uri = "gregale://default/apps/alpha/incident-signals"
	f, b := newIncidentSignalsFixture(t, false)
	h := connectSubscriptionHarness(t, b, Options{APIBase: b.URL}, "2026-07-28", true)
	var first atomic.Bool
	busy := make(chan struct{})
	h.manager.resourceServer.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "notifications/resources/updated" || !first.CompareAndSwap(false, true) {
				return next(ctx, method, req)
			}
			// Only the recipient's first recheck sees a saturated bridge.
			slots := h.manager.admission.short
			for range cap(slots) {
				slots <- struct{}{}
			}
			result, err := next(ctx, method, req)
			for range cap(slots) {
				<-slots
			}
			close(busy)
			return result, err
		}
	})
	h.subscribe(t, uri)
	f.mode.Store("both")
	h.manager.subscriptions.mu.Lock()
	for group := range h.manager.subscriptions.groups {
		group.subscriptions[uri].signalWindow = time.Time{}
	}
	h.manager.subscriptions.mu.Unlock()
	select {
	case <-busy:
	case <-h.ctx.Done():
		t.Fatal("first delivery never attempted")
	}
	select {
	case update := <-h.updates:
		if update.URI != uri || f.reads.Load() < 8 {
			t.Fatalf("missing retry or recipient recheck: %+v with %d reads", update, f.reads.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("busy recipient did not retry the changed window")
	}
	select {
	case <-h.updates:
		t.Fatal("duplicate update after retry")
	case <-time.After(125 * time.Millisecond):
	}
}

func TestIncidentSignalsSubscription(t *testing.T) {
	const uri = "gregale://default/apps/alpha/incident-signals"
	f, b := newIncidentSignalsFixture(t, false)
	h := connectSubscriptionHarness(t, b, Options{APIBase: b.URL}, "2026-07-28", true)
	h.subscribe(t, uri)
	advance := func() {
		h.manager.subscriptions.mu.Lock()
		defer h.manager.subscriptions.mu.Unlock()
		for group := range h.manager.subscriptions.groups {
			group.subscriptions[uri].signalWindow = time.Time{}
		}
	}
	f.mode.Store("both")
	advance()
	select {
	case update := <-h.updates:
		raw, _ := json.Marshal(update)
		if update.URI != uri || strings.Contains(string(raw), "/checkout") || strings.Contains(string(raw), "app-one") {
			t.Fatalf("invalid notification: %s", raw)
		}
	case <-h.ctx.Done():
		t.Fatal("missing incident notification")
	}
	res, err := h.client.ReadResource(h.ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil || len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "route_5xx") {
		t.Fatalf("cannot reread incident: %v", err)
	}
	before := f.reads.Load()
	window := api.DebugRouteClientWindowEnd(time.Now())
	advance()
	select {
	case <-h.updates:
		t.Fatal("unchanged incidents notified again")
	case <-time.After(125 * time.Millisecond):
	}
	if n := f.reads.Load() - before; n != 2 && (n != 4 || window.Equal(api.DebugRouteClientWindowEnd(time.Now()))) {
		t.Fatalf("expected one pair of reads per closed minute, got %d", n)
	}
	before = f.reads.Load()
	f.mode.Store("recreated")
	advance()
	awaitResourceGroups(t, h, 0)
	if f.reads.Load() != before {
		t.Fatal("subscription followed a recreated app")
	}
}
