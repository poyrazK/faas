package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugBundleRouteLatency(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, latency string
		p95                    int
		exact, pair            bool
		diff, group            string
		recoverySamples        bool
	}{
		{"top route", "regressed", "180 ms → 1200 ms (+1020 ms)", 1200, false, false, "", "", false},
		{"automatic signal fallback", "regressed", "180 ms → 1200 ms (+1020 ms)", 1200, false, false, "", "", false},
		{"exact regressed route", "regressed", "180 ms → 1200 ms (+1020 ms)", 1200, true, true, "available", "", false},
		{"exact improved route", "within baseline range", "180 ms → 150 ms (-30 ms)", 150, true, false, "", "", false},
		{"release diff unavailable", "regressed", "180 ms → 1200 ms (+1020 ms)", 1200, true, false, "unavailable", "", false},
		{"cold-start regression with steady route", "cold-start regressed", "180 ms → 180 ms (within baseline range)", 180, true, false, "", "cold-start", false},
		{"discover a cold-start regression", "cold-start regressed", "180 ms → 180 ms (within baseline range)", 180, false, false, "available", "cold-start", false},
		{"capture and verify cold-start recovery", "cold-start regressed", "180 ms → 180 ms (within baseline range)", 180, true, false, "", "cold-start", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			automatic := tc.name == "automatic signal fallback"
			const app, release, previous, row, fast = "checkout", "serving-release", "previous-release", "slow-row", "fast-row"
			const cold, wakeID = "cold-row", "wake-1"
			const before, postChange = "baseline-row", "post-change-row"
			expectStartup := tc.pair || tc.diff == "unavailable"
			groupPair := tc.group != "" && !tc.exact
			slowLatency, fastLatency := 1400, 160
			if tc.group != "" {
				slowLatency, fastLatency = 1600, 1100
			}
			dir := t.TempDir()
			t.Chdir(dir)
			selector := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
			health := api.AppHealthResponse{AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-stage", Scope: "staging",
				Status: "healthy", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 120,
				ServingDeploymentIDs: []string{release}}
			var discoveryEnd, recoveryEnd atomic.Int64
			var errorsEnd atomic.Int64
			var wrongPostChangeGroup atomic.Bool
			var timelineReads atomic.Int32
			captureEnd := api.DebugRouteRecoveryWindowEnd(time.Now()).Add(-12 * time.Minute)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/" + app:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, ProjectID: health.ProjectID, Slug: app})
				case "/v1/apps/" + app + "/routes":
					_ = enc.Encode(api.AppRoutesResponse{AppID: health.AppID, Slug: app, ProjectID: health.ProjectID,
						EnvironmentID: health.EnvironmentID, Scope: health.Scope})
				case "/v1/apps/" + app + "/health":
					_ = enc.Encode(health)
				case "/v1/apps/" + app + "/debug/requests/route-discovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					if automatic && q.Get("signal") == "" {
						if err != nil || q.Get("environment") != "staging" {
							t.Errorf("bad scoped 5xx discovery: %s", r.URL)
						}
						errorsEnd.Store(end.Unix())
						_ = enc.Encode(api.DebugRouteDiscovery{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
							Scope: health.Scope, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
							ServingDeploymentIDs: []string{release}, Coverage: "observed_only"})
						return
					}
					if err != nil || q.Get("environment") != "staging" || q.Get("signal") != "latency" {
						t.Errorf("bad scoped latency discovery: %s", r.URL)
					}
					if automatic && end.Unix() != errorsEnd.Load() {
						t.Errorf("automatic selection changed the evidence window: %s", r.URL)
					}
					if tc.exact && (q.Get("method") != selector.Method || q.Get("path") != selector.Path) ||
						!tc.exact && (q.Has("method") || q.Has("path")) {
						t.Errorf("wrong route selector: %s", r.URL)
					}
					discoveryEnd.Store(end.Unix())
					start := end.Add(-api.AppHealthMetricsWindow)
					report := api.DebugRouteDiscovery{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, WindowStart: start, WindowEnd: end, ServingDeploymentIDs: []string{release}, Coverage: "observed_only",
						Latency: &api.DebugRouteLatencyFinding{Route: selector, BaselineBasis: "preceding_window",
							Baseline: api.DebugRouteLatencyWindow{WindowStart: start.Add(-api.AppHealthMetricsWindow), WindowEnd: start, DeploymentID: release, RequestCount: 150, P95MS: 180},
							Current:  api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: release, RequestCount: 220, P95MS: tc.p95},
							Sample: &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{RequestID: row, DeploymentID: release,
								Status: 200, ReceivedAt: end.Add(-time.Second)}, LatencyMS: slowLatency}}}
					if tc.diff != "" {
						report.Latency.BaselineBasis = "before_rollout"
						report.Latency.Baseline.DeploymentID = previous
						report.Latency.Baseline.WindowStart = end.Add(-20 * time.Minute)
						report.Latency.Baseline.WindowEnd = end.Add(-15 * time.Minute)
					}
					if tc.pair || groupPair {
						report.Latency.FasterSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: fast, DeploymentID: release, Status: 200, ReceivedAt: end.Add(-2 * time.Second)}, LatencyMS: fastLatency}
					}
					if groupPair || tc.recoverySamples {
						report.Latency.BaselineSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: before, DeploymentID: report.Latency.Baseline.DeploymentID, Status: 200, ReceivedAt: report.Latency.Baseline.WindowEnd.Add(-time.Second)}, LatencyMS: 905}
					}
					if tc.pair {
						report.Latency.ColdStartSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: cold, DeploymentID: release, Status: 200, ReceivedAt: end.Add(-3 * time.Second)}, LatencyMS: 1150}
					}
					if expectStartup {
						report.Latency.StartupBreakdown = &api.DebugRouteLatencyStartupBreakdown{
							Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 150, P95MS: new(180)},
								Current: api.DebugRouteLatencyCohortWindow{RequestCount: 120, P95MS: new(190)}},
							ColdStart: api.DebugRouteLatencyCohort{Current: api.DebugRouteLatencyCohortWindow{RequestCount: 100, P95MS: new(1200)}},
						}
					}
					if tc.group != "" {
						if tc.exact && !end.Equal(captureEnd) {
							t.Errorf("expected the original capture window: %s", r.URL)
						}
						if q.Get("startup_group") != tc.group {
							t.Errorf("expected native evidence in the selected startup group: %s", r.URL)
						}
						report.StartupGroup = tc.group
						report.Latency.Baseline.RequestCount, report.Latency.Current.RequestCount = 10000, 10000
						report.Latency.StartupBreakdown = &api.DebugRouteLatencyStartupBreakdown{
							Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)},
								Current: api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(180)}},
							ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(900)},
								Current: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1450)}},
						}
					}
					_ = enc.Encode(report)
				case "/v1/apps/" + app + "/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					start := end.Add(-api.AppHealthMetricsWindow)
					if err != nil || tc.group == "" || !start.After(captureEnd) || q.Get("environment") != health.Scope ||
						q.Get("signal") != "latency" || q.Get("method") != selector.Method || q.Get("path") != selector.Path ||
						q.Get("startup_group") != tc.group {
						t.Errorf("wrong startup recovery check: %s", r.URL)
					}
					recoveryEnd.Store(end.Unix())
					report := api.DebugRouteRecoveryEvidence{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, Route: selector, WindowStart: start, WindowEnd: end, Coverage: "observed_only", RequestCount: 10000,
						ServingDeploymentIDs: []string{release}, StartupGroup: tc.group,
						Latency: &api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: release, RequestCount: 10000, P95MS: 180},
						StartupBreakdown: &api.DebugRouteLatencyStartupWindow{
							Warm:      api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(180)},
							ColdStart: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1300)},
						}}
					if tc.recoverySamples {
						report.StartupBreakdown.ColdStart.P95MS = new(950)
						report.StartupComparisonSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: postChange, DeploymentID: release, Status: 200, ReceivedAt: end.Add(-time.Second)}, LatencyMS: 945}
					}
					_ = enc.Encode(report)
				case "/v1/deployments/" + release:
					_ = enc.Encode(api.DeploymentResponse{ID: release, AppID: health.AppID, Scope: health.Scope, Status: "live", TrafficPercent: 100})
				case "/v1/deployments/" + previous:
					_ = enc.Encode(api.DeploymentResponse{ID: previous, AppID: health.AppID, Scope: health.Scope})
				case "/v1/deployments/" + release + "/diff":
					if r.URL.Query().Get("against") != previous || tc.diff == "" {
						t.Errorf("release diff did not use the measured pair: %s", r.URL)
					}
					if tc.diff == "unavailable" {
						http.Error(w, "private upstream message", http.StatusServiceUnavailable)
						return
					}
					_ = enc.Encode(api.ReleaseDiff{App: app, To: api.ReleaseDiffSide{DeploymentID: release},
						From:         &api.ReleaseDiffSide{DeploymentID: previous},
						Config:       api.ReleaseDiffConfig{Known: true, Variables: []api.ReleaseDiffKey{{Key: "DB_POOL_SIZE", Change: "changed"}}},
						Dependencies: api.ReleaseDiffDependencies{Known: true, Changed: []api.ReleaseDiffPackage{{Name: "pg", From: "8.10", To: "8.11"}}},
						Runtime:      []api.ReleaseDiffField{{Field: "runtime_base", From: "node22", To: "node24"}}})
				case "/v1/apps/" + app + "/debug/requests/" + row + "/evidence":
					evidence := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: row, DeploymentID: release,
						Method: selector.Method, Route: "POST /checkout", Count: 1, Status: 200, LatencyMS: slowLatency,
						ReceivedAt: time.Unix(discoveryEnd.Load()-1, 0).UTC().Format(time.RFC3339),
						Guest:      &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 1250}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql", DependencyName: "customer-db",
							DurationNanos: uint64(980 * time.Millisecond), Status: "ok"}}}
					if tc.group != "" {
						evidence.Request.ColdBoot, evidence.Request.WakeID = true, wakeID
						evidence.Correlation.Stages = []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 820}}
					}
					_ = enc.Encode(evidence)
				case "/v1/apps/" + app + "/debug/requests/" + fast + "/evidence":
					evidence := api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: fast, DeploymentID: release,
						Method: selector.Method, Route: "POST /checkout", Count: 1, Status: 200, LatencyMS: fastLatency,
						ReceivedAt: time.Unix(discoveryEnd.Load()-2, 0).UTC().Format(time.RFC3339),
						Guest:      &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 120}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql", DependencyName: "customer-db",
							DurationNanos: uint64(70 * time.Millisecond), Status: "ok"}}}
					if groupPair {
						evidence.Request.ColdBoot, evidence.Request.WakeID = true, "wake-fast"
						evidence.Request.Guest = nil
						evidence.Correlation.Stages = []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 110}}
					}
					_ = enc.Encode(evidence)
				case "/v1/apps/" + app + "/debug/requests/" + cold + "/evidence":
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: cold, DeploymentID: release,
						Method: selector.Method, Route: "POST /checkout", Count: 1, Status: 200, LatencyMS: 1150,
						ReceivedAt: time.Unix(discoveryEnd.Load()-3, 0).UTC().Format(time.RFC3339), ColdBoot: true, WakeID: wakeID},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 820}}}})
				case "/v1/apps/" + app + "/debug/requests/" + before + "/evidence":
					baselineRelease, baselineOffset := previous, -15*time.Minute
					if tc.recoverySamples {
						baselineRelease, baselineOffset = release, -api.AppHealthMetricsWindow
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: before, DeploymentID: baselineRelease,
						Method: selector.Method, Route: "POST /checkout", Count: 1, Status: 200, LatencyMS: 905,
						ReceivedAt: time.Unix(discoveryEnd.Load(), 0).Add(baselineOffset - time.Second).UTC().Format(time.RFC3339),
						ColdBoot:   true, WakeID: "wake-baseline", Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 650}},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 420}}},
						Spans: []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql", DependencyName: "customer-db",
							DurationNanos: uint64(260 * time.Millisecond), Status: "ok"}}})
				case "/v1/apps/" + app + "/debug/requests/" + postChange + "/evidence":
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: postChange, DeploymentID: release,
						Method: selector.Method, Route: "POST /checkout", Count: 1, Status: 200, LatencyMS: 945,
						ReceivedAt: time.Unix(recoveryEnd.Load()-1, 0).UTC().Format(time.RFC3339),
						ColdBoot:   !wrongPostChangeGroup.Load(), WakeID: "wake-recovered",
						Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 900}},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{{Phase: "wake", Status: "observed", DurationMS: 340}}},
						Spans: []api.DebugTelemetrySpan{
							{DependencyType: "app_dependency", DependencyKind: "postgresql", DependencyName: "customer-db", DurationNanos: uint64(750 * time.Millisecond), Status: "ok"},
							{DependencyType: "app_dependency", DependencyKind: "postgresql", DependencyName: "other-db", DurationNanos: uint64(850 * time.Millisecond), Status: "ok"},
						}})
				case "/v1/apps/" + app + "/wakes/" + wakeID + "/timeline":
					timelineReads.Add(1)
					_ = enc.Encode(api.WakeTimelineResponse{AppID: health.AppID, WakeID: wakeID, Limit: 50})
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			old := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = old })
			path := filepath.Join(dir, "slowdown.json")
			signal := "latency"
			if automatic {
				signal = "auto"
			}
			args := []string{"debug", "bundle", app, "--environment", "staging", "--signal", signal, "--output", path}
			if tc.exact {
				args = append(args, "--route", selector.Method+" "+selector.Path)
			} else {
				args = append(args, "--top-route")
			}
			if tc.group != "" {
				args = append(args, "--startup-group", tc.group)
				if tc.exact {
					args = append(args, "--window-end", captureEnd.Format(time.RFC3339), "--serving-releases", release)
				}
			}
			if code := Run(args); code != 0 {
				t.Fatalf("latency bundle exited %d: %s", code, &out)
			}
			wants := []string{"POST /checkout — " + tc.verdict, tc.latency, "debug requests inspect -- checkout slow-row"}
			if tc.group != "" {
				wants = append(wants, "Route-wide p95", "900 ms (300 requests)", "1450 ms (200 requests)",
					"cold-start request evidence", "gregale app wake-timeline checkout wake-1")
				if !tc.exact {
					wants = append(wants, "largest observed cold-start p95 increase")
				}
			} else {
				wants = append(wants, "150 requests", "220 requests")
			}
			if groupPair {
				wants = append(wants, "Request timings (same release, cold)", "1600 ms", "1100 ms", "110 ms",
					"Guest execution", "1250 ms", "unavailable", "Incomplete timing evidence  guest execution",
					"Inspect faster request", "debug requests inspect -- checkout fast-row", "Request timings before and during the regression",
					"Before (HTTP 200)", "Regressed (HTTP 200)", "previous-release", "serving-release", "420 ms", "820 ms", "650 ms",
					"260.00 ms", "Inspect baseline request", "debug requests inspect -- checkout baseline-row", "Inspect regressed request")
			} else if tc.pair {
				wants = append(wants, "Request timings (same release, warm)", "Total latency", "Faster (HTTP 200)", "160 ms", "Guest execution",
					"1250 ms", "120 ms", "PostgreSQL longest call", "980.00 ms", "70.00 ms", "Inspect faster request", "debug requests inspect -- checkout fast-row")
				wants = append(wants, "Recorded startup  820 ms", "gregale app wake-timeline checkout wake-1")
			} else if tc.group != "" {
				wants = append(wants, "HTTP 200 · 1600 ms", "Guest execution  1250 ms", "No faster retained 2xx was available")
				if !tc.recoverySamples {
					wants = append(wants, "No individual cold-start request near the baseline p95 was available in the baseline window")
				}
			} else {
				wants = append(wants, "HTTP 200 · 1400 ms", "Guest execution  1250 ms", "No faster retained 2xx was available")
			}
			if expectStartup {
				wants = append(wants, "Warm p95", "180 ms (150 requests)", "190 ms (120 requests)", "Cold-start p95",
					"insufficient traffic (0 requests)", "1200 ms (100 requests)", "Cold-start share", "0.0%", "45.5%")
			}
			if tc.diff != "" {
				wants = append(wants, "What changed?", "gregale release diff serving-release --against previous-release --app checkout")
			}
			switch tc.diff {
			case "available":
				wants = append(wants, "Variable DB_POOL_SIZE changed", "Package pg 8.10 → 8.11", "Setting runtime base  node22 → node24")
			case "unavailable":
				wants = append(wants, "Release changes could not be read for the observed deployment pair", "A verified wake association was unavailable")
			}
			for _, want := range wants {
				if !strings.Contains(out.String(), want) {
					t.Fatalf("missing %q in latency summary: %s", want, &out)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var bundle struct {
				Route     *mcpmanagement.RouteIncident     `json:"route"`
				Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
				Baseline  json.RawMessage                  `json:"verification_baseline"`
			}
			if err := json.Unmarshal(data, &bundle); err != nil || bundle.Route == nil || bundle.Route.Latency == nil ||
				bundle.Route.Latency.Current.WindowEnd.Unix() != discoveryEnd.Load() ||
				(len(bundle.Baseline) != 0) != (tc.verdict == "regressed" || tc.group != "") ||
				len(bundle.Baseline) != 0 && !strings.Contains(string(bundle.Baseline), `"latency"`) {
				t.Fatalf("saved latency bundle had incorrect scope or baseline: %v %s", err, data)
			}
			if automatic {
				out.Reset()
				incidentDir := filepath.Join(dir, "incident")
				exit := Run([]string{"--json", "debug", "bundle", app, "--environment", "staging", "--top-route", "--signal", "auto", "--wait", "30s", "--incident-dir", incidentDir})
				var receipt struct {
					Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
					Path      string                           `json:"path"`
				}
				if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || exit != 0 || strings.Contains(out.String(), "wait_timed_out") ||
					receipt.Selection == nil || receipt.Selection.Signal != "latency" || receipt.Selection.RequestedSignal != "auto" ||
					len(receipt.Selection.Checks) != 2 || receipt.Selection.Checks[0].Reason != "no_failing_routes" ||
					receipt.Selection.Reason != "largest_p95_increase" || bundle.Selection == nil ||
					bundle.Selection.Signal != receipt.Selection.Signal || receipt.Path != filepath.Join(incidentDir, debugIncidentBundleName) {
					t.Fatalf("automatic capture lost its selection or directory: exit=%d err=%v %s", exit, err, &out)
				}
				review, err := readDebugBundleReview(receipt.Path)
				if err != nil {
					t.Fatal(err)
				}
				checks := 0
				for _, evidence := range review.Evidence {
					if evidence.Section == "route_errors" || evidence.Section == "route_latency" {
						checks++
						if evidence.hasGap() {
							t.Fatalf("the completed signal check was reported as a gap: %+v", evidence)
						}
					}
				}
				if checks != 2 {
					t.Fatalf("offline review lost the automatic signal checks: %+v", review.Evidence)
				}
			}
			if c := bundle.Route.Latency.Comparison; c == nil || (c.Faster != nil) != (tc.pair || groupPair) || strings.Contains(string(data), "customer-db") {
				t.Fatalf("saved latency bundle had incorrect paired request evidence: %s", data)
			}
			if diff := bundle.Route.Latency.ReleaseDiff; (diff != nil) != (tc.diff != "") ||
				diff != nil && (diff.Status != tc.diff || diff.Compare == nil) {
				t.Fatalf("saved latency bundle had incorrect release evidence: %s", data)
			}
			wantColdStatus := "insufficient_traffic"
			if tc.group != "" {
				wantColdStatus = "comparable"
			}
			if startup := bundle.Route.Latency.StartupBreakdown; (startup != nil) != (expectStartup || tc.group != "") ||
				startup != nil && (startup.Warm.Status != "comparable" || startup.ColdStart.Status != wantColdStatus) {
				t.Fatalf("saved latency bundle had incorrect startup evidence: %s", data)
			}
			if tc.group != "" {
				if bundle.Route.Latency.StartupGroup != tc.group || !strings.Contains(string(bundle.Baseline), `"startup_group": "cold-start"`) {
					t.Fatalf("saved latency bundle lost its startup target: %s", data)
				}
				comparison := bundle.Route.Latency.BaselineComparison
				wantBaseline := groupPair || tc.recoverySamples
				baselineRelease := bundle.Route.Latency.Baseline.DeploymentID
				if comparison == nil || (comparison.Baseline != nil) != wantBaseline ||
					wantBaseline && (comparison.BaselineDeploymentID != baselineRelease || comparison.RegressedDeploymentID != release ||
						comparison.Baseline.Inspect == nil || comparison.Baseline.Inspect.Arguments["request_id"] != before) {
					t.Fatalf("saved latency bundle lost its baseline comparison: %s", data)
				}
				out.Reset()
				after := captureEnd.Add(time.Minute)
				expectedExit, expectedVerdict, expectedRoute := 1, "still_failing", "recovered"
				if tc.recoverySamples {
					expectedExit, expectedVerdict = 0, "recovered"
				}
				if !tc.exact {
					after = bundle.Route.Latency.Current.WindowEnd
					expectedExit, expectedVerdict, expectedRoute = 2, "inconclusive", "inconclusive"
				}
				verifyArgs := []string{"debug", "verify", "--from", path, "--after", after.Format(time.RFC3339)}
				exit := Run(append([]string{"--json"}, verifyArgs...))
				var verification mcpmanagement.RecoveryVerification
				if err := json.Unmarshal(out.Bytes(), &verification); err != nil || exit != expectedExit ||
					verification.StartupGroup != tc.group || verification.Verdict != expectedVerdict ||
					verification.Latency == nil || verification.Latency.RouteVerdict != expectedRoute {
					t.Fatalf("verification did not inherit the captured group: exit=%d, error=%v, output=%s", exit, err, &out)
				}
				requests := verification.Latency.RequestComparison
				if !tc.exact {
					if requests != nil {
						t.Fatalf("pending verification showed post-change timings: %+v", requests)
					}
				} else if requests == nil || requests.StartupGroup != tc.group {
					t.Fatalf("verification lost the selected group's request comparison: %s", &out)
				} else if tc.recoverySamples {
					for _, phase := range []struct {
						evidence mcpmanagement.RecoveryLatencyRequestEvidence
						id       string
						startup  int64
					}{
						{requests.Before, before, 420},
						{requests.Regressed, row, 820},
						{requests.Current, postChange, 340},
					} {
						sample := phase.evidence.Sample
						if phase.evidence.Status != "available" || sample == nil || sample.StartupMS == nil ||
							*sample.StartupMS != phase.startup || sample.Inspect == nil || sample.Inspect.Arguments["request_id"] != phase.id {
							t.Fatalf("missing verified request %s: %s", phase.id, &out)
						}
					}
					changes := requests.Changes
					if changes == nil || changes.P95 == nil || changes.P95.RegressedMS != 1450 || changes.P95.CurrentMS != 950 ||
						changes.P95.DeltaMS != -500 || changes.TargetP95MS != 1080 || changes.Startup == nil || changes.Startup.DeltaMS != -480 ||
						changes.TotalLatency == nil || changes.TotalLatency.DeltaMS != -655 || changes.GuestExecution == nil ||
						changes.GuestExecution.DeltaMS != -350 || changes.Dependency == nil || changes.Dependency.DeltaMS != -230 ||
						len(changes.UnavailableTimings) != 0 || changes.Highlight == nil || changes.Highlight.Metric != "startup" ||
						changes.Highlight.Window != "regressed" || changes.Highlight.Inspect == nil || changes.Highlight.Inspect.Arguments["request_id"] != row {
						t.Fatalf("wrong measured timing changes or inspect action: %s", &out)
					}
					if verification.Latency.Sample != nil || strings.Contains(out.String(), "customer-db") || strings.Contains(out.String(), "other-db") {
						t.Fatalf("recovered sample appeared as a failure action or exposed a dependency name: %s", &out)
					}
					out.Reset()
					if exit := Run(verifyArgs); exit != 0 {
						t.Fatalf("human-readable group verification exited %d: %s", exit, &out)
					}
					for _, want := range []string{"cold-start p95 changed from 1450 to 950 ms (-500 ms, recovery target ≤ 1080 ms).", "Sampled startup  820 → 340 ms (-480 ms)",
						"Inspect regressed request  gregale debug requests inspect -- checkout slow-row",
						"Retained request timings (cold-start)", "Before regression", "Regressed", "Post-change",
						"945 ms", "340 ms", "420 ms", "820 ms", "Guest execution", "260.00 ms", "Slowest retained dependency",
						"debug requests inspect -- checkout baseline-row", "debug requests inspect -- checkout post-change-row"} {
						if !strings.Contains(out.String(), want) {
							t.Fatalf("missing %q in recovery comparison: %s", want, &out)
						}
					}
					if strings.Count(out.String(), "debug requests inspect -- checkout slow-row") != 1 {
						t.Fatalf("highlight duplicated the regressed inspect command: %s", &out)
					}
					wrongPostChangeGroup.Store(true)
					out.Reset()
					if exit := Run(verifyArgs); exit != 0 || !strings.Contains(out.String(), "Unverified request") ||
						!strings.Contains(out.String(), "cold-start p95 changed from 1450 to 950 ms (-500 ms, recovery target ≤ 1080 ms).") ||
						!strings.Contains(out.String(), "Unavailable timing changes  startup, guest execution, matched dependency, request latency") ||
						strings.Contains(out.String(), "Sampled startup") || strings.Contains(out.String(), "debug requests inspect -- checkout post-change-row") {
						t.Fatalf("wrong-group request changed recovery or yielded an inspect action: %d %s", exit, &out)
					}
				} else if requests.Before.Status != "not_captured" || requests.Before.Sample != nil ||
					requests.Regressed.Status != "available" || requests.Current.Status != "no_retained_sample" || requests.Current.Sample != nil {
					t.Fatalf("verification lost per-window availability: %s", &out)
				}
			}
			if timelineReads.Load() != 0 {
				t.Fatal("the latency bundle opened the wake timeline without an explicit action")
			}
			if tc.pair {
				out.Reset()
				if code := Run([]string{"--json", "app", "wake-timeline", app, wakeID}); code != 0 ||
					!strings.Contains(out.String(), `"wake_id": "wake-1"`) || timelineReads.Load() != 1 {
					t.Fatalf("the printed wake command did not open the exact timeline: %d %s", code, &out)
				}
			}
			out.Reset()
			if code := Run([]string{"--json", "debug", "requests", "inspect", "--", app, row}); code != 0 ||
				!strings.Contains(out.String(), `"request_id": "slow-row"`) {
				t.Fatalf("the printed inspect command did not open the request: %d %s", code, &out)
			}
			if tc.name == "top route" || tc.name == "exact improved route" {
				server.Close()
				t.Setenv("FAAS_TOKEN", "")
				out.Reset()
				exit := Run([]string{"--json", "debug", "bundle", "--report", path})
				var review debugBundleReview
				wantReady := tc.name == "top route"
				if err := json.Unmarshal(out.Bytes(), &review); err != nil || exit != 0 || review.Scope != "staging" ||
					review.Route == nil || *review.Route != selector || review.Window == nil ||
					review.Window.End.Unix() != discoveryEnd.Load() || len(review.ServingReleases) != 1 || review.ServingReleases[0] != release ||
					review.Verification.Ready != wantReady ||
					(wantReady && !strings.Contains(review.Verification.NextCommand, "debug verify --from "+recoveryArgument(path))) ||
					(!wantReady && (review.Verification.NextCommand != "" || !strings.Contains(review.Verification.Summary, "Capture a new scoped bundle"))) {
					t.Fatalf("offline review exit=%d, error=%v, output=%s", exit, err, &out)
				}
			}
		})
	}
}

func TestRenderDebugRouteInvestigationLead(t *testing.T) {
	for _, tc := range []struct {
		label, summary string
		inspect        *mcpmanagement.Recovery
		wantCommand    bool
	}{
		{label: "Guest execution timeout", summary: "3 of 5 sampled failures recorded this signal. The paired successful request completed guest execution.",
			inspect: mcpmanagement.RequestEvidenceRecovery("checkout", "failed-row"), wantCommand: true},
		{label: "Mixed signals", summary: "The sampled failures recorded multiple signals without a clear lead.",
			inspect: mcpmanagement.RequestEvidenceRecovery("checkout", "another-row"), wantCommand: true},
		{label: "Limited evidence", summary: "A verified request to inspect was unavailable."},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var out bytes.Buffer
			command := renderDebugRouteInvestigationLead(&out, "checkout", &mcpmanagement.RouteInvestigationLead{
				Label: tc.label, Summary: tc.summary, Inspect: tc.inspect,
			})
			if !strings.Contains(out.String(), "Where to look first  "+tc.label) || !strings.Contains(out.String(), tc.summary) ||
				strings.Contains(out.String(), "Release diff recorded") || (command != "") != tc.wantCommand {
				t.Fatalf("unexpected first step: %s", &out)
			}
			if tc.wantCommand && (!strings.Contains(command, "debug requests inspect -- checkout "+tc.inspect.Arguments["request_id"].(string)) ||
				!strings.Contains(out.String(), command)) {
				t.Fatalf("wrong request handoff: %s", &out)
			}
		})
	}
}

func TestCmdDebugBundleFromLinkedStaging(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if _, err := saveProjectContext(dir, localProjectContext{
		Version: projectContextVersion, Project: "shop", App: "checkout", Environment: "staging",
	}); err != nil {
		t.Fatal(err)
	}
	const candidate = "candidate-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = enc.Encode(api.AppResponse{ID: "app-1", Slug: "checkout", ProjectID: "project-1"})
		case "/v1/apps/checkout/health":
			if r.URL.Query().Get("environment") != "staging" {
				t.Error("linked staging was not used")
			}
			_ = enc.Encode(api.AppHealthResponse{AppID: "app-1", Scope: "staging", ProjectID: "project-1", EnvironmentID: "env-1",
				Status: "degraded", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 120,
				LatestDeploymentID: candidate, ServingDeploymentIDs: []string{"serving-1"},
				Checks: []api.AppHealthCheck{{Code: "latest_deployment", Status: "warning", DeploymentID: candidate}}})
		case "/v1/deployments/" + candidate:
			_ = enc.Encode(api.DeploymentResponse{ID: candidate, AppID: "app-1", Scope: "staging", Status: "failed",
				FailureEvidence: &api.DeploymentFailureEvidence{Stage: "image_build"}})
		default:
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	path := filepath.Join(dir, "incident.json")
	if err := os.WriteFile(path, []byte("old bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := Run([]string{"--json", "debug", "bundle", "--output", path}); code != 0 {
		t.Fatalf("bundle exited %d: %s", code, out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatalf("bundle is not valid JSON: %s", data)
	}
	for _, want := range []string{
		`"scope": "staging"`, `"schema_version": "gregale.debug.scoped-incident/v1"`, `"status": "ok"`,
		`"failure_stage": "image_build"`, `"serving-1"`, "/releases/candidate-1?panel=output",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q in bundle: %s", want, data)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("bundle should be private: %v %v", info, err)
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"status": "ok"`) || !strings.Contains(out.String(), path) {
		t.Fatalf("missing scoped bundle receipt: %s", out.String())
	}
	srv.Close()
	t.Setenv("FAAS_TOKEN", "")
	out.Reset()
	if exit := Run([]string{"debug", "bundle", "--report", path}); exit != 0 {
		t.Fatalf("offline review exit=%d, output=%s", exit, &out)
	}
	for _, want := range []string{"checkout (staging)", "Serving  serving-1", "Failed release  candidate-1",
		"Stage  image build", "Capture a new scoped bundle"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in offline review: %s", want, &out)
		}
	}
}

func TestCmdDebugBundleReviewExactRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "request bundle.json")
	raw := []byte(`{"schema_version":"gregale.debug.bundle/v2","generated_at":"2026-11-30T12:00:00Z","app_slug":"checkout",
		"request":{"id":"row-1","request_id":"request-1","method":"POST","route":"POST /checkout","deployment_id":"release-1","status":502,"latency_ms":170},
		"evidence":{"explanation":{"headline":"Gateway request failed"},"spans_truncated":true},
		"next_command":"this text must not be rendered"}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_TOKEN", "")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	if exit := Run([]string{"debug", "bundle", "--report", path}); exit != 0 {
		t.Fatalf("offline review exit=%d, stderr=%s", exit, &stderr)
	}
	for _, want := range []string{"POST /checkout", "release-1", "request-1 · HTTP 502 · 170 ms",
		"spans — partial (sample limit)", "Capture a scoped bundle"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in offline review: %s", want, &out)
		}
	}
	if strings.Contains(out.String(), "this text must not be rendered") {
		t.Fatalf("review printed the saved command: %s", &out)
	}
	if exit := Run([]string{"debug", "bundle", "--report", path, "--top-route"}); exit != 1 ||
		!strings.Contains(stderr.String(), "use --report PATH on its own") {
		t.Fatalf("mixed review and capture options exit=%d, stderr=%s", exit, &stderr)
	}
}
