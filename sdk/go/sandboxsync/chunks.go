//go:build go1.25

package sandboxsync

// Chunked transfer (ADR-20261218140941 slice 3, amendment 8), as the gregale
// CLI does it: a file of wsync.ChunkThreshold bytes or more travels as
// content-defined chunks, and only the chunks the other side lacks are sent.
// Chunks are stored as they arrive, on both sides, so a sync cut short
// resumes with the next one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

const (
	// The guest's limits on one request (the platform's pkg/sandboxproto).
	maxChunkHashes   = 20_000
	maxChunkSources  = 10_000
	maxChunksPerCall = 4096

	chunkBatchBytes = 32 << 20
	chunkAttempts   = 4
	// chunkMaxAge is how long the local store keeps a chunk a stopped sync
	// left; chunkIndexEntries caps the chunk locations held in memory.
	chunkMaxAge       = 7 * 24 * time.Hour
	chunkIndexEntries = 1 << 20
)

// retryDelay waits before a retry; tests make it instant.
var retryDelay = func(attempt int) time.Duration { return time.Duration(attempt) * 500 * time.Millisecond }

// Chunks counts one side's large files, sent as chunks: Transferred of the
// Total distinct chunks moved, and the other side had the Reused ones.
type Chunks struct {
	Total       int `json:"chunks"`
	Transferred int `json:"transferred"`
	Reused      int `json:"reused"`
}

// retryable says whether another attempt may succeed: a network failure or
// a server-side one, not a refusal.
func retryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return (apiErr.Status >= 500 && apiErr.Code != codeUnsupported) || apiErr.Status == http.StatusTooManyRequests
	}
	var applyErr *wsync.ApplyError
	return !errors.As(err, &applyErr) || applyErr.Code == wsync.ApplyCodeHash
}

func withRetries(ctx context.Context, fn func() error) error {
	for attempt := 1; ; attempt++ {
		err := fn()
		if !retryable(err) || attempt == chunkAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelay(attempt)):
		}
	}
}

// pushChunks cuts the large files among ops (setting op.Chunks) and sends
// the chunks the sandbox lacks, so the apply stream carries only their lists.
// A sandbox from before chunks gets whole files.
func (s *session) pushChunks(ctx context.Context, rel string, root *os.Root, ops []wsync.Op, remote wsync.Index) (*Chunks, error) {
	idx := wsync.NewChunkIndex(chunkIndexEntries)
	sizes := map[string]int64{}
	var hashes, sources []string
	for i := range ops {
		op := &ops[i]
		op.Chunks = nil
		if op.Kind != wsync.OpPut || op.Entry.Type != wsync.TypeFile || op.Entry.Size < wsync.ChunkThreshold {
			continue
		}
		refs, err := idx.AddFile(root, op.Path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", op.Path, err)
		}
		op.Chunks = refs // none when it is gone meanwhile: the stream reports it
		if r, ok := remote[op.Path]; ok && r.Type == wsync.TypeFile && len(sources) < maxChunkSources {
			sources = append(sources, op.Path)
		}
		for _, r := range refs {
			if _, seen := sizes[r.Hash]; !seen {
				sizes[r.Hash] = r.Size
				hashes = append(hashes, r.Hash)
			}
		}
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	sent := map[string]bool{}
	err := withRetries(ctx, func() error {
		need, err := s.chunksMissing(ctx, rel, hashes, sources)
		if err != nil {
			return err
		}
		for len(need) > 0 {
			n, size := 0, int64(0)
			for n < len(need) && n < maxChunksPerCall && (n == 0 || size+sizes[need[n]] <= chunkBatchBytes) {
				size += sizes[need[n]]
				n++
			}
			var buf bytes.Buffer
			if err := wsync.WriteChunks(&buf, need[:n], func(h string) ([]byte, bool) { return idx.Read(root, h) }); err != nil {
				return err
			}
			body, err := s.data(ctx, http.MethodPost, "/files:chunks-put", url.Values{"path": {rel}}, "application/gzip", "application/json", buf.Bytes())
			if err != nil {
				return err
			}
			_ = body.Close()
			for _, h := range need[:n] {
				sent[h] = true
			}
			need = need[n:]
		}
		return nil
	})
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == codeUnsupported {
		for i := range ops {
			ops[i].Chunks = nil
		}
		return nil, nil
	}
	return &Chunks{Total: len(hashes), Transferred: len(sent), Reused: len(hashes) - len(sent)}, err
}

func (s *session) chunksMissing(ctx context.Context, rel string, hashes, sources []string) ([]string, error) {
	var missing []string
	for start := 0; start < len(hashes); start += maxChunkHashes {
		req, err := json.Marshal(map[string][]string{"hashes": hashes[start:min(start+maxChunkHashes, len(hashes))], "sources": sources})
		if err != nil {
			return nil, err
		}
		body, err := s.data(ctx, http.MethodPost, "/files:chunks-missing", url.Values{"path": {rel}}, "application/json", "application/json", req)
		if err != nil {
			return nil, err
		}
		var out struct {
			Missing []string `json:"missing"`
		}
		err = json.NewDecoder(body).Decode(&out)
		_ = body.Close()
		if err != nil {
			return nil, fmt.Errorf("read the missing chunks: %w", err)
		}
		missing = append(missing, out.Missing...)
		sources = []string{} // the sandbox keeps what it indexed
	}
	return missing, nil
}

// fetched is a fetched apply stream in a temporary file, with the chunks its
// chunk lists name at hand.
type fetched struct {
	file   *os.File
	dir    *os.Root // the state directory, holding the chunk store
	store  *wsync.ChunkStore
	source wsync.ChunkSource
	hashes []string
	chunks *Chunks
}

func (f *fetched) Close() {
	_ = f.file.Close()
	_ = os.Remove(f.file.Name())
	if f.dir != nil {
		_ = f.dir.Close()
	}
}

// fetch gets paths as a chunked stream, then the chunks neither the local
// store nor the old local files hold.
func (s *session) fetch(ctx context.Context, rel string, root *os.Root, paths []string, stateDir string) (*fetched, error) {
	tmp, err := os.CreateTemp("", "gregale-sync-fetch-*")
	if err != nil {
		return nil, err
	}
	f := &fetched{file: tmp}
	if err := s.fetchInto(ctx, f, rel, root, paths, stateDir); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (s *session) fetchInto(ctx context.Context, f *fetched, rel string, root *os.Root, paths []string, stateDir string) error {
	body, err := s.data(ctx, http.MethodPost, "/files:fetch", url.Values{"path": {rel}, "chunked": {"true"}}, "text/plain", "application/gzip",
		[]byte(strings.Join(paths, "\n")+"\n"))
	if err != nil {
		return err
	}
	// Room for the stream's headers and chunk lists over the contents.
	limit := MaxTransferBytes + 64<<20
	n, err := io.Copy(f.file, io.LimitReader(body, limit+1))
	_ = body.Close()
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("the sandbox sent more than %d bytes", limit)
	}
	chunked, err := f.readChunkLists()
	if err != nil || len(f.hashes) == 0 {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	if f.dir, err = os.OpenRoot(stateDir); err != nil {
		return err
	}
	if f.store, err = wsync.OpenChunkStore(f.dir, "chunks"); err != nil {
		return fmt.Errorf("open the local chunk store: %w", err)
	}
	f.store.Prune(chunkMaxAge, time.Now())
	idx := wsync.NewChunkIndex(chunkIndexEntries)
	for _, p := range chunked {
		if _, err := idx.AddFile(root, p); err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}
	}
	f.source = func(h string) ([]byte, bool) {
		if data, ok := f.store.Get(h); ok {
			return data, true
		}
		return idx.Read(root, h)
	}
	return s.getChunks(ctx, rel, f)
}

// readChunkLists lists the stream's chunked files and their distinct chunks,
// leaving the file at its start.
func (f *fetched) readChunkLists() (chunked []string, err error) {
	if _, err := f.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	sr, err := wsync.NewStreamReader(f.file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sr.Close() }()
	seen := map[string]bool{}
	for {
		op, _, err := sr.Next()
		if errors.Is(err, io.EOF) {
			_, err := f.file.Seek(0, io.SeekStart)
			return chunked, err
		}
		if err != nil {
			return nil, err
		}
		if len(op.Chunks) > 0 {
			chunked = append(chunked, op.Path)
		}
		for _, r := range op.Chunks {
			if !seen[r.Hash] {
				seen[r.Hash] = true
				f.hashes = append(f.hashes, r.Hash)
			}
		}
	}
}

// getChunks fetches the chunks f.source does not find into the store.
func (s *session) getChunks(ctx context.Context, rel string, f *fetched) error {
	need := map[string]bool{}
	for _, h := range f.hashes {
		if _, ok := f.source(h); !ok {
			need[h] = true
		}
	}
	f.chunks = &Chunks{Total: len(f.hashes), Transferred: len(need), Reused: len(f.hashes) - len(need)}
	return withRetries(ctx, func() error {
		for len(need) > 0 {
			var batch []string
			for _, h := range f.hashes {
				if need[h] && len(batch) < maxChunksPerCall {
					batch = append(batch, h)
				}
			}
			body, err := s.data(ctx, http.MethodPost, "/files:chunks-get", url.Values{"path": {rel}}, "text/plain", "application/gzip",
				[]byte(strings.Join(batch, "\n")+"\n"))
			if err != nil {
				return err
			}
			before := len(need)
			// What arrived is kept, even from a batch cut short.
			_, err = wsync.ReadChunks(body, len(batch), func(h string, data []byte) error {
				if !need[h] {
					return fmt.Errorf("the sandbox sent chunk %s, which was not asked for", h)
				}
				if err := f.store.Put(h, data); err != nil {
					return err
				}
				delete(need, h)
				return nil
			})
			_ = body.Close()
			if err != nil {
				return err
			}
			if len(need) == before {
				return errors.New("the sandbox sent none of the chunks asked for")
			}
		}
		return nil
	})
}
