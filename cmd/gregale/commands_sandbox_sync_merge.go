package main

// Merging edits of one text file (ADR-20261218140941 amendment 5). A sync
// keeps the contents both sides agreed on, so a file edited on both sides
// since can be merged by lines when the edits are apart. The merged file is
// written here (the version it replaces goes to the local trash) and pushed
// in place of the sandbox's. Anything else stays a conflict.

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

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/textmerge"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncMerged are the files a sync merged, by path.
type sandboxSyncMerged struct {
	entries map[string]wsync.Entry
	data    map[string][]byte
	// theirs are the sandbox's contents the merges took in.
	theirs map[string][]byte
}

// planSandboxSyncMerges merges the conflicts of a two-way sync that is not
// told which side wins. It changes nothing on either side.
func planSandboxSyncMerges(ctx context.Context, client *Client, session api.Sandbox, root *os.Root, bases *wsync.Bases,
	o sandboxSyncOptions, base, local, remote wsync.Index) (sandboxSyncMerged, error) {
	if !o.Merge || o.Direction != wsync.DirectionBoth || (o.OnConflict != wsync.OnConflictFail && o.OnConflict != wsync.OnConflictKeepBoth) {
		return sandboxSyncMerged{}, nil
	}
	conflicts := wsync.PlanSync(base, local, remote, o.Direction, wsync.OnConflictFail).Conflicts
	return mergeSandboxSyncConflicts(ctx, client, session, o.Rel, root, bases, base, local, remote, conflicts)
}

// mergeSandboxSyncConflicts merges what it can of the conflicts.
func mergeSandboxSyncConflicts(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	bases *wsync.Bases, base, local, remote wsync.Index, conflicts []wsync.Conflict) (sandboxSyncMerged, error) {
	out := sandboxSyncMerged{entries: map[string]wsync.Entry{}, data: map[string][]byte{}, theirs: map[string][]byte{}}
	type texts struct{ base, ours []byte }
	have := map[string]texts{}
	var fetch []string
	for _, c := range conflicts {
		b, l, r := entryAt(base, c.Path), entryAt(local, c.Path), entryAt(remote, c.Path)
		if !wsync.Mergeable(b) || !wsync.Mergeable(l) || !wsync.Mergeable(r) {
			continue
		}
		baseText, ok := bases.Get(b.Hash)
		if !ok {
			continue
		}
		if ours, ok := wsync.ReadEntry(root, *l); ok && wsync.IsText(ours) {
			have[c.Path] = texts{baseText, ours}
			fetch = append(fetch, c.Path)
		}
	}
	if len(fetch) == 0 {
		return out, nil
	}
	theirs, err := fetchSandboxSyncTexts(ctx, client, session, rel, root, fetch)
	if err != nil {
		return out, err
	}
	for _, p := range fetch {
		text, ok := theirs[p]
		if !ok || hashSandboxSyncText(text) != remote[p].Hash || !wsync.IsText(text) {
			continue // not what the plan saw, or not text: it stays a conflict
		}
		merged, ok := textmerge.Merge(have[p].base, have[p].ours, text)
		if !ok || int64(len(merged)) > wsync.MergeMaxBytes || wsync.BrokeJSON(p, merged, have[p].base, have[p].ours, text) {
			continue
		}
		out.entries[p], out.data[p], out.theirs[p] = wsync.MergedEntry(base[p], local[p], remote[p], merged), merged, text
	}
	return out, nil
}

func hashSandboxSyncText(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func entryAt(idx wsync.Index, p string) *wsync.Entry {
	if e, ok := idx[p]; ok {
		return &e
	}
	return nil
}

// fetchSandboxSyncTexts reads small sandbox files into memory.
func fetchSandboxSyncTexts(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root, paths []string) (map[string][]byte, error) {
	fetched, err := fetchSandboxChunked(ctx, client, session, rel, root, paths)
	if err != nil {
		return nil, err
	}
	defer fetched.Close()
	sr, err := wsync.NewStreamReader(fetched.file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sr.Close() }()
	out := map[string][]byte{}
	for {
		op, contents, err := sr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if contents == nil || op.Size > wsync.MergeMaxBytes {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(contents, wsync.MergeMaxBytes+1))
		if err != nil {
			return nil, err
		}
		out[op.Path] = data
	}
}

// rebase answers the base and local tree as they are once the merges are
// written here: the sandbox's version is the one last agreed on, and the
// merged file a local edit of it, which a sync pushes.
func (m sandboxSyncMerged) rebase(base, local, remote wsync.Index) (wsync.Index, wsync.Index) {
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
func (m sandboxSyncMerged) write(ctx context.Context, root *os.Root, bases *wsync.Bases, was wsync.Index, preserve func([]wsync.Replaced) error) (wsync.ApplyResult, error) {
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
	for _, e := range sortedEntries(m.entries) {
		if err := errors.Join(from.MkdirAll(filepath.Dir(e.Path), 0o700), from.WriteFile(e.Path, m.data[e.Path], 0o600)); err != nil {
			return wsync.ApplyResult{}, err
		}
		old := was[e.Path]
		ops = append(ops, wsync.Op{Kind: wsync.OpPut, Path: e.Path, Entry: e, Base: old.Version()})
	}
	var stream bytes.Buffer
	if err := wsync.WriteStream(&stream, from, ops, false); err != nil {
		return wsync.ApplyResult{}, err
	}
	res, err := wsync.Apply(ctx, root, ".", &stream, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(),
		MaxEntries: len(ops), MaxBytes: sandboxTransferMaxBytes(), Preserve: preserve})
	if err == nil && res.Applied {
		// Should the push fail, the next sync merges from these.
		for _, text := range m.theirs {
			_ = bases.Put(hashSandboxSyncText(text), text)
		}
	}
	return res, err
}

func (m sandboxSyncMerged) paths() []string {
	var out []string
	for _, e := range sortedEntries(m.entries) {
		out = append(out, e.Path)
	}
	return out
}
