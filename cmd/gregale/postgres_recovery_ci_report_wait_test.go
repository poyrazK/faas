package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testRecoveryCIReportWaitForRun(t *testing.T, dir string, record postgresRecoveryReleaseRecord, run postgresRecoveryCIGitHubRun, invoke func(*testing.T, ...string) (int, string, string)) {
	t.Helper()
	const latestPath = "repos/example-org/shop/actions/runs/12345\n"
	const attemptPath = "repos/example-org/shop/actions/runs/12345/attempts/2\n"
	const artifactListPath = "repos/example-org/shop/actions/runs/12345/artifacts?name=gregale-postgres-recovery-12345-2\n"
	const artifactDownloadPath = "repos/example-org/shop/actions/artifacts/333/zip\n"
	logPath := filepath.Join(dir, "requests")
	readLog := func() string {
		t.Helper()
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	before := readLog()
	expectReads := func(requests string) {
		t.Helper()
		got := readLog()
		if got != before+requests {
			t.Fatalf("unexpected GitHub reads: %q", strings.TrimPrefix(got, before))
		}
		before = got
	}
	writeFixture := func(name string, raw []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	pendingRun := run
	pendingRun.Status = "in_progress"
	pendingJSON, _ := json.Marshal(pendingRun)
	t.Setenv("RECOVERY_REPORT_INITIAL_RUN", writeFixture("initial-run.json", pendingJSON))
	checkPending := func(runCode string, extraFlags ...string) {
		t.Helper()
		code, output, stderr := invoke(t, append([]string{"--wait-for-run", "2s"}, extraFlags...)...)
		var pending postgresRecoveryCIReportFailure
		if code != exitCodeForStatus(http.StatusConflict) || output != "" || json.Unmarshal([]byte(stderr), &pending) != nil ||
			pending.Code != runCode || pending.RetryAfterSeconds != nil || pending.GitHub == nil || pending.GitHub.RunID != run.ID.String() || pending.GitHub.RunAttempt != run.Attempt.String() ||
			pending.GitHub.RepositoryID != run.Repository.ID.String() || pending.Artifact != "gregale-postgres-recovery-12345-2" ||
			!strings.Contains(pending.Hint, "--attempt 2") {
			t.Fatalf("pending exit=%d output=%q stderr=%q", code, output, stderr)
		}
	}
	checkPending("recovery_ci_run_pending")
	expectReads(latestPath)

	// The first metadata read can race GitHub publishing a submitted run.
	// A transient error after pinning must keep polling the same attempt.
	t.Setenv("RECOVERY_REPORT_INITIAL_HTTP_ERROR", "404 Not Found")
	t.Setenv("RECOVERY_REPORT_ATTEMPT_HTTP_ERROR", "502 Bad Gateway")
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_HTTP_ERROR", "403 Forbidden")
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_RETRY_AFTER", "1")
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_HTTP_ERROR", "503 Service Unavailable")
	query := postgresRecoveryCIReportQuery{repo: run.Repository.FullName, runID: run.ID.String(), commit: record.ReviewedCommitSHA}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	started := time.Now()
	fetched, err := query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if err != nil || fetched.run.Attempt != "2" || len(fetched.raw) == 0 {
		t.Fatalf("transient failures lost the pinned attempt or its report: %+v, %v", fetched.run, err)
	}
	if time.Since(started) < time.Second {
		t.Fatal("rate-limited request retried before GitHub's 1s delay")
	}
	expectReads(latestPath + latestPath + attemptPath + attemptPath +
		artifactListPath + artifactListPath + artifactDownloadPath + artifactListPath + artifactDownloadPath)

	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_HTTP_ERROR", "403 Forbidden")
	if err := os.Remove(filepath.Join(dir, "artifact-download-http-error")); err != nil {
		t.Fatal(err)
	}
	query.attempt = "2"
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if !recoveryCIReportHasCode(err, "recovery_ci_artifact_download_failed") || recoveryCIGitHubReadRetryable(err) {
		t.Fatalf("artifact authorization failure must return without retrying: %v", err)
	}
	expectReads(attemptPath + artifactListPath + artifactDownloadPath)
	query.attempt = ""
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_HTTP_ERROR", "")
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_HTTP_ERROR", "")

	t.Setenv("RECOVERY_REPORT_INITIAL_HTTP_ERROR", "403 Forbidden")
	if err := os.Remove(filepath.Join(dir, "initial-http-error")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if !recoveryCIReportHasCode(err, "recovery_ci_run_unavailable") || recoveryCIGitHubReadRetryable(err) {
		t.Fatalf("authorization failure must return without retrying: %v", err)
	}
	expectReads(latestPath)
	t.Setenv("RECOVERY_REPORT_INITIAL_HTTP_ERROR", "")
	t.Setenv("RECOVERY_REPORT_ATTEMPT_HTTP_ERROR", "")

	removeDownloadMarker := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, "artifact-download-http-error")); err != nil {
			t.Fatal(err)
		}
	}
	removeDownloadMarker()
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_DIAGNOSTIC",
		`Get "https://example.invalid/archive?signature=fixture-private-value": net/http: TLS handshake timeout`)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	fetched, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if err != nil || fetched.run.Attempt != "2" || len(fetched.raw) == 0 {
		t.Fatalf("pre-header transport failure lost the pinned attempt or its report: %+v, %v", fetched.run, err)
	}
	expectReads(latestPath + attemptPath + artifactListPath + artifactDownloadPath + artifactListPath + artifactDownloadPath)

	removeDownloadMarker()
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_DIAGNOSTIC", "authentication required: fixture-private-value")
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if !recoveryCIReportHasCode(err, "recovery_ci_artifact_download_failed") || recoveryCIGitHubReadRetryable(err) ||
		strings.Contains(err.Error(), "fixture-private-value") {
		t.Fatalf("pre-header authentication failure should be terminal and sanitized: %v", err)
	}
	expectReads(latestPath + attemptPath + artifactListPath + artifactDownloadPath)
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DOWNLOAD_DIAGNOSTIC", "")

	missing := writeFixture("missing-artifact.json", []byte(`{"total_count":0,"artifacts":[]}`))
	t.Setenv("RECOVERY_REPORT_ARTIFACT_FIRST", missing)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	fetched, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	report, err := verifyRecoveryCIReport(fetched.raw, fetched.run, record, fetched.artifact, time.Now())
	if err != nil || !report.RecordVerified || report.GitHub.RunAttempt != "2" || report.Artifact != "gregale-postgres-recovery-12345-2" {
		t.Fatalf("pinned report %+v error=%v", report, err)
	}
	expectReads(latestPath + attemptPath + artifactListPath + artifactListPath + artifactDownloadPath)

	t.Setenv("RECOVERY_REPORT_ARTIFACTS_OVERRIDE", missing)
	checkPending("recovery_ci_artifact_pending", "--attempt", "2")
	expectReads(attemptPath + artifactListPath)

	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_DELAY", "10")
	started = time.Now()
	checkPending("recovery_ci_artifact_pending", "--attempt", "2")
	if time.Since(started) > 8*time.Second {
		t.Fatal("the artifact lookup outlived its wait budget")
	}
	expectReads(attemptPath + artifactListPath)
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_DELAY", "")

	checkCooldown := func(pending *postgresRecoveryCIReportFailure, want string) {
		t.Helper()
		if pending.Code != want || pending.GitHub == nil || pending.GitHub.RunAttempt != "2" ||
			pending.RetryAfterSeconds == nil || *pending.RetryAfterSeconds < 55 || *pending.RetryAfterSeconds > 60 ||
			!strings.Contains(pending.Hint, "Wait ") || !strings.Contains(pending.Hint, "--attempt 2") {
			t.Fatalf("pending response lost the verified attempt or GitHub cooldown: %+v", pending)
		}
		pending.hintResumeReceipt()
		if !strings.Contains(pending.Hint, "Wait ") || !strings.Contains(pending.Hint, "--receipt") {
			t.Fatalf("receipt resume lost the GitHub cooldown: %s", pending.Hint)
		}
	}
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_HTTP_ERROR", "429 Too Many Requests")
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_RETRY_AFTER", "60")
	if err := os.Remove(filepath.Join(dir, "artifact-list-http-error")); err != nil {
		t.Fatal(err)
	}
	code, output, stderr := invoke(t, "--wait-for-run", "2s", "--attempt", "2")
	var throttled postgresRecoveryCIReportFailure
	if code != exitCodeForStatus(http.StatusConflict) || output != "" || json.Unmarshal([]byte(stderr), &throttled) != nil {
		t.Fatalf("expected JSON pending response, exit=%d output=%q stderr=%q", code, output, stderr)
	}
	checkCooldown(&throttled, "recovery_ci_artifact_pending")
	expectReads(attemptPath + artifactListPath)
	t.Setenv("RECOVERY_REPORT_ARTIFACT_LIST_HTTP_ERROR", "")

	t.Setenv("RECOVERY_REPORT_ATTEMPT_HTTP_ERROR", "429 Too Many Requests")
	t.Setenv("RECOVERY_REPORT_ATTEMPT_RETRY_AFTER", "60")
	if err := os.Remove(filepath.Join(dir, "attempt-http-error")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	var pendingRunError *postgresRecoveryCIReportFailure
	if !errors.As(err, &pendingRunError) {
		t.Fatalf("expected a pending response for the pinned run: %v", err)
	}
	checkCooldown(pendingRunError, "recovery_ci_run_pending")
	expectReads(latestPath + attemptPath)
	t.Setenv("RECOVERY_REPORT_ATTEMPT_HTTP_ERROR", "")

	ambiguous := writeFixture("ambiguous-artifact.json", []byte(`{"total_count":2,"artifacts":[]}`))
	t.Setenv("RECOVERY_REPORT_ARTIFACTS_OVERRIDE", ambiguous)
	query.attempt = "2"
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if !recoveryCIReportHasCode(err, "recovery_ci_artifact_ambiguous") {
		t.Fatalf("expected a final artifact ambiguity error, got %v", err)
	}
	expectReads(attemptPath + artifactListPath)

	otherRepo := run
	otherRepo.Repository.ID = "1000"
	mismatchJSON, _ := json.Marshal(otherRepo)
	t.Setenv("RECOVERY_REPORT_ATTEMPT_RUN", writeFixture("other-repo-run.json", mismatchJSON))
	query.attempt = ""
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	_, err = query.fetch(ctx, 10*time.Millisecond)
	cancel()
	if !recoveryCIReportHasCode(err, "recovery_ci_run_mismatch") {
		t.Fatalf("the attempt changed repository identity: %v", err)
	}
	expectReads(latestPath + attemptPath)
}
