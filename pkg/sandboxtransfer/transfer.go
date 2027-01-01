// Package sandboxtransfer brings the file changes of one sandbox session
// into another (ADR-20261218140941 amendment 16), for an agent that has no
// local directory to sync both with, or that forked a session and wants one
// fork's work back.
//
// The plan is a workspace sync's, one way: it compares both manifests with
// the state both trees last had in common (ancestor.go), so only what changed
// in the source is written, and a file changed in both is a conflict. Files stream from one sandbox to the
// other through the caller and are not kept there.
package sandboxtransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// Conflict policies.
const (
	OnConflictFail = "fail"
	// OnConflictFrom takes the source's version of what does not merge.
	OnConflictFrom = "from"
	// OnConflictTo keeps the target's, and records the source's as seen.
	OnConflictTo = "to"
)

// Refused is an error that says what the caller can change. Its text names
// nothing but the caller's own paths.
type Refused string

func (e Refused) Error() string { return string(e) }

func refused(format string, args ...any) error { return Refused(fmt.Sprintf(format, args...)) }

// End is one side of a transfer.
type End struct {
	SandboxID string
	// Token is the session's data-plane token.
	Token string
	// Dir is relative to /workspace; "." is all of it.
	Dir string
}

// Options are a transfer's inputs.
type Options struct {
	From, To   End
	OnConflict string
	// Only picks the paths to take; nil takes all.
	Only wsync.Selection
	// AllowDeletes makes deletes over the bulk-delete limit.
	AllowDeletes bool
	// NoMerge leaves a text file edited in both a conflict.
	NoMerge bool
	DryRun  bool
	// MaxEntries bounds each side's file count, MaxBytes what is sent.
	MaxEntries int
	MaxBytes   int64
}

// opMerge is a text file edited in both, written with both sides' edits.
const opMerge = "merge"

// Change is one change to the target.
type Change struct {
	// Op is put, delete or merge, or, for an empty directory, mkdir or
	// rmdir.
	Op   string `json:"op"`
	Path string `json:"path"`
	// Version is the source's version, which Only takes.
	Version string `json:"version,omitempty"`
}

// Conflict is a path that changed in both sandboxes since they last agreed.
type Conflict struct {
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`
	// Base is Absent also when it is not known.
	Base string `json:"base"`
}

// Result is what a transfer did, or would do.
type Result struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Applied is false when it stopped and changed nothing.
	Applied bool `json:"applied"`
	DryRun  bool `json:"dry_run,omitempty"`
	// First is a transfer between sandboxes with no known common
	// state: a file that differs is then a conflict.
	First   bool     `json:"first,omitempty"`
	Changes []Change `json:"changes"`
	Written int      `json:"written"`
	Deleted int      `json:"deleted"`
	Bytes   int64    `json:"bytes"`
	// Chunks counts the large files' pieces.
	Chunks *Chunks `json:"chunks,omitempty"`
	InSync int     `json:"in_sync"`
	// Kept are paths changed only in the target, or kept there by
	// OnConflictTo; LeftOut are paths Only did not pick.
	Kept      []string   `json:"kept,omitempty"`
	LeftOut   []string   `json:"left_out,omitempty"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// Merged are text files edited in both, whose edits were joined.
	Merged []string `json:"merged,omitempty"`
	// HeldDeletes are deletes over the limit, which stopped it.
	HeldDeletes *wsync.BulkDelete `json:"held_deletes,omitempty"`
	// Totals counts every entry of a list Capped cut.
	Totals map[string]int `json:"totals,omitempty"`
	// Note says why the record could not be kept.
	Note string `json:"note,omitempty"`
}

// ParseOnly reads [VERSION=]PATH.
func ParseOnly(v string) (wsync.Selected, error) {
	s := wsync.Selected{Path: v}
	if version, p, ok := strings.Cut(v, "="); ok && wsync.ValidVersion(version) {
		s.Path, s.Version = p, version
	}
	return CheckOnly(s)
}

// CheckOnly cleans a picked path.
func CheckOnly(s wsync.Selected) (wsync.Selected, error) {
	s.Path = strings.TrimSuffix(strings.TrimPrefix(s.Path, "./"), "/")
	if s.Path != "." && !wsync.ValidPath(s.Path) {
		return s, fmt.Errorf("%q is not a path in the synced directory", s.Path)
	}
	if s.Version != "" && !wsync.ValidVersion(s.Version) {
		return s, fmt.Errorf("%q is not a version a review reported", s.Version)
	}
	return s, nil
}

func (o Options) policy() (string, error) {
	switch o.OnConflict {
	case "", OnConflictFail:
		return wsync.OnConflictFail, nil
	case OnConflictFrom:
		return wsync.OnConflictRemote, nil
	case OnConflictTo:
		return wsync.OnConflictLocal, nil
	}
	return "", refused("on-conflict must be fail, from or to")
}

// Run transfers the source's changes to the target.
func Run(ctx context.Context, client *api.Client, o Options) (Result, error) {
	policy, err := o.policy()
	if err != nil {
		return Result{}, err
	}
	if o.From.SandboxID == o.To.SandboxID {
		return Result{}, refused("choose two different sandboxes")
	}
	res := Result{From: o.From.SandboxID, To: o.To.SandboxID, DryRun: o.DryRun, Changes: []Change{}}
	source, matcher, err := readSource(ctx, client, o.From, o.MaxEntries)
	if err != nil {
		return res, fmt.Errorf("read the source sandbox: %w", err)
	}
	target, err := readTarget(ctx, client, o.To, matcher, o.MaxEntries, len(source.dirs) > 0)
	if err != nil {
		return res, fmt.Errorf("read the target sandbox: %w", err)
	}
	theirs, ours := source.files, target.files
	from := ancestor(ctx, client, o)
	res.First = from == nil
	base := from.base(ours, theirs)
	for p := range base { // a fork point holds what the source ignores since
		if matcher.Ignored(p, false) {
			delete(base, p)
		}
	}
	if changed := o.Only.ChangedSince(theirs); len(changed) > 0 {
		return res, refused("the source changed %s since the reviewed version; nothing was changed", strings.Join(changed, ", "))
	}
	// The target is the plan's local side.
	local, remote, left := o.Only.Narrow(base, ours, theirs)
	plan := wsync.PlanSync(base, local, remote, wsync.DirectionPull, policy)
	res.InSync, res.LeftOut = plan.InSync-left.Agreed, left.Paths
	var texts wsync.Texts
	secret := secretHashes(local, remote)
	seen := func(hash string, data []byte) {
		if !secret[hash] {
			texts.Add(hash, data)
		}
	}
	var merged merges
	if !o.NoMerge {
		// Whichever side the policy takes, what merges is merged first: it
		// decides the files that do not.
		conflicts := wsync.PlanSync(base, local, remote, wsync.DirectionPull, wsync.OnConflictFail).Conflicts
		if merged, err = mergeConflicts(ctx, client, o, base, local, remote, conflicts, seen); err != nil {
			return res, fmt.Errorf("merge the files edited in both: %w", err)
		}
		plan = merged.into(plan)
		res.Merged = merged.paths()
	}
	res.Kept = plan.LeftLocal
	baseDirs := from.baseDirs()
	dirs := wsync.DirPlan{Base: baseDirs}
	if source.dirs != nil && target.dirs != nil && o.Only == nil {
		localAfter, remoteAfter := plan.After(local, remote)
		dirs = wsync.PlanDirs(baseDirs, base, wsync.DirSide{Dirs: target.dirs, Files: local, After: localAfter},
			wsync.DirSide{Dirs: source.dirs, Files: remote, After: remoteAfter}, wsync.DirectionPull)
	}
	for _, op := range plan.Pull {
		if _, ok := merged.made[op.Path]; ok {
			res.Changes = append(res.Changes, Change{Op: opMerge, Path: op.Path, Version: version(remote, op.Path)})
			res.Bytes += op.Entry.Size
			continue
		}
		c := Change{Op: op.Kind, Path: op.Path, Version: wsync.Absent}
		if op.Kind == wsync.OpPut {
			c.Version = op.Entry.Version()
			res.Bytes += op.Entry.Size
		}
		res.Changes = append(res.Changes, c)
	}
	for _, op := range dirs.PullOps() {
		res.Changes = append(res.Changes, Change{Op: op.Kind, Path: op.Path})
	}
	for _, c := range plan.Conflicts {
		res.Conflicts = append(res.Conflicts, Conflict{Path: c.Path, From: c.Remote, To: c.Local, Base: knownVersion(c.Base)})
	}
	if held := plan.BulkDeletes(base); len(held) > 0 && !o.AllowDeletes {
		res.HeldDeletes = &held[0]
	}
	if len(res.Conflicts) > 0 || res.HeldDeletes != nil || o.DryRun {
		return res, nil
	}
	if ops := append(slices.Clone(plan.Pull), dirs.PullOps()...); len(ops) > 0 {
		sent, chunks, err := send(ctx, client, o, ops, local, merged.made, seen)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncConflict {
			// Written in the target since it was read.
			res.Merged = nil
			for _, c := range apiErr.Problem.SyncConflicts {
				res.Conflicts = append(res.Conflicts, Conflict{Path: c.Path, From: c.Local, To: c.Remote, Base: c.Base})
			}
			return res, nil
		}
		if err != nil {
			return res, err
		}
		res.Written, res.Deleted, res.Bytes, res.Chunks = sent.Written, sent.Deleted, sent.Bytes, chunks
	}
	res.Applied = true
	next := plan.NextBase(base, local, remote)
	if policy == wsync.OnConflictLocal {
		settle(next, base, local, remote)
	}
	if err := keepPair(ctx, client, o, next, dirs.Base, &texts); err != nil {
		res.Note = "the files were transferred, but the record of it could not be kept, so the next transfer may report conflicts: " + err.Error()
	}
	return res, nil
}

// knownVersion is a conflict's common version, absent when it is not known.
func knownVersion(v string) string {
	if strings.Contains(v, unknownHash) {
		return wsync.Absent
	}
	return v
}

// settle records the source's version of each path the target keeps, so a
// decided conflict is not reported again until the source changes it.
func settle(next, base, local, remote wsync.Index) {
	for _, c := range wsync.PlanSync(base, local, remote, wsync.DirectionPull, wsync.OnConflictFail).Conflicts {
		if e, ok := remote[c.Path]; ok {
			next[c.Path] = e
		} else {
			delete(next, c.Path)
		}
	}
}

// send brings the planned changes from one sandbox to the other: the large
// files' missing chunks first, then a stream of the rest. A chunk the target
// dropped in between costs one more round.
func send(ctx context.Context, client *api.Client, o Options, ops []wsync.Op, target wsync.Index, made map[string][]byte, seen func(string, []byte)) (api.SandboxSyncResult, *Chunks, error) {
	for attempt := 0; ; attempt++ {
		for i := range ops {
			ops[i].Chunks = nil
		}
		chunks, bytes, err := sendChunks(ctx, client, o, ops, target, o.MaxBytes-wholeBytes(ops, wsync.ChunkThreshold))
		if errors.Is(err, errWhole) {
			chunks, bytes, err = nil, wholeBytes(ops, math.MaxInt64)-wholeBytes(ops, wsync.ChunkThreshold), nil
		}
		if err != nil {
			return api.SandboxSyncResult{}, nil, err
		}
		if total := bytes + wholeBytes(ops, wsync.ChunkThreshold); total > o.MaxBytes {
			return api.SandboxSyncResult{}, nil, refused("the changes are %d bytes, over the %d one transfer sends; take some with only", total, o.MaxBytes)
		}
		res, err := sendStream(ctx, client, o, ops, made, seen)
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncMissingChunks && attempt == 0 {
			continue
		}
		return res, chunks, err
	}
}

// wholeBytes is the size of the files among ops that are under limit.
func wholeBytes(ops []wsync.Op, limit int64) (n int64) {
	for _, op := range ops {
		if op.Kind == wsync.OpPut && op.Entry.Size < limit {
			n += op.Entry.Size
		}
	}
	return n
}

// sendStream streams the changes, taking the files sent whole from the
// source as they pass.
func sendStream(ctx context.Context, client *api.Client, o Options, ops []wsync.Op, made map[string][]byte, seen func(string, []byte)) (api.SandboxSyncResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var fetch []string
	for _, op := range ops {
		if _, ok := made[op.Path]; op.Kind == wsync.OpPut && !ok && len(op.Chunks) == 0 {
			fetch = append(fetch, op.Path)
		}
	}
	var from io.Reader
	if len(fetch) > 0 {
		body, err := client.FetchSandboxFiles(ctx, o.From.SandboxID, o.From.Token, o.From.Dir, fetch, false)
		if err != nil {
			return api.SandboxSyncResult{}, fmt.Errorf("read the changed files: %w", err)
		}
		defer func() { _ = body.Close() }()
		from = body
	}
	pr, pw := io.Pipe()
	relayed := make(chan error, 1)
	go func() {
		err := wsync.Relay(pw, from, ops, made, seen)
		_ = pw.CloseWithError(err)
		relayed <- err
	}()
	res, err := client.SyncSandboxFiles(ctx, o.To.SandboxID, o.To.Token, o.To.Dir, pr)
	_ = pr.CloseWithError(errStopped)
	if rerr := <-relayed; rerr != nil && !errors.Is(rerr, errStopped) {
		return res, rerr // why the target's request was cut short
	}
	return res, err
}

var errStopped = errors.New("the target stopped reading")

// readSource reads the source's manifest and the patterns both sides skip:
// the defaults and the source's own ignore files, at any depth.
func readSource(ctx context.Context, client *api.Client, from End, most int) (tree, *wsync.Matcher, error) {
	lines := slices.Clone(wsync.DefaultIgnore)
	add := func(paths []string) error {
		files, err := readFiles(ctx, client, from, paths, maxIgnoreBytes)
		if err != nil {
			return err
		}
		for _, p := range paths {
			more, err := wsync.ParseIgnoreFile(path.Dir(p), files[p])
			if err != nil {
				return err
			}
			lines = append(lines, more...)
		}
		return nil
	}
	if err := add(wsync.RootIgnoreFiles); err != nil {
		return tree{}, nil, err
	}
	matcher, err := wsync.NewMatcher(lines)
	if err != nil {
		return tree{}, nil, err
	}
	t, err := readManifest(ctx, client, from, matcher, most)
	if err != nil {
		return tree{}, nil, err
	}
	var nested []string
	for p, e := range t.files {
		if e.Type == wsync.TypeFile && strings.Contains(p, "/") && slices.Contains(wsync.RootIgnoreFiles, path.Base(p)) {
			nested = append(nested, p)
		}
	}
	if len(nested) == 0 {
		return t, matcher, nil
	}
	slices.SortFunc(nested, func(a, b string) int { // a deeper file's patterns win, and .gregaleignore over .gitignore
		if d := strings.Count(a, "/") - strings.Count(b, "/"); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	if err := add(nested); err != nil {
		return tree{}, nil, err
	}
	if matcher, err = wsync.NewMatcher(lines); err != nil {
		return tree{}, nil, err
	}
	maps.DeleteFunc(t.files, func(p string, _ wsync.Entry) bool { return matcher.Ignored(p, false) })
	maps.DeleteFunc(t.dirs, func(p string, _ bool) bool { return matcher.Ignored(p, true) })
	return t, matcher, nil
}

const (
	maxIgnoreBytes = 4 << 20
	// entryBytes bounds what one file's path and hash take in memory, on
	// average: a sandbox is not trusted to list a sane tree.
	entryBytes = 512
)

// tree is what a directory of a sandbox holds; dirs, the directories without
// files, is nil when its session cannot sync them.
type tree struct {
	files wsync.Index
	dirs  wsync.Dirs
}

// readTarget is readManifest for a directory that may not exist yet. Whether
// its session takes empty directories is asked only when wantDirs.
func readTarget(ctx context.Context, client *api.Client, end End, matcher *wsync.Matcher, most int, wantDirs bool) (tree, error) {
	t, err := readManifest(ctx, client, end, matcher, most)
	if !isCode(err, api.CodeSandboxEntryNotFound) {
		return t, err
	}
	t = tree{files: wsync.Index{}}
	if wantDirs {
		end.Dir = "."
		all, _ := wsync.NewMatcher([]string{"*"})
		if probe, err := readManifest(ctx, client, end, all, most); err == nil && probe.dirs != nil {
			t.dirs = wsync.Dirs{}
		}
	}
	return t, nil
}

func readManifest(ctx context.Context, client *api.Client, end End, matcher *wsync.Matcher, most int) (tree, error) {
	t, err := readManifestOnce(ctx, client, end, matcher, most, true)
	if isCode(err, api.CodeValidation) { // a gateway from before directory lists
		return readManifestOnce(ctx, client, end, matcher, most, false)
	}
	return t, err
}

func readManifestOnce(ctx context.Context, client *api.Client, end End, matcher *wsync.Matcher, most int, dirs bool) (tree, error) {
	t, lines, names := tree{files: wsync.Index{}, dirs: wsync.Dirs{}}, 0, 0
	kept := matcher.Walk()
	req := api.SandboxManifestRequest{Path: end.Dir, Ignore: matcher.Patterns(), Dirs: dirs}
	last, err := client.ManifestSandboxFiles(ctx, end.SandboxID, end.Token, req, func(l api.SandboxManifestLine) error {
		if lines++; lines > most {
			return refused("the directory holds more than %d files; choose a smaller directory", most)
		}
		if names += len(l.Path); names > most*entryBytes {
			return refused("the file names are too long to compare")
		}
		if l.Type == wsync.TypeDir {
			if wsync.SyncableRemoteDir(l.Path, kept) {
				t.dirs[l.Path] = l.Size > 0
			}
			return nil
		}
		e := wsync.Entry{Path: l.Path, Type: l.Type, Mode: l.Mode, Size: l.Size, Hash: l.Hash}
		if wsync.SyncableRemoteEntry(e, kept) {
			t.files[e.Path] = e
		}
		return nil
	})
	if !last.Dirs {
		t.dirs = nil
	}
	return t, err
}

// readFiles reads small files into memory; one that is missing is absent.
func readFiles(ctx context.Context, client *api.Client, end End, paths []string, most int64) (map[string][]byte, error) {
	body, err := client.FetchSandboxFiles(ctx, end.SandboxID, end.Token, end.Dir, paths, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	in, err := wsync.NewStreamReader(body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	out := map[string][]byte{}
	for {
		op, r, err := in.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if r == nil || !slices.Contains(paths, op.Path) {
			continue
		}
		if most -= op.Size; most < 0 {
			return nil, refused("%s is too large to read", op.Path)
		}
		if out[op.Path], err = io.ReadAll(r); err != nil {
			return nil, err
		}
	}
}

func isCode(err error, code string) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == code
}

// Total is how many entries the list named name has, of which listed are
// here.
func (r Result) Total(name string, listed int) int { return max(listed, r.Totals[name]) }

// Capped is the result with each list cut to n paths, and Totals counting
// the ones that were, here or before.
func (r Result) Capped(n int) Result {
	r.Totals = maps.Clone(r.Totals)
	r.Changes = capList(&r.Totals, "changes", r.Changes, n)
	r.Kept = capList(&r.Totals, "kept", r.Kept, n)
	r.Merged = capList(&r.Totals, "merged", r.Merged, n)
	r.LeftOut = capList(&r.Totals, "left_out", r.LeftOut, n)
	r.Conflicts = capList(&r.Totals, "conflicts", r.Conflicts, n)
	r.HeldDeletes = capHeld(&r.Totals, r.HeldDeletes, n)
	return r
}

// capList is the first n of list, with its whole length in totals when it
// had more.
func capList[T any](totals *map[string]int, name string, list []T, n int) []T {
	if len(list) <= n {
		return list
	}
	if *totals == nil {
		*totals = map[string]int{}
	}
	(*totals)[name] = max((*totals)[name], len(list))
	return list[:n]
}

func capHeld(totals *map[string]int, held *wsync.BulkDelete, n int) *wsync.BulkDelete {
	if held == nil {
		return nil
	}
	short := *held
	short.Paths = capList(totals, "held_deletes", held.Paths, n)
	return &short
}
