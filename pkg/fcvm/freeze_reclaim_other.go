//go:build !linux

package fcvm

import (
	"context"
	"os"
	"strconv"
	"time"
)

// writeMemoryReclaim writes the request; only Linux has memory.reclaim, so
// other platforms reach it only through unit tests with a fake cgroup tree.
func writeMemoryReclaim(ctx context.Context, path string, n int64, timeout time.Duration) error {
	return writeWithDeadline(ctx, path, strconv.FormatInt(n, 10), timeout)
}

// writeWithDeadline writes payload; tests use a fake file tree.
func writeWithDeadline(_ context.Context, path, payload string, _ time.Duration) error {
	return os.WriteFile(path, []byte(payload), 0o644)
}
