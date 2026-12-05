package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestRenderDebugStatus(t *testing.T) {
	resp := api.DebugStatusResponse{
		Verdict: api.DebugStatusRollback, Headline: "Rolled back at 10% traffic: 5xx regression.", Since: "1h",
		Health: api.DebugStatusHealth{Requests: 120, ServerErrors: 3, P95MS: 85},
		Deployments: []api.DebugStatusDeployment{
			{ID: "3f2a9c41-0000-4000-8000-000000000001", TrafficPercent: 100, CommitSHA: "a1b2c3d4e5f6"},
		},
		Rollout:          &api.DebugRolloutExplanation{State: api.DebugRolloutAborted, Headline: "Rolled back at 10% traffic: 5xx regression."},
		Regressions:      []api.DebugRegressionItem{{Route: "/checkout", Kind: "errors", ErrorRatePct: 95.2, DeploymentID: "7d1e2f3a-0000-4000-8000-000000000002"}},
		RegressionsTotal: 3,
		RecentFailures:   []api.DebugTelemetryRequestItem{{RequestID: "req_8f2", Method: "GET", Route: "GET /checkout", Status: 500, ReceivedAt: "2026-10-22T12:04:31.118Z"}},
		OOMKills: []api.DebugStatusOOMKill{
			{At: "2026-10-22T11:50:02Z", DeploymentID: "3f2a9c41-0000-4000-8000-000000000001", PeakMB: 600, PlanMB: 512},
			{At: "2026-10-22T11:41:00Z", DeploymentID: "7d1e2f3a-0000-4000-8000-000000000002", PlanMB: 512, DeploymentFailed: true},
		},
		OOMKillsTotal: 4,
		OOMFix:        "• upgrade from a 512 MB plan to a plan with at least 608 MB of RAM\n• trim in-memory state",
	}
	var out bytes.Buffer
	renderDebugStatusDetails(&out, "shop", resp)
	got := out.String()
	for _, want := range []string{
		"shop: rolled back\n  Rolled back at 10% traffic: 5xx regression.",
		"120 requests, 3 server errors, p95 85 ms",
		"3f2a9c41  100%  commit a1b2c3d4",
		"/checkout  errors 95.2% (was 0.0%)  deployment 7d1e2f3a",
		"... and 2 more",
		"12:04:31  GET /checkout  500  req_8f2",
		"Out of memory ",
		"11:50:02  peak 600 MB, plan 512 MB  deployment 3f2a9c41  (instance replaced)",
		"... and 2 more",
		"11:41:00  plan 512 MB  deployment 7d1e2f3a  (deployment failed)",
		"off (set tracing.enabled: true",
		"Memory:\n  • upgrade from a 512 MB plan to a plan with at least 608 MB of RAM\n  • trim in-memory state\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("status output missing %q:\n%s", want, got)
		}
	}
}

func TestRenderDebugRollout(t *testing.T) {
	resp := api.DebugRolloutExplanation{
		DeploymentID: "7d1e2f3a-0000-4000-8000-000000000002", StableDeploymentID: "3f2a9c41-0000-4000-8000-000000000001",
		State: api.DebugRolloutAborted, Headline: "Rolled back at 10% traffic: 5xx regression.",
		WindowStart: "2026-10-22T11:40:00Z", WindowEnd: "2026-10-22T11:45:00Z", RetentionClamped: true,
		Decision: &api.RolloutDecision{Kind: api.RolloutDecisionAbort, Rule: api.RolloutRuleAbort5xx, Step: 0, TrafficPercent: 10},
		Routes:   []api.DebugRolloutRoute{{Route: "/checkout", CandidateRequests: 21, CandidateServerErrors: 20, CandidateP95MS: 90, StableRequests: 21, StableP95MS: 80}},
		Examples: []api.DebugTelemetryRequestItem{{ID: "row-1", Method: "GET", Route: "/checkout", Status: 500, LatencyMS: 12, ReceivedAt: "2026-10-22T11:44:01Z"}},
		Regressions: []api.DebugRegressionItem{{Route: "/checkout", P95MS: 900, P95BaseMS: 200,
			SuspectedDependency: &api.DebugSuspectedDependency{Name: "postgres SELECT orders"}}},
	}
	var out bytes.Buffer
	renderDebugRollout(&out, "shop", resp)
	got := out.String()
	for _, want := range []string{
		"Rolled back at 10% traffic: 5xx regression.\nDeployment 7d1e2f3a-0000-4000-8000-000000000002 vs stable 3f2a9c41",
		"(shortened to the plan's debugger retention)",
		"Decision abort_5xx (abort) at step 1, 10% traffic",
		"/checkout  21        20             90 ms  0/21           80 ms",
		"11:44:01  GET /checkout  500  12 ms  gregale debug requests inspect shop row-1",
		"/checkout  p95 900 ms (was 200 ms)  suspected: postgres SELECT orders",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rollout output missing %q:\n%s", want, got)
		}
	}

	out.Reset()
	renderDebugRollout(&out, "shop", api.DebugRolloutExplanation{State: api.DebugRolloutNone, Headline: "No canary rollout among the app's recent deployments."})
	if out.String() != "No canary rollout among the app's recent deployments.\n" {
		t.Fatalf("no-rollout output = %q", out.String())
	}
}

func TestCmdDebugStatusLinkedAppHandoffs(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if _, err := saveProjectContext(dir, localProjectContext{Version: projectContextVersion, Project: "shop", App: "checkout", Environment: "staging"}); err != nil {
		t.Fatal(err)
	}
	const sampleID = "176f85e2-8859-47f9-845a-8bffcc1ff461"
	const servingID = "641ee6cf-2d21-4ac7-b623-4ed4651dfef3"
	const candidateID = "9c7f077c-1b71-49d8-bb29-fff7da2784f5"
	for _, tc := range []struct {
		name, code, nextTool string
		configure            func(*api.AppHealthResponse)
	}{
		{"recurring 5xx", "request_errors", "gregale_get_request_evidence", func(a *api.AppHealthResponse) {
			a.Triage = &api.AppHealthTriage{Code: "request_errors", Summary: "Serving requests returned 5xx.", ObservedAt: a.EvaluatedAt,
				Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, DeploymentID: servingID, RequestID: sampleID}}
		}},
		{"expected idle", "idle", "", func(a *api.AppHealthResponse) {
			a.Status, a.Phase = "healthy", "idle"
		}},
		{"failed candidate", "failed_release", "gregale_get_deployment", func(a *api.AppHealthResponse) {
			a.Status, a.LatestDeploymentID = "degraded", candidateID
			a.Checks = []api.AppHealthCheck{{Code: "latest_deployment", Status: "warning", DeploymentID: candidateID}}
		}},
		{"expired observation", "stale", "", func(a *api.AppHealthResponse) {
			a.EvaluatedAt = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
			a.Triage = &api.AppHealthTriage{Code: "request_errors",
				Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, DeploymentID: servingID, RequestID: sampleID}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assessment := api.AppHealthResponse{Scope: "staging", Status: "unhealthy", Phase: "serving",
				EvaluatedAt: time.Now().Format(time.RFC3339Nano), ValidForSeconds: 120,
				ServingDeploymentIDs: []string{servingID}, LatestDeploymentID: servingID}
			tc.configure(&assessment)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/checkout/health" || r.URL.Query().Get("environment") != "staging" {
					t.Errorf("unexpected health request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(assessment)
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			old := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = old })
			if code := Run([]string{"--json", "debug", "status"}); code != 0 {
				t.Fatalf("exit %d: %s", code, out.String())
			}
			var got debugStatusReceipt
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Scope != "staging" || got.App != "checkout" || got.Triage.Code != tc.code {
				t.Fatalf("wrong assessment: %v %s", err, out.String())
			}
			switch tc.nextTool {
			case "":
				if got.Next != nil || got.NextCommand != "" {
					t.Fatalf("unexpected next step: %s", out.String())
				}
			case "gregale_get_request_evidence":
				if got.Next == nil || got.Next.Tool != tc.nextTool || got.Next.Arguments["request_id"] != sampleID || !strings.Contains(got.NextCommand, sampleID) {
					t.Fatalf("wrong request evidence target: %s", out.String())
				}
			case "gregale_get_deployment":
				if got.Next == nil || got.Next.Tool != tc.nextTool || got.Next.Arguments["deployment_id"] != candidateID ||
					got.Next.Arguments["include_build_logs"] != true || !strings.Contains(got.NextCommand, candidateID) ||
					!strings.Contains(got.Triage.Summary, "still receiving traffic") {
					t.Fatalf("wrong failed candidate handoff: %s", out.String())
				}
			}
		})
	}
}

func TestCmdDebugStatusRouteDiscovery(t *testing.T) {
	t.Chdir(t.TempDir())
	const appID, projectID, environmentID, deploymentID = "app-one", "project-one", "env-stage", "serving-release"
	health := api.AppHealthResponse{AppID: appID, ProjectID: projectID, EnvironmentID: environmentID, Scope: "staging",
		Status: "healthy", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 120,
		ServingDeploymentIDs: []string{deploymentID},
		Triage:               &api.AppHealthTriage{Code: "healthy", Summary: "The app is healthy."}}
	var changed, noConfirmed atomic.Bool
	var discoveredWindow, capturedWindow atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/checkout" && q.Get("environment") != "staging" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = enc.Encode(api.AppResponse{ID: appID, ProjectID: projectID, Slug: "checkout"})
		case "/v1/apps/checkout/health":
			_ = enc.Encode(health)
		case "/v1/apps/checkout/debug/requests/route-discovery":
			end, err := time.Parse(time.RFC3339Nano, q.Get("until"))
			if err != nil {
				t.Errorf("bad discovery window: %v", err)
			}
			discoveredWindow.Store(end.Unix())
			findings := []api.DebugRouteFinding{
				{Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, RequestCount: 100, ServerErrors: 12, Reason: "http_5xx_threshold_met"},
				{Route: api.DebugRouteSelector{Method: "GET", Path: "/receipt"}, RequestCount: 14, ServerErrors: 2, Reason: "insufficient_traffic"},
			}
			if noConfirmed.Load() {
				findings = nil
			}
			_ = enc.Encode(api.DebugRouteDiscovery{AppID: appID, ProjectID: projectID, EnvironmentID: environmentID, Scope: "staging",
				ServingDeploymentIDs: []string{deploymentID}, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
				Coverage: "observed_only", Findings: findings})
		case "/v1/apps/checkout/debug/requests/route-recovery":
			end, err := time.Parse(time.RFC3339Nano, q.Get("until"))
			if err != nil || q.Get("method") != "POST" || q.Get("path") != "/checkout" {
				t.Errorf("bad route capture: %s", r.URL)
			}
			capturedWindow.Store(end.Unix())
			release := deploymentID
			if changed.Load() {
				release = "different-serving-release"
			}
			_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: appID, ProjectID: projectID, EnvironmentID: environmentID, Scope: "staging",
				ServingDeploymentIDs: []string{release}, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
				Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, Coverage: "observed_only", RequestCount: 100, ServerErrors: 12})
		default:
			t.Errorf("unexpected route status read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var output bytes.Buffer
	old := osStdout
	osStdout = &output
	t.Cleanup(func() { osStdout = old })
	args := []string{"debug", "status", "checkout", "--environment", "staging", "--routes"}
	if code := Run(append([]string{"--json"}, args...)); code != 0 {
		t.Fatalf("exit %d: %s", code, output.String())
	}
	var got debugStatusReceipt
	if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.Triage.Code != "healthy" ||
		got.Routes == nil || got.Routes.WindowEnd == nil || got.Routes.Status != "failing_routes" || len(got.Routes.Findings) != 2 {
		t.Fatalf("invalid status receipt: %v %s", err, output.String())
	}
	failed, sparse := got.Routes.Findings[0], got.Routes.Findings[1]
	windowEnd := got.Routes.WindowEnd.Format(time.RFC3339)
	if failed.Status != "failing" || failed.ServerErrors != 12 || failed.RequestCount != 100 ||
		!strings.Contains(failed.NextCommand, "debug bundle --environment staging --route 'POST /checkout' --window-end "+windowEnd+
			" --serving-releases "+deploymentID+" --finding-environment-id "+environmentID+" -- checkout") ||
		sparse.Status != "insufficient_evidence" || sparse.NextCommand != "" {
		t.Fatalf("route counts or capture command were lost: %s", output.String())
	}
	output.Reset()
	if code := Run(args); code != 0 || !strings.Contains(output.String(), "POST /checkout  12/100 5xx") ||
		!strings.Contains(output.String(), "GET /receipt  2/14 5xx — insufficient evidence") {
		t.Fatalf("unexpected text status, exit %d: %s", code, output.String())
	}
	// A saved action may be used after several newer windows have closed.
	original := got.Routes.WindowEnd.Add(-2 * time.Minute)
	capture := []string{"--json", "debug", "bundle", "--environment", "staging", "--route", "POST /checkout",
		"--window-end", original.Format(time.RFC3339), "--serving-releases", deploymentID, "--finding-environment-id", environmentID, "--", "checkout"}
	type captureResult struct {
		Selection            *mcpmanagement.TopRouteSelection `json:"route_selection"`
		Route                *mcpmanagement.RouteIncident     `json:"route"`
		VerificationBaseline json.RawMessage                  `json:"verification_baseline"`
		NextCommand          string                           `json:"next_command"`
	}
	output.Reset()
	var saved captureResult
	if code := Run(capture); code != 0 {
		t.Fatalf("capture exit %d: %s", code, output.String())
	}
	if err := json.Unmarshal(output.Bytes(), &saved); err != nil || saved.Route == nil || saved.Route.FindingWindow == nil ||
		capturedWindow.Load() != original.Unix() || saved.Route.FindingWindow.WindowEnd != original.Format(time.RFC3339) ||
		saved.Route.Verdict != "failing" || len(saved.VerificationBaseline) == 0 || saved.NextCommand != "" ||
		saved.Route.InvestigationLead == nil || saved.Route.InvestigationLead.Code != "limited_evidence" {
		t.Fatalf("the bundle lost the original window: %v %s", err, output.String())
	}
	changed.Store(true)
	output.Reset()
	var unavailable captureResult
	if code := Run(capture); code != 0 {
		t.Fatalf("inconclusive capture exit %d: %s", code, output.String())
	}
	if err := json.Unmarshal(output.Bytes(), &unavailable); err != nil || unavailable.Route == nil ||
		unavailable.Route.Reason != "route_finding_scope_changed" || unavailable.Route.Observation != nil ||
		len(unavailable.VerificationBaseline) != 0 ||
		!strings.Contains(unavailable.NextCommand, "debug status --environment staging --routes -- checkout") {
		t.Fatalf("the changed scope did not offer a fresh scan: %v %s", err, output.String())
	}
	changed.Store(false)
	for _, selected := range []bool{true, false} {
		noConfirmed.Store(!selected)
		capturedWindow.Store(0)
		output.Reset()
		const path = "top-route.json"
		if code := Run([]string{"debug", "bundle", "checkout", "--environment", "staging", "--top-route", "--output", path}); code != 0 {
			t.Fatalf("top-route capture exit %d: %s", code, output.String())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var bundle captureResult
		if err := json.Unmarshal(data, &bundle); err != nil || bundle.Selection == nil || !strings.Contains(output.String(), bundle.Selection.Summary) {
			t.Fatalf("missing route selection in file or CLI output: %v %s\n%s", err, data, &output)
		}
		if selected {
			if bundle.Selection.Status != "selected" || bundle.Route == nil || bundle.Route.Selector != failed.Route ||
				capturedWindow.Load() != discoveredWindow.Load() || len(bundle.VerificationBaseline) == 0 {
				t.Fatalf("top-route lost its discovery window or baseline: %s", data)
			}
		} else if bundle.Selection.Status != "no_failing_routes" || bundle.Route != nil ||
			capturedWindow.Load() != 0 || len(bundle.VerificationBaseline) != 0 {
			t.Fatalf("no confirmed route should return only the discovery result: %s", data)
		}
	}
	if code := Run([]string{"debug", "bundle", "checkout", "--top-route", "--route", "POST /checkout"}); code == 0 {
		t.Fatal("accepted two route selectors")
	}
}
