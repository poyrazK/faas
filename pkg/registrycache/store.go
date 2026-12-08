package registrycache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ErrNotStored is a blob the store declines to keep: too big for the cap or
// the disk is at its free-space floor.
var ErrNotStored = errors.New("registrycache: not stored")

// errDigestMismatch is a blob whose bytes do not hash to its digest.
var errDigestMismatch = errors.New("registrycache: blob digest mismatch")

// stampInterval bounds how often a read rewrites an object's mtime, which
// carries its last use across vmmd restarts.
const stampInterval = time.Hour

// Store keeps manifests and blobs under Dir by digest, evicting the least
// recently used past MaxBytes.
type Store struct {
	dir      string
	maxBytes int64
	// minFree reports the node's free-disk floor in bytes; nothing is
	// stored that would leave the filesystem below it.
	minFree func() int64
	// freeBytes reports the filesystem's free bytes; tests replace it.
	freeBytes func() (int64, error)
	metrics   *Metrics
	now       func() time.Time

	mu      sync.Mutex
	entries map[string]*storeEntry
	total   int64
	// outstanding is the bytes writes in progress have reserved and not
	// yet written: free space already counts what they wrote, not what
	// they will. Every reservation checks the floor against free space
	// less this, so concurrent downloads cannot together cross it.
	outstanding int64
}

// reserveStep is how much more an object of unknown size reserves each
// time it outgrows its reservation.
const reserveStep = 8 << 20

type storeEntry struct {
	size     int64
	lastUsed time.Time
	// stamped is the last use the file's mtime records; OpenStore reads
	// lastUsed back from it.
	stamped time.Time
}

// OpenStore opens (creating) dir and indexes what is already there.
func OpenStore(dir string, maxBytes int64, minFree func() int64, metrics *Metrics) (*Store, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("registrycache: cap %d bytes", maxBytes)
	}
	if minFree == nil {
		minFree = func() int64 { return 0 }
	}
	s := &Store{dir: dir, maxBytes: maxBytes, minFree: minFree, metrics: metrics, entries: map[string]*storeEntry{}}
	s.freeBytes = func() (int64, error) {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil {
			return 0, err
		}
		return int64(st.Bavail) * int64(st.Bsize), nil //nolint:unconvert // field types differ by platform
	}
	for _, sub := range []string{"blobs", "manifests", "tmp"} {
		//nolint:forbidigo // vmmd's own cache directory
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, fmt.Errorf("registrycache: %w", err)
		}
	}
	// Downloads a previous run left half done.
	//nolint:forbidigo // vmmd's own cache directory
	_ = os.RemoveAll(filepath.Join(dir, "tmp"))
	//nolint:forbidigo // vmmd's own cache directory
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		return nil, fmt.Errorf("registrycache: %w", err)
	}
	for _, sub := range []string{"blobs", "manifests"} {
		root := filepath.Join(dir, sub)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			// A file that vanished while walking is simply not indexed.
			if info, infoErr := d.Info(); infoErr == nil {
				rel, _ := filepath.Rel(dir, p)
				s.entries[rel] = &storeEntry{size: info.Size(), lastUsed: info.ModTime(), stamped: info.ModTime()}
				s.total += info.Size()
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("registrycache: index %s: %w", root, err)
		}
	}
	s.metrics.setBytes(s.total)
	s.mu.Lock()
	s.evictLocked()
	s.mu.Unlock()
	return s, nil
}

func (s *Store) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// rel is an object's path under dir; digest is already sha256:<hex>.
func rel(kind, digest string) string {
	return filepath.Join(kind, strings.TrimPrefix(digest, "sha256:"))
}

// touch marks an object used. At most once per stampInterval it also
// writes the time to the file's mtime, so eviction after a vmmd restart
// still follows use, not download time.
func (s *Store) touch(r string) bool {
	now := s.clock()
	s.mu.Lock()
	e, ok := s.entries[r]
	stamp := false
	if ok {
		e.lastUsed = now
		if now.Sub(e.stamped) >= stampInterval {
			e.stamped, stamp = now, true
		}
	}
	s.mu.Unlock()
	if stamp {
		// Best effort: a failed stamp only ages the object after a restart.
		//nolint:forbidigo // vmmd's own cache directory
		_ = os.Chtimes(filepath.Join(s.dir, r), now, now)
	}
	return ok
}

// HasManifest reports whether the manifest is stored.
func (s *Store) HasManifest(digest string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entries[rel("manifests", digest)]
	return ok
}

// Manifest returns a stored manifest and its media type.
func (s *Store) Manifest(digest string) ([]byte, string, error) {
	r := rel("manifests", digest)
	if !s.touch(r) {
		return nil, "", fs.ErrNotExist
	}
	//nolint:forbidigo // vmmd's own cache directory
	raw, err := os.ReadFile(filepath.Join(s.dir, r))
	if err != nil {
		s.forget(r)
		return nil, "", err
	}
	// A stored manifest is "<media type>\n<body>".
	contentType, body, ok := strings.Cut(string(raw), "\n")
	if !ok {
		s.forget(r)
		return nil, "", fs.ErrNotExist
	}
	return []byte(body), contentType, nil
}

// PutManifest stores a manifest whose digest the caller checked.
func (s *Store) PutManifest(digest, contentType string, body []byte) error {
	if strings.ContainsAny(contentType, "\r\n") {
		contentType = ""
	}
	data := append([]byte(contentType+"\n"), body...)
	if !s.reserve(int64(len(data))) {
		return ErrNotStored
	}
	defer s.unreserve(int64(len(data)))
	//nolint:forbidigo // vmmd's own cache directory
	tmp, err := os.CreateTemp(filepath.Join(s.dir, "tmp"), "manifest-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() //nolint:forbidigo // vmmd's own cache directory
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return s.commit(tmp.Name(), rel("manifests", digest), int64(len(data)))
}

// OpenBlob opens a stored blob.
func (s *Store) OpenBlob(digest string) (*os.File, int64, error) {
	r := rel("blobs", digest)
	if !s.touch(r) {
		return nil, 0, fs.ErrNotExist
	}
	//nolint:forbidigo // vmmd's own cache directory
	f, err := os.Open(filepath.Join(s.dir, r))
	if err != nil {
		s.forget(r)
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

// PendingBlob is a blob being written; Commit keeps it only when its bytes
// match its digest.
type PendingBlob struct {
	s       *Store
	f       *os.File
	h       hash.Hash
	digest  string
	written int64
	// expected is how many bytes the blob has reserved in all; the part
	// not yet written is in the store's outstanding.
	expected int64
	limit    int64
	done     bool
}

// NewBlob starts storing a blob of size bytes (-1 when unknown). A known
// size is reserved whole; an unknown one reserves as it grows.
func (s *Store) NewBlob(digest string, size int64) (*PendingBlob, error) {
	limit := s.maxObject()
	if size > limit {
		return nil, ErrNotStored
	}
	expected := max(size, 0)
	if !s.reserve(expected) {
		return nil, ErrNotStored
	}
	//nolint:forbidigo // vmmd's own cache directory
	f, err := os.CreateTemp(filepath.Join(s.dir, "tmp"), "blob-")
	if err != nil {
		s.unreserve(expected)
		return nil, err
	}
	return &PendingBlob{s: s, f: f, h: sha256.New(), digest: digest, expected: expected, limit: limit}, nil
}

// Write implements io.Writer. Past the object limit, past the disk's floor
// or on a write error the blob is dropped, but Write keeps succeeding so the
// guest's copy goes on.
func (p *PendingBlob) Write(b []byte) (int, error) {
	if p.done {
		return len(b), nil
	}
	n := int64(len(b))
	if p.written+n > p.limit {
		p.Abort()
		return len(b), nil
	}
	if p.written+n > p.expected {
		grow := max(p.written+n-p.expected, reserveStep)
		if !p.s.reserve(grow) {
			p.Abort()
			return len(b), nil
		}
		p.expected += grow
	}
	if _, writeErr := p.f.Write(b); writeErr == nil {
		p.h.Write(b)
		p.written += n
		// Those bytes are on disk now, which free space counts.
		p.s.unreserve(n)
	} else {
		// The disk refused: drop the blob, keep serving the guest.
		p.Abort()
	}
	return len(b), nil
}

// release returns what the blob reserved and did not write.
func (p *PendingBlob) release() {
	p.s.unreserve(p.expected - p.written)
	p.expected = p.written
}

// Commit checks the digest and moves the blob into the store.
func (p *PendingBlob) Commit() error {
	if p.done {
		return ErrNotStored
	}
	p.done = true
	p.release()
	name := p.f.Name()
	defer func() { _ = os.Remove(name) }() //nolint:forbidigo // vmmd's own cache directory
	if err := p.f.Close(); err != nil {
		return err
	}
	got := "sha256:" + hex.EncodeToString(p.h.Sum(nil))
	if got != p.digest {
		return fmt.Errorf("%w: %s, want %s", errDigestMismatch, got, p.digest)
	}
	// The bytes are already on disk and were checked against the floor as
	// they were written; the rename moves them, it adds nothing.
	return p.s.commit(name, rel("blobs", p.digest), p.written)
}

// Abort drops an uncommitted blob; safe after Commit.
func (p *PendingBlob) Abort() {
	if p.done {
		return
	}
	p.done = true
	p.release()
	_ = p.f.Close()
	_ = os.Remove(p.f.Name()) //nolint:forbidigo // vmmd's own cache directory
}

// maxObject bounds one object: a quarter of the cap.
func (s *Store) maxObject() int64 { return s.maxBytes / 4 }

// reserve claims size more bytes if they, with every write in progress,
// keep the filesystem above the floor.
func (s *Store) reserve(size int64) bool {
	floor := s.minFree()
	s.mu.Lock()
	defer s.mu.Unlock()
	if floor > 0 {
		free, err := s.freeBytes()
		if err != nil || free-s.outstanding-size < floor {
			return false
		}
	}
	s.outstanding += size
	return true
}

// unreserve returns bytes reserve claimed.
func (s *Store) unreserve(size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outstanding = max(s.outstanding-size, 0)
}

func (s *Store) commit(tmp, r string, size int64) error {
	//nolint:forbidigo // vmmd's own cache directory
	if err := os.Rename(tmp, filepath.Join(s.dir, r)); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.entries[r]; ok {
		s.total -= old.size
	}
	now := s.clock()
	s.entries[r] = &storeEntry{size: size, lastUsed: now, stamped: now}
	//nolint:forbidigo // vmmd's own cache directory
	_ = os.Chtimes(filepath.Join(s.dir, r), now, now)
	s.total += size
	s.evictLocked()
	return nil
}

// forget drops an object that cannot be read, file and all, so its bytes
// never sit on disk outside the cap and eviction.
func (s *Store) forget(r string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[r]; ok {
		s.total -= e.size
		delete(s.entries, r)
		s.metrics.setBytes(s.total)
	}
	// A file that will not go is left; the next OpenStore scan finds it.
	//nolint:forbidigo // a cache object under the store's own directory
	_ = os.Remove(filepath.Join(s.dir, r))
}

// evictLocked removes the least recently used objects until the store fits.
func (s *Store) evictLocked() {
	if s.total > s.maxBytes {
		keys := make([]string, 0, len(s.entries))
		for k := range s.entries {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return s.entries[keys[i]].lastUsed.Before(s.entries[keys[j]].lastUsed) })
		for _, k := range keys {
			if s.total <= s.maxBytes {
				break
			}
			//nolint:forbidigo // vmmd's own cache directory
			if err := os.Remove(filepath.Join(s.dir, k)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				continue
			}
			s.total -= s.entries[k].size
			delete(s.entries, k)
			s.metrics.evicted()
		}
	}
	s.metrics.setBytes(s.total)
}
