package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const bucketSyncCandidateStaged = "staged"

func applyBucketSyncStageChangedEntry(ctx context.Context, c bucketTransferClient, source, target *os.Root, plan bucketSyncPlan, entry bucketSyncEntry, checkpoint string, saved bucketSyncEntryCheckpoint, checksum string, budget *bucketSyncStagingBudget, prepared *bucketSyncPullPreparation, progress *bucketSyncFileProgress) (bucketSyncApplyResult, error) {
	result := bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Version: entry.Remote.VersionID}
	if err := ctx.Err(); err != nil {
		result.Status, result.Detail = "not_attempted", err.Error()
		return result, nil //nolint:nilerr // The entry result records cancellation for the restore manifest.
	}
	if !saved.matchesRestoreReceipt(checksum) {
		return result, errors.New("pull checkpoint does not match the restore receipt SHA-256")
	}
	local := bucketSyncLocalFile{Path: entry.Path, SizeBytes: entry.Remote.SizeBytes, SHA256: checksum}
	progress.update("verifying", 0)
	matches, err := inspectBucketSyncRestoredFile(ctx, source, local)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		result.Status, result.Detail = "skipped", "local file is missing"
		return result, nil
	case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
		result.Status, result.Detail = "conflict", "local path is not a stable regular file"
		return result, nil
	case err != nil:
		return bucketSyncPullOutcome(result, err), nil
	case matches:
		result.Status, result.Detail = "skipped", "local file matches its restore receipt"
		return result, nil
	}

	candidatePresent := false
	if saved.Result.Status == "completed" {
		err := verifyBucketSyncRestoredFile(ctx, target, local)
		switch {
		case err == nil:
			candidatePresent = true
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, errBucketSyncSourceChanged), errors.Is(err, errBucketSyncPullDestination):
			return bucketSyncPullOutcome(result, errBucketSyncPullDestination), nil
		default:
			return bucketSyncPullOutcome(result, err), nil
		}
	}
	if !candidatePresent {
		saved.prepareReceiptDownload(checksum)
	}
	result, err = applyBucketSyncPullEntry(ctx, c, target, plan, entry, checkpoint, saved, bucketSyncApplyOptions{}, budget, prepared, progress)
	if err == nil && result.Status == "completed" {
		result.Status, result.Detail = bucketSyncCandidateStaged, "verified recovery candidate"
	}
	return result, err
}

func resolveBucketSyncCandidateDirectory(source, candidate string) (string, error) {
	sourcePath, err := bucketSyncResolveDirectory(source)
	if err != nil {
		return "", fmt.Errorf("resolve restore directory: %w", err)
	}
	candidatePath, err := bucketSyncResolveDirectory(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve candidate directory: %w", err)
	}
	if bucketSyncDirectoryContains(sourcePath, candidatePath) || bucketSyncDirectoryContains(candidatePath, sourcePath) {
		return "", errors.New("the candidate directory must be separate from the restore directory")
	}
	return candidatePath, nil
}

// Resolve aliases at the nearest existing ancestor of a new directory.
func bucketSyncResolveDirectory(directory string) (string, error) {
	current := directory
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			suffix, err := filepath.Rel(current, directory)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, suffix), nil
		}
		parent := filepath.Dir(current)
		if !errors.Is(err, fs.ErrNotExist) || parent == current {
			return "", err
		}
		current = parent
	}
}

func bucketSyncDirectoryContains(parent, child string) bool {
	if rel, err := filepath.Rel(parent, child); err == nil && filepath.IsLocal(rel) {
		return true
	}
	// Compare existing ancestors by identity for case-insensitive volumes.
	info, err := os.Stat(parent)
	if err != nil {
		return false
	}
	for current := child; ; current = filepath.Dir(current) {
		if other, err := os.Stat(current); err == nil && os.SameFile(info, other) {
			return true
		}
		if current == filepath.Dir(current) {
			return false
		}
	}
}
