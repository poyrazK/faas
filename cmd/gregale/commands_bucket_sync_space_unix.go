//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

func probeBucketSyncFilesystem(parent *os.Root) (device uint64, available uint64, err error) {
	dir, err := parent.Open(".")
	if err != nil {
		return 0, 0, fmt.Errorf("open directory for space check: %w", err)
	}
	defer dir.Close()
	var info unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &info); err != nil {
		return 0, 0, fmt.Errorf("identify destination filesystem: %w", err)
	}
	var space unix.Statfs_t
	if err := unix.Fstatfs(int(dir.Fd()), &space); err != nil {
		return 0, 0, fmt.Errorf("read available filesystem space: %w", err)
	}
	blockBytes := bucketSyncFilesystemBlockBytes(space)
	if blockBytes == 0 || uint64(space.Bavail) > math.MaxUint64/blockBytes {
		return 0, 0, errors.New("filesystem returned invalid available space")
	}
	return uint64(info.Dev), uint64(space.Bavail) * blockBytes, nil
}
