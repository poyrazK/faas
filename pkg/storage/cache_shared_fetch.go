package storage

// Concurrent misses of one snapshot capture object share a single download.
//
// A burst of sandboxes copied from one parent restores the same capture many
// times at once. On a node that did not hold it, every start fetched and
// installed every object itself (production-us, 2026-12-30: 13 starts of
// 13-15 s each, for about 80 MB). The first caller now fetches under its own
// context, as before, and the others wait for it and open what it left.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"
)

// sharedFetchID names one shared download. Callers that need the entry
// installed when Get returns (WithDurableCacheFill, or no mark) never wait on
// one whose entry is installed later.
type sharedFetchID struct {
	key      string
	deferred bool
}

// sharedFetchKey reports whether concurrent misses of key share a download:
// only a capture's objects, whose bytes never change under their key.
func sharedFetchKey(key string) bool {
	return cacheEvictionGroup(key) != key
}

// fetchShared serves a miss of key by leading its download or by waiting for
// the caller that does.
func (c *LocalCacheBackend) fetchShared(ctx context.Context, key, parentKey string) (io.ReadCloser, error) {
	id := sharedFetchID{key: key, deferred: deferredCacheDurability(ctx)}
	for {
		fill, leads := c.joinSharedFetch(id)
		if leads {
			return c.leadSharedFetch(ctx, id, fill, parentKey)
		}
		switch fill.wait(ctx, aheadFillStall) {
		case fillCallerGone:
			return nil, fmt.Errorf("storage: cache: get %q: waiting for a shared download: %w", key, ctx.Err())
		case fillStuck:
			slog.Default().Warn("storage cache: shared download is stuck; reading the store", "key", key,
				"running_ms", time.Since(fill.started).Milliseconds())
			return c.fetchFromParent(ctx, key, parentKey, false)
		}
		if fill.abandoned {
			continue // its caller gave up, which says nothing about the store.
		}
		if errors.Is(fill.err, ErrNotFound) {
			return nil, fill.err
		}
		if fill.err == nil {
			if cached, ok := c.openCache(key); ok {
				return cached, nil
			}
		}
		// The download failed, or left no entry (over the budget).
		return c.fetchFromParent(ctx, key, parentKey, false)
	}
}

// joinSharedFetch returns id's download in flight, or a new one the caller
// must lead.
func (c *LocalCacheBackend) joinSharedFetch(id sharedFetchID) (fill *detachedFill, leads bool) {
	c.fillsMu.Lock()
	defer c.fillsMu.Unlock()
	if fill := c.sharedFetches[id]; fill != nil {
		return fill, false
	}
	if c.sharedFetches == nil {
		c.sharedFetches = map[sharedFetchID]*detachedFill{}
	}
	fill = &detachedFill{done: make(chan struct{}), started: time.Now()}
	c.sharedFetches[id] = fill
	return fill, true
}

func (c *LocalCacheBackend) leadSharedFetch(ctx context.Context, id sharedFetchID, fill *detachedFill, parentKey string) (rc io.ReadCloser, err error) {
	finished := false
	defer func() {
		c.fillsMu.Lock()
		delete(c.sharedFetches, id)
		c.fillsMu.Unlock()
		fill.err = err
		fill.abandoned = !finished || (err != nil && ctx.Err() != nil)
		close(fill.done)
	}()
	// An earlier download may have ended between this caller's miss and its
	// turn to lead.
	cached, ok := c.openCache(id.key)
	if ok {
		finished = true
		return cached, nil
	}
	rc, err = c.fetchFromParent(context.WithValue(ctx, fillKey{}, fill), id.key, parentKey, false)
	finished = true
	return rc, err
}
