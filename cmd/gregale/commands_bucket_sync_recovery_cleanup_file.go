package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
)

func cleanBucketSyncRecoveryWork(ctx context.Context, roots bucketSyncRecoveryCleanupRoots, entry bucketSyncCandidateReviewEntry, rolledBack, confirm, locked bool, result *bucketSyncRecoveryCleanupEntry) {
	status, err := removeBucketSyncRecoveryWork(ctx, roots, entry, rolledBack, confirm, locked, result)
	result.Status = status
	if err != nil {
		result.Detail = redactErrorText(err.Error())
	}
}

func removeBucketSyncRecoveryWork(ctx context.Context, roots bucketSyncRecoveryCleanupRoots, entry bucketSyncCandidateReviewEntry, rolledBack, confirm, locked bool, result *bucketSyncRecoveryCleanupEntry) (string, error) {
	parent, name := path.Dir(entry.Path), path.Base(entry.Path)
	restore, err := openBucketSyncRecoveryParent(roots.restore, parent)
	if err != nil {
		return "conflict", fmt.Errorf("inspect restore directory: %w", err)
	}
	if restore != nil {
		defer closeBucketResource(restore)
	}
	workName := path.Base(result.StagingDirectory)
	work, err := openBucketSyncRecoveryWork(restore, workName)
	if err != nil {
		return "conflict", err
	}
	if work == nil {
		return "clean", nil
	}
	defer closeBucketResource(work)
	links, err := bucketSyncRecoveryWorkLinks(work)
	if err != nil {
		return "conflict", err
	}

	backup, err := openBucketSyncRecoveryParent(roots.backup, parent)
	if err != nil {
		return "conflict", fmt.Errorf("inspect backup directory: %w", err)
	}
	if backup != nil {
		defer closeBucketResource(backup)
	}
	original := *entry.Local.Fingerprint
	restoreExpected := entry.Expected
	installed, displaced := restore, backup
	directories := []*os.Root{restore, backup, work}
	if rolledBack {
		preserve, err := openBucketSyncRecoveryParent(roots.preserve, parent)
		if err != nil {
			return "conflict", fmt.Errorf("inspect preserve directory: %w", err)
		}
		if preserve != nil {
			defer closeBucketResource(preserve)
		}
		if err := verifyBucketSyncReviewFingerprint(ctx, preserve, name, entry.Expected, "preserved replacement"); err != nil {
			return "conflict", err
		}
		restoreExpected = original
		directories = append(directories, preserve)
		if result.Operation == "rollback" {
			displaced = preserve
		} else {
			// A completed rollback moved the applied inode to the preserve
			// directory. An earlier apply's verified link can use it there.
			installed = preserve
		}
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, restore, name, restoreExpected, "restored file"); err != nil {
		return "conflict", err
	}
	if err := verifyBucketSyncReviewFingerprint(ctx, backup, name, original, "original backup"); err != nil {
		return "conflict", err
	}
	matches := func(link string) bool {
		witness := installed
		if link == "replacement" {
			witness = displaced
		}
		return bucketSyncSameReviewFile(work, link, witness, name)
	}
	for _, link := range links {
		if !matches(link) {
			return "conflict", fmt.Errorf("staging link %q has no matching recovery file", link)
		}
	}
	if !bucketSyncCleanupDirectoriesMatch(directories) {
		return "conflict", errors.New("a recovery directory changed during cleanup inspection")
	}
	result.Links = links
	if !confirm {
		return "eligible", nil
	}
	if !locked {
		return "failed", errors.New("recovery target lock is missing")
	}
	for _, link := range links {
		if err := ctx.Err(); err != nil {
			return "failed", err
		}
		if !bucketSyncCleanupDirectoriesMatch(directories) || !matches(link) {
			return "conflict", fmt.Errorf("staging link %q or its recovery file changed during cleanup", link)
		}
		if err := work.Remove(link); err != nil {
			return "failed", fmt.Errorf("remove staging link %q: %w", link, err)
		}
		result.RemovedLinks = append(result.RemovedLinks, link)
	}
	if err := syncBucketSyncPullDirectory(work); err != nil {
		return "failed", err
	}
	if err := ctx.Err(); err != nil {
		return "failed", err
	}
	if !bucketSyncCleanupDirectoriesMatch(directories) {
		return "conflict", errors.New("a recovery directory changed during cleanup")
	}
	if err := restore.Remove(workName); err != nil {
		return "failed", fmt.Errorf("remove empty staging directory: %w", err)
	}
	if err := syncBucketSyncPullDirectory(restore); err != nil {
		return "failed", err
	}
	return "cleaned", nil
}

func bucketSyncRecoveryWorkLinks(work *os.Root) ([]string, error) {
	dir, err := work.Open(".")
	if err != nil {
		return nil, err
	}
	defer closeBucketResource(dir)
	entries, err := dir.ReadDir(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	links := make([]string, 0, len(entries))
	for _, entry := range entries {
		switch entry.Name() {
		case "replacement", "verified":
			links = append(links, entry.Name())
		default:
			return nil, fmt.Errorf("staging directory contains unrecognized file %q", entry.Name())
		}
	}
	sort.Strings(links)
	return links, nil
}

func bucketSyncCleanupDirectoriesMatch(directories []*os.Root) bool {
	for _, root := range directories {
		opened, openErr := root.Stat(".")
		current, statErr := os.Lstat(root.Name())
		if openErr != nil || statErr != nil || !current.IsDir() || !os.SameFile(opened, current) {
			return false
		}
	}
	return true
}
