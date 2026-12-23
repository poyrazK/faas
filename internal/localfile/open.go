// Package localfile validates local files supplied to a command.
package localfile

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// OpenRegular opens a regular file without following a final-component symlink.
// The nonblocking open protects against a replacement with a named pipe.
// Symlinks in parent directories are allowed.
func OpenRegular(path string) (*os.File, error) {
	absIn, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("could not absolutize %q: %w", path, err)
	}
	preInfo, err := os.Lstat(absIn)
	if err != nil {
		return nil, err
	}
	if preInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to follow symlink at %q", path)
	}
	if !preInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file %q (mode %s)", path, preInfo.Mode())
	}
	f, err := os.OpenFile(absIn, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	postInfo, err := os.Lstat(absIn)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(preInfo, opened) || !os.SameFile(opened, postInfo) {
		_ = f.Close()
		return nil, fmt.Errorf("refusing changed or non-regular file %q", path)
	}
	return f, nil
}
