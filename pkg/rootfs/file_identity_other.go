//go:build !unix

package rootfs

import "io/fs"

// hardLinkKey reports no hard links where the platform gives no inode; each
// link is then tallied as its own file, which only overstates the tree.
func hardLinkKey(fs.FileInfo) (fileIdentity, bool) { return fileIdentity{}, false }
