package volbackup

import (
	"container/list"
	"context"
	"fmt"
	"sync"

	"github.com/onebox-faas/faas/pkg/storage"
)

// ChunkCache keeps the chunks read last, across Volumes. A chunk is named by
// its account and its contents, so an entry never goes stale. It is safe for
// concurrent use.
type ChunkCache struct {
	max   int
	mu    sync.Mutex
	order *list.List // of cachedChunk, newest first
	byKey map[string]*list.Element
}

type cachedChunk struct {
	key  string
	data []byte
}

// NewChunkCache keeps at most chunks chunks, ChunkBytes each.
func NewChunkCache(chunks int) *ChunkCache {
	return &ChunkCache{max: max(chunks, 1), order: list.New(), byKey: map[string]*list.Element{}}
}

func (c *ChunkCache) get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byKey[key]
	if e == nil {
		return nil
	}
	c.order.MoveToFront(e)
	return e.Value.(cachedChunk).data
}

func (c *ChunkCache) put(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey[key] != nil {
		return
	}
	c.byKey[key] = c.order.PushFront(cachedChunk{key: key, data: data})
	for c.order.Len() > c.max {
		last := c.order.Back()
		delete(c.byKey, last.Value.(cachedChunk).key)
		c.order.Remove(last)
	}
}

// Volume reads a stored backup's bytes at any offset, a chunk at a time,
// without restoring it (ADR-20261228053000 §2). It implements
// ext4read.Source and is safe for concurrent use.
type Volume struct {
	m      Manifest
	acct   string
	chunks *ChunkReader
	cache  *ChunkCache
}

// OpenVolume opens backup id of the volume. Close it after use.
func OpenVolume(ctx context.Context, store storage.StorageBackend, cache *ChunkCache, accountID, volumeID, id string) (*Volume, error) {
	m, err := ReadManifest(ctx, store, accountID, volumeID, id)
	if err != nil {
		return nil, err
	}
	r, err := NewChunkReader(store, accountID)
	if err != nil {
		return nil, err
	}
	return &Volume{m: m, acct: accountID, chunks: r, cache: cache}, nil
}

// Close frees the reader's decoders.
func (v *Volume) Close() { v.chunks.Close() }

// ReadAt fills p from off, or fails.
func (v *Volume) ReadAt(ctx context.Context, p []byte, off int64) error {
	if off < 0 || off > v.m.SizeBytes || int64(len(p)) > v.m.SizeBytes-off {
		return fmt.Errorf("volbackup: %d bytes at %d are outside a volume of %d", len(p), off, v.m.SizeBytes)
	}
	for len(p) > 0 {
		i := off / ChunkBytes
		n := min(ChunkBytes-off%ChunkBytes, int64(len(p)))
		if v.m.Chunks[i] == "" {
			clear(p[:n])
		} else {
			data, err := v.chunk(ctx, i)
			if err != nil {
				return err
			}
			copy(p[:n], data[off%ChunkBytes:])
		}
		p, off = p[n:], off+n
	}
	return nil
}

func (v *Volume) chunk(ctx context.Context, i int64) ([]byte, error) {
	key := v.acct + "/" + v.m.Chunks[i]
	if data := v.cache.get(key); data != nil {
		return data, nil
	}
	data, err := v.chunks.Read(ctx, v.m.Chunks[i], min(ChunkBytes, v.m.SizeBytes-i*ChunkBytes))
	if err != nil {
		return nil, fmt.Errorf("volbackup: read chunk %d: %w", i, err)
	}
	v.cache.put(key, data)
	return data, nil
}
