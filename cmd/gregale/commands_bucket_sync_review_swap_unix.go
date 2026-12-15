//go:build darwin || linux

package main

import "golang.org/x/sys/unix"

const bucketSyncReviewSwapSupported = true

func linkBucketSyncReviewBackup(from int, fromName string, to int, toName string) error {
	return unix.Linkat(from, fromName, to, toName, 0)
}
