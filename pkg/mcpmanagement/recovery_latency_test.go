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

func TestVerifyLatencyRecovery(t *testing.T) {
	const app, project, beforeID, afterID, row = "checkout", "shop", "slow-release", "fixed-release", "post-change-row"
	const coldRow, wakeID = "post-change-cold-row", "post-change-wake"
	const rollbackID = "6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41"
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, tc := range []struct {
		mode, verdict, reason string
		p95                   int
		requests              int64
		measure               bool
		sampleStatus          string
		sampleReads           int32
	}{
		{"recovered", "recovered", "p95_within_recovery_target", 200, 180, true, "", 0},
		{"at the target", "recovered", "p95_within_recovery_target", 216, 100, true, "", 0},
		{"fallback after latency measurement", "inconclusive", "serving_period_unconfirmed", 200, 180, true, "", 0},
		{"improved", "still_failing", "p95_above_recovery_target", 400, 135, true, "available", 1},
		{"no retained sample", "still_failing", "p95_above_recovery_target", 400, 135, true, "no_retained_sample", 0},
		{"sample outside window", "still_failing", "p95_above_recovery_target", 400, 135, true, "unavailable", 0},
		{"sample from old release", "still_failing", "p95_above_recovery_target", 400, 135, true, "unavailable", 0},
		{"sample from another route", "still_failing", "p95_above_recovery_target", 400, 135, true, "unavailable", 1},
		{"collapsed sample", "still_failing", "p95_above_recovery_target", 400, 135, true, "unavailable", 1},
		{"sample access denied", "still_failing", "p95_above_recovery_target", 400, 135, true, "unavailable", 1},
		{"sparse", "inconclusive", "insufficient_traffic", 200, 25, true, "", 0},
		{"no traffic", "inconclusive", "insufficient_traffic", 0, 0, true, "", 0},
		{"split traffic", "inconclusive", "split_traffic", 0, 0, false, "", 0},
		{"telemetry gap", "inconclusive", "route_telemetry_incomplete", 0, 0, true, "", 0},
		{"pending window", "inconclusive", "post_change_window_pending", 0, 0, false, "", 0},
		{"rollback recovered", "recovered", "p95_within_recovery_target", 200, 180, true, "", 0},
		{"rollback preparing", "inconclusive", "rollback_pending", 0, 0, false, "", 0},
		{"rollback awaits a full window", "inconclusive", "post_change_window_pending", 0, 0, false, "", 0},
		{"rollback failed", "inconclusive", "rollback_failed", 0, 0, false, "", 0},
		{"rollback target replaced", "inconclusive", "rollback_target_not_serving", 0, 0, false, "", 0},
		{"rollback target shares traffic", "inconclusive", "rollback_target_not_serving", 0, 0, false, "", 0},
		{"rollback health predates completion", "inconclusive", "stale_health", 0, 0, false, "", 0},
		{"rollback completion missing audit", "inconclusive", "rollback_completion_unverified", 0, 0, false, "", 0},
		{"rollback predates baseline", "inconclusive", "change_precedes_baseline", 0, 0, false, "", 0},
		{"rollback wrong environment", "", "rollback_scope_mismatch", 0, 0, false, "", 0},
		{"different route", "inconclusive", "route_evidence_unavailable", 200, 180, true, "", 0},
		{"startup cold remains slow", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup cold sample missing", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup cold sample wrong cohort", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup cold sample older server", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup warm remains slow", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 1},
		{"startup both remain slow", "still_failing", "p95_above_recovery_target", 400, 10000, true, "available", 1},
		{"startup route remains slow", "still_failing", "p95_above_recovery_target", 400, 10000, true, "available", 1},
		{"startup at cold target", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup sparse cold traffic", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup legacy bundle", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup recapture eligible", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup recapture expired", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup sparse baseline", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup mismatched counts", "recovered", "p95_within_recovery_target", 195, 10000, true, "", 0},
		{"startup zero traffic", "inconclusive", "insufficient_traffic", 0, 0, true, "", 0},
		{"startup window pending", "inconclusive", "post_change_window_pending", 0, 0, false, "", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			now := time.Now().UTC()
			regressedEnd := api.DebugRouteRecoveryWindowEnd(now).Add(-20 * time.Minute)
			regressedStart := regressedEnd.Add(-api.AppHealthMetricsWindow)
			before := api.DebugRouteLatencyWindow{WindowStart: regressedStart.Add(-api.AppHealthMetricsWindow), WindowEnd: regressedStart,
				DeploymentID: beforeID, RequestCount: 120, P95MS: 180}
			regressed := api.DebugRouteLatencyWindow{WindowStart: regressedStart, WindowEnd: regressedEnd,
				DeploymentID: beforeID, RequestCount: 160, P95MS: 1200}
			startupCase := strings.HasPrefix(tc.mode, "startup ")
			if startupCase {
				before.RequestCount, regressed.RequestCount = 10000, 10000
			}
			change := now.Add(-10 * time.Minute)
			if tc.reason == "post_change_window_pending" {
				change = now.Add(-2 * time.Minute)
			}
			recaptureCase := strings.HasPrefix(tc.mode, "startup recapture ")
			legacyStartup := tc.mode == "startup legacy bundle" || recaptureCase
			serving := afterID
			if recaptureCase {
				serving = beforeID
			}
			health := recoveryHealthFixture(now, serving, 250, 0)
			rollbackCase := strings.HasPrefix(tc.mode, "rollback ")
			op := api.RollbackOperation{ID: rollbackID, AppID: health.AppID, Scope: health.Scope, Status: "complete", AuditID: "42",
				TargetDeploymentID: afterID, CurrentDeploymentID: beforeID, CreatedAt: change.Add(-time.Minute), CompletedAt: &change}
			switch tc.mode {
			case "rollback preparing":
				op.Status, op.AuditID, op.CompletedAt = "preparing", "", nil
			case "rollback failed":
				op.Status, op.AuditID, op.CompletedAt = "failed", "", nil
			case "rollback target replaced":
				health.ServingDeploymentIDs = []string{"replacement-release"}
			case "rollback health predates completion":
				change = now.Add(-time.Second)
				health.EvaluatedAt = now.Add(-30 * time.Second).Format(time.RFC3339Nano)
			case "rollback completion missing audit":
				op.AuditID = ""
			case "rollback predates baseline":
				change = regressedEnd.Add(-time.Second)
				op.CreatedAt = change.Add(-time.Minute)
			case "rollback wrong environment":
				op.Scope = "production"
			}
			if tc.mode == "split traffic" || tc.mode == "rollback target shares traffic" {
				health.ServingDeploymentIDs = []string{beforeID, afterID}
			}
			bundle := scopedIncidentBundle{SchemaVersion: ScopedIncidentBundleSchema, App: app, AppID: health.AppID, Scope: health.Scope,
				EnvironmentID: health.EnvironmentID, ProjectID: health.ProjectID, GeneratedAt: regressedEnd.Add(time.Minute),
				RequestWindow: &scopedIncidentWindow{Start: regressedStart, End: regressedEnd},
				Route: &RouteIncident{Selector: route, Verdict: "regressed", Coverage: "observed_only",
					Latency: &RouteLatencyIncident{BaselineBasis: "preceding_window", Baseline: before, Current: regressed}}}
			if startupCase && !legacyStartup {
				bundle.Route.Latency.StartupBreakdown = &RouteLatencyStartupBreakdown{
					Warm: RouteLatencyStartupCohort{DebugRouteLatencyCohort: api.DebugRouteLatencyCohort{
						Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)},
						Current:  api.DebugRouteLatencyCohortWindow{RequestCount: 8800, P95MS: new(200)}}},
					ColdStart: RouteLatencyStartupCohort{DebugRouteLatencyCohort: api.DebugRouteLatencyCohort{
						Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(1120)},
						Current:  api.DebugRouteLatencyCohortWindow{RequestCount: 1200, P95MS: new(1550)}}},
				}
			}
			base := incidentRecoveryBaseline(bundle)
			if base == nil || base.Latency == nil {
				t.Fatal("the captured latency observation did not produce a baseline")
			}
			if tc.mode == "startup warm remains slow" {
				base.Latency.StartupBreakdown.Warm.Baseline.P95MS = new(150)
			}
			if tc.mode == "startup sparse baseline" {
				base.Latency.StartupBreakdown.Warm.Baseline.RequestCount = 9975
				base.Latency.StartupBreakdown.ColdStart.Baseline = api.DebugRouteLatencyCohortWindow{RequestCount: 25}
			}
			var measured, sampleReads, coldReads, rollbackReads, recaptureReads, healthReads atomic.Int32
			var windowEnd atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				switch r.URL.Path {
				case "/v1/apps/" + app:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, Slug: app, ProjectID: health.ProjectID})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: app}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + app + "/health":
					healthReads.Add(1)
					_ = enc.Encode(health)
				case "/v1/apps/" + app + "/rollbacks/" + rollbackID:
					rollbackReads.Add(1)
					_ = enc.Encode(op)
				case "/v1/deployments/" + serving:
					if rollbackCase && measured.Load() == 0 {
						t.Errorf("rollback verification fell back to the deployment's rollout: %s", r.URL)
					}
					deployment := api.DeploymentResponse{ID: serving, AppID: health.AppID, Scope: health.Scope, Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &change}
					if tc.mode == "fallback after latency measurement" && healthReads.Load() == 2 && measured.Load() == 1 {
						deployment.PromotedAt = &now
					}
					_ = enc.Encode(deployment)
				case "/v1/apps/" + app + "/debug/requests/route-discovery":
					recaptureReads.Add(1)
					q := r.URL.Query()
					if !recaptureCase || q.Get("until") != regressedEnd.Format(time.RFC3339) || q.Get("environment") != health.Scope ||
						q.Get("method") != route.Method || q.Get("path") != route.Path || q.Get("signal") != "latency" || q.Get("startup_group") != "cold-start" {
						t.Errorf("unexpected historical recapture: %s", r.URL)
					}
					if tc.mode == "startup recapture expired" {
						api.WriteProblem(w, api.ErrValidation("the route window is outside debugger retention"))
						return
					}
					_ = enc.Encode(api.DebugRouteDiscovery{AppID: health.AppID, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
						Scope: health.Scope, StartupGroup: "cold-start", Coverage: "observed_only", WindowStart: regressedStart, WindowEnd: regressedEnd,
						ServingDeploymentIDs: []string{serving},
						Latency: &api.DebugRouteLatencyFinding{Route: route, BaselineBasis: "preceding_window", Baseline: before, Current: regressed,
							StartupBreakdown: &api.DebugRouteLatencyStartupBreakdown{
								Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 8800, P95MS: new(195)}},
								ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(900)},
									Current: api.DebugRouteLatencyCohortWindow{RequestCount: 1200, P95MS: new(1450)}},
							}}})
				case "/v1/apps/" + app + "/debug/requests/route-recovery":
					q := r.URL.Query()
					if q.Get("window_minutes") == "" {
						measured.Add(1)
					}
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					windowEnd.Store(end.Unix())
					start := end.Add(-api.AppHealthMetricsWindow)
					if err != nil || start.Before(change) || q.Get("environment") != health.Scope ||
						q.Get("method") != route.Method || q.Get("path") != route.Path || q.Get("signal") != "latency" {
						t.Errorf("wrong post-change target: %s", r.URL)
					}
					e := api.DebugRouteRecoveryEvidence{AppID: health.AppID, Scope: health.Scope, EnvironmentID: health.EnvironmentID,
						ProjectID: health.ProjectID, Route: route, WindowStart: start, WindowEnd: end, Coverage: "observed_only",
						ServingDeploymentIDs: []string{serving}, RequestCount: tc.requests,
						Latency: &api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: serving,
							RequestCount: tc.requests, P95MS: tc.p95}}
					e.LatencySample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
						RequestID: row, DeploymentID: afterID, Status: 200, ReceivedAt: end.Add(-time.Second)}, LatencyMS: 438}
					if startupCase {
						e.StartupBreakdown = &api.DebugRouteLatencyStartupWindow{
							Warm:      api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(195)},
							ColdStart: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1500)},
						}
						e.StartupSamples = &api.DebugRouteLatencyStartupSamples{Warm: e.LatencySample,
							ColdStart: &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
								RequestID: coldRow, DeploymentID: afterID, Status: 200, ReceivedAt: end.Add(-2 * time.Second)}, LatencyMS: 1600}}
						switch tc.mode {
						case "startup at cold target", "startup warm remains slow":
							e.StartupBreakdown.ColdStart.P95MS = new(1344)
							if group := q.Get("startup_group"); group == "cold-start" {
								e.StartupGroup, e.StartupComparisonSample = group, e.StartupSamples.ColdStart
							}
						case "startup both remain slow":
							e.StartupBreakdown.Warm.P95MS = new(400)
						case "startup route remains slow":
							e.StartupBreakdown.Warm.P95MS = new(400)
							e.StartupBreakdown.ColdStart.P95MS = new(1344)
						case "startup cold sample missing":
							e.StartupSamples.ColdStart = nil
						case "startup cold sample older server":
							e.StartupSamples = nil
						case "startup sparse cold traffic":
							e.StartupBreakdown.Warm.RequestCount = 9975
							e.StartupBreakdown.ColdStart = api.DebugRouteLatencyCohortWindow{RequestCount: 25}
						case "startup mismatched counts":
							e.StartupBreakdown.ColdStart.RequestCount++
						case "startup zero traffic":
							e.StartupBreakdown = &api.DebugRouteLatencyStartupWindow{}
						}
					}
					switch tc.mode {
					case "no retained sample":
						e.LatencySample = nil
					case "sample outside window":
						e.LatencySample.ReceivedAt = end
					case "sample from old release":
						e.LatencySample.DeploymentID = beforeID
					case "telemetry gap":
						e.Reason, e.Coverage, e.Latency = "telemetry_incomplete", "unavailable", nil
					case "different route":
						e.Route.Path = "/receipt"
					}
					_ = enc.Encode(e)
				case "/v1/apps/" + app + "/debug/requests/" + row + "/evidence":
					sampleReads.Add(1)
					request := api.DebugTelemetryRequestItem{ID: row, DeploymentID: afterID, Method: route.Method, Route: "POST /checkout",
						Status: 200, Count: 1, LatencyMS: 438, ReceivedAt: time.Unix(windowEnd.Load()-1, 0).UTC().Format(time.RFC3339),
						Guest: &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 290}}
					switch tc.mode {
					case "sample access denied":
						w.WriteHeader(http.StatusForbidden)
						return
					case "sample from another route":
						request.Route = "POST /receipt"
					case "collapsed sample":
						request.Count = 2
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: request})
				case "/v1/apps/" + app + "/debug/requests/" + coldRow + "/evidence":
					coldReads.Add(1)
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: coldRow, DeploymentID: afterID,
						Method: route.Method, Route: "POST /checkout", Status: 200, Count: 1, LatencyMS: 1600,
						ReceivedAt: time.Unix(windowEnd.Load()-2, 0).UTC().Format(time.RFC3339),
						ColdBoot:   tc.mode != "startup cold sample wrong cohort", WakeID: wakeID},
						Correlation: api.DebugRequestCorrelation{Stages: []api.DebugRequestCorrelationStage{
							{Phase: "wake", Status: "observed", DurationMS: 600}}}})
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			grants := &EnvironmentConsent{RequestReadApps: map[string]string{app: health.AppID}, Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{app: health.AppID},
			}}}
			cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
				AllowedApps: map[string]string{app: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			args := verifyRecoveryArgs{appArgs: appArgs{App: app, Project: project, Environment: health.Scope}, Baseline: *base}
			if rollbackCase {
				args.RollbackOperationID = rollbackID
			} else if tc.mode != "recovered" {
				args.After = change.Format(time.RFC3339Nano)
			}
			wantError := tc.reason == "rollback_scope_mismatch"
			result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", args, wantError)
			if wantError {
				if string(result["code"]) != `"rollback_scope_mismatch"` || measured.Load() != 0 || rollbackReads.Load() != 1 {
					t.Fatalf("rollback from another environment reached request evidence: %v", result)
				}
				return
			}
			data, _ := json.Marshal(result)
			var out RecoveryVerification
			if err := json.Unmarshal(data, &out); err != nil || out.Verdict != tc.verdict || out.Reason != tc.reason ||
				out.Route == nil || *out.Route != route || out.Latency == nil || out.Latency.TargetP95MS != 216 ||
				out.Latency.Before != before || out.Latency.Regressed != regressed || len(result["baseline"]) != 0 ||
				(measured.Load() == 1) != tc.measure {
				t.Fatalf("wrong latency verification: %v %s", err, data)
			}
			if tc.mode == "fallback after latency measurement" {
				if out.CurrentWindow != nil || out.Latency.Current != nil || out.RetryAt == nil ||
					!out.RetryAt.Equal(routeRecoveryWindowEligibleAt(now, api.AppHealthMetricsWindow)) ||
					out.Next == nil || out.Next.Tool != "gregale_verify_incident_recovery" || !out.Next.ReuseInputs {
					t.Fatalf("verification did not discard the old latency window and wait for a new one: %s", data)
				}
				return
			}
			if rollbackCase {
				if rollbackReads.Load() != 1 || out.RollbackOperation == nil || out.RollbackOperation.ID != rollbackID || out.RollbackOperation.Status != op.Status {
					t.Fatalf("verification lost the exact rollback operation: %s", data)
				}
				hasBoundary := tc.measure || tc.reason == "post_change_window_pending" || tc.reason == "change_precedes_baseline"
				if (out.Change != nil) != hasBoundary || hasBoundary && (out.Change.Basis != "rollback_completed" ||
					out.Change.DeploymentID != afterID || !out.Change.At.Equal(change)) {
					t.Fatalf("verification did not use the committed rollback boundary: %s", data)
				}
				if tc.reason == "rollback_pending" {
					if out.RetryAt == nil || !out.RetryAt.Equal(out.CheckedAt.Add(recoveryRollbackPollInterval)) {
						t.Fatalf("pending rollback missed its next status check: %s", data)
					}
				}
				if tc.reason == "post_change_window_pending" && (out.RetryAt == nil || out.RetryAt.Before(change.Add(api.AppHealthMetricsWindow))) {
					t.Fatalf("verification did not wait for a complete post-rollback window: %s", data)
				}
				if tc.measure {
					args.After = change.Format(time.RFC3339Nano)
					conflict := callTool(t, ctx, cs, "gregale_verify_incident_recovery", args, true)
					if string(conflict["code"]) != `"invalid_argument"` || rollbackReads.Load() != 1 || measured.Load() != 1 {
						t.Fatalf("conflicting change sources reached native evidence: %v", conflict)
					}
				}
			}
			switch tc.reason {
			case "rollback_failed":
				next := out.Next
				if next == nil || next.Tool != "gregale_get_rollback" || next.Arguments["app"] != app || next.Arguments["operation_id"] != rollbackID {
					t.Fatalf("failed rollback did not identify the exact operation: %s", data)
				}
				operation := callTool(t, ctx, cs, next.Tool, next.Arguments, false)
				if string(operation["status"]) != `"failed"` {
					t.Fatalf("rollback follow-up opened different evidence: %v", operation)
				}
			case "rollback_target_not_serving":
				next := out.Next
				if next == nil || next.Tool != "gregale_get_health" || next.Arguments["app"] != app ||
					next.Arguments["project"] != project || next.Arguments["environment"] != health.Scope {
					t.Fatalf("rollback replacement did not preserve scope: %s", data)
				}
				status := callTool(t, ctx, cs, next.Tool, next.Arguments, false)
				if string(status["environment_id"]) != `"env-stage"` {
					t.Fatalf("health follow-up opened a different environment: %v", status)
				}
			case "insufficient_traffic":
				if out.Next == nil || out.Next.Tool != "gregale_verify_incident_recovery" || !out.Next.ReuseInputs || len(out.Next.Arguments) != 0 {
					t.Fatalf("sparse traffic did not tell the agent to reuse its verification inputs: %s", data)
				}
			default:
				if out.Next != nil {
					t.Fatalf("unexpected follow-up: %s", data)
				}
			}
			if tc.mode == "recovered" && (out.Change == nil || out.Change.Basis != "serving_rollout_completed") {
				t.Fatalf("recovery missed the recorded rollout: %s", data)
			}
			if tc.mode == "improved" && !strings.Contains(out.Summary, "improved") {
				t.Fatalf("the verdict omitted the improvement: %s", data)
			}
			if tc.reason == "insufficient_traffic" && (out.Traffic == nil || out.Traffic.ObservedRequests == nil ||
				*out.Traffic.ObservedRequests != tc.requests || out.Traffic.MinimumRequests != 100) {
				t.Fatalf("wrong sparse traffic counts: %s", data)
			}
			if tc.mode == "pending window" && out.RetryAt == nil {
				t.Fatalf("no retry time for the full post-change window: %s", data)
			}
			if tc.requests > 0 && tc.mode != "different route" && (out.Latency.Current == nil || out.Latency.Current.P95MS != tc.p95) {
				t.Fatalf("missing post-change measurement: %s", data)
			}
			startup := out.Latency.StartupBreakdown
			if startupCase {
				if startup == nil || startup.MinimumRequests != 100 {
					t.Fatalf("missing startup recovery breakdown: %s", data)
				}
				beforeShare := 3.0
				if tc.mode == "startup sparse baseline" {
					beforeShare = 0.25
				}
				if !legacyStartup && (startup.Before == nil || startup.Regressed == nil ||
					startup.Before.ColdStartSharePct == nil || *startup.Before.ColdStartSharePct != beforeShare ||
					startup.Regressed.ColdStartSharePct == nil || *startup.Regressed.ColdStartSharePct != 12) {
					t.Fatalf("missing saved startup measurements: %s", data)
				}
				switch tc.mode {
				case "startup cold remains slow", "startup at cold target":
					want := "still_failing"
					if tc.mode == "startup at cold target" {
						want = "recovered"
					}
					if startup.Warm.Verdict != "recovered" || startup.ColdStart.Verdict != want ||
						startup.ColdStart.TargetP95MS == nil || *startup.ColdStart.TargetP95MS != 1344 || startup.Current == nil ||
						startup.Current.ColdStartSharePct == nil || *startup.Current.ColdStartSharePct != 2 || startup.Current.ColdStart.RequestCount != 200 {
						t.Fatalf("cohort verdicts did not use their own baseline: %s", data)
					}
				case "startup sparse cold traffic":
					if startup.Warm.Verdict != "recovered" || startup.ColdStart.Reason != "insufficient_traffic" ||
						startup.Current == nil || startup.Current.ColdStart.RequestCount != 25 || startup.Current.ColdStart.P95MS != nil {
						t.Fatalf("sparse startup cohort lost counts or received a verdict: %s", data)
					}
				case "startup legacy bundle", "startup recapture eligible", "startup recapture expired":
					if startup.Before != nil || startup.Regressed != nil || startup.Current == nil || startup.ColdStart.Reason != "baseline_unavailable" {
						t.Fatalf("legacy baseline did not retain current startup evidence: %s", data)
					}
				case "startup mismatched counts":
					if startup.Current != nil || startup.ColdStart.Reason != "post_change_unavailable" {
						t.Fatalf("unverified startup counts appeared in the result: %s", data)
					}
				case "startup zero traffic":
					if startup.Current == nil || startup.Current.ColdStartSharePct != nil || startup.ColdStart.Reason != "insufficient_traffic" {
						t.Fatalf("zero observed requests were confused with measured share: %s", data)
					}
				}
				var coldStatus, warmStatus string
				var wantColdReads int32
				switch tc.mode {
				case "startup cold remains slow", "startup both remain slow":
					coldStatus, wantColdReads = "available", 1
				case "startup cold sample missing":
					coldStatus = "no_retained_sample"
				case "startup cold sample wrong cohort":
					coldStatus, wantColdReads = "unavailable", 1
				case "startup cold sample older server":
					coldStatus = "unavailable"
				}
				if tc.mode == "startup warm remains slow" || tc.mode == "startup both remain slow" || tc.mode == "startup route remains slow" {
					warmStatus = "available"
				}
				if coldReads.Load() != wantColdReads || startup.ColdStart.SampleStatus != coldStatus || startup.Warm.SampleStatus != warmStatus {
					t.Fatalf("unexpected cohort sample status or reads (%d): %s", coldReads.Load(), data)
				}
				if coldStatus == "available" {
					sample, wake := startup.ColdStart.Sample, startup.ColdStart.Wake
					if sample == nil || sample.RetainedLatencyMS != 1600 || sample.Inspect == nil || sample.Inspect.Arguments["request_id"] != coldRow ||
						wake == nil || wake.StartupMS == nil || *wake.StartupMS != 600 ||
						wake.Timeline == nil || wake.Timeline.Tool != "gregale_get_wake_timeline" || wake.Timeline.Arguments["wake_id"] != wakeID {
						t.Fatalf("missing verified cold-start request or wake action: %s", data)
					}
				} else if startup.ColdStart.Sample != nil || startup.ColdStart.Wake != nil {
					t.Fatalf("unexpected cold-start request or wake action: %s", data)
				}
				if warmStatus == "available" {
					if sample := startup.Warm.Sample; sample == nil || sample.Inspect == nil || sample.Inspect.Arguments["request_id"] != row {
						t.Fatalf("missing verified warm request: %s", data)
					}
				} else if startup.Warm.Sample != nil {
					t.Fatalf("unexpected warm request: %s", data)
				}
				if startup.Warm.Wake != nil {
					t.Fatalf("unexpected wake action for a warm request: %s", data)
				}
			} else if startup != nil {
				t.Fatalf("unexpected startup breakdown: %s", data)
			}
			if out.Latency.SampleStatus != tc.sampleStatus || sampleReads.Load() != tc.sampleReads {
				t.Fatalf("unexpected sample status or reads (%d): %s", sampleReads.Load(), data)
			}
			if tc.sampleStatus == "available" {
				s := out.Latency.Sample
				if s == nil || s.HTTPStatus != 200 || s.RetainedLatencyMS != 438 || s.GuestMS == nil || *s.GuestMS != 290 ||
					out.Recovery == nil || out.Recovery.Tool != "gregale_get_request_evidence" ||
					out.Recovery.Arguments["app"] != app || out.Recovery.Arguments["request_id"] != row {
					t.Fatalf("missing verified request or inspect action: %s", data)
				}
			} else if out.Latency.Sample != nil || out.Recovery != nil {
				t.Fatalf("unexpected sample or inspect action: %s", data)
			}

			var selectedVerdict, selectedReason, selectedRequest string
			var selectedCount *int64
			switch tc.mode {
			case "startup cold remains slow":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason, selectedRequest = "still_failing", "p95_above_recovery_target", coldRow
			case "startup warm remains slow":
				args.StartupGroup = "warm"
				selectedVerdict, selectedReason, selectedRequest = "still_failing", "p95_above_recovery_target", row
			case "startup route remains slow", "startup at cold target":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason = "recovered", "p95_within_recovery_target"
			case "startup sparse cold traffic", "startup zero traffic":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason = "inconclusive", "insufficient_traffic"
				selectedCount = new(int64(25))
				if tc.requests == 0 {
					*selectedCount = 0
				}
			case "startup legacy bundle", "startup recapture eligible", "startup recapture expired":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason = "inconclusive", "startup_baseline_unavailable"
			case "startup sparse baseline":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason = "inconclusive", "insufficient_startup_baseline_traffic"
			case "startup mismatched counts":
				args.StartupGroup = "cold-start"
				selectedVerdict, selectedReason = "inconclusive", "startup_evidence_unavailable"
			case "startup window pending":
				args.StartupGroup = "warm"
				selectedVerdict, selectedReason = "inconclusive", "post_change_window_pending"
			}
			if args.StartupGroup != "" {
				result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", args, false)
				data, _ := json.Marshal(result)
				var selected RecoveryVerification
				if err := json.Unmarshal(data, &selected); err != nil || selected.StartupGroup != args.StartupGroup ||
					selected.Verdict != selectedVerdict || selected.Reason != selectedReason ||
					selected.Latency == nil || selected.Latency.RouteVerdict != tc.verdict {
					t.Fatalf("wrong selected startup result: %v %s", err, data)
				}
				if selectedRequest != "" {
					if selected.Recovery == nil || selected.Recovery.Arguments["request_id"] != selectedRequest {
						t.Fatalf("recovery did not point to the selected group's request: %s", data)
					}
				} else if selected.Recovery != nil {
					t.Fatalf("recovery pointed to a different group's request: %s", data)
				}
				if selectedCount != nil {
					if selected.Traffic == nil || selected.Traffic.ObservedRequests == nil || *selected.Traffic.ObservedRequests != *selectedCount ||
						selected.Traffic.MinimumRequests != 100 || selected.RetryAt == nil {
						t.Fatalf("missing selected-group traffic and retry: %s", data)
					}
				} else if selected.Traffic != nil || (selected.RetryAt != nil) != (selectedReason == "post_change_window_pending") {
					t.Fatalf("unexpected traffic or retry for the selected group: %s", data)
				}
				switch tc.mode {
				case "startup recapture eligible":
					next := selected.Next
					if next == nil || next.Tool != "gregale_get_scoped_incident_bundle" || next.Arguments["project"] != project ||
						next.Arguments["environment"] != health.Scope || next.Arguments["finding_environment_id"] != health.EnvironmentID ||
						next.Arguments["window_end"] != regressedEnd.Format(time.RFC3339) || next.Arguments["startup_group"] != "cold-start" ||
						recaptureReads.Load() != 1 {
						t.Fatalf("recapture did not preserve the original scope and window: %s", data)
					}
					recaptured := callTool(t, ctx, cs, next.Tool, next.Arguments, false)
					if recaptureReads.Load() != 2 || !strings.Contains(string(recaptured["verification_baseline"]), `"startup_group":"cold-start"`) {
						t.Fatalf("pinned recapture did not save a startup baseline: %v", recaptured)
					}
				case "startup recapture expired":
					if selected.Next != nil || recaptureReads.Load() != 1 {
						t.Fatalf("expired telemetry was offered for recapture: %s", data)
					}
				case "startup legacy bundle":
					if selected.Next != nil || recaptureReads.Load() != 0 {
						t.Fatalf("capture was offered for a release that is no longer serving: %s", data)
					}
				}
				if tc.mode == "startup at cold target" {
					comparison := selected.Latency.RequestComparison
					if comparison == nil || comparison.StartupGroup != "cold-start" ||
						comparison.Before.Status != "not_captured" || comparison.Regressed.Status != "not_captured" ||
						comparison.Current.Status != "available" || comparison.Current.Sample == nil ||
						comparison.Current.Sample.Inspect == nil || comparison.Current.Sample.Inspect.Tool != "gregale_get_request_evidence" ||
						comparison.Current.Sample.Inspect.Arguments["request_id"] != coldRow {
						t.Fatalf("recovered MCP result lost its retained request and per-window statuses: %s", data)
					}
					changes := comparison.Changes
					if changes == nil || changes.P95 == nil || changes.P95.DeltaMS != -206 || changes.TargetP95MS != 1344 ||
						changes.Highlight != nil || changes.TotalLatency != nil || len(changes.UnavailableTimings) != 4 {
						t.Fatalf("MCP lost the measured p95 change when retained timings were unavailable: %s", data)
					}
				}
				if tc.mode == "startup route remains slow" && (selected.Latency.Current == nil || selected.Latency.Current.P95MS != 400 || selected.Latency.Sample == nil) {
					t.Fatalf("missing route-wide context for recovered group: %s", data)
				}
			}
		})
	}
}

func TestRecoveryLatencyTimingChangesUsesMatchedDependencyAndHigherValue(t *testing.T) {
	regressed := RequestEvidenceRecovery("checkout", "regressed-request")
	current := RequestEvidenceRecovery("checkout", "post-change-request")
	comparison := &RecoveryLatencyRequestComparison{
		StartupGroup: "warm",
		Regressed: RecoveryLatencyRequestEvidence{Sample: &RouteLatencyRequest{
			RetainedLatencyMS: 800, GuestMS: new(100), Inspect: regressed,
		}},
		Current: RecoveryLatencyRequestEvidence{Sample: &RouteLatencyRequest{
			RetainedLatencyMS: 400, GuestMS: new(180), Inspect: current,
		}},
	}
	span := func(name string, duration time.Duration) []api.DebugTelemetrySpan {
		return []api.DebugTelemetrySpan{{DependencyType: "app_dependency", DependencyKind: "postgresql",
			DependencyName: name, DurationNanos: uint64(duration), Status: "ok"}}
	}
	regressedSpans := span("db-one", 500*time.Millisecond)
	unmatched := recoveryLatencyTimingChanges(comparison, regressedSpans, span("db-two", 20*time.Millisecond))
	if unmatched.Dependency != nil || len(unmatched.UnavailableTimings) != 1 || unmatched.UnavailableTimings[0] != "dependency" ||
		unmatched.GuestExecution == nil || unmatched.GuestExecution.DeltaMS != 80 || unmatched.TotalLatency == nil || unmatched.TotalLatency.DeltaMS != -400 ||
		unmatched.Highlight == nil || unmatched.Highlight.Metric != "guest_execution" ||
		unmatched.Highlight.Window != "current" || unmatched.Highlight.Inspect != current {
		t.Fatalf("unmatched dependency affected the highlight: %+v", unmatched)
	}

	matched := recoveryLatencyTimingChanges(comparison, regressedSpans, span("db-one", 20*time.Millisecond))
	if matched.Dependency == nil || matched.Dependency.DeltaMS != -480 ||
		matched.Highlight == nil || matched.Highlight.Metric != "dependency" ||
		matched.Highlight.Window != "regressed" || matched.Highlight.Inspect != regressed {
		t.Fatalf("matched dependency change did not lead to the regressed request: %+v", matched)
	}
}

func TestVerifySparseLatencyRecovery(t *testing.T) {
	const app, project, release, row = "checkout", "shop", "fixed-release", "older-cold-row"
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	for _, tc := range []struct {
		name, group          string
		used, last           int
		requests, currentP95 int
		stop                 RecoveryWindowStopReason
	}{
		{name: "exact route", used: 15, last: 15, requests: 120, currentP95: 203},
		{name: "cold starts despite busy route", group: "cold-start", used: 25, last: 25, requests: 107, currentP95: 950},
		{name: "warm requests", group: "warm", used: 20, last: 20, requests: 120, currentP95: 190},
		{name: "coverage gap", group: "cold-start", used: 10, last: 15, requests: 42, stop: RecoveryWindowStopTelemetryIncomplete},
		{name: "cohort volume shrank", group: "cold-start", used: 5, last: 10, requests: 21, stop: RecoveryWindowStopInconsistentCounts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			change := now.Add(-40 * time.Minute)
			regressedEnd := api.DebugRouteRecoveryWindowEnd(now).Add(-time.Hour)
			regressedStart := regressedEnd.Add(-api.AppHealthMetricsWindow)
			health := recoveryHealthFixture(now, release, 1000, 0)
			base := recoveryBaseline{App: app, AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID, EnvironmentID: health.EnvironmentID,
				Latency: &recoveryLatencyBaseline{Selector: route, BaselineBasis: "preceding_window", StartupGroup: tc.group,
					Before: api.DebugRouteLatencyWindow{WindowStart: regressedStart.Add(-api.AppHealthMetricsWindow), WindowEnd: regressedStart,
						DeploymentID: "slow-release", RequestCount: 1000, P95MS: 180},
					Regressed: api.DebugRouteLatencyWindow{WindowStart: regressedStart, WindowEnd: regressedEnd,
						DeploymentID: "slow-release", RequestCount: 1000, P95MS: 600},
					StartupBreakdown: &api.DebugRouteLatencyStartupBreakdown{
						Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 800, P95MS: new(180)},
							Current: api.DebugRouteLatencyCohortWindow{RequestCount: 800, P95MS: new(240)}},
						ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(900)},
							Current: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1450)}},
					}}}
			var reads, samples atomic.Int32
			var measuredEnd atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/" + app:
					_ = enc.Encode(api.AppResponse{ID: health.AppID, Slug: app, ProjectID: health.ProjectID})
				case "/v1/projects/" + project:
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: health.ProjectID, Slug: project},
						Workloads: []api.ProjectWorkloadResponse{{Slug: app}}})
				case "/v1/projects/" + project + "/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: health.EnvironmentID, ProjectID: health.ProjectID, Slug: health.Scope})
				case "/v1/apps/" + app + "/health":
					_ = enc.Encode(health)
				case "/v1/apps/" + app + "/debug/requests/route-recovery":
					q := r.URL.Query()
					step := int(reads.Add(1))
					minutes := q.Get("window_minutes")
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					start := end.Add(-time.Duration(step) * api.AppHealthMetricsWindow)
					if err != nil || start.Before(change) || q.Get("signal") != "latency" || q.Get("startup_group") != tc.group ||
						q.Get("environment") != health.Scope || q.Get("method") != route.Method || q.Get("path") != route.Path ||
						step == 1 && minutes != "" || step > 1 && minutes != strconv.Itoa(step*5) {
						t.Errorf("invalid latency verification window: %s", r.URL)
					}
					if step == 1 {
						measuredEnd.Store(end.Unix())
					} else if measuredEnd.Load() != end.Unix() {
						t.Errorf("latency verification changed the end of the expanded window: %s", r.URL)
					}
					evidence := api.DebugRouteRecoveryEvidence{AppID: health.AppID, Scope: health.Scope, ProjectID: health.ProjectID,
						EnvironmentID: health.EnvironmentID, Route: route, WindowStart: start, WindowEnd: end, ServingDeploymentIDs: []string{release},
						StartupGroup: tc.group, Coverage: "observed_only", RequestCount: int64(step * 40),
						Latency: &api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: release, P95MS: 200 + step}}
					if tc.group != "" {
						warm, cold := api.DebugRouteLatencyCohortWindow{RequestCount: int64(step * 200), P95MS: new(190)},
							api.DebugRouteLatencyCohortWindow{RequestCount: int64(step * 21)}
						switch tc.group {
						case "warm":
							warm.RequestCount, cold.RequestCount = int64(step*30), int64(step*200)
							cold.P95MS = new(950)
							if warm.RequestCount < api.RouteHealthMinLatencyRequests {
								warm.P95MS = nil
							}
						case "cold-start":
							if step == 5 {
								cold.RequestCount, cold.P95MS = 107, new(950)
							} else if tc.name == "cohort volume shrank" && step > 1 {
								cold.RequestCount = 1
							}
						}
						evidence.StartupBreakdown = &api.DebugRouteLatencyStartupWindow{Warm: warm, ColdStart: cold}
						evidence.RequestCount = warm.RequestCount + cold.RequestCount
					}
					evidence.Latency.RequestCount = evidence.RequestCount
					if tc.name == "coverage gap" && step == 3 {
						evidence.Coverage, evidence.Reason = "unavailable", "telemetry_incomplete"
					}
					if tc.stop == "" && tc.group == "cold-start" && step == 5 {
						evidence.StartupComparisonSample = &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: row, DeploymentID: release, Status: 200, ReceivedAt: end.Add(-20 * time.Minute)}, LatencyMS: 948}
					}
					_ = enc.Encode(evidence)
				case "/v1/deployments/" + release:
					_ = enc.Encode(api.DeploymentResponse{ID: release, AppID: health.AppID, Scope: health.Scope, Status: "live", TrafficPercent: 100})
				case "/v1/apps/" + app + "/debug/requests/" + row + "/evidence":
					samples.Add(1)
					at := time.Unix(measuredEnd.Load(), 0).UTC().Add(-20 * time.Minute)
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{ID: row, DeploymentID: release,
						Method: route.Method, Route: "POST /checkout", Status: 200, Count: 1, LatencyMS: 948, ColdBoot: true, ReceivedAt: at.Format(time.RFC3339)}})
				default:
					t.Errorf("unexpected verification read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			grants := &EnvironmentConsent{RequestReadApps: map[string]string{app: health.AppID}, Named: map[string]EnvironmentGrant{"shop/staging": {
				Project: project, ProjectID: health.ProjectID, Environment: health.Scope, EnvironmentID: health.EnvironmentID,
				Apps: map[string]string{app: health.AppID},
			}}}
			cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken, Environments: grants,
				AllowedApps: map[string]string{app: health.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
			result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", verifyRecoveryArgs{
				appArgs: appArgs{App: app, Project: project, Environment: health.Scope}, Baseline: base, After: change.Format(time.RFC3339Nano),
			}, false)
			data, _ := json.Marshal(result)
			var out RecoveryVerification
			if err := json.Unmarshal(data, &out); err != nil || out.StartupGroup != tc.group || out.CurrentWindow == nil ||
				out.CurrentWindow.End.Sub(out.CurrentWindow.Start) != time.Duration(tc.used)*time.Minute ||
				out.Latency == nil || out.Latency.Current == nil || !out.Latency.Current.WindowStart.Equal(out.CurrentWindow.Start) ||
				out.Latency.Before != base.Latency.Before || int(reads.Load()) != tc.last/5 {
				t.Fatalf("wrong scoped latency interval or baseline: %v %s", err, data)
			}
			if tc.stop != "" {
				if out.Verdict != "inconclusive" || out.Reason != "insufficient_traffic" || out.Traffic == nil || out.Traffic.ObservedRequests == nil ||
					*out.Traffic.ObservedRequests != int64(tc.requests) || out.WindowExtension == nil || out.WindowExtension.StopReason != tc.stop {
					t.Fatalf("rejected latency extension changed the verified evidence: %s", data)
				}
				return
			}
			if out.Verdict != "recovered" || out.Traffic != nil || out.WindowExtension != nil {
				t.Fatalf("verified latency did not recover: %s", data)
			}
			if tc.group == "" {
				if out.Latency.Current.P95MS != tc.currentP95 || out.Latency.Current.RequestCount != int64(tc.requests) {
					t.Fatalf("wrong route p95 and volume: %s", data)
				}
				return
			}
			startup := out.Latency.StartupBreakdown.Current
			group := latencyStartupWindowForGroup(startup.DebugRouteLatencyStartupWindow, tc.group)
			if group.P95MS == nil || *group.P95MS != tc.currentP95 || group.RequestCount != int64(tc.requests) {
				t.Fatalf("wrong startup p95 and volume: %s", data)
			}
			if tc.group == "cold-start" {
				comparison := out.Latency.RequestComparison
				if comparison == nil || comparison.Current.Sample == nil || comparison.Current.Sample.RetainedLatencyMS != 948 ||
					comparison.Current.Sample.Inspect.Arguments["request_id"] != row || samples.Load() != 1 {
					t.Fatalf("older retained sample did not use the expanded interval: %s", data)
				}
			}
		})
	}
}
