//go:build go1.25

package sandboxsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"

	"github.com/gregale-dev/gregale-go/internal/textmerge"
	"github.com/gregale-dev/gregale-go/internal/wsync"
)

// merged are the text files both sides edited that a sync merged, by path:
// each one's entry and contents, and the sandbox's contents it took in.
type merged struct {
	entries      map[string]wsync.Entry
	data, theirs map[string][]byte
}

// merge merges what it can of the conflicts, changing nothing on either
// side. What it leaves stays a conflict.
func (s *session) merge(ctx context.Context, rel string, root *os.Root, bases *wsync.Bases, conflicts []wsync.Conflict,
	base, local, remote wsync.Index, stateDir string) (merged, error) {
	out := merged{entries: map[string]wsync.Entry{}, data: map[string][]byte{}, theirs: map[string][]byte{}}
	type texts struct{ base, ours []byte }
	have := map[string]texts{}
	var paths []string
	for _, c := range conflicts {
		b, l, r := entryAt(base, c.Path), entryAt(local, c.Path), entryAt(remote, c.Path)
		if !wsync.Mergeable(b) || !wsync.Mergeable(l) || !wsync.Mergeable(r) {
			continue
		}
		was, ok := bases.Get(b.Hash)
		if !ok {
			continue
		}
		if ours, ok := wsync.ReadEntry(root, *l); ok && wsync.IsText(ours) {
			have[c.Path] = texts{was, ours}
			paths = append(paths, c.Path)
		}
	}
	if len(paths) == 0 {
		return out, nil
	}
	f, err := s.fetch(ctx, rel, root, paths, stateDir)
	if err != nil {
		return out, err
	}
	defer f.Close()
	sr, err := wsync.NewStreamReader(f.file)
	if err != nil {
		return out, err
	}
	defer func() { _ = sr.Close() }()
	for {
		op, contents, err := sr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		h, asked := have[op.Path]
		if !asked || contents == nil || op.Size > wsync.MergeMaxBytes {
			continue
		}
		theirs, err := io.ReadAll(io.LimitReader(contents, wsync.MergeMaxBytes+1))
		if err != nil {
			return out, err
		}
		if hashText(theirs) != remote[op.Path].Hash || !wsync.IsText(theirs) {
			continue // not what the plan saw, or not text
		}
		text, ok := textmerge.Merge(h.base, h.ours, theirs)
		if !ok || len(text) > wsync.MergeMaxBytes || wsync.BrokeJSON(op.Path, text, h.base, h.ours, theirs) {
			continue
		}
		out.entries[op.Path] = wsync.MergedEntry(base[op.Path], local[op.Path], remote[op.Path], text)
		out.data[op.Path], out.theirs[op.Path] = text, theirs
	}
}

func entryAt(idx wsync.Index, p string) *wsync.Entry {
	if e, ok := idx[p]; ok {
		return &e
	}
	return nil
}

func hashText(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// rebase answers the base and local tree as they are once the merges are
// written here: the sandbox's version is the one last agreed on, and the
// merged file a local edit of it, which the sync pushes.
func (m merged) rebase(base, local, remote wsync.Index) (wsync.Index, wsync.Index) {
	if len(m.entries) == 0 {
		return base, local
	}
	base, local = maps.Clone(base), maps.Clone(local)
	for p, e := range m.entries {
		base[p], local[p] = remote[p], e
	}
	return base, local
}

// write writes the merged files here, each in place of the version it was
// merged from; one edited since is a conflict, and then none is written.
func (m merged) write(ctx context.Context, root *os.Root, bases *wsync.Bases, was wsync.Index, preserve func([]wsync.Replaced) error) (wsync.ApplyResult, error) {
	dir, err := os.MkdirTemp("", "gregale-sync-merge-*")
	if err != nil {
		return wsync.ApplyResult{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	from, err := os.OpenRoot(dir)
	if err != nil {
		return wsync.ApplyResult{}, err
	}
	defer func() { _ = from.Close() }()
	var ops []wsync.Op
	for _, e := range sortedIndex(m.entries) {
		if err := errors.Join(from.MkdirAll(filepath.Dir(filepath.FromSlash(e.Path)), 0o700), from.WriteFile(e.Path, m.data[e.Path], 0o600)); err != nil {
			return wsync.ApplyResult{}, err
		}
		old := was[e.Path]
		ops = append(ops, wsync.Op{Kind: wsync.OpPut, Path: e.Path, Entry: e, Base: old.Version()})
	}
	var stream bytes.Buffer
	if err := wsync.WriteStream(&stream, from, ops, false); err != nil {
		return wsync.ApplyResult{}, err
	}
	res, err := wsync.Apply(ctx, root, ".", &stream, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + wsync.NewID(),
		MaxEntries: len(ops), MaxBytes: MaxTransferBytes, Preserve: preserve})
	if err == nil && res.Applied {
		// Should the push fail, the next sync merges from these.
		for _, text := range m.theirs {
			_ = bases.Put(hashText(text), text)
		}
	}
	return res, err
}
