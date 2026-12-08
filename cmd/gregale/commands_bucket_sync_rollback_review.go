package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func cmdBucketSyncRollbackReview(args []string) int {
	if len(args) == 0 || args[0] == "" {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	flags := newFlagSet("bucket sync rollback-review", flag.ContinueOnError)
	setFlagOutput(flags, osStderr)
	confirm := flags.Bool("confirm", false, "roll back completed reviewed replacements")
	receiptPath := flags.String("receipt", "", "check installed files against the original restore receipt")
	reviewPath := flags.String("review", "", "use the saved recovery review from apply-review")
	backupPath := flags.String("backup-directory", "", "read the original files saved by apply-review")
	preservePath := flags.String("preserve-directory", "", "keep displaced replacements in a separate directory")
	resume := flags.Bool("resume", false, "continue the saved recovery rollback run")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		PrintUsage(osStderr, bucketSyncUsage, "bucket")
		return 1
	}
	if !*confirm || *receiptPath == "" || *reviewPath == "" || *backupPath == "" || *preservePath == "" {
		return printErr("Could not roll back recovery review", errors.New("supply --confirm and paths for --receipt, --review, --backup-directory, and --preserve-directory"))
	}
	if !bucketSyncReviewSwapSupported {
		return printErr("Could not roll back recovery review", errors.New("atomic recovery replacement requires macOS or Linux"))
	}
	review, reviewDigest, err := readBucketSyncReviewInputs(args[0], *receiptPath, *reviewPath)
	if err != nil {
		return printErr("Could not roll back recovery review", err)
	}
	backup, err := filepath.Abs(*backupPath)
	if err != nil {
		return printErr("Could not resolve backup directory", err)
	}
	preserve, err := filepath.Abs(*preservePath)
	if err != nil {
		return printErr("Could not resolve preserve directory", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := rollbackBucketSyncCandidateReview(ctx, review, reviewDigest, backup, preserve, *resume)
	if err != nil {
		return printErr("Could not roll back recovery review", err)
	}
	return writeBucketSyncReviewRunReport(report)
}

func bucketSyncReviewRollbackID(applyID, preservePath string) string {
	scope := sha256.Sum256([]byte("gregale-bucket-sync-rollback-review-v1\x00" + applyID + "\x00" + preservePath))
	return hex.EncodeToString(scope[:])
}

func resolveBucketSyncPreservePath(paths bucketSyncReviewPaths, preservePath string) (string, error) {
	preservePath, err := bucketSyncResolveDirectory(preservePath)
	if err != nil {
		return "", err
	}
	for _, directory := range []string{paths.restore, paths.candidates, paths.backup} {
		if bucketSyncDirectoryContains(directory, preservePath) || bucketSyncDirectoryContains(preservePath, directory) {
			return "", errors.New("the preserve directory must be separate from the restore, candidate, and backup directories")
		}
	}
	return preservePath, nil
}

func rollbackBucketSyncCandidateReview(ctx context.Context, review bucketSyncCandidateReview, reviewDigest, backupPath, preservePath string, resume bool) (bucketSyncApplyReport, error) {
	paths, err := resolveBucketSyncReviewPaths(review, backupPath)
	if err != nil {
		return bucketSyncApplyReport{}, err
	}
	preservePath, err = resolveBucketSyncPreservePath(paths, preservePath)
	if err != nil {
		return bucketSyncApplyReport{}, err
	}
	report := bucketSyncApplyReport{
		App: review.App, Bucket: review.Bucket, Direction: "pull", AsOf: review.AsOf,
		BackupDirectory: paths.backup, PreserveDirectory: preservePath, Entries: make([]bucketSyncApplyResult, 0, len(review.Entries)),
	}
	home, _, err := gregaleStateHome()
	if err != nil {
		return report, err
	}
	applyID := bucketSyncReviewApplyID(reviewDigest, paths)
	applyDir := bucketSyncCheckpointDirectory(home, "review-"+applyID)
	if err := checkBucketSyncCheckpointDirectories(applyDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return report, errors.New("no matching apply-review journal for this review and backup directory")
		}
		return report, err
	}
	runPath := filepath.Join(applyDir, "run.json")
	applyLock, err := lockBucketCheckpoint(runPath, "recovery apply")
	if err != nil {
		return report, err
	}
	defer closeBucketResource(applyLock)
	applyRun := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewApplySHA256: applyID}
	if err := readBucketSyncRunCheckpoint(runPath, applyRun); err != nil {
		return report, fmt.Errorf("read matching apply-review journal: %w", err)
	}
	targetLock, err := lockBucketCheckpoint(bucketSyncReviewTargetLockPath(applyDir, paths.restore), "recovery target")
	if err != nil {
		return report, err
	}
	defer closeBucketResource(targetLock)

	completed, err := bucketSyncCompletedReviewEntries(review, applyDir)
	if err != nil {
		return report, err
	}
	var roots bucketSyncReviewApplyRoots
	var checkpointDir string
	if len(completed) != 0 {
		roots.restore, err = openBucketSyncRoot(paths.restore)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(roots.restore)
		roots.candidates, err = openBucketSyncPullRoot(paths.backup, false)
		if err != nil {
			return report, err
		}
		if roots.candidates != nil {
			defer closeBucketResource(roots.candidates)
		}
		id := bucketSyncReviewRollbackID(applyID, preservePath)
		run := bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: review.PlanSHA256, ReviewRollbackSHA256: id}
		dir, lock, err := openBucketSyncRunCheckpoint("rollback-"+id, run, resume)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(lock)
		checkpointDir = dir
		roots.backup, err = openBucketSyncPullRoot(preservePath, true)
		if err != nil {
			return report, err
		}
		defer closeBucketResource(roots.backup)
	}
	for i, entry := range review.Entries {
		result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Version: entry.VersionID, Action: "rollback"}
		if priorApplyWork, ok := completed[i]; !ok {
			result.Status, result.Detail = "skipped", "replacement did not complete in apply-review"
		} else if err := ctx.Err(); err != nil {
			result.Status, result.Detail = "not_attempted", err.Error()
		} else {
			replacement := bucketSyncReviewedReplacement{
				path: entry.Path, before: entry.Expected, after: *entry.Local.Fingerprint, priorApplyWork: priorApplyWork,
			}
			err := applyBucketSyncReviewedFile(ctx, roots, replacement, bucketSyncEntryCheckpointPath(checkpointDir, i))
			recordBucketSyncReviewReplacementOutcome(&result, err)
		}
		report.Entries = append(report.Entries, result)
	}
	return report, nil
}

func bucketSyncCompletedReviewEntries(review bucketSyncCandidateReview, dir string) (map[int]string, error) {
	completed := make(map[int]string)
	for i, entry := range review.Entries {
		if entry.Status != "ready" {
			continue
		}
		var journal bucketSyncReviewFileJournal
		err := readBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, i), &journal)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read apply-review journal for %q: %w", entry.Path, err)
		}
		if !validBucketUploadID(journal.ID) {
			return nil, fmt.Errorf("invalid apply-review journal for %q", entry.Path)
		}
		switch journal.Phase {
		case "completed":
			completed[i] = bucketSyncReviewWorkPrefix + journal.ID
		case "preparing", "prepared":
		default:
			return nil, fmt.Errorf("invalid apply-review journal phase for %q", entry.Path)
		}
	}
	return completed, nil
}
