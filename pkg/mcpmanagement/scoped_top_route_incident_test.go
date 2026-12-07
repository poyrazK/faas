package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestScopedTopRouteIncident(t *testing.T) {
	const slug, project, release, rowID = "checkout", "shop", "serving-release", "failed-row"
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, tc := range []struct {
		name, selectionStatus, reason string
		capture, verified             bool
	}{
		{name: "healthy app with failing routes", selectionStatus: "selected", reason: "highest_observed_5xx", capture: true, verified: true},
		{name: "release changed after discovery", selectionStatus: "selected", reason: "highest_observed_5xx", capture: true},
		{name: "no failing routes", selectionStatus: "no_failing_routes", reason: "no_failing_routes"},
		{name: "sparse traffic", selectionStatus: "insufficient_evidence", reason: "route_samples_insufficient"},
		{name: "telemetry gap", selectionStatus: "insufficient_evidence", reason: "route_telemetry_incomplete"},
		{name: "consent missing", selectionStatus: "insufficient_evidence", reason: "route_access_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			health := recoveryHealthFixture(time.Now().UTC(), release, 1000, 0)
			health.Status = "healthy"
			var discoveryEnd atomic.Int64
			var healthReads, discoveryReads, captureReads, requestReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				query := r.URL.Query()
				switch r.URL.Path {
				case "/v1/apps/" + slug:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, ProjectID: health.ProjectID, Slug: slug})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: slug}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + slug + "/health":
					healthReads.Add(1)
					if query.Get("environment") != health.Scope {
						t.Errorf("health ran out of scope: %s", r.URL)
					}
					_ = enc.Encode(health)
				case "/v1/apps/" + slug + "/debug/requests/route-discovery":
					discoveryReads.Add(1)
					end, err := time.Parse(time.RFC3339, query.Get("until"))
					if err != nil || query.Get("environment") != health.Scope {
						t.Errorf("invalid route discovery query: %s", r.URL)
					}
					discoveryEnd.Store(end.Unix())
					report := api.DebugRouteDiscovery{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						ServingDeploymentIDs: []string{release}, Coverage: "observed_only"}
					switch tc.name {
					case "healthy app with failing routes", "release changed after discovery":
						report.Findings = []api.DebugRouteFinding{
							{Route: route, RequestCount: 100, ServerErrors: 12, Reason: "http_5xx_threshold_met"},
							{Route: api.DebugRouteSelector{Method: "GET", Path: "/receipt"}, RequestCount: 60, ServerErrors: 6, Reason: "http_5xx_threshold_met"},
						}
					case "sparse traffic":
						report.Findings = []api.DebugRouteFinding{{Route: route, RequestCount: 25, ServerErrors: 15, Reason: "insufficient_traffic"}}
					case "telemetry gap":
						report.Coverage, report.Reason = "unavailable", "telemetry_incomplete"
					}
					_ = enc.Encode(report)
				case "/v1/apps/" + slug + "/debug/requests/route-recovery":
					captureReads.Add(1)
					end := time.Unix(discoveryEnd.Load(), 0).UTC()
					if query.Get("until") != end.Format(time.RFC3339) || query.Get("environment") != health.Scope ||
						query.Get("method") != route.Method || query.Get("path") != route.Path {
						t.Errorf("capture changed the discovery target: %s", r.URL)
					}
					example := api.DebugRouteRecoveryExample{RequestID: rowID, DeploymentID: release, Status: 503, ReceivedAt: end.Add(-time.Second)}
					evidence := api.DebugRouteRecoveryEvidence{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, Route: route, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						ServingDeploymentIDs: []string{release}, Coverage: "observed_only", RequestCount: 100, ServerErrors: 12,
						Example: &example, FailureSamples: []api.DebugRouteRecoveryExample{example}}
					if !tc.verified {
						evidence.ServingDeploymentIDs = []string{"changed-release"}
					}
					_ = enc.Encode(evidence)
				case "/v1/deployments/" + release:
					_ = enc.Encode(api.DeploymentResponse{ID: release, AppID: health.AppID, Scope: health.Scope, Status: "live"})
				case "/v1/apps/" + slug + "/debug/requests/" + rowID + "/evidence":
					requestReads.Add(1)
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: rowID, DeploymentID: release,
						Method: route.Method, Route: route.Method + " " + route.Path, Count: 1, Status: 503,
						ReceivedAt: time.Unix(discoveryEnd.Load()-1, 0).UTC().Format(time.RFC3339)}})
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{slug: health.AppID},
			}}}
			if tc.name != "consent missing" {
				grants.RequestReadApps = map[string]string{slug: health.AppID}
			}
			cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
				AllowedApps: map[string]string{slug: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			result := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", scopedIncidentArgs{
				appArgs: appArgs{App: slug, Project: project, Environment: health.Scope}, TopRoute: true,
			}, false)
			data, _ := json.Marshal(result)
			var bundle scopedIncidentBundle
			if err := json.Unmarshal(data, &bundle); err != nil || bundle.RouteSelection == nil ||
				bundle.RouteSelection.Status != tc.selectionStatus || bundle.RouteSelection.Reason != tc.reason {
				t.Fatalf("incorrect route selection: %v %s", err, data)
			}
			if (bundle.Route != nil) != tc.capture || (captureReads.Load() == 1) != tc.capture ||
				(requestReads.Load() == 1) != tc.verified || (bundle.VerificationBaseline != nil) != tc.verified {
				t.Fatalf("incorrect capture, evidence, or baseline: captures=%d reads=%d %s", captureReads.Load(), requestReads.Load(), data)
			}
			if tc.name == "consent missing" && (healthReads.Load() != 0 || discoveryReads.Load() != 0) {
				t.Fatal("discovery ran without consent")
			}
			if !tc.capture {
				return
			}
			finding := bundle.RouteSelection.Finding
			if finding == nil || finding.Route != route || finding.ServerErrors != 12 ||
				bundle.Route.FindingWindow == nil || bundle.Route.FindingWindow.EnvironmentID != health.EnvironmentID {
				t.Fatalf("the selected discovery finding was lost: %s", data)
			}
			if tc.verified {
				lead := bundle.Route.InvestigationLead
				if lead == nil || lead.Inspect == nil || lead.Inspect.Arguments["request_id"] != rowID ||
					!bundle.VerificationBaseline.Observation.MetricsAsOf.Equal(time.Unix(discoveryEnd.Load(), 0)) {
					t.Fatalf("no inspect action or original baseline: %s", data)
				}
				conflict := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", scopedIncidentArgs{
					appArgs:  appArgs{App: slug, Project: project, Environment: health.Scope},
					TopRoute: true, Route: route.Method + " " + route.Path,
				}, true)
				if string(conflict["code"]) != `"invalid_argument"` || captureReads.Load() != 1 {
					t.Fatalf("combined route selectors reached capture: %v", conflict)
				}
			} else if bundle.Route.Reason != "route_finding_scope_changed" || bundle.Route.Refresh == nil {
				t.Fatalf("capture did not report the changed releases: %s", data)
			}
		})
	}
}
