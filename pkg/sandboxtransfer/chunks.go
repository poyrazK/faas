package sandboxtransfer

// Large files (ADR-20261218140941 amendment 18). As in a sync, a file of
// wsync.ChunkThreshold bytes or more travels as content-defined chunks, and
// only those the target lacks are sent: a fork that changed a line of a large
// file sends that part of it. Each request that arrives is kept, so a
// transfer cut short sends less the next time.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// chunkBatchBytes caps one chunks request.
	chunkBatchBytes = 32 << 20
	chunkAttempts   = 4
)

// chunkRetryDelay waits before a retry; tests make it instant.
var chunkRetryDelay = func(attempt int) time.Duration { return time.Duration(attempt) * time.Second }

// Chunks counts the large files' pieces: of Total distinct ones,
// Transferred were sent and the target had the others.
type Chunks struct {
	Total       int `json:"chunks"`
	Transferred int `json:"transferred"`
	Reused      int `json:"reused"`
}

// errWhole is a sandbox that does not know chunks: files go whole.
var errWhole = errors.New("the sandbox does not take chunks")

// sendChunks sets the chunks of the large files among ops and sends those
// the target lacks. It answers how many bytes it sent, and refuses, before
// it sends any, more than most.
func sendChunks(ctx context.Context, client *api.Client, o Options, ops []wsync.Op, target wsync.Index, most int64) (*Chunks, int64, error) {
	var large, sources []string
	at := map[string]int{}
	for i, op := range ops {
		if op.Kind != wsync.OpPut || op.Entry.Type != wsync.TypeFile || op.Entry.Size < wsync.ChunkThreshold {
			continue
		}
		at[op.Path] = i
		large = append(large, op.Path)
		if old, ok := target[op.Path]; ok && old.Type == wsync.TypeFile && len(sources) < sandboxproto.MaxChunkSources {
			sources = append(sources, op.Path)
		}
	}
	if len(large) == 0 {
		return nil, 0, nil
	}
	lists, err := chunkLists(ctx, client, o.From, large, ops, at)
	if err != nil {
		return nil, 0, err
	}
	sizes := map[string]int64{}
	var hashes []string
	for _, p := range large {
		for _, c := range lists[p] {
			if _, seen := sizes[c.Hash]; !seen {
				sizes[c.Hash] = c.Size
				hashes = append(hashes, c.Hash)
			}
		}
	}
	missing, err := chunksMissing(ctx, client, o.To, hashes, sources)
	if err != nil {
		return nil, 0, err
	}
	var bytes int64
	for _, h := range missing {
		bytes += sizes[h]
	}
	if bytes > most {
		return nil, bytes, nil // the caller refuses it
	}
	count := &Chunks{Total: len(hashes), Transferred: len(missing), Reused: len(hashes) - len(missing)}
	for attempt := 1; len(missing) > 0; attempt++ {
		if err = relayChunks(ctx, client, o, missing, sizes); err == nil {
			break
		}
		if !retryable(err) || attempt == chunkAttempts {
			return nil, 0, err
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(chunkRetryDelay(attempt)):
		}
		if missing, err = chunksMissing(ctx, client, o.To, hashes, nil); err != nil {
			return nil, 0, err
		}
	}
	for p, i := range at {
		ops[i].Chunks = lists[p]
	}
	return count, bytes, nil
}

// chunkLists reads the chunks of the source's large files.
func chunkLists(ctx context.Context, client *api.Client, from End, large []string, ops []wsync.Op, at map[string]int) (map[string][]wsync.ChunkRef, error) {
	body, err := client.FetchSandboxFiles(ctx, from.SandboxID, from.Token, from.Dir, large, true)
	if err != nil {
		return nil, fmt.Errorf("read the large files: %w", err)
	}
	defer func() { _ = body.Close() }()
	in, err := wsync.NewStreamReader(body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	out := make(map[string][]wsync.ChunkRef, len(large))
	for {
		op, _, err := in.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		i, asked := at[op.Path]
		if !asked || op.Version() != ops[i].Entry.Version() {
			return nil, fmt.Errorf("%s: %w", op.Path, wsync.ErrChanged)
		}
		if len(op.Chunks) == 0 {
			return nil, errWhole
		}
		out[op.Path] = op.Chunks
	}
	if len(out) != len(large) {
		return nil, wsync.ErrChanged
	}
	return out, nil
}

func chunksMissing(ctx context.Context, client *api.Client, to End, hashes, sources []string) ([]string, error) {
	asked := make(map[string]bool, len(hashes))
	for _, h := range hashes {
		asked[h] = true
	}
	var out []string
	for start := 0; start < len(hashes); start += sandboxproto.MaxChunkHashes {
		batch := hashes[start:min(start+sandboxproto.MaxChunkHashes, len(hashes))]
		missing, err := client.SandboxChunksMissing(ctx, to.SandboxID, to.Token, to.Dir, batch, sources)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxUnsupported {
			return nil, errWhole
		}
		if err != nil {
			return nil, err
		}
		sources = nil // the sandbox keeps what it indexed
		for _, h := range missing {
			if asked[h] { // a sandbox names only what it was asked about
				out = append(out, h)
				delete(asked, h)
			}
		}
	}
	return out, nil
}

// relayChunks hands chunks from the source to the target as they come; the
// target checks each against its hash.
func relayChunks(ctx context.Context, client *api.Client, o Options, need []string, sizes map[string]int64) error {
	for len(need) > 0 {
		n, size := 0, int64(0)
		for n < len(need) && n < sandboxproto.MaxChunksPerPut && (n == 0 || size+sizes[need[n]] <= chunkBatchBytes) {
			size += sizes[need[n]]
			n++
		}
		body, err := client.GetSandboxChunks(ctx, o.From.SandboxID, o.From.Token, o.From.Dir, need[:n])
		if err != nil {
			return err
		}
		err = client.PutSandboxChunks(ctx, o.To.SandboxID, o.To.Token, o.To.Dir, body)
		_ = body.Close()
		if err != nil {
			return err
		}
		need = need[n:]
	}
	return nil
}

// retryable says whether another attempt may succeed: a failure of the
// network or the server, not a refusal.
func retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *api.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.Status >= 500 || apiErr.Problem.Status == http.StatusTooManyRequests
	}
	return true
}
