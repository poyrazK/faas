//go:build unix

package fcvm

import "golang.org/x/sys/unix"

// freeDiskBytes is the space an unprivileged writer has left on the
// filesystem that holds dir, or will hold it once it is made.
func freeDiskBytes(dir string) (int64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(nearestDir(dir), &fs); err != nil {
		return 0, err
	}
	return int64(fs.Bavail) * int64(fs.Bsize), nil //nolint:gosec,unconvert // G115: a filesystem's block count; Bsize's type differs by OS.
}
