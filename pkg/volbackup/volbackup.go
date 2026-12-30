// Package volbackup backs up persistent sandbox sessions' workspace volumes
// to object storage and restores them (ADR-20261122132055 §4).
//
// A volume is cut into fixed chunks. Each chunk that holds data is stored
// once per account, zstd-compressed, under its SHA-256; a chunk of zeros is
// not stored. A backup is a manifest listing its chunks' hashes in order, so
// a backup is complete on its own (a restore reads one manifest, never a
// chain), unchanged chunks cost nothing to back up again, and the forks of a
// session share the chunks they have in common.
//
// A backup reads only the chunks a list of changed ranges touches and takes
// the others' hashes from the previous manifest; the node derives the ranges
// from reflink clones of the volume (storage.ChangedRanges).
package volbackup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/storage"
)

// ChunkBytes is a chunk's size: large enough that a 10 GB volume's manifest
// stays small, small enough that a scattered write uploads little.
const ChunkBytes = 4 << 20

// backupWorkers is how many chunks a backup checks and uploads at once. Each
// holds one chunk in memory.
const backupWorkers = 8

// restoreWorkers is how many chunks a restore downloads at once. One at a
// time, a restore's length was its chunks' round trips added up.
const restoreWorkers = 16

// manifestVersion is the manifest format.
const manifestVersion = 1

// maxManifestBytes bounds a manifest read: 1 TB of 4 MiB chunks, each a
// 64-character hash in JSON.
const maxManifestBytes = 32 << 20

// Manifest is one backup of a volume.
type Manifest struct {
	Version    int       `json:"version"`
	ID         string    `json:"id"`
	SizeBytes  int64     `json:"size_bytes"`
	ChunkBytes int64     `json:"chunk_bytes"`
	Chunks     []string  `json:"chunks"` // SHA-256 hex per chunk; "" is a chunk of zeros
	CreatedAt  time.Time `json:"created_at"`
}

// Stats are what a backup read and wrote.
type Stats struct {
	ChunksRead     int   // chunks read from the volume
	ChunksUploaded int   // chunks the store did not have yet
	BytesUploaded  int64 // compressed bytes put, chunks and manifest
}

// ChunkKey is a chunk's object key, shared by an account's volumes.
func ChunkKey(accountID, hash string) string {
	return "sandbox-volumes/" + accountID + "/chunks/" + hash
}

// ManifestKey is a backup's manifest key.
func ManifestKey(accountID, sandboxID, backupID string) string {
	return "sandbox-volumes/" + accountID + "/" + sandboxID + "/backups/" + backupID + ".json"
}

// UploadKey holds a file uploaded to a named volume until a node wrote it
// into a version (ADR-20261228053000 §3). It is outside the volumes' prefix,
// which chunk collection lists.
func UploadKey(accountID, uploadID string) string {
	return "sandbox-volume-uploads/" + accountID + "/" + uploadID
}

// Backup reads the volume at path and stores backup id. prev is the last
// backup of the same volume, or nil; changed lists the byte ranges that may
// differ from it, or with a nil prev the ranges that hold data (the rest are
// holes). A nil changed reads every chunk.
func Backup(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id, path string, prev *Manifest, changed []storage.Range, takenAt time.Time) (Manifest, Stats, error) {
	return BackupPartial(ctx, store, accountID, sandboxID, id, path, prev, changed, nil, takenAt)
}

// BackupPartial is Backup of a volume that is still loading
// (ADR-20261227150000): missing maps each chunk path does not hold yet to
// the hash the store has it under. Those chunks read as zeros in path, so
// they are taken from missing and never read.
func BackupPartial(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id, path string, prev *Manifest, changed []storage.Range, missing map[int]string, takenAt time.Time) (Manifest, Stats, error) {
	if err := checkIDs(accountID, sandboxID, id); err != nil {
		return Manifest{}, Stats{}, err
	}
	f, err := os.Open(path) //nolint:forbidigo // a node-owned volume clone the caller resolved.
	if err != nil {
		return Manifest{}, Stats{}, fmt.Errorf("volbackup: open volume: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return Manifest{}, Stats{}, fmt.Errorf("volbackup: stat volume: %w", err)
	}
	m := Manifest{Version: manifestVersion, ID: id, SizeBytes: info.Size(), ChunkBytes: ChunkBytes, CreatedAt: takenAt.UTC()}
	n := int((info.Size() + ChunkBytes - 1) / ChunkBytes)
	m.Chunks = make([]string, n)
	reuse := prev != nil && changed != nil && prev.ChunkBytes == ChunkBytes
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(backupWorkers))
	if err != nil {
		return Manifest{}, Stats{}, err
	}
	defer func() { _ = enc.Close() }()
	var st Stats
	var mu sync.Mutex
	inFlight := map[string]struct{}{}
	// Each chunk the backup reads costs the store an existence check and,
	// for a new chunk, a put. One after another, those round trips were the
	// whole of a small backup's time, so backupWorkers chunks go at once.
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(backupWorkers)
	bufs := sync.Pool{New: func() any { b := make([]byte, ChunkBytes); return &b }}
	for i := range n {
		if err := gctx.Err(); err != nil {
			break
		}
		start := int64(i) * ChunkBytes
		end := min(start+ChunkBytes, info.Size())
		if hash := missing[i]; hash != "" {
			m.Chunks[i] = hash
			continue
		}
		// A chunk is the same object when it spans the same bytes in both
		// sizes and nothing in it changed; a grown volume's old short last
		// chunk is read again.
		if reuse && i < len(prev.Chunks) && end == min(start+ChunkBytes, prev.SizeBytes) && !touches(changed, start, end) {
			m.Chunks[i] = prev.Chunks[i]
			continue
		}
		// Without a previous backup, changed is the volume's data: a chunk
		// it does not touch is a hole, all zeros.
		if prev == nil && changed != nil && !touches(changed, start, end) {
			continue
		}
		g.Go(func() error {
			buf := bufs.Get().(*[]byte)
			defer bufs.Put(buf)
			chunk := (*buf)[:end-start]
			if _, err := f.ReadAt(chunk, start); err != nil && !errors.Is(err, io.EOF) {
				return fmt.Errorf("volbackup: read chunk %d: %w", i, err)
			}
			mu.Lock()
			st.ChunksRead++
			mu.Unlock()
			if allZero(chunk) {
				return nil
			}
			sum := sha256.Sum256(chunk)
			hash := hex.EncodeToString(sum[:])
			m.Chunks[i] = hash
			// Two chunks with the same content are one object. Only the
			// first worker to claim the hash checks and uploads it: the
			// granted store's Put is create-only and fails the second
			// writer of a key. If that upload fails, so does the backup.
			mu.Lock()
			_, claimed := inFlight[hash]
			inFlight[hash] = struct{}{}
			mu.Unlock()
			if claimed {
				return nil
			}
			key := ChunkKey(accountID, hash)
			if exists, supported, err := storage.Exists(gctx, store, key); err == nil && supported && exists {
				return nil
			}
			packed := enc.EncodeAll(chunk, nil)
			if err := putChunk(gctx, store, key, packed); err != nil {
				return fmt.Errorf("volbackup: put chunk %d: %w", i, err)
			}
			mu.Lock()
			st.ChunksUploaded++
			st.BytesUploaded += int64(len(packed))
			mu.Unlock()
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return Manifest{}, st, err
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, st, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Manifest{}, st, err
	}
	if err := store.Put(ctx, ManifestKey(accountID, sandboxID, id), bytes.NewReader(raw)); err != nil {
		// A try before this one may have stored it, and a node whose store
		// access is granted (ADR-20261117190000) replaces no manifest.
		stored, readErr := ReadManifest(ctx, store, accountID, sandboxID, id)
		if readErr != nil || stored.SizeBytes != m.SizeBytes || !slices.Equal(stored.Chunks, m.Chunks) {
			return Manifest{}, st, fmt.Errorf("volbackup: put manifest: %w", err)
		}
		m = stored
	}
	st.BytesUploaded += int64(len(raw))
	if err := confirmChunks(ctx, store, accountID, sandboxID, f, m, prev, missing, enc); err != nil {
		return Manifest{}, st, err
	}
	return m, st, nil
}

// putChunk stores a chunk under its content's hash. Another node may have
// stored it since the caller looked, and a granted store refuses the second
// writer of a key: the chunk is there all the same.
func putChunk(ctx context.Context, store storage.StorageBackend, key string, packed []byte) error {
	err := store.Put(ctx, key, bytes.NewReader(packed))
	if err != nil {
		exists, supported, probeErr := storage.Exists(ctx, store, key)
		if !supported && probeErr == nil { // GCS has no cheap probe
			if rc, getErr := store.Get(ctx, key); getErr == nil {
				exists = true
				_ = rc.Close()
			}
		}
		if probeErr == nil && exists {
			return nil
		}
	}
	return err
}

// confirmChunks checks, now that m names them, that m's chunks are stored,
// and uploads one a collection deleted meanwhile. The chunks prev names are
// safe while prev's manifest is stored; a base may have outlived it.
func confirmChunks(ctx context.Context, store storage.StorageBackend, accountID, sandboxID string, f io.ReaderAt, m Manifest, prev *Manifest, missing map[int]string, enc *zstd.Encoder) error {
	named := map[string]int{} // each chunk, by an index the volume holds it at if any does
	for i, h := range m.Chunks {
		if h == "" {
			continue
		}
		if at, ok := named[h]; !ok || missing[at] != "" {
			named[h] = i
		}
	}
	if len(named) == 0 {
		return nil
	}
	if _, supported, err := storage.Exists(ctx, store, ManifestKey(accountID, sandboxID, m.ID)); err != nil {
		return fmt.Errorf("volbackup: confirm backup: %w", err)
	} else if !supported {
		return nil // nothing is collected from such a store
	}
	if err := awaitFences(ctx, store, accountID); err != nil {
		return err
	}
	if prev != nil {
		stored, _, err := storage.Exists(ctx, store, ManifestKey(accountID, sandboxID, prev.ID))
		if err != nil {
			return fmt.Errorf("volbackup: confirm the previous backup: %w", err)
		}
		if stored {
			for _, h := range prev.Chunks {
				delete(named, h)
			}
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(backupWorkers)
	for hash, i := range named {
		g.Go(func() error {
			key := ChunkKey(accountID, hash)
			exists, _, err := storage.Exists(gctx, store, key)
			if err != nil {
				return fmt.Errorf("volbackup: confirm chunk %d: %w", i, err)
			}
			if exists {
				return nil
			}
			if missing[i] != "" {
				return fmt.Errorf("volbackup: chunk %d is neither stored nor loaded: %w", i, storage.ErrNotFound)
			}
			start := int64(i) * ChunkBytes
			chunk := make([]byte, min(int64(ChunkBytes), m.SizeBytes-start))
			if _, err := f.ReadAt(chunk, start); err != nil && !errors.Is(err, io.EOF) {
				return fmt.Errorf("volbackup: read chunk %d: %w", i, err)
			}
			if err := putChunk(gctx, store, key, enc.EncodeAll(chunk, nil)); err != nil {
				return fmt.Errorf("volbackup: put chunk %d again: %w", i, err)
			}
			return nil
		})
	}
	return g.Wait()
}

// ReadManifest loads backup id of the session's volume.
func ReadManifest(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id string) (Manifest, error) {
	if err := checkIDs(accountID, sandboxID, id); err != nil {
		return Manifest{}, err
	}
	rc, err := store.Get(ctx, ManifestKey(accountID, sandboxID, id))
	if err != nil {
		return Manifest{}, fmt.Errorf("volbackup: get manifest: %w", err)
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	if err != nil {
		return Manifest{}, fmt.Errorf("volbackup: read manifest: %w", err)
	}
	if len(raw) > maxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: manifest too large", ErrUnreadable)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, fmt.Errorf("%w: decode manifest: %w", ErrUnreadable, err)
	}
	if m.Version != manifestVersion || m.ID != id || m.ChunkBytes != ChunkBytes || m.SizeBytes < 0 ||
		int64(len(m.Chunks)) != (m.SizeBytes+ChunkBytes-1)/ChunkBytes {
		return Manifest{}, fmt.Errorf("%w: manifest %s is malformed", ErrUnreadable, id)
	}
	return m, nil
}

// CopyManifest stores backup srcID of srcSandbox's volume as backup dstID
// of dstSandbox's: the manifest is rewritten, the account's chunks are
// shared. Copying again overwrites the same manifest.
func CopyManifest(ctx context.Context, store storage.StorageBackend, accountID, srcSandbox, srcID, dstSandbox, dstID string) (Manifest, error) {
	return copyManifest(ctx, store, accountID, srcSandbox, srcID, dstSandbox, dstID, nil)
}

// RollbackManifest stores backup srcID of a volume again as its backup
// dstID, taken after backup latestID (ADR-20261228053000 §1), which was stored
// at latestStored. A node keeps its own copy of a volume unless the wanted
// backup was taken later, so a copy with the old backup's time would be passed
// over for what it replaces. The latest may be unreadable: that is what a
// rollback is for. ErrUnreadable: srcID itself is.
func RollbackManifest(ctx context.Context, store storage.StorageBackend, accountID, volumeID, srcID, latestID, dstID string, latestStored, now time.Time) (Manifest, error) {
	latest, err := ReadManifest(ctx, store, accountID, volumeID, latestID)
	switch {
	case unreadable(err):
		latest = Manifest{CreatedAt: latestStored}
	case err != nil:
		return Manifest{}, err
	}
	at := TakenAfter(now, latest)
	return copyManifest(ctx, store, accountID, volumeID, srcID, volumeID, dstID, &at)
}

// ErrUnreadable: a backup's manifest is not in the store, or not one.
var ErrUnreadable = errors.New("volbackup: the backup cannot be read")

func unreadable(err error) bool {
	return errors.Is(err, ErrUnreadable) || storage.IsNotFound(err)
}

// TakenAfter is now, or just after prev where the clock that stamped prev
// ran ahead.
func TakenAfter(now time.Time, prev Manifest) time.Time {
	if now = now.UTC(); now.After(prev.CreatedAt) {
		return now
	}
	return prev.CreatedAt.Add(time.Millisecond)
}

func copyManifest(ctx context.Context, store storage.StorageBackend, accountID, srcSandbox, srcID, dstSandbox, dstID string, at *time.Time) (Manifest, error) {
	if err := checkIDs(dstSandbox, dstID); err != nil {
		return Manifest{}, err
	}
	m, err := ReadManifest(ctx, store, accountID, srcSandbox, srcID)
	if err != nil {
		if unreadable(err) {
			err = errors.Join(ErrUnreadable, err)
		}
		return Manifest{}, err
	}
	m.ID = dstID
	if at != nil {
		m.CreatedAt = *at
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Manifest{}, err
	}
	if err := store.Put(ctx, ManifestKey(accountID, dstSandbox, dstID), bytes.NewReader(raw)); err != nil {
		return Manifest{}, fmt.Errorf("volbackup: put manifest: %w", err)
	}
	return m, nil
}

// Restore writes backup m into a new sparse file at dst, checking each
// chunk's hash, and only then gives it dst's name. A dst that exists is
// replaced.
func Restore(ctx context.Context, store storage.StorageBackend, accountID string, m Manifest, dst string) (err error) {
	if !safeID(accountID) {
		return fmt.Errorf("volbackup: invalid account %q", accountID)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("volbackup: restore dir: %w", err)
	}
	tmp := dst + ".restore"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:forbidigo // a node-owned volume path.
	if err != nil {
		return fmt.Errorf("volbackup: create volume: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Truncate(m.SizeBytes); err != nil {
		return fmt.Errorf("volbackup: size volume: %w", err)
	}
	chunks, err := NewChunkReader(store, accountID)
	if err != nil {
		return err
	}
	defer chunks.Close()
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(restoreWorkers)
	for i, hash := range m.Chunks {
		if hash == "" {
			continue
		}
		if gctx.Err() != nil {
			break
		}
		g.Go(func() error {
			start := int64(i) * ChunkBytes
			chunk, err := chunks.Read(gctx, hash, min(int64(ChunkBytes), m.SizeBytes-start))
			if err != nil {
				return fmt.Errorf("volbackup: chunk %d: %w", i, err)
			}
			if _, err := f.WriteAt(chunk, start); err != nil {
				return fmt.Errorf("volbackup: write chunk %d: %w", i, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("volbackup: sync volume: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("volbackup: place volume: %w", err)
	}
	return nil
}

// ErrChunkCorrupt is a chunk whose object does not hold what its hash or
// its manifest says: reading it again does not help.
var ErrChunkCorrupt = errors.New("volbackup: chunk is corrupt")

// ChunkReader reads an account's chunks. It is safe for concurrent use.
type ChunkReader struct {
	store     storage.StorageBackend
	accountID string
	dec       *zstd.Decoder
}

// NewChunkReader reads accountID's chunks from store. Close it after use.
func NewChunkReader(store storage.StorageBackend, accountID string) (*ChunkReader, error) {
	if store == nil || !safeID(accountID) {
		return nil, fmt.Errorf("volbackup: chunks of account %q need a store and a valid account", accountID)
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(restoreWorkers), zstd.WithDecoderMaxMemory(2*ChunkBytes))
	if err != nil {
		return nil, err
	}
	return &ChunkReader{store: store, accountID: accountID, dec: dec}, nil
}

// Close frees the reader's decoders.
func (r *ChunkReader) Close() { r.dec.Close() }

// Read returns the chunk stored under hash, checked against it and against
// size.
func (r *ChunkReader) Read(ctx context.Context, hash string, size int64) ([]byte, error) {
	rc, err := r.store.Get(ctx, ChunkKey(r.accountID, hash))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	packed, err := io.ReadAll(io.LimitReader(rc, 2*ChunkBytes))
	if err != nil {
		return nil, err
	}
	chunk, err := r.dec.DecodeAll(packed, make([]byte, 0, size))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrChunkCorrupt, err)
	}
	if sum := sha256.Sum256(chunk); hex.EncodeToString(sum[:]) != hash {
		return nil, fmt.Errorf("%w: hash mismatch", ErrChunkCorrupt)
	}
	if int64(len(chunk)) != size {
		return nil, fmt.Errorf("%w: %d bytes, want %d", ErrChunkCorrupt, len(chunk), size)
	}
	return chunk, nil
}

// DataChunks counts the chunks that hold data.
func (m Manifest) DataChunks() int {
	n := 0
	for _, h := range m.Chunks {
		if h != "" {
			n++
		}
	}
	return n
}

// ChunkSet lists the distinct chunk hashes m refers to.
func (m Manifest) ChunkSet() map[string]bool {
	out := make(map[string]bool, len(m.Chunks))
	for _, h := range m.Chunks {
		if h != "" {
			out[h] = true
		}
	}
	return out
}

func touches(changed []storage.Range, start, end int64) bool {
	for _, r := range changed {
		if r.Start < end && start < r.End {
			return true
		}
	}
	return false
}

func allZero(b []byte) bool {
	for len(b) >= 8 {
		if b[0]|b[1]|b[2]|b[3]|b[4]|b[5]|b[6]|b[7] != 0 {
			return false
		}
		b = b[8:]
	}
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

func checkIDs(ids ...string) error {
	for _, id := range ids {
		if !safeID(id) {
			return fmt.Errorf("volbackup: invalid id %q", id)
		}
	}
	return nil
}

func safeID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-'; !ok {
			return false
		}
	}
	return true
}
