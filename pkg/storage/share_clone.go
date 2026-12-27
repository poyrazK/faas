package storage

// Sharing blocks on a private clone — ADR-956 amendment 2026-12-27.
//
// FIDEDUPERANGE drops the destination's page cache for the range it shares.
// On production's kernel (7.0, XFS) a reader that maps or reads the
// destination in that moment can see zeros, and a VM restoring from the file
// keeps them once it writes to the page. So a pass never shares blocks of a
// file somebody can open: it clones the file, shares the clone's blocks, and
// swaps the clone in. A reader that opened the original keeps it, unchanged.
//
// Only a node cache's own copy is swapped. A local parent's file is the
// artifact itself, which other code identifies by inode.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const shareClonePrefix = ".faas-share-"

// errShareBusy reports that another pass is working on the same file.
var errShareBusy = errors.New("storage: file is already being shared")

// shareClones holds the paths a pass of this process is working on, so two
// passes never use one clone name.
var shareClones sync.Map

// swapGate is held for writing while a pass swaps a clone in.
var swapGate sync.RWMutex

// HoldSwaps keeps every sharing pass of this process from swapping a cached
// file until the returned function is called. A caller that needs one path to
// name the same file twice, such as an open and a bind mount, holds it for
// that short time only. It must not be called again while held.
func HoldSwaps() (release func()) {
	swapGate.RLock()
	return swapGate.RUnlock
}

// shareClone is a private clone of a cached file, beside it on disk.
type shareClone struct {
	cache  *LocalCacheBackend
	target string
	path   string
	orig   os.FileInfo
	// opened keeps the original's inode in use. Once it is freed, the
	// filesystem can give its number to the file that replaces it.
	opened *os.File
	// shared are the ranges of the original that shared blocks with another
	// file before the clone was made; in the clone every range does.
	shared []interval
}

// shareClonePath names the clone of path. The name is fixed, so a clone left
// by a crash is replaced by the next pass over the file or removed with it.
func shareClonePath(path string) string {
	return filepath.Join(filepath.Dir(path), shareClonePrefix+filepath.Base(path))
}

// cachedEntryPath returns where key's own cache entry is, and its cache. It
// reports false when the key is not cached or a local parent serves it.
func cachedEntryPath(backend StorageBackend, key string) (*LocalCacheBackend, string, bool, error) {
	cache, rel, err := CacheBackendForKey(backend, key)
	if err != nil || cache == nil {
		return nil, "", false, err
	}
	path, source, ok, err := cache.LocalPathWithSource(rel)
	if entry, _ := cache.cacheFileFor(rel); err != nil || !ok || source != LocalPathSourceCache || path != entry {
		return nil, "", false, err
	}
	return cache, path, true, nil
}

// removeStaleShareClones removes the clones, or swapped-out originals, a
// crashed pass left in the cache. No budget counts them. The eviction owner
// calls it before it runs any pass.
func (c *LocalCacheBackend) removeStaleShareClones() {
	stale, _ := filepath.Glob(filepath.Join(c.root, "??", shareClonePrefix+"*"))
	for _, path := range stale {
		target := filepath.Join(filepath.Dir(path), strings.TrimPrefix(filepath.Base(path), shareClonePrefix))
		if _, busy := shareClones.Load(target); !busy {
			_ = os.Remove(path)
		}
	}
}

// newShareClone clones cache's entry at path. It returns errDedupeUnsupported where files
// cannot be cloned, errShareBusy while another pass has the file, and an
// os.ErrNotExist error when the file is gone. The caller must discard it.
func newShareClone(cache *LocalCacheBackend, path string) (*shareClone, error) {
	if _, busy := shareClones.LoadOrStore(path, struct{}{}); busy {
		return nil, errShareBusy
	}
	c := &shareClone{cache: cache, target: path, path: shareClonePath(path)}
	if err := c.create(); err != nil {
		c.discard()
		return nil, err
	}
	return c, nil
}

func (c *shareClone) create() error {
	src, err := os.Open(c.target) //nolint:forbidigo // cache-owned entry path; read only.
	if err != nil {
		return err
	}
	c.opened = src
	if c.orig, err = src.Stat(); err != nil {
		return err
	}
	// A leftover clone makes every range of the original look shared, also
	// for a while after it is removed. Forget them all then: a page shared
	// with an image may move to a memory file, which saves as much.
	if err := os.Remove(c.path); errors.Is(err, os.ErrNotExist) {
		if c.shared, err = sharedRanges(c.target); err != nil && !errors.Is(err, errExtentsUnsupported) {
			return err
		}
	} else if err != nil {
		return err
	}
	dst, err := os.OpenFile(c.path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:forbidigo // fixed name beside the cache-owned entry.
	if err != nil {
		return err
	}
	if err := ficloneFile(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return errors.Join(copyFileMetadata(dst, c.orig), dst.Close())
}

// discard removes whatever file the clone's name holds: the unused clone, or
// the original once publish swapped it out. Readers that still have the
// original open or linked keep it.
func (c *shareClone) discard() {
	_ = os.Remove(c.path)
	if c.opened != nil {
		_ = c.opened.Close()
	}
	shareClones.Delete(c.target)
}
