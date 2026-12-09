package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
)

func readBucketSyncRecoveryStatusEntry(ctx context.Context, entry bucketSyncCandidateReviewEntry, index int, applyDir, rollbackDir string, applyRoots, rollbackRoots bucketSyncReviewApplyRoots) bucketSyncRecoveryStatusEntry {
	result := bucketSyncRecoveryStatusEntry{Key: entry.Key, Path: entry.Path, VersionID: entry.VersionID}
	if entry.Status != "ready" {
		result.Status, result.Detail = "skipped", entry.Status
		return result
	}
	apply, err := readBucketSyncRecoveryStatusJournal(applyDir, index, path.Base(entry.Path))
	if err != nil {
		result.Status, result.Detail = "conflict", redactErrorText(fmt.Sprintf("apply journal: %v", err))
		return result
	}
	result.ApplyPhase = bucketSyncRecoveryJournalPhase(apply)
	rollback, err := readBucketSyncRecoveryStatusJournal(rollbackDir, index, path.Base(entry.Path))
	if err != nil {
		result.Status, result.Detail = "conflict", redactErrorText(fmt.Sprintf("rollback journal: %v", err))
		return result
	}
	if rollbackDir != "" {
		result.RollbackPhase = bucketSyncRecoveryJournalPhase(rollback)
	}
	if rollback.Phase != "" && apply.Phase != "completed" {
		result.Status, result.Detail = "conflict", "rollback journal has no completed apply entry"
		return result
	}

	operation, completedStatus, sourceLabel := "apply", "applied", "reviewed candidate"
	replacement := bucketSyncReviewedReplacement{path: entry.Path, before: *entry.Local.Fingerprint, after: entry.Expected}
	journal, roots := apply, applyRoots
	if rollbackDir != "" && apply.Phase == "completed" {
		operation, completedStatus, sourceLabel = "rollback", "rolled_back", "original backup"
		replacement.before, replacement.after = replacement.after, replacement.before
		journal, roots = rollback, rollbackRoots
	}
	state, err := inspectBucketSyncRecoveryFile(ctx, roots, replacement, journal, sourceLabel)
	if err != nil {
		result.Status, result.Detail = "conflict", redactErrorText(fmt.Sprintf("%s: %v", operation, err))
		return result
	}
	switch {
	case state == "completed":
		result.Status = completedStatus
	case applyDir == "":
		result.Status = "not_started"
	default:
		result.Status = operation + "_" + state
		result.ResumeCommand = operation + "-review"
	}
	return result
}

func readBucketSyncRecoveryStatusJournal(dir string, index int, name string) (bucketSyncReviewFileJournal, error) {
	var journal bucketSyncReviewFileJournal
	if dir == "" {
		return journal, nil
	}
	err := readBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, index), &journal)
	if errors.Is(err, fs.ErrNotExist) {
		return bucketSyncReviewFileJournal{}, nil
	}
	if err != nil {
		return journal, err
	}
	if !validBucketUploadID(journal.ID) || bucketSyncReviewWorkPrefix+journal.ID == name {
		return journal, errors.New("invalid recovery file journal identity")
	}
	switch journal.Phase {
	case "preparing", "prepared", "completed":
		return journal, nil
	default:
		return journal, errors.New("invalid recovery file journal phase")
	}
}

func bucketSyncRecoveryJournalPhase(journal bucketSyncReviewFileJournal) string {
	if journal.Phase == "" {
		return "not_started"
	}
	return journal.Phase
}

func inspectBucketSyncRecoveryFile(ctx context.Context, roots bucketSyncReviewApplyRoots, replacement bucketSyncReviewedReplacement, journal bucketSyncReviewFileJournal, sourceLabel string) (string, error) {
	parent, name := path.Dir(replacement.path), path.Base(replacement.path)
	restore, err := openBucketSyncRecoveryParent(roots.restore, parent)
	if err != nil {
		return "", fmt.Errorf("inspect restore directory: %w", err)
	}
	if restore != nil {
		defer closeBucketResource(restore)
	}
	backup, err := openBucketSyncRecoveryParent(roots.backup, parent)
	if err != nil {
		return "", fmt.Errorf("inspect displaced-file directory: %w", err)
	}
	if backup != nil {
		defer closeBucketResource(backup)
	}
	file := bucketSyncReviewedFile{replacement: replacement, restore: restore, backup: backup, name: name}
	if journal.Phase == "completed" {
		return "completed", file.verifyCompleted(ctx)
	}

	if journal.ID != "" {
		file.workName = bucketSyncReviewWorkPrefix + journal.ID
		file.work, err = openBucketSyncRecoveryWork(restore, file.workName)
		if err != nil {
			return "", err
		}
		if file.work != nil {
			defer closeBucketResource(file.work)
		}
	}
	if journal.Phase == "prepared" {
		if file.work == nil {
			return "", errors.New("prepared recovery staging directory is missing")
		}
		if restore != nil && bucketSyncSameReviewFile(restore, name, file.work, "verified") {
			if backup == nil || !bucketSyncSameReviewFile(file.work, "replacement", backup, name) {
				return "", errors.New("swapped file lacks a matching displaced-file link")
			}
			return "swapped", file.verifyCompleted(ctx)
		}
		if !bucketSyncSameReviewFile(file.work, "replacement", file.work, "verified") {
			return "", errors.New("prepared staging files do not match")
		}
		if err := verifyBucketSyncReviewFingerprint(ctx, file.work, "replacement", replacement.after, "staged replacement"); err != nil {
			return "", err
		}
	}
	if err := file.verifyOriginal(ctx); err != nil {
		return "", err
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, roots.candidates, replacement.path, replacement.after, sourceLabel); err != nil {
		return "", err
	}
	if backup != nil {
		if _, err := backup.Lstat(name); err == nil {
			if journal.Phase != "prepared" || !bucketSyncSameReviewFile(restore, name, backup, name) {
				return "", errors.New("displaced-file path is occupied")
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "pending", nil
}

func openBucketSyncRecoveryParent(root *os.Root, relative string) (*os.Root, error) {
	if root == nil {
		return nil, nil
	}
	parent, err := openBucketSyncPullDirectory(root, relative, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return parent, err
}

func openBucketSyncRecoveryWork(restore *os.Root, name string) (*os.Root, error) {
	if restore == nil {
		return nil, nil
	}
	if _, err := restore.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	work, err := openArtifactTaskDirectory(restore, name)
	if err != nil {
		return nil, fmt.Errorf("inspect recovery staging directory: %w", err)
	}
	info, err := work.Stat(".")
	if err != nil || info.Mode().Perm()&0077 != 0 {
		_ = work.Close()
		return nil, errors.New("recovery staging directory must be private")
	}
	return work, nil
}
