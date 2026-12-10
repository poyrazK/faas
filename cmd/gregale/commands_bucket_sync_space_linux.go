package main

import (
	"context"
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	bucketSyncDirectorySearchFlags  = unix.O_PATH | unix.O_DIRECTORY
	bucketSyncCreateFileAccess      = unix.W_OK | unix.X_OK
	bucketSyncCreateDirectoryAccess = bucketSyncCreateFileAccess
)

func bucketSyncFilesystemPool(device uint64, _ unix.Statfs_t) (uint64, error) {
	return device, nil
}

func probeBucketSyncPoolAvailable(context.Context, uint64) (uint64, error) {
	return 0, errors.New("container capacity is unavailable for this filesystem")
}

func measureBucketSyncVolumeReserve(*os.File, *bucketSyncFilesystemSample) {}

func bucketSyncStageRemovalBlocked(parent *os.Root, name string, info os.FileInfo) bool {
	return bucketSyncStageLinkBlocked(parent, name, info)
}

func bucketSyncStageUnlinkBlocked(parent *os.Root, _ string) bool {
	if bucketSyncCreateFileBlocked(parent) {
		return true
	}
	// An append-only directory allows new entries but prevents unlinking.
	info, err := parent.Stat(".")
	return err == nil && bucketSyncStageRemovalBlocked(parent, ".", info)
}

func bucketSyncStageLinkBlocked(parent *os.Root, name string, info os.FileInfo) bool {
	dir, err := parent.OpenFile(".", bucketSyncDirectorySearchFlags, 0)
	if err != nil {
		return false
	}
	defer closeBucketResource(dir)
	var stat unix.Statx_t
	if err := unix.Statx(int(dir.Fd()), name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS, &stat); err != nil {
		// Older kernels and some filesystems do not expose these flags.
		return false
	}
	before, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Mask&unix.STATX_INO == 0 || stat.Ino != before.Ino ||
		unix.Mkdev(stat.Dev_major, stat.Dev_minor) != uint64(before.Dev) {
		return false
	}
	return stat.Attributes&stat.Attributes_mask&(unix.STATX_ATTR_IMMUTABLE|unix.STATX_ATTR_APPEND) != 0
}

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
