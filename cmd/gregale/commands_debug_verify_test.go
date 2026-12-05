package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestWaitDebugVerification(t *testing.T) {
	t.Run("stale plan stops later polls", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			stale := false
			guard := debugIncidentContinuationCheck(func(_, _ string) (int, bool) { return 1, stale }).guard("capture", "report")
			var liveChecks int
			_, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				if err := guard(); err != nil {
					return mcpmanagement.RecoveryVerification{}, err
				}
				liveChecks++
				stale = true
				return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "post_change_window_pending"}, nil
			}, time.Second, io.Discard)
			if code, stop := debugIncidentPlanStopCode(err); !stop || code != 1 || liveChecks != 1 {
				t.Fatalf("stale continuation made %d live checks: %v", liveChecks, err)
			}
		})
	})
	t.Run("eligible time and decisive result", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			next := time.Now().Add(8 * time.Second)
			calls := 0
			check := func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				if calls == 1 {
					return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "post_change_window_pending",
						Summary: "The first window is pending.", RetryAt: &next}, nil
				}
				if !time.Now().Equal(next) {
					t.Errorf("second check started at %v, want %v", time.Now(), next)
				}
				return mcpmanagement.RecoveryVerification{Verdict: "still_failing"}, nil
			}
			var progress bytes.Buffer
			out, _, err := waitDebugVerification(ctx, check, time.Hour, &progress)
			if err != nil || out == nil || out.Verdict != "still_failing" || calls != 2 ||
				!strings.Contains(progress.String(), "The first window is pending.") || !strings.Contains(progress.String(), next.Format(time.RFC3339)) {
				t.Fatalf("wait result %+v, calls %d, progress %q, error %v", out, calls, progress.String(), err)
			}
		})
	})
	t.Run("temporary evidence result is retryable", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := time.Now().Add(90 * time.Second)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			calls := 0
			out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				if calls == 1 {
					return mcpmanagement.RecoveryVerification{
						Verdict: "inconclusive", Reason: "route_evidence_temporarily_unavailable", RetryAt: &next,
					}, nil
				}
				if !time.Now().Equal(next) {
					t.Errorf("checked at %s, want %s", time.Now(), next)
				}
				return mcpmanagement.RecoveryVerification{Verdict: "recovered"}, nil
			}, debugVerifyPollInterval, io.Discard)
			if err != nil || out == nil || out.Verdict != "recovered" || calls != 2 {
				t.Fatalf("checks=%d result=%+v err=%v", calls, out, err)
			}
		})
	})
	temporaryProblem := api.ErrCapacity("fixture verification metadata read")
	temporaryProblem.RetryAfterSeconds = new(int64(10))
	temporary := &api.APIError{Problem: *temporaryProblem}
	denied := &api.APIError{Problem: *api.NewProblem(http.StatusForbidden, "scope_denied", "Forbidden", "fixture")}
	for _, tc := range []struct {
		name     string
		budget   time.Duration
		readErr  error
		wantErr  error
		verdict  string
		attempts int
	}{
		{"retries with server backoff", time.Minute, temporary, nil, "recovered", 3},
		{"retains the last verification at deadline", 5 * time.Second, temporary, context.DeadlineExceeded, "inconclusive", 2},
		{"stops on denied access", time.Minute, denied, denied, "inconclusive", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				next := start.Add(11 * time.Second)
				ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
				defer cancel()
				calls := 0
				out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
					calls++
					switch calls {
					case 1:
						return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "post_change_window_pending", CheckedAt: start}, nil
					case 2:
						return mcpmanagement.RecoveryVerification{}, tc.readErr
					default:
						if !time.Now().Equal(next) {
							t.Errorf("retried at %s, want %s", time.Now(), next)
						}
						return mcpmanagement.RecoveryVerification{Verdict: "recovered"}, nil
					}
				}, time.Second, io.Discard)
				if !errors.Is(err, tc.wantErr) || out == nil || out.Verdict != tc.verdict || calls != tc.attempts {
					t.Fatalf("checks=%d result=%+v err=%v", calls, out, err)
				}
				if errors.Is(tc.wantErr, context.DeadlineExceeded) && (out.RetryAt == nil || !out.RetryAt.Equal(next) || !out.CheckedAt.Equal(start)) {
					t.Fatalf("lost the completed check or retry time: %+v", out)
				}
			})
		})
	}
	t.Run("wider-window eligibility keeps the regular retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			retry := time.Now().Add(8 * time.Second)
			widerAt := time.Now().Add(2 * time.Minute)
			calls := 0
			var progress bytes.Buffer
			out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				if calls > 1 {
					return mcpmanagement.RecoveryVerification{Verdict: "recovered"}, nil
				}
				return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "insufficient_traffic", Summary: "Waiting for requests.", RetryAt: &retry,
					WindowExtension: &mcpmanagement.RecoveryWindowExtension{StopReason: mcpmanagement.RecoveryWindowStopChangeBoundary,
						NextWindowSeconds: 600, NextEligibleAt: &widerAt}}, nil
			}, time.Hour, &progress)
			if err != nil || out == nil || out.Verdict != "recovered" || calls != 2 || !time.Now().Equal(retry) ||
				!strings.Contains(progress.String(), "A 10-minute post-change window first becomes eligible at "+widerAt.Format(time.RFC3339)) ||
				!strings.Contains(progress.String(), "Next check at "+retry.Format(time.RFC3339)) {
				t.Fatalf("wider eligibility changed polling or was lost: %+v, calls %d, progress %q, error %v", out, calls, progress.String(), err)
			}
		})
	})
	t.Run("deadline keeps latest and bounds reads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			calls := 0
			check := func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				if calls == 3 {
					<-ctx.Done()
					return mcpmanagement.RecoveryVerification{}, ctx.Err()
				}
				return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "insufficient_traffic",
					Summary: "Waiting for requests.", CheckedAt: time.Now()}, nil
			}
			start := time.Now()
			var progress bytes.Buffer
			out, _, err := waitDebugVerification(ctx, check, 10*time.Second, &progress)
			if !errors.Is(err, context.DeadlineExceeded) || out == nil || out.Reason != "insufficient_traffic" ||
				!out.CheckedAt.Equal(start.Add(10*time.Second)) || calls != 3 || time.Since(start) != 25*time.Second ||
				strings.Count(progress.String(), "Waiting for requests.") != 1 {
				t.Fatalf("wait result %+v, calls %d, progress %q, error %v", out, calls, progress.String(), err)
			}
		})
	})
	t.Run("deadline before first observation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			out, _, err := waitDebugVerification(ctx, func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
				<-ctx.Done()
				return mcpmanagement.RecoveryVerification{}, ctx.Err()
			}, time.Minute, io.Discard)
			if out != nil || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("wait result %+v, error %v", out, err)
			}
		})
	})
	t.Run("deadline keeps the fallback after a temporary read failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := time.Now().Add(debugVerifyPollInterval)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, retryAt, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				return mcpmanagement.RecoveryVerification{}, &api.APIError{Problem: *api.ErrCapacity("fixture")}
			}, debugVerifyPollInterval, io.Discard)
			if out != nil || !errors.Is(err, context.DeadlineExceeded) || !retryAt.Equal(next) {
				t.Fatalf("result=%+v retry=%v error=%v, want saved retry %s", out, retryAt, err, next)
			}
		})
	})
	t.Run("deadline keeps the fallback from incomplete scoped health", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := time.Now().Add(debugVerifyPollInterval)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "health_unavailable"}, nil
			}, debugVerifyPollInterval, io.Discard)
			if !errors.Is(err, context.DeadlineExceeded) || out == nil || out.RetryAt == nil || !out.RetryAt.Equal(next) {
				t.Fatalf("result=%+v error=%v, want saved retry %s", out, err, next)
			}
		})
	})
	t.Run("rate limit at the deadline updates the saved verification", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			deadline := start.Add(2 * time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
			problem.RetryAfterSeconds = new(int64(90))
			out, retryAt, err := waitDebugVerification(ctx, func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
				if time.Now().Equal(start) {
					return mcpmanagement.RecoveryVerification{
						Verdict: "inconclusive", Reason: "health_unavailable", CheckedAt: start,
					}, nil
				}
				<-ctx.Done()
				return mcpmanagement.RecoveryVerification{}, &api.APIError{Problem: *problem}
			}, time.Second, io.Discard)
			want := deadline.Add(90 * time.Second)
			if !errors.Is(err, context.DeadlineExceeded) || !retryAt.Equal(want) || out == nil ||
				out.RetryAt == nil || !out.RetryAt.Equal(want) || !out.CheckedAt.Equal(start) {
				t.Fatalf("result=%+v retry=%v error=%v, want saved retry %s", out, retryAt, err, want)
			}
		})
	})
	t.Run("keeps only the retry time from a structured reply at deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			deadline := time.Now().Add(time.Second)
			want := deadline.Add(90 * time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			out, retryAt, err := waitDebugVerification(ctx, func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
				<-ctx.Done()
				return mcpmanagement.RecoveryVerification{
					Verdict: "inconclusive", Reason: "health_unavailable", RetryAt: &want,
				}, nil
			}, debugVerifyPollInterval, io.Discard)
			if out != nil || !errors.Is(err, context.DeadlineExceeded) || !retryAt.Equal(want) {
				t.Fatalf("verification=%+v retry=%v error=%v, want saved retry %s", out, retryAt, err, want)
			}
		})
	})
	t.Run("terminal refusal at the deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			denied := &api.APIError{Problem: *api.NewProblem(http.StatusForbidden, "http_error", "Read denied", "fixture")}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got, retryAt, err := waitDebugVerification(ctx, func(ctx context.Context) (mcpmanagement.RecoveryVerification, error) {
				<-ctx.Done()
				return mcpmanagement.RecoveryVerification{}, denied
			}, time.Minute, io.Discard)
			if got != nil || !retryAt.IsZero() || !errors.Is(err, denied) {
				t.Fatalf("verification=%+v retry=%v error=%v, want explicit refusal", got, retryAt, err)
			}
		})
	})
	t.Run("terminal refusal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			start := time.Now()
			for _, reason := range []string{"route_access_denied", "change_time_unavailable", "route_evidence_unavailable", "request_plan_restricted",
				"rollback_failed", "rollback_target_not_serving", "rollback_completion_unverified",
				"startup_baseline_unavailable", "insufficient_startup_baseline_traffic", "startup_evidence_unavailable"} {
				calls := 0
				out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
					calls++
					return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: reason}, nil
				}, time.Second, io.Discard)
				if err != nil || out == nil || out.Reason != reason || calls != 1 || !time.Now().Equal(start) {
					t.Fatalf("polled after terminal reason %q: %+v, calls %d, error %v", reason, out, calls, err)
				}
			}
		})
	})
	t.Run("waits for rollback completion and then telemetry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			start := time.Now()
			nextStatus := start.Add(30 * time.Second)
			nextWindow := nextStatus.Add(5*time.Minute + 30*time.Second)
			var progress bytes.Buffer
			calls := 0
			out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				switch calls {
				case 1:
					return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "rollback_pending",
						Summary: "Waiting for rollback completion.", RetryAt: &nextStatus}, nil
				case 2:
					if !time.Now().Equal(nextStatus) {
						t.Errorf("rollback status checked at %v, want %v", time.Now(), nextStatus)
					}
					return mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "post_change_window_pending",
						Summary: "Waiting for the post-rollback window.", RetryAt: &nextWindow}, nil
				default:
					return mcpmanagement.RecoveryVerification{Verdict: "recovered"}, nil
				}
			}, time.Minute, &progress)
			if err != nil || out == nil || out.Verdict != "recovered" || calls != 3 || !time.Now().Equal(nextWindow) ||
				!strings.Contains(progress.String(), "Waiting for rollback completion.") ||
				!strings.Contains(progress.String(), "Waiting for the post-rollback window.") {
				t.Fatalf("wait result %+v, calls %d, progress %q, error %v", out, calls, progress.String(), err)
			}
		})
	})
	t.Run("selected startup group waits while route is recovered", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			next := time.Now().Add(8 * time.Second)
			calls := 0
			var progress bytes.Buffer
			out, _, err := waitDebugVerification(ctx, func(context.Context) (mcpmanagement.RecoveryVerification, error) {
				calls++
				out := mcpmanagement.RecoveryVerification{StartupGroup: "cold-start",
					Latency: &mcpmanagement.RecoveryLatencyVerification{RouteVerdict: "recovered"}}
				if calls == 1 {
					out.Verdict, out.Reason, out.Summary = "inconclusive", "insufficient_traffic", "Waiting for cold-start requests."
					out.RetryAt = &next
					return out, nil
				}
				out.Verdict = "still_failing"
				return out, nil
			}, time.Hour, &progress)
			if err != nil || out == nil || out.Verdict != "still_failing" || calls != 2 || !time.Now().Equal(next) ||
				!strings.Contains(progress.String(), "Waiting for cold-start requests.") {
				t.Fatalf("wait result %+v, calls %d, progress %q, error %v", out, calls, progress.String(), err)
			}
		})
	})
}

func TestCmdDebugVerifyQuietStaging(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	health := func(at time.Time, deployment string, count, failures int64) api.AppHealthResponse {
		return api.AppHealthResponse{AppID: "app-one", ProjectID: "project-one", EnvironmentID: "stage-one",
			Scope: "staging", Status: "healthy", Phase: "idle", EvaluatedAt: at.Format(time.RFC3339Nano), ValidForSeconds: 120,
			MetricsAsOf: at.Format(time.RFC3339Nano), ServingDeploymentIDs: []string{deployment},
			Requests: &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{deployment},
				WindowSeconds: 300, RequestCount: count, ServerErrors: failures}}
	}
	before := now.Add(-25 * time.Minute)
	bundle, err := json.Marshal(map[string]any{
		"schema_version": "gregale.debug.scoped-incident/v1", "app": "checkout",
		"app_id": "app-one", "project_id": "project-one", "environment_id": "stage-one", "scope": "staging",
		"triage": map[string]any{"code": "request_errors"},
		"health": map[string]any{"status": "ok", "read_finished_at": before.Format(time.RFC3339Nano),
			"result": health(before, "old-release", 100, 20)},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir) // The incident itself supplies the app and environment.
	filename := filepath.Join(dir, "incident snapshot.json")
	if err := os.WriteFile(filename, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	const rollbackID = "6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41"
	rollbackCompleted := now.Add(-12 * time.Minute)
	for _, tc := range []struct {
		name, verdict, reason string
		count, failures       int64
		exit                  int
		rollbackStatus        string
	}{
		{"idle", "inconclusive", "insufficient_traffic", 0, 0, 2, ""},
		{"observed recovery", "recovered", "http_5xx_below_threshold", 100, 1, 0, ""},
		{"serving release changes during verification", "inconclusive", "serving_releases_changed", 100, 1, 2, ""},
		{"still failing", "still_failing", "http_5xx_threshold_met", 100, 10, 1, ""},
		{"completed rollback", "recovered", "http_5xx_below_threshold", 100, 1, 0, "complete"},
		{"pending rollback", "inconclusive", "rollback_pending", 100, 1, 2, "preparing"},
		{"failed rollback", "inconclusive", "rollback_failed", 100, 1, 2, "failed"},
		{"replaced rollback target", "inconclusive", "rollback_target_not_serving", 100, 1, 2, "complete"},
		{"completed rollback with sparse traffic", "inconclusive", "insufficient_traffic", 12, 0, 2, "complete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var replaced, recovered atomic.Bool
			var reads atomic.Int32
			var servingReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != http.MethodGet {
					t.Errorf("verification attempted a mutation: %s", r.Method)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
				case "/v1/apps/checkout/health":
					if r.URL.Query().Get("environment") != "staging" {
						t.Errorf("expected the file's staging scope: %s", r.URL)
					}
					serving := "new-release"
					if tc.reason == "rollback_target_not_serving" || replaced.Load() ||
						(tc.reason == "serving_releases_changed" && servingReads.Load() > 0) {
						serving = "replacement-release"
					}
					count, failures := tc.count, tc.failures
					if recovered.Load() {
						count, failures = 100, 1
					}
					_ = enc.Encode(health(time.Now().UTC(), serving, count, failures))
				case "/v1/apps/checkout/rollbacks/" + rollbackID:
					op := api.RollbackOperation{ID: rollbackID, AppID: "app-one", Scope: "staging",
						TargetDeploymentID: "new-release", CurrentDeploymentID: "old-release",
						Status: tc.rollbackStatus, CreatedAt: rollbackCompleted.Add(-time.Minute)}
					if tc.rollbackStatus == "complete" {
						op.AuditID, op.CompletedAt = "42", &rollbackCompleted
					}
					_ = enc.Encode(op)
				case "/v1/deployments/new-release":
					servingReads.Add(1)
					completed := now.Add(-12 * time.Minute)
					_ = enc.Encode(api.DeploymentResponse{ID: "new-release", AppID: "app-one", Scope: "staging", Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &completed, PromotedAt: &completed})
				default:
					t.Errorf("unexpected verification request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			old := osStdout
			osStdout = &stdout
			t.Cleanup(func() { osStdout = old })

			reportPath := filepath.Join(t.TempDir(), "recovery.json")
			args := []string{"--json", "debug", "verify", "--from", filename, "--output", reportPath}
			if tc.rollbackStatus != "" {
				args = append(args, "--rollback-operation", rollbackID)
			}
			wantTimedOut := tc.name == "idle"
			if wantTimedOut {
				args = append(args, "--wait", "1s")
			}
			exit := Run(args)
			var out debugVerificationReport
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || exit != tc.exit ||
				out.RecoveryVerification == nil || out.Verdict != tc.verdict || out.Reason != tc.reason ||
				out.SavedReport != reportPath ||
				out.Scope != "staging" || out.WaitTimedOut != wantTimedOut || out.IncidentSHA256 != debugVerificationIncidentDigest(bundle) {
				t.Fatalf("verify exit=%d, decode=%v, output=%s", exit, err, stdout.String())
			}
			if tc.rollbackStatus != "" && (out.RollbackOperation == nil || out.RollbackOperation.ID != rollbackID ||
				out.RollbackOperation.Status != tc.rollbackStatus) {
				t.Fatalf("incorrect rollback operation: %s", stdout.String())
			}
			if tc.rollbackStatus != "" {
				var wantServingReads int32
				if tc.rollbackStatus == "complete" && tc.reason != "rollback_target_not_serving" {
					wantServingReads = 1
					if tc.verdict != "inconclusive" {
						wantServingReads++
					}
				}
				if got := servingReads.Load(); got != wantServingReads {
					t.Fatalf("read the rollback target deployment %d times, want %d", got, wantServingReads)
				}
			}
			var wantNext string
			switch tc.reason {
			case "insufficient_traffic":
				wantNext = "debug verify --from " + recoveryArgument(filename)
				if tc.rollbackStatus != "" {
					wantNext += " --rollback-operation " + rollbackID
				}
			case "rollback_failed":
				wantNext = "rollback status --operation " + rollbackID + " -- checkout"
			case "rollback_target_not_serving":
				wantNext = "debug status --environment staging -- checkout"
			case "serving_releases_changed":
				wantNext = "--resume " + recoveryArgument(reportPath) + " --save-next"
			}
			if (out.NextCommand == "") != (wantNext == "") || wantNext != "" && !strings.Contains(out.NextCommand, wantNext) {
				t.Fatalf("wrong follow-up command: %s", stdout.String())
			}
			info, err := os.Stat(reportPath)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("expected a private report, got %v, error %v", info, err)
			}
			saved, err := os.ReadFile(reportPath)
			if err != nil {
				t.Fatal(err)
			}
			out.NextCommand = ""
			out.SavedReport = ""
			var want bytes.Buffer
			if err := writeJSONTo(&want, out); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(saved, want.Bytes()) {
				t.Fatalf("saved report differs from the verdict and evidence: %s", saved)
			}
			if tc.name == "idle" {
				if out.Resume == nil || out.Resume.Rollout == nil || out.Resume.Rollout.DeploymentID != "new-release" {
					t.Fatalf("saved report lost the detected rollout: %s", saved)
				}
				replaced.Store(true)
				stdout.Reset()
				resumeArgs := []string{"--json", "debug", "verify", "--from", filename, "--resume", reportPath}
				exit := Run(resumeArgs)
				var resumed debugVerificationReport
				if err := json.Unmarshal(stdout.Bytes(), &resumed); err != nil || exit != 2 || resumed.RecoveryVerification == nil ||
					resumed.Reason != "saved_rollout_not_serving" || resumed.Current != nil {
					t.Fatalf("resume followed a replacement rollout: exit=%d error=%v output=%s", exit, err, &stdout)
				}
				replaced.Store(false)
				recovered.Store(true)
				stdout.Reset()
				retryPath := filepath.Join(filepath.Dir(reportPath), "retry.json")
				if exit := Run(append(resumeArgs, "--output", retryPath)); exit != 0 {
					t.Fatalf("resume did not find recovery: exit=%d output=%s", exit, &stdout)
				}
				resumed, err = readDebugVerificationReport(retryPath)
				if err != nil || resumed.Change == nil || resumed.Change.DeploymentID != "new-release" ||
					resumed.Verdict != "recovered" || !resumed.CheckedAt.After(out.CheckedAt) {
					t.Fatalf("fresh report lost the original rollout or new verdict: %+v, error=%v", resumed, err)
				}
				out.RetryAt = new(time.Now().Add(time.Hour).UTC())
				out.WaitTimedOut = false
				pending := filepath.Join(filepath.Dir(reportPath), "pending.json")
				if err := writeDebugVerificationReport(pending, out); err != nil {
					t.Fatal(err)
				}
				readsBefore := reads.Load()
				stdout.Reset()
				deadlinePath := filepath.Join(filepath.Dir(reportPath), "deadline.json")
				if exit := Run([]string{"--json", "debug", "verify", "--from", filename, "--resume", pending, "--wait", "1ns", "--output", deadlinePath}); exit != 2 ||
					reads.Load() != readsBefore {
					t.Fatalf("resume checked before the saved retry time: exit=%d output=%s", exit, &stdout)
				}
				retained, err := readDebugVerificationReport(deadlinePath)
				if err != nil || !retained.WaitTimedOut || !retained.CheckedAt.Equal(out.CheckedAt) || retained.RetryAt == nil ||
					!retained.RetryAt.Equal(*out.RetryAt) || retained.Resume == nil {
					t.Fatalf("short resume lost the prior check: %+v, error=%v", retained, err)
				}
				stdout.Reset()
				if exit := Run([]string{"--json", "debug", "verify", "--from", filename, "--resume", pending}); exit != 2 ||
					reads.Load() != readsBefore || strings.Contains(stdout.String(), "wait_timed_out") {
					t.Fatalf("resume without a wait changed the pending result: exit=%d output=%s", exit, &stdout)
				}
			}
			server.Close()
			t.Setenv("FAAS_TOKEN", "")
			stdout.Reset()
			if exit := Run([]string{"--json", "debug", "verify", "--report", reportPath}); exit != tc.exit || !bytes.Equal(saved, stdout.Bytes()) {
				t.Fatalf("offline verify exit=%d, output=%s", exit, stdout.String())
			}
			if tc.reason == "serving_releases_changed" {
				if out.Current != nil || out.Change != nil || servingReads.Load() != 1 ||
					!slices.Equal(out.ServingDeploymentIDs, []string{"replacement-release"}) {
					t.Fatalf("saved verification retained superseded release evidence: %s", saved)
				}
				if out.RetryAt == nil || out.Resume == nil || out.Resume.Rollout == nil ||
					out.Resume.Rollout.DeploymentID != "new-release" || !out.Resume.Rollout.CompletedAt.Equal(rollbackCompleted) {
					t.Fatalf("saved verification lost the original rollout for retry: %s", saved)
				}
				return
			}
			if tc.reason == "rollback_failed" || tc.reason == "rollback_target_not_serving" {
				if out.Current != nil {
					t.Fatalf("terminal rollback result contains post-change traffic: %s", stdout.String())
				}
				return
			}
			if tc.rollbackStatus == "preparing" {
				if out.Change != nil || out.Current != nil || out.RetryAt == nil {
					t.Fatalf("pending rollback was treated as complete: %s", stdout.String())
				}
				return
			}
			if tc.rollbackStatus == "complete" && (out.Change == nil || out.Change.Basis != "rollback_completed" ||
				out.Change.DeploymentID != "new-release" || !out.Change.At.Equal(rollbackCompleted)) {
				t.Fatalf("incorrect rollback completion: %s", stdout.String())
			}
			if out.Current == nil || out.Current.RequestCount != tc.count || out.Baseline.RequestCount != 100 ||
				(tc.count == 0 && out.Current.ErrorRatePct != nil) {
				t.Fatalf("incorrect observation: %s", stdout.String())
			}
		})
	}

	for _, tc := range []struct {
		name, limitedPath, reason, flag, value string
		limitFinalHealth                       bool
	}{
		{"serving", "/v1/deployments/new-release", "serving_period_unconfirmed", "--after", rollbackCompleted.Format(time.RFC3339Nano), false},
		{"initial app lookup", "/v1/apps/checkout", "health_unavailable", "--after", rollbackCompleted.Format(time.RFC3339Nano), false},
		{"health", "/v1/apps/checkout/health", "health_unavailable", "--after", rollbackCompleted.Format(time.RFC3339Nano), false},
		{"final health", "/v1/apps/checkout/health", "health_unavailable", "--after", rollbackCompleted.Format(time.RFC3339Nano), true},
		{"rollback", "/v1/apps/checkout/rollbacks/" + rollbackID, "rollback_operation_unavailable", "--rollback-operation", rollbackID, false},
	} {
		t.Run("first saved report honors the "+tc.name+" cooldown", func(t *testing.T) {
			var limitedReads, servingReads, totalReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				totalReads.Add(1)
				path := r.URL.Path
				switch {
				case path == tc.limitedPath && (!tc.limitFinalHealth || servingReads.Load() > 0):
					limitedReads.Add(1)
					problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
					api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
				case path == "/v1/apps/checkout":
					_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
				case path == "/v1/apps/checkout/health":
					_ = json.NewEncoder(w).Encode(health(time.Now().UTC(), "new-release", 100, 0))
				case path == "/v1/deployments/new-release" && tc.limitFinalHealth:
					servingReads.Add(1)
					_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "new-release", AppID: "app-one", Scope: "staging", Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &rollbackCompleted, PromotedAt: &rollbackCompleted})
				default:
					t.Errorf("unexpected verification request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			old := osStdout
			osStdout = &stdout
			t.Cleanup(func() { osStdout = old })

			reportPath := filepath.Join(t.TempDir(), "first check.json")
			args := []string{"--json", "debug", "verify", "--from", filename}
			start := time.Now()
			code := Run(append(args, tc.flag, tc.value, "--output", reportPath))
			var report debugVerificationReport
			want := "gregale --json debug verify --from " + recoveryArgument(filename) + " --resume " + recoveryArgument(reportPath) + " --save-next"
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || code != 2 || limitedReads.Load() != 1 ||
				report.Reason != tc.reason || report.RetryAt == nil || report.RetryAt.Sub(start) < 90*time.Second ||
				report.NextCommand != want || report.SavedReport != reportPath {
				t.Fatalf("first verification lost its saved retry command: exit=%d reads=%d decode=%v output=%s", code, limitedReads.Load(), err, &stdout)
			}
			if tc.flag == "--rollback-operation" && (report.Resume == nil || report.Resume.RollbackOperationID != rollbackID) {
				t.Fatalf("resume lost the rollback operation: %s", &stdout)
			}
			if tc.limitFinalHealth || tc.limitedPath == "/v1/apps/checkout" {
				saved, err := readDebugVerificationReport(reportPath)
				if err != nil || saved.Resume == nil || saved.Resume.After == nil || !saved.Resume.After.Equal(rollbackCompleted) ||
					saved.Verdict != "inconclusive" || saved.Current != nil || saved.RetryAt == nil || !saved.RetryAt.Equal(*report.RetryAt) {
					t.Fatalf("rate-limited read did not save a resumable check: error=%v report=%+v", err, saved)
				}
			}

			readsBeforeResume := totalReads.Load()
			stdout.Reset()
			code = Run(append(args, "--resume", reportPath, "--save-next"))
			var deferred debugVerificationReport
			if err := json.Unmarshal(stdout.Bytes(), &deferred); err != nil || code != 2 || totalReads.Load() != readsBeforeResume ||
				deferred.RetryAt == nil || !deferred.RetryAt.Equal(*report.RetryAt) || deferred.SavedReport != "" {
				t.Fatalf("next command checked before the cooldown: exit=%d reads=%d decode=%v output=%s", code, totalReads.Load()-readsBeforeResume, err, &stdout)
			}
		})
	}

	t.Run("timeout before a check completes", func(t *testing.T) {
		t.Setenv("FAAS_API", "http://127.0.0.1:1")
		t.Setenv("FAAS_TOKEN", "fp_live_test")
		var stdout bytes.Buffer
		old := osStdout
		osStdout = &stdout
		t.Cleanup(func() { osStdout = old })
		reportPath := filepath.Join(t.TempDir(), "recovery.json")
		args := []string{"--json", "debug", "verify", "--from", filename, "--wait", "1ns", "--output", reportPath}
		if exit := Run(args); exit != 2 {
			t.Fatalf("verify exit=%d, output=%s", exit, stdout.String())
		}
		var report debugVerificationReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.RecoveryVerification == nil ||
			report.Verdict != "inconclusive" || report.Reason != debugVerifyWaitExpired || !report.WaitTimedOut {
			t.Fatalf("invalid timeout report: %v, %s", err, stdout.String())
		}
		stdout.Reset()
		if exit := Run([]string{"debug", "verify", "--report", reportPath}); exit != 2 ||
			!strings.Contains(stdout.String(), "The wait expired before a verification check completed.") {
			t.Fatalf("offline verify exit=%d, output=%s", exit, stdout.String())
		}
	})
}

func TestCmdDebugVerifySaveOnFailure(t *testing.T) {
	const previousID = "00000000-0000-4000-8000-000000000570"
	const targetID = "00000000-0000-4000-8000-000000000571"
	const requestID = "replacement-request"
	now := time.Now().UTC().Truncate(time.Second)
	baselineAt, completedAt := now.Add(-20*time.Minute), now.Add(-10*time.Minute)
	health := func(at time.Time, id string, failures int64) api.AppHealthResponse {
		return api.AppHealthResponse{
			AppID: "app-one", ProjectID: "project-one", EnvironmentID: "stage-one", Scope: "staging",
			Status: "degraded", Phase: "serving", EvaluatedAt: at.Format(time.RFC3339Nano),
			MetricsAsOf: at.Format(time.RFC3339Nano), ValidForSeconds: 120, ServingDeploymentIDs: []string{id},
			Requests: &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{id},
				WindowSeconds: 300, RequestCount: 100, ServerErrors: failures},
			Triage: &api.AppHealthTriage{Code: api.AppHealthTriageRequestErrors,
				Next: &api.AppHealthNextAction{Kind: api.AppHealthInspectRequest, DeploymentID: id, RequestID: requestID}},
		}
	}
	original := health(baselineAt, "baseline-release", 20)
	bundle, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "app": "checkout",
		"generated_at": baselineAt, "status": "ok",
		"app_id": original.AppID, "project_id": original.ProjectID, "environment_id": original.EnvironmentID, "scope": original.Scope,
		"triage": map[string]any{"code": "request_errors"},
		"health": map[string]any{"status": "ok", "read_finished_at": baselineAt.Format(time.RFC3339Nano), "result": original},
	})
	if err != nil {
		t.Fatal(err)
	}
	digest := debugVerificationIncidentDigest(bundle)
	for _, tc := range []struct {
		name, collection                                                  string
		optIn, requestExpired, accessDenied, recovered, followReplacement bool
		recordProgress                                                    bool
	}{
		{name: "without opt-in"},
		{name: "saves both reads and records failed verification progress", optIn: true, collection: "available", recordProgress: true},
		{name: "saves the diff when the request expires", optIn: true, requestExpired: true, collection: "partial"},
		{name: "preserves the verdict on collection failure", optIn: true, accessDenied: true, collection: "unavailable"},
		{name: "records recovered verification progress", optIn: true, recovered: true, recordProgress: true},
		{name: "guarded continuation follows the replacement and saves evidence", optIn: true, followReplacement: true, collection: "available"},
		{name: "continuation preserves failure when evidence access is denied", optIn: true, followReplacement: true, accessDenied: true, collection: "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := openDebugIncidentDirectory(filepath.Join(t.TempDir(), "incident"), true)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dir.root.Close() }()
			if err := writeNewDebugArtifact(dir.root, debugIncidentBundleName, bundle); err != nil {
				t.Fatal(err)
			}
			baseline, err := mcpmanagement.ScopedIncidentRecoveryBaseline(bundle)
			if err != nil {
				t.Fatal(err)
			}
			seed := newDebugVerificationReport(baseline, false, "")
			seed.Verdict, seed.Reason, seed.Summary = "inconclusive", "rollout_pending", "Waiting for the replacement rollout."
			seed.CheckedAt, seed.IncidentSHA256 = completedAt, digest
			seed.Resume = &debugVerificationResume{IncidentSHA256: digest, Rollout: &mcpmanagement.RecoveryRolloutReference{DeploymentID: targetID}}
			seed.VerificationTarget = &debugVerificationTarget{DeploymentID: targetID, ReplacementOf: previousID}
			if tc.followReplacement {
				seed.Reason, seed.Summary = "saved_rollout_not_serving", "The previous rollout stopped serving."
				seed.Resume.Rollout.DeploymentID = previousID
				seed.VerificationTarget = &debugVerificationTarget{DeploymentID: previousID}
				seed.RolloutReplacement = &mcpmanagement.RecoveryRolloutReplacement{
					PreviousDeploymentID: previousID, CandidateDeploymentIDs: []string{targetID},
				}
			}
			if _, err := dir.appendReport(seed); err != nil {
				t.Fatal(err)
			}
			var reads, evidenceReads atomic.Int32
			assertSaved := func() {
				report, err := dir.latestReport(digest)
				if err != nil || report.Verdict != "still_failing" || report.Change == nil || report.Change.DeploymentID != targetID {
					t.Errorf("read evidence before saving the exact failed report: %+v %v", report, err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.Method != http.MethodGet {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					if tc.accessDenied {
						if latest, err := dir.latestReport(digest); err == nil && latest.Verdict == "still_failing" {
							api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "scope_denied", "Forbidden", "evidence access denied"))
							return
						}
					}
					_ = enc.Encode(api.AppResponse{ID: original.AppID, Slug: "checkout", ProjectID: original.ProjectID})
				case "/v1/apps/checkout/health":
					if r.URL.Query().Get("environment") != original.Scope {
						t.Errorf("expected staged health: %s", r.URL)
					}
					failures := int64(20)
					if tc.recovered {
						failures = 0
					}
					_ = enc.Encode(health(now, targetID, failures))
				case "/v1/deployments/" + targetID:
					_ = enc.Encode(api.DeploymentResponse{ID: targetID, AppID: original.AppID, Scope: original.Scope,
						Status: "live", TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &completedAt})
				case "/v1/deployments/" + previousID:
					_ = enc.Encode(api.DeploymentResponse{ID: previousID, AppID: original.AppID, Scope: original.Scope, Status: "superseded"})
				case "/v1/deployments/" + targetID + "/diff":
					assertSaved()
					evidenceReads.Add(1)
					if r.URL.Query().Get("against") != previousID {
						t.Errorf("expected exact previous deployment: %s", r.URL)
					}
					_ = enc.Encode(api.ReleaseDiff{App: "checkout", From: &api.ReleaseDiffSide{DeploymentID: previousID},
						To: api.ReleaseDiffSide{DeploymentID: targetID}})
				case "/v1/apps/checkout/debug/requests/" + requestID + "/evidence":
					assertSaved()
					evidenceReads.Add(1)
					if tc.requestExpired {
						api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not Found", "request telemetry not found"))
						return
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: api.DebugTelemetryRequestItem{
						ID: requestID, DeploymentID: targetID, Status: 503, LatencyMS: 81}})
				default:
					t.Errorf("unexpected API request %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout, stderr bytes.Buffer
			oldOut, oldErr := osStdout, osStderr
			osStdout, osStderr = &stdout, &stderr
			t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
			args := []string{"--json", "debug", "verify", "--incident-dir", dir.path, "--resume-latest"}
			var step debugIncidentNoteReceipt
			if tc.recordProgress {
				invalid := Run([]string{"debug", "verify", "--incident-dir", dir.path, "--resume-latest", "--for-follow-up", strings.Repeat("0", 64)})
				if invalid != 1 || reads.Load() != 0 || !strings.Contains(stderr.String(), "no open follow-up") {
					t.Fatalf("an unknown follow-up reached telemetry: exit=%d stdout=%s stderr=%s", invalid, &stdout, &stderr)
				}
				stdout.Reset()
				stderr.Reset()
				code := Run([]string{"--json", "debug", "incidents", "note", "--incident-dir", dir.path,
					"--kind", "next_step", "--text", "Verify the replacement rollout"})
				if err := json.Unmarshal(stdout.Bytes(), &step); err != nil || code != 0 || step.NoteID == "" {
					t.Fatalf("save a follow-up exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
				args = append(args, "--for-follow-up", strings.ToUpper(step.NoteID))
				stdout.Reset()
				stderr.Reset()
			}
			if tc.followReplacement {
				args = []string{"--json", "debug", "continue", "--incident-dir", dir.path,
					"--follow-replacement", targetID, "--wait", "10s"}
				previewArgs := append(append([]string(nil), args...), "--save-on-failure", "--dry-run")
				code := Run(previewArgs)
				var preview debugIncidentContinuationPreview
				if err := json.Unmarshal(stdout.Bytes(), &preview); err != nil || code != 0 || preview.Action != "follow_replacement" ||
					!preview.SaveOnFailure || preview.EvidenceCollection != nil || preview.Fingerprint == "" ||
					!strings.Contains(preview.Command, " --save-on-failure --expect-plan ") || reads.Load() != 0 {
					t.Fatalf("dry-run lost the collection policy or made a read: exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
				stdout.Reset()
				code = Run(append(append([]string(nil), args...), "--expect-plan", preview.Fingerprint))
				var changed debugIncidentContinuationPreview
				if err := json.Unmarshal(stdout.Bytes(), &changed); err != nil || code != 1 ||
					changed.Outcome != debugIncidentPlanChanged || changed.SaveOnFailure || reads.Load() != 0 {
					t.Fatalf("a changed collection policy passed the guard: exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
				if reports, err := dir.reportNames(); err != nil || len(reports) != 1 {
					t.Fatalf("preview or changed plan wrote a report: %v %v", reports, err)
				}
				stdout.Reset()
				stderr.Reset()
				args = append(args, "--expect-plan", preview.Fingerprint)
			}
			if tc.optIn {
				args = append(args, "--save-on-failure")
			}
			code := Run(args)
			wantCode, verdict := 1, "still_failing"
			if tc.recovered {
				wantCode, verdict = 0, "recovered"
			}
			var report debugVerificationReport
			var info *debugVerificationEvidenceCollection
			if tc.followReplacement {
				var receipt debugIncidentContinuation
				if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || code != 0 ||
					receipt.ActionTaken != "follow_replacement" || receipt.Verdict != verdict {
					t.Fatalf("continuation exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
				info = receipt.EvidenceCollection
			} else {
				if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || code != wantCode || report.Verdict != verdict {
					t.Fatalf("verification exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
				info = report.EvidenceCollection
			}
			saved, err := dir.latestReport(digest)
			if err != nil || saved.Verdict != verdict || saved.EvidenceCollection != nil || saved.FollowUpProgress != nil {
				t.Fatalf("the original report was not preserved: %+v %v", saved, err)
			}
			if tc.recordProgress {
				progress := report.FollowUpProgress
				if progress == nil || progress.FollowUpNoteID != step.NoteID || progress.ResultNoteID == "" ||
					progress.VerificationSHA256 != saved.artifactFingerprint || progress.Error != "" {
					t.Fatalf("verification receipt lost its follow-up progress: %+v", progress)
				}
				stdout.Reset()
				code := Run([]string{"--json", "debug", "handoff", "--incident-dir", dir.path, "--follow-up", step.NoteID})
				var review debugFollowUpReview
				if err := json.Unmarshal(stdout.Bytes(), &review); err != nil || code != 0 || review.Status != "open" ||
					len(review.Results) != 1 || review.Results[0].NoteID != progress.ResultNoteID ||
					review.Results[0].VerificationSHA256 != saved.artifactFingerprint || review.Results[0].VerificationCommand == "" ||
					!strings.Contains(review.Results[0].Text, saved.Summary) {
					t.Fatalf("verification progress did not reopen with the report: exit=%d decode=%v stdout=%s stderr=%s", code, err, &stdout, &stderr)
				}
			} else if report.FollowUpProgress != nil {
				t.Fatalf("verification recorded progress without opt-in: %+v", report.FollowUpProgress)
			}
			items, err := dir.verificationInvestigations(saved)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.collection == "":
				if info != nil || len(items) != 0 || evidenceReads.Load() != 0 {
					t.Fatalf("unexpected evidence collection: %+v %v", info, items)
				}
			case tc.accessDenied:
				if info == nil || info.Status != tc.collection || info.SavedArtifact != "" || len(items) != 0 ||
					!strings.Contains(stderr.String(), "evidence access denied") {
					t.Fatalf("collection failure was not reported separately: %+v %s", info, &stderr)
				}
			default:
				if info == nil || info.Status != tc.collection || info.SavedArtifact == "" || len(items) != 1 ||
					items[0].VerificationSHA256 != saved.artifactFingerprint || evidenceReads.Load() != 2 {
					t.Fatalf("evidence was not saved against the failed report: %+v %v stderr=%s", info, items, &stderr)
				}
				status, err := dir.status()
				if err != nil || status.InvestigationEvidence == nil || status.Next.Kind != "review_investigation" {
					t.Fatalf("saved evidence was not discoverable offline: %+v %v", status, err)
				}
			}
		})
	}
}

func TestCmdDebugVerifyReportRejectsInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	reportPath := filepath.Join(dir, "recovery.json")
	incidentPath := filepath.Join(dir, "incident.json")
	incident := []byte(`{"schema_version":"gregale.debug.scoped-incident/v1"}`)
	if err := os.WriteFile(incidentPath, incident, 0o600); err != nil {
		t.Fatal(err)
	}
	badReport := []byte(`{"schema_version":"gregale.debug.recovery/v1","app":"checkout","app_id":"app-one","scope":"staging",
		"checked_at":"2026-12-01T12:00:00Z","verdict":"recovered","reason":"http_5xx_below_threshold","summary":"Recovered."}`)
	if err := os.WriteFile(reportPath, badReport, 0o600); err != nil {
		t.Fatal(err)
	}
	resumePath := filepath.Join(dir, "resume.json")
	saved := newDebugVerificationReport(nil, true, "")
	saved.Resume = &debugVerificationResume{IncidentSHA256: debugVerificationIncidentDigest([]byte("different bundle"))}
	if err := writeDebugVerificationReport(resumePath, saved); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	old := osStderr
	osStderr = &stderr
	t.Cleanup(func() { osStderr = old })
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--report", reportPath}, "missing the app scope or baseline"},
		{[]string{"--report", incidentPath}, "expected a gregale.debug.recovery/v1 verification report"},
		{[]string{"--report", reportPath, "--wait", "0s"}, "--report cannot be used with --wait"},
		{[]string{"--from", dir, "--wait", "1s"}, "refusing non-regular file"},
		{[]string{"--from", incidentPath, "--output", incidentPath}, "already exists"},
		{[]string{"--from", incidentPath, "--resume", resumePath}, "use the original incident bundle"},
		{[]string{"--from", incidentPath, "--resume", resumePath, "--startup-group", "warm"}, "Omit --startup-group"},
	} {
		stderr.Reset()
		if exit := Run(append([]string{"debug", "verify"}, tc.args...)); exit != 1 || !strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("verify %v exit=%d, stderr=%s", tc.args, exit, stderr.String())
		}
	}
	// A competing writer can still create the destination after CLI preflight.
	if err := writeDebugVerificationReport(incidentPath, newDebugVerificationReport(nil, true, "")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected an existing destination error, got %v", err)
	}
	if got, err := os.ReadFile(incidentPath); err != nil || !bytes.Equal(got, incident) {
		t.Fatalf("incident was replaced: %v, %s", err, got)
	}
}

func TestCmdDebugVerifyDeferredResumeReusesSavedReport(t *testing.T) {
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, io.Discard
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	path := filepath.Join(t.TempDir(), "incident")
	dir, err := openDebugIncidentDirectory(path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.root.Close() })
	bundle := []byte("{}")
	if err := dir.writeArtifact(debugIncidentBundleName, bundle); err != nil {
		t.Fatal(err)
	}
	digest := debugVerificationIncidentDigest(bundle)
	saved := newDebugVerificationReport(nil, true, "")
	saved.IncidentSHA256 = digest
	saved.Resume = &debugVerificationResume{IncidentSHA256: digest}
	retryAt := time.Now().UTC().Add(time.Hour)
	saved.RetryAt = &retryAt
	if _, err := dir.appendReport(saved); err != nil {
		t.Fatal(err)
	}
	args := []string{"--json", "debug", "verify", "--incident-dir", path, "--resume-latest"}
	for _, wait := range []string{"0s", "1ms", "0s"} {
		out.Reset()
		exit := Run(append(args, "--wait", wait))
		var retained debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &retained); err != nil || exit != 2 || retained.RetryAt == nil ||
			!retained.RetryAt.Equal(retryAt) || !retained.CheckedAt.Equal(saved.CheckedAt) {
			t.Fatalf("deferred resume wait=%s exit=%d decode=%v output=%s", wait, exit, err, &out)
		}
	}
	names, err := dir.reportNames()
	if err != nil || len(names) != 1 {
		t.Fatalf("deferred resumes changed the verification history: names=%v err=%v", names, err)
	}
}

func TestCmdDebugVerifyResumePersistsBackoff(t *testing.T) {
	t.Run("rate limited app lookup", func(t *testing.T) {
		testCmdDebugVerifyResumeBackoff(t, false, true)
	})
	t.Run("rate limited scoped health", func(t *testing.T) {
		testCmdDebugVerifyResumeBackoff(t, true, true)
	})
	t.Run("scoped health temporarily unavailable without retry header", func(t *testing.T) {
		testCmdDebugVerifyResumeBackoff(t, true, false)
	})
}

func testCmdDebugVerifyResumeBackoff(t *testing.T, limitHealth, retryAfter bool) {
	t.Helper()
	limitedPath, wantReason := "/v1/apps/checkout", debugVerifyWaitExpired
	if limitHealth {
		limitedPath, wantReason = "/v1/apps/checkout/health", "health_unavailable"
	}
	var reads, stallScopeAfter atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limitHealth && r.URL.Path == "/v1/apps/checkout" {
			if threshold := stallScopeAfter.Load(); threshold != 0 && reads.Load() >= threshold {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
			return
		}
		if r.URL.Path != limitedPath || (limitHealth && r.URL.Query().Get("environment") != "staging") {
			t.Errorf("unexpected verification read: %s", r.URL)
		}
		reads.Add(1)
		if !retryAfter {
			api.WriteProblem(w, api.ErrCapacity("fixture"))
			return
		}
		problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
		api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	now := time.Now().UTC()
	captured := now.Add(-25 * time.Minute).Format(time.RFC3339Nano)
	bundle, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "app": "checkout", "app_id": "app-one",
		"project_id": "project-one", "environment_id": "stage-one", "scope": "staging", "generated_at": captured,
		"status": "ok", "triage": map[string]any{"code": "request_errors"},
		"health": map[string]any{"status": "ok", "read_finished_at": captured, "result": api.AppHealthResponse{
			AppID: "app-one", ProjectID: "project-one", EnvironmentID: "stage-one", Scope: "staging",
			Status: "degraded", Phase: "serving", EvaluatedAt: captured, MetricsAsOf: captured,
			ValidForSeconds: 120, ServingDeploymentIDs: []string{"old-release"},
			Requests: &api.AppHealthRequests{Known: true, Coverage: "serving_deployments", DeploymentIDs: []string{"old-release"},
				WindowSeconds: 300, RequestCount: 100, ServerErrors: 20},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir, err := openDebugIncidentDirectory(filepath.Join(t.TempDir(), "incident"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.root.Close()
	if err := dir.writeArtifact(debugIncidentBundleName, bundle); err != nil {
		t.Fatal(err)
	}

	digest := debugVerificationIncidentDigest(bundle)
	saved := newDebugVerificationReport(nil, true, "")
	saved.IncidentSHA256 = digest
	saved.Resume = &debugVerificationResume{IncidentSHA256: digest, After: new(now.Add(-10 * time.Minute))}
	original, err := dir.appendReport(saved)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--json", "debug", "verify", "--incident-dir", dir.path}
	started := time.Now()
	code := Run(append(append([]string{}, args...), "--resume", original))
	minimumRetry := debugVerifyPollInterval
	if retryAfter {
		minimumRetry = 90 * time.Second
	}
	var limited debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &limited); err != nil || code != 2 || reads.Load() != 1 ||
		limited.RetryAt == nil || limited.RetryAt.Sub(started) < minimumRetry ||
		limited.Reason != wantReason || limited.CheckedAt.Equal(saved.CheckedAt) == limitHealth ||
		!strings.Contains(limited.NextCommand, " --resume ") {
		t.Fatalf("one-shot resume lost the backoff: exit=%d reads=%d decode=%v stdout=%s stderr=%s", code, reads.Load(), err, &out, &stderr)
	}

	unrelated := newDebugVerificationReport(saved.RecoveryVerification, true, "")
	unrelated.IncidentSHA256 = digest
	unrelated.Resume = &debugVerificationResume{IncidentSHA256: digest, After: new(now.Add(-15 * time.Minute))}
	unrelated.RetryAt = new(now.Add(3 * time.Minute))
	if _, err := dir.appendReport(unrelated); err != nil {
		t.Fatal(err)
	}
	saved.RetryAt = new(now.Add(minimumRetry / 2))
	if _, err := dir.appendReport(saved); err != nil {
		t.Fatal(err)
	}

	for _, resume := range [][]string{{"--resume", original}, {"--resume-latest"}} {
		out.Reset()
		code := Run(append(append([]string{}, args...), resume...))
		var deferred debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 2 || reads.Load() != 1 ||
			deferred.RetryAt == nil || !deferred.RetryAt.Equal(*limited.RetryAt) ||
			deferred.Resume == nil || deferred.Resume.After == nil || !deferred.Resume.After.Equal(*saved.Resume.After) {
			t.Fatalf("resume %v chose the wrong backoff: exit=%d reads=%d decode=%v stdout=%s stderr=%s", resume, code, reads.Load(), err, &out, &stderr)
		}
	}
	if names, err := dir.reportNames(); err != nil || len(names) != 4 {
		t.Fatalf("deferred resumes changed the verification history: names=%v err=%v", names, err)
	}
	if !limitHealth {
		status, err := dir.status()
		if err != nil || status.Next.RetryAt == nil || !status.Next.RetryAt.Equal(*limited.RetryAt) {
			t.Fatalf("status did not use the strongest retry: next=%+v error=%v", status.Next, err)
		}
		handoff, err := dir.handoff()
		if err != nil || handoff.Latest == nil || handoff.Latest.RetryAt == nil ||
			!handoff.Latest.RetryAt.Equal(*status.Next.RetryAt) || len(handoff.Timeline) != 4 {
			t.Fatalf("handoff disagrees with status: latest=%+v error=%v", handoff.Latest, err)
		}
		if chronologicalLatest := handoff.Timeline[3]; chronologicalLatest.RetryAt == nil || !chronologicalLatest.RetryAt.Equal(*saved.RetryAt) {
			t.Fatalf("handoff changed the verification history: %+v", handoff.Timeline)
		}
	}
	if limitHealth && retryAfter {
		out.Reset()
		output := filepath.Join(t.TempDir(), "retry.json")
		code := Run([]string{"--json", "debug", "verify", "--from", dir.bundlePath(), "--resume", original, "--output", output})
		var result debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 2 || reads.Load() != 2 ||
			result.Resume == nil || result.RetryAt == nil || result.Reason != "health_unavailable" {
			t.Fatalf("file-based resume lost the new continuation: exit=%d reads=%d decode=%v stdout=%s stderr=%s", code, reads.Load(), err, &out, &stderr)
		}
		savedOutput, err := readDebugVerificationReport(output)
		if err != nil || savedOutput.RetryAt == nil || !savedOutput.RetryAt.Equal(*result.RetryAt) {
			t.Fatalf("file-based resume lost the saved retry: retry=%v error=%v", savedOutput.RetryAt, err)
		}
		resumeArgs := "gregale --json debug verify --from " + recoveryArgument(dir.bundlePath()) + " --resume " + recoveryArgument(output)
		if result.NextCommand != resumeArgs+" --save-next" {
			t.Fatalf("file-based resume must save each result to a new report: %q", result.NextCommand)
		}
		out.Reset()
		code = Run([]string{"--json", "debug", "verify", "--from", dir.bundlePath(), "--resume", output, "--save-next"})
		var deferred debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 2 || reads.Load() != 2 || deferred.RetryAt == nil ||
			!deferred.RetryAt.Equal(*result.RetryAt) || deferred.NextCommand != result.NextCommand || deferred.SavedReport != "" {
			t.Fatalf("generated resume lost the saved cooldown: exit=%d reads=%d decode=%v stdout=%s", code, reads.Load(), err, &out)
		}
		if files, err := os.ReadDir(filepath.Dir(output)); err != nil || len(files) != 1 {
			t.Fatalf("deferral should not create a report: files=%v error=%v", files, err)
		}

		out.Reset()
		deadlineOutput := filepath.Join(t.TempDir(), "deadline.json")
		code = Run([]string{"--json", "debug", "verify", "--from", dir.bundlePath(), "--after", saved.Resume.After.Format(time.RFC3339Nano),
			"--wait", "1ns", "--output", deadlineOutput})
		var expired debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &expired); err != nil || code != 2 || reads.Load() != 2 ||
			!expired.WaitTimedOut || expired.Reason != debugVerifyWaitExpired || expired.Resume == nil ||
			!strings.HasSuffix(expired.NextCommand, " --resume "+recoveryArgument(deadlineOutput)+" --wait 1ns --save-next") {
			t.Fatalf("fresh timeout lost the saved continuation: exit=%d reads=%d decode=%v stdout=%s", code, reads.Load(), err, &out)
		}

		out.Reset()
		stallScopeAfter.Store(3)
		guardOutput := filepath.Join(t.TempDir(), "scope-timeout.json")
		started := time.Now()
		code = Run([]string{"--json", "debug", "verify", "--from", dir.bundlePath(), "--resume", original, "--wait", "1s", "--output", guardOutput})
		guarded, err := readDebugVerificationReport(guardOutput)
		if err != nil || code != 2 || reads.Load() != 3 || !guarded.WaitTimedOut || guarded.RetryAt == nil ||
			guarded.RetryAt.Sub(started) < minimumRetry || !guarded.CheckedAt.Equal(saved.CheckedAt) || guarded.Reason != debugVerifyWaitExpired {
			t.Fatalf("scope check timeout lost the retry or replaced the prior observation: exit=%d reads=%d error=%v stdout=%s", code, reads.Load(), err, &out)
		}

		stallScopeAfter.Store(0)
		eligible := time.Now().Add(3 * time.Second)
		pending := savedOutput
		pending.RetryAt = &eligible
		pendingPath := filepath.Join(t.TempDir(), "pending.json")
		if err := writeDebugVerificationReport(pendingPath, pending); err != nil {
			t.Fatal(err)
		}
		resume := []string{"--json", "debug", "verify", "--from", dir.bundlePath(), "--resume", pendingPath, "--save-next"}
		out.Reset()
		if code := Run(resume); code != 2 || reads.Load() != 3 {
			t.Fatalf("resume checked before the cooldown: exit=%d reads=%d stdout=%s", code, reads.Load(), &out)
		}
		time.Sleep(time.Until(eligible))
		out.Reset()
		if code := Run(resume); code != 2 || reads.Load() != 4 {
			t.Fatalf("resume did not check after the cooldown: exit=%d reads=%d stdout=%s", code, reads.Load(), &out)
		}
		reports, err := filepath.Glob(filepath.Join(filepath.Dir(pendingPath), "recovery-*.json"))
		if err != nil || len(reports) != 1 {
			t.Fatalf("resume should save exactly one new report: files=%v error=%v", reports, err)
		}
		var receipt debugVerificationReport
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || receipt.SavedReport != reports[0] {
			t.Fatalf("resume should report the result path: decode=%v stdout=%s, want %q", err, &out, reports[0])
		}
		next, err := readDebugVerificationReport(reports[0])
		if err != nil || next.RetryAt == nil || next.RetryAt.Sub(eligible) < minimumRetry {
			t.Fatalf("resume did not persist the new cooldown: retry=%v error=%v", next.RetryAt, err)
		}
	}
}

func TestWaitDebugVerificationResumeRetryTime(t *testing.T) {
	for _, timeout := range []time.Duration{5 * time.Second, 10 * time.Second} {
		t.Run(timeout.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				retryAt := started.Add(8 * time.Second)
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				var progress bytes.Buffer
				err := waitForDebugRetry(ctx, &retryAt, &progress)
				if elapsed := time.Since(started); elapsed != min(timeout, 8*time.Second) ||
					errors.Is(err, context.DeadlineExceeded) != (timeout < 8*time.Second) ||
					!strings.Contains(progress.String(), retryAt.Format(time.RFC3339Nano)) {
					t.Fatalf("resume waited %v, error=%v, progress=%q", elapsed, err, &progress)
				}
			})
		})
	}
}

func TestDebugVerificationResumeRetainsChangeOptions(t *testing.T) {
	const rollbackID = "6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41"
	const after = "2026-11-30T12:30:00Z"
	digest := debugVerificationIncidentDigest([]byte("incident"))
	for _, options := range []mcpmanagement.RecoveryVerificationOptions{
		{After: after, StartupGroup: "cold-start"},
		{RollbackOperationID: rollbackID, StartupGroup: "warm"},
	} {
		report := newDebugVerificationReport(nil, true, options.StartupGroup)
		if _, err := report.resumeOptions(digest); err == nil || !strings.Contains(err.Error(), "no resume metadata") {
			t.Fatalf("legacy report improperly resumed: %v", err)
		}
		report.Resume = newDebugVerificationResume(digest, options, nil)
		path := filepath.Join(t.TempDir(), "timeout.json")
		if err := writeDebugVerificationReport(path, report); err != nil {
			t.Fatal(err)
		}
		saved, err := readDebugVerificationReport(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := saved.resumeOptions(digest); err != nil || got != options {
			t.Fatalf("resume options=%+v, want %+v, error=%v", got, options, err)
		}
	}
}

func TestDebugVerificationResumeKeepsConfirmedRollout(t *testing.T) {
	rollout := mcpmanagement.RecoveryRolloutReference{DeploymentID: "fixed-release", CompletedAt: time.Now().Add(-time.Minute)}
	lastCheck := mcpmanagement.RecoveryVerification{Verdict: "inconclusive", Reason: "rollout_pending",
		ChangeDetection: &mcpmanagement.RecoveryChangeDetection{DeploymentID: rollout.DeploymentID, AwaitingCompletion: true}}
	resume := newDebugVerificationResume(debugVerificationIncidentDigest([]byte("incident")),
		mcpmanagement.RecoveryVerificationOptions{ExpectedRollout: &rollout}, &lastCheck)
	if resume == nil || resume.Rollout == nil || *resume.Rollout != rollout {
		t.Fatalf("the last completed check overrode the confirmed rollout: %+v", resume)
	}
}

func TestCmdDebugVerifyLatencyBundle(t *testing.T) {
	now := time.Now().UTC()
	change := now.Add(-10 * time.Minute)
	regressedEnd := api.DebugRouteRecoveryWindowEnd(now).Add(-time.Hour)
	regressedStart := regressedEnd.Add(-api.AppHealthMetricsWindow)
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	before := api.DebugRouteLatencyWindow{WindowStart: regressedStart.Add(-api.AppHealthMetricsWindow), WindowEnd: regressedStart,
		DeploymentID: "old-release", RequestCount: 120, P95MS: 180}
	regressed := api.DebugRouteLatencyWindow{WindowStart: regressedStart, WindowEnd: regressedEnd,
		DeploymentID: "old-release", RequestCount: 160, P95MS: 1200}
	dir := t.TempDir()
	t.Chdir(dir)
	filename := filepath.Join(dir, "slowdown.json")
	const row = "post-change-row"
	for _, tc := range []struct {
		name          string
		p95, exit     int
		retainsSample bool
		startup       bool
		want          []string
	}{
		{"recovered", 200, 0, true, false, []string{"recovered", "p95 200 ms"}},
		{"still slow with a sample", 400, 1, true, false, []string{"p95 400 ms", "HTTP 200 · 438 ms",
			"Guest execution  290 ms retained", "gregale debug requests inspect -- checkout " + row}},
		{"still slow without a sample", 400, 1, false, false, []string{"p95 400 ms", "No individual slow request was available"}},
		{"route recovered while cold starts remain slow", 195, 0, true, true, []string{"p95 195 ms", "Warm p95", "Cold-start p95",
			"1120 ms (300 requests)", "1550 ms (1200 requests)", "1500 ms (200 requests)", "3.0%", "12.0%", "2.0%",
			"Cold-start requests  still failing (p95 target ≤ 1344 ms)\n    Slow request  HTTP 200 · 1600 ms",
			"Next  gregale debug requests inspect -- checkout " + row, "Inspect wake timeline  gregale app wake-timeline checkout post-change-wake"}},
		{"cold group has only aggregate rows", 195, 0, false, true, []string{
			"Cold-start requests  still failing (p95 target ≤ 1344 ms)\n    No individual slow request was retained for this group."}},
		{"sparse cold traffic", 195, 0, false, true, []string{"insufficient traffic (25 requests)"}},
		{"sparse cold traffic recovers across windows", 195, 0, false, true, []string{"insufficient traffic (25 requests)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, regressed := before, regressed
			change := change
			extendedCold := tc.name == "sparse cold traffic recovers across windows"
			if extendedCold {
				change = now.Add(-40 * time.Minute)
			}
			latency := map[string]any{"baseline_basis": "preceding_window"}
			requests := int64(130)
			if tc.startup {
				before.RequestCount, regressed.RequestCount, requests = 10000, 10000, 10000
				latency["startup_breakdown"] = api.DebugRouteLatencyStartupBreakdown{
					Warm: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 9700, P95MS: new(180)},
						Current: api.DebugRouteLatencyCohortWindow{RequestCount: 8800, P95MS: new(200)}},
					ColdStart: api.DebugRouteLatencyCohort{Baseline: api.DebugRouteLatencyCohortWindow{RequestCount: 300, P95MS: new(1120)},
						Current: api.DebugRouteLatencyCohortWindow{RequestCount: 1200, P95MS: new(1550)}},
				}
			}
			latency["baseline"], latency["current"] = before, regressed
			bundle, err := json.Marshal(map[string]any{
				"schema_version": "gregale.debug.scoped-incident/v1", "app": "checkout",
				"app_id": "app-one", "project_id": "project-one", "environment_id": "stage-one", "scope": "staging",
				"generated_at": regressedEnd.Add(time.Minute), "request_window": map[string]time.Time{"start": regressedStart, "end": regressedEnd},
				"route": map[string]any{"selector": route, "verdict": "regressed", "coverage": "observed_only", "latency": latency},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filename, bundle, 0o600); err != nil {
				t.Fatal(err)
			}
			var windowEnd atomic.Int64
			var sampleReads atomic.Int32
			sampleLatency := 438
			if tc.startup {
				sampleLatency = 1600
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/checkout":
					_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
				case "/v1/apps/checkout/health":
					if r.URL.Query().Get("environment") != "staging" {
						t.Errorf("expected the file's staging scope: %s", r.URL)
					}
					_ = enc.Encode(api.AppHealthResponse{AppID: "app-one", ProjectID: "project-one", EnvironmentID: "stage-one",
						Scope: "staging", Status: "healthy", Phase: "idle", EvaluatedAt: now.Format(time.RFC3339Nano), ValidForSeconds: 120,
						ServingDeploymentIDs: []string{"new-release"}})
				case "/v1/apps/checkout/debug/requests/route-recovery":
					q := r.URL.Query()
					end, err := time.Parse(time.RFC3339, q.Get("until"))
					windowEnd.Store(end.Unix())
					minutes := 5
					if extendedCold && q.Get("window_minutes") != "" {
						minutes, err = strconv.Atoi(q.Get("window_minutes"))
						if err != nil || q.Get("startup_group") != "cold-start" || minutes < 10 || minutes > 25 || minutes%5 != 0 {
							t.Errorf("unexpected expansion of cold-start verification: %s", r.URL)
						}
					}
					start := end.Add(-time.Duration(minutes) * time.Minute)
					if err != nil || start.Before(change) || q.Get("environment") != "staging" ||
						q.Get("method") != route.Method || q.Get("path") != route.Path || q.Get("signal") != "latency" {
						t.Errorf("wrong post-change measurement request: %s", r.URL)
					}
					e := api.DebugRouteRecoveryEvidence{AppID: "app-one", ProjectID: "project-one", EnvironmentID: "stage-one",
						Scope: "staging", Route: route, WindowStart: start, WindowEnd: end, Coverage: "observed_only",
						ServingDeploymentIDs: []string{"new-release"}, RequestCount: requests, StartupGroup: q.Get("startup_group"),
						Latency: &api.DebugRouteLatencyWindow{WindowStart: start, WindowEnd: end, DeploymentID: "new-release", RequestCount: requests, P95MS: tc.p95}}
					if tc.startup {
						e.StartupBreakdown = &api.DebugRouteLatencyStartupWindow{
							Warm:      api.DebugRouteLatencyCohortWindow{RequestCount: 9800, P95MS: new(195)},
							ColdStart: api.DebugRouteLatencyCohortWindow{RequestCount: 200, P95MS: new(1500)},
						}
						e.StartupSamples = &api.DebugRouteLatencyStartupSamples{}
						if tc.name == "sparse cold traffic" || extendedCold {
							step := int64(minutes / 5)
							e.RequestCount, e.Latency.RequestCount = step*requests, step*requests
							e.StartupBreakdown.ColdStart = api.DebugRouteLatencyCohortWindow{RequestCount: step * 25}
							if minutes == 20 {
								e.StartupBreakdown.ColdStart.RequestCount = 99
							}
							if minutes == 25 {
								e.StartupBreakdown.ColdStart = api.DebugRouteLatencyCohortWindow{RequestCount: 107, P95MS: new(950)}
							}
							e.StartupBreakdown.Warm.RequestCount = e.RequestCount - e.StartupBreakdown.ColdStart.RequestCount
						}
					}
					if tc.retainsSample {
						sample := &api.DebugRouteLatencySample{DebugRouteRecoveryExample: api.DebugRouteRecoveryExample{
							RequestID: row, DeploymentID: "new-release", Status: 200, ReceivedAt: end.Add(-time.Second)}, LatencyMS: sampleLatency}
						if tc.startup {
							e.StartupSamples.ColdStart = sample
						} else {
							e.LatencySample = sample
						}
					}
					_ = enc.Encode(e)
				case "/v1/deployments/new-release":
					_ = enc.Encode(api.DeploymentResponse{ID: "new-release", AppID: "app-one", Scope: "staging", Status: "live", TrafficPercent: 100})
				case "/v1/apps/checkout/debug/requests/" + row + "/evidence":
					sampleReads.Add(1)
					request := api.DebugTelemetryRequestItem{ID: row, DeploymentID: "new-release",
						Method: "POST", Route: "POST /checkout", Status: 200, Count: 1, LatencyMS: sampleLatency,
						ReceivedAt: time.Unix(windowEnd.Load()-1, 0).UTC().Format(time.RFC3339),
						Guest:      &api.DebugGuestExecutionEvidence{Runtime: "node24", Outcome: "ok", DurationMS: 290}}
					if tc.startup {
						request.ColdBoot, request.WakeID = true, "post-change-wake"
					}
					_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: request})
				default:
					t.Errorf("unexpected verification request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			old := osStdout
			osStdout = &stdout
			t.Cleanup(func() { osStdout = old })
			exit := Run([]string{"debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano), "--wait", "10m"})
			if exit != tc.exit {
				t.Fatalf("verify exit=%d, output=%s", exit, stdout.String())
			}
			text := stdout.String()
			for _, want := range append([]string{"POST /checkout", "Before regression", "Regressed", "Current", "p95 180 ms", "p95 1200 ms", "p95 ≤ 216 ms"}, tc.want...) {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in verification output: %s", want, text)
				}
			}
			wantHandoff := tc.retainsSample && (tc.exit == 1 || tc.startup)
			if (sampleReads.Load() == 1) != wantHandoff || strings.Contains(text, "debug requests inspect") != wantHandoff {
				t.Errorf("unexpected sample reads (%d) or handoff: %s", sampleReads.Load(), text)
			}
			switch tc.name {
			case "route recovered while cold starts remain slow":
				stdout.Reset()
				exit := Run([]string{"debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano),
					"--startup-group", "cold-start", "--wait", "10m"})
				if text := stdout.String(); exit != 1 || !strings.Contains(text, "cold-start recovery still failing") ||
					!strings.Contains(text, "Route-wide         recovered") || !strings.Contains(text, "p95 195 ms") ||
					strings.Count(text, "gregale debug requests inspect -- checkout "+row) != 1 {
					t.Fatalf("focused cold-start verify exit=%d, output=%s", exit, text)
				}
				stdout.Reset()
				exit = Run([]string{"--json", "debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano),
					"--startup-group", "warm"})
				var out mcpmanagement.RecoveryVerification
				if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || exit != 0 || out.StartupGroup != "warm" ||
					out.Verdict != "recovered" || out.Latency == nil || out.Latency.StartupBreakdown.ColdStart.Verdict != "still_failing" {
					t.Fatalf("focused warm verify exit=%d, error=%v, output=%s", exit, err, stdout.String())
				}
			case "sparse cold traffic recovers across windows":
				stdout.Reset()
				exit := Run([]string{"debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano),
					"--startup-group", "cold-start", "--wait", "10m"})
				end := time.Unix(windowEnd.Load(), 0).UTC()
				text := stdout.String()
				if exit != 0 || !strings.Contains(text, "cold-start recovery recovered") || !strings.Contains(text, "950 ms (107 requests)") ||
					!strings.Contains(text, end.Add(-25*time.Minute).Format(time.RFC3339)+" to "+end.Format(time.RFC3339)+" (25 minutes)") {
					t.Fatalf("extended cold-start verify exit=%d, output=%s", exit, text)
				}
			case "sparse cold traffic":
				stdout.Reset()
				exit := Run([]string{"--json", "debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano),
					"--startup-group", "cold-start"})
				var out struct {
					mcpmanagement.RecoveryVerification
					NextCommand string `json:"next_command"`
				}
				retry := "debug verify --from " + recoveryArgument(filename) + " --after " + change.Format(time.RFC3339Nano) + " --startup-group cold-start"
				if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || exit != 2 || out.StartupGroup != "cold-start" ||
					out.Reason != "insufficient_traffic" || out.RetryAt == nil || out.Traffic == nil ||
					out.Traffic.ObservedRequests == nil || *out.Traffic.ObservedRequests != 25 || !strings.Contains(out.NextCommand, retry) {
					t.Fatalf("sparse cold-start verify exit=%d, error=%v, output=%s", exit, err, stdout.String())
				}
			}
		})
	}
}

func TestDebugVerificationRecaptureCommandPinsOriginalWindow(t *testing.T) {
	const end = "2026-12-01T09:15:00Z"
	out := &mcpmanagement.RecoveryVerification{
		App: "checkout", Scope: "staging", EnvironmentID: "stage-one", StartupGroup: "cold-start",
		Route: &api.DebugRouteSelector{Method: "POST", Path: "/checkout/{id}"},
		Next: &mcpmanagement.Recovery{Tool: "gregale_get_scoped_incident_bundle", Arguments: map[string]any{
			"window_end": end, "serving_deployment_ids": []string{"captured-release"},
		}},
	}
	command := debugVerificationNextCommand(out, "original.json", mcpmanagement.RecoveryVerificationOptions{}, 0)
	want := "debug bundle --environment staging --route 'POST /checkout/{id}' --window-end " + end +
		" --serving-releases captured-release --finding-environment-id stage-one --signal latency --startup-group cold-start -- checkout"
	if !strings.HasSuffix(command, want) {
		t.Fatalf("recapture lost the original selectors: %s", command)
	}
}

func TestDebugVerificationRetryKeepsRequestInspection(t *testing.T) {
	out := mcpmanagement.RecoveryVerification{App: "checkout", Scope: "staging", Verdict: "inconclusive", Reason: "insufficient_traffic",
		FailureSignal: &mcpmanagement.RecoveryFailureSignal{Label: "Database error",
			Representative: mcpmanagement.RequestEvidenceRecovery("checkout", "observed-row")},
	}
	out.Baseline.RequestCount, out.Baseline.ServerErrors, out.Baseline.ErrorRatePct = 100, 20, new(20.0)
	var buf bytes.Buffer
	retry := "gregale debug verify --from incident.json"
	renderDebugVerification(&buf, out, retry)
	if text := buf.String(); !strings.Contains(text, "Inspect request  ") ||
		!strings.Contains(text, "debug requests inspect -- checkout observed-row") || !strings.Contains(text, "Next     "+retry) || strings.Count(text, "  Next     ") != 1 {
		t.Fatalf("verification lost the sampled request or retry action: %s", text)
	}
}

func TestCmdDebugVerifySparseRouteUsesExtendedWindow(t *testing.T) {
	now := time.Now().UTC()
	change := now.Add(-22 * time.Minute)
	baselineEnd := api.DebugRouteRecoveryWindowEnd(now).Add(-40 * time.Minute)
	baselineStart := baselineEnd.Add(-api.AppHealthMetricsWindow)
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	const app, appID, project, environment, release = "checkout", "app-one", "project-one", "stage-one", "fixed-release"
	data, err := json.Marshal(map[string]any{
		"schema_version": "gregale.debug.scoped-incident/v1", "app": app, "app_id": appID, "project_id": project,
		"environment_id": environment, "scope": "staging", "generated_at": baselineEnd.Add(time.Minute),
		"request_window": map[string]time.Time{"start": baselineStart, "end": baselineEnd},
		"route": map[string]any{"selector": route, "verdict": "failing", "coverage": "observed_only",
			"observation": map[string]any{"serving_deployment_ids": []string{"slow-release"}, "evaluated_at": baselineEnd,
				"metrics_as_of": baselineEnd, "window_seconds": 300, "request_count": 80, "server_errors": 20}},
	})
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(t.TempDir(), "incident.json")
	if err := os.WriteFile(filename, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	var measuredEnd atomic.Int64
	var olderGap atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected mutation: %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/" + app:
			_ = enc.Encode(api.AppResponse{ID: appID, Slug: app, ProjectID: project})
		case "/v1/apps/" + app + "/health":
			_ = enc.Encode(api.AppHealthResponse{AppID: appID, ProjectID: project, EnvironmentID: environment,
				Scope: "staging", Status: "healthy", Phase: "serving", EvaluatedAt: now.Format(time.RFC3339Nano),
				ValidForSeconds: 120, ServingDeploymentIDs: []string{release}})
		case "/v1/deployments/" + release:
			_ = enc.Encode(api.DeploymentResponse{ID: release, AppID: appID, Scope: "staging", Status: "live", TrafficPercent: 100})
		case "/v1/apps/" + app + "/debug/requests/route-recovery":
			q := r.URL.Query()
			end, err := time.Parse(time.RFC3339, q.Get("until"))
			step := reads.Add(1)
			if step > 3 {
				t.Errorf("verification kept expanding after enough traffic: %s", r.URL)
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			minutes := []string{"", "10", "15"}[step-1]
			if err != nil || q.Get("environment") != "staging" || q.Get("method") != route.Method || q.Get("path") != route.Path ||
				q.Get("window_minutes") != minutes {
				t.Errorf("wrong route recovery interval: %v %s", err, r.URL)
			}
			if step == 1 {
				measuredEnd.Store(end.Unix())
			} else if end.Unix() != measuredEnd.Load() {
				t.Errorf("expanded the window using a different end: %s", r.URL)
			}
			evidence := api.DebugRouteRecoveryEvidence{AppID: appID, ProjectID: project, EnvironmentID: environment, Scope: "staging",
				Route: route, WindowStart: end.Add(-time.Duration(step) * api.AppHealthMetricsWindow), WindowEnd: end,
				ServingDeploymentIDs: []string{release}, Coverage: "observed_only", RequestCount: int64(step*21 - 1), ServerErrors: 1}
			if olderGap.Load() && step == 3 {
				evidence.Coverage, evidence.Reason = "unavailable", "telemetry_incomplete"
			}
			_ = enc.Encode(evidence)
		default:
			t.Errorf("unexpected read: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	old := osStdout
	osStdout = &stdout
	t.Cleanup(func() { osStdout = old })
	reportPath := filepath.Join(filepath.Dir(filename), "recovery.json")
	exit := Run([]string{"debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano), "--wait", "10m", "--output", reportPath})
	end := time.Unix(measuredEnd.Load(), 0).UTC()
	text := stdout.String()
	if exit != 0 || reads.Load() != 3 || !strings.Contains(text, "Latest   1/62 5xx") || !strings.Contains(text, "serving "+release) ||
		!strings.Contains(text, end.Add(-15*time.Minute).Format(time.RFC3339)+" to "+end.Format(time.RFC3339)+" (15 minutes)") {
		t.Fatalf("sparse route verification exit=%d, reads=%d, output=%s", exit, reads.Load(), text)
	}
	olderGap.Store(true)
	args := []string{"debug", "verify", "--from", filename, "--after", change.Format(time.RFC3339Nano)}
	stdout.Reset()
	reads.Store(0)
	if exit := Run(args); exit != 2 || reads.Load() != 3 || !strings.Contains(stdout.String(), "Latest   1/41 5xx") ||
		!strings.Contains(stdout.String(), "The 15-minute window has incomplete telemetry coverage.") {
		t.Fatalf("gap did not explain the shorter observation: %d %s", exit, stdout.String())
	}
	stdout.Reset()
	reads.Store(0)
	exit = Run(append([]string{"--json"}, args...))
	var result mcpmanagement.RecoveryVerification
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || exit != 2 || result.Reason != "insufficient_traffic" ||
		result.WindowExtension == nil || result.WindowExtension.StopReason != mcpmanagement.RecoveryWindowStopTelemetryIncomplete ||
		result.WindowExtension.AttemptedWindowSeconds != 900 || result.Current == nil || result.Current.WindowSeconds != 600 {
		t.Fatalf("gap lost its structured reason or verified interval: %d %v %s", exit, err, &stdout)
	}
	server.Close()
	stdout.Reset()
	if exit := Run([]string{"debug", "verify", "--report", reportPath}); exit != 0 ||
		!strings.HasPrefix(stdout.String(), "Checked at ") || !strings.HasSuffix(stdout.String(), text) {
		t.Fatalf("saved report lost the measured interval or release: %d %s", exit, &stdout)
	}
}

func TestCmdDebugVerifyResumeKeepsRolloutAfterFinalRecheck(t *testing.T) {
	for _, tc := range []struct {
		name, reason   string
		rateLimited    bool
		suggestedRetry bool
		wait           time.Duration
	}{
		{name: "serving period changed", reason: "serving_period_unconfirmed"},
		{name: "suggested retry without a saved report", reason: "serving_period_unconfirmed", suggestedRetry: true},
		{name: "final health read rate limited", reason: "health_unavailable", rateLimited: true},
		{name: "wait expires during final health read", reason: debugVerifyWaitExpired, wait: 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			completed := now.Add(-20 * time.Minute)
			replacementCompleted := now.Add(-12 * time.Minute)
			baselineEnd := api.DebugRouteRecoveryWindowEnd(now).Add(-40 * time.Minute)
			route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
			const app, appID, projectID, envID = "checkout", "app-one", "project-one", "stage-one"
			const rollout, replacement = "fa333333-3333-4333-8333-333333333333", "ce444444-4444-4444-8444-444444444444"
			data, err := json.Marshal(map[string]any{
				"schema_version": "gregale.debug.scoped-incident/v1", "app": app, "app_id": appID, "project_id": projectID,
				"environment_id": envID, "scope": "staging", "generated_at": baselineEnd.Add(time.Minute),
				"request_window": map[string]time.Time{"start": baselineEnd.Add(-api.AppHealthMetricsWindow), "end": baselineEnd},
				"route": map[string]any{"selector": route, "verdict": "failing", "coverage": "observed_only",
					"observation": map[string]any{"serving_deployment_ids": []string{"old-release"}, "evaluated_at": baselineEnd,
						"metrics_as_of": baselineEnd, "window_seconds": 300, "request_count": 100, "server_errors": 20}},
			})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			bundle, reportPath := filepath.Join(dir, "incident.json"), filepath.Join(dir, "first.json")
			if err := os.WriteFile(bundle, data, 0o600); err != nil {
				t.Fatal(err)
			}
			var replaced, finalHealthStarted atomic.Bool
			var routeReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				enc := json.NewEncoder(w)
				serving := rollout
				if replaced.Load() {
					serving = replacement
				}
				switch r.URL.Path {
				case "/v1/apps/" + app:
					_ = enc.Encode(api.AppResponse{ID: appID, Slug: app, ProjectID: projectID})
				case "/v1/apps/" + app + "/health":
					if !replaced.Load() && routeReads.Load() > 0 {
						finalHealthStarted.Store(true)
						switch {
						case tc.wait > 0:
							<-r.Context().Done()
							return
						case tc.rateLimited:
							problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
							api.WriteProblem(w, problem.WithHeader("Retry-After", "90"))
							return
						}
					}
					_ = enc.Encode(api.AppHealthResponse{AppID: appID, ProjectID: projectID, EnvironmentID: envID,
						Scope: "staging", Status: "healthy", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano),
						ValidForSeconds: 120, ServingDeploymentIDs: []string{serving}})
				case "/v1/deployments/" + rollout:
					deployment := api.DeploymentResponse{ID: rollout, AppID: appID, Scope: "staging", Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &completed}
					if routeReads.Load() > 0 {
						deployment.PromotedAt = &now
					}
					_ = enc.Encode(deployment)
				case "/v1/deployments/" + replacement:
					_ = enc.Encode(api.DeploymentResponse{ID: replacement, AppID: appID, Scope: "staging", Status: "live",
						TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &replacementCompleted})
				case "/v1/apps/" + app + "/debug/requests/route-recovery":
					routeReads.Add(1)
					end, err := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
					if err != nil {
						t.Errorf("invalid route window: %v", err)
					}
					_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: appID, ProjectID: projectID, EnvironmentID: envID,
						Scope: "staging", Route: route, WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
						ServingDeploymentIDs: []string{serving}, Coverage: "observed_only", RequestCount: 100})
				default:
					t.Errorf("unexpected verification request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			old := osStdout
			osStdout = &stdout
			t.Cleanup(func() { osStdout = old })

			args := []string{"--json", "debug", "verify", "--from", bundle}
			initial := args
			if !tc.suggestedRetry {
				initial = append(initial, "--output", reportPath)
			}
			if tc.wait > 0 {
				initial = append(initial, "--wait", tc.wait.String())
			}
			code := Run(initial)
			var first debugVerificationReport
			if tc.suggestedRetry {
				err = json.Unmarshal(stdout.Bytes(), &first)
			} else {
				first, err = readDebugVerificationReport(reportPath)
			}
			if err != nil || code != 2 || first.Reason != tc.reason || !finalHealthStarted.Load() ||
				first.WaitTimedOut != (tc.wait > 0) || (tc.wait == 0 && first.RetryAt == nil) ||
				first.Current != nil || first.CurrentWindow != nil || routeReads.Load() != 1 ||
				first.VerificationTarget == nil || first.VerificationTarget.DeploymentID != rollout ||
				first.Resume == nil || first.Resume.Rollout == nil || first.Resume.Rollout.DeploymentID != rollout ||
				!first.Resume.Rollout.CompletedAt.Equal(completed) {
				t.Fatalf("final recheck did not save the original rollout without stale evidence: exit=%d err=%v output=%s", code, err, &stdout)
			}
			var retryArgs []string
			if tc.suggestedRetry {
				_, flags, found := strings.Cut(first.NextCommand, " debug verify --from "+recoveryArgument(bundle)+" ")
				if !found || first.SavedReport != "" {
					t.Fatalf("missing file-free retry for the original bundle: %s", &stdout)
				}
				retryArgs = append(args, strings.Fields(flags)...)
			} else {
				if first.RetryAt != nil {
					// Simulate the saved cooldown elapsing before the next invocation.
					first.RetryAt = new(time.Now().Add(-time.Second))
					reportPath = filepath.Join(dir, "elapsed.json")
					if err := writeDebugVerificationReport(reportPath, first); err != nil {
						t.Fatal(err)
					}
				}
				retryArgs = append(args, "--resume", reportPath)
			}
			replaced.Store(true)
			stdout.Reset()
			code = Run(retryArgs)
			var resumed debugVerificationReport
			if err := json.Unmarshal(stdout.Bytes(), &resumed); err != nil || code != 2 || resumed.Reason != "saved_rollout_not_serving" ||
				routeReads.Load() != 1 || resumed.RolloutReplacement == nil || resumed.RolloutReplacement.PreviousDeploymentID != rollout ||
				!slices.Equal(resumed.RolloutReplacement.CandidateDeploymentIDs, []string{replacement}) {
				t.Fatalf("resume followed the replacement rollout: exit=%d reads=%d err=%v output=%s", code, routeReads.Load(), err, &stdout)
			}
		})
	}
}
