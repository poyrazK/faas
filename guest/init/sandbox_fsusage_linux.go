//go:build linux

package main

// fs_usage (ADR-20261214155209 §2): how full the filesystem holding
// /workspace is, for a session's live stats.

import (
	"fmt"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxFsUsage reads path's filesystem as an unprivileged writer sees it:
// the size excludes root's reserved blocks, and used is what is gone of it.
func sandboxFsUsage(path string) (sandboxproto.FsUsageResult, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return sandboxproto.FsUsageResult{}, fmt.Errorf("statfs %s: %w", path, err)
	}
	return fsUsageFrom(uint64(st.Frsize), st.Blocks, st.Bfree, st.Bavail), nil
}
