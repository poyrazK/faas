package agentrunproto

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// A run's checkpoints (ADR-20261224211500) are what a rewind restores: the
// workspace as it was before each model call. Checkpoint 0 is the whole
// workspace before the harness starts; every later one holds what changed
// since the one before it. All are workspace archives, so checkpoint N is
// restored from the archives of 0 to N, one after another on the input
// drive, with Checkout.Layers saying how many there are.

// OutputReceiver stream names of a checkpoint: its Checkpoint as JSON, then
// its archive in chunks. A run that ends early may leave the last one short.
const (
	StreamCheckpoint     = "checkpoint"
	StreamCheckpointData = "checkpoint-data"
)

// Reasons a run stopped taking checkpoints before it ended.
const (
	CheckpointsTooLarge = WorkspaceTooLarge
	CheckpointsTimeout  = WorkspaceTimeout
	CheckpointsFailed   = WorkspaceFailed
	CheckpointsMaxSteps = "max_steps"
)

// removedRecord marks an archive entry whose path was removed since the
// checkpoint before.
const removedRecord = "GREGALE.removed"

// FreshWindow is how close to a scan a file may have changed and still be
// changed again without its times showing it: the kernel stamps files with
// a clock of a few milliseconds.
const FreshWindow = 20 * time.Millisecond

// Checkpoints asks the guest for the run's checkpoints and bounds them.
type Checkpoints struct {
	// MaxBytes bounds all archives together. They must fit one input drive.
	MaxBytes int64 `json:"max_bytes"`
	// MaxSteps bounds the checkpoints after the first.
	MaxSteps int `json:"max_steps"`
	// SessionResultKey is set for a harness that writes its session after
	// it has sent the next model call: the JSON key that names a finished
	// tool call in both. A checkpoint waits until the session holds every
	// one the call does.
	SessionResultKey string `json:"session_result_key,omitempty"`
	// ConversationHeaders name a model call's conversation. Only calls of the
	// run's first conversation get a checkpoint: it is the one a resumed
	// harness goes on with, not a subagent's. Empty: every call does.
	ConversationHeaders []string `json:"conversation_headers,omitempty"`
}

var headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func (c Checkpoints) validate(k *KeepWorkspace) error {
	switch {
	case k == nil || len(k.HomePaths) == 0:
		return fmt.Errorf("%w: checkpoints need a kept workspace with session files", ErrInvalidRequest)
	case c.MaxBytes < 1 || c.MaxBytes > InputDriveBytes-InputHeaderBytes || c.MaxSteps < 1 || c.MaxSteps > api.AgentRunCheckpointsMax:
		return fmt.Errorf("%w: checkpoint limits are out of range", ErrInvalidRequest)
	case c.SessionResultKey != "" && !envName.MatchString(c.SessionResultKey):
		return fmt.Errorf("%w: session_result_key", ErrInvalidRequest)
	case len(c.ConversationHeaders) > 4 || slices.ContainsFunc(c.ConversationHeaders, func(h string) bool { return !headerName.MatchString(h) }):
		return fmt.Errorf("%w: conversation_headers", ErrInvalidRequest)
	}
	return nil
}

// Checkpoint announces one checkpoint's archive.
type Checkpoint struct {
	// Step is the model call the checkpoint was taken before, counted from
	// 1; 0 is before the harness started. Steps without a checkpoint are
	// missing, and what they changed is in the next one.
	Step   int    `json:"step"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	// Session: the workspace held harness session files at that step.
	Session bool `json:"session,omitempty"`
	// FromCheckout: checkpoint 0 holds only what changed since the run's
	// checkout was unpacked.
	FromCheckout bool `json:"from_checkout,omitempty"`
}

// CheckpointReceiver checks the checkpoint streams of one run as each host
// component passes them on. Asked is what the run's request asked for.
type CheckpointReceiver struct {
	Asked         *Checkpoints
	taken, last   int
	total, coming int64
}

// Receive checks one chunk of StreamCheckpoint or StreamCheckpointData.
func (c *CheckpointReceiver) Receive(stream string, chunk []byte) error {
	if stream == StreamCheckpoint {
		return c.announce(chunk)
	}
	return c.data(chunk)
}

func (c *CheckpointReceiver) announce(payload []byte) error {
	var cp Checkpoint
	if c.Asked == nil {
		return fmt.Errorf("%w: a checkpoint the request did not ask for", ErrUnexpectedFrame)
	}
	if err := decodeStrict(payload, &cp); err != nil {
		return fmt.Errorf("%w: checkpoint: %w", ErrInvalidResult, err)
	}
	inOrder := cp.Step > c.last
	if c.taken == 0 {
		inOrder = cp.Step == 0
	}
	if c.coming != 0 || !inOrder || cp.Bytes < 1 || (cp.FromCheckout && cp.Step != 0) || !sha256Digest.MatchString("sha256:"+cp.SHA256) {
		return fmt.Errorf("%w: checkpoint %d", ErrInvalidResult, cp.Step)
	}
	c.taken++
	c.total += cp.Bytes
	c.last, c.coming = cp.Step, cp.Bytes
	if c.taken > c.Asked.MaxSteps+1 || cp.Bytes > c.Asked.MaxBytes || c.total > c.Asked.MaxBytes {
		return fmt.Errorf("%w: guest sent more checkpoints than asked for", ErrOutputLimitExceeded)
	}
	return nil
}

func (c *CheckpointReceiver) data(payload []byte) error {
	if c.coming -= int64(len(payload)); c.coming < 0 || len(payload) == 0 {
		return fmt.Errorf("%w: checkpoint data", ErrUnexpectedFrame)
	}
	return nil
}

// checkpointSender returns Request.SendCheckpoint for one connection. Calls
// must not overlap.
func checkpointSender(w *frameWriter) func(context.Context, Checkpoint, io.Reader) error {
	return func(ctx context.Context, cp Checkpoint, archive io.Reader) error {
		body, err := json.Marshal(cp)
		if err != nil {
			return fmt.Errorf("encode checkpoint: %w", err)
		}
		if err := w.write(ctx, FrameCheckpoint, body); err != nil {
			return fmt.Errorf("send checkpoint: %w", err)
		}
		buf := make([]byte, workspaceChunkBytes)
		for left := cp.Bytes; left > 0; {
			n, err := io.ReadFull(archive, buf[:min(left, int64(len(buf)))])
			if err != nil {
				return fmt.Errorf("read checkpoint: %w", err)
			}
			if err := w.write(ctx, FrameCheckpointData, buf[:n]); err != nil {
				return fmt.Errorf("send checkpoint: %w", err)
			}
			left -= int64(n)
		}
		return nil
	}
}

// WorkspaceState is what a workspace held at one checkpoint, to find what
// changes until the next.
type WorkspaceState struct {
	entries map[string]entryState
	session bool
	// checkout: this is what a commit's archive unpacked, and nothing else.
	checkout bool
}

// Session reports whether the workspace held harness session files.
func (s *WorkspaceState) Session() bool { return s.session }

type entryState struct {
	mode          fs.FileMode
	size, ino     int64
	mtime, change int64
	fresh         bool
}

func (e entryState) same(o entryState) bool {
	return !e.fresh && e.mode == o.mode && e.size == o.size && e.ino == o.ino && e.mtime == o.mtime && e.change == o.change
}

type scanned struct {
	root       *os.Root
	name, full string
}

// WriteWorkspaceChanges writes to w an archive of what changed in the
// workspace after since, and returns what the workspace holds now. Without
// since it archives all of it; with the state of a checkout the archive is
// marked as holding only what changed since. The rest is as WriteWorkspace. The workspace
// must not change meanwhile.
func WriteWorkspaceChanges(w io.Writer, dirs WorkspaceDirs, k KeepWorkspace, skip map[string]bool, since *WorkspaceState, deadline time.Time) (*WorkspaceState, error) {
	dirs = dirs.Own()
	if since == nil {
		since = &WorkspaceState{}
	}
	s := workspaceScan{limits: k, skip: skip, deadline: deadline, since: since, fresh: time.Now().Add(-FreshWindow).UnixNano(),
		now: &WorkspaceState{entries: make(map[string]entryState, len(since.entries))}}
	defer s.close()
	for _, tree := range append([][3]string{{dirs.Work, WorkspaceWork, "."}, {dirs.Repo, WorkspaceRepo, "."}}, homeTrees(dirs, k)...) {
		if err := s.tree(tree[0], tree[1], tree[2]); err != nil {
			return nil, err
		}
	}

	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	a := &workspaceWriter{tw: tar.NewWriter(gz), limits: k, deadline: deadline}
	if since.checkout {
		if err := writeCheckoutMarker(a.tw); err != nil {
			return nil, err
		}
	}
	for _, name := range s.removed() {
		if err := a.tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Format: tar.FormatPAX,
			PAXRecords: map[string]string{removedRecord: "1"}}); err != nil {
			return nil, fmt.Errorf("agentrunproto: archive removed %s: %w", name, err)
		}
	}
	for _, c := range s.changed {
		if _, err := a.entry(c.root, c.name, c.full); err != nil {
			return nil, fmt.Errorf("agentrunproto: archive %s: %w", c.full, err)
		}
	}
	if err := errors.Join(a.tw.Close(), gz.Close()); err != nil {
		return nil, fmt.Errorf("agentrunproto: finish checkpoint: %w", err)
	}
	return s.now, nil
}

func homeTrees(dirs WorkspaceDirs, k KeepWorkspace) [][3]string {
	out := make([][3]string, 0, len(k.HomePaths))
	for _, p := range k.HomePaths {
		out = append(out, [3]string{dirs.Home, WorkspaceHome, p})
	}
	return out
}

// workspaceScan compares a workspace with an earlier state.
type workspaceScan struct {
	limits     KeepWorkspace
	skip       map[string]bool
	deadline   time.Time
	fresh      int64
	since, now *WorkspaceState
	changed    []scanned
	replaced   []string // same name, other type
	bytes      int64
	roots      []*os.Root
}

func (s *workspaceScan) close() {
	for _, r := range s.roots {
		_ = r.Close()
	}
}

func (s *workspaceScan) tree(dir, top, start string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("agentrunproto: open workspace %s: %w", top, err)
	}
	s.roots = append(s.roots, root)
	if err := s.dir(root, top, start); err != nil {
		return fmt.Errorf("agentrunproto: scan workspace %s: %w", top, err)
	}
	return nil
}

// dir scans one directory. It opens each directory once and asks for its
// entries' details relative to it, so a deep tree costs no path walks.
func (s *workspaceScan) dir(root *os.Root, top, name string) error {
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil {
		return err
	} else if !info.IsDir() { // a session path that is one file
		return s.entry(root, top, name, info)
	}
	if name != "." && s.now.entries[path.Join(top, name)] == (entryState{}) { // a session path's own directory
		info, err := root.Lstat(name)
		if err != nil {
			return err
		}
		if err := s.record(root, name, path.Join(top, name), info); err != nil {
			return err
		}
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, child := range names {
		if !utf8.ValidString(child) {
			continue
		}
		info, err := lstatIn(f, root, name, child)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.entry(root, top, path.Join(name, child), info); err != nil {
			return err
		}
	}
	return nil
}

func (s *workspaceScan) entry(root *os.Root, top, name string, info fs.FileInfo) error {
	full := path.Join(top, name)
	if s.skip[full] || (!info.IsDir() && !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0) {
		return nil
	}
	if err := s.record(root, name, full, info); err != nil {
		return err
	}
	if info.IsDir() {
		return s.dir(root, top, name)
	}
	if top == WorkspaceHome && info.Mode().IsRegular() {
		s.now.session = true
	}
	return nil
}

func (s *workspaceScan) record(root *os.Root, name, full string, info fs.FileInfo) error {
	if !time.Now().Before(s.deadline) {
		return ErrWorkspaceTimeout
	}
	e := entryState{mode: info.Mode(), mtime: info.ModTime().UnixNano()}
	if !info.IsDir() {
		e.size = info.Size()
	}
	e.ino, e.change = inodeAndChange(info)
	e.fresh = e.change >= s.fresh
	s.now.entries[full] = e
	s.bytes += e.size
	if len(s.now.entries) > s.limits.MaxEntries || s.bytes > s.limits.MaxExtractedBytes {
		return ErrWorkspaceTooLarge
	}
	old, known := s.since.entries[full]
	if known && old.same(e) {
		return nil
	}
	if known && old.mode.Type() != e.mode.Type() {
		s.replaced = append(s.replaced, full)
	}
	s.changed = append(s.changed, scanned{root, name, full})
	return nil
}

// removed lists what is gone or changed its type, without what lies under
// another removed path.
func (s *workspaceScan) removed() []string {
	names := s.replaced
	for name := range s.since.entries {
		if _, ok := s.now.entries[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	gone := make(map[string]bool, len(names))
	return slices.DeleteFunc(names, func(name string) bool {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if gone[dir] {
				return true
			}
		}
		gone[name] = true
		return false
	})
}

// removeEntry applies a removal while restoring.
func (x *workspaceReader) removeEntry(root *os.Root, top, name string) error {
	if err := root.RemoveAll(name); err != nil {
		return err
	}
	full := path.Join(top, name)
	for made := range x.made {
		if made == full || strings.HasPrefix(made, full+"/") {
			delete(x.made, made)
		}
	}
	return nil
}
