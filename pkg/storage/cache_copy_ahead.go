// adr: 20261218142233 — a new tool version's capture is copied to the other
// agent nodes before a call lands on them.
package storage

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"
)

// aheadFillWait bounds how long a read of a key waits for a copy-ahead of
// it before it fetches the key itself: a stuck copy never holds up a wake
// for long.
const aheadFillWait = 15 * time.Second

// CopyAhead fills this node's cache with key's bytes before anything reads
// them and reports whether it had to fetch them: false for a key the node
// holds already. The fill is durable and outlives ctx; a read of key while
// it runs waits for it instead of fetching the same bytes again.
func CopyAhead(ctx context.Context, root StorageBackend, key string) (bool, error) {
	cache, rel, err := CacheBackendForKey(root, key)
	if err != nil {
		return false, fmt.Errorf("storage: copy ahead %q: %w", key, err)
	}
	if cache == nil {
		return false, nil // the route is local: nothing to copy.
	}
	return cache.copyAhead(ctx, rel)
}

func (c *LocalCacheBackend) copyAhead(ctx context.Context, key string) (bool, error) {
	if err := validateKey(key); err != nil {
		return false, err
	}
	if cached, ok := c.openCache(key); ok {
		return false, cached.Close()
	}
	if _, ok := c.localPathWithoutTouch(key); ok {
		return false, nil
	}
	parentKey := c.parentKey(key)
	fill := c.joinFill(ctx, key, func(ctx context.Context) error {
		rc, err := c.fetchFromParent(WithDurableCacheFill(ctx), key, parentKey, false)
		if err != nil {
			return err
		}
		return rc.Close()
	})
	select {
	case <-fill.done:
		return true, fill.err
	case <-ctx.Done():
		return true, fmt.Errorf("storage: copy ahead %q: %w", key, ctx.Err())
	}
}

// openAheadFill serves a cache miss of key from a copy-ahead in flight. It
// reports false when there is none, or when the copy failed or took longer
// than wait: the caller then reads the parent itself.
func (c *LocalCacheBackend) openAheadFill(ctx context.Context, key string, wait time.Duration) (io.ReadCloser, bool) {
	c.fillsMu.Lock()
	fill := c.fills[key]
	c.fillsMu.Unlock()
	if fill == nil {
		return nil, false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-fill.done:
	case <-ctx.Done():
		return nil, false
	case <-timer.C:
		slog.Default().Warn("storage cache: copy ahead is slow; reading the store", "key", key,
			"running_ms", time.Since(fill.started).Milliseconds())
		return nil, false
	}
	if fill.err != nil {
		return nil, false
	}
	return c.openCache(key)
}
