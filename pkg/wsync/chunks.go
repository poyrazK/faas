package wsync

// Chunked transfer (ADR-20261218140941 slice 3). A file of ChunkThreshold
// bytes or more is cut into content-defined chunks (FastCDC, normalized
// chunking), each named by its SHA-256. A side sends only the chunks the
// other lacks: the other side finds them in its chunk store (chunks sent
// earlier, so an interrupted transfer resumes) or in its own files (the
// version being replaced, so an edit sends only the chunks around it).

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Chunking parameters. Both sides must use the same ones; changing them
// changes every chunk's name, which costs one full transfer, nothing worse.
const (
	ChunkMin = 16 << 10
	ChunkAvg = 64 << 10
	ChunkMax = 256 << 10
	// ChunkThreshold is the smallest file sent as chunks; smaller files go
	// whole, where a chunk round trip would cost more than it saves.
	ChunkThreshold = 256 << 10
)

// Normalized chunking masks: harder to cut before the average size, easier
// after, which narrows the size spread. FastCDC's rolling hash shifts left,
// so its high bits depend on the most recent bytes.
const (
	maskHard = uint64(1<<18-1) << (64 - 18)
	maskEasy = uint64(1<<14-1) << (64 - 14)
)

// gear is FastCDC's byte table, from a fixed splitmix64 sequence so every
// build cuts the same chunks.
var gear = func() (t [256]uint64) {
	x := uint64(0x6772656761_6c65) // "gregale"
	for i := range t {
		x += 0x9e3779b97f4a7c15
		z := x
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		t[i] = z ^ (z >> 31)
	}
	return t
}()

// cut returns the length of the next chunk at the start of data.
func cut(data []byte) int {
	n := len(data)
	if n <= ChunkMin {
		return n
	}
	n = min(n, ChunkMax)
	normal := min(ChunkAvg, n)
	var fp uint64
	i := ChunkMin
	for ; i < normal; i++ {
		fp = (fp << 1) + gear[data[i]]
		if fp&maskHard == 0 {
			return i + 1
		}
	}
	for ; i < n; i++ {
		fp = (fp << 1) + gear[data[i]]
		if fp&maskEasy == 0 {
			return i + 1
		}
	}
	return n
}

// ChunkRef names one chunk.
type ChunkRef struct {
	Hash string
	Size int64
}

// Chunks cuts r into chunks, handing each, with its bytes (valid only during
// the call), to fn in order.
func Chunks(r io.Reader, fn func(ref ChunkRef, data []byte) error) error {
	buf := make([]byte, 2*ChunkMax)
	start, end := 0, 0
	eof := false
	for {
		if !eof && end-start < ChunkMax {
			copy(buf, buf[start:end])
			end -= start
			start = 0
			for end < len(buf) && !eof {
				n, err := r.Read(buf[end:])
				end += n
				if errors.Is(err, io.EOF) {
					eof = true
				} else if err != nil {
					return err
				}
			}
		}
		if start == end {
			return nil
		}
		n := cut(buf[start:end])
		if !eof && n == end-start && n < ChunkMax {
			continue // need more bytes to decide
		}
		data := buf[start : start+n]
		sum := sha256.Sum256(data)
		if err := fn(ChunkRef{Hash: hex.EncodeToString(sum[:]), Size: int64(n)}, data); err != nil {
			return err
		}
		start += n
	}
}

// ChunkFile cuts a file inside root into chunks.
func ChunkFile(root *os.Root, name string) ([]ChunkRef, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var refs []ChunkRef
	err = Chunks(f, func(ref ChunkRef, _ []byte) error {
		refs = append(refs, ref)
		return nil
	})
	return refs, err
}

// ChunkIndex finds chunks inside the files of one root: where each chunk
// it has seen lies, valid while the file's stat is unchanged.
type ChunkIndex struct {
	mu    sync.Mutex
	locs  map[string]chunkLoc
	lists map[StatKey][]ChunkRef
	max   int
}

type chunkLoc struct {
	key StatKey
	off int64
	ref ChunkRef
}

// NewChunkIndex holds at most max chunk locations; past it, it starts over.
func NewChunkIndex(max int) *ChunkIndex {
	return &ChunkIndex{locs: map[string]chunkLoc{}, lists: map[StatKey][]ChunkRef{}, max: max}
}

// AddFile indexes a regular file's chunks and returns them. A path that is
// missing, not a regular file or reached through a link indexes nothing.
func (x *ChunkIndex) AddFile(root *os.Root, name string) ([]ChunkRef, error) {
	if err := refuseLinks(root, path.Dir(name)); err != nil {
		return nil, nil //nolint:nilerr // nothing to index there
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil //nolint:nilerr // nothing to index there
	}
	key := statKey(name, info)
	x.mu.Lock()
	refs, ok := x.lists[key]
	x.mu.Unlock()
	if !ok {
		if refs, err = ChunkFile(root, name); err != nil {
			return nil, err
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.locs)+len(refs) > x.max {
		clear(x.locs)
		clear(x.lists)
	}
	x.lists[key] = refs
	var off int64
	for _, r := range refs {
		x.locs[r.Hash] = chunkLoc{key: key, off: off, ref: r}
		off += r.Size
	}
	return refs, nil
}

// Read returns a chunk's bytes from the file it was indexed in, or false
// when the file changed or the chunk is unknown.
func (x *ChunkIndex) Read(root *os.Root, hash string) ([]byte, bool) {
	x.mu.Lock()
	loc, ok := x.locs[hash]
	x.mu.Unlock()
	if !ok {
		return nil, false
	}
	f, err := root.Open(loc.key.Path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || statKey(loc.key.Path, info) != loc.key {
		return nil, false
	}
	data := make([]byte, loc.ref.Size)
	if _, err := f.ReadAt(data, loc.off); err != nil {
		return nil, false
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != hash {
		return nil, false
	}
	return data, true
}

// ChunkStoreDir is the guest's chunk store, at the workspace root.
const ChunkStoreDir = StagingPrefix + "chunks"

// IsSyncState reports whether name, a workspace-relative directory, is
// sync state rather than workspace content: the chunk store at the
// workspace root, or an Apply's staging directory (StagingPrefix and a
// UUID) at any depth, since each sync stages at the top of its directory.
// So is the stage of a folder snapshot being unpacked (FolderStageName) at
// the workspace root. A user's own directory that merely starts with one of
// the prefixes is not.
func IsSyncState(name string) bool {
	if name == ChunkStoreDir {
		return true
	}
	if _, ok := FolderStageBegan(name); ok {
		return true
	}
	rest, ok := strings.CutPrefix(path.Base(name), StagingPrefix)
	return ok && isUUID(rest)
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// ChunkStore keeps chunks sent ahead of the files that use them, one file
// per chunk named by its hash, in a directory of one root.
type ChunkStore struct {
	root *os.Root
	dir  string
	// MkdirAll makes the store's directory, owned as the receiver's files
	// are, when the first chunk arrives; nil makes it 0700 as the caller.
	MkdirAll func(root *os.Root, name string) error
}

// OpenChunkStore opens the store at dir in root. Its directory is made only
// when a chunk is stored, and removed once its last chunk is, so a sync
// that sends no chunks leaves nothing behind.
func OpenChunkStore(root *os.Root, dir string) (*ChunkStore, error) {
	if err := refuseLinks(root, dir); err != nil {
		return nil, err
	}
	return &ChunkStore{root: root, dir: dir}, nil
}

// ensureDir makes the store's directory when it is missing.
func (s *ChunkStore) ensureDir() error {
	if err := refuseLinks(s.root, s.dir); err != nil {
		return err
	}
	if info, err := s.root.Lstat(s.dir); err == nil && info.IsDir() {
		return nil
	}
	if s.MkdirAll != nil {
		return s.MkdirAll(s.root, s.dir)
	}
	if err := s.root.MkdirAll(s.dir, 0o700); err != nil {
		return applyErr(ApplyCodeFilesystem, "make the chunk store: %v", err)
	}
	return nil
}

// removeIfEmpty drops the store's directory once it holds no chunk.
func (s *ChunkStore) removeIfEmpty() { _ = s.root.Remove(s.dir) }

func (s *ChunkStore) name(hash string) string { return path.Join(s.dir, hash) }

// Has reports whether the store holds a chunk.
func (s *ChunkStore) Has(hash string) bool {
	info, err := s.root.Lstat(s.name(hash))
	return err == nil && info.Mode().IsRegular()
}

// Put stores a chunk after checking its hash.
func (s *ChunkStore) Put(hash string, data []byte) error {
	if !ValidHash(hash) || len(data) > ChunkMax {
		return applyErr(ApplyCodeInvalid, "not a chunk")
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != hash {
		return applyErr(ApplyCodeHash, "a chunk did not arrive as sent; send it again")
	}
	if err := s.ensureDir(); err != nil {
		return err
	}
	tmp := s.name(hash + ".part")
	if err := s.root.WriteFile(tmp, data, 0o600); err != nil {
		return applyErr(ApplyCodeFilesystem, "store a chunk: %v", err)
	}
	if err := s.root.Rename(tmp, s.name(hash)); err != nil {
		return applyErr(ApplyCodeFilesystem, "store a chunk: %v", err)
	}
	return nil
}

// Touch marks a stored chunk as wanted now, so Prune keeps it for another
// maxAge.
func (s *ChunkStore) Touch(hash string) {
	if ValidHash(hash) {
		now := time.Now()
		_ = s.root.Chtimes(s.name(hash), now, now)
	}
}

// Get returns a stored chunk's bytes, checked against its hash.
func (s *ChunkStore) Get(hash string) ([]byte, bool) {
	if !ValidHash(hash) {
		return nil, false
	}
	data, err := s.root.ReadFile(s.name(hash))
	if err != nil {
		return nil, false
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != hash {
		_ = s.root.Remove(s.name(hash))
		return nil, false
	}
	return data, true
}

// Remove drops chunks a finished sync used.
func (s *ChunkStore) Remove(hashes []string) {
	for _, h := range hashes {
		if ValidHash(h) {
			_ = s.root.Remove(s.name(h))
		}
	}
	s.removeIfEmpty()
}

// Prune drops chunks (and half-written ones) older than maxAge and returns
// the bytes the store still holds.
func (s *ChunkStore) Prune(maxAge time.Duration, now time.Time) int64 {
	entries, err := fs.ReadDir(s.root.FS(), s.dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			_ = s.root.Remove(path.Join(s.dir, e.Name()))
			continue
		}
		total += info.Size()
	}
	if total == 0 {
		s.removeIfEmpty()
	}
	return total
}

// ChunkSource finds a chunk's bytes by hash for Apply.
type ChunkSource func(hash string) ([]byte, bool)

// WriteChunks writes chunks as a gzip tar, each entry named by its hash,
// reading each with get.
func WriteChunks(w io.Writer, hashes []string, get ChunkSource) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	for _, h := range hashes {
		data, ok := get(h)
		if !ok {
			return applyErr(ApplyCodeMissingChunk, "chunk %s is no longer available; run the sync again", h)
		}
		if err := tw.WriteHeader(&tar.Header{Name: h, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), gz.Close())
}

// ReadChunks reads a chunk tar, checking each chunk's hash before handing
// it to fn, and returns how many it read.
func ReadChunks(r io.Reader, maxChunks int, fn func(hash string, data []byte) error) (int, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return 0, applyErr(ApplyCodeInvalid, "the chunks are not gzip")
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	n := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, applyErr(ApplyCodeInvalid, "the chunks are not a tar stream: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg || !ValidHash(hdr.Name) || hdr.Size < 0 || hdr.Size > ChunkMax {
			return n, applyErr(ApplyCodeInvalid, "%q is not a chunk", hdr.Name)
		}
		if n++; n > maxChunks {
			return n, applyErr(ApplyCodeTooLarge, "more than %d chunks in one request", maxChunks)
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return n, applyErr(ApplyCodeInvalid, "read chunk %s: %v", hdr.Name, err)
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != hdr.Name {
			return n, applyErr(ApplyCodeHash, "chunk %s did not arrive as sent; send it again", hdr.Name)
		}
		if err := fn(hdr.Name, data); err != nil {
			return n, err
		}
	}
}

// encodeChunkList is a chunked put's entry body: "hash size" per line.
func encodeChunkList(refs []ChunkRef) []byte {
	var b strings.Builder
	for _, r := range refs {
		b.WriteString(r.Hash)
		b.WriteByte(' ')
		b.WriteString(strconv.FormatInt(r.Size, 10))
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

func decodeChunkList(data []byte, size int64) ([]ChunkRef, error) {
	var refs []ChunkRef
	var total int64
	for line := range strings.SplitSeq(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "" {
			continue
		}
		h, n, ok := strings.Cut(line, " ")
		sz, err := strconv.ParseInt(n, 10, 64)
		if !ok || err != nil || !ValidHash(h) || sz <= 0 || sz > ChunkMax {
			return nil, fmt.Errorf("%w: a chunk list line is not \"hash size\"", ErrBadStream)
		}
		refs = append(refs, ChunkRef{Hash: h, Size: sz})
		total += sz
	}
	if total != size {
		return nil, fmt.Errorf("%w: the chunks add up to %d bytes, not %d", ErrBadStream, total, size)
	}
	return refs, nil
}
