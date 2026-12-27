//go:build linux

package storage

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// copyFileMetadata gives f the owner, mode and modification time of the file
// info describes: other daemons read the cache by group, and eviction orders
// entries by mtime.
func copyFileMetadata(f *os.File, info os.FileInfo) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := f.Chown(int(st.Uid), int(st.Gid)); err != nil {
			return err
		}
	}
	if err := f.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	return os.Chtimes(f.Name(), info.ModTime(), info.ModTime())
}

// publish swaps the clone with the original in one step. It reports false,
// with the path as it was, when the original was evicted or replaced since it
// was cloned: a plain rename would bring an evicted entry back.
func (c *shareClone) publish() (bool, error) {
	if err := c.sync(); err != nil {
		return false, err
	}
	if err := exchangeFiles(c.path, c.target); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return false, nil
		}
		return false, fmt.Errorf("storage: swap in shared clone: %w", err)
	}
	if old, err := os.Lstat(c.path); err == nil && os.SameFile(old, c.orig) {
		return true, nil
	}
	if err := exchangeFiles(c.path, c.target); err != nil && !errors.Is(err, unix.ENOENT) {
		return false, fmt.Errorf("storage: restore replaced file: %w", err)
	}
	return false, nil
}

func (c *shareClone) sync() error {
	f, err := os.Open(c.path) //nolint:forbidigo // the clone this pass created.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // removed with its evicted entry; the swap reports it
		}
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func exchangeFiles(a, b string) error {
	return unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE)
}
