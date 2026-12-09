package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestBucketSyncApplyReviewPreservesDisplacedFileAndReportsDrift(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	state := t.TempDir()
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	t.Setenv("XDG_STATE_HOME", state)
	bundle := t.TempDir()
	restore, candidates, backup := filepath.Join(bundle, "restore"), filepath.Join(bundle, "candidates"), filepath.Join(bundle, "backup")
	originals := map[string]string{
		"candidate-drift": "old candidate drift", "local-drift": "old local drift",
		"nested/ready": "keep the original bytes\x00\n", "occupied": "keep this local file", "linked": "keep both hard links",
	}
	const replacement = "verified backup revision"
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, originals, replacement)
	writeBucketSyncTestReviewFile(t, restore, "local-drift", "edited after review")
	writeBucketSyncTestReviewFile(t, candidates, "candidate-drift", "candidate edited after review")
	writeBucketSyncTestReviewFile(t, backup, "occupied", "prior backup")
	if err := os.Link(filepath.Join(restore, "linked"), filepath.Join(bundle, "other-link")); err != nil {
		t.Fatal(err)
	}
	args := []string{"bucket", "sync", "apply-review", planPath, "--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--json"}
	if code := run(args); code != 1 {
		t.Fatalf("unconfirmed apply exited %d", code)
	}
	checkBucketSyncTestReviewFile(t, restore, "nested/ready", originals["nested/ready"])
	args = append(args, "--confirm")
	for _, invocation := range [][]string{args, append(slices.Clone(args), "--resume")} {
		stdout.Reset()
		stderr.Reset()
		if code := run(invocation); code != 1 {
			t.Fatalf("expected conflicts, got exit %d. stdout %s, stderr %s", code, stdout, stderr)
		}
		var report bucketSyncApplyReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Entries) != len(originals) {
			t.Fatalf("invalid apply report %s (%v)", stdout, err)
		}
		for _, entry := range report.Entries {
			want := "conflict"
			if entry.Path == "nested/ready" {
				want = "completed"
			}
			if entry.Status != want {
				t.Fatalf("unexpected apply result %+v", entry)
			}
			if entry.Path == "linked" && !strings.Contains(entry.Detail, "hard links") {
				t.Fatalf("expected a hard-link conflict, got %+v", entry)
			}
		}
		checkBucketSyncTestReviewFile(t, restore, "nested/ready", replacement)
		checkBucketSyncTestReviewFile(t, backup, "nested/ready", originals["nested/ready"])
		checkBucketSyncTestReviewFile(t, candidates, "nested/ready", replacement)
		checkBucketSyncTestReviewFile(t, restore, "local-drift", "edited after review")
		checkBucketSyncTestReviewFile(t, restore, "candidate-drift", originals["candidate-drift"])
		checkBucketSyncTestReviewFile(t, restore, "occupied", originals["occupied"])
		checkBucketSyncTestReviewFile(t, backup, "occupied", "prior backup")
		checkBucketSyncTestReviewFile(t, restore, "linked", originals["linked"])
		checkBucketSyncTestReviewFile(t, bundle, "other-link", originals["linked"])
		for _, name := range []string{"local-drift", "candidate-drift", "linked"} {
			if _, err := os.Lstat(filepath.Join(backup, name)); !os.IsNotExist(err) {
				t.Fatalf("unexpected backup for %s (%v)", name, err)
			}
		}
	}
}

func writeBucketSyncTestRecoveryReview(t *testing.T, stdout, stderr *bytes.Buffer, bundle string, originals map[string]string, replacement string) (string, string, string) {
	t.Helper()
	restore, candidates := filepath.Join(bundle, "restore"), filepath.Join(bundle, "candidates")
	expected := bucketSyncTestReviewApplyFingerprint(replacement)
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Direction: "pull", Directory: restore}
	receipt := bucketSyncRestoreReceipt{Version: bucketSyncRestoreReceiptVersion}
	for _, name := range slices.Sorted(maps.Keys(originals)) {
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: name, Path: name, Action: "would_download",
			Remote: &bucketSyncRemoteObject{SizeBytes: expected.SizeBytes, ETag: `"reviewed"`},
		})
		receipt.Files = append(receipt.Files, bucketSyncLocalFile{Path: name, SizeBytes: expected.SizeBytes, SHA256: expected.SHA256})
		writeBucketSyncTestReviewFile(t, restore, name, originals[name])
		writeBucketSyncTestReviewFile(t, candidates, name, replacement)
	}
	planPath, receiptPath, reviewPath := filepath.Join(bundle, "restore.json"), filepath.Join(bundle, "receipt.json"), filepath.Join(bundle, "review.json")
	if err := saveBucketSyncPlan(context.Background(), "http://127.0.0.1:1", planPath, &plan); err != nil {
		t.Fatal(err)
	}
	_, digest, err := readSavedBucketSyncPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	receipt.PlanSHA256 = digest
	if err := writeNewPrivateJSONFile(receiptPath, receipt); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"bucket", "sync", "review-candidates", planPath, "--receipt", receiptPath, "--candidates", candidates, "--out", reviewPath, "--json"}); code != 0 {
		t.Fatalf("review exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	return planPath, receiptPath, reviewPath
}

func TestBucketSyncApplyReviewResumesAnUnjournaledSwap(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	for _, tc := range []struct {
		name   string
		racing bool
		linked bool
	}{
		{name: "records completed replacement"},
		{name: "restores edit that won the race", racing: true},
		{name: "restores displaced file with an extra link", linked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			const name, original, replacement = "report", "original bytes", "verified replacement"
			restorePath, candidatesPath, backupPath := t.TempDir(), t.TempDir(), t.TempDir()
			writeBucketSyncTestReviewFile(t, restorePath, name, original)
			writeBucketSyncTestReviewFile(t, candidatesPath, name, replacement)
			open := func(path string) *os.Root {
				t.Helper()
				root, err := os.OpenRoot(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = root.Close() })
				return root
			}
			roots := bucketSyncReviewApplyRoots{restore: open(restorePath), candidates: open(candidatesPath), backup: open(backupPath)}
			old := bucketSyncTestReviewApplyFingerprint(original)
			reviewed := bucketSyncReviewedReplacement{path: name, before: old, after: bucketSyncTestReviewApplyFingerprint(replacement)}
			id := uuid.NewString()
			workName := bucketSyncReviewWorkPrefix + id
			if err := roots.restore.Mkdir(workName, 0700); err != nil {
				t.Fatal(err)
			}
			file := bucketSyncReviewedFile{replacement: reviewed, restore: roots.restore, backup: roots.backup,
				work: open(filepath.Join(restorePath, workName)), name: name, workName: workName}
			if err := file.prepare(ctx, roots.candidates); err != nil {
				t.Fatal(err)
			}
			journalPath := filepath.Join(t.TempDir(), "file.json")
			if err := writeBucketSyncCheckpoint(journalPath, bucketSyncReviewFileJournal{ID: id, Phase: "prepared"}); err != nil {
				t.Fatal(err)
			}
			const late = "last-second local edit"
			if tc.racing {
				if err := bucketSyncReviewFileOperation(roots.restore, roots.backup, name, name, linkBucketSyncReviewBackup); err != nil {
					t.Fatal(err)
				}
				writeBucketSyncTestReviewFile(t, restorePath, "editor-temp", late)
				if err := roots.restore.Rename("editor-temp", name); err != nil {
					t.Fatal(err)
				}
				if err := file.swap(); err != nil {
					t.Fatal(err)
				}
			} else if err := file.install(ctx, roots.candidates); err != nil {
				t.Fatal(err)
			}
			if tc.linked {
				if err := os.Link(filepath.Join(backupPath, name), filepath.Join(t.TempDir(), "alias")); err != nil {
					t.Fatal(err)
				}
			}
			err := applyBucketSyncReviewedFile(ctx, roots, reviewed, journalPath)
			switch {
			case tc.racing:
				if !errors.Is(err, errBucketSyncReviewConflict) {
					t.Fatalf("expected a late conflict, got %v", err)
				}
				checkBucketSyncTestReviewFile(t, restorePath, name, late)
			case tc.linked:
				if !errors.Is(err, errBucketSyncReviewConflict) || !strings.Contains(err.Error(), "hard links") {
					t.Fatalf("expected a late hard-link conflict, got %v", err)
				}
				checkBucketSyncTestReviewFile(t, restorePath, name, original)
			default:
				if err != nil {
					t.Fatal(err)
				}
				var journal bucketSyncReviewFileJournal
				if err := readBucketSyncCheckpoint(journalPath, &journal); err != nil || journal.Phase != "completed" {
					t.Fatalf("swap was not reconciled: %+v (%v)", journal, err)
				}
				checkBucketSyncTestReviewFile(t, restorePath, name, replacement)
				if _, err := os.Lstat(filepath.Join(restorePath, workName)); !os.IsNotExist(err) {
					t.Fatalf("left a completed staging directory (%v)", err)
				}
			}
			checkBucketSyncTestReviewFile(t, backupPath, name, original)
		})
	}
}

func bucketSyncTestReviewApplyFingerprint(body string) bucketSyncFileFingerprint {
	digest := sha256.Sum256([]byte(body))
	return bucketSyncFileFingerprint{SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(digest[:])}
}

func writeBucketSyncTestReviewFile(t *testing.T, dir, name, body string) {
	t.Helper()
	target := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkBucketSyncTestReviewFile(t *testing.T, dir, name, body string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil || !bytes.Equal(data, []byte(body)) {
		t.Fatalf("%s = %q, want %q (%v)", name, data, body, err)
	}
}
