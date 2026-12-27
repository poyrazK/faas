//go:build linux

package storage

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// copyFileMetadata gives f the owner and modification time of the file info
// describes, and a cache entry's mode: other daemons read the cache by group,
// and eviction orders entries by mtime. A VM's bind may have widened the
// original's mode for as long as it runs, so that mode is not copied.
func copyFileMetadata(f *os.File, info os.FileInfo) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if err := f.Chown(int(st.Uid), int(st.Gid)); err != nil {
			return err
		}
	}
	if err := f.Chmod(cacheEntryMode); err != nil {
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
	swapGate.Lock()
	defer swapGate.Unlock()
	// The cache lock keeps this process's installs and evictions out between the
	// checks and the swap. The check after the swap covers other processes.
	c.cache.mu.Lock()
	defer c.cache.mu.Unlock()
	if !c.targetIsOriginal() {
		return false, nil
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

// identity is the clone's fileIdentity once it is swapped in.
func (c *shareClone) identity() (string, error) {
	var st unix.Stat_t
	if err := unix.Stat(c.path, &st); err != nil {
		return "", err
	}
	return identityString(c.target, uint64(st.Dev), st.Ino), nil //nolint:unconvert // Dev's width differs by architecture.
}

func (c *shareClone) targetIsOriginal() bool {
	now, err := os.Lstat(c.target)
	return err == nil && os.SameFile(now, c.orig)
}

// markOriginal marks the original when a pass had nothing to swap in. It
// reports false when the path no longer names the original.
func (c *shareClone) markOriginal(level int) bool {
	c.cache.mu.Lock()
	defer c.cache.mu.Unlock()
	if !c.targetIsOriginal() {
		return false
	}
	setMemorySharedMarker(c.target, level)
	return true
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
