package main

import (
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func recoveryCILiveFixture(record postgresRecoveryReleaseRecord, now time.Time) (postgresRecoveryCILiveReceipt, map[string]any) {
	var receipt postgresRecoveryCILiveReceipt
	receipt.Project, receipt.ProjectID = "shop", record.ProjectID
	receipt.PlanID, receipt.DatabaseID = record.SchedulePlanID, record.DatabaseID
	receipt.Recovery.OperationID, receipt.Recovery.Status = record.OperationID, api.BackupScheduleRecoveryVerified
	receipt.PromotionRecheck = &api.BackupSchedulePromotionRecheck{
		Environments: []api.BackupSchedulePromotionEnvironmentCheck{
			{EnvironmentID: record.DatabaseID, Status: api.BackupSchedulePromotionBlocked},
			{EnvironmentID: record.EnvironmentID, Status: api.BackupSchedulePromotionReady},
		},
	}
	receipt.Handoff.PlanID, receipt.Handoff.EnvironmentID = record.PromotionPlanID, record.EnvironmentID
	receipt.Handoff.Action, receipt.Handoff.Code = "retry", "backups_ready"
	receipt.Handoff.Tool = "gregale_apply_environment_promotion"
	receipt.Handoff.Arguments, _ = json.Marshal(map[string]string{"plan_id": record.PromotionPlanID})
	until := now.Add(3 * time.Minute).UTC()
	receipt.Handoff.RetryUntil = &until
	args := map[string]any{
		"project": "shop", "plan_id": record.SchedulePlanID, "database": record.DatabaseID,
		"promotion_plan_id": record.PromotionPlanID, "promotion_environment_id": record.EnvironmentID,
	}
	return receipt, args
}

func TestParseRecoveryCILiveReceipt(t *testing.T) {
	record, _, _ := recoveryCIReportFixture(t)
	now := time.Now().UTC()
	for _, tc := range []struct {
		name   string
		change func(*postgresRecoveryCILiveReceipt)
		code   string
		exit   int
		next   string
	}{
		{name: "current retry", code: "backups_ready", exit: 0, next: "retry"},
		{name: "expired retry", change: func(receipt *postgresRecoveryCILiveReceipt) {
			past := now.Add(-time.Second)
			receipt.Handoff.RetryUntil = &past
		}, code: "recovery_ci_live_retry_expired", exit: 1, next: "check_again"},
		{name: "different operation", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.Recovery.OperationID = record.DatabaseID
		}, code: "recovery_scope_mismatch", exit: 2, next: "inspect"},
		{name: "different destination", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.Handoff.EnvironmentID = record.DatabaseID
		}, code: "recovery_scope_mismatch", exit: 2, next: "inspect"},
		{name: "wrong apply plan", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.Handoff.Arguments = json.RawMessage(`{"plan_id":"wrong-plan"}`)
		}, code: "recovery_ci_live_response_invalid", exit: 2, next: "inspect"},
		{name: "another destination is ready", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.PromotionRecheck.Environments[0].Status = api.BackupSchedulePromotionReady
			receipt.PromotionRecheck.Environments[1].Status = api.BackupSchedulePromotionBlocked
		}, code: "recovery_ci_live_response_invalid", exit: 2, next: "inspect"},
		{name: "approval expired", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.Handoff.Action, receipt.Handoff.Code = "renew_approval", "approval_expired"
		}, code: "approval_expired", exit: 1, next: "renew_approval"},
		{name: "plan expired", change: func(receipt *postgresRecoveryCILiveReceipt) {
			receipt.Handoff.Action, receipt.Handoff.Code = "replan", "plan_expired"
		}, code: "plan_expired", exit: 1, next: "replan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt, args := recoveryCILiveFixture(record, now)
			if tc.change != nil {
				tc.change(&receipt)
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			got := parseRecoveryCILiveReceipt(raw, "shop", record, args, now)
			wantPlanID := ""
			if tc.next == "retry" {
				wantPlanID = record.PromotionPlanID
			}
			if got.Code != tc.code || recoveryCIReportExitCode(got.Outcome, got.RetryWindow) != tc.exit ||
				!got.CheckedAt.Equal(now) || got.NextStep == "" || got.Next.Action != tc.next ||
				got.Next.PromotionPlanID != wantPlanID {
				t.Fatalf("live decision %+v", got)
			}
		})
	}
}

func recoveryCILiveWaitFixture(record postgresRecoveryReleaseRecord, now time.Time) (postgresRecoveryCILiveReceipt, map[string]any) {
	receipt, args := recoveryCILiveFixture(record, now)
	receipt.Recovery.Status = api.BackupScheduleRecoveryInProgress
	receipt.PromotionRecheck.Environments[1].Status = api.BackupSchedulePromotionBlocked
	receipt.Handoff.Action, receipt.Handoff.Code = "wait", "backup_schedule_recovery_in_progress"
	receipt.Handoff.Tool, receipt.Handoff.RetryUntil = recoveryCILiveTool, nil
	receipt.Handoff.Arguments, _ = json.Marshal(args)
	return receipt, args
}

func TestRecoveryCIHandoffPollingWindow(t *testing.T) {
	record, _, _ := recoveryCIReportFixture(t)
	now := time.Now().UTC()
	until := now.Add(time.Minute)
	for _, tc := range []struct {
		name    string
		seconds int64
		tool    string
		until   *time.Time
		want    string
	}{
		{name: "open", seconds: 10, tool: recoveryCILiveTool, until: &until, want: "poll"},
		{name: "would start at deadline", seconds: 60, tool: recoveryCILiveTool, until: &until, want: "wait"},
		{name: "already closed", seconds: 10, tool: recoveryCILiveTool, until: &now, want: "wait"},
		{name: "missing deadline", seconds: 10, tool: recoveryCILiveTool, want: "wait"},
		{name: "missing read tool", seconds: 10, until: &until, want: "wait"},
		{name: "overflowing delay", seconds: math.MaxInt64, tool: recoveryCILiveTool, until: &until, want: "wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt, args := recoveryCILiveWaitFixture(record, now)
			receipt.Handoff.Tool, receipt.Handoff.PollAfterSeconds, receipt.Handoff.PollUntil = tc.tool, tc.seconds, tc.until
			raw, _ := json.Marshal(receipt)
			got := parseRecoveryCILiveReceipt(raw, "shop", record, args, now)
			if got.Outcome != "wait" || got.Next.Action != tc.want {
				t.Fatalf("unexpected live decision %+v", got)
			}
			if tc.want == "poll" {
				if got.Next.PollAfterSeconds != tc.seconds || got.Next.PollUntil == nil || !got.Next.PollUntil.Equal(*tc.until) {
					t.Fatalf("unexpected polling guidance %+v", got.Next)
				}
			} else if got.Next.PollAfterSeconds != 0 || got.Next.PollUntil != nil {
				t.Fatalf("wait advertised polling %+v", got.Next)
			}
		})
	}
}

const recoveryCILiveTestToken = "gmcp_at_live_recovery_fixture"

func serveRecoveryCILiveReceipt(t *testing.T, args map[string]any, reply func() map[string]any) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	handler := recoveryCILiveTestHandler(t, args, reply)
	bridge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler.ServeHTTP(w, r)
	}))
	useRecoveryCITestBridge(t, bridge)
	return &calls
}

func recoveryCILiveTestHandler(t *testing.T, args map[string]any, reply func() map[string]any) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		var packet struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&packet) != nil || r.Method != http.MethodPost || r.URL.Path != "/mcp" ||
			r.Header.Get("Authorization") != "Bearer "+recoveryCILiveTestToken || packet.Method != "tools/call" ||
			packet.Params.Name != recoveryCILiveTool || !maps.Equal(packet.Params.Arguments, args) {
			t.Error("unexpected recovery MCP request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": packet.ID, "result": reply()})
	}
}

func useRecoveryCITestBridge(t *testing.T, bridge *httptest.Server) {
	t.Helper()
	t.Cleanup(bridge.Close)
	transport := http.DefaultTransport
	http.DefaultTransport = bridge.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("GREG_MCP_URL", bridge.URL+"/mcp")
}

func testRecoveryCIReportRefresh(t *testing.T, record postgresRecoveryReleaseRecord, invoke func(*testing.T, ...string) (int, string, string)) {
	t.Helper()
	now := time.Now()
	receipt, args := recoveryCILiveWaitFixture(record, now)
	until := now.Add(time.Minute)
	receipt.Handoff.PollAfterSeconds, receipt.Handoff.PollUntil = 10, &until
	var reject atomic.Bool
	calls := serveRecoveryCILiveReceipt(t, args, func() map[string]any {
		if reject.Load() {
			return map[string]any{"isError": true, "content": []any{}, "structuredContent": map[string]string{
				"code": "invalid_plan", "message": "sensitive error detail " + recoveryCILiveTestToken,
			}}
		}
		return map[string]any{"content": []any{}, "structuredContent": receipt}
	})
	t.Setenv("RECOVERY_REFRESH_TOKEN", recoveryCILiveTestToken)

	run := func(wantExit int, wantOutcome, wantCode, wantNext string) {
		t.Helper()
		code, out, stderr := invoke(t, "--refresh", "--token-env", "RECOVERY_REFRESH_TOKEN")
		var result postgresRecoveryCIReportResult
		if code != wantExit || stderr != "" || json.Unmarshal([]byte(out), &result) != nil ||
			result.Outcome != "retry" || result.RetryWindow != "open" || result.Live == nil ||
			result.Live.Polling != nil ||
			result.Live.Outcome != wantOutcome || result.Live.Code != wantCode ||
			result.Live.CheckedAt.IsZero() || result.Live.NextStep == "" || result.Live.Next.Action != wantNext ||
			strings.Contains(out, recoveryCILiveTestToken) || strings.Contains(out, "sensitive error detail") {
			t.Fatalf("exit=%d output=%q stderr=%q", code, out, stderr)
		}
		if wantOutcome == "wait" && (result.Live.OperationID != record.OperationID ||
			result.Live.EnvironmentID != record.EnvironmentID || result.Live.Project != "shop") {
			t.Fatalf("live result does not preserve the exact scope: %+v", result.Live)
		}
	}
	run(1, "wait", "backup_schedule_recovery_in_progress", "poll")
	reject.Store(true)
	run(2, "error", "invalid_plan", "inspect")
	if calls.Load() != 2 {
		t.Fatalf("expected one MCP read per refresh, got %d", calls.Load())
	}

	reject.Store(false)
	t.Setenv("RECOVERY_REFRESH_TOKEN", "")
	credentialPath := filepath.Join(t.TempDir(), "credential.json")
	credential := testRecoveryCICredentialFile(record, os.Getenv("GREG_MCP_URL"), time.Now().Add(time.Minute))
	if err := writeNewPrivateJSONFile(credentialPath, credential); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invoke(t, "--refresh", "--credential-file", credentialPath)
	var result postgresRecoveryCIReportResult
	if code != 1 || stderr != "" || json.Unmarshal([]byte(out), &result) != nil || !result.RecordVerified ||
		result.Outcome != "retry" || result.Live == nil || result.Live.Outcome != "wait" ||
		result.Live.OperationID != record.OperationID || strings.Contains(out, recoveryCILiveTestToken) || calls.Load() != 3 {
		t.Fatalf("credential file refresh exit=%d calls=%d output=%q stderr=%q", code, calls.Load(), out, stderr)
	}
}

func testRecoveryCIReportWait(t *testing.T, record postgresRecoveryReleaseRecord, invoke func(*testing.T, ...string) (int, string, string)) {
	t.Helper()
	now := time.Now()
	pending, args := recoveryCILiveWaitFixture(record, now)
	until := now.Add(time.Minute)
	pending.Handoff.PollAfterSeconds, pending.Handoff.PollUntil = 1, &until
	longWait := pending
	longWait.Handoff.PollAfterSeconds = 10
	renew, _ := recoveryCILiveFixture(record, now)
	renew.Handoff.Action, renew.Handoff.Code = "renew_approval", "approval_expired"
	renew.Handoff.Tool, renew.Handoff.Arguments, renew.Handoff.RetryUntil = "", nil, nil
	var replies atomic.Int32
	calls := serveRecoveryCILiveReceipt(t, args, func() map[string]any {
		receipt := renew
		switch replies.Add(1) {
		case 1:
			receipt = longWait
		case 2:
			receipt = pending
		}
		return map[string]any{"content": []any{}, "structuredContent": receipt}
	})
	t.Setenv("RECOVERY_REFRESH_TOKEN", recoveryCILiveTestToken)

	run := func(budget, outcome, decisionCode, stop string, expectedReads int) {
		t.Helper()
		code, output, stderr := invoke(t, "--attempt", "2", "--refresh", "--token-env", "RECOVERY_REFRESH_TOKEN", "--wait", budget)
		var report postgresRecoveryCIReportResult
		if code != 1 || stderr != "" || json.Unmarshal([]byte(output), &report) != nil || !report.RecordVerified ||
			report.Outcome != "retry" || report.GitHub.RunAttempt != "2" || report.Live == nil ||
			report.Live.Outcome != outcome || report.Live.Code != decisionCode || report.Live.OperationID != record.OperationID ||
			report.Live.Polling == nil || report.Live.Polling.Reads != expectedReads || report.Live.Polling.StopReason != stop {
			t.Fatalf("report exit=%d output=%q stderr=%q", code, output, stderr)
		}
	}
	// The artifact download exceeds the live budget. It must still yield one live read.
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DELAY", "3")
	run("2s", "wait", "backup_schedule_recovery_in_progress", "wait_budget_exhausted", 1)
	t.Setenv("RECOVERY_REPORT_ARTIFACT_DELAY", "")
	run("8s", "renew_approval", "approval_expired", "decision_returned", 2)
	if calls.Load() != 3 {
		t.Fatalf("expected three scoped MCP calls across the two refreshes, got %d", calls.Load())
	}
}

func TestPostgresRecoveryCICheckCommand(t *testing.T) {
	resetJSONOut(t)
	record, _, _ := recoveryCIReportFixture(t)
	recordPath := filepath.Join(t.TempDir(), "release-record.json")
	if err := os.WriteFile(recordPath, []byte(recoveryRecordJSONFixture), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GREG_MCP_ACCESS_TOKEN", recoveryCILiveTestToken)
	receipt, args := recoveryCILiveFixture(record, time.Now())
	calls := serveRecoveryCILiveReceipt(t, args, func() map[string]any {
		return map[string]any{"content": []any{}, "structuredContent": receipt}
	})
	stdout, readStderr, restore := swapIO(t)
	defer restore()
	code := Run([]string{"postgres", "recovery-ci", "check", "--record", recordPath, "--project", "shop", "--json"})
	var got struct {
		SchemaVersion int `json:"schema_version"`
		postgresRecoveryCILiveDecision
		Polling *postgresRecoveryCIPolling `json:"polling"`
	}
	if code != 0 || readStderr() != "" || json.Unmarshal(stdout.Bytes(), &got) != nil ||
		got.SchemaVersion != 1 || got.Outcome != "retry" || got.OperationID != record.OperationID ||
		got.EnvironmentID != record.EnvironmentID || got.RetryUntil == nil || got.Next.Action != "retry" ||
		got.Next.PromotionPlanID != record.PromotionPlanID || got.CheckedAt.IsZero() || got.Polling != nil ||
		strings.Contains(stdout.String(), recoveryCILiveTestToken) || calls.Load() != 1 {
		t.Fatalf("check exit=%d calls=%d output=%q stderr=%q", code, calls.Load(), stdout.String(), readStderr())
	}

	stdout.Reset()
	code = Run([]string{"postgres", "recovery-ci", "check", "--record", recordPath, "--json"})
	var problem api.Problem
	if code != 1 || stdout.Len() != 0 || json.Unmarshal([]byte(readStderr()), &problem) != nil ||
		problem.Code != "invalid_recovery_ci_check_arguments" || calls.Load() != 1 {
		t.Fatalf("invalid check exit=%d calls=%d output=%q stderr=%q", code, calls.Load(), stdout.String(), readStderr())
	}
}

func TestPostgresRecoveryCICheckWait(t *testing.T) {
	record, _, _ := recoveryCIReportFixture(t)
	recordPath := filepath.Join(t.TempDir(), "release-record.json")
	if err := os.WriteFile(recordPath, []byte(recoveryRecordJSONFixture), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GREG_MCP_ACCESS_TOKEN", recoveryCILiveTestToken)
	wait, args := recoveryCILiveWaitFixture(record, time.Now())
	until := time.Now().Add(time.Minute)
	wait.Handoff.PollAfterSeconds, wait.Handoff.PollUntil = 1, &until
	longWait := wait
	longWait.Handoff.PollAfterSeconds = 10
	retry, _ := recoveryCILiveFixture(record, time.Now())
	var replies atomic.Int32
	calls := serveRecoveryCILiveReceipt(t, args, func() map[string]any {
		receipt := retry
		switch replies.Add(1) {
		case 1:
			receipt = longWait
		case 2:
			receipt = wait
		}
		return map[string]any{"content": []any{}, "structuredContent": receipt}
	})
	for _, tc := range []struct {
		budget  string
		seconds float64
		exit    int
		calls   int32
		reads   int
		outcome string
		stop    string
	}{
		{budget: "2s", seconds: 2, exit: 1, calls: 1, reads: 1, outcome: "wait", stop: "wait_budget_exhausted"},
		{budget: "8s", seconds: 8, exit: 0, calls: 3, reads: 2, outcome: "retry", stop: "decision_returned"},
	} {
		t.Run(tc.budget, func(t *testing.T) {
			resetJSONOut(t)
			stdout, readStderr, restore := swapIO(t)
			defer restore()
			exit := Run([]string{"postgres", "recovery-ci", "check", "--record", recordPath, "--project", "shop", "--wait", tc.budget, "--json"})
			var result postgresRecoveryCICheckResult
			if exit != tc.exit || calls.Load() != tc.calls || readStderr() != "" ||
				json.Unmarshal(stdout.Bytes(), &result) != nil || result.Polling == nil || result.Outcome != tc.outcome ||
				result.OperationID != record.OperationID || result.EnvironmentID != record.EnvironmentID ||
				result.Polling.BudgetSeconds != tc.seconds || result.Polling.StopReason != tc.stop || result.Polling.Reads != tc.reads {
				t.Fatalf("check exit=%d calls=%d stdout=%q stderr=%q", exit, calls.Load(), stdout.String(), readStderr())
			}
			if tc.reads > 1 && result.Polling.ElapsedMS < 1000 {
				t.Fatalf("read again before the server interval: %+v", result.Polling)
			}
		})
	}
	t.Run("invalid wait", func(t *testing.T) {
		resetJSONOut(t)
		stdout, readStderr, restore := swapIO(t)
		defer restore()
		exit := Run([]string{"postgres", "recovery-ci", "check", "--record", recordPath, "--project", "shop", "--wait", "181s", "--json"})
		var problem api.Problem
		if exit != 1 || stdout.Len() != 0 || json.Unmarshal([]byte(readStderr()), &problem) != nil ||
			problem.Code != "invalid_recovery_ci_check_wait" || calls.Load() != 3 {
			t.Fatalf("check exit=%d calls=%d stdout=%q stderr=%q", exit, calls.Load(), stdout.String(), readStderr())
		}
	})
}
