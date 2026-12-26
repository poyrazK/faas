package wsync

import (
	"bufio"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	fileCacheVersion = 1
	// fileCacheSettle is how much older than its scan a file's last change
	// must be for its hash to be saved. A file system's clock can tick
	// slowly enough that a write just after the file was read leaves the
	// same times, and the saved hash would then hide that write.
	fileCacheSettle = 2 * time.Second
)

// FileCache is a Cache kept in a file between runs, for one directory: a
// scan then reads only the files that changed since the last one. The file
// is a cache: one that is missing, damaged or of another version is an empty
// one. A path of "" keeps it in memory only.
type FileCache struct {
	path string

	mu    sync.Mutex
	since time.Time
	// saved is what the file held; live is what this process used or added,
	// which is what Save writes, so files that are gone drop out.
	saved, live map[string]fileCacheEntry
	added       bool
}

type fileCacheEntry struct {
	Key  StatKey
	Hash [32]byte
	// fresh is a hash of a file that had just changed: good for this
	// process, as MemoryCache's are, but not saved.
	fresh bool
}

type fileCacheData struct {
	Version int
	Entries []fileCacheEntry
}

// OpenFileCache reads the cache kept at path. Open it, or call Begin, before
// the scan that uses it.
func OpenFileCache(path string) *FileCache {
	c := &FileCache{path: path, saved: map[string]fileCacheEntry{}, live: map[string]fileCacheEntry{}}
	c.Begin()
	f, err := os.Open(path) //nolint:forbidigo,gosec // the cache file this package wrote
	if err != nil {
		return c
	}
	defer func() { _ = f.Close() }()
	var data fileCacheData
	if gob.NewDecoder(bufio.NewReader(f)).Decode(&data) != nil || data.Version != fileCacheVersion {
		return c
	}
	for _, e := range data.Entries {
		c.saved[e.Key.Path] = e
	}
	return c
}

// Begin notes that a scan starts now.
func (c *FileCache) Begin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.since = time.Now()
}

func (c *FileCache) Get(key StatKey) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.live[key.Path]
	if !ok {
		e, ok = c.saved[key.Path]
	}
	if !ok || e.Key != key {
		return "", false
	}
	c.live[key.Path] = e
	return hex.EncodeToString(e.Hash[:]), true
}

func (c *FileCache) Put(key StatKey, hash string) {
	e := fileCacheEntry{Key: key}
	if n, err := hex.Decode(e.Hash[:], []byte(hash)); err != nil || n != len(e.Hash) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	settled := c.since.Add(-fileCacheSettle).UnixNano()
	// Without a change time (Windows) a write that keeps the modification
	// time would go unseen, which is too weak for a hash kept for days.
	e.fresh = key.CtimeNs == 0 || key.CtimeNs > settled || key.MtimeNs > settled
	c.live[key.Path] = e
	c.added = c.added || !e.fresh
}

// Save writes the cache, unless the file already holds the same.
func (c *FileCache) Save() error {
	if c.path == "" {
		return nil
	}
	c.mu.Lock()
	data := fileCacheData{Version: fileCacheVersion}
	for _, e := range c.live {
		if !e.fresh {
			data.Entries = append(data.Entries, e)
		}
	}
	same := !c.added && len(data.Entries) == len(c.saved)
	c.mu.Unlock()
	if same {
		return nil
	}
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hashes-*")
	if err != nil {
		return err
	}
	w := bufio.NewWriter(tmp)
	err = errors.Join(gob.NewEncoder(w).Encode(data), w.Flush(), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), c.path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
