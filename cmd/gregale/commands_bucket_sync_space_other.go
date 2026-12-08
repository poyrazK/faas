//go:build !darwin && !linux

package main

import (
	"context"
	"errors"
	"os"
)

func probeBucketSyncPoolAvailable(context.Context, uint64) (uint64, error) {
	return 0, errors.New("filesystem space checks are unavailable on this platform")
}

func probeBucketSyncFilesystem(*os.Root) (bucketSyncFilesystemSample, error) {
	return bucketSyncFilesystemSample{}, errors.New("filesystem space checks are unavailable on this platform")
}

func probeBucketSyncRestorePool(parent *os.Root) (uint64, uint64, error) {
	_, err := probeBucketSyncFilesystem(parent)
	return 0, 0, err
}

func estimateBucketSyncReclaimableStage(*os.Root, string) bucketSyncReclaimableStage {
	return bucketSyncReclaimableStage{}
}

func bucketSyncStageRemovalBlocked(*os.Root, string, os.FileInfo) bool {
	return false
}

func bucketSyncStageLinkBlocked(*os.Root, string, os.FileInfo) bool {
	return false
}

func bucketSyncStageUnlinkBlocked(*os.Root, string) bool {
	return false
}

func bucketSyncCreateFileBlocked(*os.Root) bool {
	return false
}

func bucketSyncCreateDirectoryBlocked(*os.Root) bool {
	return false
}

func sameBucketSyncStage(os.FileInfo, os.FileInfo) bool {
	return false
}
