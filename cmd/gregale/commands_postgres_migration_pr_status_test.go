package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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

func TestPostgresMigrationWaitRetriesTemporaryReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		capacity := &api.APIError{Problem: *api.ErrCapacity("could not read the rehearsal")}
		pending := postgresMigrationPRStatusResult{
			PostgresMigrationPullRequest: api.PostgresMigrationPullRequest{App: "orders", PR: 42, Status: "queued"},
			Readiness:                    &postgresrehearsal.PullRequestReadiness{Status: "pending"},
		}
		passed := postgresMigrationPRStatusResult{
			PostgresMigrationPullRequest: api.PostgresMigrationPullRequest{App: "orders", PR: 42, Status: "passed"},
			Readiness:                    &postgresrehearsal.PullRequestReadiness{Status: "passed", Passed: true},
		}
		var reads []time.Duration
		read := func(context.Context) (postgresMigrationPRStatusResult, error) {
			reads = append(reads, time.Since(start))
			switch len(reads) {
			case 1, 3:
				return postgresMigrationPRStatusResult{}, api.WithReadRetryAt(capacity, time.Now().Add(8*time.Second))
			case 2:
				return pending, nil
			default:
				return passed, nil
			}
		}
		out, err := observePostgresMigrationPRStatus(ctx, read, true)
		want := []time.Duration{0, 8 * time.Second, 13 * time.Second, 21 * time.Second}
		if err != nil || out.Readiness == nil || !out.Readiness.Passed || !slices.Equal(reads, want) {
			t.Fatalf("wait returned %+v (%v) with reads at %v, want %v", out, err, reads, want)
		}

		reads = nil
		_, err = observePostgresMigrationPRStatus(ctx, read, false)
		if !api.TransientReadError(err) || len(reads) != 1 {
			t.Fatalf("one-shot read returned %v after %d requests", err, len(reads))
		}
	})
}

func TestPostgresMigrationWaitCLI(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const migration = "apps/orders/migrations/003.sql"
	for _, tc := range []struct {
		name, timeout, wantStatus, wantReadiness, wantWaitCode string
		wantExit, wantRequests                                 int32
		writer                                                 bool
	}{
		{"pending to passed", "20s", "passed", "passed", "", 0, 2, false},
		{"pending at deadline", "1s", "queued", "pending", "rehearsal_wait_timeout", 3, 1, false},
		{"deadline during first request", "1s", "unverified", "unverified", "rehearsal_wait_timeout", 3, 1, false},
		{"writer pending after smoke", "20s", "passed", "passed", "", 0, 2, true},
		{"writer pending at deadline", "1s", "passed", "pending", "rehearsal_wait_timeout", 3, 1, true},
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
				if tc.writer {
					result = passingPostgresMigrationPR(base, head)
					result.AppRoot, result.Run.TestedPostgresMajor = "apps/orders", 16
					result.WriterCompatibility = &api.PostgresMigrationWriterCompatibility{
						Status: "pending", Code: "writer_rehearsal_running", Path: migration,
						FixturePath: "apps/orders/rehearsal/writers/003.json", RunID: postgresrehearsal.WriterRehearsalID(result.Run.RunID),
					}
					if request > 1 {
						writer := result.WriterCompatibility
						writer.Status, writer.Code, writer.PostgresMajor = "passed", postgresrehearsal.WriterGatePassed, 16
						writer.Cases = []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
							Name: "checkout", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
						}}}
					}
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

			args := []string{"--non-interactive", "--json", "postgres", "migration", "status", "--app", "orders", "--pr", "42",
				"--base-sha", base, "--head-sha", head, "--wait", "--timeout", tc.timeout}
			if tc.writer {
				args = append(args, "--require-writer-pass", "--writer-migration", migration)
			} else {
				args = append(args, "--require-pass")
			}
			exit := run(args)
			if exit != int(tc.wantExit) || requests.Load() != tc.wantRequests {
				t.Fatalf("exit=%d, requests=%d, stdout=%q stderr=%q", exit, requests.Load(), stdout.String(), stderr.String())
			}
			var got postgresMigrationPRStatusResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Status != tc.wantStatus || got.Readiness == nil ||
				got.Readiness.Status != tc.wantReadiness || got.Readiness.Passed != (exit == 0) {
				t.Fatalf("unexpected final result %s: %v", &stdout, err)
			}
			if tc.writer {
				wantCode := "writer_rehearsal_running"
				if exit == 0 {
					wantCode = postgresrehearsal.WriterGatePassed
				}
				if got.Readiness.Code != wantCode {
					t.Fatalf("writer gate result: %+v", got.Readiness)
				}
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

func TestPostgresMigrationWriterGatePrintsRerun(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const root = "apps/jane's orders"
	const migration = root + "/migrations/003.sql"
	report := passingPostgresMigrationPR(base, head)
	report.AppRoot, report.Run.TestedPostgresMajor = root, 16
	report.WriterCompatibility = &api.PostgresMigrationWriterCompatibility{
		Status: "failed", Code: "writer_cases_failed", Path: migration, FixturePath: root + "/rehearsal/writers/003.json",
		RunID: postgresrehearsal.WriterRehearsalID(report.Run.RunID), PostgresMajor: 16,
		Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
			Name: "legacy-writer", Status: "failed", Code: "writer_parity_mismatch", Check: "parity", RowsAffected: 1,
		}}},
	}
	verdict := postgresrehearsal.AssessPullRequest(report, base, head).RequireWriterCompatibility(migration)
	var output bytes.Buffer
	oldOutput, oldJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &output, false
	t.Cleanup(func() { osStdout, jsonOutput = oldOutput, oldJSON })
	exit := renderPostgresMigrationPRStatus(postgresMigrationPRStatusResult{
		PostgresMigrationPullRequest: verdict.PostgresMigrationPullRequest, Readiness: &verdict.Readiness,
	})
	got := output.String()
	if exit != 1 || !strings.Contains(got, `"legacy-writer": failed (writer_parity_mismatch) · parity`) ||
		!strings.Contains(got, `Rerun (POSIX shells): gregale postgres migration suggest --root 'apps/jane'"'"'s orders'`) ||
		!strings.Contains(got, "--base-ref "+base+" --head-ref "+head) || !strings.Contains(got, "--writer-case legacy-writer") {
		t.Fatalf("exit=%d unexpected writer result: %s", exit, got)
	}
}
