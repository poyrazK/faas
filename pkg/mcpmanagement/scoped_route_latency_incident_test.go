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

func TestScopedRouteLatencyIncident(t *testing.T) {
	const slug, project, current, base, row, fasterRow = "checkout", "shop", "current-release", "baseline-release", "slow-row", "fast-row"
	const coldRow, wakeID = "cold-row", "wake-1"
	const baselineRow = "before-regression-row"
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, tc := range []struct {
		mode, status, reason string
		currentP95           int
		exact, expectSample  bool
	}{
		{"successful slowdown", "selected", "largest_p95_increase", 1200, false, true},
		{"collapsed sample", "selected", "largest_p95_increase", 1200, false, false},
		{"no retained sample", "selected", "largest_p95_increase", 1200, false, false},
		{"baseline release from another environment", "insufficient_evidence", "route_scope_unconfirmed", 0, false, false},
		{"no regression", "no_latency_regression", "no_latency_regression", 0, false, false},
		{"split traffic", "insufficient_evidence", "split_traffic", 0, false, false},
		{"exact regression", "regressed", "p95_latency_regression", 1200, true, true},
		{"exact at boundary", "within_baseline_range", "no_latency_regression", 216, true, true},
		{"exact sparse", "inconclusive", "latency_samples_insufficient", 0, true, false},
		{"exact telemetry gap", "inconclusive", "route_telemetry_incomplete", 0, true, false},
		{"exact mismatched route", "inconclusive", "route_scope_unconfirmed", 0, true, false},
		{"exact pinned window", "regressed", "p95_latency_regression", 1200, true, true},
		{"exact pinned release mismatch", "inconclusive", "route_scope_unconfirmed", 0, true, false},
		{"paired request with missing timings", "regressed", "p95_latency_regression", 1200, true, true},
		{"paired request with different cold start", "regressed", "p95_latency_regression", 1200, true, true},
		{"same release regression", "regressed", "p95_latency_regression", 1200, true, true},
		{"release diff with partial history", "regressed", "p95_latency_regression", 1200, true, false},
		{"release diff temporarily unavailable", "regressed", "p95_latency_regression", 1200, true, false},
		{"release diff current scope unverified", "regressed", "p95_latency_regression", 1200, true, false},
		{"higher cold-start share", "regressed", "p95_latency_regression", 980, true, false},
		{"inconsistent startup counts", "regressed", "p95_latency_regression", 1200, true, true},
		{"cold-start p95 regression", "regressed", "p95_latency_regression", 980, true, false},
		{"cold-start wake unavailable", "regressed", "p95_latency_regression", 980, true, false},
		{"cold-start invalid wake association", "regressed", "p95_latency_regression", 980, true, false},
		{"cold-start stable", "regressed", "p95_latency_regression", 980, true, false},
		{"focused cold-start regression", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start baseline outside window", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start baseline in wrong group", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start slow request only", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start legacy server", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start zero route p95", "regressed", "startup_p95_latency_regression", 0, true, false},
		{"focused warm regression", "regressed", "startup_p95_latency_regression", 180, true, false},
		{"focused cold-start sparse", "inconclusive", "startup_samples_insufficient", 180, true, false},
		{"focused cold-start at threshold", "within_baseline_range", "no_startup_latency_regression", 180, true, false},
		{"top cold-start regression", "selected", "largest_startup_p95_increase", 180, false, false},
		{"top cold-start stable", "no_latency_regression", "no_latency_regression", 0, false, false},
		{"top cold-start sparse", "insufficient_evidence", "latency_samples_insufficient", 0, false, false},
		{"top cold-start older server", "insufficient_evidence", "route_latency_unavailable", 180, false, false},
		{"top cold-start unconfirmed winner", "insufficient_evidence", "route_scope_unconfirmed", 180, false, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			health := recoveryHealthFixture(time.Now().UTC(), current, 1000, 0)
			health.Status = "healthy"
			var pin RouteFindingWindow
			var group string
			groupDiscovery := strings.HasPrefix(tc.mode, "top cold-start ")
			if strings.HasPrefix(tc.mode, "focused ") || groupDiscovery {
				group = "cold-start"
				if tc.mode == "focused warm regression" {
					group = "warm"
				}
			}
			if (group != "" && tc.exact) || strings.HasPrefix(tc.mode, "exact pinned") {
				release := current
				if tc.mode == "exact pinned release mismatch" {
					release = base
				}
				pin = RouteFindingWindow{WindowEnd: api.DebugRouteRecoveryWindowEnd(time.Now()).Add(-12 * time.Minute).Format(time.RFC3339),
					ServingDeploymentIDs: []string{release}, EnvironmentID: health.EnvironmentID}
			}
			var endSeconds atomic.Int64
			var sampleReads, fasterReads, diffReads atomic.Int32
			var coldReads, timelineReads, baselineReads atomic.Int32
			var legacyReads atomic.Int32
			groupPair := tc.mode == "focused cold-start regression" || tc.mode == "focused warm regression" || tc.mode == "top cold-start regression"
			legacyGroup := tc.mode == "focused cold-start legacy server"
			baselineCandidate := tc.mode == "focused cold-start regression" || tc.mode == "top cold-start regression" ||
				strings.HasPrefix(tc.mode, "focused cold-start baseline ")
			groupSample := groupPair || legacyGroup || baselineCandidate || tc.mode == "focused cold-start slow request only"
			hasPairCandidate := groupPair || tc.mode == "exact regression" || strings.HasPrefix(tc.mode, "paired request")
			fasterLatency := 180
			if groupPair {
				fasterLatency = 1100
				if group == "warm" {
					fasterLatency = 0
				}
			}
			baselineRequests, currentRequests := int64(155), int64(210)
			startupMix := tc.mode == "higher cold-start share" || strings.HasPrefix(tc.mode, "cold-start ")
			if startupMix || group != "" {
				baselineRequests, currentRequests = 10000, 10000
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				switch r.URL.Path {
				case "/v1/apps/" + slug:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, ProjectID: health.ProjectID, Slug: slug})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: slug}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + slug + "/health":
					if r.URL.Query().Get("environment") != health.Scope {
						t.Errorf("wrong app health scope: %s", r.URL)
					}
					_ = enc.Encode(health)
				case "/v1/apps/" + slug + "/debug/requests/route-discovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					if err != nil || q.Get("environment") != health.Scope || q.Get("signal") != "latency" {
						t.Errorf("wrong discovery scope or signal: %s", r.URL)
					}
					if tc.exact && (q.Get("method") != route.Method || q.Get("path") != route.Path) ||
						!tc.exact && (q.Has("method") || q.Has("path")) || pin.WindowEnd != "" && q.Get("until") != pin.WindowEnd {
						t.Errorf("wrong route selector or pinned window: %s", r.URL)
					}
					if legacyGroup && q.Get("startup_group") == group {
						legacyReads.Add(1)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if !legacyGroup && q.Get("startup_group") != group || legacyGroup && q.Has("startup_group") {
						t.Errorf("wrong startup-group discovery query: %s", r.URL)
					}
					endSeconds.Store(end.Unix())
					report := api.DebugRouteDiscovery{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end, ServingDeploymentIDs: []string{current}, Coverage: "observed_only"}
					if !legacyGroup && tc.mode != "top cold-start older server" {
						report.StartupGroup = group
					}
					switch tc.mode {
					case "no regression", "top cold-start stable":
						report.Reason = "no_latency_regression"
					case "split traffic":
						report.Coverage, report.Reason = "unavailable", "split_traffic"
					case "exact sparse", "top cold-start sparse":
						report.Reason = "latency_samples_insufficient"
					case "exact telemetry gap":
						report.Coverage, report.Reason = "unavailable", "telemetry_incomplete"
					default:
						report.Latency = &api.DebugRouteLatencyFinding{Route: route, BaselineBasis: "before_rollout",
							Baseline: api.DebugRouteLatencyWindow{WindowStart: end.Add(-20 * time.Minute), WindowEnd: end.Add(-15 * time.Minute),
								DeploymentID: base, RequestCount: baselineRequests, P95MS: 180},
							Current: api.DebugRouteLatencyWindow{WindowStart: report.WindowStart, WindowEnd: end, DeploymentID: current, RequestCount: currentRequests, P95MS: 1200}}
						if tc.currentP95 > 0 {
							report.Latency.Current.P95MS = tc.currentP95
						}
						if group != "" {
							report.Latency.StartupBreakdown = &api.DebugRouteLatencyStartupBreakdown{
								Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(180)}},
								ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(900)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1400)}},
							}
							startup := report.Latency.StartupBreakdown
							switch tc.mode {
							case "focused cold-start zero route p95":
								report.Latency.Baseline.P95MS, report.Latency.Current.P95MS = 0, 0
								startup.Warm.Baseline.P95MS, startup.Warm.Current.P95MS = new(0), new(0)
							case "focused warm regression":
								startup.Warm.Baseline = api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(100)}
								startup.Warm.Current = api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(145)}
								startup.ColdStart.Baseline = api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(180)}
								startup.ColdStart.Current = api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)}
							case "focused cold-start sparse":
								startup.Warm.Current.RequestCount = 9975
								startup.ColdStart.Current = api.DebugRouteLatencyCohortWindow{RequestCount: 25}
							case "focused cold-start at threshold", "top cold-start unconfirmed winner":
								startup.ColdStart.Current.P95MS = new(1080)
							}
						}
						switch tc.mode {
						case "exact regression", "inconsistent startup counts":
							report.Latency.StartupBreakdown = &api.DebugRouteLatencyStartupBreakdown{
								Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 140, P95MS: new(180)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 110, P95MS: new(200)}},
								ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 15},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 100, P95MS: new(1200)}},
							}
							if tc.mode == "inconsistent startup counts" {
								report.Latency.StartupBreakdown.ColdStart.Baseline.RequestCount++
							}
						}
						if startupMix {
							breakdown := &api.DebugRouteLatencyStartupBreakdown{
								Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(170)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 8800, P95MS: new(175)}},
								ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(1180)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 1200, P95MS: new(1195)}},
							}
							if tc.mode == "cold-start p95 regression" || tc.mode == "cold-start stable" {
								breakdown.Warm.Baseline.RequestCount, breakdown.ColdStart.Baseline.RequestCount = 8800, 1200
							}
							if tc.mode == "cold-start p95 regression" {
								breakdown.ColdStart.Baseline.P95MS = new(850)
							}
							report.Latency.StartupBreakdown = breakdown
							if tc.mode != "cold-start wake unavailable" {
								report.Latency.ColdStartSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
									RequestID: coldRow, DeploymentID: current, Status: 200, ReceivedAt: end.Add(-3 * time.Second)}, LatencyMS: 1700}
							}
						}
						if tc.mode == "same release regression" {
							report.Latency.BaselineBasis = "preceding_window"
							report.Latency.Baseline.DeploymentID = current
							report.Latency.Baseline.WindowEnd = report.WindowStart
							report.Latency.Baseline.WindowStart = report.WindowStart.Add(-api.AppHealthMetricsWindow)
						}
						if tc.mode == "exact mismatched route" {
							report.Latency.Route.Path = "/quote"
						}
						if groupSample || (tc.mode != "no retained sample" && !startupMix && group == "" && !strings.HasPrefix(tc.mode, "release diff ")) {
							report.Latency.Sample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
								RequestID: row, DeploymentID: current, Status: 200, ReceivedAt: end.Add(-time.Second)}, LatencyMS: 1450}
						}
						if hasPairCandidate {
							report.Latency.FasterSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
								RequestID: fasterRow, DeploymentID: current, Status: 200, ReceivedAt: end.Add(-2 * time.Second)}, LatencyMS: fasterLatency}
						}
						if baselineCandidate {
							at := report.Latency.Baseline.WindowEnd.Add(-time.Minute)
							if tc.mode == "focused cold-start baseline outside window" {
								at = report.WindowStart.Add(time.Minute)
							}
							report.Latency.BaselineSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
								RequestID: baselineRow, DeploymentID: base, Status: 200, ReceivedAt: at}, LatencyMS: 905}
						}
					}
					_ = enc.Encode(report)
				case "/v1/apps/" + slug + "/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					start := end.Add(-api.AppHealthMetricsWindow)
					if err != nil || group == "" || q.Get("environment") != health.Scope || q.Get("signal") != "latency" ||
						q.Get("method") != route.Method || q.Get("path") != route.Path {
						t.Errorf("wrong recovery scope or route: %s", r.URL)
					}
					warm := api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(180)}
					cold := api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1300)}
					if tc.currentP95 == 0 {
						warm.P95MS = new(0)
					}
					if group == "warm" {
						warm = api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(110)}
						cold = api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)}
					}
					_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, Route: route, WindowStart: start, WindowEnd: end, Coverage: "observed_only", RequestCount: 10000,
						ServingDeploymentIDs: []string{current},
						Latency:              &api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: current, RequestCount: 10000, P95MS: tc.currentP95},
						StartupBreakdown:     &api.DebugRouteLatencyStartupWindow{Warm: warm, ColdStart: cold}})
				case "/v1/deployments/" + current:
					scope := health.Scope
					if tc.mode == "release diff current scope unverified" {
						scope = "production"
					}
					_ = enc.Encode(api.DeploymentResponse{ID: current, AppID: health.AppID, Scope: scope, Status: "live", TrafficPercent: 100})
				case "/v1/deployments/" + base:
					scope := health.Scope
					if tc.mode == "baseline release from another environment" {
						scope = "production"
					}
					_ = enc.Encode(api.DeploymentResponse{ID: base, AppID: health.AppID, Scope: scope})
				case "/v1/deployments/" + current + "/diff":
					diffReads.Add(1)
					if r.URL.Query().Get("against") != base {
						t.Errorf("release diff used a different baseline: %s", r.URL)
					}
					if tc.mode == "release diff temporarily unavailable" {
						http.Error(w, "private upstream error", http.StatusServiceUnavailable)
						return
					}
					diff := releaseDiffFixture(slug, current, base)
					if tc.mode == "release diff with partial history" {
						diff.Config.Known = false
						diff.Dependencies.Changed = append(diff.Dependencies.Changed, api.ReleaseDiffPackage{Name: "third package", From: "1", To: "2"})
					}
					_ = enc.Encode(diff)
				case "/v1/apps/" + slug + "/debug/requests/" + row + "/evidence":
					sampleReads.Add(1)
					count := 1
					if tc.mode == "collapsed sample" {
						count = 2
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: row, DeploymentID: current,
						Method: route.Method, Route: route.Method + " " + route.Path, Count: count, Status: 200, LatencyMS: 1450,
						ReceivedAt: time.Unix(endSeconds.Load()-1, 0).UTC().Format(time.RFC3339),
						ColdBoot:   group != "warm" && !legacyGroup, WakeID: "wake-one",
						Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 850}},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{
							{Phase: "wake", Status: "observed", DurationMS: 320}}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql",
							DependencyName: "private-database-group", DurationNanos: uint64(700 * time.Millisecond), Status: "ok"}}})
				case "/v1/apps/" + slug + "/debug/requests/" + fasterRow + "/evidence":
					fasterReads.Add(1)
					fast := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: fasterRow, DeploymentID: current,
						Method: route.Method, Route: route.Method + " " + route.Path, Count: 1, Status: 200, LatencyMS: fasterLatency,
						ReceivedAt: time.Unix(endSeconds.Load()-2, 0).UTC().Format(time.RFC3339),
						ColdBoot:   group != "warm" && tc.mode != "paired request with different cold start", WakeID: "wake-fast",
						Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 110}},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 30}}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql",
							DependencyName: "private-database-group", DurationNanos: uint64(70 * time.Millisecond), Status: "ok"}}}
					if tc.mode == "paired request with missing timings" || group == "warm" {
						fast.Request.Guest = nil
						fast.Spans[0].DependencyName = "different-private-database-group"
					}
					_ = enc.Encode(fast)
				case "/v1/apps/" + slug + "/debug/requests/" + coldRow + "/evidence":
					coldReads.Add(1)
					id := wakeID
					if tc.mode == "cold-start invalid wake association" {
						id = "invalid/association"
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: coldRow, DeploymentID: current,
						Method: route.Method, Route: route.Method + " " + route.Path, Count: 1, Status: 200, LatencyMS: 1700,
						ReceivedAt: time.Unix(endSeconds.Load()-3, 0).UTC().Format(time.RFC3339), ColdBoot: true, WakeID: id},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 600}}}})
				case "/v1/apps/" + slug + "/debug/requests/" + baselineRow + "/evidence":
					baselineReads.Add(1)
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: baselineRow, DeploymentID: base,
						Method: route.Method, Route: route.Method + " " + route.Path, Count: 1, Status: 200, LatencyMS: 905,
						ReceivedAt: time.Unix(endSeconds.Load(), 0).Add(-16 * time.Minute).UTC().Format(time.RFC3339),
						ColdBoot:   tc.mode != "focused cold-start baseline in wrong group", WakeID: "wake-before",
						Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 120}},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 100}}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql",
							DependencyName: "private-database-group", DurationNanos: uint64(90 * time.Millisecond), Status: "ok"}}})
				case "/v1/apps/" + slug + "/wakes/" + wakeID + "/timeline":
					timelineReads.Add(1)
					if r.URL.Query().Get("limit") != "50" || r.URL.Query().Has("since") {
						t.Errorf("wake timeline used a different limit or inferred a time bound: %s", r.URL)
					}
					_ = enc.Encode(wakeTimelineFixture(health.AppID, api.MCPWakeTimelineDefault, false))
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			consent := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{slug: health.AppID},
			}}, RequestReadApps: map[string]string{slug: health.AppID}}
			cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: consent,
				AllowedApps: map[string]string{slug: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			args := scopedIncidentArgs{appArgs: appArgs{App: slug, Project: project, Environment: health.Scope},
				TopRoute: !tc.exact, Signal: "latency", StartupGroup: group}
			if tc.exact {
				args.Route = route.Method + " " + route.Path
				args.RouteFindingWindow = pin
			}
			result := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", args, false)
			data, _ := json.Marshal(result)
			var out scopedIncidentBundle
			if err := json.Unmarshal(data, &out); err != nil || strings.Contains(string(data), "private-") {
				t.Fatalf("wrong scoped latency result: %v %s", err, data)
			}
			if tc.exact {
				if out.RouteSelection != nil || out.Route == nil || out.Route.Selector != route ||
					out.Route.Verdict != tc.status || out.Route.Reason != tc.reason {
					t.Fatalf("wrong result for explicit latency route: %s", data)
				}
			} else if out.RouteSelection == nil || out.RouteSelection.Signal != "latency" ||
				out.RouteSelection.Status != tc.status || out.RouteSelection.Reason != tc.reason {
				t.Fatalf("wrong top route selection: %s", data)
			}
			if groupDiscovery {
				if out.RouteSelection.StartupGroup != group {
					t.Fatalf("discovery lost the startup group: %s", data)
				}
				if tc.status != "selected" {
					if out.Route != nil || out.VerificationBaseline != nil {
						t.Fatalf("unconfirmed startup discovery produced a capture: %s", data)
					}
					switch tc.mode {
					case "top cold-start stable":
						if out.Status != "ok" || !strings.Contains(out.RouteSelection.Summary, "enough cold-start traffic") {
							t.Fatalf("stable group discovery did not explain the result: %s", data)
						}
					case "top cold-start sparse":
						if out.Status != "partial" || !strings.Contains(out.RouteSelection.Summary, "100 observed cold-start requests") {
							t.Fatalf("sparse group discovery did not explain the result: %s", data)
						}
					}
					return
				}
			}
			if group != "" {
				latency := out.Route.Latency
				routeVerdict, routeRecovery := "within_baseline_range", "recovered"
				if tc.currentP95 == 0 {
					routeVerdict, routeRecovery = "inconclusive", "inconclusive"
				}
				if latency == nil || latency.StartupGroup != group || latency.RouteVerdict != routeVerdict || latency.Current.P95MS != tc.currentP95 {
					t.Fatalf("focused capture lost its group or route-wide context: %s", data)
				}
				if legacyGroup {
					if legacyReads.Load() != 1 || sampleReads.Load() != 1 || latency.Sample != nil || latency.Comparison != nil ||
						out.Recovery != nil || latency.SampleStatus != "unavailable" {
						t.Fatalf("legacy fallback exposed a request from the wrong group: %s", data)
					}
				} else if groupSample {
					if latency.SampleStatus != "available" || latency.Sample == nil || out.Recovery == nil ||
						out.Recovery.Arguments["request_id"] != row || sampleReads.Load() != 1 || latency.Comparison == nil {
						t.Fatalf("verified group slow request was not available: %s", data)
					}
					pair := latency.Comparison
					if groupPair {
						if pair.Faster == nil || pair.Faster.RetainedLatencyMS != fasterLatency || pair.Faster.Inspect == nil ||
							pair.Faster.Inspect.Arguments["request_id"] != fasterRow || fasterReads.Load() != 1 {
							t.Fatalf("faster request did not use the group threshold: %s", data)
						}
					} else if pair.Faster != nil || pair.Reason != "no_matching_faster_request" || fasterReads.Load() != 0 {
						t.Fatalf("slow request lost its missing comparison reason: %s", data)
					}
					if group == "cold-start" {
						wake := latency.StartupBreakdown.Wake
						if wake == nil || wake.Request == nil || wake.Request.Arguments["request_id"] != row ||
							wake.Timeline == nil || wake.Timeline.Arguments["wake_id"] != "wake-one" {
							t.Fatalf("cold-start wake did not lead to the selected sample: %s", data)
						}
					}
				} else {
					want := "no_retained_sample"
					if tc.mode == "focused cold-start sparse" {
						want = "insufficient_traffic"
					}
					if latency.SampleStatus != want || latency.Sample != nil || out.Recovery != nil {
						t.Fatalf("group capture did not explain why a slow request was unavailable: %s", data)
					}
				}
				if tc.status != "regressed" && !groupDiscovery {
					if out.VerificationBaseline != nil || latency.BaselineComparison != nil {
						t.Fatalf("unconfirmed startup regression produced a verification baseline: %s", data)
					}
					return
				}
				baseline := latency.BaselineComparison
				if baseline == nil || baseline.BaselineDeploymentID != base || baseline.RegressedDeploymentID != current {
					t.Fatalf("group regression did not preserve the before and during release IDs: %s", data)
				}
				switch tc.mode {
				case "focused cold-start regression", "top cold-start regression":
					sample := baseline.Baseline
					if baseline.Status != "available" || sample == nil || sample.RetainedLatencyMS != 905 ||
						sample.Inspect == nil || sample.Inspect.Arguments["request_id"] != baselineRow ||
						sample.StartupMS == nil || *sample.StartupMS != 100 || sample.GuestMS == nil || *sample.GuestMS != 120 ||
						baseline.Dependency == nil || baseline.Dependency.Label != "PostgreSQL" ||
						baseline.Dependency.BaselineMS != 90 || baseline.Dependency.RegressedMS != 700 || baselineReads.Load() != 1 {
						t.Fatalf("baseline comparison did not preserve timing and inspect evidence: %s", data)
					}
				default:
					wantReason, wantReads := "no_baseline_request", int32(0)
					switch {
					case latency.Sample == nil:
						wantReason = "current_request_unavailable"
					case baselineCandidate:
						wantReason = "baseline_request_unverified"
						if tc.mode == "focused cold-start baseline in wrong group" {
							wantReads = 1
						}
					}
					if baseline.Status != "unavailable" || baseline.Reason != wantReason || baseline.Baseline != nil || baselineReads.Load() != wantReads {
						t.Fatalf("unavailable baseline was not handled as %s: %s", wantReason, data)
					}
				}
				b := out.VerificationBaseline
				if b == nil || b.Latency == nil || b.Latency.StartupGroup != group || b.Latency.StartupBreakdown == nil {
					t.Fatalf("focused startup regression did not save a verification baseline: %s", data)
				}
				after := latency.Current.WindowEnd.Add(time.Minute)
				if groupDiscovery {
					after = latency.Current.WindowEnd
				}
				result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", verifyRecoveryArgs{
					appArgs: args.appArgs, Baseline: *b, After: after.Format(time.RFC3339),
				}, false)
				verificationData, _ := json.Marshal(result)
				var verified RecoveryVerification
				verdict := "still_failing"
				if group == "warm" {
					verdict = "recovered"
				}
				if groupDiscovery {
					verdict, routeRecovery = "inconclusive", "inconclusive"
				}
				if err := json.Unmarshal(verificationData, &verified); err != nil || verified.StartupGroup != group ||
					verified.Verdict != verdict || verified.Latency == nil || verified.Latency.RouteVerdict != routeRecovery {
					t.Fatalf("verification did not inherit the captured group: %v %s", err, verificationData)
				}
				if groupDiscovery && verified.Reason != "post_change_window_pending" {
					t.Fatalf("discovered group verification did not wait for its post-change window: %s", verificationData)
				}
				return
			}
			if tc.currentP95 == 0 {
				if (tc.exact && out.Route.Latency != nil) || (!tc.exact && out.Route != nil) ||
					out.VerificationBaseline != nil || sampleReads.Load() != 0 || diffReads.Load() != 0 {
					t.Fatalf("unverified latency produced a comparison or sample: %s", data)
				}
				if tc.mode == "exact sparse" && !strings.Contains(out.Route.Summary, "100 observed requests") {
					t.Fatalf("sparse result omitted its evidence requirement: %s", data)
				}
				return
			}
			if out.Route == nil || out.Route.Selector != route || out.Route.Latency == nil {
				t.Fatalf("selected latency comparison is missing: %s", data)
			}
			if tc.status == "within_baseline_range" {
				if out.VerificationBaseline != nil {
					t.Fatalf("a route within its baseline range was eligible for recovery verification: %s", data)
				}
			} else if b := out.VerificationBaseline; b == nil || b.Latency == nil || b.Latency.Selector != route ||
				b.Latency.Before.P95MS != 180 || b.Latency.Regressed.P95MS != tc.currentP95 || b.Observation != nil {
				t.Fatalf("missing verification baseline for the latency regression: %s", data)
			}
			latency := out.Route.Latency
			startup := latency.StartupBreakdown
			if timelineReads.Load() != 0 {
				t.Fatalf("bundle fetched wake events before the inspect action: %s", data)
			}
			switch tc.mode {
			case "exact regression":
				if startup == nil || startup.MinimumRequests != 100 || startup.Warm.Status != "comparable" ||
					startup.ColdStart.Status != "insufficient_traffic" || startup.ColdStart.Baseline.RequestCount != 15 ||
					startup.ColdStart.Baseline.P95MS != nil || startup.ColdStart.Current.P95MS == nil || *startup.ColdStart.Current.P95MS != 1200 {
					t.Fatalf("sparse startup cohort lost its counts or known window: %s", data)
				}
				if wake := startup.Wake; wake == nil || wake.Status != "available" || wake.StartupMS == nil || *wake.StartupMS != 320 ||
					wake.Timeline == nil || wake.Timeline.Arguments["wake_id"] != "wake-one" || coldReads.Load() != 0 || sampleReads.Load() != 1 {
					t.Fatalf("bundle did not reuse the verified cold slow request: %s", data)
				}
			case "higher cold-start share", "cold-start p95 regression", "cold-start wake unavailable", "cold-start invalid wake association", "cold-start stable":
				wantBaselineShare := float64(3)
				if tc.mode == "cold-start p95 regression" || tc.mode == "cold-start stable" {
					wantBaselineShare = 12
				}
				if startup == nil || startup.Warm.Status != "comparable" || startup.ColdStart.Status != "comparable" ||
					startup.BaselineColdStartSharePct != wantBaselineShare || startup.CurrentColdStartSharePct != 12 ||
					startup.Warm.Current.P95MS == nil || *startup.Warm.Current.P95MS != 175 || startup.ColdStart.Current.RequestCount != 1200 {
					t.Fatalf("missing comparable startup cohorts or cold-start share: %s", data)
				}
				wake := startup.Wake
				switch tc.mode {
				case "cold-start stable":
					if wake != nil || coldReads.Load() != 0 {
						t.Fatalf("stable cold-start evidence triggered a wake read: %s", data)
					}
				case "cold-start wake unavailable", "cold-start invalid wake association":
					if wake == nil || wake.Status != "unavailable" || wake.Timeline != nil || strings.Contains(string(data), "invalid/association") {
						t.Fatalf("missing or unsafe wake was not handled: %s", data)
					}
				default:
					if wake == nil || wake.Status != "available" || wake.StartupMS == nil || *wake.StartupMS != 600 ||
						wake.TimelineAvailability != "not_checked" || wake.Timeline == nil || wake.Timeline.Tool != "gregale_get_wake_timeline" ||
						wake.Timeline.Arguments["app"] != slug || wake.Timeline.Arguments["wake_id"] != wakeID || coldReads.Load() != 1 {
						t.Fatalf("missing scoped wake action and timing: %s", data)
					}
					read := callTool(t, ctx, cs, wake.Timeline.Tool, wake.Timeline.Arguments, false)
					if string(read["wake_id"]) != `"`+wakeID+`"` || timelineReads.Load() != 1 {
						t.Fatalf("wake action did not open the recorded wake: %v", read)
					}
				}
			default:
				if startup != nil {
					t.Fatalf("unverified startup data appeared in the bundle: %s", data)
				}
			}
			diff := latency.ReleaseDiff
			switch tc.mode {
			case "exact at boundary", "same release regression":
				if diff != nil || diffReads.Load() != 0 {
					t.Fatalf("unexpected release diff outside a rollout regression: %s", data)
				}
			case "release diff current scope unverified":
				if diff == nil || diff.Status != "unavailable" || diff.Compare != nil || diffReads.Load() != 0 {
					t.Fatalf("release diff exposed an unverified pair: %s", data)
				}
			default:
				if diff == nil || diff.Compare == nil || diff.Compare.Tool != releaseDiffTool || diffReads.Load() == 0 ||
					diff.Compare.Arguments["app"] != slug || diff.Compare.Arguments["deployment_id"] != current || diff.Compare.Arguments["against"] != base {
					t.Fatalf("missing action for the verified release pair: %s", data)
				}
				switch tc.mode {
				case "release diff temporarily unavailable":
					if diff.Status != "unavailable" || diff.Details != nil {
						t.Fatalf("missing summary was not marked unavailable: %s", data)
					}
				case "release diff with partial history":
					if diff.Status != "partial" || diff.ConfigKnown || !diff.PackagesKnown || !strings.Contains(diff.Summary, "configuration history unavailable") ||
						diff.Details == nil || !diff.Details.DetailsTruncated || len(diff.Details.Config.Variables) != 0 || len(diff.Details.Dependencies.Changed) != 2 {
						t.Fatalf("partial history was not identified or bounded: %s", data)
					}
				default:
					if diff.Status != "available" || diff.Details == nil || len(diff.Details.Runtime) != 2 ||
						len(diff.Details.Dependencies.Changed) != 2 || len(diff.Details.Config.Variables) != 1 {
						t.Fatalf("missing recorded release changes: %s", data)
					}
					if tc.mode == "exact regression" {
						full := callTool(t, ctx, cs, diff.Compare.Tool, diff.Compare.Arguments, false)
						if string(full["deployment_id"]) != `"`+current+`"` || string(full["against"]) != `"`+base+`"` {
							t.Fatalf("release diff action did not open the measured pair: %v", full)
						}
					}
				}
			}
			if latency.Current.P95MS != tc.currentP95 || latency.Baseline.P95MS != 180 || latency.Current.RequestCount != currentRequests ||
				latency.Baseline.RequestCount != baselineRequests || (latency.Sample != nil) != tc.expectSample || (out.Recovery != nil) != tc.expectSample {
				t.Fatalf("wrong latency comparison or sample: %s", data)
			}
			if tc.expectSample {
				sample := latency.Sample
				if latency.SampleStatus != "available" || sample.HTTPStatus != 200 || sample.StartupMS == nil || *sample.StartupMS != 320 ||
					sample.GuestMS == nil || *sample.GuestMS != 850 || sample.Dependency != "PostgreSQL" || sample.DependencyMS != 700 ||
					sample.Inspect == nil || sample.Inspect.Arguments["request_id"] != row {
					t.Fatalf("missing sample timing or inspect action: %s", data)
				}
				exact := callTool(t, ctx, cs, sample.Inspect.Tool, sample.Inspect.Arguments, false)
				var request requestView
				if err := json.Unmarshal(exact["request"], &request); err != nil || request.ID != row {
					t.Fatalf("slow request handoff did not resolve: %v %s", err, exact["request"])
				}
				pair := latency.Comparison
				if pair == nil || (fasterReads.Load() == 1) != hasPairCandidate {
					t.Fatalf("unexpected faster-request reads or comparison: %s", data)
				}
				switch tc.mode {
				case "exact regression":
					if pair.Status != "available" || pair.StartupMode != "cold" || pair.Faster == nil || pair.Faster.RetainedLatencyMS != 180 ||
						pair.Faster.StartupMS == nil || *pair.Faster.StartupMS != 30 || pair.Faster.GuestMS == nil || *pair.Faster.GuestMS != 110 ||
						pair.Dependency == nil || pair.Dependency.Label != "PostgreSQL" || pair.Dependency.SlowMS != 700 || pair.Dependency.FasterMS != 70 ||
						pair.Faster.Inspect == nil || pair.Faster.Inspect.Arguments["request_id"] != fasterRow || len(pair.IncompleteTimings) != 0 {
						t.Fatalf("incorrect paired request timing or inspect action: %s", data)
					}
					exact := callTool(t, ctx, cs, pair.Faster.Inspect.Tool, pair.Faster.Inspect.Arguments, false)
					if err := json.Unmarshal(exact["request"], &request); err != nil || request.ID != fasterRow {
						t.Fatalf("faster request handoff did not resolve: %v %s", err, exact["request"])
					}
				case "paired request with missing timings":
					if pair.Status != "partial" || pair.Faster == nil || pair.Dependency != nil ||
						strings.Join(pair.IncompleteTimings, ",") != "guest_execution,dependency" {
						t.Fatalf("missing or unrelated timing was treated as comparable: %s", data)
					}
				case "paired request with different cold start":
					if pair.Status != "unavailable" || pair.Reason != "faster_request_unverified" || pair.Faster != nil {
						t.Fatalf("comparison accepted a different cold-start status: %s", data)
					}
				default:
					if pair.Status != "unavailable" || pair.Reason != "no_matching_faster_request" || pair.Faster != nil {
						t.Fatalf("missing faster request was not reported: %s", data)
					}
				}
			} else if latency.SampleStatus != "unavailable" {
				t.Fatalf("missing or collapsed sample was not marked unavailable: %s", data)
			}
		})
	}
}
