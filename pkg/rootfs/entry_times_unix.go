//go:build unix

package rootfs

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// setEntryTime sets path's times and never follows a symlink at path: an
// image's link targets are guest-side strings that can name host files.
func setEntryTime(path string, at time.Time) error {
	ts, err := unix.TimeToTimespec(at)
	if err != nil {
		return fmt.Errorf("rootfs: modification time of %s: %w", path, err)
	}
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, path, []unix.Timespec{ts, ts}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("rootfs: set modification time of %s: %w", path, err)
	}
	return nil
}
