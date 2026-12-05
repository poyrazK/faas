package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestIncidentRecoveryTracksCapturedFailureSignal(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, status string
		requests, errors      int64
		matches, examined     int
		incomplete            bool
		mcp                   bool
	}{
		{name: "recurs alongside more Postgres errors", requests: 120, errors: 7, verdict: "still_failing", status: "observed_again", matches: 2, examined: 5, mcp: true},
		{name: "different signal", requests: 120, errors: 7, verdict: "still_failing", status: "not_observed_in_sample", examined: 5},
		{name: "missing spans", requests: 120, errors: 7, verdict: "still_failing", status: "incomplete_evidence", examined: 5, incomplete: true},
		{name: "another route in retained sample", requests: 120, errors: 7, verdict: "still_failing", status: "incomplete_evidence", examined: 4, incomplete: true},
		{name: "no 5xx", requests: 120, verdict: "recovered", status: "no_observed_5xx"},
		{name: "no traffic", verdict: "inconclusive", status: "incomplete_evidence", incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const app, beforeID, afterID = "checkout", "old-release", "fixed-release"
			now := time.Now().UTC()
			before := api.DebugRouteRecoveryWindowEnd(now.Add(-25 * time.Minute))
			health := recoveryHealthFixture(now, afterID, 500, 0)
			route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
			bundle := scopedIncidentBundle{SchemaVersion: ScopedIncidentBundleSchema, App: app, AppID: health.AppID, Scope: health.Scope,
				ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID, GeneratedAt: before.Add(time.Minute),
				RequestWindow: &scopedIncidentWindow{Start: before.Add(-api.AppHealthMetricsWindow), End: before},
				Route: &RouteIncident{Selector: route, Verdict: "failing", Coverage: "observed_only",
					Observation: &recoveryObservation{ServingDeploymentIDs: []string{beforeID}, EvaluatedAt: before, MetricsAsOf: before,
						WindowSeconds: int(api.AppHealthMetricsWindow / time.Second), RequestCount: 100, ServerErrors: 12},
					FailurePatterns: &RouteFailurePatterns{SampleCount: 5, ExaminedCount: 5,
						Patterns: []RouteFailurePattern{{Code: "database_timeout", RequestCount: 3}}},
					InvestigationLead: &RouteInvestigationLead{Code: "postgresql_driver_change", SampleCount: 5,
						Signal: &RouteFailurePattern{Code: "postgresql_timeout", RequestCount: 3}},
				}}
			bundle.VerificationBaseline = incidentRecoveryBaseline(bundle)
			data, _ := json.Marshal(bundle)
			after := now.Add(-12 * time.Minute).Format(time.RFC3339Nano)
			var windowEnd atomic.Int64
			var sampleReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: health.AppID, Slug: app, ProjectID: health.ProjectID})
				case "/v1/projects/shop":
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: "shop"},
						Workloads: []api.ProjectWorkloadResponse{{Slug: app}}})
				case "/v1/projects/shop/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, Slug: health.Scope, ProjectID: health.ProjectID})
				case "/v1/apps/checkout/health":
					_ = enc.Encode(health)
				case "/v1/deployments/" + afterID:
					_ = enc.Encode(api.DeploymentResponse{ID: afterID, AppID: health.AppID, Scope: health.Scope, Status: "live", TrafficPercent: 100})
				case "/v1/apps/checkout/debug/requests/route-recovery":
					q := r.URL.Query()
					until, err := time.Parse(time.RFC3339Nano, q.Get("until"))
					if err != nil || q.Get("environment") != health.Scope || q.Get("method") != route.Method || q.Get("path") != route.Path {
						t.Errorf("unexpected verification scope or window: %s", r.URL)
					}
					windowEnd.Store(until.Unix())
					ev := api.DebugRouteRecoveryEvidence{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID,
						EnvironmentID: health.EnvironmentID, Route: route, ServingDeploymentIDs: []string{afterID},
						WindowStart: until.Add(-api.AppHealthMetricsWindow), WindowEnd: until, Coverage: "observed_only",
						RequestCount: tc.requests, ServerErrors: tc.errors}
					if tc.errors > 0 {
						for i := 1; i <= 5; i++ {
							ev.FailureSamples = append(ev.FailureSamples, api.DebugRouteRecoveryExample{RequestID: "sample-" + strconv.Itoa(i),
								DeploymentID: afterID, Status: 503, ReceivedAt: until.Add(-time.Duration(i) * time.Second)})
						}
						ev.Example = &ev.FailureSamples[0]
					}
					_ = enc.Encode(ev)
				default:
					id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/checkout/debug/requests/sample-")
					i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
					if !ok || err != nil || i < 1 || i > 5 {
						t.Errorf("unexpected read %s", r.URL)
						http.NotFound(w, r)
						return
					}
					sampleReads.Add(1)
					at := time.Unix(windowEnd.Load(), 0).UTC().Add(-time.Duration(i) * time.Second)
					ev := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: "sample-" + strconv.Itoa(i),
						DeploymentID: afterID, Method: route.Method, Route: "POST /checkout", Status: 503, Count: 1, ReceivedAt: at.Format(time.RFC3339Nano)}}
					span := api.DebugTelemetrySpan{Status: "ok", DependencyType: "app_dependency", DependencyKind: "postgresql"}
					if tc.matches > 0 {
						span.Status = "error"
						if i == 2 || i == 4 {
							span.ErrorType = "QueryTimeout"
						}
					} else {
						ev.Request.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "handler_error", ErrorClass: "handler_exec"}
					}
					if tc.name != "missing spans" {
						ev.Spans = []api.DebugTelemetrySpan{span, span}
					}
					if tc.name == "another route in retained sample" && i == 1 {
						ev.Request.Route = "POST /billing"
					}
					_ = enc.Encode(ev)
				}
			}))
			defer server.Close()

			var out RecoveryVerification
			if tc.mcp {
				grants := &EnvironmentConsent{RequestReadApps: map[string]string{app: health.AppID}, Named: map[string]EnvironmentGrant{"shop/staging": {
					Project: "shop", ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
					Apps: map[string]string{app: health.AppID},
				}}}
				cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
					AllowedApps: map[string]string{app: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
				result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", verifyRecoveryArgs{
					appArgs: appArgs{App: app, Project: "shop", Environment: health.Scope}, Baseline: *bundle.VerificationBaseline, After: after,
				}, false)
				encoded, _ := json.Marshal(result)
				if err := json.Unmarshal(encoded, &out); err != nil {
					t.Fatal(err)
				}
			} else {
				var err error
				out, err = VerifyIncidentRecovery(t.Context(), api.NewClient(server.URL, testToken), data, after)
				if err != nil {
					t.Fatal(err)
				}
			}
			signal := out.FailureSignal
			if out.Verdict != tc.verdict || signal == nil || signal.Code != "postgresql_timeout" || signal.Status != tc.status ||
				signal.Before.MatchingCount != 3 || signal.Before.SampleCount != 5 || signal.After == nil ||
				signal.After.MatchingCount != tc.matches || signal.After.ExaminedCount != tc.examined || signal.After.Incomplete != tc.incomplete {
				t.Fatalf("unexpected signal comparison: verdict=%s signal=%+v", out.Verdict, signal)
			}
			if tc.errors == 0 {
				if sampleReads.Load() != 0 || signal.After.SampleCount != 0 {
					t.Fatal("requested samples from a window with no observed 5xx")
				}
			} else if sampleReads.Load() != 5 || signal.After.SampleCount != 5 {
				t.Fatalf("unexpected sample selection: %+v, %d reads", signal.After, sampleReads.Load())
			}
			if tc.matches > 0 {
				if signal.Representative == nil || signal.Representative.Arguments["request_id"] != "sample-2" || signal.Representative.Tool != "gregale_get_request_evidence" {
					t.Fatalf("handoff did not point to the same recorded signal: %+v", signal.Representative)
				}
			} else if tc.errors > 0 && (signal.CurrentSignal == nil || signal.CurrentSignal.Code != "guest_handler_error" || signal.CurrentSignal.RequestCount != tc.examined) {
				t.Fatalf("the other recorded signal is missing: %+v", signal.CurrentSignal)
			}
		})
	}
}
