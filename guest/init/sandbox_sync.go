package main

// Workspace sync (ADR-20261218140941): file_manifest hashes a workspace
// directory's files for a client to compare with its own, and file_apply
// takes a push's changes and applies them only if nothing they replace
// changed since the client read the manifest. Both run pkg/wsync, which the
// CLI runs on its side too.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncCacheEntries bounds the session's cache of file hashes (about
// 200 bytes each), so a rescan of a large repository reads only what
// changed without holding much of a small VM's memory.
const sandboxSyncCacheEntries = 100_000

// sandboxChunkIndexEntries bounds the chunk index (about 150 bytes each,
// some 12 GB of indexed files).
const sandboxChunkIndexEntries = 200_000

// sandboxChunkMaxAge is how long a received chunk waits for the sync that
// uses it; an abandoned transfer's chunks are dropped after it.
const sandboxChunkMaxAge = 24 * time.Hour

// syncReserved is the top-level name of rel a sync never reads or writes:
// the image's template state, which stays out of workspace archives too.
func (s *sandboxServer) syncReserved(rel string) string {
	if rel == "." {
		return s.workspaceArchiveExclude
	}
	return ""
}

// openSyncDir opens the workspace and checks that rel is reached through
// no symlink and is not template state.
func (s *sandboxServer) openSyncDir(p string) (*os.Root, string, error) {
	root, rel, err := s.openWorkspace("path", p)
	if err != nil {
		return nil, "", err
	}
	if archiveExcludes(s.workspaceArchiveExclude, rel) {
		_ = root.Close()
		return nil, "", sandboxError(sandboxproto.CodeOutsideWorkspace, "path %q is reserved for template state", p)
	}
	if err := refuseWorkspaceSymlinks(root, rel, "sync"); err != nil {
		_ = root.Close()
		return nil, "", err
	}
	return root, rel, nil
}

// fileManifest streams rel's manifest, one JSON entry per line.
func (s *sandboxServer) fileManifest(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Lstat(rel); err != nil {
		return nil, fileError(rel, err)
	} else if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	m, err := wsync.NewMatcher(req.Ignore)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%v", err)
	}
	if reserved := s.syncReserved(rel); reserved != "" {
		m.Reserve(reserved)
	}
	res, err := wsync.Scan(ctx, root, rel, wsync.ScanOptions{Matcher: m, Cache: s.syncCache,
		Limits: wsync.ScanLimits{MaxEntries: req.MaxEntries}})
	if errors.Is(err, wsync.ErrScanLimit) {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "%s holds more than %d files to sync; ignore more of it or sync a subdirectory", rel, req.MaxEntries)
	}
	if err != nil {
		return nil, fileError(rel, err)
	}
	out := bufio.NewWriterSize(call.Data(), sandboxproto.ChunkBytes)
	enc := json.NewEncoder(out)
	for i := range res.Entries {
		if err := enc.Encode(&res.Entries[i]); err != nil {
			return nil, err
		}
	}
	if err := out.Flush(); err != nil {
		return nil, err
	}
	return sandboxproto.ManifestResult{Entries: len(res.Entries), Bytes: res.Bytes}, nil
}

// fileApply applies the uploaded apply stream to rel.
func (s *sandboxServer) fileApply(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	store, err := s.openChunkStore(root)
	if err != nil {
		// Read the upload to its end, so the call finishes with this error
		// rather than leaving the host blocked writing to nobody.
		_, _ = call.ReadUpload(io.Discard, sandboxproto.MaxArchiveBytes)
		return nil, syncApplyError(rel, err)
	}
	pr, pw := io.Pipe()
	uploaded := make(chan error, 1)
	go func() {
		_, err := call.ReadUpload(pw, sandboxproto.MaxArchiveBytes)
		_ = pw.CloseWithError(err)
		uploaded <- err
	}()
	var used []string
	res, err := wsync.Apply(ctx, root, rel, pr, wsync.ApplyOptions{
		Chunks: s.chunkSource(root, store),
		OnOp: func(op wsync.StreamOp) error {
			for _, c := range op.Chunks {
				used = append(used, c.Hash)
			}
			return nil
		},
		StagingDir: wsync.StagingPrefix + uuid.NewString(),
		Reserved:   s.syncReserved(rel),
		MaxEntries: req.MaxEntries,
		MaxBytes:   req.MaxBytes,
		Cache:      s.syncCache,
		MkdirAll:   s.mkdirAll,
		Chown:      s.chown,
	})
	// Drain what the host still sends, so the upload ends cleanly.
	_, _ = io.Copy(io.Discard, pr)
	if uploadErr := <-uploaded; uploadErr != nil {
		return nil, uploadErr
	}
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	if res.Applied {
		// Only chunks no other sync still expects: one that uploaded the
		// same chunk applies later. One that was only told the store had a
		// chunk may lose it here; its apply then fails with missing_chunks
		// and its client sends the chunk again.
		store.Remove(s.chunkLeases.release(used))
	}
	return res, nil
}

// sandboxChunkLeaseEntries bounds chunkLeases (a chunk past it is not
// counted, so an apply may remove it under another sync, which then sends
// it again).
const sandboxChunkLeaseEntries = 100_000

// chunkLeases counts, per stored chunk, the chunks_put calls that sent it
// (stored, or found already stored) whose sync has not applied yet. The
// store is shared by every sync of the workspace, so an apply removes a
// chunk only when its count drops to zero; a sync that never applies leaves
// its chunks to Prune. chunks_missing takes no lease: a client asks again
// on every retry, which would keep chunks until Prune.
type chunkLeases struct {
	mu sync.Mutex
	n  map[string]int
}

func (l *chunkLeases) add(hash string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.n == nil {
		l.n = map[string]int{}
	}
	if _, ok := l.n[hash]; ok || len(l.n) < sandboxChunkLeaseEntries {
		l.n[hash]++
	}
}

// release ends one lease on each distinct hash and returns those no sync
// still holds (a hash with no lease, as after a restart, included).
func (l *chunkLeases) release(hashes []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var free []string
	seen := map[string]bool{}
	for _, h := range hashes {
		if seen[h] {
			continue
		}
		seen[h] = true
		if l.n[h] > 1 {
			l.n[h]--
			continue
		}
		delete(l.n, h)
		free = append(free, h)
	}
	return free
}

// clear drops every count, once the store holds no chunk.
func (l *chunkLeases) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.n)
}

// openChunkStore opens the workspace's chunk store, whose directory (made
// with the first chunk) belongs to the session's user like the files a
// sync writes, so the user can remove it.
func (s *sandboxServer) openChunkStore(root *os.Root) (*wsync.ChunkStore, error) {
	store, err := wsync.OpenChunkStore(root, wsync.ChunkStoreDir)
	if err != nil {
		return nil, err
	}
	store.MkdirAll = s.mkdirAll
	return store, nil
}

// chunkSource finds a chunk in the store, then in indexed workspace files.
func (s *sandboxServer) chunkSource(root *os.Root, store *wsync.ChunkStore) wsync.ChunkSource {
	return func(hash string) ([]byte, bool) {
		if data, ok := store.Get(hash); ok {
			return data, true
		}
		return s.chunkIndex.Read(root, hash)
	}
}

// chunksMissing answers which of the uploaded hashes the guest lacks, after
// indexing the source files under rel.
func (s *sandboxServer) chunksMissing(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var body bytes.Buffer
	if _, err := call.ReadUpload(&body, sandboxproto.MaxChunkHashes*80+sandboxproto.MaxChunkSources*(sandboxproto.MaxPathBytes+4)); err != nil {
		return nil, err
	}
	var in sandboxproto.ChunksMissingRequest
	if err := json.Unmarshal(body.Bytes(), &in); err != nil || len(in.Hashes) > sandboxproto.MaxChunkHashes || len(in.Sources) > sandboxproto.MaxChunkSources {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "the body must be {hashes, sources} within %d hashes and %d sources",
			sandboxproto.MaxChunkHashes, sandboxproto.MaxChunkSources)
	}
	reserved := s.syncReserved(rel)
	for _, src := range in.Sources {
		if !wsync.ValidPath(src) || (reserved != "" && (src == reserved || strings.HasPrefix(src, reserved+"/"))) {
			continue
		}
		if _, err := s.chunkIndex.AddFile(root, path.Join(rel, src)); err != nil {
			return nil, fileError(src, err)
		}
	}
	store, err := s.openChunkStore(root)
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	source := s.chunkSource(root, store)
	out := sandboxproto.ChunksMissingResult{Missing: []string{}}
	for _, h := range in.Hashes {
		if !wsync.ValidHash(h) {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%q is not a chunk hash", h)
		}
		if !store.Has(h) {
			if _, ok := source(h); !ok {
				out.Missing = append(out.Missing, h)
			}
		}
	}
	return out, nil
}

// chunksPut keeps the uploaded chunks, within req.MaxBytes in the store.
func (s *sandboxServer) chunksPut(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	store, err := s.openChunkStore(root)
	if err != nil {
		_, _ = call.ReadUpload(io.Discard, sandboxproto.MaxArchiveBytes)
		return nil, syncApplyError(rel, err)
	}
	total := store.Prune(sandboxChunkMaxAge, s.now())
	if total == 0 {
		s.chunkLeases.clear() // the store is empty: no lease holds anything
	}
	pr, pw := io.Pipe()
	uploaded := make(chan error, 1)
	go func() {
		_, err := call.ReadUpload(pw, sandboxproto.MaxArchiveBytes)
		_ = pw.CloseWithError(err)
		uploaded <- err
	}()
	var res sandboxproto.ChunksPutResult
	_, err = wsync.ReadChunks(pr, sandboxproto.MaxChunksPerPut, func(hash string, data []byte) error {
		if store.Has(hash) {
			s.chunkLeases.add(hash)
			return nil
		}
		if total+int64(len(data)) > req.MaxBytes {
			return sandboxError(sandboxproto.CodeTooLarge, "the sync's chunk store is full (%d bytes); finish the sync or wait a day for it to clear", req.MaxBytes)
		}
		if err := store.Put(hash, data); err != nil {
			return err
		}
		s.chunkLeases.add(hash)
		total += int64(len(data))
		res.Stored++
		res.Bytes += int64(len(data))
		return nil
	})
	_, _ = io.Copy(io.Discard, pr)
	if uploadErr := <-uploaded; uploadErr != nil {
		return nil, uploadErr
	}
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	return res, nil
}

// chunksGet streams the uploaded hashes' chunks.
func (s *sandboxServer) chunksGet(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var list bytes.Buffer
	if _, err := call.ReadUpload(&list, sandboxproto.MaxChunksPerPut*80); err != nil {
		return nil, err
	}
	hashes := strings.Fields(list.String())
	if len(hashes) > sandboxproto.MaxChunksPerPut {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "ask for at most %d chunks at once", sandboxproto.MaxChunksPerPut)
	}
	store, err := s.openChunkStore(root)
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	if err := wsync.WriteChunks(call.Data(), hashes, s.chunkSource(root, store)); err != nil {
		return nil, syncApplyError(rel, err)
	}
	return sandboxproto.FetchResult{Entries: len(hashes)}, nil
}

// fileFetch streams the current contents of the uploaded paths under rel.
func (s *sandboxServer) fileFetch(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	var list bytes.Buffer
	if _, err := call.ReadUpload(&list, sandboxproto.MaxFetchListBytes); err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(list.String(), func(r rune) bool { return r == '\n' })
	if len(paths) > req.MaxEntries {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "a fetch names at most %d paths", req.MaxEntries)
	}
	opts := wsync.FetchOptions{Reserved: s.syncReserved(rel), Cache: s.syncCache, MaxBytes: req.MaxBytes}
	if req.Chunked {
		opts.Index = s.chunkIndex
	}
	err = wsync.WriteFetchStream(call.Data(), root, rel, paths, opts)
	if err != nil {
		return nil, syncApplyError(rel, err)
	}
	return sandboxproto.FetchResult{Entries: len(paths)}, nil
}

// syncApplyError maps wsync's refusals to the codes the host shows.
func syncApplyError(rel string, err error) error {
	var guest *sandboxproto.GuestError
	if errors.As(err, &guest) {
		return err
	}
	var ae *wsync.ApplyError
	if !errors.As(err, &ae) {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrExist) {
			return fileError(rel, err)
		}
		return err
	}
	code := map[string]string{
		wsync.ApplyCodeInvalid:      sandboxproto.CodeInvalidRequest,
		wsync.ApplyCodeTooLarge:     sandboxproto.CodeTooLarge,
		wsync.ApplyCodeHash:         sandboxproto.CodeInvalidRequest,
		wsync.ApplyCodeOutside:      sandboxproto.CodeOutsideWorkspace,
		wsync.ApplyCodeIsADir:       sandboxproto.CodeIsADirectory,
		wsync.ApplyCodeNotADir:      sandboxproto.CodeNotADirectory,
		wsync.ApplyCodeMissingChunk: sandboxproto.CodeMissingChunks,
	}[ae.Code]
	if code == "" {
		code = sandboxproto.CodeInternal
	}
	return sandboxError(code, "%s", ae.Message)
}
