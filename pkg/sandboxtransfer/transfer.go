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
	// Op is put, delete or merge.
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
	InSync  int      `json:"in_sync"`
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
	theirs, matcher, err := readSource(ctx, client, o.From, o.MaxEntries)
	if err != nil {
		return res, fmt.Errorf("read the source sandbox: %w", err)
	}
	ours, err := readManifest(ctx, client, o.To, matcher, o.MaxEntries)
	if err != nil && !isNotFound(err) { // a new directory is empty
		return res, fmt.Errorf("read the target sandbox: %w", err)
	}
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
	var fetch []string
	for _, op := range plan.Pull {
		if _, ok := merged.made[op.Path]; ok {
			res.Changes = append(res.Changes, Change{Op: opMerge, Path: op.Path, Version: version(remote, op.Path)})
			res.Bytes += op.Entry.Size
			continue
		}
		c := Change{Op: op.Kind, Path: op.Path, Version: wsync.Absent}
		if op.Kind == wsync.OpPut {
			c.Version = op.Entry.Version()
			fetch = append(fetch, op.Path)
			res.Bytes += op.Entry.Size
		}
		res.Changes = append(res.Changes, c)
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
	if res.Bytes > o.MaxBytes {
		return res, refused("the changed files are %d bytes, over the %d one transfer sends; take some with only", res.Bytes, o.MaxBytes)
	}
	if len(plan.Pull) > 0 {
		sent, err := send(ctx, client, o, plan.Pull, fetch, merged.made, seen)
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
		res.Written, res.Deleted, res.Bytes = sent.Written, sent.Deleted, sent.Bytes
	}
	res.Applied = true
	next := plan.NextBase(base, local, remote)
	if policy == wsync.OnConflictLocal {
		settle(next, base, local, remote)
	}
	if err := keepPair(ctx, client, o, next, &texts); err != nil {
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

// send streams the planned files from one sandbox to the other.
func send(ctx context.Context, client *api.Client, o Options, ops []wsync.Op, fetch []string, made map[string][]byte, seen func(string, []byte)) (api.SandboxSyncResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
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
func readSource(ctx context.Context, client *api.Client, from End, most int) (wsync.Index, *wsync.Matcher, error) {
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
		return nil, nil, err
	}
	matcher, err := wsync.NewMatcher(lines)
	if err != nil {
		return nil, nil, err
	}
	idx, err := readManifest(ctx, client, from, matcher, most)
	if err != nil {
		return nil, nil, err
	}
	var nested []string
	for p, e := range idx {
		if e.Type == wsync.TypeFile && strings.Contains(p, "/") && path.Base(p) == ".gitignore" {
			nested = append(nested, p)
		}
	}
	if len(nested) == 0 {
		return idx, matcher, nil
	}
	slices.SortFunc(nested, func(a, b string) int { // a deeper file's patterns win
		if d := strings.Count(a, "/") - strings.Count(b, "/"); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	if err := add(nested); err != nil {
		return nil, nil, err
	}
	if matcher, err = wsync.NewMatcher(lines); err != nil {
		return nil, nil, err
	}
	for p := range idx {
		if matcher.Ignored(p, false) {
			delete(idx, p)
		}
	}
	return idx, matcher, nil
}

const (
	maxIgnoreBytes = 4 << 20
	// entryBytes bounds what one file's path and hash take in memory, on
	// average: a sandbox is not trusted to list a sane tree.
	entryBytes = 512
)

func readManifest(ctx context.Context, client *api.Client, end End, matcher *wsync.Matcher, most int) (wsync.Index, error) {
	idx, lines, names := wsync.Index{}, 0, 0
	_, err := client.ManifestSandboxFiles(ctx, end.SandboxID, end.Token, api.SandboxManifestRequest{Path: end.Dir, Ignore: matcher.Patterns()}, func(l api.SandboxManifestLine) error {
		if lines++; lines > most {
			return refused("the directory holds more than %d files; choose a smaller directory", most)
		}
		if names += len(l.Path); names > most*entryBytes {
			return refused("the file names are too long to compare")
		}
		e := wsync.Entry{Path: l.Path, Type: l.Type, Mode: l.Mode, Size: l.Size, Hash: l.Hash}
		if wsync.SyncableRemoteEntry(e, matcher) {
			idx[e.Path] = e
		}
		return nil
	})
	return idx, err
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

func isNotFound(err error) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxEntryNotFound
}

// Capped is the result with each list cut to n paths, and Totals counting
// the ones that were.
func (r Result) Capped(n int) Result {
	cut := func(name string, have int) bool {
		if have <= n {
			return false
		}
		if r.Totals == nil {
			r.Totals = map[string]int{}
		}
		r.Totals[name] = have
		return true
	}
	if cut("changes", len(r.Changes)) {
		r.Changes = r.Changes[:n]
	}
	if cut("kept", len(r.Kept)) {
		r.Kept = r.Kept[:n]
	}
	if cut("merged", len(r.Merged)) {
		r.Merged = r.Merged[:n]
	}
	if cut("left_out", len(r.LeftOut)) {
		r.LeftOut = r.LeftOut[:n]
	}
	if cut("conflicts", len(r.Conflicts)) {
		r.Conflicts = r.Conflicts[:n]
	}
	if r.HeldDeletes != nil && cut("held_deletes", len(r.HeldDeletes.Paths)) {
		held := *r.HeldDeletes
		held.Paths = held.Paths[:n]
		r.HeldDeletes = &held
	}
	return r
}
