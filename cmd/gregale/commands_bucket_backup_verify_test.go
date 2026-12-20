package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type backupVerificationTestReport struct {
	Status          string `json:"status"`
	BackupID        string `json:"backup_id"`
	ManifestSHA256  string `json:"manifest_sha256"`
	ObjectsExpected int    `json:"objects_expected"`
	ObjectsChecked  int    `json:"objects_checked"`
	ObjectsVerified int    `json:"objects_verified"`
	BytesVerified   int64  `json:"bytes_verified"`
	Issues          []struct {
		Key  string `json:"key"`
		Code string `json:"code"`
	} `json:"issues"`
}

func TestBucketBackupVerifyReadsSharedPayloadAndSavesScopedReceipt(t *testing.T) {
	data, _, middle, latest := seedBucketBackupRetention(t)
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	options := []string{"--endpoint", target.URL + "/", "--region", "test", "--destination", "backups", "--json"}
	path := filepath.Join(t.TempDir(), "verification.json")
	args := append([]string{"bucket", "backup", "verify", "reports", "--out", path}, options...)
	code, stdout, stderr := runCLI(t, args...)
	var report backupVerificationTestReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 0 ||
		report.Status != "passed" || report.BackupID != latest.ID || report.ManifestSHA256 != latest.ManifestSHA256 ||
		report.ObjectsChecked != 2 || report.ObjectsVerified != 2 || report.BytesVerified != 5 || len(report.Issues) != 0 {
		t.Fatalf("unexpected verification report: %d %s %s (%v)", code, stdout, stderr, err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("verification receipt should be private: %v (%v)", st, err)
	}
	if code, _, _ := runCLI(t, args...); code == 0 {
		t.Fatal("a second verification overwrote the saved receipt")
	}

	statusArgs := append([]string{"bucket", "backup", "status", "reports", "--max-age", "72h",
		"--verification-receipt", path}, options...)
	statusArgs[slices.Index(statusArgs, "--endpoint")+1] = target.URL
	assertVerificationMatchesLatest := func(want bool) {
		t.Helper()
		code, stdout, stderr := runCLI(t, statusArgs...)
		var status struct {
			Status           string `json:"status"`
			LastVerification *struct {
				BackupID      string `json:"backup_id"`
				MatchesLatest bool   `json:"matches_latest"`
			} `json:"last_verification"`
		}
		if err := json.Unmarshal([]byte(stdout), &status); err != nil || code != 0 ||
			status.Status != "fresh" || status.LastVerification == nil || status.LastVerification.BackupID != latest.ID ||
			status.LastVerification.MatchesLatest != want {
			t.Fatalf("unexpected freshness and verification status: %d %s %s (%v)", code, stdout, stderr, err)
		}
	}
	assertVerificationMatchesLatest(true)

	data.mu.Lock()
	base := "gregale-backups/policies/reports/"
	data.entries[base+"latest.json"] = data.entries[base+"runs/"+middle.RunID+"/verified.json"]
	data.mu.Unlock()
	assertVerificationMatchesLatest(false)

	wrongScope := slices.Clone(statusArgs)
	wrongScope[slices.Index(wrongScope, "--region")+1] = "another-region"
	if code, _, _ := runCLI(t, wrongScope...); code == 0 {
		t.Fatal("backup status accepted a receipt from a different destination scope")
	}
}

func TestBucketBackupVerifyReportsMissingAndCorruptPayloads(t *testing.T) {
	data, old, _, latest := seedBucketBackupRetention(t)
	delete(data.entries, retentionTestPayloadKey(old.ID, "docs/shared"))
	data.entries[retentionTestPayloadKey(latest.ID, "docs/fresh")] = []byte("y")
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	path := filepath.Join(t.TempDir(), "verification.json")
	args := append([]string{"bucket", "backup", "verify", "reports", "--out", path}, options...)
	code, stdout, stderr := runCLI(t, args...)
	var report backupVerificationTestReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code == 0 ||
		report.Status != "failed" || report.BackupID != latest.ID ||
		report.ObjectsChecked != 2 || report.ObjectsVerified != 0 || len(report.Issues) != 2 ||
		report.Issues[0].Key != "docs/shared" || report.Issues[0].Code != "missing_payload" ||
		report.Issues[1].Key != "docs/fresh" || report.Issues[1].Code != "payload_mismatch" {
		t.Fatalf("verification did not identify both damaged payloads: %d %s %s (%v)", code, stdout, stderr, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed verification published a receipt (%v)", err)
	}

	code, stdout, stderr = runCLI(t, append(args, "--timeout", "1ns")...)
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code == 0 || report.Status != "incomplete" {
		t.Fatalf("expired verification did not report an incomplete scan: %d %s %s (%v)", code, stdout, stderr, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("incomplete verification published a receipt (%v)", err)
	}
}
