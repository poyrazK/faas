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

func TestIncidentRecoveryUsesCapturedRoute(t *testing.T) {
	for _, tc := range []struct {
		name, verdict, reason string
		requests, failures    int64
		wantRead, wantHandoff bool
		wantWindow, lastRead  int
		wantStop              RecoveryWindowStopReason
	}{
		{name: "fails despite healthy app", requests: 100, failures: 12, verdict: "still_failing", reason: "http_5xx_threshold_met", wantRead: true, wantHandoff: true},
		{name: "aggregate failures have no exact handoff", requests: 100, failures: 12, verdict: "still_failing", reason: "http_5xx_threshold_met", wantRead: true},
		{name: "successful route traffic", requests: 100, verdict: "recovered", reason: "http_5xx_below_threshold", wantRead: true},
		{name: "fallback after route measurement", requests: 100, verdict: "inconclusive", reason: "serving_period_unconfirmed", wantRead: true},
		{name: "MCP fallback pins retry", requests: 100, verdict: "inconclusive", reason: "serving_period_unconfirmed", wantRead: true},
		{name: "MCP waiting for the first window pins retry", requests: 100, verdict: "inconclusive", reason: "post_change_window_pending"},
		{name: "MCP final health throttled pins retry", requests: 100, wantRead: true},
		{name: "sparse route on older native API", requests: 25, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopLongerWindowMissing},
		{name: "quiet route", verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopLongerWindowMissing},
		{name: "MCP sparse route recovered", requests: 62, failures: 1, verdict: "recovered", reason: "http_5xx_below_threshold", wantRead: true, wantWindow: 15, lastRead: 15},
		{name: "MCP extension stops at a gap", requests: 41, failures: 1, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, wantWindow: 10, lastRead: 15, wantStop: RecoveryWindowStopTelemetryIncomplete},
		{name: "extension stops at the change", requests: 20, failures: 1, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, wantStop: RecoveryWindowStopChangeBoundary},
		{name: "extension stops at change after one wider read", requests: 41, failures: 1, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, wantWindow: 10, lastRead: 10, wantStop: RecoveryWindowStopChangeBoundary},
		{name: "extension stops at thirty minutes", requests: 48, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, wantWindow: 30, lastRead: 30, wantStop: RecoveryWindowStopLimit},
		{name: "extension drops latest failures", requests: 20, failures: 1, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopInconsistentCounts},
		{name: "extension sees a different release", requests: 20, failures: 1, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopServingRelease},
		{name: "extension serving period unconfirmed", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopServingPeriod},
		{name: "extension scope mismatch", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopEvidenceMismatch},
		{name: "extended telemetry outside retention", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopRetentionLimit},
		{name: "extension has an unknown reason", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopEvidenceUnavailable},
		{name: "extension rate limited", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, lastRead: 10, wantStop: RecoveryWindowStopEvidenceUnavailable},
		{name: "sparse split traffic", requests: 20, verdict: "inconclusive", reason: "insufficient_traffic", wantRead: true, wantStop: RecoveryWindowStopSplitTraffic},
		{name: "known gap", verdict: "inconclusive", reason: "route_telemetry_incomplete", wantRead: true},
		{name: "full traffic period still pending", verdict: "inconclusive", reason: "serving_period_unconfirmed", wantRead: true},
		{name: "unattributed route", verdict: "inconclusive", reason: "route_attribution_incomplete", wantRead: true},
		{name: "unsupported route API", verdict: "inconclusive", reason: "route_evidence_unavailable", wantRead: true},
		{name: "temporary route outage", verdict: "inconclusive", reason: "route_evidence_temporarily_unavailable", wantRead: true},
		{name: "scoped health rate limit", verdict: "inconclusive", reason: "health_unavailable"},
		{name: "wrong serving release", requests: 100, verdict: "inconclusive", reason: "route_evidence_unavailable", wantRead: true},
		{name: "wrong environment", requests: 100, verdict: "inconclusive", reason: "route_evidence_unavailable", wantRead: true},
		{name: "window overlaps change", verdict: "inconclusive", reason: "post_change_window_pending"},
		{name: "MCP allowed", requests: 100, failures: 12, verdict: "still_failing", reason: "http_5xx_threshold_met", wantRead: true, wantHandoff: true},
		{name: "MCP denied", verdict: "inconclusive", reason: "route_access_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			before := now.Add(-75 * time.Minute).Truncate(time.Minute)
			prior := recoveryHealthFixture(before, "old-release", 100, 20)
			priorResult, _ := json.Marshal(prior)
			route := api.DebugRouteSelector{Method: "POST", Path: "/orders/{id}"}
			request := requestView{AppID: prior.AppID, Scope: prior.Scope, DeploymentID: "old-release",
				ID: "old-row", Status: 503, Method: route.Method, Route: route.Method + " " + route.Path}
			requestResult, _ := json.Marshal(requestEvidenceView{Request: request})
			bundle := scopedIncidentBundle{SchemaVersion: ScopedIncidentBundleSchema, App: "checkout", AppID: prior.AppID, ProjectID: prior.ProjectID,
				EnvironmentID: prior.EnvironmentID, Scope: prior.Scope, Triage: api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors},
				Health:   incidentBundleSection{Status: "ok", ReadFinishedAt: before.Format(time.RFC3339Nano), Result: priorResult},
				Evidence: incidentBundleSection{Status: "ok", Result: requestResult}}
			bundle.VerificationBaseline = incidentRecoveryBaseline(bundle)
			bundle.VerificationBaseline.Route = &recoveryRouteBaseline{Selector: route, Observation: recoveryObservation{
				ServingDeploymentIDs: []string{"old-release"}, EvaluatedAt: before, MetricsAsOf: before, WindowSeconds: 300,
				RequestCount: 70, ServerErrors: 15,
			}}
			if tc.name == "MCP denied" {
				bundle.VerificationBaseline.Route.FailureSignal = &recoveryFailureSignalBaseline{Code: "postgresql_timeout",
					Sample: RecoveryFailureSignalSample{SampleCount: 5, ExaminedCount: 5, MatchingCount: 3}}
			}
			data, _ := json.Marshal(bundle)
			fixAt := now.Add(-12 * time.Minute)
			switch tc.name {
			case "window overlaps change", "MCP waiting for the first window pins retry":
				fixAt = now.Add(-4 * time.Minute)
			case "MCP sparse route recovered", "MCP extension stops at a gap":
				fixAt = now.Add(-22 * time.Minute)
			case "extension stops at thirty minutes":
				fixAt = now.Add(-45 * time.Minute)
			case "extension stops at the change":
				fixAt = now.Add(-9 * time.Minute)
			case "extension stops at change after one wider read":
				fixAt = now.Add(-13 * time.Minute)
			}
			health := recoveryHealthFixture(now, "fixed-release", 1000, 0)
			if tc.name == "sparse split traffic" {
				health.ServingDeploymentIDs = append(health.ServingDeploymentIDs, "canary-release")
			}
			limitFinalHealth := tc.name == "MCP final health throttled pins retry"
			pinRetry := tc.name == "MCP fallback pins retry" || tc.name == "MCP waiting for the first window pins retry" || limitFinalHealth
			var replaced atomic.Bool
			var routeReads, extendedReads, lastRead, healthReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: prior.AppID, Slug: bundle.App, ProjectID: prior.ProjectID})
				case "/v1/projects/shop":
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: prior.ProjectID, Slug: "shop"}, Workloads: []api.ProjectWorkloadResponse{{Slug: bundle.App}}})
				case "/v1/projects/shop/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: prior.EnvironmentID, Slug: prior.Scope, ProjectID: prior.ProjectID})
				case "/v1/apps/checkout/health":
					if tc.name == "scoped health rate limit" {
						problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
						api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
						return
					}
					read := healthReads.Add(1)
					if limitFinalHealth && read == 2 && routeReads.Load() == 1 {
						problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
						api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
						return
					}
					if replaced.Load() {
						_ = enc.Encode(recoveryHealthFixture(now, "replacement-release", 1000, 0))
						return
					}
					_ = enc.Encode(health)
				case "/v1/deployments/fixed-release":
					promotedAt := fixAt
					if (tc.name == "fallback after route measurement" || pinRetry) && healthReads.Load() == 2 && routeReads.Load() == 1 {
						promotedAt = now
					}
					_ = enc.Encode(api.DeploymentResponse{ID: "fixed-release", AppID: health.AppID, Scope: health.Scope, Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &fixAt, PromotedAt: &promotedAt})
				case "/v1/apps/checkout/debug/requests/route-recovery":
					q := r.URL.Query()
					minutes := 5
					if q.Get("window_minutes") == "" {
						routeReads.Add(1)
					} else {
						span, err := strconv.Atoi(q.Get("window_minutes"))
						if err != nil || span != int(extendedReads.Add(1))*5+5 {
							t.Errorf("nonadjacent extension: %s", r.URL)
						}
						minutes = span
						lastRead.Store(int32(span))
					}
					if tc.name == "extended telemetry outside retention" && minutes > 5 {
						problem := api.ErrValidation("the route window is outside debugger retention")
						problem.LimitKind = "debug_route_retention_seconds"
						api.WriteProblem(w, problem)
						return
					}
					if tc.name == "extension rate limited" && minutes > 5 {
						problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
						api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
						return
					}
					if tc.name == "temporary route outage" {
						api.WriteProblem(w, api.ErrCapacity("fixture").WithHeader("Retry-After", "90"))
						return
					}
					if tc.name == "unsupported route API" {
						http.NotFound(w, r)
						return
					}
					until, err := time.Parse(time.RFC3339Nano, q.Get("until"))
					if err != nil || q.Get("environment") != prior.Scope || q.Get("method") != route.Method || q.Get("path") != route.Path {
						t.Errorf("invalid route request: %v %s", err, r.URL)
					}
					ev := api.DebugRouteRecoveryEvidence{AppID: prior.AppID, Scope: prior.Scope, ProjectID: prior.ProjectID, EnvironmentID: prior.EnvironmentID,
						Route: route, WindowStart: until.Add(-5 * time.Minute), WindowEnd: until, ServingDeploymentIDs: health.ServingDeploymentIDs,
						Coverage: "observed_only", RequestCount: tc.requests, ServerErrors: tc.failures}
					start := until.Add(-time.Duration(minutes) * time.Minute)
					if start.Before(fixAt) {
						t.Errorf("read telemetry before the change: %s", r.URL)
					}
					if tc.wantWindow > 0 || strings.HasPrefix(tc.name, "extension ") {
						ev.WindowStart = start
						switch tc.name {
						case "extension stops at change after one wider read":
							ev.RequestCount = int64(minutes/5*21 - 1)
						case "extension stops at thirty minutes":
							ev.RequestCount = int64(minutes / 5 * 8)
						case "MCP sparse route recovered", "MCP extension stops at a gap":
							ev.RequestCount, ev.ServerErrors = int64(minutes/5*21-1), 1
							if tc.name == "MCP extension stops at a gap" && minutes == 15 {
								ev.Coverage, ev.Reason = "unavailable", "telemetry_incomplete"
							}
						case "extension drops latest failures":
							if minutes > 5 {
								ev.RequestCount, ev.ServerErrors = 100, 0
							}
						case "extension serving period unconfirmed":
							if minutes > 5 {
								ev.Coverage, ev.Reason = "unavailable", "serving_period_unconfirmed"
							}
						case "extension scope mismatch":
							if minutes > 5 {
								ev.EnvironmentID = "different-env"
								ev.Coverage, ev.Reason = "unavailable", "telemetry_incomplete"
							}
						case "extension has an unknown reason":
							if minutes > 5 {
								ev.Coverage, ev.Reason = "unavailable", "private upstream diagnostic"
							}
						case "extension sees a different release":
							if minutes > 5 {
								ev.RequestCount, ev.ServingDeploymentIDs = 100, []string{"different-release"}
							}
						}
					}
					switch tc.name {
					case "wrong serving release":
						ev.ServingDeploymentIDs = []string{"old-release"}
					case "wrong environment":
						ev.EnvironmentID = "another-env"
					case "known gap":
						ev.Coverage, ev.Reason = "unavailable", "telemetry_incomplete"
					case "full traffic period still pending":
						ev.Coverage, ev.Reason = "unavailable", "serving_period_unconfirmed"
					case "unattributed route":
						ev.Coverage, ev.Reason = "unavailable", "route_attribution_incomplete"
					}
					if tc.failures > 0 {
						ev.Example = &api.DebugRouteRecoveryExample{RequestID: "aggregate-row", DeploymentID: "fixed-release", Status: 503, ReceivedAt: until.Add(-time.Minute)}
					}
					if tc.wantHandoff {
						ev.FailureSamples = []api.DebugRouteRecoveryExample{
							{RequestID: "different-release-row", DeploymentID: "old-release", Status: 503, ReceivedAt: until.Add(-time.Minute)},
							{RequestID: "row-failing-route", DeploymentID: "fixed-release", Status: 503, ReceivedAt: until.Add(-2 * time.Minute)},
						}
					}
					_ = enc.Encode(ev)
				default:
					t.Errorf("unexpected read: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			after := fixAt.Format(time.RFC3339Nano)
			var out RecoveryVerification
			if strings.HasPrefix(tc.name, "MCP ") {
				grants := &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {
					Project: "shop", ProjectID: prior.ProjectID, Environment: prior.Scope, EnvironmentID: prior.EnvironmentID,
					Apps: map[string]string{bundle.App: prior.AppID},
				}}}
				if tc.name != "MCP denied" {
					grants.RequestReadApps = map[string]string{bundle.App: prior.AppID}
				}
				cs, ctx := connectConfiguredTestServer(t, server, Options{APIBase: server.URL, Token: testToken,
					Environments: grants, AllowedApps: map[string]string{bundle.App: prior.AppID}, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
				args := verifyRecoveryArgs{
					appArgs: appArgs{App: bundle.App, Project: "shop", Environment: bundle.Scope}, Baseline: *bundle.VerificationBaseline, After: after,
				}
				if pinRetry {
					args.After = ""
				}
				result := callTool(t, ctx, cs, "gregale_verify_incident_recovery", args, limitFinalHealth)
				encoded, _ := json.Marshal(result)
				var next *Recovery
				if limitFinalHealth {
					var problem ToolError
					if err := json.Unmarshal(encoded, &problem); err != nil || problem.Code != api.CodeAPIRateLimited ||
						problem.Recovery.AfterSeconds == nil || *problem.Recovery.AfterSeconds != 90 || routeReads.Load() != 1 {
						t.Fatalf("the final-read error lost the retry delay: %v %s", err, encoded)
					}
					next = &problem.Recovery
				} else {
					if err := json.Unmarshal(encoded, &out); err != nil {
						t.Fatalf("decode verification: %v %s", err, encoded)
					}
					next = out.Next
				}
				if pinRetry {
					if tc.name == "MCP fallback pins retry" {
						unconfirmed := args
						unconfirmed.ExpectedRollout = &RecoveryRolloutReference{DeploymentID: "fixed-release"}
						refusal := callTool(t, ctx, cs, "gregale_verify_incident_recovery", unconfirmed, true)
						if string(refusal["code"]) != `"invalid_argument"` {
							t.Fatalf("accepted an unconfirmed rollout: %v", refusal)
						}
					}
					if next == nil || next.Action != "retry_read" || next.Tool != "gregale_verify_incident_recovery" ||
						!next.ReuseInputs || len(next.Arguments) != 1 {
						t.Fatalf("retry did not supply the rollout selector: %s", encoded)
					}
					selector, _ := json.Marshal(next.Arguments["expected_rollout"])
					var rollout RecoveryRolloutReference
					if err := json.Unmarshal(selector, &rollout); err != nil ||
						rollout.DeploymentID != "fixed-release" || !rollout.CompletedAt.Equal(fixAt) {
						t.Fatalf("retry did not pin the confirmed rollout: %v %s", err, selector)
					}
					args.ExpectedRollout = &rollout
					reads := routeReads.Load()
					replaced.Store(true)
					retry := callTool(t, ctx, cs, next.Tool, args, false)
					if string(retry["reason"]) != `"saved_rollout_not_serving"` || routeReads.Load() != reads {
						t.Fatalf("retry measured the replacement rollout: %v", retry)
					}
					if limitFinalHealth {
						return
					}
				}
			} else {
				var err error
				out, err = VerifyIncidentRecovery(t.Context(), api.NewClient(server.URL, testToken), data, after)
				if err != nil {
					t.Fatal(err)
				}
			}
			if out.Verdict != tc.verdict || out.Reason != tc.reason || out.Route == nil || *out.Route != route || out.Baseline.RequestCount != 70 {
				t.Fatalf("unexpected verdict: %+v", out)
			}
			switch tc.name {
			case "temporary route outage", "scoped health rate limit", "extension rate limited":
				if out.RetryAt == nil || out.RetryAt.Sub(out.CheckedAt) < time.Minute {
					t.Fatalf("verification lost Retry-After: reason=%s retry_at=%v", out.Reason, out.RetryAt)
				}
			case "fallback after route measurement", "MCP fallback pins retry":
				if out.CurrentWindow != nil || out.RetryAt == nil ||
					!out.RetryAt.Equal(routeRecoveryWindowEligibleAt(now, api.AppHealthMetricsWindow)) ||
					out.Next == nil || out.Next.Tool != "gregale_verify_incident_recovery" || !out.Next.ReuseInputs {
					t.Fatalf("verification did not discard the old route window and wait for a new one: %+v", out)
				}
			case "unsupported route API":
				if out.RetryAt != nil || out.Next != nil {
					t.Fatalf("unsupported route evidence became retryable: %+v", out)
				}
			}
			if tc.wantRead != (routeReads.Load() == 1) || int(lastRead.Load()) != tc.lastRead {
				t.Fatalf("unexpected route reads: %d, last extension %d", routeReads.Load(), lastRead.Load())
			}
			if tc.reason == "serving_period_unconfirmed" && (out.RetryAt == nil || out.Next == nil || out.Current != nil) {
				t.Fatalf("pending serving window must offer a retry without a measured verdict: %+v", out)
			}
			if tc.wantHandoff != (out.Recovery != nil) || out.Recovery != nil && out.Recovery.Arguments["request_id"] != "row-failing-route" {
				t.Fatalf("wrong request handoff: %+v", out.Recovery)
			}
			if out.FailureSignal != nil {
				t.Fatalf("verification exposed a signal without a usable diagnostic baseline: %+v", out.FailureSignal)
			}
			extension := out.WindowExtension
			if tc.wantStop == "" {
				if extension != nil {
					t.Fatalf("unexpected extension stop: %+v", extension)
				}
			} else if extension == nil || extension.StopReason != tc.wantStop || extension.AttemptedWindowSeconds != tc.lastRead*60 {
				t.Fatalf("wrong extension stop for validated counts: %+v", extension)
			} else if tc.wantStop == RecoveryWindowStopChangeBoundary {
				span := max(tc.lastRead, 5) + 5
				window := time.Duration(span) * time.Minute
				if extension.NextWindowSeconds != span*60 || extension.NextEligibleAt == nil ||
					(out.RetryAt != nil && !out.RetryAt.Before(*extension.NextEligibleAt)) ||
					api.DebugRouteClientWindowEnd(*extension.NextEligibleAt).Add(-window).Before(fixAt) ||
					!api.DebugRouteClientWindowEnd(extension.NextEligibleAt.Add(-time.Nanosecond)).Add(-window).Before(fixAt) {
					t.Fatalf("wrong first eligible wider observation: %+v, normal retry %v", extension, out.RetryAt)
				}
			} else if extension.NextEligibleAt != nil || extension.NextWindowSeconds != 0 {
				t.Fatalf("unexpected wider-window eligibility: %+v", extension)
			}
			if out.Current != nil {
				minutes := tc.wantWindow
				if minutes == 0 {
					minutes = 5
				}
				if out.Current.RequestCount != tc.requests || out.Current.ServerErrors != tc.failures || out.Coverage != "observed_only" ||
					out.CurrentWindow == nil || out.CurrentWindow.End.Sub(out.CurrentWindow.Start) != time.Duration(minutes)*time.Minute ||
					!out.CurrentWindow.End.Equal(out.Current.MetricsAsOf) || out.Current.WindowSeconds != minutes*60 || out.CurrentWindow.Start.Before(fixAt) {
					t.Fatalf("unexpected observed traffic or interval: %+v", out)
				}
			}
		})
	}
}
