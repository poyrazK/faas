package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type retentionScanTestReport struct {
	retentionTestReport
	Runs     []struct{} `json:"runs"`
	Progress *struct {
		ObservedRuns int `json:"observed_runs"`
		TotalRuns    int `json:"total_runs"`
	} `json:"progress"`
}

func TestBucketBackupRetentionResumesLargeScanAndRechecksBeforeCleanup(t *testing.T) {
	data, old, _, latest := seedBucketBackupRetention(t)
	const additionalRuns = 300
	const totalRuns = additionalRuns + 4
	seedLargeBucketBackupRetention(t, data, additionalRuns)
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)

	state := filepath.Join(t.TempDir(), "retention-state")
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	scan := append([]string{"--state", state, "--keep-last", "1"}, options...)
	preview := append([]string{"bucket", "backup", "retention-preview", "reports"}, scan...)
	checkPartial := func(batch string, observed, remoteReads int) {
		t.Helper()
		var report retentionScanTestReport
		code, stdout, stderr := runCLI(t, append(slices.Clone(preview), "--batch-runs", batch)...)
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 1 || report.Complete ||
			report.Progress == nil || report.Progress.ObservedRuns != observed || report.Progress.TotalRuns != totalRuns ||
			report.Reclaimable.Bytes != 0 || len(report.Payloads) != 0 {
			t.Fatalf("unexpected partial scan: %d %s %s (%v)", code, stdout, stderr, err)
		}
		data.mu.Lock()
		defer data.mu.Unlock()
		if data.runReceiptReads != remoteReads {
			t.Fatalf("read %d run receipts instead of %d", data.runReceiptReads, remoteReads)
		}
	}
	checkPartial("5", 5, 5)

	// A backup writer entering and leaving the guard invalidates prior observations.
	data.mu.Lock()
	setRetentionScanTestGuard(t, data)
	data.mu.Unlock()
	checkPartial("7", 7, 12)
	checkPartial("120", 127, 132)

	path := filepath.Join(t.TempDir(), "cleanup.json")
	args := append([]string{"bucket", "backup", "retention-plan", "reports", "--backup-id", old.ID, "--out", path}, scan...)
	code, stdout, stderr := runCLI(t, args...)
	var saved struct {
		SHA256 string `json:"plan_sha256"`
		Count  int    `json:"payload_count"`
	}
	if err := json.Unmarshal([]byte(stdout), &saved); err != nil || code != 0 || len(saved.SHA256) != 64 || saved.Count != 1 {
		t.Fatalf("could not plan cleanup after resuming %d runs: %d %s %s (%v)", totalRuns, code, stdout, stderr, err)
	}
	data.mu.Lock()
	if got := data.runReceiptReads; got != totalRuns+5 {
		data.mu.Unlock()
		t.Fatalf("resumed plan read %d run receipts instead of %d", got, totalRuns+5)
	}
	data.allowCleanup = true
	unreviewed := retentionTestPayloadKey(old.ID, "docs/unreviewed")
	data.entries[unreviewed] = []byte("changed")
	data.mu.Unlock()

	apply := []string{"bucket", "backup", "retention-apply", path, "--confirm", "--plan-sha256", saved.SHA256, "--state", state}
	if code, _, stderr := runCLI(t, apply...); code != 1 || !strings.Contains(stderr, "inventory is incomplete") {
		t.Fatalf("apply did not detect a changed payload inventory: %d %s", code, stderr)
	}
	if !retentionFixtureContains(data, old.ManifestKey) ||
		!retentionFixtureContains(data, retentionTestPayloadKey(old.ID, "docs/old-only")) {
		t.Fatal("apply deleted an object when its fresh inventory differed")
	}
	data.mu.Lock()
	delete(data.entries, unreviewed)
	data.mu.Unlock()
	if code, stdout, stderr := runCLI(t, apply...); code != 0 {
		t.Fatalf("could not apply reviewed cleanup: %d %s %s", code, stdout, stderr)
	}
	if retentionFixtureContains(data, old.ManifestKey) || retentionFixtureContains(data, retentionTestPayloadKey(old.ID, "docs/old-only")) ||
		!retentionFixtureContains(data, retentionTestPayloadKey(old.ID, "docs/shared")) {
		t.Fatal("large inventory cleanup retired the wrong objects")
	}
	directory := t.TempDir()
	restore := append([]string{"bucket", "backup", "restore", latest.ID, directory, "--manifest-sha256", latest.ManifestSHA256}, options...)
	if code, stdout, stderr := runCLI(t, restore...); code != 0 {
		t.Fatalf("could not restore the newer backup after retirement: %d %s %s", code, stdout, stderr)
	}
	if contents, err := os.ReadFile(filepath.Join(directory, "shared")); err != nil || string(contents) != "kept" {
		t.Fatalf("restored shared payload = %q (%v)", contents, err)
	}
}

func seedLargeBucketBackupRetention(t *testing.T, data *retentionTestObjects, additionalRuns int) {
	t.Helper()
	const base = "gregale-backups/policies/reports/"
	var policy map[string]any
	if err := json.Unmarshal(data.entries[base+"policy.json"], &policy); err != nil {
		t.Fatal(err)
	}
	policy["cleanup_guard"] = true
	put := func(key string, value any) []byte {
		t.Helper()
		p, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		data.entries[key] = p
		return p
	}
	put(base+"policy.json", policy)
	setRetentionScanTestGuard(t, data)
	data.runsPerPage = 75
	captured := time.Now().UTC().Add(-7 * 24 * time.Hour)
	for range additionalRuns {
		run := uuid.NewString()
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(base+"runs/"+run)).String()
		key := "gregale-backups/" + id + "/manifest.json"
		manifest := put(key, map[string]any{
			"version": 1, "backup_id": id, "source_app": policy["source_app"],
			"source_bucket_id": policy["source_bucket_id"], "source_prefix": "docs/",
			"plan_sha256": strings.Repeat("0", 64), "objects": []any{},
		})
		digest := sha256.Sum256(manifest)
		put(base+"runs/"+run+"/verified.json", retentionTestReceipt{
			ID: id, RunID: run, ManifestKey: key, ManifestSHA256: hex.EncodeToString(digest[:]),
			CapturedAt: captured, VerifiedAt: captured.Add(time.Second),
		})
	}
}

func setRetentionScanTestGuard(t *testing.T, data *retentionTestObjects) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"revision": uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	data.entries["gregale-backups/policies/reports/guard.json"] = raw
}
