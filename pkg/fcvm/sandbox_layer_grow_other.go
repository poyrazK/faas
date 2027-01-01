//go:build !linux

package fcvm

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// growDiskBackedFile extends path to size when it is a shorter regular
// file, and reports whether it did; it refuses with ErrSandboxDiskLow while
// the file's filesystem has less than minFree bytes free. Off Linux (tests
// only) there is no tmpfs to refuse.
func growDiskBackedFile(path string, size, minFree int64) (bool, error) {
	//nolint:forbidigo // a test's staging directory
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() >= size {
		return false, nil
	}
	if err := checkDiskBackedFloor(path, minFree); err != nil {
		return false, err
	}
	//nolint:forbidigo // a test's staging directory
	return true, os.Truncate(path, size)
}

// checkDiskBackedFloor refuses with ErrSandboxDiskLow while path's
// filesystem has less than minFree bytes free (0: no floor).
func checkDiskBackedFloor(path string, minFree int64) error {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return err
	}
	if free := int64(fs.Bavail) * int64(fs.Bsize); minFree > 0 && free < minFree {
		return fmt.Errorf("%w: %d bytes free, floor %d", ErrSandboxDiskLow, free, minFree)
	}
	return nil
}
