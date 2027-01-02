//go:build go1.25

package sandboxsync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

const (
	// MaxEntries is the most files a synced tree may hold.
	MaxEntries = 1_000_000
	// MaxTransferBytes is the most bytes of changed files one sync pulls, and
	// of files it pushes whole (those of 256 KiB or more go in chunks).
	MaxTransferBytes int64 = 1 << 30

	codeEntryNotFound = "sandbox_entry_not_found"
	codeSyncConflict  = "sandbox_sync_conflict"
	codeMissingChunks = "sandbox_sync_missing_chunks"
	codeUnsupported   = "sandbox_unsupported"
	codeNotReady      = "sandbox_not_ready"
	codeValidation    = "validation_failed"
)

// Directions and conflict policies.
const (
	DirectionBoth = wsync.DirectionBoth
	DirectionPush = wsync.DirectionPush
	DirectionPull = wsync.DirectionPull

	OnConflictFail     = wsync.OnConflictFail
	OnConflictLocal    = wsync.OnConflictLocal
	OnConflictRemote   = wsync.OnConflictRemote
	OnConflictKeepBoth = wsync.OnConflictKeepBoth
)

// Client reaches sandbox sessions with an API key.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	// ReadyTimeout bounds the wait for a starting session; zero is 2 minutes.
	ReadyTimeout time.Duration
}

// New returns a client for the API at baseURL ("" reads GREGALE_API_BASE,
// then https://api.gregale.dev); apiKey "" reads GREGALE_API_KEY.
func New(baseURL, apiKey string) *Client {
	if baseURL == "" {
		baseURL = os.Getenv("GREGALE_API_BASE")
	}
	if baseURL == "" {
		baseURL = "https://api.gregale.dev"
	}
	if apiKey == "" {
		apiKey = os.Getenv("GREGALE_API_KEY")
	}
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey}
}

// Options says what to sync and how.
type Options struct {
	// To is the sandbox directory: /workspace (default), a path under it,
	// or a path relative to it.
	To string
	// Direction is both (default), push or pull.
	Direction string
	// OnConflict is what a path changed on both sides does: fail (default)
	// reports it and changes nothing; local or remote picks a side;
	// keep-both keeps the sandbox's copy as <path>.remote-conflict.
	OnConflict string
	// AllowDeletes makes deletes a sync otherwise stops at: more than 50
	// files on one side, or over a quarter of the synced files.
	AllowDeletes bool
	// NoMerge makes every path both sides edited a conflict. By default a
	// two-way sync with OnConflict fail or keep-both merges a text file whose
	// edits are on different lines.
	NoMerge bool
	// DryRun plans only.
	DryRun bool
	// Only syncs just these paths, when set. Every other change stays on its
	// side for a later sync, listed in Result.LeftOut.
	Only []Selected
	// StateDir holds the base files; "" is the CLI's, under the user cache
	// directory.
	StateDir string
}

// Selected is a path Only picks: a file, or a directory with everything
// under it. Version, when set, is the version a dry run planned for the
// file; Sync fails if the sandbox changed it since.
type Selected struct {
	Path    string
	Version string
}

// selection checks Only.
func selection(only []Selected) (wsync.Selection, error) {
	var out wsync.Selection
	for _, o := range only {
		p := strings.TrimSuffix(strings.TrimPrefix(o.Path, "./"), "/")
		if p != "." && !wsync.ValidPath(p) {
			return nil, fmt.Errorf("%q is not a path in the synced directory", o.Path)
		}
		out = append(out, wsync.Selected{Path: p, Version: o.Version})
	}
	return out, nil
}

// Side counts one side's changes.
type Side struct {
	Written int   `json:"written"`
	Deleted int   `json:"deleted"`
	Bytes   int64 `json:"bytes"`
	// Chunks counts the files of 256 KiB or more; nil when there were none.
	Chunks *Chunks `json:"chunks,omitempty"`
}

// PlannedOp is one change a sync makes.
type PlannedOp struct {
	Side string `json:"side"` // push or pull
	Op   string `json:"op"`   // put, delete, merge, or mkdir and rmdir for an empty directory
	Path string `json:"path"`
	// Version is the sandbox's version of a pulled file, for Only.
	Version string `json:"version,omitempty"`
}

// Conflict is a path both sides changed: each side's version ("f:<sha256>",
// "s:<sha256>" for a link, "-" for absent) and the base both agreed on.
type Conflict struct {
	Path   string `json:"path"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	Base   string `json:"base"`
}

// Skipped is a local path a sync cannot carry, and why.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// HeldDelete is one side's deletes that stopped the sync: Side is push for
// files in the sandbox and pull for local ones, Lost how many of the Of
// synced files would be gone, and Paths every delete planned there.
type HeldDelete struct {
	Side  string   `json:"side"`
	Lost  int      `json:"lost"`
	Of    int      `json:"of"`
	Paths []string `json:"paths"`
}

// Result is what a sync did, or would do on a dry run.
type Result struct {
	SandboxID string `json:"sandbox_id"`
	Local     string `json:"local"`
	Remote    string `json:"remote"`
	Direction string `json:"direction"`
	DryRun    bool   `json:"dry_run,omitempty"`
	// HeldDeletes are deletes over the limit; unless AllowDeletes is set
	// they stop the sync before it changes anything.
	HeldDeletes []HeldDelete `json:"held_deletes,omitempty"`
	// Applied is false when conflicts or held deletes stopped the sync. Nothing changed,
	// except that a conflict met by the push comes after the pull: Pulled
	// counts what it changed locally, and those changes are kept.
	Applied    bool        `json:"applied"`
	Pushed     Side        `json:"pushed"`
	Pulled     Side        `json:"pulled"`
	InSync     int         `json:"in_sync"`
	Planned    []PlannedOp `json:"planned,omitempty"`
	KeptBoth   []string    `json:"kept_both,omitempty"`
	Conflicts  []Conflict  `json:"conflicts,omitempty"`
	LeftLocal  []string    `json:"left_local,omitempty"`
	LeftRemote []string    `json:"left_remote,omitempty"`
	// LeftOut are the paths Only did not pick that differ.
	LeftOut []string `json:"left_out,omitempty"`
	// Skipped are local paths no rule skips that a sync cannot carry: ones
	// this user may not read, or with a line break in the name. They stay as
	// they are on both sides.
	Skipped []Skipped `json:"skipped,omitempty"`
	// InheritedFrom is the session whose record this first sync of a fork
	// compared with.
	InheritedFrom string `json:"inherited_from,omitempty"`
	// Merged are the files both sides edited that were merged, here and in
	// the sandbox.
	Merged []string `json:"merged,omitempty"`
	// KeptAs names the local files this sync replaced or deleted, for Undo.
	KeptAs string `json:"kept_as,omitempty"`
}

// APIError is a refused request.
type APIError struct {
	Status    int
	Code      string
	Detail    string
	Conflicts []Conflict
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("gregale API %d: %s (%s)", e.Status, e.Detail, e.Code)
	}
	return fmt.Sprintf("gregale API %d: %s", e.Status, e.Detail)
}

// errChanged stops a pull that met a newer file than it planned on.
var errChanged = errors.New("the sandbox changed while syncing; run the sync again")

// Sync syncs localDir with a directory of the session's workspace.
func (c *Client) Sync(ctx context.Context, sandboxID, localDir string, o Options) (Result, error) {
	return c.sync(ctx, sandboxID, localDir, o, nil)
}

// sync is Sync; state, when set, is what a Watch keeps between its syncs.
func (c *Client) sync(ctx context.Context, sandboxID, localDir string, o Options, state *syncState) (Result, error) {
	direction, policy := o.Direction, o.OnConflict
	if direction == "" {
		direction = DirectionBoth
	}
	if policy == "" {
		policy = OnConflictFail
	}
	if err := wsync.ValidPolicy(direction, policy); err != nil {
		return Result{}, err
	}
	rel, err := workspaceRel(o.To)
	if err != nil {
		return Result{}, err
	}
	only, err := selection(o.Only)
	if err != nil {
		return Result{}, err
	}
	local, err := filepath.Abs(localDir)
	if err != nil {
		return Result{}, err
	}
	root, err := os.OpenRoot(local)
	if err != nil {
		return Result{}, fmt.Errorf("open the local directory: %w", err)
	}
	defer func() { _ = root.Close() }()
	localID, _ := wsync.DirID(root)
	matcher, err := wsync.LocalMatcher(ctx, local)
	if err != nil {
		return Result{}, fmt.Errorf("read the ignore files: %w", err)
	}
	stateDir, err := stateDirOr(o.StateDir)
	if err != nil {
		return Result{}, err
	}
	// The hashes of the last scan, which the CLI shares: only files changed
	// since are read.
	var hashes *wsync.FileCache
	if state != nil {
		hashes = state.hashes
		hashes.Begin()
	} else {
		hashes = openHashes(stateDir, local)
	}
	scanned, err := wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, ReadIgnoreFiles: true, Cache: hashes, Dirs: true, SkipUnreadable: true,
		Limits: wsync.ScanLimits{MaxEntries: MaxEntries}})
	if err != nil {
		return Result{}, fmt.Errorf("read the local directory: %w", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err == nil {
		_ = hashes.Save() // without it the next sync reads every file again
	}
	s := &session{c: c, id: sandboxID}
	// The scan's matcher holds the nested .gitignore patterns too.
	matcher = scanned.Matcher
	remoteEntries, remoteDirs, err := s.manifest(ctx, rel, matcher, len(scanned.Dirs) > 0)
	if err != nil {
		return Result{}, fmt.Errorf("read the sandbox directory: %w", err)
	}
	statePath := BasePath(stateDir, sandboxID, local, rel)
	kept := loadBase(statePath, sandboxID, local, rel)
	inherited, basesFrom := "", kept.BasesFrom
	if kept.SandboxID == "" && len(remoteEntries) > 0 {
		kept, inherited = s.inheritBase(ctx, stateDir, local, rel, remoteEntries, remoteDirs)
		if inherited != "" {
			basesFrom = wsync.RecordName(BasePath(stateDir, inherited, local, rel))
		}
	}
	agreed, gitHead := wsync.NewIndex(kept.Entries), kept.GitHead
	before, remoteIdx := wsync.NewIndex(scanned.Entries), wsync.NewIndex(remoteEntries)
	kept.Dirs = kept.Sending.Landed(agreed, kept.Dirs, remoteIdx, remoteDirs)
	if state != nil {
		state.tree = scanned.Tree()
		state.matcher.Store(matcher)
	}
	unreadable := scanned.Unreadable()
	heldFiles := unreadable.Hold(agreed, before, remoteIdx)
	if err := unreadable.Reviewed(only); err != nil {
		return Result{}, err
	}
	if changed := only.ChangedSince(remoteIdx); len(changed) > 0 {
		return Result{}, fmt.Errorf("the sandbox changed %s since the reviewed version; nothing was changed here", strings.Join(changed, ", "))
	}
	before, remoteIdx, leftOut := only.Narrow(agreed, before, remoteIdx)
	bases := wsync.OpenBases(statePath)
	bases.InheritRecord(statePath, basesFrom)
	merges := !o.NoMerge && direction == DirectionBoth && (policy == OnConflictFail || policy == OnConflictKeepBoth)
	var m merged
	if merges {
		both := wsync.PlanSync(agreed, before, remoteIdx, direction, OnConflictFail).Conflicts
		if m, err = s.merge(ctx, rel, root, bases, both, agreed, before, remoteIdx, stateDir); err != nil {
			return Result{}, fmt.Errorf("merge the edits of both sides: %w", err)
		}
	}
	base, localIdx := m.rebase(agreed, before, remoteIdx)
	plan := wsync.PlanSync(base, localIdx, remoteIdx, direction, policy)
	res := Result{SandboxID: sandboxID, Local: local, Remote: "/workspace/" + rel, Direction: direction, DryRun: o.DryRun,
		InSync: plan.InSync - leftOut.Agreed - heldFiles, LeftOut: leftOut.Paths, KeptBoth: plan.KeepBoth, LeftLocal: plan.LeftLocal, LeftRemote: plan.LeftRemote, InheritedFrom: inherited}
	if rel == "." {
		res.Remote = "/workspace"
	}
	for _, s := range scanned.Skipped {
		res.Skipped = append(res.Skipped, Skipped(s))
	}
	for _, cf := range plan.Conflicts {
		res.Conflicts = append(res.Conflicts, Conflict(cf))
	}
	for _, op := range plan.Pull {
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPull, Op: op.Kind, Path: op.Path, Version: versionAt(remoteIdx, op.Path)})
	}
	for _, p := range plan.KeepBoth {
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPull, Op: wsync.OpPut, Path: wsync.ConflictCopy(p), Version: versionAt(remoteIdx, p)})
	}
	for _, e := range sortedIndex(m.entries) {
		res.Merged = append(res.Merged, e.Path)
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPull, Op: "merge", Path: e.Path, Version: versionAt(remoteIdx, e.Path)})
	}
	for _, op := range plan.Push {
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPush, Op: op.Kind, Path: op.Path})
	}
	dirs := wsync.DirPlan{Base: kept.Dirs}
	if remoteDirs != nil && only == nil {
		localAfter, remoteAfter := plan.After(localIdx, remoteIdx)
		dirs = wsync.PlanDirs(kept.Dirs, base, wsync.DirSide{Dirs: scanned.Dirs, Files: localIdx, After: localAfter},
			wsync.DirSide{Dirs: remoteDirs, Files: remoteIdx, After: remoteAfter}, direction)
		unreadable.HoldDirs(&dirs, kept.Dirs)
	}
	for _, op := range dirs.PullOps() {
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPull, Op: op.Kind, Path: op.Path})
	}
	for _, op := range dirs.PushOps() {
		res.Planned = append(res.Planned, PlannedOp{Side: DirectionPush, Op: op.Kind, Path: op.Path})
	}
	if !o.AllowDeletes {
		for _, b := range plan.BulkDeletes(base) {
			res.HeldDeletes = append(res.HeldDeletes, HeldDelete(b))
		}
	}
	if len(plan.Conflicts) > 0 || len(res.HeldDeletes) > 0 || o.DryRun {
		return res, nil
	}
	preserve := wsync.OpenTrash(stateDir).Preserve(root, local, sandboxID, &res.KeptAs)
	// savePulled keeps a base that records what the sync changed here, when
	// it stops after that: the next one would otherwise see those paths as
	// changed on both sides.
	sending := kept.Sending
	savePulled := func(base, here wsync.Index) error {
		if res.Pulled.Written+res.Pulled.Deleted == 0 {
			return nil
		}
		pulled := wsync.SyncPlan{Pull: plan.Pull}.NextBase(base, here, remoteIdx)
		if err := saveBase(statePath, baseFile{Version: 1, SandboxID: sandboxID, Local: local, LocalID: localID, Remote: rel,
			Entries: sortedIndex(pulled), Dirs: kept.Dirs, GitHead: gitHead, Sending: sending, BasesFrom: basesFrom}); err != nil {
			return fmt.Errorf("the pulled files were written, but the sync's record could not be saved: %w", err)
		}
		return nil
	}
	if len(plan.Pull) > 0 || len(plan.KeepBoth) > 0 {
		pulled, chunks, err := s.pull(ctx, rel, root, plan, remoteIdx, stateDir, preserve)
		if err != nil {
			return res, err
		}
		if !pulled.Applied {
			res.Conflicts = localConflicts(pulled.Conflicts)
			return res, nil
		}
		res.Pulled = Side{Written: pulled.Written, Deleted: pulled.Deleted, Bytes: pulled.Bytes, Chunks: chunks}
		state.pulled(plan, remoteIdx)
	}
	if len(m.entries) > 0 {
		wrote, err := m.write(ctx, root, bases, before, preserve)
		if err != nil {
			return res, errors.Join(fmt.Errorf("write the merged files: %w", err), savePulled(agreed, before))
		}
		if !wrote.Applied {
			res.Merged, res.Conflicts = nil, localConflicts(wrote.Conflicts)
			return res, savePulled(agreed, before)
		}
		res.Pulled.Written += wrote.Written
		state.wrote(m.entries)
	}
	if err := wsync.ApplyDirs(root, ".", dirs.PullRemove, dirs.PullMake, nil); err != nil {
		return res, errors.Join(err, savePulled(base, localIdx))
	}
	state.dirs(dirs)
	if push := append(plan.Push, dirs.PushOps()...); len(push) > 0 {
		// Saved before the push, so that one whose answer is lost is known for
		// this sync's own.
		sending = sending.With(plan, dirs)
		sent := wsync.SyncPlan{Pull: plan.Pull}.NextBase(base, localIdx, remoteIdx)
		if err := saveBase(statePath, baseFile{Version: 1, SandboxID: sandboxID, Local: local, LocalID: localID, Remote: rel,
			Entries: sortedIndex(sent), Dirs: kept.Dirs, GitHead: gitHead, Sending: sending, BasesFrom: basesFrom}); err != nil {
			return res, fmt.Errorf("save the sync's record (nothing was sent to the sandbox): %w", err)
		}
		pushed, err := s.push(ctx, rel, root, push, remoteIdx)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Code == codeMissingChunks {
			// The sandbox dropped a chunk it had (an edit there, a full
			// store): send again once.
			pushed, err = s.push(ctx, rel, root, push, remoteIdx)
		}
		if errors.As(err, &apiErr) && apiErr.Code == codeSyncConflict {
			res.Conflicts = apiErr.Conflicts
			return res, savePulled(base, localIdx)
		}
		if err != nil {
			return res, err
		}
		res.Pushed = pushed
	}
	res.Applied = true
	next := plan.NextBase(base, localIdx, remoteIdx)
	if merges {
		basesFrom = "" // kept below
	}
	if err := saveBase(statePath, baseFile{Version: 1, SandboxID: sandboxID, Local: local, LocalID: localID, Remote: rel,
		Entries: sortedIndex(next), Dirs: dirs.Base, GitHead: gitHead, BasesFrom: basesFrom}); err != nil {
		return res, fmt.Errorf("the sync finished, but its record could not be saved (the next sync checks again what both sides hold): %w", err)
	}
	if merges {
		bases.Keep(root, next)
	}
	return res, nil
}

// openHashes opens the hashes kept for local, which the CLI shares.
func openHashes(stateDir, local string) *wsync.FileCache {
	sum := sha256.Sum256([]byte(local))
	return wsync.OpenFileCache(filepath.Join(stateDir, hex.EncodeToString(sum[:16])+".hashes"))
}

func versionAt(idx wsync.Index, p string) string {
	if e, ok := idx[p]; ok {
		return e.Version()
	}
	return wsync.Absent
}

func sortedIndex(idx wsync.Index) []wsync.Entry {
	entries := make([]wsync.Entry, 0, len(idx))
	for _, e := range idx {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

// pull applies the plan's pulls in one Apply: the files and links it
// fetches (keep-both copies renamed) and its deletes, each expecting the
// local version the plan saw. Applying them together lets a directory the
// sandbox replaced with a file (or a file with a directory) converge.
func (s *session) pull(ctx context.Context, rel string, root *os.Root, plan wsync.SyncPlan, remote wsync.Index, stateDir string,
	preserve func([]wsync.Replaced) error) (wsync.ApplyResult, *Chunks, error) {
	var fetch []string
	var deletes []wsync.Op
	want, expect, rename := map[string]string{}, map[string]string{}, map[string]string{}
	for _, op := range plan.Pull {
		expect[op.Path] = op.Base
		if op.Kind == wsync.OpDelete {
			deletes = append(deletes, op)
			continue
		}
		fetch = append(fetch, op.Path)
		want[op.Path] = op.Entry.Version()
	}
	for _, p := range plan.KeepBoth {
		r := remote[p]
		fetch = append(fetch, p)
		want[p] = r.Version()
		rename[p] = wsync.ConflictCopy(p)
		expect[wsync.ConflictCopy(p)] = wsync.Absent
	}
	opts := wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + wsync.NewID(), MaxEntries: len(fetch) + len(deletes),
		Rename: rename, Expect: expect, Deletes: deletes, Preserve: preserve}
	if len(fetch) == 0 {
		var none bytes.Buffer
		if err := wsync.WriteStream(&none, root, nil, false); err != nil {
			return wsync.ApplyResult{}, nil, err
		}
		res, err := wsync.Apply(ctx, root, ".", &none, opts)
		return res, nil, err
	}
	sort.Strings(fetch)
	f, err := s.fetch(ctx, rel, root, fetch, stateDir)
	if err != nil {
		return wsync.ApplyResult{}, nil, err
	}
	defer f.Close()
	opts.MaxBytes, opts.ConfineLinks, opts.Chunks = MaxTransferBytes, true, f.source
	opts.OnOp = func(op wsync.StreamOp) error {
		v, asked := want[op.Path]
		if !asked {
			return fmt.Errorf("the sandbox sent %s, which was not asked for", op.Path)
		}
		if op.Version() != v {
			return fmt.Errorf("%s: %w", op.Path, errChanged)
		}
		delete(want, op.Path)
		return nil
	}
	res, err := wsync.Apply(ctx, root, ".", f.file, opts)
	if err != nil || !res.Applied {
		return res, nil, err
	}
	if len(want) > 0 {
		return res, nil, fmt.Errorf("the sandbox did not send every file asked for: %w", errChanged)
	}
	if f.store != nil {
		f.store.Remove(f.hashes)
	}
	return res, f.chunks, nil
}

// push sends the plan's pushes as one apply stream, after the chunks its
// large files need.
func (s *session) push(ctx context.Context, rel string, root *os.Root, ops []wsync.Op, remote wsync.Index) (Side, error) {
	chunks, err := s.pushChunks(ctx, rel, root, ops, remote)
	if err != nil {
		return Side{}, err
	}
	var size int64
	for _, op := range ops {
		if op.Chunks == nil {
			size += op.Entry.Size
		}
	}
	if size > MaxTransferBytes {
		return Side{}, fmt.Errorf("the changed files are over %d bytes; sync a smaller directory or use the gregale CLI, which streams them", MaxTransferBytes)
	}
	var buf bytes.Buffer
	if err := wsync.WriteStream(&buf, root, ops, false); err != nil {
		return Side{}, err
	}
	body, err := s.data(ctx, http.MethodPost, "/files:sync", url.Values{"path": {rel}}, "application/gzip", "application/json", buf.Bytes())
	if err != nil {
		return Side{}, err
	}
	defer func() { _ = body.Close() }()
	var out Side
	if err := json.NewDecoder(body).Decode(&out); err != nil {
		return Side{}, fmt.Errorf("read the sync answer: %w", err)
	}
	out.Chunks = chunks
	return out, nil
}

// ---- The session's data plane ----------------------------------------------

type session struct {
	c     *Client
	id    string
	token string
}

type sessionView struct {
	State          string `json:"state"`
	Token          string `json:"token"`
	CloseRequested string `json:"close_requested_at"`
}

var (
	liveStates     = map[string]bool{"queued": true, "starting": true, "ready": true, "frozen": true, "pausing": true, "paused": true, "resuming": true}
	callableStates = map[string]bool{"ready": true, "frozen": true, "pausing": true, "paused": true, "resuming": true}
)

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

// mint reads the session until it can take calls, keeping the token the
// read minted. A paused session's token resumes it on the call.
func (s *session) mint(ctx context.Context) error {
	if s.c.APIKey == "" {
		return errors.New("a Gregale API key is needed: pass one or set GREGALE_API_KEY")
	}
	wait := s.c.ReadyTimeout
	if wait == 0 {
		wait = 2 * time.Minute
	}
	deadline := time.Now().Add(wait)
	delay := 250 * time.Millisecond
	for {
		res, err := s.c.send(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(s.id), nil, s.c.APIKey, "", "application/json", nil)
		if err != nil {
			return err
		}
		var v sessionView
		err = json.NewDecoder(res.Body).Decode(&v)
		_ = res.Body.Close()
		if err != nil {
			return fmt.Errorf("read the session: %w", err)
		}
		if !liveStates[v.State] || v.CloseRequested != "" {
			return fmt.Errorf("sandbox %s is %s: %w", s.id, v.State, ErrSessionEnded)
		}
		if callableStates[v.State] && v.Token != "" {
			s.token = v.Token
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("sandbox %s did not start within %s", s.id, wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, 2*time.Second)
	}
}

// data makes a data-plane call; a token the data plane no longer takes is
// re-minted once.
func (s *session) data(ctx context.Context, method, sub string, q url.Values, contentType, accept string, body []byte) (io.ReadCloser, error) {
	p := "/v1/sandboxes/" + url.PathEscape(s.id) + sub
	for attempt := 0; ; attempt++ {
		if s.token == "" {
			if err := s.mint(ctx); err != nil {
				return nil, err
			}
		}
		res, err := s.c.send(ctx, method, p, q, s.token, contentType, accept, body)
		var apiErr *APIError
		if attempt == 0 && errors.As(err, &apiErr) && ((apiErr.Status == http.StatusNotFound && apiErr.Code == "") || apiErr.Code == codeNotReady) {
			s.token = ""
			continue
		}
		if err != nil {
			return nil, err
		}
		if fresh := res.Header.Get("X-Gregale-Sandbox-Token"); fresh != "" {
			s.token = fresh
		}
		return res.Body, nil
	}
}

func (c *Client) send(ctx context.Context, method, p string, q url.Values, bearer, contentType, accept string, body []byte) (*http.Response, error) {
	u := c.BaseURL + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", accept)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer func() { _ = res.Body.Close() }()
	var problem struct {
		Code          string     `json:"code"`
		Detail        string     `json:"detail"`
		Title         string     `json:"title"`
		SyncConflicts []Conflict `json:"sync_conflicts"`
	}
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	_ = json.Unmarshal(data, &problem)
	detail := problem.Detail
	if detail == "" {
		detail = problem.Title
	}
	if detail == "" {
		detail = http.StatusText(res.StatusCode)
	}
	return nil, &APIError{Status: res.StatusCode, Code: problem.Code, Detail: detail, Conflicts: problem.SyncConflicts}
}

// manifest reads the sandbox directory's manifest; a directory that does
// not exist yet is empty. An entry the local side would skip (.git,
// staging, ignored) or could not hold is dropped, so a pull never writes
// there whatever the sandbox lists. dirs is nil when the session cannot
// sync empty directories; for a directory that does not exist yet that is
// asked only when wantDirs.
func (s *session) manifest(ctx context.Context, rel string, matcher *wsync.Matcher, wantDirs bool) (entries []wsync.Entry, dirs wsync.Dirs, err error) {
	var apiErr *APIError
	entries, dirs, err = s.readManifest(ctx, rel, matcher.Patterns(), true, matcher)
	if errors.As(err, &apiErr) && apiErr.Code == codeValidation { // from before directory lists
		entries, dirs, err = s.readManifest(ctx, rel, matcher.Patterns(), false, matcher)
	}
	if !errors.As(err, &apiErr) || apiErr.Code != codeEntryNotFound {
		return entries, dirs, err
	}
	if wantDirs {
		if _, dirs, err := s.readManifest(ctx, ".", []string{"*"}, true, matcher); err == nil && dirs != nil {
			return nil, wsync.Dirs{}, nil
		}
	}
	return nil, nil, nil
}

func (s *session) readManifest(ctx context.Context, rel string, ignore []string, withDirs bool, matcher *wsync.Matcher) ([]wsync.Entry, wsync.Dirs, error) {
	ask := map[string]any{"path": rel, "ignore": ignore}
	if withDirs {
		ask["dirs"] = true
	}
	req, err := json.Marshal(ask)
	if err != nil {
		return nil, nil, err
	}
	body, err := s.data(ctx, http.MethodPost, "/files:manifest", nil, "application/json", "application/x-ndjson", req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = body.Close() }()
	var entries []wsync.Entry
	dirs, kept := wsync.Dirs{}, matcher.Walk()
	var end *struct {
		Dirs bool `json:"dirs"`
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var l struct {
			wsync.Entry
			End *struct {
				Dirs bool `json:"dirs"`
			} `json:"end"`
		}
		if err := json.Unmarshal(line, &l); err != nil {
			return nil, nil, fmt.Errorf("read the sandbox manifest: %w", err)
		}
		if l.End != nil {
			end = l.End
			continue
		}
		if len(entries)+len(dirs) >= MaxEntries {
			return nil, nil, fmt.Errorf("the sandbox directory holds more than %d files", MaxEntries)
		}
		if l.Type == wsync.TypeDir {
			if wsync.SyncableRemoteDir(l.Path, kept) {
				dirs[l.Path] = l.Size > 0
			}
		} else if wsync.SyncableRemoteEntry(l.Entry, kept) {
			entries = append(entries, l.Entry)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	if end == nil {
		return nil, nil, errors.New("the sandbox manifest was cut short; sync again")
	}
	if !end.Dirs {
		dirs = nil
	}
	return entries, dirs, nil
}

// ---- The base both sides agreed on -----------------------------------------

type baseFile struct {
	Version   int           `json:"version"`
	SandboxID string        `json:"sandbox_id"`
	Local     string        `json:"local"`
	Remote    string        `json:"remote"`
	Entries   []wsync.Entry `json:"entries"`
	// Dirs are the empty directories both sides had.
	Dirs    []string `json:"dirs,omitempty"`
	GitHead string   `json:"git_head,omitempty"`
	// LocalID is the local directory's wsync.DirID, by which the CLI knows it
	// again after it was moved.
	LocalID string `json:"local_id,omitempty"`
	// SyncedAt is when the record was saved, in Unix milliseconds.
	SyncedAt int64 `json:"synced_at_ms,omitempty"`
	// Sending is what was pushed since the last sync known to have ended well.
	Sending *wsync.Sending `json:"sending,omitempty"`
	// BasesFrom names the record whose kept contents (wsync.Bases) this one's
	// entries still need: the session's source, or the directory before it was
	// moved. A sync that ended well has kept its own.
	BasesFrom string `json:"bases_from,omitempty"`
}

// BasePath names the base file of one local and sandbox directory pair in
// stateDir, as the gregale CLI names it.
func BasePath(stateDir, sandboxID, local, rel string) string {
	sum := sha256.Sum256([]byte(sandboxID + "\x00" + local + "\x00" + rel))
	return filepath.Join(stateDir, hex.EncodeToString(sum[:16])+".json")
}

func loadBase(p, sandboxID, local, rel string) baseFile {
	data, err := os.ReadFile(p)
	if err != nil {
		return baseFile{}
	}
	var b baseFile
	if json.Unmarshal(data, &b) != nil || b.Version != 1 || b.SandboxID != sandboxID || b.Local != local || b.Remote != rel {
		return baseFile{}
	}
	return b
}

func saveBase(p string, b baseFile) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b.SyncedAt = time.Now().UnixMilli()
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".sync-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), p)
}

// workspaceRel reads a sandbox path as a /workspace-relative directory, as
// the CLI's --to does.
func workspaceRel(to string) (string, error) {
	if to == "" {
		return ".", nil
	}
	errOutside := errors.New("choose a directory inside /workspace")
	p := to
	if strings.HasPrefix(p, "/") {
		clean := path.Clean(p)
		if clean != "/workspace" && !strings.HasPrefix(clean, "/workspace/") {
			return "", errOutside
		}
		p = strings.TrimPrefix(strings.TrimPrefix(clean, "/workspace"), "/")
		if p == "" {
			return ".", nil
		}
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errOutside
	}
	return clean, nil
}
