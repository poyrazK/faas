package main

import (
	"context"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func bucketSyncFilesystemPool(device uint64, _ unix.Statfs_t) (uint64, error) {
	return device, nil
}

func probeBucketSyncPoolAvailable(context.Context, uint64) (uint64, error) {
	return 0, errors.New("container capacity is unavailable for this filesystem")
}

func measureBucketSyncVolumeReserve(*os.File, *bucketSyncFilesystemSample) {}

func bucketSyncStagePrivateBytes(_ *os.Root, _ string, _ os.FileInfo, allocated uint64) uint64 {
	return allocated
}

func bucketSyncFilesystemBlockBytes(space unix.Statfs_t) uint64 {
	// On Linux the reported block counts use the fragment size when present.
	if space.Frsize > 0 {
		return uint64(space.Frsize)
	}
	if space.Bsize > 0 {
		return uint64(space.Bsize)
	}
	return 0
}

func bucketSyncStageChangeTime(stat *syscall.Stat_t) syscall.Timespec {
	return stat.Ctim
}
