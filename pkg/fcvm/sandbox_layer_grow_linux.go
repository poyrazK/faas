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
	if err := unix.Ftruncate(int(f.Fd()), size); err != nil {
		return false, err
	}
	return true, nil
}
