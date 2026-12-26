//go:build !linux

package agentrunproto

import (
	"io/fs"
	"os"
	"path"
)

// Only guest-init takes checkpoints, on Linux; elsewhere this serves tests.

func inodeAndChange(info fs.FileInfo) (ino, change int64) { return 0, info.ModTime().UnixNano() }

func lstatIn(_ *os.File, root *os.Root, dir, child string) (fs.FileInfo, error) {
	return root.Lstat(path.Join(dir, child))
}
