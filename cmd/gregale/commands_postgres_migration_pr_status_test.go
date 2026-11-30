package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func passingPostgresMigrationPR(base, head string) api.PostgresMigrationPullRequest {
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}
	return api.PostgresMigrationPullRequest{
		App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "passed",
		Run: &api.PostgresMigrationRehearsal{
			RunID: "3226f622-5923-4b47-b5f6-b1a645274070", BaseSHA: base, HeadSHA: head,
			Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke,
		},
	}
}

func TestPostgresMigrationWaitStopsOnTerminalEvidence(t *testing.T) {
	base, head, advanced := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, tc := range []struct {
		result api.PostgresMigrationPullRequest
		want   string
	}{
		{passingPostgresMigrationPR(advanced, head), "stale"},
		{passingPostgresMigrationPR(base, advanced), "stale"},
		{api.PostgresMigrationPullRequest{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "failed"}, "failed"},
		{api.PostgresMigrationPullRequest{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "blocked"}, "blocked"},
	} {
		t.Run(tc.want+"/"+tc.result.BaseSHA[:1]+tc.result.HeadSHA[:1], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				started := time.Now()
				requests := 0
				read := func(context.Context) (postgresMigrationPRStatusResult, error) {
					requests++
					result := tc.result
					if requests == 1 {
						result = api.PostgresMigrationPullRequest{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "running"}
					}
					assessment := postgresrehearsal.AssessPullRequest(result, base, head)
					return postgresMigrationPRStatusResult{PostgresMigrationPullRequest: result, Readiness: &assessment.Readiness}, nil
				}
				out, err := observePostgresMigrationPRStatus(ctx, read, true)
				if err != nil || out.Readiness == nil || out.Readiness.Status != tc.want || out.Readiness.Passed ||
					requests != 2 || time.Since(started) != postgresMigrationPRPollInterval {
					t.Fatalf("requests=%d elapsed=%s out=%+v err=%v", requests, time.Since(started), out, err)
				}
			})
		})
	}
}

func TestPostgresMigrationWaitForCurrentPair(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, status := range []string{"checking", "stale"} {
		t.Run(status, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reads := 0
				result, err := observePostgresMigrationPRStatus(t.Context(), func(context.Context) (postgresMigrationPRStatusResult, error) {
					reads++
					out := passingPostgresMigrationPR(base, head)
					if reads == 1 {
						out.Status, out.Code, out.Run = status, "commit_pair_changed", nil
					}
					assessment := postgresrehearsal.AssessPullRequest(out, base, head)
					return postgresMigrationPRStatusResult{PostgresMigrationPullRequest: out, Readiness: &assessment.Readiness}, nil
				}, true)
				if err != nil || reads != 2 || result.Readiness == nil || !result.Readiness.Passed {
					t.Fatalf("wait ended before the current pair passed: reads=%d result=%+v err=%v", reads, result, err)
				}
			})
		})
	}
}

func TestPostgresMigrationWaitKeepsObservationOnInterrupt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			time.Sleep(time.Second)
			cancel()
		}()
		last, err := observePostgresMigrationPRStatus(ctx, func(context.Context) (postgresMigrationPRStatusResult, error) {
			return postgresMigrationPRStatusResult{
				PostgresMigrationPullRequest: api.PostgresMigrationPullRequest{App: "orders", PR: 42, Status: "queued"},
				Readiness:                    &postgresrehearsal.PullRequestReadiness{Status: "pending", Code: "rehearsal_pending"},
			}, nil
		}, true)
		if !errors.Is(err, context.Canceled) || last.Status != "queued" || last.Readiness.Status != "pending" {
			t.Fatalf("lost the last observation: %+v (%v)", last, err)
		}
	})
}

func TestPostgresMigrationWaitCLI(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		name, timeout, wantStatus, wantReadiness, wantWaitCode string
		wantExit, wantRequests                                 int32
	}{
		{"pending to passed", "20s", "passed", "passed", "", 0, 2},
		{"pending at deadline", "1s", "queued", "pending", "rehearsal_wait_timeout", 3, 1},
		{"deadline during first request", "1s", "unverified", "unverified", "rehearsal_wait_timeout", 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			requestCanceled := make(chan struct{})
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/pull-requests/42" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				request := requests.Add(1)
				if tc.wantStatus == "unverified" {
					select {
					case <-r.Context().Done():
						close(requestCanceled)
					case <-time.After(10 * time.Second):
						t.Error("the wait deadline did not cancel the request")
					}
					return
				}
				result := api.PostgresMigrationPullRequest{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "queued"}
				if request > 1 {
					result = passingPostgresMigrationPR(base, head)
				}
				_ = json.NewEncoder(w).Encode(result)
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
			var stdout, stderr bytes.Buffer
			previousOut, previousErr := osStdout, osStderr
			osStdout, osStderr = &stdout, &stderr
			t.Cleanup(func() { osStdout, osStderr = previousOut, previousErr })

			exit := run([]string{"--non-interactive", "--json", "postgres", "migration", "status", "--app", "orders", "--pr", "42",
				"--base-sha", base, "--head-sha", head, "--require-pass", "--wait", "--timeout", tc.timeout})
			if exit != int(tc.wantExit) || requests.Load() != tc.wantRequests {
				t.Fatalf("exit=%d, requests=%d, stdout=%q stderr=%q", exit, requests.Load(), stdout.String(), stderr.String())
			}
			var got postgresMigrationPRStatusResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Status != tc.wantStatus || got.Readiness == nil ||
				got.Readiness.Status != tc.wantReadiness || got.Readiness.Passed != (exit == 0) {
				t.Fatalf("unexpected final result %s: %v", &stdout, err)
			}
			if tc.wantWaitCode == "" {
				if got.Wait != nil {
					t.Fatalf("completed result had a wait failure: %+v", got.Wait)
				}
			} else if got.Wait == nil || got.Wait.Status != "timed_out" || got.Wait.Code != tc.wantWaitCode {
				t.Fatalf("unexpected wait outcome: %+v", got.Wait)
			}
			if tc.wantStatus == "unverified" {
				if got.Code != "rehearsal_status_unobserved" || got.BaseSHA != "" || got.HeadSHA != "" {
					t.Fatalf("reported an unobserved response: %s", &stdout)
				}
				select {
				case <-requestCanceled:
				case <-time.After(time.Second):
					t.Fatal("the in-flight read survived the deadline")
				}
			} else if strings.Count(stderr.String(), "Waiting for PostgreSQL rehearsal") != 1 {
				t.Fatalf("expected one stderr progress line: %s", &stderr)
			}
		})
	}
}
