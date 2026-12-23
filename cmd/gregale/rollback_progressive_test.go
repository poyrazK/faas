package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestCheckedRollbackProgressiveCLI(t *testing.T) {
	start := time.Now().UTC().Add(-time.Minute)
	id := uuid.NewString()
	base := api.RollbackOperation{
		ID: id, AppID: "app", Scope: "default", TargetDeploymentID: checkTargetID, CurrentDeploymentID: checkCurrentID,
		Status: "preparing", CreatedAt: start, UpdatedAt: start, Progressive: true, VerificationPaths: []string{"/ready"},
		Verification:     &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy()},
		PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "pending"},
		LiveTraffic:      &api.RollbackLiveTraffic{Status: "pending", VerifyLatency: true, MonitorRevision: 3},
	}
	for _, tc := range []struct{ outcome, want string }{
		{"admitted", "Progressive rollback"},
		{"legacy", "did not confirm progressive routing"},
		{"guard_admitted", "Regression guard  scheduled"},
		{"guard_dropped", "did not confirm the regression guard"},
		{"guard_long_admitted", "Fallback traffic window 3m0s"},
		{"guard_long_dropped", "did not confirm the traffic window"},
		{"guard_latency_admitted", "Automatic undo requested for a confirmed p95 budget breach"},
		{"guard_latency_dropped", "did not confirm the latency undo setting"},
		{"guard_restored", "Regression guard  failed · consecutive latency violation · p95 GET /ready"},
		{"dropped", "different rollback"},
		{"skipped", "different rollback"},
		{"restored", "Previous deployment restored"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			polls, posts := 0, 0
			guard := strings.HasPrefix(tc.outcome, "guard_")
			latencyUndo := strings.HasPrefix(tc.outcome, "guard_latency_")
			var window int32
			if strings.HasPrefix(tc.outcome, "guard_long_") {
				window = api.RollbackExtendedTrafficWindowSeconds
			}
			serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				write := json.NewEncoder(w).Encode
				op := base
				op.GuardRegressions = guard && tc.outcome != "guard_dropped"
				op.UndoOnLatencyFailure = latencyUndo && tc.outcome != "guard_latency_dropped"
				if tc.outcome != "guard_long_dropped" {
					op.TrafficWindowSeconds = window
				}
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/apps/shop":
					_ = write(api.AppResponse{ID: "app", Slug: "shop"})
				case "POST /v1/apps/shop/rollback":
					posts++
					var req api.RollbackRequest
					if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Progressive || !req.Verify || !req.VerifyLatency || !req.VerifyLiveTraffic || !req.VerifyBeforeCutover || req.UndoOnLiveTrafficFailure || req.UndoOnHealthFailure {
						t.Errorf("request %+v", req)
					}
					if req.GuardRegressions != guard || req.TrafficWindowSeconds != window || req.UndoOnLatencyFailure != latencyUndo {
						t.Errorf("guard request %+v", req)
					}
					op.Progressive = tc.outcome != "legacy"
					_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: &op})
				case "GET /v1/apps/shop/rollbacks/" + id:
					polls++
					op.Status = "ready"
					op.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &start, CheckedAt: &start, Probes: []api.DatabaseSwitchProbe{{Path: "/ready", CheckedAt: start, Status: api.PromotionServingVerified, ObservedDeploymentID: checkTargetID, HTTPStatus: 204}}}
					op.Stages = []api.RollbackStage{{TrafficPercent: 10, StartedAt: start, Traffic: api.RollbackLiveTraffic{Status: "checking", MonitorRevision: 3, VerifyLatency: true}}}
					if polls > 1 {
						now := time.Now().UTC()
						switch tc.outcome {
						case "dropped":
							op.Progressive = false
						case "skipped":
							op.Status, op.CompletedAt, op.AuditID = "complete", &now, "audit"
						case "restored", "guard_restored":
							op.Status, op.Code = "failed", "rollback_stage_health_failed"
							if tc.outcome == "guard_restored" {
								op.Code = "rollback_stage_latency_regression"
								op.Stages[0].RegressionGuard = &api.RollbackRegressionGuard{
									Status: "failed", Reason: "consecutive_latency_violation", Method: "GET", Path: "/ready", Metric: "p95",
								}
							}
							op.Stages[0].Comparison = &api.RollbackStageComparison{
								Status: "insufficient_evidence", Reason: "insufficient_samples",
								Routes: []api.RollbackRouteComparison{{Method: "GET", Path: "/ready", Windows: []api.RollbackComparisonWindow{{
									Start: start, End: start.Add(time.Minute),
									Target:      api.RollbackComparisonMetrics{Requests: 150, ServerErrors: 3, LatencyRequests: 150, HTTP5xxRatePct: new(2.0), P95LatencyMS: new(450.0)},
									Predecessor: api.RollbackComparisonMetrics{Requests: 3, LatencyRequests: 3},
								}}}},
							}
							op.Restoration = &api.RollbackRouting{Generation: 4, Status: "awaiting_gateways", ExpectedGateways: 2, AcknowledgedGateways: 1}
							if polls > 2 {
								op.Restoration.Status, op.Restoration.AcknowledgedGateways, op.Restoration.AppliedAt = "applied", 2, &now
								op.Stages[0].RestoredAt = &now
							}
						}
					}
					_ = write(op)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
			})
			args := []string{"rollback", "shop", "--to", checkTargetID, "--expected-current", checkCurrentID, "--progressive", "--poll-interval", "1ms", "--timeout", "3s"}
			admitted := tc.outcome == "admitted" || tc.outcome == "guard_admitted" || tc.outcome == "guard_long_admitted" || tc.outcome == "guard_latency_admitted"
			if guard {
				args = append(args, "--guard-regressions")
			}
			if window != 0 {
				args = append(args, "--traffic-window", "3m")
			}
			if latencyUndo {
				args = append(args, "--undo-on-latency-failure")
			}
			if !admitted {
				args = append(args, "--wait")
			}
			code, out, stderr := runSwitchCLI(t, serve, args...)
			if tc.outcome == "restored" && strings.Count(stderr, "at 10%. Checking health") != 1 {
				t.Fatalf("expected one stage update, got %s", stderr)
			}
			if tc.outcome == "restored" && (polls != 3 || !strings.Contains(stderr, "Waiting for gateways to restore")) {
				t.Fatalf("returned before gateway confirmation after %d polls: %s", polls, stderr)
			}
			if tc.outcome == "restored" && (!strings.Contains(out, "target 5xx 2.00% (3/150), p95 450.0 ms (150 eligible)") ||
				!strings.Contains(out, "predecessor 5xx unavailable (0/3), p95 unavailable (3 eligible)")) {
				t.Fatalf("missing comparison evidence in %s", out)
			}
			if (code == 0) != admitted || posts != 1 || !strings.Contains(out+stderr, tc.want) {
				t.Fatalf("exit %d (%d posts) %s %s", code, posts, out, stderr)
			}
		})
	}
	t.Run("requires progressive", func(t *testing.T) {
		code, _, stderr := runSwitchCLI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}), "rollback", "shop", "--last-healthy", "--guard-regressions")
		if code == 0 || !strings.Contains(stderr, "--guard-regressions requires --progressive") {
			t.Fatalf("exit %d: %s", code, stderr)
		}
	})
	t.Run("latency undo requires a guard", func(t *testing.T) {
		code, _, stderr := runSwitchCLI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}), "rollback", "shop", "--last-healthy", "--progressive", "--undo-on-latency-failure")
		if code == 0 || !strings.Contains(stderr, "--undo-on-latency-failure requires --progressive and --guard-regressions") {
			t.Fatalf("exit %d: %s", code, stderr)
		}
	})
}
