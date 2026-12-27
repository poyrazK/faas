package storage

// Sharing blocks on a private clone — ADR-956 amendment 2026-12-27.
//
// FIDEDUPERANGE drops the destination's page cache for the range it shares.
// On production's kernel (7.0, XFS) a reader that maps or reads the
// destination in that moment can see zeros, and a VM restoring from the file
// keeps them once it writes to the page. So a pass never shares blocks of a
// file somebody can open: it clones the file, shares the clone's blocks, and
// swaps the clone in. A reader that opened the original keeps it, unchanged.

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// errShareBusy reports that another pass is working on the same file.
var errShareBusy = errors.New("storage: file is already being shared")

// shareClones holds the paths a pass of this process is working on, so two
// passes never use one clone name.
var shareClones sync.Map

// shareClone is a private clone of a cached file, beside it on disk.
type shareClone struct {
	target string
	path   string
	orig   os.FileInfo
	// shared are the ranges of the original that shared blocks with another
	// file before the clone was made; in the clone every range does.
	shared []interval
}

// shareClonePath names the clone of path. The name is fixed, so a clone left
// by a crash is replaced by the next pass over the file or removed with it.
func shareClonePath(path string) string {
	return filepath.Join(filepath.Dir(path), ".faas-share-"+filepath.Base(path))
}

// newShareClone clones path. It returns errDedupeUnsupported where files
// cannot be cloned, errShareBusy while another pass has the file, and an
// os.ErrNotExist error when the file is gone. The caller must discard it.
func newShareClone(path string) (*shareClone, error) {
	if _, busy := shareClones.LoadOrStore(path, struct{}{}); busy {
		return nil, errShareBusy
	}
	c := &shareClone{target: path, path: shareClonePath(path)}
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
	defer func() { _ = src.Close() }()
	if c.orig, err = src.Stat(); err != nil {
		return err
	}
	if c.shared, err = sharedRanges(c.target); err != nil && !errors.Is(err, errExtentsUnsupported) {
		return err
	}
	_ = os.Remove(c.path)
	dst, err := os.OpenFile(c.path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:forbidigo // fixed name beside the cache-owned entry.
	if err != nil {
		return err
	}
	if !cloneInto(dst, src) {
		_ = dst.Close()
		return errDedupeUnsupported
	}
	return errors.Join(copyFileMetadata(dst, c.orig), dst.Close())
}

// discard removes whatever file the clone's name holds: the unused clone, or
// the original once publish swapped it out. Readers that still have the
// original open or linked keep it.
func (c *shareClone) discard() {
	_ = os.Remove(c.path)
	shareClones.Delete(c.target)
}
