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

func TestScopedAutoRouteIncident(t *testing.T) {
	const app, project, release = "checkout", "shop", "serving-release"
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, tc := range []struct {
		name, errors, latency, selected, status, reason string
		healthReads, errorReads, latencyReads           int32
	}{
		{"confirmed errors take priority", "failing", "", "errors", "selected", "highest_observed_5xx", 1, 1, 0},
		{"discovery waits for routing", "split_pending", "", "", "insufficient_evidence", "serving_period_unconfirmed", 1, 1, 0},
		{"temporary health outage is retryable", "health_unavailable", "", "", "insufficient_evidence", "scoped_health_temporarily_unavailable", 1, 0, 0},
		{"error discovery waits after a temporary error", "capacity_at_discovery", "", "", "insufficient_evidence", "route_discovery_temporarily_unavailable", 1, 1, 0},
		{"health access denied is terminal", "health_denied", "", "", "insufficient_evidence", "scoped_health_unavailable", 1, 0, 0},
		{"serving releases change before error discovery", "new_releases_at_discovery", "", "", "insufficient_evidence", "serving_releases_changed", 1, 1, 0},
		{"routing changes before exact capture", "split_at_capture", "", "", "insufficient_evidence", "serving_period_unconfirmed", 1, 1, 0},
		{"exact capture waits after a temporary error", "capacity_at_capture", "", "", "insufficient_evidence", "route_capture_temporarily_unavailable", 1, 1, 0},
		{"exact capture stops on access denial", "denied_at_capture", "", "", "insufficient_evidence", "route_access_denied", 1, 1, 0},
		{"serving releases change before exact capture", "new_releases_at_capture", "", "", "insufficient_evidence", "serving_releases_changed", 1, 1, 0},
		{"environment changes before exact capture", "new_environment_at_capture", "", "", "insufficient_evidence", "route_scope_unconfirmed", 1, 1, 0},
		{"confirmed latency after clear 5xx", "clear", "regressed", "latency", "selected", "largest_p95_increase", 1, 1, 1},
		{"confirmed latency after sparse 5xx", "sparse", "regressed", "latency", "selected", "largest_p95_increase", 1, 1, 1},
		{"latency discovery waits after a temporary error", "clear", "capacity_at_discovery", "", "insufficient_evidence", "route_discovery_temporarily_unavailable", 1, 1, 1},
		{"both clear", "clear", "no_latency_regression", "", "no_confirmed_regression", "no_confirmed_regression", 1, 1, 1},
		{"both conditions lack evidence", "sparse", "latency_samples_insufficient", "", "insufficient_evidence", "route_signals_unconfirmed", 1, 1, 1},
		{"serving release changes before latency discovery", "clear", "changed_release", "", "insufficient_evidence", "serving_releases_changed", 1, 1, 1},
		{"telemetry permission denied", "denied", "", "", "insufficient_evidence", "route_access_denied", 1, 1, 0},
		{"per-app consent missing", "no_consent", "", "", "insufficient_evidence", "route_access_denied", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			health := recoveryHealthFixture(time.Now().UTC(), release, 1000, 0)
			var healthReads, errorsReads, latencyReads, captureReads atomic.Int32
			var errorWindow atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/" + app:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, ProjectID: health.ProjectID, Slug: app})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: app}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + app + "/health":
					healthReads.Add(1)
					switch tc.errors {
					case "health_unavailable":
						api.WriteProblem(w, api.ErrCapacity("health temporarily unavailable").WithHeader("Retry-After", "90"))
						return
					case "health_denied":
						http.Error(w, "health access denied", http.StatusForbidden)
						return
					}
					_ = enc.Encode(health)
				case "/v1/apps/" + app + "/debug/requests/route-discovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					if err != nil || q.Get("environment") != health.Scope {
						t.Errorf("unexpected discovery read %s", r.URL)
					}
					start := end.Add(-api.AppHealthMetricsWindow)
					native := api.DebugRouteDiscovery{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, WindowStart: start, WindowEnd: end, ServingDeploymentIDs: []string{release}, Coverage: "observed_only"}
					switch q.Get("signal") {
					case "":
						errorsReads.Add(1)
						errorWindow.Store(end.Unix())
						switch tc.errors {
						case "capacity_at_discovery":
							api.WriteProblem(w, api.ErrCapacity("error discovery temporarily unavailable").WithHeader("Retry-After", "90"))
							return
						case "denied":
							w.WriteHeader(http.StatusForbidden)
							return
						case "split_pending":
							native.Coverage, native.Reason = "unavailable", "serving_period_unconfirmed"
						case "new_releases_at_discovery":
							native.ServingDeploymentIDs = []string{release, "new-release"}
						case "failing", "split_at_capture", "capacity_at_capture", "denied_at_capture", "new_releases_at_capture", "new_environment_at_capture":
							native.Findings = []api.DebugRouteFinding{{Route: route, RequestCount: 100, ServerErrors: 20, Reason: "http_5xx_threshold_met"}}
						case "sparse":
							native.Findings = []api.DebugRouteFinding{{Route: route, RequestCount: 10, ServerErrors: 5, Reason: "insufficient_traffic"}}
						}
					case "latency":
						latencyReads.Add(1)
						if end.Unix() != errorWindow.Load() {
							t.Errorf("latency changed the closed window: %s", r.URL)
						}
						switch tc.latency {
						case "capacity_at_discovery":
							api.WriteProblem(w, api.ErrCapacity("latency discovery temporarily unavailable").WithHeader("Retry-After", "90"))
							return
						case "regressed", "changed_release":
							serving := release
							if tc.latency == "changed_release" {
								serving = "replacement"
							}
							native.ServingDeploymentIDs = []string{serving}
							native.Latency = &api.DebugRouteLatencyFinding{Route: route, BaselineBasis: "preceding_window",
								Baseline: api.DebugRouteLatencyWindow{WindowStart: start.Add(-api.AppHealthMetricsWindow), WindowEnd: start,
									DeploymentID: serving, RequestCount: 200, P95MS: 100},
								Current: api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: serving, RequestCount: 180, P95MS: 600}}
						default:
							native.Reason = tc.latency
						}
					default:
						t.Errorf("unknown native signal %q", q.Get("signal"))
					}
					_ = enc.Encode(native)
				case "/v1/apps/" + app + "/debug/requests/route-recovery":
					captureReads.Add(1)
					switch tc.errors {
					case "capacity_at_capture":
						api.WriteProblem(w, api.ErrCapacity("exact capture temporarily unavailable").WithHeader("Retry-After", "90"))
						return
					case "denied_at_capture":
						w.WriteHeader(http.StatusForbidden)
						return
					}
					end := time.Unix(errorWindow.Load(), 0).UTC()
					q := r.URL.Query()
					if q.Get("until") != end.Format(time.RFC3339) || q.Get("method") != route.Method || q.Get("path") != route.Path ||
						q.Get("environment") != health.Scope {
						t.Errorf("capture changed the selected route or window: %s", r.URL)
					}
					evidence := api.DebugRouteRecoveryEvidence{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, Route: route, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						ServingDeploymentIDs: []string{release}, Coverage: "observed_only", RequestCount: 100, ServerErrors: 20}
					if tc.errors == "new_releases_at_capture" {
						evidence.ServingDeploymentIDs = []string{release, "new-release"}
					}
					if tc.errors == "new_environment_at_capture" {
						evidence.EnvironmentID = "different-environment"
					}
					if tc.errors == "split_at_capture" || tc.errors == "new_releases_at_capture" {
						evidence.Coverage, evidence.Reason = "unavailable", "serving_period_unconfirmed"
						evidence.RequestCount, evidence.ServerErrors = 0, 0
					}
					_ = enc.Encode(evidence)
				default:
					t.Errorf("unexpected read %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{app: health.AppID},
			}}}
			if tc.errors != "no_consent" {
				grants.RequestReadApps = map[string]string{app: health.AppID}
			}
			client, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
				AllowedApps: map[string]string{app: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			result := callTool(t, ctx, client, "gregale_get_scoped_incident_bundle", scopedIncidentArgs{
				appArgs: appArgs{App: app, Project: project, Environment: health.Scope}, TopRoute: true, Signal: "auto",
			}, false)
			raw, _ := json.Marshal(result)
			var bundle scopedIncidentBundle
			if err := json.Unmarshal(raw, &bundle); err != nil {
				t.Fatal(err)
			}
			selection := bundle.RouteSelection
			if selection == nil || selection.RequestedSignal != "auto" || selection.Signal != tc.selected ||
				selection.Status != tc.status || selection.Reason != tc.reason || len(selection.Checks) != 1+int(tc.latencyReads) ||
				healthReads.Load() != tc.healthReads || errorsReads.Load() != tc.errorReads || latencyReads.Load() != tc.latencyReads ||
				(captureReads.Load() == 1) != (tc.selected == "errors" || strings.HasSuffix(tc.errors, "_at_capture")) ||
				(bundle.VerificationBaseline != nil) != (tc.selected != "") {
				t.Fatalf("unexpected selection or reads: health=%d errors=%d latency=%d capture=%d %s",
					healthReads.Load(), errorsReads.Load(), latencyReads.Load(), captureReads.Load(), raw)
			}
			if tc.selected != "" && (bundle.Route == nil || bundle.Route.Selector != route || bundle.RequestWindow == nil ||
				bundle.RequestWindow.End.Unix() != errorWindow.Load()) {
				t.Fatalf("lost the exact route or window: %s", raw)
			}
			if tc.latency == "latency_samples_insufficient" &&
				(selection.Checks[0].Reason != "route_samples_insufficient" || selection.Checks[1].Reason != tc.latency ||
					!strings.Contains(selection.Summary, selection.Checks[0].Summary) || !strings.Contains(selection.Summary, selection.Checks[1].Summary)) {
				t.Fatalf("incomplete evidence lost a signal outcome: %s", raw)
			}
			switch tc.reason {
			case "scoped_health_temporarily_unavailable", "route_capture_temporarily_unavailable", "route_discovery_temporarily_unavailable":
				check := selection.Checks[len(selection.Checks)-1]
				if check.Reason != tc.reason || selection.WindowEnd == nil || selection.Finding != nil ||
					selection.RetryAt == nil || selection.RetryAt.Sub(bundle.GeneratedAt) <= time.Minute {
					t.Fatalf("capture did not preserve the window and server backoff: %s", raw)
				}
			case "serving_period_unconfirmed", "serving_releases_changed", "route_scope_unconfirmed":
				check := selection.Checks[len(selection.Checks)-1]
				if check.Reason != tc.reason || check.Status != "insufficient_evidence" ||
					selection.Finding != nil || selection.WindowEnd == nil || selection.WindowEnd.Unix() != errorWindow.Load() {
					t.Fatalf("capture did not preserve the failed signal and discovery window: %s", raw)
				}
			}
		})
	}
}
