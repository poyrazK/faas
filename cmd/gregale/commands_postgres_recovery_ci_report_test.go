package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func recoveryCIReportFixture(t *testing.T) (postgresRecoveryReleaseRecord, postgresRecoveryCIGitHubRun, postgresRecoveryCIActionReport) {
	t.Helper()
	var record postgresRecoveryReleaseRecord
	if err := json.Unmarshal([]byte(recoveryRecordJSONFixture), &record); err != nil {
		t.Fatal(err)
	}
	repo := postgresRecoveryCIGitHubRepo{ID: "999", FullName: "example-org/shop"}
	run := postgresRecoveryCIGitHubRun{
		ID: "12345", Attempt: "2", Path: ".github/workflows/release.yml@refs/heads/main",
		HeadSHA: record.ReviewedCommitSHA, Status: "completed", Repository: repo, HeadRepository: &repo,
	}
	stamp := postgresRecoveryCIRunStamp{
		Repository: repo.FullName, RepositoryID: repo.ID.String(), RunID: run.ID.String(), RunAttempt: run.Attempt.String(),
		WorkflowRef: repo.FullName + "/" + run.Path, CommitSHA: run.HeadSHA,
	}
	checkedAt, retryUntil := time.Now().Add(-time.Minute).UTC(), time.Now().Add(time.Minute).UTC()
	action := postgresRecoveryCIActionReport{
		SchemaVersion: 1, Source: "receipt", GitHub: stamp, Outcome: "retry", Code: "backups_ready", CheckedAt: &checkedAt, Project: "shop",
		postgresRecoveryCIReportTarget: postgresRecoveryCIReportTarget{
			CommitSHA: record.ReviewedCommitSHA, ProjectID: record.ProjectID, SchedulePlanID: record.SchedulePlanID,
			DatabaseID: record.DatabaseID, OperationID: record.OperationID, PromotionPlanID: record.PromotionPlanID, EnvironmentID: record.EnvironmentID,
		},
	}
	action.Destination.EnvironmentID = record.EnvironmentID
	action.Handoff.PlanID, action.Handoff.EnvironmentID = record.PromotionPlanID, record.EnvironmentID
	action.Handoff.Action, action.Handoff.Code, action.Handoff.RetryUntil = action.Outcome, action.Code, &retryUntil
	return record, run, action
}

func TestVerifyPostgresRecoveryCIReport(t *testing.T) {
	record, run, receipt := recoveryCIReportFixture(t)
	for _, tc := range []struct {
		name      string
		mutate    func(*postgresRecoveryCIActionReport)
		errorCode string
		outcome   string
		verified  bool
		code      string
		window    string
	}{
		{name: "current retry", outcome: "retry", verified: true, code: "backups_ready", window: "open"},
		{name: "past retry", mutate: func(report *postgresRecoveryCIActionReport) {
			past := report.CheckedAt.Add(time.Second)
			report.Handoff.RetryUntil = &past
		}, outcome: "retry", verified: true, code: "recovery_ci_report_stale", window: "expired"},
		{name: "prior attempt", mutate: func(report *postgresRecoveryCIActionReport) { report.GitHub.RunAttempt = "1" }, errorCode: "recovery_ci_report_run_mismatch"},
		{name: "different workflow", mutate: func(report *postgresRecoveryCIActionReport) {
			report.GitHub.WorkflowRef = strings.Replace(report.GitHub.WorkflowRef, "release.yml", "other.yml", 1)
		}, errorCode: "recovery_ci_report_run_mismatch"},
		{name: "different operation", mutate: func(report *postgresRecoveryCIActionReport) { report.OperationID = record.DatabaseID }, errorCode: "recovery_ci_report_record_mismatch"},
		{name: "different destination", mutate: func(report *postgresRecoveryCIActionReport) { report.Destination.EnvironmentID = record.ProjectID }, errorCode: "recovery_ci_report_record_mismatch"},
		{name: "embedded handoff for another plan", mutate: func(report *postgresRecoveryCIActionReport) { report.Handoff.PlanID = "" }, errorCode: "recovery_ci_report_invalid"},
		{name: "missing deadline", mutate: func(report *postgresRecoveryCIActionReport) { report.Handoff.RetryUntil = nil }, errorCode: "recovery_ci_report_invalid"},
		{name: "missing successful coordinates", mutate: func(report *postgresRecoveryCIActionReport) { report.SchedulePlanID = "" }, errorCode: "recovery_ci_report_record_mismatch"},
		{name: "early error without recovery evidence", mutate: func(report *postgresRecoveryCIActionReport) {
			report.Outcome, report.Code = "error", "invalid_release_record"
			report.postgresRecoveryCIReportTarget = postgresRecoveryCIReportTarget{}
			report.Destination.EnvironmentID = ""
		}, outcome: "error", code: "invalid_release_record"},
		{name: "early failure for a different operation", mutate: func(report *postgresRecoveryCIActionReport) {
			report.Outcome, report.Code = "error", "recovery_oidc_exchange_failed"
			report.OperationID = record.DatabaseID
		}, errorCode: "recovery_ci_report_record_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action := receipt
			if tc.mutate != nil {
				tc.mutate(&action)
			}
			raw, _ := json.Marshal(action)
			result, err := verifyRecoveryCIReport(raw, run, record, "report", time.Now())
			if tc.errorCode != "" {
				var problem *api.APIError
				if !errors.As(err, &problem) || problem.Problem.Code != tc.errorCode || problem.Problem.Hint == "" {
					t.Fatalf("wanted %s, got %v", tc.errorCode, err)
				}
				return
			}
			if err != nil || result.RecordVerified != tc.verified || result.Outcome != tc.outcome ||
				result.Code != tc.code || result.RetryWindow != tc.window || result.NextStep == "" || result.DecisionCode != action.Code {
				t.Fatalf("result %+v error %v", result, err)
			}
		})
	}
}

func TestPostgresRecoveryCIReportCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the GitHub CLI fixture uses a POSIX executable")
	}
	record, run, action := recoveryCIReportFixture(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RECOVERY_REPORT_FIXTURES", dir)
	recordPath := filepath.Join(dir, "record.json")
	runData, _ := json.Marshal(run)
	reportData, _ := json.Marshal(action)
	reportData = append(append([]byte{}, reportData[:len(reportData)-1]...), []byte(`,"unsafe_detail":"fixture-private-server-value"}`)...)
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, err := writer.Create(recoveryCIReportFilename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(reportData); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	artifacts := fmt.Sprintf(`{"total_count":1,"artifacts":[{"id":333,"name":"gregale-postgres-recovery-12345-2","size_in_bytes":%d,"digest":"sha256:%x","workflow_run":{"id":12345,"repository_id":999,"head_sha":"%s"}}]}`,
		archive.Len(), sha256.Sum256(archive.Bytes()), run.HeadSHA)
	gh := `#!/bin/sh
test "$1" = api && test "$2" = --hostname && test "$3" = github.com &&
  test "$GH_PROMPT_DISABLED" = 1 && test -z "${RECOVERY_REFRESH_TOKEN:-}" || exit 1
shift 3
endpoint="$1"
if test "$1" = --include; then endpoint="$2"; fi
printf '%s\n' "$endpoint" >> "$RECOVERY_REPORT_FIXTURES/requests"
send_response() {
  test "$include" = --include || exit 1
  if test -n "$diagnostic" && ! test -f "$marker"; then
    : > "$marker"
    printf '%s\n' "$diagnostic" >&2
    exit 1
  fi
  if test -n "$status" && ! test -f "$marker"; then
    : > "$marker"
    printf 'HTTP/2.0 %s\r\n' "$status"
    if test -n "$retry_after"; then printf 'Retry-After: %s\r\n' "$retry_after"; fi
    printf '\r\n'
    exit 1
  fi
  printf 'HTTP/2.0 200 OK\r\n\r\n'
  /bin/cat "$fixture"
}
include="$1"
case "$endpoint" in
repos/example-org/shop/actions/runs/12345)
  status="${RECOVERY_REPORT_INITIAL_HTTP_ERROR:-}"
  marker="$RECOVERY_REPORT_FIXTURES/initial-http-error"
  fixture="${RECOVERY_REPORT_INITIAL_RUN:-$RECOVERY_REPORT_FIXTURES/run.json}"
  send_response ;;
repos/example-org/shop/actions/runs/12345/attempts/2)
  status="${RECOVERY_REPORT_ATTEMPT_HTTP_ERROR:-}"
  retry_after="${RECOVERY_REPORT_ATTEMPT_RETRY_AFTER:-}"
  marker="$RECOVERY_REPORT_FIXTURES/attempt-http-error"
  fixture="${RECOVERY_REPORT_ATTEMPT_RUN:-$RECOVERY_REPORT_FIXTURES/run.json}"
  send_response ;;
'repos/example-org/shop/actions/runs/12345/artifacts?name=gregale-postgres-recovery-12345-2')
  status="${RECOVERY_REPORT_ARTIFACT_LIST_HTTP_ERROR:-}"
  retry_after="${RECOVERY_REPORT_ARTIFACT_LIST_RETRY_AFTER:-}"
  marker="$RECOVERY_REPORT_FIXTURES/artifact-list-http-error"
  if test -n "${RECOVERY_REPORT_ARTIFACT_LIST_DELAY:-}"; then /bin/sleep "$RECOVERY_REPORT_ARTIFACT_LIST_DELAY"; fi
  if test -n "${RECOVERY_REPORT_ARTIFACT_FIRST:-}" && ! test -e "$RECOVERY_REPORT_FIXTURES/artifact-checked"; then
    : > "$RECOVERY_REPORT_FIXTURES/artifact-checked"
    fixture="$RECOVERY_REPORT_ARTIFACT_FIRST"
  else
    fixture="${RECOVERY_REPORT_ARTIFACTS_OVERRIDE:-$RECOVERY_REPORT_FIXTURES/artifacts.json}"
  fi
  send_response ;;
repos/example-org/shop/actions/artifacts/333/zip)
  if test -n "${RECOVERY_REPORT_ARTIFACT_DELAY:-}"; then /bin/sleep "$RECOVERY_REPORT_ARTIFACT_DELAY"; fi
  status="${RECOVERY_REPORT_ARTIFACT_DOWNLOAD_HTTP_ERROR:-}"
  diagnostic="${RECOVERY_REPORT_ARTIFACT_DOWNLOAD_DIAGNOSTIC:-}"
  marker="$RECOVERY_REPORT_FIXTURES/artifact-download-http-error"
  fixture="$RECOVERY_REPORT_FIXTURES/report.zip"
  send_response ;;
*) exit 1 ;;
esac
`
	for name, data := range map[string][]byte{
		"record.json": []byte(recoveryRecordJSONFixture), "run.json": runData,
		"artifacts.json": []byte(artifacts), "report.zip": archive.Bytes(), "gh": []byte(gh),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(t *testing.T, flags ...string) (int, string, string) {
		t.Helper()
		resetJSONOut(t)
		stdout, readStderr, restore := swapIO(t)
		defer restore()
		args := []string{"postgres", "recovery-ci", "report", "--repo", "example-org/shop", "--run", "12345",
			"--record", recordPath, "--workflow", "release.yml", "--json"}
		code := Run(append(args, flags...))
		return code, stdout.String(), readStderr()
	}
	code, stdout, stderr := invoke(t, "--attempt", "2")
	var result postgresRecoveryCIReportResult
	if code != 0 || stderr != "" || json.Unmarshal([]byte(stdout), &result) != nil ||
		result.GitHub.RunAttempt != "2" || !result.RecordVerified || result.RetryWindow != "open" ||
		result.OperationID != action.OperationID || result.Live != nil || strings.Contains(stdout, "fixture-private-server-value") {
		t.Fatalf("command exit=%d output=%q stderr=%q", code, stdout, stderr)
	}
	log, err := os.ReadFile(filepath.Join(dir, "requests"))
	wantRequests := "repos/example-org/shop/actions/runs/12345/attempts/2\n" +
		"repos/example-org/shop/actions/runs/12345/artifacts?name=gregale-postgres-recovery-12345-2\n" +
		"repos/example-org/shop/actions/artifacts/333/zip\n"
	if err != nil || string(log) != wantRequests {
		t.Fatalf("did not read the exact run attempt and artifact: %q %v", log, err)
	}
	for _, tc := range []struct {
		flags []string
		code  string
	}{
		{flags: []string{"--wait", "0"}, code: "recovery_ci_refresh_required"},
		{flags: []string{"--credential-file", "credential.json"}, code: "recovery_ci_refresh_required"},
		{flags: []string{"--refresh", "--wait", "181s"}, code: "invalid_recovery_ci_report_wait"},
		{flags: []string{"--wait-for-run=-1s"}, code: "invalid_recovery_ci_report_run_wait"},
	} {
		code, stdout, stderr := invoke(t, tc.flags...)
		var problem api.Problem
		if code != 1 || stdout != "" || json.Unmarshal([]byte(stderr), &problem) != nil || problem.Code != tc.code {
			t.Fatalf("flags=%v exit=%d output=%q stderr=%q", tc.flags, code, stdout, stderr)
		}
	}
	log, err = os.ReadFile(filepath.Join(dir, "requests"))
	if err != nil || string(log) != wantRequests {
		t.Fatalf("invalid flags should be rejected before GitHub reads: %q %v", log, err)
	}
	t.Run("refresh uses the live decision", func(t *testing.T) {
		testRecoveryCIReportRefresh(t, record, invoke)
	})
	t.Run("wait polls after verifying the artifact", func(t *testing.T) {
		logPath := filepath.Join(dir, "requests")
		before, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		testRecoveryCIReportWait(t, record, invoke)
		after, err := os.ReadFile(logPath)
		if err != nil || string(after) != string(before)+strings.Repeat(wantRequests, 2) {
			t.Fatalf("expected one GitHub artifact lookup per invocation: %v, requests %q", err, after)
		}
	})
	t.Run("wait for GitHub run and artifact", func(t *testing.T) {
		testRecoveryCIReportWaitForRun(t, dir, record, run, invoke)
	})

	if err := os.WriteFile(filepath.Join(dir, "artifacts.json"), []byte(`{"total_count":0,"artifacts":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = invoke(t)
	var problem api.Problem
	if code == 0 || stdout != "" || json.Unmarshal([]byte(stderr), &problem) != nil ||
		problem.Code != "recovery_ci_report_missing" || problem.Hint == "" {
		t.Fatalf("missing artifact not reported: exit=%d output=%q stderr=%q", code, stdout, stderr)
	}
}
