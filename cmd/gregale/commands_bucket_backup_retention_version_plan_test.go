package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type retentionTestVersionedPlan struct {
	Version           int                             `json:"version"`
	ManifestKey       string                          `json:"manifest_key"`
	ManifestVersionID string                          `json:"manifest_version_id"`
	ManifestSHA256    string                          `json:"manifest_sha256"`
	ReclaimableBytes  int64                           `json:"reclaimable_bytes"`
	Payloads          []retentionTestVersionCandidate `json:"payloads"`
}

type retentionTestVersionCandidate struct {
	Key       string `json:"key"`
	VersionID string `json:"version_id"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

func TestBucketBackupVersionedCleanupPlanProtectsEveryOtherLiveRun(t *testing.T) {
	data, old, middle, latest := seedBucketBackupRetention(t)
	versions := make(map[string][]retentionTestVersion)
	const policy = retentionVersionTestPolicy

	// Move the shared reference from the retained run into another expired
	// run. A whole-policy preview could now count that payload as reclaimable.
	readManifest := func(receipt retentionTestReceipt) retentionTestPinnedManifest {
		t.Helper()
		var manifest retentionTestPinnedManifest
		if err := json.Unmarshal(data.entries[receipt.ManifestKey], &manifest); err != nil {
			t.Fatal(err)
		}
		return manifest
	}
	var policyData map[string]any
	if err := json.Unmarshal(data.entries[policy+"policy.json"], &policyData); err != nil {
		t.Fatal(err)
	}
	policyData["cleanup_guard"] = true
	data.entries[policy+"policy.json"] = marshalRetentionVersionTest(t, policyData)
	bumpGuard := func() {
		data.entries[policy+"guard.json"] = marshalRetentionVersionTest(t, map[string]string{"revision": uuid.NewString()})
	}
	bumpGuard()
	head, follower := readManifest(latest), readManifest(middle)
	follower.Objects = append(follower.Objects, head.Objects[0])
	head.Objects = head.Objects[1:]
	latest.ObjectCount, latest.Transfer = 1, nil
	middle.ObjectCount, middle.Transfer = 3, map[string]any{
		"recorded": true, "copied_objects": 2, "reused_objects": 1, "copied_bytes": 6, "reused_bytes": 4,
	}
	data.entries[middle.ManifestKey] = marshalRetentionVersionTest(t, follower)
	data.entries[latest.ManifestKey] = marshalRetentionVersionTest(t, head)
	for key := range data.entries {
		if strings.HasSuffix(key, "/snapshot.json") {
			delete(data.entries, key)
		}
	}
	pinRetentionTestManifest(t, data, versions, &old, "original-old-manifest")
	pinRetentionTestManifest(t, data, versions, &middle, "original-middle-manifest")
	pinRetentionTestManifest(t, data, versions, &latest, "original-latest-manifest")
	data.entries[policy+"latest.json"] = marshalRetentionVersionTest(t, latest)
	shared, expired := retentionTestPayloadKey(old.ID, "docs/shared"), retentionTestPayloadKey(old.ID, "docs/old-only")
	sharedID, expiredID := versions[shared][0].ID, versions[expired][0].ID
	putRetentionTestVersion(data, versions, shared, "foreign-sibling", []byte("over"), false)
	putRetentionTestVersion(data, versions, expired, "expired-delete-marker", nil, true)
	target := serveVersionedRetentionTest(t, data, versions)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	directory := t.TempDir()
	planPath := func(name string) string { return filepath.Join(directory, name+".json") }
	planArgs := func(receipt retentionTestReceipt, path string) []string {
		return append([]string{"bucket", "backup", "retention-plan", "reports", "--versioned", "--keep-last", "1",
			"--backup-id", receipt.ID, "--out", path}, options...)
	}
	plan := func(receipt retentionTestReceipt, path string) (retentionTestVersionedPlan, string) {
		t.Helper()
		code, stdout, stderr := runCLI(t, planArgs(receipt, path)...)
		var summary struct {
			Path             string `json:"path"`
			SHA256           string `json:"plan_sha256"`
			Count            int    `json:"payload_count"`
			ReclaimableBytes int64  `json:"reclaimable_bytes"`
		}
		if err := json.Unmarshal([]byte(stdout), &summary); code != 0 || err != nil {
			t.Fatalf("could not plan versioned cleanup: %d %s %s (%v)", code, stdout, stderr, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files, err := os.Stat(path)
		if err != nil || runtime.GOOS != "windows" && files.Mode().Perm()&0077 != 0 {
			t.Fatalf("expected a private plan file: %v (%v)", files, err)
		}
		digest := sha256.Sum256(raw)
		var saved retentionTestVersionedPlan
		if err := json.Unmarshal(raw, &saved); err != nil || summary.Path != path ||
			summary.SHA256 != hex.EncodeToString(digest[:]) || summary.Count != len(saved.Payloads) ||
			summary.ReclaimableBytes != saved.ReclaimableBytes || saved.Version != 2 ||
			saved.ManifestKey != receipt.ManifestKey || saved.ManifestVersionID != receipt.ManifestVersionID ||
			saved.ManifestSHA256 != receipt.ManifestSHA256 {
			t.Fatalf("plan or checksum does not match the reviewed manifest: %s (%v)", raw, err)
		}
		return saved, summary.SHA256
	}

	preview := append([]string{"bucket", "backup", "retention-preview", "reports", "--versioned", "--keep-last", "1"}, options...)
	code, stdout, stderr := runCLI(t, preview...)
	var report retentionTestReport
	if err := json.Unmarshal([]byte(stdout), &report); code != 0 || err != nil || report.Reclaimable.Bytes != 15 {
		t.Fatalf("whole-policy preview should include the still-shared version: %d %s %s (%v)", code, stdout, stderr, err)
	}

	oldPlanPath := planPath("old")
	oldPlan, _ := plan(old, oldPlanPath)
	expiredSHA := sha256.Sum256([]byte("stale"))
	if oldPlan.ReclaimableBytes != 5 || len(oldPlan.Payloads) != 1 ||
		oldPlan.Payloads[0].Key != expired || oldPlan.Payloads[0].VersionID != expiredID ||
		oldPlan.Payloads[0].SHA256 != hex.EncodeToString(expiredSHA[:]) {
		t.Fatalf("first plan would reclaim more than its exclusively owned version: %+v", oldPlan)
	}
	if code, _, stderr := runCLI(t, "bucket", "backup", "retention-apply", oldPlanPath, "--confirm", "--plan-sha256", strings.Repeat("0", 64)); code == 0 || !strings.Contains(stderr, "does not match the reviewed SHA-256") {
		t.Fatalf("versioned apply accepted an unreviewed digest: %d %s", code, stderr)
	}

	// Simulate an archive write. The original manifest is still live until
	// its pinned version disappears, so its payloads cannot enter this plan.
	archive := func(receipt retentionTestReceipt) {
		key := policy + "runs/" + receipt.RunID + "/retired-manifest.json"
		const archiveVersion = "+/archived=manifest"
		putRetentionTestVersion(data, versions, key, archiveVersion, versions[receipt.ManifestKey][0].body, false)
		putRetentionTestVersion(data, versions, key, "hidden-archive", nil, true)
		data.entries[policy+"runs/"+receipt.RunID+"/version-retirement.json"] = marshalRetentionVersionTest(t, map[string]string{
			"manifest_version_id": receipt.ManifestVersionID, "archive_version_id": archiveVersion,
		})
		bumpGuard()
	}
	archive(old)
	before, _ := plan(middle, planPath("middle-before-retirement"))
	if before.ReclaimableBytes != 6 || len(before.Payloads) != 2 {
		t.Fatalf("a staged archive made a live owner's payload eligible: %+v", before)
	}

	removeVersion := func(key, id string) {
		versions[key] = slices.DeleteFunc(versions[key], func(version retentionTestVersion) bool { return version.ID == id })
		if len(versions[key]) == 0 {
			delete(versions, key)
		} else {
			versions[key][0].Latest = true
		}
		if len(versions[key]) == 0 || versions[key][0].marker {
			delete(data.entries, key)
		} else {
			data.entries[key] = versions[key][0].body
		}
	}
	expire := func(plan retentionTestVersionedPlan) {
		removeVersion(plan.ManifestKey, plan.ManifestVersionID)
		for _, payload := range plan.Payloads {
			removeVersion(payload.Key, payload.VersionID)
		}
		bumpGuard()
	}
	expire(oldPlan)
	restore := func(receipt retentionTestReceipt, want map[string]string) {
		t.Helper()
		dir := t.TempDir()
		args := append([]string{"bucket", "backup", "restore", receipt.ID, dir, "--manifest-sha256", receipt.ManifestSHA256,
			"--manifest-version-id", receipt.ManifestVersionID}, options...)
		if code, _, stderr := runCLI(t, args...); code != 0 {
			t.Fatalf("could not restore backup %s after simulated expiration: %d %s", receipt.ID, code, stderr)
		}
		for key, content := range want {
			got, err := os.ReadFile(filepath.Join(dir, key))
			if err != nil || string(got) != content {
				t.Fatalf("restored payload %s = %q (%v), want %q", key, got, err, content)
			}
		}
	}
	restore(middle, map[string]string{"shared": "kept", "pending-a": "data", "pending-b": "ok"})

	archiveKey := policy + "runs/" + old.RunID + "/retired-manifest.json"
	history := versions[archiveKey]
	versions[archiveKey] = history[:1]
	if code, _, stderr := runVersionedRetentionCLI(t, planArgs(middle, planPath("middle-with-missing-archive"))...); code == 0 ||
		!strings.Contains(stderr, "backup inventory is incomplete") {
		t.Fatalf("plan accepted missing archived ownership evidence: %d %s", code, stderr)
	}
	versions[archiveKey] = history

	frozenRunID := uuid.NewString()
	frozen := policy + "runs/" + frozenRunID + "/snapshot.json"
	policyData["cleanup_guard"] = false
	data.entries[frozen] = marshalRetentionVersionTest(t, map[string]any{
		"policy": policyData, "captured_at": latest.CapturedAt, "objects": []any{}, "incremental": true, "versioned": true,
		"base": map[string]string{"backup_id": middle.ID, "manifest_sha256": middle.ManifestSHA256,
			"manifest_version_id": middle.ManifestVersionID},
	})
	bumpGuard()
	frozenPath := planPath("middle-while-frozen")
	if code, _, stderr := runVersionedRetentionCLI(t, planArgs(middle, frozenPath)...); code == 0 ||
		!strings.Contains(stderr, "frozen base of a resumable run") {
		t.Fatalf("cleanup plan retired a frozen incremental base: %d %s", code, stderr)
	}
	if _, err := os.Stat(frozenPath); !os.IsNotExist(err) {
		t.Fatalf("a rejected plan created a file: %v", err)
	}
	data.mu.Lock()
	data.allowCleanup = true
	data.mu.Unlock()
	abandon := append([]string{"bucket", "backup", "abandon", "reports", "--run-id", frozenRunID, "--confirm"}, options...)
	if code, _, stderr := runCLI(t, abandon...); code != 0 {
		t.Fatalf("could not abandon the frozen incremental run: %d %s", code, stderr)
	}

	middlePlan, _ := plan(middle, planPath("middle-after-retirement"))
	if middlePlan.ReclaimableBytes != 10 || len(middlePlan.Payloads) != 3 ||
		!slices.ContainsFunc(middlePlan.Payloads, func(candidate retentionTestVersionCandidate) bool {
			return candidate.Key == shared && candidate.VersionID == sharedID
		}) {
		t.Fatalf("last reference did not free the shared version from the archived owner: %+v", middlePlan)
	}
	archive(middle)
	expire(middlePlan)
	if siblings := versions[shared]; len(siblings) != 1 || siblings[0].ID != "foreign-sibling" || string(siblings[0].body) != "over" {
		t.Fatalf("simulated expiration discarded an unrelated version: %+v", siblings)
	}
	restore(latest, map[string]string{"fresh": "x"})
}
