package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

const preflightBindingID = "00000000-0000-0000-0000-000000000011"

func recoveryCIPreflightFixture(t *testing.T) (mcpmanagement.PostgresRecoveryCIBindingStatus, postgresRecoveryReleaseRecord, string) {
	t.Helper()
	var record postgresRecoveryReleaseRecord
	if err := json.Unmarshal([]byte(recoveryRecordJSONFixture), &record); err != nil {
		t.Fatal(err)
	}
	code, next := mcpmanagement.PostgresRecoveryCIBindingDecision(mcpmanagement.PostgresRecoveryCIBindingActive)
	status := mcpmanagement.PostgresRecoveryCIBindingStatus{
		SchemaVersion: 1, BindingID: preflightBindingID, Audience: "gregale:postgres-recovery:" + preflightBindingID,
		ExpiresAt: time.Now().Add(time.Minute).UTC(), Status: mcpmanagement.PostgresRecoveryCIBindingActive,
		Code: code, NextStep: next, OperationID: record.OperationID, ReviewedCommitSHA: record.ReviewedCommitSHA,
		Project: "shop", GitHub: api.HostingOIDCTrustRules{
			Repository: "example-org/shop", RepositoryID: "123", RepositoryOwnerID: "456",
			Ref: "refs/heads/main", WorkflowRef: "example-org/shop/.github/workflows/release.yml@refs/heads/main",
			EventName: "push", Environment: "production",
		},
	}
	raw := fmt.Sprintf(`on:
  push:
    branches: [main]
permissions:
  id-token: write
jobs:
  recovery:
    runs-on: ubuntu-latest
    environment:
      name: production
    steps:
      - uses: poyrazK/faas/.github/actions/postgres-recovery-check@%s
        with:
          oidc-binding-id: %s
          mcp-url: https://bridge.example/mcp
          project: shop
          project-id: %s
          release-record: |
            %s
          wait-seconds: 90
`, record.ReviewedCommitSHA, preflightBindingID, record.ProjectID, recoveryRecordJSONFixture)
	return status, record, raw
}

func TestPostgresRecoveryCIWorkflowPreflight(t *testing.T) {
	status, record, workflow := recoveryCIPreflightFixture(t)
	for _, tc := range []struct {
		name, from, to, job, outcome, code, input string
	}{
		{name: "static pass", outcome: recoveryCIPass, code: "recovery_ci_trigger_matches"},
		{name: "missing event", from: "  push:", to: "  pull_request:", outcome: recoveryCIBlock, code: "recovery_ci_event_mismatch"},
		{name: "branch filter", from: "branches: [main]", to: "branches: [another]", outcome: recoveryCIBlock, code: "recovery_ci_branch_mismatch"},
		{name: "glob filter", from: "branches: [main]", to: "branches: ['release/**']", outcome: recoveryCIRuntime, code: "recovery_ci_push_filter_runtime"},
		{name: "job overrides permission", from: "    environment:", to: "    permissions: {contents: read}\n    environment:", outcome: recoveryCIBlock, code: "recovery_ci_oidc_permission_missing"},
		{name: "missing OIDC permission", from: "id-token: write", to: "id-token: none", outcome: recoveryCIBlock, code: "recovery_ci_oidc_permission_missing"},
		{name: "wrong environment", from: "name: production", to: "name: staging", outcome: recoveryCIBlock, code: "recovery_ci_environment_mismatch"},
		{name: "dynamic environment", from: "name: production", to: "name: ${{ inputs.environment }}", outcome: recoveryCIRuntime, code: "recovery_ci_environment_runtime"},
		{name: "dynamic input", from: "oidc-binding-id: " + preflightBindingID, to: "oidc-binding-id: ${{ inputs.binding }}", outcome: recoveryCIRuntime, code: "recovery_ci_input_runtime", input: "oidc-binding-id"},
		{name: "wrong record", from: recoveryRecordJSONFixture, to: strings.Replace(recoveryRecordJSONFixture, record.EnvironmentID, record.ProjectID, 1), outcome: recoveryCIBlock, code: "recovery_ci_input_mismatch", input: "release-record"},
		{name: "mixed authentication", from: "          wait-seconds: 90", to: "          mcp-access-token: fake-oauth-token", outcome: recoveryCIBlock, code: "recovery_ci_input_mismatch", input: "mcp-access-token"},
		{name: "server mismatch", from: "mcp-url: https://bridge.example/mcp", to: "mcp-url: https://another.example/mcp", outcome: recoveryCIBlock, code: "recovery_ci_input_mismatch", input: "mcp-url"},
		{name: "wrong project slug", from: "project: shop", to: "project: another-shop", outcome: recoveryCIBlock, code: "recovery_ci_input_mismatch", input: "project"},
		{name: "unpinned Action", from: "postgres-recovery-check@" + record.ReviewedCommitSHA, to: "postgres-recovery-check@main", outcome: recoveryCIBlock, code: "recovery_ci_action_pin_invalid"},
		{name: "wrong job ID", job: "another", outcome: recoveryCIBlock, code: "recovery_ci_job_not_found"},
		{name: "disabled job", from: "    environment:", to: "    if: false\n    environment:", outcome: recoveryCIBlock, code: "recovery_ci_job_disabled"},
		{name: "duplicate event key", from: "permissions:", to: "on: workflow_dispatch\npermissions:", outcome: recoveryCIBlock, code: "recovery_ci_workflow_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := workflow
			if tc.from != "" {
				raw = strings.Replace(raw, tc.from, tc.to, 1)
			}
			report := postgresRecoveryCIPreflight{Outcome: recoveryCIPass}
			report.checkWorkflow([]byte(raw), "main", tc.job, "https://bridge.example/mcp", status, record)
			found := slices.ContainsFunc(report.Checks, func(check postgresRecoveryCIPreflightCheck) bool {
				return check.Code == tc.code && check.Input == tc.input
			})
			if !found || report.Outcome != tc.outcome {
				t.Fatalf("outcome %q checks %+v", report.Outcome, report.Checks)
			}
			if out, _ := json.Marshal(report); strings.Contains(string(out), "fake-oauth-token") || strings.Contains(string(out), recoveryRecordJSONFixture) {
				t.Fatal("workflow input leaked into the preflight report")
			}
		})
	}
}

func TestPostgresRecoveryCIPreflightCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the GitHub CLI fixture uses a POSIX executable")
	}
	const token = "gmcp_at_preflight_fixture"
	status, record, workflow := recoveryCIPreflightFixture(t)
	var calls atomic.Int32
	var manualTrigger atomic.Bool
	var revokeOnCall atomic.Int32
	bridge := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		call := calls.Add(1)
		if req.Method != http.MethodGet || req.URL.Path != postgresRecoveryCIBindingPath+"/"+preflightBindingID ||
			req.Header.Get("Authorization") != "Bearer "+token {
			t.Error("unexpected binding status request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		current := status
		if manualTrigger.Load() {
			current.GitHub.EventName = "workflow_dispatch"
		}
		if call == revokeOnCall.Load() {
			now := time.Now().UTC()
			current.RevokedAt, current.Status = &now, mcpmanagement.PostgresRecoveryCIBindingRevoked
			current.Code, current.NextStep = mcpmanagement.PostgresRecoveryCIBindingDecision(current.Status)
		}
		_ = json.NewEncoder(w).Encode(struct {
			mcpmanagement.PostgresRecoveryCIBindingStatus
			Record postgresRecoveryReleaseRecord `json:"release_record"`
		}{current, record})
	}))
	defer bridge.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = bridge.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("GREG_MCP_URL", bridge.URL+"/mcp")
	t.Setenv("PREFLIGHT_MCP_TOKEN", token)
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	logPath := filepath.Join(dir, "calls")
	workflowPath := filepath.Join(dir, "workflow.yml")
	t.Setenv("PREFLIGHT_GH_CALLS", logPath)
	t.Setenv("PREFLIGHT_WORKFLOW_PATH", workflowPath)
	t.Setenv("PREFLIGHT_COMMIT", record.ReviewedCommitSHA)
	t.Setenv("PREFLIGHT_BRANCH_SHA", record.ReviewedCommitSHA)
	t.Setenv("PREFLIGHT_DEFAULT_BRANCH", "main")
	gh := `#!/bin/sh
test -z "${PREFLIGHT_MCP_TOKEN:-}" && test "$GH_PROMPT_DISABLED" = 1 &&
  test "$1" = api && test "$2" = --hostname && test "$3" = github.com || exit 1
shift 3
if test "$#" = 1 && test "$1" = repos/example-org/shop; then
  printf '%s\n' repository >> "$PREFLIGHT_GH_CALLS"
  printf '{"full_name":"example-org/shop","id":123,"owner":{"id":456},"default_branch":"%s"}\n' "$PREFLIGHT_DEFAULT_BRANCH"
elif test "$#" = 3 && test "$1" = --method && test "$2" = GET &&
  test "$3" = repos/example-org/shop/git/ref/heads/main; then
  printf '%s\n' branch >> "$PREFLIGHT_GH_CALLS"
  head="$PREFLIGHT_BRANCH_SHA"
  if test -n "${PREFLIGHT_BRANCH_CHANGE:-}"; then
    if test -e "$PREFLIGHT_BRANCH_MARKER"; then head="$PREFLIGHT_BRANCH_CHANGE"; else : > "$PREFLIGHT_BRANCH_MARKER"; fi
  fi
  printf '{"ref":"refs/heads/main","object":{"type":"commit","sha":"%s"}}\n' "$head"
elif test "$#" = 3 && test "$1" = --method && test "$2" = GET &&
  test "$3" = repos/example-org/shop/git/ref/heads/trunk; then
  printf '%s\n' default-branch >> "$PREFLIGHT_GH_CALLS"
  printf '{"ref":"refs/heads/trunk","object":{"type":"commit","sha":"%s"}}\n' "$PREFLIGHT_DEFAULT_COMMIT"
elif test "$#" = 5 && test "$1" = --method && test "$2" = GET && test "$3" = -H &&
  test "$4" = 'Accept: application/vnd.github.raw+json' &&
  test "$5" = "repos/example-org/shop/contents/.github/workflows/release.yml?ref=$PREFLIGHT_COMMIT"; then
  printf '%s\n' workflow >> "$PREFLIGHT_GH_CALLS"
  /bin/cat "$PREFLIGHT_WORKFLOW_PATH"
elif test "$#" = 5 && test "$1" = --method && test "$2" = GET && test "$3" = -H &&
  test "$4" = 'Accept: application/vnd.github.raw+json' &&
  test "$5" = "repos/example-org/shop/contents/.github/workflows/release.yml?ref=${PREFLIGHT_DEFAULT_COMMIT:-}"; then
  printf '%s\n' default-workflow >> "$PREFLIGHT_GH_CALLS"
  printf '%s\n' 'on: workflow_dispatch'
elif test "$#" = 12 && test "$1" = --method && test "$2" = POST && test "$3" = --include &&
  test "$4" = -H && test "$5" = 'Accept: application/vnd.github+json' &&
  test "$6" = -H && test "$7" = 'Content-Type: application/json' &&
  test "$8" = -H && test "$9" = 'X-GitHub-Api-Version: 2026-03-10' &&
  test "${10}" = --input && test "${11}" = - &&
  test "${12}" = repos/example-org/shop/actions/workflows/release.yml/dispatches; then
  printf '%s\n' dispatch >> "$PREFLIGHT_GH_CALLS"
  /bin/cat > "$PREFLIGHT_DISPATCH_REQUEST"
  if test -n "${PREFLIGHT_DISPATCH_COLLISION:-}"; then
    printf '%s\n' occupied > "$PREFLIGHT_DISPATCH_COLLISION"
  fi
  /bin/cat "$PREFLIGHT_DISPATCH_RESPONSE"
  exit "${PREFLIGHT_DISPATCH_EXIT:-0}"
elif test "$#" = 2 && test "$1" = --include && test -n "${PREFLIGHT_REPORT_RUN_ID:-}" &&
  test "$2" = "repos/example-org/shop/actions/runs/$PREFLIGHT_REPORT_RUN_ID"; then
  printf '%s\n' report-run >> "$PREFLIGHT_GH_CALLS"
  if test -n "${PREFLIGHT_REPORT_RECEIPT:-}"; then
    /bin/cat "$PREFLIGHT_REPORT_RECEIPT" > "$PREFLIGHT_REPORT_RECEIPT.initial" || exit 1
  fi
  if test -n "${PREFLIGHT_REPORT_RUN_DELAY:-}"; then /bin/sleep "$PREFLIGHT_REPORT_RUN_DELAY"; fi
  printf 'HTTP/2.0 200 OK\r\n\r\n'
  /bin/cat "${PREFLIGHT_REPORT_INITIAL_RUN:-$PREFLIGHT_REPORT_RUN}"
elif test "$#" = 2 && test "$1" = --include && test -n "${PREFLIGHT_REPORT_RUN_ID:-}" &&
  test "$2" = "repos/example-org/shop/actions/runs/$PREFLIGHT_REPORT_RUN_ID/attempts/2"; then
  printf '%s\n' report-attempt >> "$PREFLIGHT_GH_CALLS"
  if test -n "${PREFLIGHT_REPORT_RECEIPT:-}"; then
    /bin/cat "$PREFLIGHT_REPORT_RECEIPT" > "$PREFLIGHT_REPORT_RECEIPT.pinned" || exit 1
  fi
  printf 'HTTP/2.0 200 OK\r\n\r\n'
  /bin/cat "$PREFLIGHT_REPORT_RUN"
elif test "$#" = 2 && test "$1" = --include && test -n "${PREFLIGHT_REPORT_RUN_ID:-}" &&
  test "$2" = "repos/example-org/shop/actions/runs/$PREFLIGHT_REPORT_RUN_ID/artifacts?name=gregale-postgres-recovery-$PREFLIGHT_REPORT_RUN_ID-2"; then
  printf '%s\n' report-artifacts >> "$PREFLIGHT_GH_CALLS"
  printf 'HTTP/2.0 200 OK\r\n\r\n'
  /bin/cat "$PREFLIGHT_REPORT_ARTIFACTS"
elif test "$#" = 2 && test "$1" = --include && test "$2" = repos/example-org/shop/actions/artifacts/333/zip; then
  printf '%s\n' report-archive >> "$PREFLIGHT_GH_CALLS"
  printf 'HTTP/2.0 200 OK\r\n\r\n'
  /bin/cat "$PREFLIGHT_REPORT_ARCHIVE"
else
  exit 1
fi
`
	recordPath := filepath.Join(dir, "record.json")
	for path, body := range map[string]string{
		filepath.Join(dir, "gh"): gh,
		recordPath:               recoveryRecordJSONFixture,
		workflowPath:             strings.Replace(workflow, "https://bridge.example/mcp", bridge.URL+"/mcp", 1),
	} {
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}

	invoke := func(t *testing.T, command string, flags ...string) (int, string, string) {
		t.Helper()
		resetJSONOut(t)
		stdout, stderr, restore := swapIO(t)
		defer restore()
		code := Run(append([]string{"postgres", "recovery-ci", command, preflightBindingID, "--record", recordPath,
			"--token-env", "PREFLIGHT_MCP_TOKEN", "--json"}, flags...))
		return code, stdout.String(), stderr()
	}
	run := func(flags ...string) (int, postgresRecoveryCIPreflight) {
		t.Helper()
		code, stdout, stderr := invoke(t, "preflight", flags...)
		var got postgresRecoveryCIPreflight
		if err := json.Unmarshal([]byte(stdout), &got); err != nil || stderr != "" || strings.Contains(stdout, token) {
			t.Fatalf("exit=%d output=%q error=%q decode=%v", code, stdout, stderr, err)
		}
		return code, got
	}
	code, result := run()
	if code != 0 || result.Outcome != recoveryCIPass || result.SecondsRemaining <= 0 || result.Job != "recovery" || result.Step != 1 ||
		result.DispatchPlan != nil {
		t.Fatalf("preflight exit=%d result=%+v", code, result)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || string(log) != "repository\nworkflow\n" || calls.Load() != 1 {
		t.Fatalf("preflight did not make just the expected reads: %q, %d, %v", log, calls.Load(), err)
	}

	mismatch := strings.Replace(recoveryRecordJSONFixture, record.EnvironmentID, record.ProjectID, 1)
	if err := os.WriteFile(recordPath, []byte(mismatch), 0600); err != nil {
		t.Fatal(err)
	}
	code, result = run()
	if code != 1 || result.Outcome != recoveryCIBlock ||
		!slices.ContainsFunc(result.Checks, func(check postgresRecoveryCIPreflightCheck) bool {
			return check.Code == "recovery_oidc_record_mismatch"
		}) {
		t.Fatalf("unapproved destination not blocked: exit=%d result=%+v", code, result)
	}
	after, err := os.ReadFile(logPath)
	if err != nil || string(after) != string(log) || calls.Load() != 2 {
		t.Fatalf("mismatched record caused a GitHub read: %q, %d, %v", after, calls.Load(), err)
	}

	if err := os.WriteFile(recordPath, []byte(recoveryRecordJSONFixture), 0600); err != nil {
		t.Fatal(err)
	}
	code, result = run("--dispatch-plan")
	if code != 1 || result.DispatchPlan == nil || result.DispatchPlan.Status != "blocked" || result.DispatchPlan.Payload != nil {
		t.Fatalf("push binding must not yield a dispatch payload: exit=%d result=%+v", code, result)
	}
	after, err = os.ReadFile(logPath)
	if err != nil || string(after) != string(log) {
		t.Fatalf("unsupported trigger caused GitHub requests: %q %v", after, err)
	}

	manualTrigger.Store(true)
	dispatchWorkflow := strings.NewReplacer(
		"  push:\n    branches: [main]", "  workflow_dispatch:\n    inputs:\n      binding:\n        type: string\n        required: true\n      release_record:\n        type: string\n        required: true\n      wait_seconds:\n        type: number\n        default: 90",
		"oidc-binding-id: "+preflightBindingID, "oidc-binding-id: ${{ inputs.binding }}",
		"release-record: |\n            "+recoveryRecordJSONFixture, "release-record: ${{ github.event.inputs.release_record }}",
		"wait-seconds: 90", "wait-seconds: ${{ inputs.wait_seconds }}",
		"https://bridge.example/mcp", bridge.URL+"/mcp",
	).Replace(workflow)
	if err := os.WriteFile(workflowPath, []byte(dispatchWorkflow), 0600); err != nil {
		t.Fatal(err)
	}
	code, result = run("--dispatch-plan")
	plan := result.DispatchPlan
	if code != 0 || plan == nil || plan.Status != "ready" || plan.Repository != "example-org/shop" ||
		plan.Workflow != ".github/workflows/release.yml" || plan.Ref != "refs/heads/main" ||
		plan.CurrentCommitSHA != record.ReviewedCommitSHA || plan.ReviewedCommitSHA != record.ReviewedCommitSHA ||
		plan.RefCheckedAt == nil || plan.SecondsRemaining <= 0 || plan.Payload == nil || plan.Payload.Ref != "main" ||
		len(plan.Payload.Inputs) != 3 || plan.Payload.Inputs["binding"] != preflightBindingID ||
		plan.Payload.Inputs["release_record"] != recoveryRecordJSONFixture || plan.Payload.Inputs["wait_seconds"] != float64(90) {
		t.Fatalf("unexpected dispatch plan exit=%d result=%+v plan=%+v", code, result, plan)
	}
	moreChecks, err := os.ReadFile(logPath)
	if err != nil || string(moreChecks) != string(log)+"repository\nbranch\nworkflow\n" {
		t.Fatalf("dispatch planning did not issue the expected read-only requests: %q %v", moreChecks, err)
	}

	moved := strings.Repeat("c", 40)
	t.Setenv("PREFLIGHT_BRANCH_SHA", moved)
	code, result = run("--dispatch-plan")
	plan = result.DispatchPlan
	if code != 1 || plan == nil || plan.Status != "blocked" || plan.Payload != nil ||
		plan.CurrentCommitSHA != moved || plan.ReviewedCommitSHA != record.ReviewedCommitSHA {
		t.Fatalf("branch moved: exit=%d result=%+v plan=%+v", code, result, plan)
	}
	after, err = os.ReadFile(logPath)
	if err != nil || string(after) != string(moreChecks)+"repository\nbranch\n" {
		t.Fatalf("branch mismatch did not stop review: %q %v", after, err)
	}

	t.Setenv("PREFLIGHT_BRANCH_SHA", record.ReviewedCommitSHA)
	unresolved := strings.Replace(dispatchWorkflow, "${{ inputs.binding }}", "${{ vars.BINDING }}", 1)
	if err := os.WriteFile(workflowPath, []byte(unresolved), 0600); err != nil {
		t.Fatal(err)
	}
	code, result = run("--dispatch-plan")
	plan = result.DispatchPlan
	if code != 2 || plan == nil || plan.Status != "needs_review" || plan.Payload != nil {
		t.Fatalf("unresolved expression: exit=%d result=%+v plan=%+v", code, result, plan)
	}

	required := strings.Replace(dispatchWorkflow, "    inputs:\n", "    inputs:\n      additional:\n        type: string\n        required: true\n", 1)
	if err := os.WriteFile(workflowPath, []byte(required), 0600); err != nil {
		t.Fatal(err)
	}
	code, result = run("--dispatch-plan")
	plan = result.DispatchPlan
	if code != 2 || plan == nil || plan.Status != "needs_review" || plan.Payload != nil ||
		!slices.ContainsFunc(result.Checks, func(check postgresRecoveryCIPreflightCheck) bool {
			return check.Code == "recovery_ci_dispatch_required_input_unverified" && check.Input == "additional"
		}) {
		t.Fatalf("unmapped required input: exit=%d result=%+v plan=%+v", code, result, plan)
	}

	if err := os.WriteFile(workflowPath, []byte(dispatchWorkflow), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PREFLIGHT_DEFAULT_BRANCH", "trunk")
	t.Setenv("PREFLIGHT_DEFAULT_COMMIT", strings.Repeat("d", 40))
	code, result = run("--dispatch-plan")
	plan = result.DispatchPlan
	if code != 0 || plan == nil || plan.Status != "ready" || plan.Payload == nil || plan.Payload.Ref != "main" ||
		!slices.ContainsFunc(result.Checks, func(check postgresRecoveryCIPreflightCheck) bool {
			return check.Code == "recovery_ci_dispatch_default_workflow_matches"
		}) {
		t.Fatalf("different default branch: exit=%d result=%+v plan=%+v", code, result, plan)
	}
	after, err = os.ReadFile(logPath)
	if err != nil || !strings.HasSuffix(string(after), "repository\nbranch\nworkflow\ndefault-branch\ndefault-workflow\n") {
		t.Fatalf("expected read-only default branch verification: %q %v", after, err)
	}

	t.Run("dispatch", func(t *testing.T) {
		t.Setenv("PREFLIGHT_DEFAULT_BRANCH", "main")
		testPostgresRecoveryCIDispatch(t, recordPath, token, &calls, &revokeOnCall, invoke)
	})
}
