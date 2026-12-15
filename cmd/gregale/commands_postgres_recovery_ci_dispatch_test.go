package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func testPostgresRecoveryCIDispatch(t *testing.T, recordPath, token string, calls, revokeOnCall *atomic.Int32, invoke func(*testing.T, string, ...string) (int, string, string)) {
	t.Helper()
	const runID = "9007199254740993"
	dir := filepath.Dir(recordPath)
	logPath := filepath.Join(dir, "calls")
	requestPath := filepath.Join(dir, "dispatch-input.json")
	responsePath := filepath.Join(dir, "dispatch-response")
	t.Setenv("PREFLIGHT_DISPATCH_REQUEST", requestPath)
	t.Setenv("PREFLIGHT_DISPATCH_RESPONSE", responsePath)
	t.Setenv("PREFLIGHT_BRANCH_MARKER", filepath.Join(dir, "branch-checked"))
	readRequests := func() string {
		t.Helper()
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	requests := readRequests()
	expectRequests := func(suffix string) {
		t.Helper()
		got := readRequests()
		if got != requests+suffix {
			t.Fatalf("unexpected GitHub requests: %q", strings.TrimPrefix(got, requests))
		}
		requests = got
	}
	bindingReads := calls.Load()
	code, output, stderr := invoke(t, "dispatch")
	var problem api.Problem
	if code != 1 || output != "" || json.Unmarshal([]byte(stderr), &problem) != nil ||
		problem.Code != "recovery_ci_dispatch_confirmation_required" || calls.Load() != bindingReads {
		t.Fatalf("unconfirmed dispatch exit=%d output=%q problem=%q", code, output, stderr)
	}
	expectRequests("")
	code, output, stderr = invoke(t, "dispatch", "--yes", "--wait-for-run=-1s")
	if code != 1 || output != "" || json.Unmarshal([]byte(stderr), &problem) != nil ||
		problem.Code != "invalid_recovery_ci_report_run_wait" || calls.Load() != bindingReads {
		t.Fatalf("invalid wait exit=%d output=%q problem=%q", code, output, stderr)
	}
	expectRequests("")
	code, output, stderr = invoke(t, "dispatch", "--yes", "--receipt-out", recordPath)
	if code != 1 || output != "" || json.Unmarshal([]byte(stderr), &problem) != nil ||
		problem.Code != "recovery_ci_dispatch_receipt_unavailable" || calls.Load() != bindingReads {
		t.Fatalf("existing receipt path exit=%d output=%q problem=%q", code, output, stderr)
	}
	expectRequests("")

	run := func(exit int, outcome, wantCode string, flags ...string) postgresRecoveryCIDispatchResult {
		t.Helper()
		code, output, stderr := invoke(t, "dispatch", append([]string{"--yes"}, flags...)...)
		var result postgresRecoveryCIDispatchResult
		if code != exit || stderr != "" || json.Unmarshal([]byte(output), &result) != nil ||
			result.Outcome != outcome || result.Code != wantCode || result.NextStep == "" ||
			strings.Contains(output, token) || strings.Contains(output, "test-private-github-response") {
			t.Fatalf("dispatch exit=%d output=%q stderr=%q", code, output, stderr)
		}
		return result
	}
	revokeOnCall.Store(calls.Load() + 2)
	run(1, "rejected", "recovery_oidc_binding_revoked")
	expectRequests("repository\nbranch\nworkflow\n")
	revokeOnCall.Store(0)

	t.Setenv("PREFLIGHT_BRANCH_CHANGE", strings.Repeat("c", 40))
	run(1, "rejected", "recovery_ci_dispatch_commit_changed")
	expectRequests("repository\nbranch\nworkflow\nbranch\n")
	t.Setenv("PREFLIGHT_BRANCH_CHANGE", "")

	for _, tc := range []struct {
		name, response, ghExit, outcome, code string
		exit, status                          int
	}{
		{name: "run receipt", response: "HTTP/2.0 200 OK\nContent-Type: application/json\r\n\r\n" +
			`{"workflow_run_id":` + runID + `,"html_url":"https://unrelated.invalid/test-private-github-response"}`,
			ghExit: "0", outcome: "submitted", code: "recovery_ci_dispatch_submitted", exit: 0, status: 200},
		{name: "forbidden", response: "HTTP/2.0 403 Forbidden\nContent-Type: application/json\r\n\r\n" +
			`{"message":"test-private-github-response"}`,
			ghExit: "1", outcome: "rejected", code: "recovery_ci_dispatch_github_rejected", exit: 1, status: 403},
		{name: "legacy acceptance", response: "HTTP/2.0 204 No Content\n\r\n",
			ghExit: "0", outcome: "outcome_unknown", code: "recovery_ci_dispatch_outcome_unknown", exit: 2, status: 204},
		{name: "transport failure", ghExit: "1", outcome: "outcome_unknown", code: "recovery_ci_dispatch_outcome_unknown", exit: 2},
	} {
		t.Setenv("PREFLIGHT_DISPATCH_EXIT", tc.ghExit)
		if err := os.WriteFile(responsePath, []byte(tc.response), 0600); err != nil {
			t.Fatal(err)
		}
		before := calls.Load()
		var flags []string
		receiptPath := filepath.Join(dir, "unconfirmed-receipt.json")
		if tc.outcome != "submitted" {
			flags = []string{"--wait-for-run", "2s", "--receipt-out", receiptPath}
		}
		result := run(tc.exit, tc.outcome, tc.code, flags...)
		expectRequests("repository\nbranch\nworkflow\nbranch\ndispatch\n")
		if calls.Load()-before != 2 || result.GitHubStatus != tc.status {
			t.Fatalf("%s: unexpected dispatch status or binding reads: %+v", tc.name, result)
		}
		if tc.outcome != "submitted" {
			if result.RunID != "" || len(result.ReportArgs) != 0 || result.WorkflowRunsURL == "" ||
				result.ReportError != nil || result.Report != nil || result.ReceiptPath != "" {
				t.Fatalf("%s: must not infer an exact run: %+v", tc.name, result)
			}
			if _, err := os.Lstat(receiptPath); !os.IsNotExist(err) {
				t.Fatalf("%s: unexpected receipt file: %v", tc.name, err)
			}
			continue
		}
		wantArgs := []string{"gregale", "postgres", "recovery-ci", "report", "--repo", "example-org/shop",
			"--run", runID, "--workflow", "release.yml", "--record", recordPath, "--json"}
		if result.RunID != runID || result.RunURL != "https://github.com/example-org/shop/actions/runs/"+runID ||
			!slices.Equal(result.ReportArgs, wantArgs) {
			t.Fatalf("submission receipt does not identify the exact run: %+v", result)
		}
		raw, err := os.ReadFile(requestPath)
		var request postgresRecoveryCIDispatchPayload
		if err != nil || json.Unmarshal(raw, &request) != nil || request.Ref != "main" ||
			len(request.Inputs) != 3 || request.Inputs["binding"] != preflightBindingID ||
			request.Inputs["release_record"] != recoveryRecordJSONFixture || request.Inputs["wait_seconds"] != float64(90) {
			t.Fatalf("dispatch request differs from preflight: %q %v", raw, err)
		}
	}
	testPostgresRecoveryCIDispatchWait(t, recordPath, runID, run, expectRequests)
}

func testPostgresRecoveryCIDispatchWait(t *testing.T, recordPath, runID string, run func(int, string, string, ...string) postgresRecoveryCIDispatchResult, expectRequests func(string)) {
	t.Helper()
	dir := filepath.Dir(recordPath)
	writeFile := func(name string, data []byte) string {
		t.Helper()
		filename := filepath.Join(dir, name)
		if err := os.WriteFile(filename, data, 0600); err != nil {
			t.Fatal(err)
		}
		return filename
	}
	writeJSON := func(name string, value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return writeFile(name, data)
	}
	writeFile("dispatch-response", []byte("HTTP/2.0 200 OK\nContent-Type: application/json\r\n\r\n"+`{"workflow_run_id":`+runID+`}`))
	t.Setenv("PREFLIGHT_DISPATCH_EXIT", "0")
	t.Setenv("PREFLIGHT_REPORT_RUN_ID", runID)
	record, runMetadata, action := recoveryCIReportFixture(t)
	runMetadata.ID, runMetadata.Repository.ID = json.Number(runID), "123"
	runMetadata.HeadRepository = &runMetadata.Repository
	action.GitHub.RunID, action.GitHub.RepositoryID = runID, "123"
	action.Outcome, action.Code = "wait", "backup_schedule_recovery_in_progress"
	action.Handoff.Action, action.Handoff.Code, action.Handoff.RetryUntil = action.Outcome, action.Code, nil
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	file, err := writer.Create(recoveryCIReportFilename)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(file).Encode(action); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PREFLIGHT_REPORT_ARCHIVE", writeFile("dispatch-report.zip", archive.Bytes()))
	readyArtifacts := fmt.Sprintf(`{"total_count":1,"artifacts":[{"id":333,"name":"gregale-postgres-recovery-%s-2","size_in_bytes":%d,"digest":"sha256:%x"}]}`,
		runID, archive.Len(), sha256.Sum256(archive.Bytes()))
	t.Setenv("PREFLIGHT_REPORT_ARTIFACTS", writeFile("dispatch-artifacts.json", []byte(readyArtifacts)))
	t.Setenv("PREFLIGHT_REPORT_RUN", writeJSON("dispatch-complete.json", runMetadata))
	pendingRun := runMetadata
	pendingRun.Status = "in_progress"
	t.Setenv("PREFLIGHT_REPORT_INITIAL_RUN", writeJSON("dispatch-pending.json", pendingRun))
	const dispatchReads = "repository\nbranch\nworkflow\nbranch\ndispatch\n"

	collision := filepath.Join(dir, "receipt-collision.json")
	t.Setenv("PREFLIGHT_DISPATCH_COLLISION", collision)
	collided := run(1, "submitted", "recovery_ci_dispatch_submitted", "--receipt-out", collision, "--wait-for-run", "2s")
	body, err := os.ReadFile(collision)
	if err != nil || string(body) != "occupied\n" || collided.ReceiptPath != "" || collided.RunID != runID ||
		collided.ReceiptError == nil || collided.ReceiptError.Code != "recovery_ci_dispatch_receipt_write_failed" ||
		!slices.Contains(collided.ReportArgs, "--run") {
		t.Fatalf("receipt collision lost the accepted run or replaced a file: %+v %q %v", collided, body, err)
	}
	expectRequests(dispatchReads)
	t.Setenv("PREFLIGHT_DISPATCH_COLLISION", "")

	submitted := func(exit int, budget string, flags ...string) postgresRecoveryCIDispatchResult {
		t.Helper()
		result := run(exit, "submitted", "recovery_ci_dispatch_submitted", append([]string{"--wait-for-run", budget}, flags...)...)
		if result.RunID != runID || result.RunURL == "" || len(result.ReportArgs) < 5 ||
			!slices.Equal(result.ReportArgs[:4], []string{"gregale", "postgres", "recovery-ci", "report"}) {
			t.Fatalf("wait lost the dispatch receipt: %+v", result)
		}
		return result
	}
	receiptPath := filepath.Join(dir, "recovery-run.json")
	t.Setenv("PREFLIGHT_REPORT_RECEIPT", receiptPath)
	got := submitted(1, "15s", "--receipt-out", receiptPath)
	if got.Report == nil || got.ReportError != nil || !got.Report.RecordVerified || got.Report.Outcome != "wait" ||
		got.Report.GitHub.RunAttempt != "2" || got.Report.GitHub.RunID != runID ||
		got.ReceiptPath != receiptPath || got.ReceiptError != nil ||
		!slices.Equal(got.ReportArgs[4:6], []string{"--receipt", receiptPath}) ||
		!slices.Equal(got.ReportArgs[len(got.ReportArgs)-2:], []string{"--attempt", "2"}) {
		t.Fatalf("verified report did not supply its verdict: %+v", got)
	}
	expectRequests(dispatchReads + "report-run\nreport-attempt\nreport-artifacts\nreport-archive\n")
	t.Setenv("PREFLIGHT_REPORT_RECEIPT", "")
	for _, tc := range []struct {
		path, attempt string
	}{{receiptPath + ".initial", ""}, {receiptPath + ".pinned", "2"}, {receiptPath, "2"}} {
		receipt, err := readRecoveryCIDispatchReceipt(tc.path, record)
		if err != nil || receipt.RunID != runID || receipt.RunAttempt != tc.attempt || receipt.RepositoryID != "123" ||
			receipt.Workflow != ".github/workflows/release.yml" || receipt.BindingID != preflightBindingID {
			t.Fatalf("unexpected receipt at %s: %+v %v", tc.path, receipt, err)
		}
	}
	info, err := os.Stat(receiptPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("receipt permissions: %v %v", info, err)
	}
	t.Run("resume saved receipt", func(t *testing.T) {
		t.Setenv("PREFLIGHT_MCP_TOKEN", "")
		runReport := func(flags ...string) (int, string, string) {
			t.Helper()
			resetJSONOut(t)
			stdout, stderr, restore := swapIO(t)
			defer restore()
			exit := Run(append([]string{"postgres", "recovery-ci", "report", "--json"}, flags...))
			return exit, stdout.String(), stderr()
		}
		formattedRecord := writeJSON("reformatted-record.json", record)
		exit, output, stderr := runReport("--receipt", receiptPath, "--record", formattedRecord, "--wait-for-run", "2s")
		var report postgresRecoveryCIReportResult
		if exit != 1 || stderr != "" || json.Unmarshal([]byte(output), &report) != nil ||
			!report.RecordVerified || report.GitHub.RunAttempt != "2" || report.GitHub.RunID != runID {
			t.Fatalf("receipt resume exit=%d output=%q error=%q", exit, output, stderr)
		}
		expectRequests("report-attempt\nreport-artifacts\nreport-archive\n")

		mismatch := record
		mismatch.EnvironmentID = record.ProjectID
		for _, tc := range []struct {
			record, code string
			flags        []string
		}{
			{writeJSON("wrong-record.json", mismatch), "recovery_ci_dispatch_receipt_record_mismatch", nil},
			{recordPath, "recovery_ci_dispatch_receipt_attempt_mismatch", []string{"--attempt", "3"}},
			{recordPath, "invalid_recovery_ci_report_arguments", []string{"--run", runID}},
		} {
			exit, output, stderr := runReport(append([]string{"--receipt", receiptPath, "--record", tc.record}, tc.flags...)...)
			if exit == 0 || output != "" || !strings.Contains(stderr, tc.code) {
				t.Fatalf("invalid receipt invocation exit=%d output=%q error=%q", exit, output, stderr)
			}
			expectRequests("")
		}

		receipt, err := readRecoveryCIDispatchReceipt(receiptPath, record)
		if err != nil {
			t.Fatal(err)
		}
		receipt.RepositoryID = "124"
		wrongRepo := writeJSON("wrong-repository-receipt.json", receipt)
		exit, output, stderr = runReport("--receipt", wrongRepo, "--record", recordPath)
		if exit == 0 || output != "" || !strings.Contains(stderr, "recovery_ci_run_mismatch") {
			t.Fatalf("wrong repository identity exit=%d output=%q error=%q", exit, output, stderr)
		}
		expectRequests("report-attempt\n")
	})

	checkPending := func(code string, attemptKnown bool) {
		t.Helper()
		got := submitted(5, "2s")
		if got.Report != nil || got.ReportError == nil || got.ReportError.Code != code ||
			got.ReportError.ExitCode != 5 || (got.ReportError.GitHub != nil) != attemptKnown {
			t.Fatalf("pending report lost its status: %+v", got)
		}
		if attemptKnown {
			if got.ReportError.GitHub.RunAttempt != "2" ||
				!slices.Equal(got.ReportArgs[len(got.ReportArgs)-4:], []string{"--wait-for-run", "2s", "--attempt", "2"}) {
				t.Fatalf("receipt cannot resume the verified attempt: %+v", got)
			}
		} else if slices.Contains(got.ReportArgs, "--attempt") {
			t.Fatalf("receipt guessed a run attempt: %+v", got)
		}
	}
	checkPending("recovery_ci_run_pending", true)
	expectRequests(dispatchReads + "report-run\n")

	t.Setenv("PREFLIGHT_REPORT_INITIAL_RUN", "")
	t.Setenv("PREFLIGHT_REPORT_ARTIFACTS", writeFile("dispatch-artifacts-missing.json", []byte(`{"total_count":0,"artifacts":[]}`)))
	checkPending("recovery_ci_artifact_pending", true)
	expectRequests(dispatchReads + "report-run\nreport-artifacts\n")

	t.Setenv("PREFLIGHT_REPORT_RUN_DELAY", "10")
	checkPending("recovery_ci_run_pending", false)
	expectRequests(dispatchReads + "report-run\n")
}
