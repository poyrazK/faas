package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// keepTmpOnImageDisk reports whether root is a sandbox session's own image,
// whose /tmp stays an ordinary directory of that image (ADR-20261025111339
// amendment 1). It then makes sure the directory exists and every user can
// write to it, because sessions set TMPDIR=/tmp.
//
// Both files it looks for are the platform's: imaged writes the full-rootfs
// marker and vmmd the session manifest. Anything else at /tmp than a
// directory, such as an image's symlink, is an error, and the caller mounts
// its tmpfs.
func keepTmpOnImageDisk(root string) (bool, error) {
	for _, name := range []string{sandboxManifestRelativePath, api.FullRootfsMarkerPath} {
		if _, err := os.Lstat(filepath.Join(root, name)); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, fmt.Errorf("inspect %s: %w", name, err)
		}
	}
	tmp := filepath.Join(root, "tmp")
	info, err := os.Lstat(tmp)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return false, fmt.Errorf("create %s: %w", tmp, err)
		}
	case err != nil:
		return false, fmt.Errorf("inspect %s: %w", tmp, err)
	case !info.IsDir():
		return false, fmt.Errorf("%s in the image is not a directory (%s)", tmp, info.Mode().Type())
	}
	if err := os.Chmod(tmp, os.ModeSticky|0o777); err != nil {
		return false, fmt.Errorf("make %s writable: %w", tmp, err)
	}
	return true, nil
}
