package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestWaitDebugAutoCapture(t *testing.T) {
	pending := json.RawMessage(`{"route_selection":{"requested_signal":"auto","status":"insufficient_evidence","summary":"The first rollout window is pending.","checks":[{"reason":"post_rollout_window_pending"}]}}`)
	selected := json.RawMessage(`{"route_selection":{"requested_signal":"auto","status":"selected","signal":"latency"}}`)
	t.Run("next closed window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := api.DebugRouteClientWindowEnd(time.Now()).Add(time.Minute + api.DebugRouteClientWindowDelay)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			var progress bytes.Buffer
			calls := 0
			got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
				calls++
				if calls == 1 {
					return pending, nil
				}
				if !time.Now().Equal(next) {
					t.Errorf("second capture began at %s, want %s", time.Now(), next)
				}
				return selected, nil
			}, &progress, nil)
			if err != nil || calls != 2 || !bytes.Equal(got, selected) ||
				!strings.Contains(progress.String(), "The first rollout window is pending.") || !strings.Contains(progress.String(), next.Format(time.RFC3339)) {
				t.Fatalf("capture=%s calls=%d error=%v progress=%s", got, calls, err, &progress)
			}
		})
	})
	t.Run("server backoff can outlast the next closed window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(time.Now()))
			time.Sleep(time.Until(next) - time.Second)
			want := time.Now().Add(time.Minute)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			calls := 0
			got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
				calls++
				if calls == 1 {
					problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
					problem.RetryAfterSeconds = new(int64(60))
					return nil, &api.APIError{Problem: *problem}
				}
				if !time.Now().Equal(want) {
					t.Errorf("retried at %s, want %s", time.Now(), want)
				}
				return selected, nil
			}, io.Discard, nil)
			if err != nil || calls != 2 || !bytes.Equal(got, selected) {
				t.Fatalf("capture=%s calls=%d error=%v", got, calls, err)
			}
		})
	})
	t.Run("keeps the latest completed capture at deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := api.DebugRouteClientWindowEnd(time.Now()).Add(time.Minute + api.DebugRouteClientWindowDelay)
			ctx, cancel := context.WithDeadline(context.Background(), next.Add(time.Second))
			defer cancel()
			newer := json.RawMessage(`{"route_selection":{"requested_signal":"auto","status":"insufficient_evidence","checks":[{"reason":"scoped_health_temporarily_unavailable"}]}}`)
			calls := 0
			got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
				calls++
				if calls == 1 {
					return pending, nil
				}
				return newer, nil
			}, io.Discard, nil)
			if !errors.Is(err, context.DeadlineExceeded) || calls != 2 || !bytes.Equal(got, newer) {
				t.Fatalf("capture=%s calls=%d error=%v", got, calls, err)
			}
		})
	})
	t.Run("saves the latest server backoff at deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			end := api.DebugRouteClientWindowEnd(start)
			next := debugAutoCaptureNextWindow(end)
			ctx, cancel := context.WithDeadline(t.Context(), next.Add(time.Second))
			defer cancel()
			payload := json.RawMessage(fmt.Sprintf(`{"route_selection":{"requested_signal":"auto","status":"insufficient_evidence","window_end":%q,"checks":[{"reason":"post_rollout_window_pending"}]}}`, end.Format(time.RFC3339)))
			calls := 0
			got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
				calls++
				if calls == 1 {
					return payload, nil
				}
				problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
				problem.RetryAfterSeconds = new(int64(90))
				return nil, &api.APIError{Problem: *problem}
			}, io.Discard, nil)
			var bundle struct {
				Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
			}
			if decodeErr := json.Unmarshal(got, &bundle); decodeErr != nil || bundle.Selection == nil ||
				!errors.Is(err, context.DeadlineExceeded) || calls != 2 {
				t.Fatalf("capture=%s calls=%d error=%v decode=%v", got, calls, err, decodeErr)
			}
			retryAt := debugAutoCaptureSavedRetryAt(debugBundleReview{selection: bundle.Selection, CapturedAt: start})
			if want := next.Add(90 * time.Second); retryAt == nil || !retryAt.Equal(want) {
				t.Fatalf("saved retry=%v, want %s", retryAt, want)
			}
		})
	})
	t.Run("keeps only the retry time from a structured reply at deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			deadline := time.Now().Add(time.Second)
			want := deadline.Add(90 * time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			got, err := waitDebugAutoCapture(ctx, func(ctx context.Context) (json.RawMessage, error) {
				<-ctx.Done()
				return json.RawMessage(fmt.Sprintf(`{"route_selection":{"requested_signal":"auto","status":"insufficient_evidence","retry_at":%q,"checks":[{"reason":"scoped_health_temporarily_unavailable"}]}}`, want.Format(time.RFC3339Nano))), nil
			}, io.Discard, pending)
			wantBundle, encodeErr := debugAutoCaptureWithRetryAt(pending, want)
			if encodeErr != nil || !errors.Is(err, context.DeadlineExceeded) || !bytes.Equal(got, wantBundle) {
				t.Fatalf("capture=%s error=%v, want %s (encode error=%v)", got, err, wantBundle, encodeErr)
			}
		})
	})
	temporary := &api.APIError{Problem: *api.ErrCapacity("fixture")}
	denied := &api.APIError{Problem: *api.NewProblem(http.StatusForbidden, "http_error", "Read failed", "fixture")}
	for _, tc := range []struct {
		name    string
		readErr error
		budget  time.Duration
		want    json.RawMessage
		wantErr error
		calls   int
	}{
		{"recovers after a temporary read failure", temporary, 3 * time.Minute, selected, nil, 3},
		{"retains the latest capture if the wait expires", temporary, time.Second, pending, context.DeadlineExceeded, 2},
		{"stops on access loss", denied, 3 * time.Minute, pending, denied, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				next := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(time.Now()))
				ctx, cancel := context.WithDeadline(context.Background(), next.Add(tc.budget))
				defer cancel()
				calls := 0
				got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
					calls++
					switch calls {
					case 1:
						return pending, nil
					case 2:
						return nil, tc.readErr
					default:
						return selected, nil
					}
				}, io.Discard, nil)
				want := tc.want
				if errors.Is(tc.wantErr, context.DeadlineExceeded) {
					retryAt := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(next))
					var retryErr error
					want, retryErr = debugAutoCaptureWithRetryAt(want, retryAt)
					if retryErr != nil {
						t.Fatal(retryErr)
					}
				}
				if !errors.Is(err, tc.wantErr) || calls != tc.calls || !bytes.Equal(got, want) {
					t.Fatalf("capture=%s calls=%d error=%v", got, calls, err)
				}
			})
		})
	}
	t.Run("saves the fallback after the first resumed read fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			next := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(time.Now()))
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
				return nil, temporary
			}, io.Discard, pending)
			var bundle struct {
				Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
			}
			if decodeErr := json.Unmarshal(got, &bundle); !errors.Is(err, context.DeadlineExceeded) || decodeErr != nil ||
				bundle.Selection == nil || bundle.Selection.RetryAt == nil || !bundle.Selection.RetryAt.Equal(next) {
				t.Fatalf("capture=%s error=%v decode=%v, want saved retry %s", got, err, decodeErr, next)
			}
		})
	})
	t.Run("saves a retry header returned at the deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			deadline := time.Now().Add(time.Second)
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
			problem.RetryAfterSeconds = new(int64(90))
			got, err := waitDebugAutoCapture(ctx, func(ctx context.Context) (json.RawMessage, error) {
				<-ctx.Done()
				return nil, &api.APIError{Problem: *problem}
			}, io.Discard, pending)
			want, encodeErr := debugAutoCaptureWithRetryAt(pending, deadline.Add(90*time.Second))
			if encodeErr != nil || !errors.Is(err, context.DeadlineExceeded) || !bytes.Equal(got, want) {
				t.Fatalf("capture=%s error=%v encode=%v, want %s", got, err, encodeErr, want)
			}
		})
	})
	for _, tc := range []struct {
		name, status, reason string
	}{
		{"both signals clear", "no_confirmed_regression", "no_latency_regression"},
		{"access denied", "insufficient_evidence", "route_access_denied"},
		{"scope changed", "insufficient_evidence", "route_scope_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, err := json.Marshal(map[string]any{"route_selection": mcpmanagement.TopRouteSelection{
					RequestedSignal: "auto", Status: tc.status, Checks: []mcpmanagement.TopRouteSignalCheck{
						{Reason: "route_samples_insufficient"}, {Reason: tc.reason},
					},
				}})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				var progress bytes.Buffer
				calls := 0
				got, err := waitDebugAutoCapture(ctx, func(context.Context) (json.RawMessage, error) {
					calls++
					return raw, nil
				}, &progress, nil)
				if err != nil || calls != 1 || !bytes.Equal(got, raw) || progress.Len() != 0 {
					t.Fatalf("capture=%s calls=%d error=%v progress=%s", got, calls, err, &progress)
				}
			})
		})
	}
	t.Run("deadline before the first capture", func(t *testing.T) {
		bundle, expired, err := runDebugBundleCapture(time.Nanosecond, nil, nil, func(ctx context.Context) (json.RawMessage, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		if len(bundle) != 0 || expired || err == nil || !strings.Contains(err.Error(), "before an automatic capture completed") {
			t.Fatalf("capture=%s expired=%v error=%v", bundle, expired, err)
		}
	})
	t.Run("rate limit before the first capture", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			problem := api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Rate limited", "fixture")
			problem.RetryAfterSeconds = new(int64(90))
			bundle, _, err := runDebugBundleCapture(time.Second, nil, nil, func(context.Context) (json.RawMessage, error) {
				return nil, &api.APIError{Problem: *problem}
			})
			var limited *api.APIError
			if len(bundle) != 0 || !errors.As(err, &limited) || limited.Problem.Status != http.StatusTooManyRequests ||
				limited.Problem.RetryAfterSeconds == nil || *limited.Problem.RetryAfterSeconds != 89 {
				t.Fatalf("capture=%s error=%v, want HTTP 429 with 89 seconds remaining", bundle, err)
			}
		})
	})
	t.Run("terminal refusal at the deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got, err := waitDebugAutoCapture(ctx, func(ctx context.Context) (json.RawMessage, error) {
				<-ctx.Done()
				return nil, denied
			}, io.Discard, pending)
			if len(got) != 0 || !errors.Is(err, denied) {
				t.Fatalf("capture=%s error=%v, want explicit refusal", got, err)
			}
		})
	})
	t.Run("saved retry time precedes first capture", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			retryAt := time.Now().Add(15 * time.Second)
			calls := 0
			bundle, expired, err := runDebugBundleCapture(time.Minute, &retryAt, nil, func(context.Context) (json.RawMessage, error) {
				calls++
				if !time.Now().Equal(retryAt) {
					t.Errorf("capture began at %s, want %s", time.Now(), retryAt)
				}
				return selected, nil
			})
			if err != nil || expired || calls != 1 || !bytes.Equal(bundle, selected) {
				t.Fatalf("capture=%s expired=%v calls=%d error=%v", bundle, expired, calls, err)
			}
		})
	})
}

func TestCmdDebugContinueDefersPendingCapture(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pending")
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Initialize the process-wide signal channels outside the fake clock.
	_, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	stop()
	synctest.Test(t, func(t *testing.T) {
		at := time.Now().UTC()
		windowEnd := api.DebugRouteRecoveryWindowEnd(at)
		want := windowEnd.Add(2*time.Minute + api.DebugRouteClientWindowDelay)
		bundle := fmt.Sprintf(`{"schema_version":%q,"generated_at":%q,"app":"checkout","app_id":"app-one","project_id":"project-one","environment_id":"stage-one","scope":"staging","status":"partial","route_selection":{"requested_signal":"auto","status":"insufficient_evidence","window_end":%q,"retry_at":%q,"checks":[{"reason":"route_capture_temporarily_unavailable"}]}}`,
			mcpmanagement.ScopedIncidentBundleSchema, at.Format(time.RFC3339Nano), windowEnd.Format(time.RFC3339), want.Format(time.RFC3339))
		path := filepath.Join(dir, debugIncidentBundleName)
		if err := os.WriteFile(path, []byte(bundle), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		old := osStdout
		osStdout = &out
		t.Cleanup(func() { osStdout = old })
		code := Run([]string{"--json", "debug", "continue", "--incident-dir", dir})
		var result debugIncidentContinuation
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 ||
			result.ActionTaken != "none" || result.State != "capture_pending" || result.Next.Kind != "resume_capture" ||
			result.Next.Reason != "route_capture_temporarily_unavailable" || result.Next.RetryAt == nil || !result.Next.RetryAt.Equal(want) {
			t.Fatalf("pending capture exit=%d decode=%v stdout=%s", code, err, &out)
		}
		direct := []string{"--json", "debug", "bundle", "--incident-dir", dir, "--resume-capture"}
		for _, wait := range []string{"0s", "1s"} {
			out.Reset()
			code = Run(append(slices.Clone(direct), "--wait", wait))
			var deferred debugIncidentContinuation
			if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 0 || deferred.ActionTaken != "none" ||
				deferred.Next.RetryAt == nil || !deferred.Next.RetryAt.Equal(want) || !time.Now().Equal(at) {
				t.Fatalf("direct resume wait=%s exit=%d decode=%v stdout=%s", wait, code, err, &out)
			}
		}
		preview := []string{"debug", "continue", "--incident-dir", dir, "--dry-run"}
		out.Reset()
		code = Run(append([]string{"--json"}, preview...))
		var plan debugIncidentContinuationPreview
		if err := json.Unmarshal(out.Bytes(), &plan); err != nil || code != 0 || plan.IncidentDir != dir ||
			plan.ActionTaken != "none" || plan.Action != "none" || plan.Reason != "outside_wait_budget" ||
			plan.Command != "" || plan.Next.RetryAt == nil || !plan.Next.RetryAt.Equal(want) {
			t.Fatalf("deferred preview exit=%d decode=%v stdout=%s", code, err, &out)
		}
		budget := (want.Sub(at) + time.Second).String()
		pinned := " debug continue --incident-dir " + recoveryArgument(dir) + " --wait " + budget
		preview = append(preview, "--wait", budget)
		out.Reset()
		code = Run(append([]string{"--json"}, preview...))
		plan = debugIncidentContinuationPreview{}
		if err := json.Unmarshal(out.Bytes(), &plan); err != nil || code != 0 ||
			plan.ActionTaken != "none" || plan.Action != "resume_capture" || len(plan.Fingerprint) != 64 ||
			!strings.HasSuffix(plan.Command, pinned+" --expect-plan "+plan.Fingerprint) {
			t.Fatalf("expected a capture plan within the wait budget: exit=%d decode=%v stdout=%s", code, err, &out)
		}
		out.Reset()
		if code := Run(preview); code != 0 || !strings.Contains(out.String(), "Would resume capture.") ||
			!strings.Contains(out.String(), "Eligible at "+want.Format(time.RFC3339Nano)) || !strings.Contains(out.String(), pinned) ||
			!time.Now().Equal(at) {
			t.Fatalf("preview should show the command and return immediately: exit=%d stdout=%s", code, &out)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatalf("deferred capture or preview changed the incident: %v %v", entries, err)
		}
		updated := make(chan error, 1)
		go func() {
			time.Sleep(want.Sub(at) / 2)
			updated <- os.WriteFile(path, []byte(bundle+"\n"), 0o600)
		}()
		out.Reset()
		code = Run([]string{"--json", "debug", "continue", "--incident-dir", dir, "--wait", budget, "--expect-plan", plan.Fingerprint})
		if err := <-updated; err != nil {
			t.Fatal(err)
		}
		var changed debugIncidentContinuationPreview
		if err := json.Unmarshal(out.Bytes(), &changed); err != nil || code != 1 || time.Now().Before(want) ||
			changed.Outcome != "plan_changed" || changed.ActionTaken != "none" || changed.Action != "resume_capture" ||
			changed.Fingerprint == "" || changed.Fingerprint == plan.Fingerprint {
			t.Fatalf("guard should recheck the capture after waiting: exit=%d decode=%v stdout=%s", code, err, &out)
		}
	})
}

func TestCmdDebugResumeCaptureWaitExpiresBeforeRead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "incident")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	captured := time.Now().UTC().Add(-3 * time.Minute)
	end := api.DebugRouteClientWindowEnd(captured)
	bundle := fmt.Sprintf(`{"schema_version":%q,"generated_at":%q,"app":"checkout","app_id":"app-one","project_id":"project-one","environment_id":"stage-one","scope":"staging","status":"partial","route_selection":{"requested_signal":"auto","status":"insufficient_evidence","window_end":%q,"checks":[{"reason":"route_capture_temporarily_unavailable"}]}}`,
		mcpmanagement.ScopedIncidentBundleSchema, captured.Format(time.RFC3339Nano), end.Format(time.RFC3339))
	path := filepath.Join(dir, debugIncidentBundleName)
	if err := os.WriteFile(path, []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected capture read: %s", r.URL)
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	for _, command := range [][]string{{"continue"}, {"bundle", "--resume-capture"}} {
		out.Reset()
		args := append([]string{"--json", "debug"}, command...)
		code := Run(append(args, "--incident-dir", dir, "--wait", "1ns"))
		var result debugIncidentContinuation
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 || !result.WaitTimedOut ||
			result.ActionTaken != "none" || result.State != "capture_pending" || result.Next.Kind != "resume_capture" ||
			result.Next.Command == "" {
			t.Fatalf("%v exit=%d decode=%v stdout=%s", command, code, err, &out)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != debugIncidentBundleName {
		t.Fatalf("an expired wait changed the incident files: %v %v", entries, err)
	}
	if saved, err := os.ReadFile(path); err != nil || string(saved) != bundle {
		t.Fatalf("an expired wait changed the saved capture: %s %v", saved, err)
	}
}

func TestReadDebugIncidentCaptureHistoryRetainsLongestBackoff(t *testing.T) {
	now := time.Now().UTC()
	capturedAt := now.Add(-5 * time.Minute)
	laterRetry, earlierRetry := now.Add(90*time.Second), now.Add(60*time.Second)
	review := func(at time.Time, retryAt *time.Time) debugBundleReview {
		return debugBundleReview{
			CapturedAt:   at,
			captureScope: debugCaptureScope{App: "checkout", AppID: "app-one", Scope: api.DefaultEnvScope},
			selection: &mcpmanagement.TopRouteSelection{
				RequestedSignal: "auto", Status: "insufficient_evidence", RetryAt: retryAt,
				Checks: []mcpmanagement.TopRouteSignalCheck{{Reason: "route_discovery_temporarily_unavailable"}},
			},
		}
	}
	for _, tc := range []struct {
		name      string
		lastAt    time.Time
		wantRetry time.Time
	}{
		{"overlapping retry updates", capturedAt, laterRetry},
		{"a fresh capture", capturedAt.Add(time.Minute), earlierRetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, active, err := readDebugIncidentCaptureHistory(func(name string) (debugBundleReview, error) {
				switch name {
				case debugIncidentBundleName:
					return review(capturedAt, nil), nil
				case "capture-01.json":
					return review(capturedAt, &laterRetry), nil
				case "capture-02.json":
					return review(tc.lastAt, &earlierRetry), nil
				default:
					return debugBundleReview{}, os.ErrNotExist
				}
			}, func() ([]string, error) { return []string{"capture-01.json", "capture-02.json"}, nil })
			if err != nil {
				t.Fatal(err)
			}
			if retryAt := debugAutoCaptureSavedRetryAt(active); retryAt == nil || !retryAt.Equal(tc.wantRetry) {
				t.Fatalf("active retry time=%v, want %s", retryAt, tc.wantRetry)
			}
		})
	}
}

func TestCmdDebugResumeCaptureSavesFirstReadBackoff(t *testing.T) {
	for _, wait := range []string{"", "1s"} {
		name := "without wait"
		if wait != "" {
			name = "bounded wait"
		}
		t.Run(name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Path != "/v1/apps/checkout/routes" || r.URL.Query().Get("environment") != "staging" {
					t.Errorf("unexpected capture request: %s", r.URL)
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

			dir := filepath.Join(t.TempDir(), "incident")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			captured := time.Now().UTC().Add(-3 * time.Minute)
			end := api.DebugRouteClientWindowEnd(captured)
			original := fmt.Sprintf(`{"schema_version":%q,"generated_at":%q,"app":"checkout","app_id":"app-one","project_id":"project-one","environment_id":"stage-one","scope":"staging","status":"partial","route_selection":{"requested_signal":"auto","status":"insufficient_evidence","window_end":%q,"checks":[{"reason":"route_capture_temporarily_unavailable"}]}}`,
				mcpmanagement.ScopedIncidentBundleSchema, captured.Format(time.RFC3339Nano), end.Format(time.RFC3339))
			path := filepath.Join(dir, debugIncidentBundleName)
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			args := []string{"--json", "debug", "bundle", "--incident-dir", dir, "--resume-capture"}
			if wait != "" {
				args = append(args, "--wait", wait)
			}
			code := Run(args)
			var receipt struct {
				Path         string
				WaitTimedOut bool                             `json:"wait_timed_out"`
				Selection    *mcpmanagement.TopRouteSelection `json:"route_selection"`
			}
			if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || receipt.WaitTimedOut != (wait != "") ||
				receipt.Path == "" || receipt.Path == path || receipt.Selection == nil || receipt.Selection.RetryAt == nil ||
				receipt.Selection.RetryAt.Sub(start) < 90*time.Second || reads.Load() != 1 {
				t.Fatalf("resume lost the first backoff: exit=%d reads=%d decode=%v stdout=%s stderr=%s", code, reads.Load(), err, &out, &stderr)
			}
			if current, err := os.ReadFile(path); err != nil || string(current) != original {
				t.Fatalf("resume changed the original capture: %v", err)
			}
			out.Reset()
			code = Run([]string{"--json", "debug", "continue", "--incident-dir", dir})
			var deferred debugIncidentContinuation
			if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 0 || deferred.ActionTaken != "none" ||
				reads.Load() != 1 || !deferred.RecordedAt.Equal(captured) ||
				deferred.Next.RetryAt == nil || !deferred.Next.RetryAt.Equal(*receipt.Selection.RetryAt) {
				t.Fatalf("continue ignored the saved backoff: exit=%d reads=%d decode=%v stdout=%s stderr=%s", code, reads.Load(), err, &out, &stderr)
			}
			out.Reset()
			code = Run(args)
			if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || code != 0 || deferred.ActionTaken != "none" || reads.Load() != 1 {
				t.Fatalf("second resume ignored the saved backoff: exit=%d reads=%d decode=%v stdout=%s stderr=%s", code, reads.Load(), err, &out, &stderr)
			}
		})
	}
}

func TestCmdDebugResumeCaptureRetainsRetryThroughScopeTimeout(t *testing.T) {
	captured := time.Now().UTC().Add(-5 * time.Minute)
	end := api.DebugRouteClientWindowEnd(captured)
	bundle := fmt.Sprintf(`{"schema_version":%q,"generated_at":%q,"app":"checkout","app_id":"app-one","project_id":"project-one","scope":"default","status":"partial","route_selection":{"requested_signal":"auto","status":"insufficient_evidence","window_end":%q,"checks":[{"reason":"route_capture_temporarily_unavailable"}]}}`,
		mcpmanagement.ScopedIncidentBundleSchema, captured.Format(time.RFC3339Nano), end.Format(time.RFC3339))
	dir := filepath.Join(t.TempDir(), "incident")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, debugIncidentBundleName), []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	var scopes, health atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/checkout":
			if scopes.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "checkout", ProjectID: "project-one"})
			} else {
				<-r.Context().Done()
			}
		case "/v1/apps/checkout/health":
			health.Add(1)
			api.WriteProblem(w, api.ErrCapacity("fixture").WithHeader("Retry-After", "90"))
		default:
			t.Errorf("unexpected capture request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	start := time.Now()
	code := Run([]string{"--json", "debug", "continue", "--incident-dir", dir, "--wait", "1s"})
	var result debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || code != 0 || !result.WaitTimedOut ||
		scopes.Load() != 2 || health.Load() != 1 || result.Next.RetryAt == nil || result.Next.RetryAt.Sub(start) < 90*time.Second ||
		!result.RecordedAt.Equal(captured) || result.Next.Reason != "route_capture_temporarily_unavailable" {
		t.Fatalf("resume lost the retry or replaced the previous observation: exit=%d reads=%d/%d decode=%v stdout=%s", code, scopes.Load(), health.Load(), err, &out)
	}
}

func TestCmdDebugBundleAutoWaitSavesTimedOutCapture(t *testing.T) {
	const app, release = "checkout", "serving-release"
	var regressed, replacedScope, healthUnavailable atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		environmentID := "stage-1"
		if replacedScope.Load() {
			environmentID = "replacement-stage"
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/" + app:
			_ = enc.Encode(api.AppResponse{ID: "app-1", Slug: app, ProjectID: "project-1"})
		case "/v1/apps/" + app + "/routes":
			if r.URL.Query().Get("environment") != "staging" {
				t.Errorf("unexpected target lookup: %s", r.URL)
			}
			_ = enc.Encode(api.AppRoutesResponse{AppID: "app-1", Slug: app, ProjectID: "project-1", EnvironmentID: environmentID, Scope: "staging"})
		case "/v1/apps/" + app + "/health":
			if healthUnavailable.Load() {
				api.WriteProblem(w, api.ErrCapacity("health temporarily unavailable"))
				return
			}
			_ = enc.Encode(api.AppHealthResponse{AppID: "app-1", ProjectID: "project-1", EnvironmentID: environmentID, Scope: "staging",
				Status: "healthy", Phase: "serving", EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 120,
				ServingDeploymentIDs: []string{release}})
		case "/v1/apps/" + app + "/debug/requests/route-discovery":
			q := r.URL.Query()
			until, err := time.Parse(time.RFC3339, q.Get("until"))
			if err != nil || q.Get("environment") != "staging" {
				t.Errorf("unexpected discovery request: %s", r.URL)
			}
			report := api.DebugRouteDiscovery{AppID: "app-1", ProjectID: "project-1", EnvironmentID: environmentID, Scope: "staging",
				WindowStart: until.Add(-api.AppHealthMetricsWindow), WindowEnd: until,
				ServingDeploymentIDs: []string{release}, Coverage: "observed_only"}
			if q.Get("signal") == "latency" {
				if regressed.Load() {
					report.Latency = &api.DebugRouteLatencyFinding{
						Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, BaselineBasis: "preceding_window",
						Baseline: api.DebugRouteLatencyWindow{WindowStart: report.WindowStart.Add(-api.AppHealthMetricsWindow),
							WindowEnd: report.WindowStart, DeploymentID: release, RequestCount: 150, P95MS: 100},
						Current: api.DebugRouteLatencyWindow{WindowStart: report.WindowStart, WindowEnd: until,
							DeploymentID: release, RequestCount: 180, P95MS: 600},
					}
				} else {
					report.Reason, report.Coverage = "post_rollout_window_pending", "unavailable"
				}
			}
			_ = enc.Encode(report)
		default:
			t.Errorf("unexpected API read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	dir := filepath.Join(t.TempDir(), "checkout incident")
	statusArgs := []string{"debug", "status", "--incident-dir", dir}
	readStatus := func(state, action, command string) debugIncidentStatus {
		t.Helper()
		out.Reset()
		stderr.Reset()
		exit := Run(append([]string{"--json"}, statusArgs...))
		var status debugIncidentStatus
		if err := json.Unmarshal(out.Bytes(), &status); err != nil || exit != 0 || stderr.Len() != 0 ||
			status.SchemaVersion != debugIncidentStatusSchema || status.App != app || status.Scope != "staging" ||
			status.State != state || status.Next.Kind != action || !strings.HasSuffix(status.Next.Command, command) {
			t.Fatalf("incident status exit=%d decode=%v stdout=%s stderr=%s", exit, err, &out, &stderr)
		}
		return status
	}
	healthUnavailable.Store(true)
	exit := Run([]string{"--json", "debug", "bundle", "--wait", "4s", app, "--environment", "staging",
		"--top-route", "--signal", "auto", "--incident-dir", dir})
	healthUnavailable.Store(false)
	var receipt struct {
		Status       string                           `json:"status"`
		WaitTimedOut bool                             `json:"wait_timed_out"`
		Path         string                           `json:"path"`
		Selection    *mcpmanagement.TopRouteSelection `json:"route_selection"`
	}
	if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || exit != 0 || receipt.Status != "partial" || !receipt.WaitTimedOut ||
		receipt.Selection == nil || len(receipt.Selection.Checks) != 1 || receipt.Selection.Checks[0].Reason != "scoped_health_temporarily_unavailable" ||
		stderr.Len() != 0 {
		t.Fatalf("capture exit=%d decode=%v stdout=%s stderr=%s", exit, err, &out, &stderr)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != debugIncidentBundleName {
		t.Fatalf("expected only the final incident bundle: %v %v", entries, err)
	}
	original, err := os.ReadFile(receipt.Path)
	if err != nil {
		t.Fatal(err)
	}
	var scope debugCaptureScope
	if err := json.Unmarshal(original, &scope); err != nil || scope.EnvironmentID != "stage-1" {
		t.Fatalf("capture lost its environment identity: %+v %v", scope, err)
	}
	out.Reset()
	if exit := Run([]string{"debug", "bundle", "--report", receipt.Path}); exit != 0 ||
		!strings.Contains(out.String(), "Capture wait expired.") || !strings.Contains(out.String(), "scoped health is temporarily unavailable") {
		t.Fatalf("offline review lost the capture timeout or evidence: exit=%d %s", exit, &out)
	}
	out.Reset()
	if exit := Run([]string{"debug", "handoff", "--incident-dir", dir}); exit != 0 || !strings.Contains(out.String(), "**Capture wait** Expired") {
		t.Fatalf("handoff lost the capture timeout: exit=%d %s", exit, &out)
	}
	directoryFlag := " --incident-dir " + recoveryArgument(dir)
	pending := readStatus("capture_pending", "resume_capture", " debug continue"+directoryFlag)
	if !pending.WaitTimedOut || pending.Finding == "" || pending.Next.Reason != "scoped_health_temporarily_unavailable" || pending.Next.RetryAt == nil {
		t.Fatalf("saved status omitted the pending capture evidence: %+v", pending)
	}
	stderr.Reset()
	if exit := Run([]string{"debug", "continue", "--incident-dir", dir, "--after", time.Now().UTC().Format(time.RFC3339Nano)}); exit != 1 ||
		!strings.Contains(stderr.String(), "capture a usable verification baseline") {
		t.Fatalf("continue accepted a change before baseline creation: exit=%d %s", exit, &stderr)
	}

	// Move the saved window back for the live resume assertions below.
	agePendingCapture := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		var selection map[string]json.RawMessage
		if err := json.Unmarshal(fields["route_selection"], &selection); err != nil {
			t.Fatal(err)
		}
		end := api.DebugRouteClientWindowEnd(time.Now().Add(-2 * time.Minute))
		selection["window_end"], _ = json.Marshal(end)
		delete(selection, "retry_at")
		fields["route_selection"], err = json.Marshal(selection)
		if err != nil {
			t.Fatal(err)
		}
		data, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	original = agePendingCapture(receipt.Path)
	// A report saved before a check could complete belongs to the original
	// capture, even after a usable baseline is published.
	out.Reset()
	if exit := Run([]string{"--json", "debug", "verify", "--incident-dir", dir, "--wait", "1ns"}); exit != 2 ||
		!strings.Contains(out.String(), debugVerifyWaitExpired) {
		t.Fatalf("expected an earlier timeout report: exit=%d %s", exit, &out)
	}
	resume := []string{"debug", "bundle", "--incident-dir", dir, "--resume-capture"}
	replacedScope.Store(true)
	out.Reset()
	stderr.Reset()
	if exit := Run(resume); exit != 1 || !strings.Contains(stderr.String(), "saved app or environment identity") {
		t.Fatalf("resume accepted a replacement environment: exit=%d stdout=%s stderr=%s", exit, &out, &stderr)
	}
	replacedScope.Store(false)
	out.Reset()
	var pendingReceipt struct{ Path string }
	exit = Run(append([]string{"--json"}, resume...))
	if err := json.Unmarshal(out.Bytes(), &pendingReceipt); exit != 0 || err != nil ||
		!strings.HasPrefix(filepath.Base(pendingReceipt.Path), debugIncidentCapturePrefix) {
		t.Fatalf("pending resume did not append a capture: exit=%d %s", exit, &out)
	}
	agePendingCapture(pendingReceipt.Path)
	regressed.Store(true)
	out.Reset()
	continueArgs := []string{"--json", "debug", "continue", "--incident-dir", dir}
	exit = Run(continueArgs)
	var resumed debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &resumed); err != nil || exit != 0 ||
		resumed.SchemaVersion != debugIncidentContinuationSchema || resumed.ActionTaken != "resume_capture" ||
		resumed.State != "baseline_ready" || resumed.Next.Kind != "verify" {
		t.Fatalf("continue did not stop after capture: exit=%d err=%v %s", exit, err, &out)
	}
	if current, err := os.ReadFile(receipt.Path); err != nil || !bytes.Equal(original, current) {
		t.Fatalf("resume changed the original bundle: %v", err)
	}
	baseline, err := os.ReadFile(filepath.Join(dir, debugIncidentResumedBaseline))
	if err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if exit := Run([]string{"debug", "verify", "--incident-dir", dir, "--resume-latest"}); exit != 1 ||
		!strings.Contains(stderr.String(), "no verification reports for this bundle") {
		t.Fatalf("resume selected a check from another capture: exit=%d %s", exit, &stderr)
	}
	ready := readStatus("baseline_ready", "verify", " debug verify"+directoryFlag)
	if ready.WaitTimedOut || ready.Verdict != "" || ready.Route == nil || ready.Route.Path != "/checkout" {
		t.Fatalf("saved status did not identify the new baseline: %+v", ready)
	}
	out.Reset()
	exit = Run([]string{"--json", "debug", "verify", "--incident-dir", dir, "--after", time.Now().UTC().Format(time.RFC3339Nano)})
	var verification debugVerificationReport
	if err := json.Unmarshal(out.Bytes(), &verification); err != nil || exit != 2 || verification.RecoveryVerification == nil ||
		verification.Latency == nil || verification.IncidentSHA256 != debugVerificationIncidentDigest(baseline) {
		t.Fatalf("verification did not use the resumed baseline: exit=%d err=%v %s", exit, err, &out)
	}
	server.Close()
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	out.Reset()
	exit = Run(append(continueArgs, "--wait", "1s"))
	var deferred debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &deferred); err != nil || exit != 0 || deferred.ActionTaken != "none" ||
		deferred.Next.Kind != "resume_verification" || deferred.Next.RetryAt == nil ||
		verification.RetryAt == nil || !deferred.Next.RetryAt.Equal(*verification.RetryAt) {
		t.Fatalf("continue did not defer the retry offline: exit=%d err=%v %s", exit, err, &out)
	}
	status := readStatus("inconclusive", "resume_verification", " debug verify"+directoryFlag+" --resume-latest")
	if status.Verdict != verification.Verdict || status.Next.Reason != verification.Reason ||
		status.Next.RetryAt == nil || verification.RetryAt == nil || !status.Next.RetryAt.Equal(*verification.RetryAt) ||
		!status.RecordedAt.Equal(verification.CheckedAt) {
		t.Fatalf("offline status lost the saved verification: %+v", status)
	}
	out.Reset()
	if exit := Run(statusArgs); exit != 0 ||
		!strings.Contains(out.String(), "Eligible at "+verification.RetryAt.Format(time.RFC3339Nano)) ||
		!strings.Contains(out.String(), status.Summary) || strings.Count(out.String(), "  Next ") != 1 {
		t.Fatalf("unexpected text status: exit=%d %s", exit, &out)
	}
	stderr.Reset()
	if exit := Run(append(statusArgs, "--routes")); exit != 1 || !strings.Contains(stderr.String(), "use --incident-dir DIR on its own") {
		t.Fatalf("offline status accepted a live flag: exit=%d %s", exit, &stderr)
	}
	t.Setenv("FAAS_API", server.URL)
	out.Reset()
	exit = Run([]string{"--json", "debug", "handoff", "--incident-dir", dir})
	var handoff debugHandoffReport
	if err := json.Unmarshal(out.Bytes(), &handoff); err != nil || exit != 0 || len(handoff.Captures) != 3 ||
		!handoff.Captures[0].WaitTimedOut || handoff.Captures[1].BaselineReady || !handoff.Captures[2].BaselineReady ||
		len(handoff.Timeline) != 2 || handoff.Timeline[0].Capture != debugIncidentBundleName ||
		handoff.Timeline[1].Capture != debugIncidentResumedBaseline || !handoff.Incident.Verification.Ready {
		t.Fatalf("handoff lost the capture history or source: exit=%d err=%v %s", exit, err, &out)
	}
	out.Reset()
	if exit := Run([]string{"debug", "handoff", "--incident-dir", dir}); exit != 0 ||
		!strings.Contains(out.String(), "## Capture history") || !strings.Contains(out.String(), "first full post-rollout window") {
		t.Fatalf("Markdown handoff lost the original gap: exit=%d %s", exit, &out)
	}
	stderr.Reset()
	if exit := Run(resume); exit != 1 || !strings.Contains(stderr.String(), "already has a verification baseline") {
		t.Fatalf("resume did not retain the first usable baseline: exit=%d %s", exit, &stderr)
	}

	// A later conclusive check replaces the earlier retry guidance.
	// An unusable API base must not interfere with reading the saved status.
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	directory, err := openDebugIncidentDirectory(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = directory.root.Close() })
	recovered := *verification.RecoveryVerification
	recovered.CheckedAt = recovered.CheckedAt.Add(time.Second)
	recovered.Verdict, recovered.Reason, recovered.Summary = "recovered", "latency_recovered", "Route latency recovered."
	recovered.RetryAt = nil
	final := newDebugVerificationReport(&recovered, false, recovered.StartupGroup)
	final.IncidentSHA256 = verification.IncidentSHA256
	if _, err := directory.appendReport(final); err != nil {
		t.Fatal(err)
	}
	status = readStatus("recovered", "handoff", " debug handoff"+directoryFlag)
	if status.Next.RetryAt != nil || status.Summary != recovered.Summary || !status.RecordedAt.Equal(recovered.CheckedAt) {
		t.Fatalf("recovered status retained stale guidance: %+v", status)
	}
	out.Reset()
	exit = Run(continueArgs)
	var finished debugIncidentContinuation
	if err := json.Unmarshal(out.Bytes(), &finished); err != nil || exit != 0 || finished.ActionTaken != "none" ||
		finished.State != "recovered" || finished.Next.Kind != "handoff" {
		t.Fatalf("continue did not stop at handoff offline: exit=%d err=%v %s", exit, err, &out)
	}
}
