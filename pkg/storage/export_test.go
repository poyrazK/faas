package storage

import (
	"context"
	"io"
	"os"
	"time"
)

// SetSyncFileForTest replaces the fsync that makes a cache fill durable.
func (c *LocalCacheBackend) SetSyncFileForTest(sync func(*os.File) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.syncFile = sync
}

// SetDiskSpaceForTest replaces the cache filesystem's free/total probe.
func (c *LocalCacheBackend) SetDiskSpaceForTest(space func(string) (free, total int64, err error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.diskSpace = space
}

// SetDetachedFillTimeoutForTest bounds each background fill of an immutable key.
func (c *LocalCacheBackend) SetDetachedFillTimeoutForTest(d time.Duration) {
	c.fillsMu.Lock()
	defer c.fillsMu.Unlock()
	c.detachedFillTimeout = d
}

// OpenAheadFill is a read's wait for a copy-ahead in flight.
func OpenAheadFill(ctx context.Context, c *LocalCacheBackend, key string, stall time.Duration) (io.ReadCloser, bool) {
	return c.openAheadFill(ctx, key, stall)
}
