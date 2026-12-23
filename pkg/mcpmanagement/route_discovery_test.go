package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestHealthRouteDiscovery(t *testing.T) {
	for _, tc := range []struct {
		mode, status, reason, captureStatus string
		findings                            int
	}{
		{mode: "healthy app with failing route", status: "failing_routes", findings: 2, captureStatus: "select_diagnose"},
		{mode: "diagnose selected", status: "failing_routes", findings: 2, captureStatus: "available"},
		{mode: "diagnose deferred", status: "failing_routes", findings: 2, captureStatus: "find_tool"},
		{mode: "sparse", status: "insufficient_evidence", reason: "route_samples_insufficient", findings: 1},
		{mode: "coverage gap", status: "insufficient_evidence", reason: "route_telemetry_incomplete"},
		{mode: "other environment", status: "insufficient_evidence", reason: "route_scope_unconfirmed"},
		{mode: "another serving set", status: "insufficient_evidence", reason: "serving_releases_changed"},
		{mode: "permission denied", status: "insufficient_evidence", reason: "route_access_denied"},
		{mode: "quiet", status: "insufficient_evidence", reason: "no_observed_routes"},
		{mode: "none failing", status: "no_failing_routes"},
		{mode: "unsafe route label", status: "insufficient_evidence", reason: "route_attribution_incomplete"},
		{mode: "opt out"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			const slug, project, release = "checkout", "shop", "serving-release"
			health := recoveryHealthFixture(time.Now().UTC(), release, 10000, 12)
			var routeReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/" + slug:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, Slug: slug, ProjectID: health.ProjectID})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: slug}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + slug + "/health":
					_ = enc.Encode(health)
				case "/v1/apps/" + slug + "/debug/requests/route-discovery":
					routeReads.Add(1)
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339Nano, q.Get("until"))
					if r.Method != http.MethodGet || q.Get("environment") != "staging" || err != nil || !end.Equal(end.Truncate(time.Minute)) {
						t.Errorf("wrong discovery read: %s %s", r.Method, r.URL)
					}
					failing := api.DebugRouteFinding{Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"},
						RequestCount: 100, ServerErrors: 12, Reason: "http_5xx_threshold_met"}
					sparse := api.DebugRouteFinding{Route: api.DebugRouteSelector{Method: "GET", Path: "/receipt"},
						RequestCount: 14, ServerErrors: 2, Reason: "insufficient_traffic"}
					n := api.DebugRouteDiscovery{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: []string{release}, Coverage: "observed_only"}
					switch tc.mode {
					case "healthy app with failing route", "diagnose selected", "diagnose deferred":
						n.Findings = []api.DebugRouteFinding{failing, sparse}
					case "sparse":
						n.Findings = []api.DebugRouteFinding{sparse}
					case "coverage gap":
						n.Coverage, n.Reason = "unavailable", "telemetry_incomplete"
					case "other environment":
						n.EnvironmentID, n.Findings = "replacement-env", []api.DebugRouteFinding{failing}
					case "another serving set":
						n.ServingDeploymentIDs, n.Findings = []string{"retired-release"}, []api.DebugRouteFinding{failing}
					case "unsafe route label":
						failing.Route.Path = "/fp_live_fixture-secret"
						n.Findings = []api.DebugRouteFinding{failing}
					case "quiet":
						n.Reason = "no_observed_routes"
					}
					_ = enc.Encode(n)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{slug: health.AppID},
			}}}
			if tc.mode != "permission denied" {
				grants.RequestReadApps = map[string]string{slug: health.AppID}
			}
			opts := Options{APIBase: server.URL, Token: testToken, Environments: grants,
				AllowedApps: map[string]string{slug: health.AppID}, Toolsets: []string{ToolsetCore}}
			if strings.HasPrefix(tc.mode, "diagnose") {
				opts.Toolsets = append(opts.Toolsets, ToolsetDiagnose)
			}
			if tc.mode == "diagnose deferred" {
				// Leave room for all core tools but defer the diagnostic catalog.
				opts.MaxListedTools = 64
			}
			cs, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
			enabled := tc.mode != "opt out"
			out := callTool(t, ctx, cs, "gregale_get_health", healthArgs{appArgs: appArgs{App: slug, Project: project, Environment: health.Scope}, Routes: enabled}, false)
			if !enabled {
				if _, ok := out["routes"]; ok || routeReads.Load() != 0 {
					t.Fatalf("opt-out contacted the debugger: %v", out)
				}
				return
			}
			var routes DebugRouteFindings
			if err := json.Unmarshal(out["routes"], &routes); err != nil || string(out["status"]) != `"healthy"` ||
				routes.Status != tc.status || routes.Reason != tc.reason || routes.CaptureStatus != tc.captureStatus || len(routes.Findings) != tc.findings {
				t.Fatalf("wrong health and route findings: %v %s %s", err, out["status"], out["routes"])
			}
			if (tc.mode == "permission denied") != (routeReads.Load() == 0) {
				t.Fatalf("unexpected number of native route reads: %d", routeReads.Load())
			}
			if tc.mode == "another serving set" && routes.WindowEnd == nil {
				t.Fatalf("missing the window of the changed serving set: %s", out["routes"])
			}
			if strings.Contains(string(out["routes"]), "fixture-secret") {
				t.Fatalf("route result leaked a credential-like label: %s", out["routes"])
			}
			if tc.mode == "diagnose deferred" {
				ref := docsPageArgs{Page: toolDocsPrefix + "gregale_get_scoped_incident_bundle"}
				callTool(t, ctx, cs, "gregale_get_docs_page", ref, true)
				callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: "gregale_get_scoped_incident_bundle"}, false)
				callTool(t, ctx, cs, "gregale_get_docs_page", ref, false)
				again := callTool(t, ctx, cs, "gregale_get_health", healthArgs{appArgs: appArgs{App: slug, Project: project, Environment: health.Scope}, Routes: true}, false)
				if got := decodeField[DebugRouteFindings](t, again, "routes").CaptureStatus; got != "available" {
					t.Fatalf("capture status after discovery = %s", got)
				}
			}
			for _, row := range routes.Findings {
				if row.Status == "failing" {
					if row.Capture == nil {
						t.Fatalf("missing capture action: %s", out["routes"])
					}
					releases, _ := row.Capture.Arguments["serving_deployment_ids"].([]any)
					if row.ServerErrors != 12 || row.RequestCount != 100 ||
						row.Capture.Tool != "gregale_get_scoped_incident_bundle" || row.Capture.Arguments["route"] != "POST /checkout" ||
						row.Capture.Arguments["project"] != project || row.Capture.Arguments["environment"] != health.Scope ||
						row.Capture.Arguments["finding_environment_id"] != health.EnvironmentID ||
						routes.WindowEnd == nil || row.Capture.Arguments["window_end"] != routes.WindowEnd.Format(time.RFC3339) ||
						len(releases) != 1 || releases[0] != release ||
						row.Capture.Arguments["app"] != slug {
						t.Fatalf("missing exact route capture arguments: %s", out["routes"])
					}
				} else if row.Status != "insufficient_evidence" || row.Capture != nil {
					t.Fatalf("insufficient route observation was graded or given a capture action: %s", out["routes"])
				}
			}
		})
	}
}
