package main

import (
	"os"
	"path"
	"path/filepath"
	"strings"
)

// appCopyFallbackDest is the file an exec fallback for `app cp` writes: a
// shell redirect into a directory fails, so a directory destination gets
// the remote file's name (prod hunt r84).
func appCopyFallbackDest(local, remote string) string {
	if info, err := os.Stat(local); (err == nil && info.IsDir()) || strings.HasSuffix(local, "/") {
		return filepath.Join(local, path.Base(remote))
	}
	return local
}
