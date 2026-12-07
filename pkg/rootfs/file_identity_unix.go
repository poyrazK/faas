//go:build unix

package rootfs

import (
	"io/fs"
	"syscall"
)

// hardLinkKey names the inode behind a regular file that has more than one
// link, so a staged tree's hard links are tallied as one file (mkfs.ext4 -d
// keeps them as one inode). ok is false for a file with a single link.
func hardLinkKey(info fs.FileInfo) (key fileIdentity, ok bool) {
	st, isStat := info.Sys().(*syscall.Stat_t)
	if !isStat || st.Nlink < 2 {
		return fileIdentity{}, false
	}
	// Dev is int32 on darwin and uint64 on Linux.
	return fileIdentity{dev: uint64(st.Dev), ino: st.Ino}, true
}
