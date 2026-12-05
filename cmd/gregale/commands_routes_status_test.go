package main_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routestatus"
)

type routeStatusTestOptions struct {
	telemetryErr                  bool
	contractTruncated             bool
	graphUnavailable              bool
	graphDeploymentID, selectedID string
	graphCandidateID              string
	changedMonitorRevision        bool
	canaryReportRevision          int64
	pagedIncidents                bool
	historyUnavailable            bool
}

func routeStatusTestServer(t *testing.T, opts routeStatusTestOptions) *httptest.Server {
	t.Helper()
	budget := int64(100)
	serving := "11111111-1111-4111-8111-111111111111"
	if opts.graphDeploymentID != "" {
		serving = opts.graphDeploymentID
	}
	if opts.selectedID != "" {
		serving = opts.selectedID
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("routes status sent a write: %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/apps/demo/deployments":
			if opts.historyUnavailable && r.URL.Query().Has("before") {
				t.Error("route status requested historical deployments after receiving the Production graph")
				api.WriteProblem(w, api.ErrCapacity("historical page unavailable"))
				return
			}
			graphID := opts.graphDeploymentID
			if r.URL.Query().Get("include_production_graph") == "true" {
				if opts.graphUnavailable {
					api.WriteProblem(w, api.ErrCapacity("could not resolve the active Production release graph"))
					return
				}
			} else if !opts.graphUnavailable {
				t.Errorf("deployment list did not request the Production graph: %s", r.URL.RawQuery)
				graphID = ""
			}
			page := api.DeploymentListResponse{ProductionGraphDeploymentID: graphID, ProductionGraphCandidateDeploymentID: opts.graphCandidateID, Items: []api.DeploymentResponse{
				{ID: "11111111-1111-4111-8111-111111111111", Status: "live", Scope: "production", TrafficPercent: 90},
				{ID: "22222222-2222-4222-8222-222222222222", Status: "live", Scope: "production", TrafficPercent: 10, CanaryStep: 1, CanaryTotalSteps: 4},
				{ID: "33333333-3333-4333-8333-333333333333", Status: "superseded", Revision: 3},
				{ID: "44444444-4444-4444-8444-444444444444", Status: "live", Scope: "default", TrafficPercent: 100},
				{ID: "55555555-5555-4555-8555-555555555555", Status: "live", Scope: "staging", TrafficPercent: 100},
				{ID: "66666666-6666-4666-8666-666666666666", Status: "live", Scope: "production", TrafficPercent: 0},
			}}
			if opts.historyUnavailable {
				page.NextBefore = "2026-12-03T11:00:00Z"
			}
			main.WriteJSONTest(w, page)
		case "/v1/apps/demo/analytics/route-customers":
			if r.URL.Query().Get("deployment_id") != serving {
				t.Errorf("usage read the wrong deployment: %s", r.URL.RawQuery)
			}
			if opts.telemetryErr {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(api.Problem{Status: 403, Code: "plan_feature_gated", Title: "Plan", Detail: "analytics is not included in this plan"})
				return
			}
			main.WriteJSONTest(w, api.RouteCustomerUsageResponse{Routes: []api.RouteCustomerUsage{
				{Route: "POST /checkout", Method: "POST", Requests: 900, PlatformTenantCount: 40},
				{Route: "GET /debug", Method: "GET", Requests: 50, PlatformTenantCount: 1},
			}})
		case "/v1/apps/demo/deployments/" + serving + "/openapi":
			doc := map[string]any{"openapi": "3.1.0", "paths": map[string]any{"/checkout": map[string]any{"post": map[string]any{"operationId": "checkout"}}}}
			if opts.contractTruncated {
				w.Header().Set("X-OpenAPI-Doc-Truncated", "1")
			}
			main.WriteJSONTest(w, doc)
		case "/v1/apps/demo/route-health/gate":
			if opts.graphUnavailable {
				t.Error("unavailable Production graph fell back to the current canary gate")
			}
			if opts.graphDeploymentID != "" {
				t.Error("project graph borrowed the app route-health gate")
			}
			if opts.selectedID != "" && opts.selectedID != opts.graphCandidateID {
				t.Error("historical deployment borrowed the current canary gate")
			}
			routes := []api.RouteHealthRoute{}
			if opts.canaryReportRevision != 0 {
				routes = append(routes, api.RouteHealthRoute{Method: "GET", Path: "/debug"})
			}
			main.WriteJSONTest(w, api.RouteHealthGate{Mode: "enforce", Revision: 1, Routes: routes})
		case "/v1/apps/demo/route-health/deployments/22222222-2222-4222-8222-222222222222":
			main.WriteJSONTest(w, api.RouteHealthReport{Revision: opts.canaryReportRevision, Routes: []api.RouteHealthFinding{
				{Method: "GET", Path: "/debug", Status: "healthy"},
			}})
		case "/v1/apps/demo/route-monitor":
			main.WriteJSONTest(w, api.RouteMonitorConfig{Enabled: true, OnViolation: "rollback", Revision: 2, Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", Max5xxRateBPS: &budget}}})
		case "/v1/apps/demo/route-monitor/report":
			revision := int64(2)
			if opts.changedMonitorRevision {
				revision++
			}
			main.WriteJSONTest(w, api.RouteMonitorReport{Revision: revision, DeploymentID: "11111111-1111-4111-8111-111111111111", Routes: []api.RouteMonitorFinding{{Route: api.RouteMonitorRoute{Method: "POST", Path: "/checkout"}, Status: "healthy"}}})
		case "/v1/apps/demo/route-monitor/incidents":
			if opts.pagedIncidents {
				const activeDeployment = "11111111-1111-4111-8111-111111111111"
				const boundary = "77777777-7777-4777-8777-000000000010"
				switch before := r.URL.Query().Get("before"); before {
				case "":
					incidents := make([]api.RouteMonitorIncident, api.RouteMonitorMaxPage)
					for i := range incidents {
						incidents[i] = api.RouteMonitorIncident{ID: fmt.Sprintf("77777777-7777-4777-8777-%012d", i+1), DeploymentID: activeDeployment}
					}
					main.WriteJSONTest(w, api.RouteMonitorIncidentPage{Incidents: incidents, NextBefore: boundary})
				case boundary:
					main.WriteJSONTest(w, api.RouteMonitorIncidentPage{Incidents: []api.RouteMonitorIncident{
						{ID: "selected-latest", DeploymentID: serving},
						{ID: "selected-older", DeploymentID: serving},
					}})
				default:
					t.Errorf("unexpected incident cursor %q", before)
					http.NotFound(w, r)
				}
				return
			}
			main.WriteJSONTest(w, api.RouteMonitorIncidentPage{Incidents: []api.RouteMonitorIncident{{ID: "previous-incident", DeploymentID: "11111111-1111-4111-8111-111111111111"}}})
		case "/v1/apps/demo/routes/advice":
			main.WriteJSONTest(w, api.RouteAdviceResponse{Slug: "demo", Suggestions: []api.RouteAdviceSuggestion{
				{ID: "a1", Kind: api.RouteAdviceKindCache, Method: "GET", Route: "/debug", Title: "Cache GET /debug"},
			}})
		case "/v1/apps/demo/route-requirements":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(api.Problem{Status: 404, Code: "not_found", Title: "Not found"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func runRouteStatusCLI(t *testing.T, server *httptest.Server, args ...string) (int, string) {
	t.Helper()
	main.ResetJSONOut(t)
	main.SetPreviewTestAuth(t)
	t.Setenv("FAAS_API", server.URL)
	var output bytes.Buffer
	old := (*main.OsStdout)
	(*main.OsStdout) = &output
	t.Cleanup(func() { (*main.OsStdout) = old })
	code := main.Run(append([]string{"routes", "status", "demo"}, args...))
	return code, output.String()
}

func TestRoutesStatusCLIJoinsReadOnlySources(t *testing.T) {
	server := routeStatusTestServer(t, routeStatusTestOptions{})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	var s routestatus.Status
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	if s.ServingDeploymentID != "11111111-1111-4111-8111-111111111111" || s.CandidateDeployment != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("deployments = %s / %s", s.ServingDeploymentID, s.CandidateDeployment)
	}
	if len(s.Routes) != 2 || s.Routes[0].Path != "/checkout" || s.Routes[0].Protection != "rollback" || s.Routes[1].Path != "/debug" {
		t.Fatalf("routes = %+v", s.Routes)
	}
	if s.Summary.Unprotected != 1 || s.LatestIncident == nil || len(s.Unavailable) != 0 {
		t.Fatalf("summary = %+v unavailable = %v (a missing requirements file is not an error)", s.Summary, s.Unavailable)
	}
	if s.Summary.Advice != 1 || !slices.Contains(s.Routes[1].Gaps, routestatus.GapAdviceAvailable) {
		t.Fatalf("advice summary = %d, /debug gaps = %v", s.Summary.Advice, s.Routes[1].Gaps)
	}
	if !slices.Contains(s.Routes[1].Gaps, routestatus.GapOutsideContract) {
		t.Fatalf("complete contract did not flag /debug: %+v", s.Routes[1])
	}
}

func TestRoutesStatusCLITruncatedContractKeepsKnownMatches(t *testing.T) {
	server := routeStatusTestServer(t, routeStatusTestOptions{contractTruncated: true})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if !strings.Contains(status.Unavailable["contract"], "truncated") {
		t.Fatalf("missing partial contract diagnostic: %v", status.Unavailable)
	}
	if len(status.Routes) != 2 || status.Routes[0].Path != "/checkout" || !status.Routes[0].InContract {
		t.Fatalf("truncated contract lost a known operation: %+v", status.Routes)
	}
	debug := status.Routes[1]
	if debug.Path != "/debug" || debug.Requests != 50 || slices.Contains(debug.Gaps, routestatus.GapOutsideContract) {
		t.Fatalf("truncated contract should preserve /debug traffic with unknown contract coverage: %+v", debug)
	}
}

func TestRoutesStatusCLIReportsUnavailableSections(t *testing.T) {
	server := routeStatusTestServer(t, routeStatusTestOptions{telemetryErr: true})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	// Prod hunt r61: REQUESTS counts the serving deployment, and says so.
	for _, want := range []string{"Routes for demo", "Traffic to the serving deployment over", "POST", "/checkout", "rollback healthy", "Unavailable:", "traffic: analytics is not included in this plan"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestRoutesStatusCLIUsesActiveProductionGraph(t *testing.T) {
	const graphDeploymentID = "66666666-6666-4666-8666-666666666666"
	server := routeStatusTestServer(t, routeStatusTestOptions{graphDeploymentID: graphDeploymentID, canaryReportRevision: 1})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if status.ServingDeploymentID != graphDeploymentID || status.CandidateDeployment != "" || len(status.Routes) == 0 {
		t.Fatalf("status did not use the active graph member: %+v", status)
	}
	if status.Unavailable["canary"] != "project graphs use project release verification" {
		t.Fatalf("active project graph showed an app canary gate: %+v", status)
	}
	if status.Summary.Rollback != 0 || status.LatestIncident != nil || status.Unavailable["production_report"] == "" {
		t.Fatalf("status used monitor evidence from the weighted deployment: %+v", status)
	}
	if status.Summary.Unprotected != 0 || status.Summary.Protected != 0 || status.Routes[0].Protection != "unknown" ||
		!slices.Contains(status.Routes[0].Gaps, routestatus.GapProtectionUnknown) {
		t.Fatalf("unavailable monitor evidence was classified as absent protection: %+v", status)
	}
}

func TestRoutesStatusCLIUsesProductionCanaryGraph(t *testing.T) {
	const baseline = "66666666-6666-4666-8666-666666666666"
	const candidate = "77777777-7777-4777-8777-777777777777"
	for _, selected := range []bool{false, true} {
		opts := routeStatusTestOptions{graphDeploymentID: baseline, graphCandidateID: candidate, canaryReportRevision: 1, historyUnavailable: true}
		args := []string{"--json"}
		if selected {
			opts.selectedID = candidate
			args = append(args, "--deployment", candidate)
		}
		server := routeStatusTestServer(t, opts)
		code, out := runRouteStatusCLI(t, server, args...)
		server.Close()
		var status routestatus.Status
		if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil || status.CandidateDeployment != candidate ||
			status.Unavailable["canary"] != "project graphs use project release verification" {
			t.Fatalf("graph canary status (selected=%v) exit %d, decode %v: %s", selected, code, err, out)
		}
	}
}

func TestRoutesStatusCLISelectsHistoricalDeploymentWithoutCanary(t *testing.T) {
	const historical = "33333333-3333-4333-8333-333333333333"
	server := routeStatusTestServer(t, routeStatusTestOptions{selectedID: historical})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--deployment", historical, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if status.SelectedDeploymentID != historical || status.ServingDeploymentID != "" || status.CandidateDeployment != "" ||
		len(status.Routes) == 0 || status.Routes[0].Canary != nil || status.Routes[0].Requests != 900 {
		t.Fatalf("historical traffic did not stay scoped to the selected release: %+v", status)
	}
}

func TestRoutesStatusCLISelectsHistoricalDeploymentWhenGraphIsUnavailable(t *testing.T) {
	const historical = "33333333-3333-4333-8333-333333333333"
	for _, ref := range []string{historical, "v3"} {
		t.Run(ref, func(t *testing.T) {
			server := routeStatusTestServer(t, routeStatusTestOptions{selectedID: historical, graphUnavailable: true})
			defer server.Close()
			code, out := runRouteStatusCLI(t, server, "--deployment", ref, "--json")
			var status routestatus.Status
			if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
				t.Fatalf("exit %d, decode error %v: %s", code, err, out)
			}
			if status.SelectedDeploymentID != historical || status.CandidateDeployment != "" ||
				status.Unavailable["canary"] != "could not resolve the active Production release graph" ||
				len(status.Routes) == 0 || status.Routes[0].Requests != 900 || !status.Routes[0].InContract || status.Routes[0].Canary != nil ||
				status.Unavailable["contract"] != "" || status.Unavailable["traffic"] != "" {
				t.Fatalf("historical status lost traffic or contract evidence: %+v", status)
			}
		})
	}
}

func TestRoutesStatusCLIExplicitSelectionRespectsActiveProductionGraph(t *testing.T) {
	const weightedCandidate = "22222222-2222-4222-8222-222222222222"
	const graphDeployment = "66666666-6666-4666-8666-666666666666"
	server := routeStatusTestServer(t, routeStatusTestOptions{selectedID: weightedCandidate, graphDeploymentID: graphDeployment})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--deployment", weightedCandidate, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if status.SelectedDeploymentID != weightedCandidate || status.CandidateDeployment != "" ||
		len(status.Routes) == 0 || status.Routes[0].Canary != nil || status.Routes[0].Requests != 900 {
		t.Fatalf("selected traffic borrowed a weighted canary outside the active graph: %+v", status)
	}
}

func TestRoutesStatusCLIFindsLatestIncidentForSelectedDeployment(t *testing.T) {
	const historical = "33333333-3333-4333-8333-333333333333"
	server := routeStatusTestServer(t, routeStatusTestOptions{selectedID: historical, pagedIncidents: true})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--deployment", historical, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if status.LatestIncident == nil || status.LatestIncident.ID != "selected-latest" {
		t.Fatalf("status missed the most recent incident for the selected deployment: %+v", status)
	}
}

func TestRoutesStatusCLIJoinsMatchingCanaryRevision(t *testing.T) {
	for _, tc := range []struct {
		name, protection string
		revision         int64
	}{
		{"matching", "enforced", 1},
		{"changed", "unknown", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := routeStatusTestServer(t, routeStatusTestOptions{canaryReportRevision: tc.revision})
			defer server.Close()
			code, out := runRouteStatusCLI(t, server, "--json")
			var status routestatus.Status
			if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
				t.Fatalf("exit %d, decode error %v: %s", code, err, out)
			}
			index := slices.IndexFunc(status.Routes, func(route routestatus.Route) bool { return route.Path == "/debug" })
			if index < 0 || status.Routes[index].Protection != tc.protection {
				t.Fatalf("expected %s canary protection: %+v", tc.protection, status)
			}
			canary := status.Routes[index].Canary
			if tc.revision == 1 && (canary == nil || canary.Status != "healthy") {
				t.Fatalf("matching gate and report did not join: %+v", status)
			}
			if tc.revision == 2 && (canary != nil || status.Unavailable["canary"] == "") {
				t.Fatalf("mismatched gate and report were joined: %+v", status)
			}
		})
	}
}

func TestRoutesStatusCLIRejectsDifferentMonitorRevision(t *testing.T) {
	server := routeStatusTestServer(t, routeStatusTestOptions{changedMonitorRevision: true})
	defer server.Close()
	code, out := runRouteStatusCLI(t, server, "--json")
	var status routestatus.Status
	if err := json.Unmarshal([]byte(out), &status); code != 0 || err != nil {
		t.Fatalf("exit %d, decode error %v: %s", code, err, out)
	}
	if status.Summary.Rollback != 0 || status.Unavailable["production_report"] == "" ||
		len(status.Routes) == 0 || status.Routes[0].Production != nil || status.Routes[0].Protection != "unknown" {
		t.Fatalf("status combined a budget and report from different revisions: %+v", status)
	}
}
