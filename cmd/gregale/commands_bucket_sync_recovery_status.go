package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"text/tabwriter"

	"github.com/gofrs/flock"
)

type bucketSyncRecoveryStatusReport struct {
	App               string                          `json:"app"`
	Bucket            string                          `json:"bucket_id"`
	Directory         string                          `json:"directory"`
	BackupDirectory   string                          `json:"backup_directory"`
	PreserveDirectory string                          `json:"preserve_directory,omitempty"`
	ApplyJournal      bool                            `json:"apply_journal"`
	RollbackJournal   bool                            `json:"rollback_journal"`
	Entries           []bucketSyncRecoveryStatusEntry `json:"entries"`
}

type bucketSyncRecoveryStatusEntry struct {
	Key           string `json:"key"`
	Path          string `json:"path"`
	VersionID     string `json:"version_id,omitempty"`
	Status        string `json:"status"`
	ApplyPhase    string `json:"apply_phase,omitempty"`
	RollbackPhase string `json:"rollback_phase,omitempty"`
	ResumeCommand string `json:"resume_command,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

type bucketSyncRecoveryScope struct {
	paths                 bucketSyncReviewPaths
	preservePath          string
	applyKey              string
	applyRun              bucketSyncCheckpoint
	applyDir, rollbackDir string
	lockPath              string
	lock                  *flock.Flock
}

func cmdBucketSyncRecoveryStatus(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync recovery-status", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	receiptPath := flags.String("receipt", "", "check files against the original restore receipt")
	reviewPath := flags.String("review", "", "inspect the saved recovery review")
	backupPath := flags.String("backup-directory", "", "inspect the backup directory used by apply-review")
	preservePath := flags.String("preserve-directory", "", "also inspect the rollback-review run for this directory")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if *receiptPath == "" || *reviewPath == "" || *backupPath == "" {
		return printErr("Could not inspect recovery status", errors.New("--receipt, --review, and --backup-directory require paths"))
	}
	if *preservePath == "" && flagWasSet(flags, "preserve-directory") {
		return printErr("Could not inspect recovery status", errors.New("--preserve-directory requires a path"))
	}
	review, reviewDigest, err := readBucketSyncReviewInputs(args[0], *receiptPath, *reviewPath)
	if err != nil {
		return printErr("Could not inspect recovery status", err)
	}
	backup, err := filepath.Abs(*backupPath)
	if err != nil {
		return printErr("Could not resolve backup directory", err)
	}
	var preserve string
	if *preservePath != "" {
		preserve, err = filepath.Abs(*preservePath)
		if err != nil {
			return printErr("Could not resolve preserve directory", err)
		}
	}
	report, err := inspectBucketSyncRecoveryStatus(context.Background(), review, reviewDigest, backup, preserve)
	if err != nil {
		return printErr("Could not inspect recovery status", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if err := renderBucketSyncRecoveryStatus(osStdout, report); err != nil {
		return printErr("Could not write recovery status", err)
	}
	for _, entry := range report.Entries {
		if entry.Status == "conflict" {
			return 1
		}
	}
	return 0
}

func openBucketSyncRecoveryScope(review bucketSyncCandidateReview, reviewDigest, backupPath, preservePath string, exclusive bool) (bucketSyncRecoveryScope, error) {
	paths, err := resolveBucketSyncReviewPaths(review, backupPath)
	if err != nil {
		return bucketSyncRecoveryScope{}, err
	}
	if preservePath != "" {
		preservePath, err = resolveBucketSyncPreservePath(paths, preservePath)
		if err != nil {
			return bucketSyncRecoveryScope{}, err
		}
	}
	applyID := bucketSyncReviewApplyID(reviewDigest, paths)
	scope := bucketSyncRecoveryScope{
		paths: paths, preservePath: preservePath, applyKey: "review-" + applyID,
		applyRun: bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewApplySHA256: applyID},
	}
	scope.applyDir, err = findBucketSyncRunCheckpoint(scope.applyKey, scope.applyRun)
	if err != nil || scope.applyDir == "" {
		return scope, err
	}
	scope.lockPath = bucketSyncReviewTargetLockPath(scope.applyDir, paths.restore) + ".lock"
	scope.lock, err = lockExistingBucketSyncRecoveryTarget(scope.lockPath, exclusive)
	if err != nil {
		return scope, err
	}
	if err := readBucketSyncRunCheckpoint(filepath.Join(scope.applyDir, "run.json"), scope.applyRun); err != nil {
		scope.close()
		return scope, err
	}
	if preservePath != "" {
		id := bucketSyncReviewRollbackID(applyID, preservePath)
		run := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewRollbackSHA256: id}
		scope.rollbackDir, err = findBucketSyncRunCheckpointInDir(filepath.Join(filepath.Dir(scope.applyDir), "rollback-"+id), run)
		if err != nil {
			scope.close()
			return scope, err
		}
	}
	return scope, nil
}

func (scope bucketSyncRecoveryScope) close() {
	if scope.lock != nil {
		_ = scope.lock.Close()
	}
}

func (scope bucketSyncRecoveryScope) verifyRunUnchanged() error {
	// A run can start without an existing target lock. Discard the snapshot
	// if a writer registered its lock while we were reading.
	if scope.lockPath != "" && scope.lock == nil {
		if _, err := os.Lstat(scope.lockPath); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			return errors.New("recovery started during inspection; retry the command")
		}
	}
	if scope.applyDir == "" {
		found, err := findBucketSyncRunCheckpoint(scope.applyKey, scope.applyRun)
		if err != nil {
			return err
		}
		if found != "" {
			return errors.New("apply-review started during inspection; retry the command")
		}
	}
	return nil
}

func inspectBucketSyncRecoveryStatus(ctx context.Context, review bucketSyncCandidateReview, reviewDigest, backupPath, preservePath string) (bucketSyncRecoveryStatusReport, error) {
	scope, err := openBucketSyncRecoveryScope(review, reviewDigest, backupPath, preservePath, false)
	if err != nil {
		return bucketSyncRecoveryStatusReport{}, err
	}
	defer scope.close()
	paths := scope.paths
	report := bucketSyncRecoveryStatusReport{
		App: review.App, Bucket: review.Bucket, Directory: paths.restore, BackupDirectory: paths.backup, PreserveDirectory: scope.preservePath,
		ApplyJournal: scope.applyDir != "", RollbackJournal: scope.rollbackDir != "", Entries: make([]bucketSyncRecoveryStatusEntry, 0, len(review.Entries)),
	}
	var roots bucketSyncReviewApplyRoots
	var preserved *os.Root
	directories := []struct {
		path string
		root **os.Root
	}{{paths.restore, &roots.restore}, {paths.candidates, &roots.candidates}, {paths.backup, &roots.backup}, {scope.preservePath, &preserved}}
	for _, directory := range directories {
		if directory.path == "" {
			continue
		}
		root, err := openBucketSyncPullRoot(directory.path, false)
		if err != nil {
			return report, fmt.Errorf("inspect %q: %w", directory.path, err)
		}
		*directory.root = root
		if root != nil {
			defer closeBucketResource(root)
		}
	}
	rollbackRoots := bucketSyncReviewApplyRoots{restore: roots.restore, candidates: roots.backup, backup: preserved}
	for i, entry := range review.Entries {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		report.Entries = append(report.Entries, readBucketSyncRecoveryStatusEntry(ctx, entry, i, scope.applyDir, scope.rollbackDir, roots, rollbackRoots))
	}
	for _, directory := range directories {
		if root := *directory.root; root != nil {
			opened, openErr := root.Stat(".")
			current, statErr := os.Lstat(directory.path)
			if openErr != nil || statErr != nil || !current.IsDir() || !os.SameFile(opened, current) {
				return report, fmt.Errorf("directory %q changed during status inspection", directory.path)
			}
		}
	}
	return report, scope.verifyRunUnchanged()
}

func lockExistingBucketSyncRecoveryTarget(path string, exclusive bool) (*flock.Flock, error) {
	before, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return nil, errors.New("invalid recovery target lock")
	}
	lock := flock.New(path, flock.SetFlag(os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK))
	take := lock.TryRLock
	if exclusive {
		take = lock.TryLock
	}
	locked, err := take()
	if err != nil || !locked {
		_ = lock.Close()
		if err != nil {
			return nil, fmt.Errorf("inspect recovery target lock: %w", err)
		}
		return nil, errors.New("recovery is active; retry when the operation has stopped")
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) {
		_ = lock.Close()
		return nil, errors.New("recovery target lock changed during inspection")
	}
	return lock, nil
}

func renderBucketSyncRecoveryStatus(w io.Writer, report bucketSyncRecoveryStatusReport) error {
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, "STATUS\tPATH\tAPPLY\tROLLBACK\tRESUME\tDETAIL")
	for _, entry := range report.Entries {
		_, _ = fmt.Fprintf(table, "%s\t%q\t%s\t%s\t%s\t%q\n", entry.Status, entry.Path, entry.ApplyPhase, entry.RollbackPhase, entry.ResumeCommand, entry.Detail)
	}
	return table.Flush()
}
