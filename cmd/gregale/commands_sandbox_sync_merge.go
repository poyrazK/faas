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
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/textmerge"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	// sandboxSyncMergeMaxFile bounds a merged file. Files from
	// wsync.ChunkThreshold up travel as chunks and are rarely hand-edited.
	sandboxSyncMergeMaxFile = wsync.ChunkThreshold - 1
	// sandboxSyncBasesMaxBytes bounds the contents kept for one directory
	// pair; files past it are not merged.
	sandboxSyncBasesMaxBytes = 256 << 20
	// sandboxSyncBasesKeep is how long a pair's contents outlast its last
	// sync.
	sandboxSyncBasesKeep = 14 * 24 * time.Hour
	sandboxSyncBasesExt  = ".bases"
)

// sandboxSyncBases is the directory holding the contents of one pair's base,
// a file per SHA-256.
type sandboxSyncBases struct{ dir string }

// openSandboxSyncBases is the contents store beside a pair's base file.
func openSandboxSyncBases(statePath string) sandboxSyncBases {
	if statePath == "" {
		return sandboxSyncBases{}
	}
	return sandboxSyncBases{dir: strings.TrimSuffix(statePath, ".json") + sandboxSyncBasesExt}
}

func (b sandboxSyncBases) get(hash string) ([]byte, bool) {
	if b.dir == "" {
		return nil, false
	}
	//nolint:forbidigo // the CLI's own state file under the user cache directory
	data, err := os.ReadFile(filepath.Join(b.dir, hash))
	return data, err == nil && hashSandboxSyncText(data) == hash
}

func (b sandboxSyncBases) put(hash string, data []byte) error {
	tmp, err := os.CreateTemp(b.dir, ".base-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(b.dir, hash))
}

// keep makes the store hold the text files of base, read from the local
// tree, and nothing else. It is best effort: a file missing from it is a
// conflict when both sides edit it, as before there was a store.
func (b sandboxSyncBases) keep(root *os.Root, base wsync.Index) {
	if b.dir == "" || os.MkdirAll(b.dir, 0o700) != nil {
		return
	}
	have := map[string]bool{}
	entries, _ := os.ReadDir(b.dir)
	for _, e := range entries {
		have[e.Name()] = true
	}
	want := map[string]bool{}
	var total int64
	for _, e := range sortedEntries(base) {
		if !mergeableSandboxSyncEntry(&e) || want[e.Hash] {
			continue
		}
		if total += e.Size; total > sandboxSyncBasesMaxBytes {
			break
		}
		want[e.Hash] = true
		if have[e.Hash] {
			continue
		}
		data, ok := readSandboxSyncFile(root, e)
		if !ok {
			continue // edited since: the next sync has a new version of it
		}
		if !isSandboxSyncText(data) {
			// Recorded empty, so the next sync does not read it again; get
			// answers nothing for it.
			data = nil
		}
		if b.put(e.Hash, data) != nil {
			return
		}
	}
	for name := range have {
		if !want[name] {
			_ = os.Remove(filepath.Join(b.dir, name))
		}
	}
	now := time.Now()
	_ = os.Chtimes(b.dir, now, now)
	pruneSandboxSyncBases(filepath.Dir(b.dir), now)
}

// pruneSandboxSyncBases removes the contents of pairs not synced lately.
func pruneSandboxSyncBases(state string, now time.Time) {
	entries, _ := os.ReadDir(state)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() && strings.HasSuffix(e.Name(), sandboxSyncBasesExt) &&
			now.Sub(info.ModTime()) > sandboxSyncBasesKeep {
			_ = os.RemoveAll(filepath.Join(state, e.Name()))
		}
	}
}

func hashSandboxSyncText(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func mergeableSandboxSyncEntry(e *wsync.Entry) bool {
	return e != nil && e.Type == wsync.TypeFile && e.Size <= sandboxSyncMergeMaxFile
}

// readSandboxSyncFile reads a small local file, if it is still what e says.
func readSandboxSyncFile(root *os.Root, e wsync.Entry) ([]byte, bool) {
	f, err := root.Open(e.Path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, sandboxSyncMergeMaxFile+1))
	return data, err == nil && hashSandboxSyncText(data) == e.Hash
}

func isSandboxSyncText(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

// sandboxSyncMerged are the files a sync merged, by path.
type sandboxSyncMerged struct {
	entries map[string]wsync.Entry
	data    map[string][]byte
	// theirs are the sandbox's contents the merges took in.
	theirs map[string][]byte
}

// planSandboxSyncMerges merges the conflicts of a two-way sync that is not
// told which side wins. It changes nothing on either side.
func planSandboxSyncMerges(ctx context.Context, client *Client, session api.Sandbox, root *os.Root, bases sandboxSyncBases,
	o sandboxSyncOptions, base, local, remote wsync.Index) (sandboxSyncMerged, error) {
	if !o.Merge || o.Direction != wsync.DirectionBoth || (o.OnConflict != wsync.OnConflictFail && o.OnConflict != wsync.OnConflictKeepBoth) {
		return sandboxSyncMerged{}, nil
	}
	conflicts := wsync.PlanSync(base, local, remote, o.Direction, wsync.OnConflictFail).Conflicts
	return mergeSandboxSyncConflicts(ctx, client, session, o.Rel, root, bases, base, local, remote, conflicts)
}

// mergeSandboxSyncConflicts merges what it can of the conflicts.
func mergeSandboxSyncConflicts(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	bases sandboxSyncBases, base, local, remote wsync.Index, conflicts []wsync.Conflict) (sandboxSyncMerged, error) {
	out := sandboxSyncMerged{entries: map[string]wsync.Entry{}, data: map[string][]byte{}, theirs: map[string][]byte{}}
	type texts struct{ base, ours []byte }
	have := map[string]texts{}
	var fetch []string
	for _, c := range conflicts {
		b, l, r := entryAt(base, c.Path), entryAt(local, c.Path), entryAt(remote, c.Path)
		if !mergeableSandboxSyncEntry(b) || !mergeableSandboxSyncEntry(l) || !mergeableSandboxSyncEntry(r) {
			continue
		}
		baseText, ok := bases.get(b.Hash)
		if !ok {
			continue
		}
		if ours, ok := readSandboxSyncFile(root, *l); ok && isSandboxSyncText(ours) {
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
		if !ok || hashSandboxSyncText(text) != remote[p].Hash || !isSandboxSyncText(text) {
			continue // not what the plan saw, or not text: it stays a conflict
		}
		merged, ok := textmerge.Merge(have[p].base, have[p].ours, text)
		if !ok || int64(len(merged)) > sandboxSyncMergeMaxFile || brokeJSON(p, merged, have[p].base, have[p].ours, text) {
			continue
		}
		e := local[p]
		// The executable bit is merged too: the side that changed it wins.
		if l, r, b := local[p], remote[p], base[p]; l.Mode&0o111 != 0 == (b.Mode&0o111 != 0) {
			e.Mode = r.Mode
		}
		e.Size, e.Hash = int64(len(merged)), hashSandboxSyncText(merged)
		out.entries[p], out.data[p], out.theirs[p] = e, merged, text
	}
	return out, nil
}

// brokeJSON reports a merge that left a .json file no longer JSON although
// every version it came from was: two edits a line merge joins into an
// extra or missing comma.
func brokeJSON(p string, merged []byte, from ...[]byte) bool {
	if !strings.EqualFold(filepath.Ext(p), ".json") || json.Valid(merged) {
		return false
	}
	for _, text := range from {
		if !json.Valid(text) {
			return false
		}
	}
	return true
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
		if contents == nil || op.Size > sandboxSyncMergeMaxFile {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(contents, sandboxSyncMergeMaxFile+1))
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
func (m sandboxSyncMerged) write(ctx context.Context, root *os.Root, bases sandboxSyncBases, was wsync.Index, preserve func([]wsync.Replaced) error) (wsync.ApplyResult, error) {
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
	if err == nil && res.Applied && bases.dir != "" {
		// Should the push fail, the next sync merges from these.
		for _, text := range m.theirs {
			_ = bases.put(hashSandboxSyncText(text), text)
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
