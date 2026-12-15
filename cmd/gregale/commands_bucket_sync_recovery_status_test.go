package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestBucketSyncRecoveryStatusDistinguishesSwappedPendingAndEditedFiles(t *testing.T) {
	if !bucketSyncReviewSwapSupported {
		t.Skip("requires atomic file swaps")
	}
	ctx := context.Background()
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	backup := filepath.Join(bundle, "backup")
	const replacement = "installed revision"
	originals := map[string]string{"applied": "old applied", "nested/edited": "old edited",
		"nested/swapped": "old swapped", "pending": "old pending"}
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, originals, replacement)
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
	open := func(directory string, create bool) *os.Root {
		t.Helper()
		root, err := openBucketSyncPullRoot(directory, create)
		if err != nil || root == nil {
			t.Fatalf("could not open %q (%v)", directory, err)
		}
		t.Cleanup(func() { _ = root.Close() })
		return root
	}
	roots := bucketSyncReviewApplyRoots{restore: open(paths.restore, false), candidates: open(paths.candidates, false), backup: open(paths.backup, true)}
	for i, entry := range review.Entries {
		checkpoint := bucketSyncEntryCheckpointPath(dir, i)
		reviewed := bucketSyncReviewedReplacement{path: entry.Path, before: *entry.Local.Fingerprint, after: entry.Expected}
		switch entry.Path {
		case "applied", "nested/edited":
			if err := applyBucketSyncReviewedFile(ctx, roots, reviewed, checkpoint); err != nil {
				t.Fatal(err)
			}
		case "nested/swapped":
			journal := bucketSyncReviewFileJournal{ID: uuid.NewString(), Phase: "prepared"}
			if err := writeBucketSyncCheckpoint(checkpoint, journal); err != nil {
				t.Fatal(err)
			}
			parent, name := path.Dir(entry.Path), path.Base(entry.Path)
			workName := bucketSyncReviewWorkPrefix + journal.ID
			restoreParent := open(filepath.Join(paths.restore, parent), false)
			if err := restoreParent.Mkdir(workName, 0700); err != nil {
				t.Fatal(err)
			}
			file := bucketSyncReviewedFile{
				replacement: reviewed, restore: restoreParent, backup: open(filepath.Join(paths.backup, parent), true),
				work: open(filepath.Join(paths.restore, parent, workName), false), name: name, workName: workName,
			}
			if err := file.prepare(ctx, roots.candidates); err != nil {
				t.Fatal(err)
			}
			if err := file.install(ctx, roots.candidates); err != nil {
				t.Fatal(err)
			}
		case "pending":
			if err := writeBucketSyncCheckpoint(checkpoint, bucketSyncReviewFileJournal{ID: uuid.NewString(), Phase: "preparing"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := runLock.Close(); err != nil {
		t.Fatal(err)
	}
	writeBucketSyncTestReviewFile(t, paths.restore, "nested/edited", "later edit")
	args := []string{"bucket", "sync", "recovery-status", planPath, "--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--json"}

	lock, err := lockBucketCheckpoint(bucketSyncReviewTargetLockPath(dir, paths.restore), "recovery target")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if code := run(args); code != 1 {
		t.Fatalf("status reported a snapshot while the target was locked, exit %d", code)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	treeBefore := snapshotBucketSyncRecoveryTrees(t, bundle, os.Getenv("XDG_STATE_HOME"))
	report := runBucketSyncTestRecoveryStatus(t, stdout, stderr, args, 1)
	want := map[string]string{"applied": "applied", "nested/edited": "conflict", "nested/swapped": "apply_swapped", "pending": "apply_pending"}
	if !report.ApplyJournal || report.RollbackJournal || len(report.Entries) != len(want) {
		t.Fatalf("unexpected recovery status %+v", report)
	}
	for _, entry := range report.Entries {
		if entry.Status != want[entry.Path] ||
			entry.Path == "nested/swapped" && (entry.ApplyPhase != "prepared" || entry.ResumeCommand != "apply-review") ||
			entry.Path == "nested/edited" && (entry.ApplyPhase != "completed" || entry.ResumeCommand != "") {
			t.Fatalf("unexpected recovery entry %+v", entry)
		}
	}
	if after := snapshotBucketSyncRecoveryTrees(t, bundle, os.Getenv("XDG_STATE_HOME")); !maps.Equal(treeBefore, after) {
		t.Fatal("status changed a file or journal")
	}
	// Identical bytes in a different inode do not prove a swap occurred.
	writeBucketSyncTestReviewFile(t, paths.restore, "editor-temp", replacement)
	if err := roots.restore.Rename("editor-temp", "nested/swapped"); err != nil {
		t.Fatal(err)
	}
	report = runBucketSyncTestRecoveryStatus(t, stdout, stderr, args, 1)
	for _, entry := range report.Entries {
		if entry.Path == "nested/swapped" && (entry.Status != "conflict" || entry.ResumeCommand != "") {
			t.Fatalf("treated matching bytes as a journaled swap %+v", entry)
		}
	}
}

func TestBucketSyncRecoveryStatusDoesNotCreateStateForUnstartedReview(t *testing.T) {
	stdout, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	bundle := t.TempDir()
	planPath, receiptPath, reviewPath := writeBucketSyncTestRecoveryReview(t, stdout, stderr, bundle, map[string]string{"report": "local"}, "reviewed")
	state := filepath.Join(bundle, "absent-state")
	t.Setenv("XDG_STATE_HOME", state)
	backup, preserved := filepath.Join(bundle, "backup"), filepath.Join(bundle, "preserved")
	report := runBucketSyncTestRecoveryStatus(t, stdout, stderr, []string{"bucket", "sync", "recovery-status", planPath,
		"--receipt", receiptPath, "--review", reviewPath, "--backup-directory", backup, "--preserve-directory", preserved, "--json"}, 0)
	if report.ApplyJournal || report.RollbackJournal || len(report.Entries) != 1 || report.Entries[0].Status != "not_started" {
		t.Fatalf("unexpected unstarted report %+v", report)
	}
	for _, path := range []string{state, backup, preserved} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("status created %q (%v)", path, err)
		}
	}
}

func runBucketSyncTestRecoveryStatus(t *testing.T, stdout, stderr *bytes.Buffer, args []string, expectedCode int) bucketSyncRecoveryStatusReport {
	t.Helper()
	stdout.Reset()
	stderr.Reset()
	if code := run(args); code != expectedCode {
		t.Fatalf("status exited %d, wanted %d. stdout %s, stderr %s", code, expectedCode, stdout, stderr)
	}
	var report bucketSyncRecoveryStatusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid status report %s (%v)", stdout, err)
	}
	return report
}

func snapshotBucketSyncRecoveryTrees(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			var body []byte
			if info.Mode().IsRegular() {
				body, err = os.ReadFile(path)
				if err != nil {
					return err
				}
			}
			snapshot[path] = fmt.Sprintf("%v %d %q", info.Mode(), info.ModTime().UnixNano(), body)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return snapshot
}
