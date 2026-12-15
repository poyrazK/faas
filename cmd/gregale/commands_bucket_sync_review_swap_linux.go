package main

import "golang.org/x/sys/unix"

func swapBucketSyncReviewFiles(from int, fromName string, to int, toName string) error {
	return unix.Renameat2(from, fromName, to, toName, unix.RENAME_EXCHANGE)
}
