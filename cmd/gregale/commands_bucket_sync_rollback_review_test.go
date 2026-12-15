package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestBucketSyncRollbackReviewReversesOnlyCompletedUnchangedReplacements(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	restore, candidates := filepath.Join(bundle, "restore"), filepath.Join(bundle, "candidates")
	backup, preserved := filepath.Join(bundle, "backup"), filepath.Join(bundle, "preserved")
	originals := map[string]string{
		"nested/restored": "the original bytes\x00\n", "edited-later": "old local file",
		"edited-backup": "untouched original", "preserve-occupied": "another original", "never-applied": "unapplied original",
	}
	const replacement = "installed revision\x00\n"
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, originals, replacement)
	writeBucketSyncTestReviewFile(t, backup, "never-applied", "prior backup")
	inputs := []string{planPath, "--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--json"}
	apply := append([]string{"bucket", "sync", "apply-review"}, inputs...)
	if code := run(append(apply, "--confirm")); code != 1 {
		t.Fatalf("apply exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	for name, original := range originals {
		if name == "never-applied" {
			checkBucketSyncTestReviewFile(t, restore, name, original)
		} else {
			checkBucketSyncTestReviewFile(t, restore, name, replacement)
		}
	}

	writeBucketSyncTestReviewFile(t, restore, "edited-later", "kept post-apply edit")
	writeBucketSyncTestReviewFile(t, backup, "edited-backup", "changed backup")
	// Matching bytes alone must never authorize rollback without the apply journal.
	writeBucketSyncTestReviewFile(t, restore, "never-applied", replacement)
	writeBucketSyncTestReviewFile(t, backup, "never-applied", originals["never-applied"])
	if err := os.Rename(candidates, filepath.Join(bundle, "moved-candidates")); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"bucket", "sync", "rollback-review"}, inputs...)
	args = append(args, "--preserve-directory", preserved)
	if code := run(args); code != 1 {
		t.Fatalf("unconfirmed rollback exited %d", code)
	}
	args = append(args, "--confirm")
	wrong := append(slices.Clone(args), "--backup-directory", filepath.Join(bundle, "unrelated-backup"))
	if code := run(wrong); code != 1 {
		t.Fatalf("rollback without the matching apply journal exited %d", code)
	}
	if _, err := os.Lstat(preserved); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed rollback or wrong journal created the preserve directory (%v)", err)
	}
	checkBucketSyncTestReviewFile(t, restore, "nested/restored", replacement)
	writeBucketSyncTestReviewFile(t, preserved, "preserve-occupied", "keep existing preservation")

	want := map[string]string{"nested/restored": "completed", "never-applied": "skipped",
		"edited-later": "conflict", "edited-backup": "conflict", "preserve-occupied": "conflict"}
	for _, invocation := range [][]string{args, append(slices.Clone(args), "--resume")} {
		stdout.Reset()
		stderr.Reset()
		if code := run(invocation); code != 1 {
			t.Fatalf("rollback exited %d. stdout %s, stderr %s", code, stdout, stderr)
		}
		var report bucketSyncApplyReport
		dir, err := filepath.EvalSymlinks(preserved)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Entries) != len(want) || report.PreserveDirectory != dir {
			t.Fatalf("invalid rollback report %s (%v)", stdout, err)
		}
		for _, entry := range report.Entries {
			if entry.Action != "rollback" || entry.Status != want[entry.Path] {
				t.Fatalf("unexpected rollback result %+v", entry)
			}
		}
		checkBucketSyncTestReviewFile(t, restore, "nested/restored", originals["nested/restored"])
		checkBucketSyncTestReviewFile(t, backup, "nested/restored", originals["nested/restored"])
		checkBucketSyncTestReviewFile(t, preserved, "nested/restored", replacement)
		checkBucketSyncTestReviewFile(t, restore, "edited-later", "kept post-apply edit")
		checkBucketSyncTestReviewFile(t, restore, "edited-backup", replacement)
		checkBucketSyncTestReviewFile(t, backup, "edited-backup", "changed backup")
		checkBucketSyncTestReviewFile(t, restore, "never-applied", replacement)
		checkBucketSyncTestReviewFile(t, restore, "preserve-occupied", replacement)
		checkBucketSyncTestReviewFile(t, preserved, "preserve-occupied", "keep existing preservation")
		for _, key := range []string{"never-applied", "edited-later", "edited-backup"} {
			if _, err := os.Lstat(filepath.Join(preserved, key)); !os.IsNotExist(err) {
				t.Fatalf("unexpected preservation for %q (%v)", key, err)
			}
		}
	}
}

func TestBucketSyncRollbackReviewResumesAnUnjournaledSwap(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	const name, original, replacement = "report", "original bytes", "installed replacement"
	ctx := context.Background()
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	backup, preserved := filepath.Join(bundle, "backup"), filepath.Join(bundle, "preserved")
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, map[string]string{name: original}, replacement)
	inputs := []string{planPath, "--confirm", "--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--json"}
	if code := run(append([]string{"bucket", "sync", "apply-review"}, inputs...)); code != 0 {
		t.Fatalf("apply exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	review, digest, err := readBucketSyncReviewInputs(planPath, receiptPath, reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := resolveBucketSyncReviewPaths(review, backup)
	if err != nil {
		t.Fatal(err)
	}
	preservePath, err := bucketSyncResolveDirectory(preserved)
	if err != nil {
		t.Fatal(err)
	}
	id := bucketSyncReviewRollbackID(bucketSyncReviewApplyID(digest, paths), preservePath)
	runState := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewRollbackSHA256: id}
	dir, lock, err := openBucketSyncRunCheckpoint("rollback-"+id, runState, false)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := bucketSyncEntryCheckpointPath(dir, 0)
	journal := bucketSyncReviewFileJournal{ID: uuid.NewString(), Phase: "prepared"}
	if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
		_ = lock.Close()
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	open := func(directory string) *os.Root {
		t.Helper()
		root, err := os.OpenRoot(directory)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		return root
	}
	if err := os.Mkdir(preservePath, 0700); err != nil {
		t.Fatal(err)
	}
	workName := bucketSyncReviewWorkPrefix + journal.ID
	restoreRoot := open(paths.restore)
	if err := restoreRoot.Mkdir(workName, 0700); err != nil {
		t.Fatal(err)
	}
	reversed := bucketSyncReviewedReplacement{path: name, before: review.Entries[0].Expected, after: *review.Entries[0].Local.Fingerprint}
	file := bucketSyncReviewedFile{
		replacement: reversed, restore: restoreRoot, backup: open(preservePath),
		work: open(filepath.Join(paths.restore, workName)), name: name, workName: workName,
	}
	backupRoot := open(paths.backup)
	if err := file.prepare(ctx, backupRoot); err != nil {
		t.Fatal(err)
	}
	if err := file.install(ctx, backupRoot); err != nil {
		t.Fatal(err)
	}

	statusArgs := []string{"bucket", "sync", "recovery-status", planPath, "--receipt", receiptPath, "--review", reviewPath,
		"--backup-directory", backup, "--preserve-directory", preserved, "--json"}
	status := runBucketSyncTestRecoveryStatus(t, stdout, stderr, statusArgs, 0)
	if !status.RollbackJournal || len(status.Entries) != 1 || status.Entries[0].Status != "rollback_swapped" ||
		status.Entries[0].RollbackPhase != "prepared" || status.Entries[0].ResumeCommand != "rollback-review" {
		t.Fatalf("unexpected interrupted rollback status %+v", status)
	}
	if err := readBucketSyncCheckpoint(checkpoint, &journal); err != nil || journal.Phase != "prepared" {
		t.Fatalf("status modified the rollback journal: %+v (%v)", journal, err)
	}
	stdout.Reset()
	stderr.Reset()
	args := append([]string{"bucket", "sync", "rollback-review"}, inputs...)
	if code := run(append(args, "--preserve-directory", preserved, "--resume")); code != 0 {
		t.Fatalf("resume exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	if err := readBucketSyncCheckpoint(checkpoint, &journal); err != nil || journal.Phase != "completed" {
		t.Fatalf("rollback swap was not reconciled: %+v (%v)", journal, err)
	}
	checkBucketSyncTestReviewFile(t, paths.restore, name, original)
	checkBucketSyncTestReviewFile(t, paths.backup, name, original)
	checkBucketSyncTestReviewFile(t, preserved, name, replacement)
	status = runBucketSyncTestRecoveryStatus(t, stdout, stderr, statusArgs, 0)
	if len(status.Entries) != 1 || status.Entries[0].Status != "rolled_back" || status.Entries[0].RollbackPhase != "completed" {
		t.Fatalf("unexpected completed rollback status %+v", status)
	}
}
