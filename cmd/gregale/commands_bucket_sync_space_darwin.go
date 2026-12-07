package main

import "golang.org/x/sys/unix"

func bucketSyncFilesystemBlockBytes(space unix.Statfs_t) uint64 {
	return uint64(space.Bsize)
}
