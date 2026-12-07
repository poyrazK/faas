package main

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
)

func TestBucketSyncRecoveryCleanupOnlyRemovesProvenCompletedLinks(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	backup := filepath.Join(bundle, "backup")
	const candidate = "reviewed replacement"
	originals := map[string]string{
		"nested/finished": "finished original", "pending": "pending original", "partial": "partially cleaned original",
		"tampered": "original with a substituted staging file", "unknown": "original with an untracked file", "edited": "later edited",
	}
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, originals, candidate)
	review, digest, err := readBucketSyncReviewInputs(planPath, receiptPath, reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := resolveBucketSyncReviewPaths(review, backup)
	if err != nil {
		t.Fatal(err)
	}
	id := bucketSyncReviewApplyID(digest, paths)
	runState := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewApplySHA256: id}
	dir, runLock, err := openBucketSyncRunCheckpoint("review-"+id, runState, false)
	if err != nil {
		t.Fatal(err)
	}
	defer runLock.Close()
	restore := openBucketSyncTestCleanupDirectory(t, paths.restore, false)
	roots := bucketSyncReviewApplyRoots{
		restore: restore, candidates: openBucketSyncTestCleanupDirectory(t, paths.candidates, false),
		backup: openBucketSyncTestCleanupDirectory(t, paths.backup, true),
	}
	work := make(map[string]string)
	for i, entry := range review.Entries {
		replacement := bucketSyncReviewedReplacement{path: entry.Path, before: *entry.Local.Fingerprint, after: entry.Expected}
		work[entry.Path] = stageBucketSyncTestCleanupWork(t, roots, replacement, bucketSyncEntryCheckpointPath(dir, i), entry.Path != "pending")
	}
	if err := runLock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(work["partial"], "replacement")); err != nil {
		t.Fatal(err)
	}
	// Same bytes in a distinct inode do not make a redundant staging link.
	writeBucketSyncTestReviewFile(t, work["tampered"], "substitute", candidate)
	if err := os.Rename(filepath.Join(work["tampered"], "substitute"), filepath.Join(work["tampered"], "verified")); err != nil {
		t.Fatal(err)
	}
	writeBucketSyncTestReviewFile(t, work["unknown"], "untracked", "unrecognized file")
	writeBucketSyncTestReviewFile(t, paths.restore, "edited", "edited after apply")
	orphan := filepath.Join(paths.restore, bucketSyncReviewWorkPrefix+uuid.NewString())
	writeBucketSyncTestReviewFile(t, orphan, "untracked", "untracked workspace")

	args := []string{"bucket", "sync", "recovery-cleanup", planPath, "--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--json"}
	state := os.Getenv("XDG_STATE_HOME")
	treeBeforeLock := snapshotBucketSyncRecoveryTrees(t, bundle, state)
	status := runBucketSyncTestRecoveryCleanup(t, stdout, stderr, append(slices.Clone(args), "--confirm"), 1)
	if after := snapshotBucketSyncRecoveryTrees(t, bundle, state); !maps.Equal(treeBeforeLock, after) {
		t.Fatal("cleanup changed files without an existing target lock")
	}
	for _, entry := range status.Entries {
		if entry.Path == "nested/finished" && entry.Status != "failed" {
			t.Fatalf("cleanup accepted an unlocked target %+v", entry)
		}
	}

	targetLock, err := lockBucketCheckpoint(bucketSyncReviewTargetLockPath(dir, paths.restore), "recovery target")
	if err != nil {
		t.Fatal(err)
	}
	defer targetLock.Close()
	before := snapshotBucketSyncRecoveryTrees(t, bundle, state)
	for _, invocation := range [][]string{args, append(slices.Clone(args), "--confirm")} {
		if code := run(invocation); code != 1 {
			t.Fatalf("cleanup inspected an active recovery target, exit %d", code)
		}
	}
	if after := snapshotBucketSyncRecoveryTrees(t, bundle, state); !maps.Equal(before, after) {
		t.Fatal("cleanup changed files during active recovery")
	}
	if err := targetLock.Close(); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"nested/finished": "eligible", "partial": "eligible", "pending": "retained",
		"edited": "conflict", "tampered": "conflict", "unknown": "conflict"}
	assertResults := func(report bucketSyncRecoveryCleanupReport, confirmed bool) {
		t.Helper()
		if report.Confirmed != confirmed || len(report.Entries) != len(want) {
			t.Fatalf("unexpected recovery cleanup report %+v", report)
		}
		for _, entry := range report.Entries {
			if entry.Operation != "apply" || entry.Status != want[entry.Path] {
				t.Fatalf("unexpected cleanup result %+v", entry)
			}
			if entry.Status == "cleaned" && !slices.Equal(entry.Links, entry.RemovedLinks) {
				t.Fatalf("cleanup did not remove its listed links %+v", entry)
			}
		}
	}
	preview := runBucketSyncTestRecoveryCleanup(t, stdout, stderr, args, 1)
	assertResults(preview, false)
	if after := snapshotBucketSyncRecoveryTrees(t, bundle, state); !maps.Equal(before, after) {
		t.Fatal("preview changed recovery files or journals")
	}
	retained := snapshotBucketSyncRecoveryTrees(t, work["pending"], work["tampered"], work["unknown"], work["edited"], orphan, state)
	confirm := append(slices.Clone(args), "--confirm")
	want["nested/finished"], want["partial"] = "cleaned", "cleaned"
	assertResults(runBucketSyncTestRecoveryCleanup(t, stdout, stderr, confirm, 1), true)
	for _, key := range []string{"nested/finished", "partial"} {
		if _, err := os.Lstat(work[key]); !os.IsNotExist(err) {
			t.Fatalf("eligible staging directory %q remained (%v)", key, err)
		}
	}
	if after := snapshotBucketSyncRecoveryTrees(t, work["pending"], work["tampered"], work["unknown"], work["edited"], orphan, state); !maps.Equal(retained, after) {
		t.Fatal("confirmed cleanup changed pending or conflicted work, an untracked directory, or a journal")
	}
	for key, original := range originals {
		installed := candidate
		if key == "edited" {
			installed = "edited after apply"
		}
		checkBucketSyncTestReviewFile(t, paths.restore, key, installed)
		checkBucketSyncTestReviewFile(t, paths.backup, key, original)
	}
	want["nested/finished"], want["partial"] = "clean", "clean"
	assertResults(runBucketSyncTestRecoveryCleanup(t, stdout, stderr, confirm, 1), true)
}

func TestBucketSyncRecoveryCleanupUsesPreserveLinksAfterRollback(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	backup, preserve := filepath.Join(bundle, "backup"), filepath.Join(bundle, "preserve")
	const name, original, candidate = "nested/report", "original file", "applied revision"
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, map[string]string{name: original}, candidate)
	review, digest, err := readBucketSyncReviewInputs(planPath, receiptPath, reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := resolveBucketSyncReviewPaths(review, backup)
	if err != nil {
		t.Fatal(err)
	}
	preserve, err = resolveBucketSyncPreservePath(paths, preserve)
	if err != nil {
		t.Fatal(err)
	}
	applyID := bucketSyncReviewApplyID(digest, paths)
	applyState := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewApplySHA256: applyID}
	applyDir, applyLock, err := openBucketSyncRunCheckpoint("review-"+applyID, applyState, false)
	if err != nil {
		t.Fatal(err)
	}
	defer applyLock.Close()
	rollbackID := bucketSyncReviewRollbackID(applyID, preserve)
	roots := bucketSyncReviewApplyRoots{
		restore:    openBucketSyncTestCleanupDirectory(t, paths.restore, false),
		candidates: openBucketSyncTestCleanupDirectory(t, paths.candidates, false),
		backup:     openBucketSyncTestCleanupDirectory(t, paths.backup, true),
	}
	reviewed := bucketSyncReviewedReplacement{path: name, before: *review.Entries[0].Local.Fingerprint, after: review.Entries[0].Expected}
	applyWork := stageBucketSyncTestCleanupWork(t, roots, reviewed, bucketSyncEntryCheckpointPath(applyDir, 0), true)
	if err := applyLock.Close(); err != nil {
		t.Fatal(err)
	}
	rollback := []string{"bucket", "sync", "rollback-review", planPath, "--receipt", receiptPath, "--review", reviewPath,
		"--backup-directory", backup, "--preserve-directory", preserve, "--confirm", "--json"}
	if code := run(rollback); code != 0 {
		t.Fatalf("rollback with a retained apply staging link exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	home, _, err := gregaleStateHome()
	if err != nil {
		t.Fatal(err)
	}
	rollbackDir := bucketSyncCheckpointDirectory(home, "rollback-"+rollbackID)
	var journal bucketSyncReviewFileJournal
	if err := readBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(rollbackDir, 0), &journal); err != nil || journal.Phase != "completed" {
		t.Fatalf("rollback journal did not complete: %+v (%v)", journal, err)
	}
	// Recreate the two valid links that an interruption before rollback
	// cleanup would have left behind.
	rollbackWork := filepath.Join(paths.restore, filepath.Dir(name), bucketSyncReviewWorkPrefix+journal.ID)
	if err := os.Mkdir(rollbackWork, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(preserve, name), filepath.Join(rollbackWork, "replacement")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(paths.restore, name), filepath.Join(rollbackWork, "verified")); err != nil {
		t.Fatal(err)
	}

	args := []string{"bucket", "sync", "recovery-cleanup", planPath, "--receipt", receiptPath, "--review", reviewPath,
		"--backup-directory", backup, "--preserve-directory", preserve, "--json"}
	report := runBucketSyncTestRecoveryCleanup(t, stdout, stderr, args, 0)
	if len(report.Entries) != 2 || report.Entries[0].Status != "eligible" || report.Entries[1].Status != "eligible" {
		t.Fatalf("unexpected cleanup preview after rollback %+v", report)
	}
	report = runBucketSyncTestRecoveryCleanup(t, stdout, stderr, append(args, "--confirm"), 0)
	if len(report.Entries) != 2 || report.Entries[0].Status != "cleaned" || report.Entries[1].Status != "cleaned" {
		t.Fatalf("unexpected cleanup after rollback %+v", report)
	}
	for _, work := range []string{applyWork, rollbackWork} {
		if _, err := os.Lstat(work); !os.IsNotExist(err) {
			t.Fatalf("eligible staging directory %q remained (%v)", work, err)
		}
	}
	checkBucketSyncTestReviewFile(t, paths.restore, name, original)
	checkBucketSyncTestReviewFile(t, paths.backup, name, original)
	checkBucketSyncTestReviewFile(t, preserve, name, candidate)
}

func openBucketSyncTestCleanupDirectory(t *testing.T, directory string, create bool) *os.Root {
	t.Helper()
	root, err := openBucketSyncPullRoot(directory, create)
	if err != nil || root == nil {
		t.Fatalf("could not open %q (%v)", directory, err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func stageBucketSyncTestCleanupWork(t *testing.T, roots bucketSyncReviewApplyRoots, reviewed bucketSyncReviewedReplacement, checkpoint string, completed bool) string {
	t.Helper()
	ctx := context.Background()
	journal := bucketSyncReviewFileJournal{ID: uuid.NewString(), Phase: "prepared"}
	parent, name := path.Dir(reviewed.path), path.Base(reviewed.path)
	workName := bucketSyncReviewWorkPrefix + journal.ID
	restore := openBucketSyncTestCleanupDirectory(t, filepath.Join(roots.restore.Name(), parent), false)
	backup := openBucketSyncTestCleanupDirectory(t, filepath.Join(roots.backup.Name(), parent), true)
	if err := restore.Mkdir(workName, 0700); err != nil {
		t.Fatal(err)
	}
	workPath := filepath.Join(restore.Name(), workName)
	file := bucketSyncReviewedFile{
		replacement: reviewed, restore: restore, backup: backup,
		work: openBucketSyncTestCleanupDirectory(t, workPath, false), name: name, workName: workName,
	}
	if err := file.prepare(ctx, roots.candidates); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
		t.Fatal(err)
	}
	if err := file.install(ctx, roots.candidates); err != nil {
		t.Fatal(err)
	}
	if completed {
		if err := file.finish(ctx); err != nil {
			t.Fatal(err)
		}
		journal.Phase = "completed"
		if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
			t.Fatal(err)
		}
	}
	return workPath
}

func runBucketSyncTestRecoveryCleanup(t *testing.T, stdout, stderr *bytes.Buffer, args []string, expectedCode int) bucketSyncRecoveryCleanupReport {
	t.Helper()
	stdout.Reset()
	stderr.Reset()
	if code := run(args); code != expectedCode {
		t.Fatalf("cleanup exited %d, wanted %d. stdout %s, stderr %s", code, expectedCode, stdout, stderr)
	}
	var report bucketSyncRecoveryCleanupReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid cleanup report %s (%v)", stdout, err)
	}
	return report
}
