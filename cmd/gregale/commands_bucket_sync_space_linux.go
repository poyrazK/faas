package main

import (
	"syscall"

	"golang.org/x/sys/unix"
)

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
