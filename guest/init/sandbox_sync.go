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
// uses it, and how long a used one stays for another sync of the same
// files; chunks idle longer are dropped. A sync sends its chunks and
// applies them within seconds, and one that finds a chunk gone sends it
// again.
const sandboxChunkMaxAge = time.Hour

// syncReserved is the top-level name of rel a sync never reads or writes:
// the image's template state, which stays out of workspace archives too.
func (s *sandboxServer) syncReserved(rel string) string {
	if rel == "." {
		return s.workspaceArchiveExclude
	}
	return ""
}

// syncTree is an open directory a sync reads or writes: one of the workspace,
// or of a named volume the session writes (ADR-20261228093500 §4).
type syncTree struct {
	root *os.Root
	rel  string
	// reserved is the top-level name the sync never reads or writes.
	reserved string
	cache    wsync.Cache
	// chunkRoot holds the chunk store. A volume's is the workspace, so what
	// a sync parks there never becomes part of a published version.
	chunkRoot *os.Root
	volume    bool
}

func (d *syncTree) Close() {
	_ = d.root.Close()
	if d.chunkRoot != d.root {
		_ = d.chunkRoot.Close()
	}
}

// volumeReserved is the directory mkfs makes at a volume's top.
const volumeReserved = "lost+found"

// openSyncDir opens p's workspace or volume and checks that p is reached
// through no symlink and is not reserved.
func (s *sandboxServer) openSyncDir(p string) (*syncTree, error) {
	d, err := s.openSyncVolume(p)
	if err != nil {
		return nil, err
	}
	if d == nil {
		root, rel, err := s.openWorkspace("path", p)
		if err != nil {
			return nil, err
		}
		d = &syncTree{root: root, rel: rel, reserved: s.syncReserved(rel), cache: s.syncCache, chunkRoot: root}
		if archiveExcludes(s.workspaceArchiveExclude, rel) {
			d.Close()
			return nil, sandboxError(sandboxproto.CodeOutsideWorkspace, "path %q is reserved for template state", p)
		}
	}
	if err := refuseWorkspaceSymlinks(d.root, d.rel, "sync"); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// openSyncVolume opens the named volume p is in when the session writes it,
// or answers nil.
func (s *sandboxServer) openSyncVolume(p string) (*syncTree, error) {
	if !path.IsAbs(p) {
		return nil, nil //nolint:nilnil // not in a volume
	}
	for _, v := range s.namedVolumes {
		rel, inside := sandboxproto.WorkspacePath(v.mountPath, p)
		if !inside {
			continue
		}
		if v.readOnly {
			return nil, sandboxError(sandboxproto.CodeOutsideWorkspace, "volume %s is read-only in this session", v.mountPath)
		}
		unavailable := &sandboxproto.GuestError{Code: sandboxproto.CodeInternal, Message: "the volume is unavailable"}
		root, err := os.OpenRoot(v.mountPath)
		if err != nil {
			return nil, unavailable
		}
		chunks, err := os.OpenRoot(s.workspace)
		if err != nil {
			_ = root.Close()
			return nil, unavailable
		}
		d := &syncTree{root: root, rel: rel, chunkRoot: chunks, volume: true}
		if rel == "." {
			d.reserved = volumeReserved
		}
		return d, nil
	}
	return nil, nil //nolint:nilnil // not in a volume
}

// fileManifest streams rel's manifest, one JSON entry per line.
func (s *sandboxServer) fileManifest(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	root, rel := d.root, d.rel
	if info, err := root.Lstat(rel); err != nil {
		return nil, fileError(rel, err)
	} else if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	m, err := wsync.NewMatcher(req.Ignore)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%v", err)
	}
	if d.reserved != "" {
		m.Reserve(d.reserved)
	}
	res, err := wsync.Scan(ctx, root, rel, wsync.ScanOptions{Matcher: m, Cache: d.cache, Dirs: req.Dirs,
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
	for _, p := range res.Dirs.List() {
		e := wsync.Entry{Path: p, Type: wsync.TypeDir}
		if res.Dirs[p] {
			e.Size = 1
		}
		if err := enc.Encode(&e); err != nil {
			return nil, err
		}
	}
	if err := out.Flush(); err != nil {
		return nil, err
	}
	return sandboxproto.ManifestResult{Entries: len(res.Entries), Bytes: res.Bytes, Dirs: req.Dirs}, nil
}

// fileApply applies the uploaded apply stream to rel.
func (s *sandboxServer) fileApply(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	root, rel := d.root, d.rel
	store, err := s.openChunkStore(d.chunkRoot)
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
		Reserved:   d.reserved,
		MaxEntries: req.MaxEntries,
		MaxBytes:   req.MaxBytes,
		Cache:      d.cache,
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
	if res.Applied && d.volume {
		// The next part of the upload needs the room.
		store.Remove(used)
	}
	if res.Applied {
		// Chunks are not removed by the apply that used them: the store is
		// shared by every sync of the workspace, and another may still need
		// one. Prune drops chunks idle for sandboxChunkMaxAge, and the store
		// directory with the last of them.
		store.Prune(sandboxChunkMaxAge, s.now())
	}
	return res, nil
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
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	root, rel := d.root, d.rel
	var body bytes.Buffer
	if _, err := call.ReadUpload(&body, sandboxproto.MaxChunkHashes*80+sandboxproto.MaxChunkSources*(sandboxproto.MaxPathBytes+4)); err != nil {
		return nil, err
	}
	var in sandboxproto.ChunksMissingRequest
	if err := json.Unmarshal(body.Bytes(), &in); err != nil || len(in.Hashes) > sandboxproto.MaxChunkHashes || len(in.Sources) > sandboxproto.MaxChunkSources {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "the body must be {hashes, sources} within %d hashes and %d sources",
			sandboxproto.MaxChunkHashes, sandboxproto.MaxChunkSources)
	}
	reserved := d.reserved
	for _, src := range in.Sources {
		if !wsync.ValidPath(src) || (reserved != "" && (src == reserved || strings.HasPrefix(src, reserved+"/"))) {
			continue
		}
		if _, err := s.chunkIndex.AddFile(root, path.Join(rel, src)); err != nil {
			return nil, fileError(src, err)
		}
	}
	store, err := s.openChunkStore(d.chunkRoot)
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
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	rel := d.rel
	store, err := s.openChunkStore(d.chunkRoot)
	if err != nil {
		_, _ = call.ReadUpload(io.Discard, sandboxproto.MaxArchiveBytes)
		return nil, syncApplyError(rel, err)
	}
	total := store.Prune(sandboxChunkMaxAge, s.now())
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
			store.Touch(hash) // another sync needs it again: keep it fresh
			return nil
		}
		if total+int64(len(data)) > req.MaxBytes {
			return sandboxError(sandboxproto.CodeTooLarge, "the sync's chunk store is full (%d bytes); finish the sync or wait an hour for it to clear", req.MaxBytes)
		}
		if err := store.Put(hash, data); err != nil {
			return err
		}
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
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	root, rel := d.root, d.rel
	var list bytes.Buffer
	if _, err := call.ReadUpload(&list, sandboxproto.MaxChunksPerPut*80); err != nil {
		return nil, err
	}
	hashes := strings.Fields(list.String())
	if len(hashes) > sandboxproto.MaxChunksPerPut {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "ask for at most %d chunks at once", sandboxproto.MaxChunksPerPut)
	}
	store, err := s.openChunkStore(d.chunkRoot)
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
	d, err := s.openSyncDir(req.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	root, rel := d.root, d.rel
	var list bytes.Buffer
	if _, err := call.ReadUpload(&list, sandboxproto.MaxFetchListBytes); err != nil {
		return nil, err
	}
	paths := strings.FieldsFunc(list.String(), func(r rune) bool { return r == '\n' })
	if len(paths) > req.MaxEntries {
		return nil, sandboxError(sandboxproto.CodeTooLarge, "a fetch names at most %d paths", req.MaxEntries)
	}
	opts := wsync.FetchOptions{Reserved: d.reserved, Cache: d.cache, MaxBytes: req.MaxBytes}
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
