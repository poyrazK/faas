//go:build !unix

package rootfs

import "time"

// setEntryTime does nothing: only Unix hosts build root filesystems.
func setEntryTime(string, time.Time) error { return nil }
