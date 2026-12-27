//go:build linux

package fcvm

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// growDiskBackedFile extends path to size when it is a shorter regular file
// not on tmpfs or ramfs, and reports whether it did. It never follows a
// symlink, and refuses with ErrSandboxDiskLow while the file's filesystem
// has less than minFree bytes free.
func growDiskBackedFile(path string, size, minFree int64) (bool, error) {
	//nolint:forbidigo // vmmd's own staged drive in the jail it built
	f, err := os.OpenFile(path, os.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Size >= size {
		return false, nil
	}
	onDisk, err := diskBackedAboveFloor(f, minFree)
	if err != nil || !onDisk {
		return false, err
	}
	if err := unix.Ftruncate(int(f.Fd()), size); err != nil {
		return false, err
	}
	return true, nil
}

// checkDiskBackedFloor applies growDiskBackedFile's floor to path alone. A
// file on tmpfs or ramfs passes.
func checkDiskBackedFloor(path string, minFree int64) error {
	//nolint:forbidigo // vmmd's own staged drive in the jail it built
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = diskBackedAboveFloor(f, minFree)
	return err
}

// diskBackedAboveFloor reports whether f is on a real disk, and refuses with
// ErrSandboxDiskLow while that disk has less than minFree bytes free.
func diskBackedAboveFloor(f *os.File, minFree int64) (bool, error) {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return false, err
	}
	if fs.Type == unix.TMPFS_MAGIC || fs.Type == unix.RAMFS_MAGIC {
		return false, nil
	}
	if free := int64(fs.Bavail) * fs.Bsize; minFree > 0 && free < minFree {
		return false, fmt.Errorf("%w: %d bytes free, floor %d", ErrSandboxDiskLow, free, minFree)
	}
	return true, nil
}
