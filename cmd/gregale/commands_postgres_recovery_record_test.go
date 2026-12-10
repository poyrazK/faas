package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const recoveryRecordCommit = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

const recoveryRecordPlanFixture = `{
	"action":"environment_promotion",
	"plan_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	"project":"shop",
	"project_id":"00000000-0000-0000-0000-000000000001",
	"environment":"production",
	"environment_id":"00000000-0000-0000-0000-000000000005",
	"approval_token":"private-fixture-token"
}`

const recoveryRecordReceiptFixture = `{
	"project":"shop",
	"project_id":"00000000-0000-0000-0000-000000000001",
	"plan_id":"00000000-0000-0000-0000-000000000002",
	"database_id":"00000000-0000-0000-0000-000000000003",
	"environments":[{"environment":"production","environment_id":"00000000-0000-0000-0000-000000000005"}],
	"recovery":{"status":"in_progress","operation_id":"00000000-0000-0000-0000-000000000004"}
}`

const recoveryRecordJSONFixture = `{"schema_version":1,"project_id":"00000000-0000-0000-0000-000000000001","schedule_plan_id":"00000000-0000-0000-0000-000000000002","database_id":"00000000-0000-0000-0000-000000000003","operation_id":"00000000-0000-0000-0000-000000000004","promotion_plan_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","environment_id":"00000000-0000-0000-0000-000000000005","reviewed_commit_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`

func runPostgresRecoveryRecord(t *testing.T, plan, receipt, commit string) (int, string, string) {
	t.Helper()
	resetJSONOut(t)
	dir := t.TempDir()
	promotionPath, receiptPath := filepath.Join(dir, "promotion.json"), filepath.Join(dir, "recovery.json")
	if err := os.WriteFile(promotionPath, []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath, []byte(receipt), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, readStderr, restore := swapIO(t)
	defer restore()
	code := Run([]string{"postgres", "recovery-record", "--promotion-file", promotionPath,
		"--recovery-file", receiptPath, "--commit", commit, "--json"})
	return code, stdout.String(), readStderr()
}

func TestPostgresRecoveryRecord(t *testing.T) {
	wrap := func(value string) string { return `{"result":{"structuredContent":` + value + `}}` }
	for _, tc := range []struct {
		name, plan, receipt, commit, problem string
	}{
		{"saved JSON", recoveryRecordPlanFixture, recoveryRecordReceiptFixture, recoveryRecordCommit, ""},
		{"MCP exchanges", wrap(recoveryRecordPlanFixture), wrap(recoveryRecordReceiptFixture), recoveryRecordCommit, ""},
		{"failed admitted operation", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, "in_progress", "failed", 1), recoveryRecordCommit, ""},
		{"other project", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, "000000000001", "000000000006", 1), recoveryRecordCommit, "project_mismatch"},
		{"other destination", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, "000000000005", "000000000007", 1), recoveryRecordCommit, "promotion_destination_mismatch"},
		{"awaiting admission", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, "in_progress", "not_started", 1), recoveryRecordCommit, "recovery_not_admitted"},
		{"preview with an operation in the approval prompt", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, `"recovery":`, `"approval":`, 1), recoveryRecordCommit, "recovery_not_admitted"},
		{"missing operation identity", recoveryRecordPlanFixture, strings.Replace(recoveryRecordReceiptFixture, "00000000-0000-0000-0000-000000000004", "", 1), recoveryRecordCommit, "invalid_recovery_receipt"},
		{"abbreviated commit", recoveryRecordPlanFixture, recoveryRecordReceiptFixture, "bb", "invalid_reviewed_commit"},
		{"wrong plan kind", strings.Replace(recoveryRecordPlanFixture, "environment_promotion", "environment_rollback", 1), recoveryRecordReceiptFixture, recoveryRecordCommit, "invalid_promotion_plan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runPostgresRecoveryRecord(t, tc.plan, tc.receipt, tc.commit)
			if tc.problem == "" {
				if code != 0 || out != recoveryRecordJSONFixture+"\n" || stderr != "" {
					t.Fatalf("exit=%d record=%q stderr=%q", code, out, stderr)
				}
				return
			}
			var problem api.Problem
			if err := json.Unmarshal([]byte(stderr), &problem); err != nil || problem.Code != tc.problem || code != 1 || out != "" ||
				strings.Contains(stderr, "private-fixture-token") {
				t.Fatalf("exit=%d record=%q problem=%q (%v)", code, out, stderr, err)
			}
		})
	}
}

func TestPostgresRecoveryRecordFeedsAction(t *testing.T) {
	for _, dependency := range []string{"bash", "git", "gzip", "jq", "node"} {
		if _, err := exec.LookPath(dependency); err != nil {
			t.Skipf("consumer Action fixture requires %s", dependency)
		}
	}
	code, out, stderr := runPostgresRecoveryRecord(t, recoveryRecordPlanFixture, recoveryRecordReceiptFixture, recoveryRecordCommit)
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	recordPath := filepath.Join(t.TempDir(), "release-record.json")
	if err := os.WriteFile(recordPath, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci", "test_postgres_recovery_action.sh"), recordPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("packaged recovery Action rejected the generated record: %v\n%s", err, output)
	}
}
