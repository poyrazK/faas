//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func probeBucketSyncRestorePool(parent *os.Root) (uint64, uint64, error) {
	sample, err := sampleBucketSyncFilesystem(parent, false)
	return sample.pool, sample.available, err
}

func probeBucketSyncFilesystem(parent *os.Root) (bucketSyncFilesystemSample, error) {
	return sampleBucketSyncFilesystem(parent, true)
}

func sampleBucketSyncFilesystem(parent *os.Root, measureReserve bool) (bucketSyncFilesystemSample, error) {
	dir, err := parent.Open(".")
	if err != nil {
		return bucketSyncFilesystemSample{}, fmt.Errorf("open directory for space check: %w", err)
	}
	defer closeBucketResource(dir)
	var info unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &info); err != nil {
		return bucketSyncFilesystemSample{}, fmt.Errorf("identify destination filesystem: %w", err)
	}
	var space unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &space); err != nil {
		return bucketSyncFilesystemSample{}, fmt.Errorf("read available filesystem space: %w", err)
	}
	blockBytes := bucketSyncFilesystemBlockBytes(space)
	if blockBytes == 0 || uint64(space.Bavail) > math.MaxUint64/blockBytes {
		return bucketSyncFilesystemSample{}, errors.New("filesystem returned invalid available space")
	}
	device := uint64(info.Dev)
	pool, err := bucketSyncFilesystemPool(device, space)
	if err != nil {
		return bucketSyncFilesystemSample{}, err
	}
	sample := bucketSyncFilesystemSample{device: device, pool: pool, available: uint64(space.Bavail) * blockBytes}
	if measureReserve {
		measureBucketSyncVolumeReserve(dir, &sample)
	}
	return sample, nil
}

func bucketSyncCreateFileBlocked(parent *os.Root) bool {
	return bucketSyncAccessBlocked(parent, ".", bucketSyncCreateFileAccess)
}

func bucketSyncCreateDirectoryBlocked(parent *os.Root) bool {
	return bucketSyncAccessBlocked(parent, ".", bucketSyncCreateDirectoryAccess)
}

func bucketSyncAccessBlocked(parent *os.Root, name string, mode uint32) bool {
	// Check effective access through the opened directory, which may permit
	// creating or removing entries without permitting directory reads.
	dir, err := parent.OpenFile(".", bucketSyncDirectorySearchFlags, 0)
	if err == nil {
		defer closeBucketResource(dir)
		err = unix.Faccessat(int(dir.Fd()), name, mode, unix.AT_EACCESS|unix.AT_SYMLINK_NOFOLLOW)
	}
	return errors.Is(err, os.ErrPermission) || errors.Is(err, unix.EROFS)
}

func estimateBucketSyncReclaimableStage(parent *os.Root, stage string) bucketSyncReclaimableStage {
	info, err := inspectBucketSyncPullStage(parent, stage)
	if err != nil {
		return bucketSyncReclaimableStage{}
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || stat.Uid != uint32(os.Geteuid()) || stat.Blocks <= 0 || uint64(stat.Blocks) > math.MaxUint64/512 {
		return bucketSyncReclaimableStage{}
	}
	if bucketSyncStageRemovalBlocker(parent, stage, info) != "" {
		return bucketSyncReclaimableStage{}
	}
	bytes := bucketSyncStagePrivateBytes(parent, stage, info, uint64(stat.Blocks)*512)
	if bytes == 0 {
		return bucketSyncReclaimableStage{}
	}
	return bucketSyncReclaimableStage{
		name: stage, info: info,
		identity: [2]uint64{uint64(stat.Dev), uint64(stat.Ino)},
		bytes:    bytes,
	}
}

func sameBucketSyncStage(before, after os.FileInfo) bool {
	if before == nil || after == nil || !os.SameFile(before, after) ||
		before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return false
	}
	a, aOK := before.Sys().(*syscall.Stat_t)
	b, bOK := after.Sys().(*syscall.Stat_t)
	return aOK && bOK && a.Nlink == b.Nlink && bucketSyncStageChangeTime(a) == bucketSyncStageChangeTime(b)
}
