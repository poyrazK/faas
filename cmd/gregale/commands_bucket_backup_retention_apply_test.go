package main_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
)

func TestBucketBackupRetentionApplyProtectsOtherLiveExpiredRun(t *testing.T) {
	for name, interrupted := range map[string]bool{"live": false, "archived before manifest deletion": true} {
		t.Run(name, func(t *testing.T) {
			data, old, middle, _ := seedBucketBackupRetentionWithExpiredReference(t, true)
			if interrupted {
				archive := "gregale-backups/policies/reports/runs/" + middle.RunID + "/retired-manifest.json"
				data.entries[archive] = slices.Clone(data.entries[middle.ManifestKey])
			}
			data.allowCleanup = true
			target := serveBucketBackupRetention(t, data, false)
			configureBucketBackupRetentionTest(t, target)
			options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
			planPath, digest := saveRetentionCleanupFixture(t, old.ID, options)
			if code, _, stderr := runCLI(t, "bucket", "backup", "retention-apply", planPath,
				"--confirm", "--plan-sha256", digest, "--confirm-legacy-writers-stopped"); code != 0 {
				t.Fatalf("apply cleanup plan: %d %s", code, stderr)
			}
			if retentionFixtureContains(data, old.ManifestKey) || retentionFixtureContains(data, retentionTestPayloadKey(old.ID, "docs/old-only")) {
				t.Fatal("cleanup did not retire the selected backup and its unshared payload")
			}
			restore := t.TempDir()
			args := append([]string{"bucket", "backup", "restore", middle.ID, restore, "--manifest-sha256", middle.ManifestSHA256}, options...)
			if code, _, stderr := runCLI(t, args...); code != 0 {
				t.Fatalf("restore the other live backup: %d %s", code, stderr)
			}
			if got, err := os.ReadFile(filepath.Join(restore, "shared")); err != nil || string(got) != "kept" {
				t.Fatalf("restored shared payload = %q, %v", got, err)
			}
		})
	}
}

func TestBucketBackupRetentionApplyPreservesOwnershipAcrossRetries(t *testing.T) {
	data, old, _, latest := seedBucketBackupRetention(t)
	data.allowCleanup = true
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	planPath, digest := saveRetentionCleanupFixture(t, old.ID, options)
	apply := []string{"bucket", "backup", "retention-apply", planPath, "--confirm", "--plan-sha256", digest}
	if code, _, stderr := runCLI(t, apply...); code == 0 || !strings.Contains(stderr, "drain older backup writers") {
		t.Fatalf("legacy writer migration did not require a drain: %d %s", code, stderr)
	}

	base := "gregale-backups/policies/reports/"
	owner := uuid.NewString()
	busy, err := json.Marshal(map[string]string{"revision": owner, "owner": owner, "action": "backup"})
	if err != nil {
		t.Fatal(err)
	}
	data.mu.Lock()
	data.entries[base+"guard.json"] = busy
	data.mu.Unlock()
	apply = append(apply, "--confirm-legacy-writers-stopped")
	if code, _, stderr := runCLI(t, apply...); code == 0 || !strings.Contains(stderr, owner) {
		t.Fatalf("cleanup did not stop for an active writer: %d %s", code, stderr)
	}
	unlock := append([]string{"bucket", "backup", "retention-unlock", "reports", "--confirm-stopped"}, options...)
	if code, _, _ := runCLI(t, append(slices.Clone(unlock), "--owner", uuid.NewString())...); code == 0 {
		t.Fatal("guard recovery accepted a different owner")
	}
	if code, _, stderr := runCLI(t, append(unlock, "--owner", owner)...); code != 0 {
		t.Fatalf("could not recover confirmed stopped writer guard: %d %s", code, stderr)
	}

	reclaim := retentionTestPayloadKey(old.ID, "docs/old-only")
	shared := retentionTestPayloadKey(old.ID, "docs/shared")
	archive := base + "runs/" + old.RunID + "/retired-manifest.json"
	data.mu.Lock()
	data.failDelete = reclaim
	data.mu.Unlock()
	if code, _, stderr := runCLI(t, apply...); code == 0 || !strings.Contains(stderr, "could not confirm deletion") {
		t.Fatalf("cleanup did not surface the partial deletion: %d %s", code, stderr)
	}
	data.mu.Lock()
	_, manifestPresent := data.entries[old.ManifestKey]
	_, archivePresent := data.entries[archive]
	_, reclaimPresent := data.entries[reclaim]
	data.failDelete = ""
	data.mu.Unlock()
	if manifestPresent || !archivePresent || !reclaimPresent {
		t.Fatal("cleanup failed to preserve ownership before an interrupted deletion")
	}

	for range 2 {
		if code, _, stderr := runCLI(t, apply...); code != 0 {
			t.Fatalf("cleanup retry did not reconcile its journal: %d %s", code, stderr)
		}
	}
	if !retentionFixtureContains(data, shared) || retentionFixtureContains(data, reclaim) {
		t.Fatal("cleanup removed a shared payload or failed to reclaim the reviewed payload")
	}
	restore := t.TempDir()
	args := append([]string{"bucket", "backup", "restore", latest.ID, restore, "--manifest-sha256", latest.ManifestSHA256}, options...)
	if code, _, stderr := runCLI(t, args...); code != 0 {
		t.Fatalf("could not restore a newer backup after retiring its payload owner: %d %s", code, stderr)
	}
	got, err := os.ReadFile(filepath.Join(restore, "shared"))
	if err != nil || string(got) != "kept" {
		t.Fatalf("shared payload restore = %q (%v)", got, err)
	}

	verify := append([]string{"bucket", "backup", "verify", "reports", "--json"}, options...)
	if code, stdout, stderr := runCLI(t, verify...); code != 0 {
		t.Fatalf("could not verify a newer backup after retiring its payload owner: %d %s %s (%v)", code, stdout, stderr, latest.ID)
	}

	scratch := t.TempDir()
	sibling := filepath.Join(scratch, "existing.txt")
	if err := os.WriteFile(sibling, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(t.TempDir(), "drill.json")
	drill := append([]string{"bucket", "backup", "restore-drill", "reports", "--max-bytes", "5",
		"--scratch", scratch, "--out", receipt, "--json"}, options...)
	code, stdout, stderr := runCLI(t, drill...)
	var drilled restoreDrillTestReport
	if err := json.Unmarshal([]byte(stdout), &drilled); err != nil || code != 0 || drilled.Status != "passed" ||
		drilled.BackupID != latest.ID || drilled.ManifestSHA256 != latest.ManifestSHA256 ||
		!drilled.CapturedAt.Equal(latest.CapturedAt) || drilled.SnapshotAgeSeconds < 3600 ||
		drilled.CompletedAt.Before(drilled.StartedAt) || drilled.RestoredObjects != 2 || drilled.RestoredBytes != 5 ||
		len(drilled.Issues) != 0 {
		t.Fatalf("restore drill after retiring the payload owner: %d %s %s (%v)", code, stdout, stderr, err)
	}
	payload, err := os.ReadFile(receipt)
	var saved restoreDrillTestReport
	if err != nil || json.Unmarshal(payload, &saved) != nil || saved.BackupID != latest.ID ||
		saved.Status != "passed" || saved.RestoredBytes != drilled.RestoredBytes {
		t.Fatalf("unexpected restore drill receipt: %s (%v)", payload, err)
	}
	files, err := os.ReadDir(scratch)
	if err != nil || len(files) != 1 || files[0].Name() != "existing.txt" {
		t.Fatalf("drill failed to clean its workspace safely: %v (%v)", files, err)
	}
	if got, err := os.ReadFile(sibling); err != nil || string(got) != "keep" {
		t.Fatalf("drill modified a neighboring file: %q (%v)", got, err)
	}

	preview := append([]string{"bucket", "backup", "retention-preview", "reports", "--keep-last", "1", "--json"}, options...)
	code, stdout, stderr = runCLI(t, preview...)
	var report retentionTestReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 0 || !report.Complete ||
		report.Protected.Bytes != 10 || report.Reclaimable.Bytes != 0 {
		t.Fatalf("second preview lost archived ownership evidence: %d %s %s (%v)", code, stdout, stderr, err)
	}
}

func TestBucketBackupRetentionApplyRejectsUnqualifiedDestination(t *testing.T) {
	data, old, _, _ := seedBucketBackupRetention(t)
	data.allowCleanup = true
	data.ignoreDeleteConditions = true
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	planPath, digest := saveRetentionCleanupFixture(t, old.ID, options)
	code, _, stderr := runCLI(t, "bucket", "backup", "retention-apply", planPath,
		"--confirm", "--plan-sha256", digest, "--confirm-legacy-writers-stopped")
	if code == 0 || !strings.Contains(stderr, "destination conditional requests are unverified") {
		t.Fatalf("destination that ignores a delete condition passed the probe: %d %s", code, stderr)
	}
	if !retentionFixtureContains(data, old.ManifestKey) ||
		!retentionFixtureContains(data, retentionTestPayloadKey(old.ID, "docs/old-only")) {
		t.Fatal("an unsupported provider received a real backup deletion")
	}
}

func saveRetentionCleanupFixture(t *testing.T, id string, destination []string) (string, string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "retention.json")
	args := append([]string{"bucket", "backup", "retention-plan", "reports", "--backup-id", id,
		"--keep-last", "1", "--out", out, "--json"}, destination...)
	code, stdout, stderr := runCLI(t, args...)
	var plan struct {
		Digest string `json:"plan_sha256"`
		Count  int    `json:"payload_count"`
	}
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil || code != 0 ||
		plan.Count != 1 || len(plan.Digest) != 64 {
		t.Fatalf("unexpected cleanup plan: %d %s %s (%v)", code, stdout, stderr, err)
	}
	return out, plan.Digest
}

func retentionFixtureContains(data *retentionTestObjects, key string) bool {
	data.mu.Lock()
	defer data.mu.Unlock()
	_, present := data.entries[key]
	return present
}

func TestBucketBackupRetentionBatchesUnversionedPayloadRequests(t *testing.T) {
	data, _, middle, _ := seedBucketBackupRetention(t)
	for key := range data.entries {
		if strings.HasSuffix(key, "/snapshot.json") {
			delete(data.entries, key)
		}
	}
	data.allowCleanup = true

	// Each stage has to dispatch both independent payload requests before
	// either reply is available.
	requestPair := func() func(context.Context) {
		var requests atomic.Int32
		ready := make(chan struct{})
		return func(ctx context.Context) {
			if requests.Add(1) == 2 {
				close(ready)
			}
			select {
			case <-ready:
			case <-ctx.Done():
			}
		}
	}
	planHeads, applyHeads, applyDeletes := requestPair(), requestPair(), requestPair()
	var applying atomic.Bool
	data.beforeRequest = func(r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/backups/gregale-backups/"+middle.ID+"/objects/") {
			return
		}
		switch r.Method {
		case http.MethodHead:
			if applying.Load() {
				applyHeads(r.Context())
			} else {
				planHeads(r.Context())
			}
		case http.MethodDelete:
			applyDeletes(r.Context())
		}
	}

	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	path := filepath.Join(t.TempDir(), "cleanup.json")
	code, stdout, stderr := runCLI(t, "bucket", "backup", "retention-plan", "reports",
		"--backup-id", middle.ID, "--keep-last", "1", "--out", path, "--json", "--timeout", "10s",
		"--endpoint", target.URL, "--region", "test", "--destination", "backups")
	var plan struct {
		SHA256 string `json:"plan_sha256"`
		Count  int    `json:"payload_count"`
	}
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil || code != 0 || plan.Count != 2 {
		t.Fatalf("plan cleanup for two payloads: %d %s %s (%v)", code, stdout, stderr, err)
	}
	applying.Store(true)
	payloadKeys := []string{retentionTestPayloadKey(middle.ID, "docs/pending-a"), retentionTestPayloadKey(middle.ID, "docs/pending-b")}
	slices.Sort(payloadKeys)
	data.mu.Lock()
	data.failDelete = payloadKeys[0]
	outcomeDigest := sha256.Sum256([]byte(payloadKeys[1]))
	data.failOutcomePut = "gregale-backups/policies/reports/cleanup/" + plan.SHA256 +
		"/outcomes/" + hex.EncodeToString(outcomeDigest[:]) + ".json"
	data.mu.Unlock()
	apply := []string{"bucket", "backup", "retention-apply", path, "--timeout", "10s", "--json",
		"--confirm", "--plan-sha256", plan.SHA256, "--confirm-legacy-writers-stopped"}
	code, stdout, stderr = runBackupRetentionCLI(t, apply...)
	var partial struct {
		Outcomes []struct {
			Key   string `json:"key"`
			State string `json:"state"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal([]byte(stdout), &partial); err != nil || code == 0 ||
		!strings.Contains(stderr, "could not confirm deletion") ||
		!strings.Contains(stderr, "could not confirm the deletion outcome journal") || len(partial.Outcomes) != 2 ||
		partial.Outcomes[0].Key != middle.ManifestKey ||
		partial.Outcomes[1].Key != payloadKeys[1] || partial.Outcomes[1].State != "deleted" {
		t.Fatalf("cleanup did not report the manifest and successful sibling from the failed batch: %d %s %s (%v)", code, stdout, stderr, err)
	}
	data.mu.Lock()
	data.failDelete = ""
	data.mu.Unlock()
	for range 2 {
		code, _, stderr := runCLI(t, apply...)
		if code != 0 {
			t.Fatalf("apply cleanup plan or reconcile its outcomes: %d %s", code, stderr)
		}
	}
	for _, key := range []string{"docs/pending-a", "docs/pending-b"} {
		if retentionFixtureContains(data, retentionTestPayloadKey(middle.ID, key)) {
			t.Errorf("reviewed payload %s survived cleanup", key)
		}
	}
}

func TestBucketBackupRetentionRemovesProbeAfterFailedHead(t *testing.T) {
	data, old, _, _ := seedBucketBackupRetention(t)
	data.allowCleanup, data.failProbeHeadOnce = true, true
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	path, digest := saveRetentionCleanupFixture(t, old.ID, options)
	apply := []string{"bucket", "backup", "retention-apply", path, "--confirm", "--plan-sha256", digest, "--confirm-legacy-writers-stopped"}
	if code, _, stderr := runCLI(t, apply...); code == 0 || !strings.Contains(stderr, "destination conditional requests are unverified") {
		t.Fatalf("cleanup did not surface the failed probe HEAD: %d %s", code, stderr)
	}
	if !retentionFixtureContains(data, old.ManifestKey) {
		t.Fatal("a failed qualification retired the backup")
	}
	data.mu.Lock()
	for key := range data.entries {
		if strings.Contains(key, "/cleanup/probes/") {
			t.Errorf("unversioned qualification left a probe behind: %s", key)
		}
	}
	data.mu.Unlock()
	if code, _, stderr := runCLI(t, apply...); code != 0 {
		t.Fatalf("cleanup could not retry after the failed probe: %d %s", code, stderr)
	}
}
