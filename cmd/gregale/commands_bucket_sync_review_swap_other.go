//go:build !darwin && !linux

package main

import "errors"

const bucketSyncReviewSwapSupported = false

func swapBucketSyncReviewFiles(int, string, int, string) error {
	return errors.New("atomic recovery replacement requires macOS or Linux")
}

func linkBucketSyncReviewBackup(int, string, int, string) error {
	return errors.New("atomic recovery replacement requires macOS or Linux")
}
