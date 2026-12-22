package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type restoreDrillTestReport struct {
	Status             string    `json:"status"`
	BackupID           string    `json:"backup_id"`
	ManifestSHA256     string    `json:"manifest_sha256"`
	CapturedAt         time.Time `json:"captured_at"`
	StartedAt          time.Time `json:"started_at"`
	CompletedAt        time.Time `json:"completed_at"`
	SnapshotAgeSeconds int64     `json:"snapshot_age_seconds"`
	ExpectedObjects    int       `json:"objects_expected"`
	ExpectedBytes      int64     `json:"bytes_expected"`
	RestoredObjects    int       `json:"objects_restored"`
	RestoredBytes      int64     `json:"bytes_restored"`
	Issues             []struct {
		Code string `json:"code"`
	} `json:"issues"`
}

func TestBucketBackupRestoreDrillBudgetAndFailedRestore(t *testing.T) {
	data, _, _, latest := seedBucketBackupRetention(t)
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	scratch := t.TempDir()
	receipt := filepath.Join(t.TempDir(), "drill.json")
	args := []string{"bucket", "backup", "restore-drill", "reports", "--scratch", scratch,
		"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--out", receipt, "--json"}
	checkFailure := func(wantStatus, wantIssue string, restored int, bytes int64, more ...string) restoreDrillTestReport {
		t.Helper()
		var report restoreDrillTestReport
		code, stdout, stderr := runCLI(t, append(slices.Clone(args), more...)...)
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 1 ||
			report.Status != wantStatus || len(report.Issues) != 1 || report.Issues[0].Code != wantIssue ||
			report.RestoredObjects != restored || report.RestoredBytes != bytes {
			t.Fatalf("unexpected drill failure: %d %s %s (%v)", code, stdout, stderr, err)
		}
		if _, err := os.Stat(receipt); !os.IsNotExist(err) {
			t.Fatalf("a failed drill created a successful receipt: %v", err)
		}
		if files, err := os.ReadDir(scratch); err != nil || len(files) != 0 {
			t.Fatalf("drill files remained after failure: %v (%v)", files, err)
		}
		return report
	}

	report := checkFailure("failed", "byte_budget_exceeded", 0, 0, "--max-bytes", "4")
	data.mu.Lock()
	reads := data.payloadReads
	data.entries[retentionTestPayloadKey(latest.ID, "docs/fresh")] = []byte("y")
	data.mu.Unlock()
	if reads != 0 || report.ExpectedBytes != 5 || report.ExpectedObjects != 2 || report.BackupID != latest.ID {
		t.Fatalf("budget check did not use the manifest before download: %d payload reads, %+v", reads, report)
	}

	checkFailure("failed", "restore_error", 1, 4, "--max-bytes", "5")
	checkFailure("incomplete", "interrupted", 0, 0, "--timeout", "1ns")
}
