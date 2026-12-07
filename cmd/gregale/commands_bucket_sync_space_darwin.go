package main

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func bucketSyncFilesystemBlockBytes(space unix.Statfs_t) uint64 {
	return uint64(space.Bsize)
}

func bucketSyncStageChangeTime(stat *syscall.Stat_t) syscall.Timespec {
	return stat.Ctimespec
}
