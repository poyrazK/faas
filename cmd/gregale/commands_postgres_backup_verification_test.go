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

func TestPostgresBackupVerificationCLI(t *testing.T) {
	const database = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const runID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const root = "/v1/orgs/commerce/postgres/databases"
	const path = root + "/" + database + "/backup-verifications"
	now := time.Now().UTC()
	passed := api.ManagedPostgresBackupVerification{
		DatabaseID: database, RunID: runID, ArchiveID: "1cd99b11-a48e-4ee0-b6e0-bf84b2fb3301",
		CreatedAt: now, DeliveredAt: now.Add(-time.Hour), CheckedAt: &now, FinishedAt: &now, State: "passed",
	}
	var starts, statusReads, pollReads atomic.Int32
	var failedRequestID atomic.Value
	var failStart, denyPoll atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + root:
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, Name: "orders"}}})
		case "POST " + path:
			starts.Add(1)
			var request api.ManagedPostgresBackupVerificationRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("verification request = %+v (%v)", request, err)
			}
			if failStart.Load() {
				failedRequestID.Store(request.RequestID)
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusBadGateway, Code: "fixture_response_lost"})
				return
			}
			if request.RequestID != runID {
				t.Errorf("verification request = %+v", request)
			}
			queued := passed
			queued.State, queued.CheckedAt, queued.FinishedAt = "queued", nil, nil
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(queued)
		case "GET " + path + "/" + runID:
			if denyPoll.Load() {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "fixture_access_revoked", "Access revoked", "The runner lost access to the database."))
				return
			}
			if pollReads.Add(1) == 1 {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "service_unavailable", "Temporarily unavailable", "Temporary polling failure."))
				return
			}
			_ = json.NewEncoder(w).Encode(passed)
		case "GET " + path:
			statusReads.Add(1)
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupVerificationStatus{
				DatabaseID: database, LastDeliveredAt: &passed.DeliveredAt, LastPassed: &passed, DeliveryVerifiable: true, VerifiedLatest: true,
			})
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

	base := []string{"--org", "commerce", "postgres", "backup"}
	if exit := main.Run(append(base, "verify", "orders", "--run-id", runID, "--json")); exit == 0 || starts.Load() != 0 {
		t.Fatalf("verification started without --latest")
	}
	if exit := main.Run(append(base, "verify", "orders", "--latest", "--run-id", runID, "--wait", "--json")); exit != 0 {
		t.Fatalf("verification exit=%d output=%s", exit, &stdout)
	}
	var receipt api.ManagedPostgresBackupVerification
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || receipt.State != "passed" || receipt.RunID != runID || starts.Load() != 1 || pollReads.Load() != 2 {
		t.Fatalf("unexpected verification receipt: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(append(base, "status", "orders", "--json")); exit != 0 {
		t.Fatalf("status exit=%d output=%s", exit, &stdout)
	}
	var status api.ManagedPostgresBackupVerificationStatus
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil || status.LastDeliveredAt == nil || status.LastPassed == nil ||
		status.LastPassed.CheckedAt == nil || !status.VerifiedLatest || statusReads.Load() != 1 {
		t.Fatalf("status missed the delivery or check: %s (%v)", &stdout, err)
	}

	stdout.Reset()
	stderr.Reset()
	profileBase := append([]string{"--profile", "staging"}, base...)
	exit := main.Run(append(profileBase, "verify", "orders", "--latest", "--run-id", runID, "--wait", "--timeout", "1ms"))
	want := "gregale --profile staging --org commerce postgres backup status " + database + " --run-id " + runID
	if exit != 1 || starts.Load() != 2 || !strings.Contains(stderr.String(), "\n"+want+"\n") {
		t.Fatalf("timed-out verification lost its connection or organization: exit=%d stderr=%s", exit, &stderr)
	}

	stdout.Reset()
	denyPoll.Store(true)
	waitOutput, restoreStderr := main.CaptureStderr(t)
	exit = main.Run(append(profileBase, "verify", "orders", "--latest", "--run-id", runID, "--wait", "--json"))
	restoreStderr()
	var waitFailure struct {
		api.Problem
		Category string `json:"category"`
		ExitCode int    `json:"exit_code"`
		Recovery struct {
			RunID         string `json:"run_id"`
			ResumeCommand string `json:"resume_command"`
		} `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(waitOutput.String()), &waitFailure); err != nil || exit != 1 ||
		waitFailure.Status != http.StatusForbidden || waitFailure.Code != "fixture_access_revoked" ||
		waitFailure.Category != "permission_denied" || waitFailure.ExitCode != 1 ||
		waitFailure.Recovery.RunID != runID || waitFailure.Recovery.ResumeCommand != want+" --json" {
		t.Fatalf("verification wait lost the API failure and recovery: exit=%d stderr=%s (%v)", exit, waitOutput.String(), err)
	}
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || receipt.RunID != runID || receipt.State != "queued" {
		t.Fatalf("verification wait lost its last receipt: %s (%v)", &stdout, err)
	}

	stdout.Reset()
	timeoutOutput, restoreStderr := main.CaptureStderr(t)
	exit = main.Run(append(profileBase, "verify", "orders", "--latest", "--run-id", runID, "--wait", "--timeout", "1ms", "--json"))
	restoreStderr()
	if err := json.Unmarshal([]byte(timeoutOutput.String()), &waitFailure); err != nil || exit != 1 ||
		waitFailure.Status != http.StatusRequestTimeout || waitFailure.Code != "postgres_backup_wait_timeout" ||
		waitFailure.Category != "temporary_failure" || waitFailure.ExitCode != 1 {
		t.Fatalf("verification wait misclassified the timeout: exit=%d stderr=%s (%v)", exit, timeoutOutput.String(), err)
	}

	stdout.Reset()
	failStart.Store(true)
	failureOutput, restoreStderr := main.CaptureStderr(t)
	exit = main.Run(append(base, "verify", "orders", "--latest", "--json"))
	restoreStderr()
	var failure struct {
		api.Problem
		Recovery struct {
			RunID string `json:"run_id"`
		} `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(failureOutput.String()), &failure); err != nil || exit == 0 || stdout.Len() != 0 ||
		failure.Code != "fixture_response_lost" || failure.Recovery.RunID == "" || failure.Recovery.RunID != failedRequestID.Load() {
		t.Fatalf("uncertain admission lost the generated request ID: exit=%d stderr=%s (%v)", exit, failureOutput.String(), err)
	}
}
