//go:build !darwin && !linux

package main

import (
	"errors"
	"os"
)

func probeBucketSyncFilesystem(*os.Root) (uint64, uint64, error) {
	return 0, 0, errors.New("filesystem space checks are unavailable on this platform")
}

func probeBucketSyncRestorePool(parent *os.Root) (uint64, uint64, error) {
	return probeBucketSyncFilesystem(parent)
}

func estimateBucketSyncReclaimableStage(*os.Root, string) bucketSyncReclaimableStage {
	return bucketSyncReclaimableStage{}
}

func sameBucketSyncStage(os.FileInfo, os.FileInfo) bool {
	return false
}
