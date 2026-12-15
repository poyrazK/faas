package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupRefreshCLI(t *testing.T) {
	const db = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const id = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const base = "/v1/orgs/commerce/postgres/databases"
	const root = base + "/" + db + "/backup-refreshes/"
	const notice = "Delivery of the new archive can temporarily block promotion until verification and cleanup finish."
	digest := strings.Repeat("a", 64)
	now := time.Now().UTC()
	var posts, plans, waitReads atomic.Int32
	var finishWhileWaiting, failStart atomic.Bool
	var lostOperation atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failStart.Load() && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, root) {
			lostOperation.Store(strings.TrimPrefix(r.URL.Path, root))
			var req api.StartManagedPostgresBackupRefreshRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PlanDigest != digest {
				t.Errorf("CLI submitted a different digest: %+v (%v)", req, err)
			}
			api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "fixture_response_lost", "Response lost", "The fixture lost the response after admission."))
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + base:
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: db, Name: "orders"}}})
		case "GET " + root + "plan":
			plans.Add(1)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupRefreshPlan{
				DatabaseID: db, BucketAppID: "archive-app", BucketID: "archive-bucket", DailyAtUTC: "03:00", NextRunAt: now.Add(time.Hour), PlanDigest: digest,
				PromotionReadinessNotice: notice,
			})
		case "POST " + root + id:
			posts.Add(1)
			var req api.StartManagedPostgresBackupRefreshRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PlanDigest != digest {
				t.Errorf("CLI submitted a different digest: %+v (%v)", req, err)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupRefresh{OperationID: id, DatabaseID: db, PlanDigest: digest, State: "exporting", CreatedAt: now})
		case "GET " + root + id:
			if posts.Load() == 0 {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "No such refresh."))
				return
			}
			run := api.ManagedPostgresBackupRefresh{OperationID: id, DatabaseID: db, PlanDigest: digest, State: "cleaning_up", CreatedAt: now}
			if finishWhileWaiting.Load() {
				switch waitReads.Add(1) {
				case 2:
					api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "bad_gateway", "Gateway unavailable", "Temporary polling failure."))
					return
				case 3:
					run.State = "passed"
					run.FinishedAt = &now
				}
			}
			_ = json.NewEncoder(w).Encode(run)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	main.SetupConnectionProfiles(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout, stderr bytes.Buffer
	previousOut, previousErr := *main.OsStdout, *main.OsStderr
	*main.OsStdout, *main.OsStderr = &stdout, &stderr
	t.Cleanup(func() { *main.OsStdout, *main.OsStderr = previousOut, previousErr })

	args := []string{"--org", "commerce", "postgres", "backup", "refresh", "orders", "--json"}
	if exit := main.Run(append(args, "--plan")); exit != 0 || posts.Load() != 0 {
		t.Fatalf("preview attempted delivery or failed: exit %d posts %d", exit, posts.Load())
	}
	var plan api.ManagedPostgresBackupRefreshPlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil || plan.PlanDigest != digest || plan.BucketID != "archive-bucket" || plan.PromotionReadinessNotice != notice {
		t.Fatalf("preview lost reviewed plan: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run([]string{"--org", "commerce", "postgres", "backup", "refresh", db, "--plan"}); exit != 0 ||
		posts.Load() != 0 || !strings.Contains(stdout.String(), notice) {
		t.Fatalf("human preview did not explain readiness: exit %d posts %d output %s", exit, posts.Load(), &stdout)
	}
	stdout.Reset()
	if exit := main.Run(args); exit == 0 || posts.Load() != 0 {
		t.Fatalf("JSON apply without confirmation reached POST: exit %d posts %d", exit, posts.Load())
	}
	t.Run("differentiate malformed and stale plan digests", func(t *testing.T) {
		for _, tc := range []struct {
			digest, code, category string
			status, exit           int
		}{
			{"invalid", "validation_failed", "invalid_request", http.StatusBadRequest, 1},
			{strings.Repeat("b", 64), api.CodePostgresBackupRefreshPlanChanged, "conflict", http.StatusConflict, 5},
		} {
			output, restore := main.CaptureStderr(t)
			exit := main.Run(append(args, "--yes", "--plan-digest", tc.digest))
			restore()
			var problem struct {
				api.Problem
				Category string `json:"category"`
				ExitCode int    `json:"exit_code"`
			}
			if err := json.Unmarshal([]byte(output.String()), &problem); err != nil || exit != tc.exit || problem.ExitCode != tc.exit ||
				problem.Code != tc.code || problem.Status != tc.status || problem.Category != tc.category || posts.Load() != 0 {
				t.Fatalf("unexpected digest rejection: exit=%d stderr=%s (%v)", exit, output.String(), err)
			}
		}
	})

	start := append(args, "--yes", "--operation-id", id, "--plan-digest", digest)
	if exit := main.Run(start); exit != 0 || posts.Load() != 1 {
		t.Fatalf("approved apply failed: exit %d posts %d", exit, posts.Load())
	}
	stdout.Reset()
	before := plans.Load()
	if exit := main.Run(start); exit != 0 || posts.Load() != 1 || plans.Load() != before {
		t.Fatalf("replay redispatched or replanned the request: exit %d posts %d plans %d", exit, posts.Load(), plans.Load())
	}
	var run api.ManagedPostgresBackupRefresh
	if err := json.Unmarshal(stdout.Bytes(), &run); err != nil || run.OperationID != id || run.PlanDigest != digest || run.State != "cleaning_up" || run.Done() {
		t.Fatalf("replay lost pending cleanup: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	mismatchOutput, restoreStderr := main.CaptureStderr(t)
	exit := main.Run(append(args, "--yes", "--operation-id", id, "--plan-digest", strings.Repeat("b", 64)))
	restoreStderr()
	var mismatch api.Problem
	if err := json.Unmarshal([]byte(mismatchOutput.String()), &mismatch); err != nil || exit == 0 || posts.Load() != 1 ||
		plans.Load() != before || stdout.Len() != 0 || mismatch.Code != api.CodePostgresBackupRefreshPlanChanged {
		t.Fatalf("mismatched replay accepted or redispatched: exit=%d stderr=%s (%v)", exit, mismatchOutput.String(), err)
	}

	timed := append([]string{"--profile", "staging"}, start...)
	waitOutput, restoreStderr := main.CaptureStderr(t)
	exit = main.Run(append(timed, "--wait", "--timeout", "1ms"))
	restoreStderr()
	want := "gregale --profile staging --org commerce postgres backup get " + db + " " + id + " --json"
	var waitFailure struct {
		api.Problem
		Recovery struct {
			OperationID   string `json:"operation_id"`
			ResumeCommand string `json:"resume_command"`
		} `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(waitOutput.String()), &waitFailure); err != nil || exit != 1 || posts.Load() != 1 ||
		waitFailure.Code != "postgres_backup_wait_timeout" || waitFailure.Recovery.OperationID != id || waitFailure.Recovery.ResumeCommand != want {
		t.Fatalf("timed-out refresh lost its recovery: exit=%d stderr=%s (%v)", exit, waitOutput.String(), err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &run); err != nil || run.OperationID != id || run.State != "cleaning_up" {
		t.Fatalf("timed-out refresh lost its last receipt: %s (%v)", &stdout, err)
	}
	finishWhileWaiting.Store(true)
	stdout.Reset()
	if exit := main.Run(append(start, "--wait", "--timeout", "10s")); exit != 0 || posts.Load() != 1 || waitReads.Load() != 3 {
		t.Fatalf("wait failed to observe the existing operation through cleanup: exit %d posts %d reads %d", exit, posts.Load(), waitReads.Load())
	}
	run = api.ManagedPostgresBackupRefresh{}
	if err := json.Unmarshal(stdout.Bytes(), &run); err != nil || run.OperationID != id || run.State != "passed" || run.FinishedAt == nil {
		t.Fatalf("wait lost the finished receipt: %s (%v)", &stdout, err)
	}

	failStart.Store(true)
	stdout.Reset()
	failureOutput, restoreStderr := main.CaptureStderr(t)
	exit = main.Run(append(args, "--yes"))
	restoreStderr()
	var failure struct {
		api.Problem
		Recovery struct {
			OperationID string `json:"operation_id"`
			PlanDigest  string `json:"plan_digest"`
		} `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(failureOutput.String()), &failure); err != nil || exit == 0 || stdout.Len() != 0 ||
		failure.Code != "fixture_response_lost" || failure.Recovery.OperationID == "" ||
		failure.Recovery.OperationID != lostOperation.Load() || failure.Recovery.PlanDigest != digest {
		t.Fatalf("uncertain refresh lost its recovery receipt: exit=%d stderr=%s (%v)", exit, failureOutput.String(), err)
	}
}
