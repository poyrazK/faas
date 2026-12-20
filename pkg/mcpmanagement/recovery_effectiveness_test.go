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

// Carry a compact historical bundle through the public tool boundary. The
// fixture only accepts reads, including for the optional preceding window.
func TestAgentWorkflowEffectiveness(t *testing.T) {
	for _, tc := range []struct {
		mode                   string
		requests, errors       int64
		status, runtime, prior string
		samples                int32
	}{
		{"no failures", 100, 0, "recovered", "no_observed_5xx", "", 0},
		{"no events", 100, 9, "partial_recovery", "inconclusive", "", 0},
		{"oom", 100, 9, "partial_recovery", "observed_again", "", 5},
		{"service", 100, 18, "unchanged", "observed_again", "", 5},
		{"liveness", 100, 26, "regressed", "different_signal", "", 5},
		{"service liveness", 100, 12, "partial_recovery", "observed_again", "", 5},
		{"below threshold", 500, 5, "partial_recovery", "observed_again", "", 5},
		{"shared reads", 100, 7, "partial_recovery", "observed_again", "", 5},
		{"success on lost instance", 100, 8, "partial_recovery", "inconclusive", "", 6},
		{"healthy control", 100, 8, "partial_recovery", "observed_again", "", 6},
		{"mixed", 100, 11, "partial_recovery", "inconclusive", "", 5},
		{"wrong release", 100, 20, "regressed", "inconclusive", "", 5},
		{"wrong method", 100, 18, "unchanged", "inconclusive", "", 5},
		{"one instance", 100, 18, "unchanged", "inconclusive", "", 5},
		{"missing instance", 100, 18, "unchanged", "inconclusive", "", 5},
		{"sparse traffic", 4, 0, "inconclusive", "", "", 0},
		{"serving changed", 100, 8, "inconclusive", "", "", 5},
		{"access revoked", 100, 8, "inconclusive", "", "", 0},
		{"prior recovered", 100, 11, "partial_recovery", "observed_again", "recurred", 5},
		{"prior failing", 100, 18, "unchanged", "observed_again", "persisting", 5},
		{"prior sparse", 100, 18, "unchanged", "observed_again", "inconclusive", 5},
		{"prior wrong scope", 100, 18, "unchanged", "observed_again", "inconclusive", 5},
		{"prior wrong release", 100, 18, "unchanged", "observed_again", "inconclusive", 5},
		{"prior before change", 100, 18, "unchanged", "observed_again", "inconclusive", 5},
		{"prior before handoff", 100, 18, "unchanged", "observed_again", "inconclusive", 5},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, base := newIncidentSignalsFixture(t, true)
			now := time.Now().UTC()
			before := now.Add(-30 * time.Minute).Truncate(time.Minute)
			change := now.Add(-15 * time.Minute)
			if tc.mode == "prior before change" || tc.mode == "sparse traffic" {
				change = now.Add(-8 * time.Minute)
			}
			servingSince := change
			if tc.mode == "prior before handoff" {
				servingSince = now.Add(-8 * time.Minute)
			}
			args := appArgs{App: "alpha", Project: "shop", Environment: "staging"}
			firstMode := "oom"
			if serviceRuntimeFixture(tc.mode) {
				firstMode = tc.mode
			}
			var endUnix atomic.Int64
			var currentReads, sampleReads, healthReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s", r.URL)
					w.WriteHeader(405)
					return
				}
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/alpha":
					app := api.AppResponse{ID: "app-one", Slug: "alpha", ProjectID: "project-one"}
					if serviceRuntimeFixture(tc.mode) {
						app.Manifest.ExecutionMode = api.ExecutionModeService
					}
					_ = enc.Encode(app)
				case "/v1/apps/alpha/health":
					release := "current-release"
					if healthReads.Add(1) > 1 && tc.mode == "serving changed" {
						release = "replacement"
					}
					_ = enc.Encode(recoveryHealthFixture(now, release, 1000, 0))
				case "/v1/deployments/current-release":
					_ = enc.Encode(api.DeploymentResponse{ID: "current-release", AppID: "app-one", Scope: "staging", Status: "live", TrafficPercent: 100, RolloutCompletedAt: &servingSince})
				case "/v1/apps/alpha/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					if err != nil || q.Get("method") != "POST" || q.Get("path") != "/checkout" || q.Get("environment") != "staging" {
						t.Errorf("wrong scope %s", r.URL)
					}
					mode := tc.mode
					if end.Equal(before) {
						mode = firstMode
					} else if currentReads.Add(1) > 1 {
						if !end.Equal(time.Unix(endUnix.Load(), 0).Add(-api.AppHealthMetricsWindow)) || q.Get("include_runtime") != "" {
							t.Error("wrong prior window")
						}
						e, _ := runtimeFixture(end, "no events")
						e.FailureSamples = nil
						e.ServerErrors = 0
						switch tc.mode {
						case "prior failing":
							e.ServerErrors = 12
						case "prior sparse":
							e.RequestCount = 5
						case "prior wrong scope":
							e.EnvironmentID = "replaced"
						case "prior wrong release":
							e.ServingDeploymentIDs = []string{"different"}
						}
						_ = enc.Encode(e)
						return
					}
					if q.Get("include_runtime") != "true" || q.Get("compare_success") != "true" {
						t.Error("missing runtime options")
					}
					endUnix.Store(end.Unix())
					e, _ := runtimeFixture(end, mode)
					if !end.Equal(before) {
						e.RequestCount, e.ServerErrors = tc.requests, tc.errors
						if tc.errors == 0 {
							e.FailureSamples, e.RuntimeEvents = nil, nil
						}
					}
					_ = enc.Encode(e)
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/alpha/debug/requests/runtime-"); ok {
						i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
						if err != nil || i < 1 || i > 6 {
							t.Errorf("invalid request %s", id)
							return
						}
						end := time.Unix(endUnix.Load(), 0).UTC()
						mode := tc.mode
						if end.Equal(before) {
							mode = firstMode
						} else {
							sampleReads.Add(1)
						}
						_, rows := runtimeFixture(end, mode)
						row := rows[i-1]
						if tc.mode == "shared reads" {
							row.Guest = &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "handler_error", ErrorClass: "handler_exec"}
						}
						_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: row})
						return
					}
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			opts := Options{APIBase: server.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}
			c, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
			captured := callTool(t, ctx, c, "gregale_get_scoped_incident_bundle", scopedIncidentArgs{appArgs: args, Compact: true, Route: "POST /checkout", RouteFindingWindow: RouteFindingWindow{WindowEnd: before.Format(time.RFC3339), ServingDeploymentIDs: []string{"current-release"}, EnvironmentID: "env-stage"}}, false)
			baseline := decodeField[recoveryBaseline](t, captured, "verification_baseline")
			if baseline.Route == nil || baseline.Route.Runtime == nil || baseline.Route.Runtime.Matches != 3 || baseline.Route.Runtime.Instances != 3 {
				t.Fatalf("missing runtime baseline %s", captured["verification_baseline"])
			}
			if tc.mode == "access revoked" {
				opts.Environments = &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {Project: "shop", ProjectID: "project-one", Environment: "staging", EnvironmentID: "env-stage", Apps: map[string]string{"alpha": "app-one"}}}}
				c, ctx = connectConfiguredTestServer(t, server, opts, "2026-07-28")
			}
			raw := callTool(t, ctx, c, "gregale_verify_incident_recovery", verifyRecoveryArgs{appArgs: args, Baseline: baseline, After: change.Format(time.RFC3339Nano), CheckRecurrence: tc.prior != ""}, false)
			e := decodeField[RecoveryEffectiveness](t, raw, "effectiveness")
			wantReads := int32(1)
			if tc.mode == "access revoked" {
				wantReads = 0
			}
			if tc.prior != "" && tc.mode != "prior before change" {
				wantReads++
			}
			if e.Status != tc.status || sampleReads.Load() != tc.samples || currentReads.Load() != wantReads || strings.Contains(string(mustJSON(t, raw)), "private-instance") {
				t.Fatalf("want %s, %d samples, %d windows. got %s (%s), %d samples, %d windows", tc.status, tc.samples, wantReads, raw["effectiveness"], raw["reason"], sampleReads.Load(), currentReads.Load())
			}
			if tc.status == "inconclusive" {
				if e.Runtime != nil || e.Measurement != nil || e.Investigate != nil || e.Recurrence != nil || string(raw["verdict"]) != "\"inconclusive\"" {
					t.Fatal("provisional result disclosed")
				}
				return
			}
			want := 100 * float64(tc.errors) / float64(tc.requests)
			if e.Measurement == nil || e.Measurement.Metric != "http_5xx_rate_pct" || e.Measurement.Before != 18 || e.Measurement.After != want || e.Measurement.Delta != want-18 || e.Runtime == nil || e.Runtime.Status != tc.runtime {
				t.Fatalf("wrong comparison %s", raw["effectiveness"])
			}
			if tc.runtime == "observed_again" || tc.runtime == "different_signal" {
				if e.Runtime.After == nil || e.Runtime.After.Instances != 3 || (e.Runtime.Before.Code == e.Runtime.After.Code) != (tc.runtime == "observed_again") {
					t.Fatal("lost instance comparison")
				}
			} else if e.Runtime.After != nil {
				t.Fatal("unsupported runtime claim")
			}
			if (tc.mode == "shared reads") != (e.RepeatedSignal == "guest_handler_error") {
				t.Fatal("incorrect failure signal recurrence")
			}
			if tc.mode == "below threshold" && string(raw["verdict"]) != "\"recovered\"" {
				t.Fatal("changed threshold verdict")
			}
			if tc.status != "recovered" {
				if e.Investigate == nil || e.Investigate.Tool != "gregale_get_request_evidence" || e.Investigate.Arguments["app"] != "alpha" || e.Investigate.Arguments["request_id"] != "runtime-1" {
					t.Fatalf("bad follow-up %+v", e.Investigate)
				}
			} else if e.Investigate != nil {
				t.Fatal("unneeded follow-up")
			}
			if tc.prior == "" {
				if e.Recurrence != nil {
					t.Fatal("unsolicited extra comparison")
				}
			} else if r := e.Recurrence; r == nil || r.Status != tc.prior || (r.Value == nil) != (tc.prior == "inconclusive") || (r.Window == nil) != (tc.prior == "inconclusive") {
				t.Fatalf("wrong previous window %+v", r)
			}
		})
	}
}

func TestRecoveryEffectivenessRuntimeBaseline(t *testing.T) {
	end := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	o := recoveryObservation{EvaluatedAt: end, MetricsAsOf: end, WindowSeconds: 300, ServingDeploymentIDs: []string{"current-release"}, RequestCount: 100, ServerErrors: 18}
	o.setRate()
	r := recoveryRouteBaseline{Selector: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, Observation: o}
	if !r.valid(o) {
		t.Fatal("legacy baseline rejected")
	}
	good := RecoveryRuntimeSample{Code: "workload_oom", SampleCount: 5, Matches: 3, Instances: 2}
	r.Runtime = &good
	if !r.valid(o) {
		t.Fatal("verified runtime sample rejected")
	}
	for _, bad := range []RecoveryRuntimeSample{
		{"untrusted", 5, 3, 2}, {"workload_oom", 3, 3, 2}, {"workload_oom", 5, 2, 2},
		{"liveness_teardown", 5, 4, 1}, {"workload_oom", 5, 6, 3}, {"liveness_teardown", 5, 3, 4},
	} {
		r.Runtime = &bad
		if r.valid(o) {
			t.Fatalf("accepted malformed sample %+v", bad)
		}
	}
	r.Runtime = &good
	o.ServingDeploymentIDs = []string{"current-release", "other"}
	r.Observation = o
	if r.valid(o) {
		t.Fatal("accepted ambiguous deployment")
	}
}

func TestAgentWorkflowEffectivenessLatency(t *testing.T) {
	for _, tc := range []struct {
		name, group              string
		route, warm, cold        int
		status, secondary, prior string
	}{
		{"recovered", "", 120, 100, 450, "recovered", "", ""},
		{"partial", "", 190, 120, 440, "partial_recovery", "", "recurred"},
		{"unchanged", "", 300, 120, 440, "unchanged", "", "persisting"},
		{"slower", "", 380, 120, 430, "regressed", "", "recurred"},
		{"new cold regression", "", 115, 90, 520, "partial_recovery", "new_regression", ""},
		{"cold persists", "", 115, 90, 620, "partial_recovery", "persisting", ""},
		{"missing startup history", "", 115, 90, 620, "recovered", "", ""},
		{"cold recovered", "cold-start", 100, 90, 400, "recovered", "", ""},
		{"cold partial", "cold-start", 115, 90, 550, "partial_recovery", "", "recurred"},
		{"cold regressed", "cold-start", 115, 90, 710, "regressed", "", "persisting"},
		{"warm worsened", "cold-start", 110, 150, 400, "partial_recovery", "new_regression", ""},
		{"route still slow", "cold-start", 190, 90, 400, "partial_recovery", "persisting", ""},
		{"sparse previous group", "cold-start", 110, 90, 620, "partial_recovery", "", "inconclusive"},
		{"warm partial", "warm", 115, 145, 440, "partial_recovery", "", "recurred"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, base := newIncidentSignalsFixture(t, true)
			now := time.Now().UTC()
			incidentEnd := now.Add(-35 * time.Minute).Truncate(time.Minute)
			change := now.Add(-18 * time.Minute)
			route := api.DebugRouteSelector{Method: "GET", Path: "/catalog"}
			cohort := func(count int64, p95 int) api.DebugRouteLatencyCohortWindow {
				return api.DebugRouteLatencyCohortWindow{RequestCount: count, P95MS: &p95}
			}
			window := func(end time.Time, p95 int) api.DebugRouteLatencyWindow {
				return api.DebugRouteLatencyWindow{WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, DeploymentID: "current-release", RequestCount: 10000, P95MS: p95}
			}
			l := &recoveryLatencyBaseline{Selector: route, BaselineBasis: "preceding_window", Before: window(incidentEnd.Add(-api.AppHealthMetricsWindow), 100), Regressed: window(incidentEnd, 300), StartupGroup: tc.group,
				StartupBreakdown: &api.DebugRouteLatencyStartupBreakdown{
					Warm:      api.DebugRouteLatencyCohort{Baseline: cohort(9800, 100), Current: cohort(9800, 110)},
					ColdStart: api.DebugRouteLatencyCohort{Baseline: cohort(200, 400), Current: cohort(200, 450)},
				}}
			before, after := 300, tc.route
			if tc.group == "cold-start" || tc.name == "cold persists" {
				l.StartupBreakdown.ColdStart.Current.P95MS = new(650)
				if tc.group != "" {
					before, after = 650, tc.cold
				}
			}
			if tc.group == "warm" {
				l.StartupBreakdown.Warm.Current.P95MS = new(210)
				before, after = 210, tc.warm
			}
			if tc.name == "missing startup history" {
				l.StartupBreakdown = nil
			}
			baseline := recoveryBaseline{App: "alpha", AppID: "app-one", ProjectID: "project-one", Scope: "staging", EnvironmentID: "env-stage", Latency: l}
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s", r.URL)
					w.WriteHeader(405)
					return
				}
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/deployments/current-release":
					_ = enc.Encode(api.DeploymentResponse{ID: "current-release", AppID: "app-one", Scope: "staging", Status: "live", TrafficPercent: 100, RolloutCompletedAt: &change})
				case "/v1/apps/alpha/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					if err != nil || q.Get("environment") != "staging" || q.Get("signal") != "latency" || q.Get("method") != "GET" || q.Get("path") != "/catalog" || q.Get("startup_group") != tc.group || q.Get("include_runtime") != "" {
						t.Errorf("invalid latency read %s", r.URL)
					}
					current := window(end, tc.route)
					groups := api.DebugRouteLatencyStartupWindow{Warm: cohort(9800, tc.warm), ColdStart: cohort(200, tc.cold)}
					if reads.Add(1) > 1 {
						current.P95MS = 100
						groups.Warm.P95MS, groups.ColdStart.P95MS = new(110), new(420)
						if tc.prior == "persisting" {
							current.P95MS = 265
							groups.ColdStart.P95MS = new(640)
						} else if tc.prior == "inconclusive" {
							groups.Warm.RequestCount = 9990
							groups.ColdStart = api.DebugRouteLatencyCohortWindow{RequestCount: 10}
						} else if tc.group != "" {
							// Distinguish the selected group's recovery from the aggregate.
							current.P95MS = 290
						}
					}
					_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-stage", Scope: "staging", Route: route, ServingDeploymentIDs: []string{"current-release"}, Coverage: "observed_only", RequestCount: current.RequestCount, WindowStart: current.WindowStart, WindowEnd: end, Latency: &current, StartupBreakdown: &groups})
				default:
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer server.Close()
			c, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			raw := callTool(t, ctx, c, "gregale_verify_incident_recovery", verifyRecoveryArgs{appArgs: appArgs{App: "alpha", Project: "shop", Environment: "staging"}, Baseline: baseline, After: change.Format(time.RFC3339Nano), CheckRecurrence: true}, false)
			effect := decodeField[RecoveryEffectiveness](t, raw, "effectiveness")
			m := effect.Measurement
			if effect.Status != tc.status || m == nil || m.Metric != "p95_ms" || m.StartupGroup != tc.group || m.Before != float64(before) || m.After != float64(after) || m.Delta != float64(after-before) {
				t.Fatalf("wrong timing %s (%s)", raw["effectiveness"], raw["reason"])
			}
			if tc.prior == "" {
				if reads.Load() != 1 || effect.Recurrence != nil || string(raw["verdict"]) != "\"recovered\"" {
					t.Fatal("extra read or incorrect primary verdict")
				}
			} else if reads.Load() != 2 || effect.Recurrence == nil || effect.Recurrence.Status != tc.prior || string(raw["verdict"]) != "\"still_failing\"" {
				t.Fatalf("wrong recurrence %s", raw["effectiveness"])
			}
			investigate := tc.group
			if tc.secondary != "" {
				if len(effect.OtherFailures) != 1 || effect.OtherFailures[0].Status != tc.secondary {
					t.Fatalf("incorrect secondary result %+v", effect.OtherFailures)
				}
				investigate = effect.OtherFailures[0].Population
				if investigate == "route" {
					investigate = ""
				}
			} else if len(effect.OtherFailures) > 0 {
				t.Fatal("unsupported secondary regression")
			}
			if tc.status != "recovered" {
				n := effect.Investigate
				if n == nil || n.Tool != "gregale_get_scoped_incident_bundle" || n.Arguments["route"] != "GET /catalog" || n.Arguments["project"] != "shop" || n.Arguments["environment"] != "staging" || n.Arguments["signal"] != "latency" || investigate != "" && n.Arguments["startup_group"] != investigate || investigate == "" && n.Arguments["startup_group"] != nil {
					t.Fatalf("unscoped investigation %+v", n)
				}
			}
		})
	}
}
