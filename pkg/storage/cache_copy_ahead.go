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

// aheadFillStall is how long a copy-ahead may write nothing before a read
// waiting for it fetches the key itself. While the copy moves, waiting for
// it is quicker than starting over beside it.
const aheadFillStall = 10 * time.Second

// CopyAhead fills this node's cache with key's bytes before anything reads
// them and reports whether it had to fetch them: false for a key the node
// holds already. The fill is durable and ends with ctx; a read of key while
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
	// Not ctx: the caller's slot covers the fill until it has really ended.
	<-fill.done
	return true, fill.err
}

// openAheadFill serves a cache miss of key from a copy-ahead in flight. It
// reports false when there is none, or when the copy failed or wrote nothing
// for stall: the caller then reads the parent itself.
func (c *LocalCacheBackend) openAheadFill(ctx context.Context, key string, stall time.Duration) (io.ReadCloser, bool) {
	c.fillsMu.Lock()
	fill := c.fills[key]
	c.fillsMu.Unlock()
	if fill == nil {
		return nil, false
	}
	tick := time.NewTicker(max(stall/10, time.Millisecond))
	defer tick.Stop()
	last, moved := fill.state(), time.Now()
	for {
		select {
		case <-fill.done:
			if fill.err != nil {
				return nil, false
			}
			return c.openCache(key)
		case <-ctx.Done():
			return nil, false
		case <-tick.C:
			if now := fill.state(); now != last {
				last, moved = now, time.Now()
			}
			if time.Since(moved) < stall {
				continue
			}
			// An installed copy has no spool left to look at.
			if cached, ok := c.openCache(key); ok {
				return cached, true
			}
			slog.Default().Warn("storage cache: copy ahead is stuck; reading the store", "key", key,
				"running_ms", time.Since(fill.started).Milliseconds())
			return nil, false
		}
	}
}
