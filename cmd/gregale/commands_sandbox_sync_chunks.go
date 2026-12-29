package main

// Chunked transfer for `gregale sandbox session sync` (ADR-20261218140941
// slice 3). A file of wsync.ChunkThreshold bytes or more travels as
// content-defined chunks, and only the chunks the other side lacks are sent:
// the sandbox finds the rest in its chunk store or in its old copy of the
// file, and the CLI in its own store (the user cache directory) or in its
// old copy. Chunks are stored as they arrive, so a transfer cut short
// resumes: the next attempt, or the next sync, asks again what is missing
// and sends only that.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// sandboxSyncChunkBatchBytes caps one chunks-put request.
	sandboxSyncChunkBatchBytes = 32 << 20
	// sandboxSyncChunkAttempts is how many times a chunk transfer is tried.
	sandboxSyncChunkAttempts = 4
	// sandboxSyncChunkMaxAge is how long the local store keeps a chunk.
	sandboxSyncChunkMaxAge = 7 * 24 * time.Hour
	// sandboxSyncChunkIndexEntries caps the chunk locations held in memory.
	sandboxSyncChunkIndexEntries = 1 << 20
)

// sandboxSyncRetryDelay waits before a retry; tests make it instant.
var sandboxSyncRetryDelay = func(attempt int) time.Duration { return time.Duration(attempt) * time.Second }

// sandboxSyncChunkStats counts one side's chunked transfer.
type sandboxSyncChunkStats struct {
	Files      int   `json:"files,omitempty"`
	Chunks     int   `json:"chunks,omitempty"`
	Moved      int   `json:"transferred,omitempty"`
	MovedBytes int64 `json:"transferred_bytes,omitempty"`
	Reused     int   `json:"reused,omitempty"`
}

// retryableSandboxSyncError says whether another attempt may succeed: a
// network failure or a server-side one, not a refusal.
func retryableSandboxSyncError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		s := apiErr.Problem.Status
		return s >= 500 || s == http.StatusTooManyRequests
	}
	var applyErr *wsync.ApplyError
	return !errors.As(err, &applyErr) || applyErr.Code == wsync.ApplyCodeHash
}

// withSandboxSyncRetries runs fn until it succeeds, fails for good or runs
// out of attempts.
func withSandboxSyncRetries(ctx context.Context, what string, fn func() error) error {
	var err error
	for attempt := 1; attempt <= sandboxSyncChunkAttempts; attempt++ {
		if err = fn(); !retryableSandboxSyncError(err) {
			return err
		}
		if attempt < sandboxSyncChunkAttempts {
			_, _ = fmt.Fprintf(osStderr, "%s failed (%v); retrying.\n", what, err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(sandboxSyncRetryDelay(attempt)):
			}
		}
	}
	return err
}

// prepareSandboxChunkedPush chunks the large files among ops (setting
// op.Chunks) and uploads the chunks the sandbox lacks, so the apply stream
// carries only chunk lists for them.
func prepareSandboxChunkedPush(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	ops []wsync.Op, remote wsync.Index) (sandboxSyncChunkStats, error) {
	var stats sandboxSyncChunkStats
	idx := wsync.NewChunkIndex(sandboxSyncChunkIndexEntries)
	var hashes, sources []string
	seen := map[string]bool{}
	for i := range ops {
		op := &ops[i]
		op.Chunks = nil
		if op.Kind != wsync.OpPut || op.Entry.Type != wsync.TypeFile || op.Entry.Size < wsync.ChunkThreshold {
			continue
		}
		if path.IsAbs(rel) && op.Entry.Size > sandboxVolumeSyncBatchBytes {
			continue // sent whole: its chunks may not fit the sandbox's own disk
		}
		refs, err := idx.AddFile(root, op.Path)
		if err != nil {
			return stats, fmt.Errorf("read %s: %w", op.Path, err)
		}
		if len(refs) == 0 {
			continue // gone meanwhile: the stream reports it
		}
		op.Chunks = refs
		stats.Files++
		if r, ok := remote[op.Path]; ok && r.Type == wsync.TypeFile && len(sources) < sandboxproto.MaxChunkSources {
			sources = append(sources, op.Path)
		}
		for _, r := range refs {
			if !seen[r.Hash] {
				seen[r.Hash] = true
				hashes = append(hashes, r.Hash)
			}
		}
	}
	stats.Chunks = len(hashes)
	if len(hashes) == 0 {
		return stats, nil
	}
	sizes := map[string]int64{}
	for _, op := range ops {
		for _, r := range op.Chunks {
			sizes[r.Hash] = r.Size
		}
	}
	missing := func() ([]string, error) {
		var out []string
		srcs := sources
		for start := 0; start < len(hashes); start += sandboxproto.MaxChunkHashes {
			batch := hashes[start:min(start+sandboxproto.MaxChunkHashes, len(hashes))]
			m, err := client.SandboxChunksMissing(ctx, session.ID, session.Token, rel, batch, srcs)
			if err != nil {
				return nil, err
			}
			srcs = nil // the sandbox keeps what it indexed
			out = append(out, m...)
		}
		return out, nil
	}
	sent := map[string]bool{}
	err := withSandboxSyncRetries(ctx, "Sending file chunks", func() error {
		need, err := missing()
		if err != nil {
			return err
		}
		for len(need) > 0 {
			var batch []string
			var bytes int64
			for len(need) > 0 && len(batch) < sandboxproto.MaxChunksPerPut &&
				(len(batch) == 0 || bytes+sizes[need[0]] <= sandboxSyncChunkBatchBytes) {
				bytes += sizes[need[0]]
				batch = append(batch, need[0])
				need = need[1:]
			}
			pr, pw := io.Pipe()
			go func() {
				_ = pw.CloseWithError(wsync.WriteChunks(pw, batch, func(h string) ([]byte, bool) { return idx.Read(root, h) }))
			}()
			err := client.PutSandboxChunks(ctx, session.ID, session.Token, rel, pr)
			_ = pr.CloseWithError(errors.New("upload ended"))
			if err != nil {
				return err
			}
			for _, h := range batch {
				if !sent[h] {
					sent[h] = true
					stats.Moved++
					stats.MovedBytes += sizes[h]
				}
			}
			_, _ = fmt.Fprintf(osStderr, "Sent %d of %d file chunks.\n", stats.Moved, stats.Chunks)
		}
		return nil
	})
	stats.Reused = stats.Chunks - stats.Moved
	return stats, err
}

// openSandboxSyncChunkStore opens the CLI's chunk store, dropping chunks
// older than a week.
func openSandboxSyncChunkStore() (*wsync.ChunkStore, func(), error) {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return nil, nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	store, err := wsync.OpenChunkStore(root, "chunks")
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	store.Prune(sandboxSyncChunkMaxAge, time.Now())
	return store, func() { _ = root.Close() }, nil
}

// sandboxChunkedFetch is a fetched stream held in a temporary file with the
// chunks its chunk lists name at hand.
type sandboxChunkedFetch struct {
	file   *os.File
	store  *wsync.ChunkStore
	source wsync.ChunkSource
	stats  sandboxSyncChunkStats
	done   func()
}

func (f *sandboxChunkedFetch) Close() {
	_ = f.file.Close()
	_ = os.Remove(f.file.Name())
	if f.done != nil {
		f.done()
	}
}

// fetchSandboxChunked fetches paths as a chunked stream, then gets the
// chunks neither the local store nor the old local files hold.
func fetchSandboxChunked(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root, paths []string) (*sandboxChunkedFetch, error) {
	tmp, err := os.CreateTemp("", "gregale-sync-fetch-*")
	if err != nil {
		return nil, err
	}
	out := &sandboxChunkedFetch{file: tmp}
	ok := false
	defer func() {
		if !ok {
			out.Close()
		}
	}()
	body, err := client.FetchSandboxFiles(ctx, session.ID, session.Token, rel, paths, true)
	if err != nil {
		return nil, err
	}
	limit := sandboxproto.MaxFetchListBytes + sandboxTransferMaxBytes()
	n, err := io.Copy(tmp, io.LimitReader(body, limit+1))
	_ = body.Close()
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, fmt.Errorf("the sandbox sent more than %d bytes", limit)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	var hashes, chunked []string
	seen := map[string]bool{}
	sr, err := wsync.NewStreamReader(tmp)
	if err != nil {
		return nil, err
	}
	for {
		op, _, err := sr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(op.Chunks) == 0 {
			continue
		}
		chunked = append(chunked, op.Path)
		for _, r := range op.Chunks {
			if !seen[r.Hash] {
				seen[r.Hash] = true
				hashes = append(hashes, r.Hash)
			}
		}
	}
	_ = sr.Close()
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	out.stats = sandboxSyncChunkStats{Files: len(chunked), Chunks: len(hashes)}
	if len(hashes) == 0 {
		ok = true
		return out, nil
	}
	if out.store, out.done, err = openSandboxSyncChunkStore(); err != nil {
		return nil, fmt.Errorf("open the local chunk store: %w", err)
	}
	idx := wsync.NewChunkIndex(sandboxSyncChunkIndexEntries)
	for _, p := range chunked {
		if _, err := idx.AddFile(root, p); err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
	}
	store := out.store
	out.source = func(h string) ([]byte, bool) {
		if data, ok := store.Get(h); ok {
			return data, true
		}
		return idx.Read(root, h)
	}
	have := func(h string) bool {
		if store.Has(h) {
			return true
		}
		_, ok := idx.Read(root, h)
		return ok
	}
	var need []string
	for _, h := range hashes {
		if !have(h) {
			need = append(need, h)
		}
	}
	err = withSandboxSyncRetries(ctx, "Fetching file chunks", func() error {
		for len(need) > 0 {
			batch := need[:min(sandboxproto.MaxChunksPerPut, len(need))]
			body, err := client.GetSandboxChunks(ctx, session.ID, session.Token, rel, batch)
			if err != nil {
				return err
			}
			_, err = wsync.ReadChunks(body, len(batch), func(h string, data []byte) error {
				if !seen[h] {
					return fmt.Errorf("the sandbox sent chunk %s, which was not asked for", h)
				}
				if !store.Has(h) {
					out.stats.Moved++
					out.stats.MovedBytes += int64(len(data))
				}
				return store.Put(h, data)
			})
			_ = body.Close()
			// keep what arrived, even from a batch cut short
			var left []string
			for _, h := range need {
				if !store.Has(h) {
					left = append(left, h)
				}
			}
			if err != nil {
				need = left
				return err
			}
			if len(left) == len(need) {
				return errors.New("the sandbox sent none of the chunks asked for")
			}
			need = left
			_, _ = fmt.Fprintf(osStderr, "Fetched %d of %d file chunks.\n", out.stats.Chunks-len(need), out.stats.Chunks)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.stats.Reused = out.stats.Chunks - out.stats.Moved
	ok = true
	return out, nil
}
