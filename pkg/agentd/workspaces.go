package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Kept workspaces (ADR-20261223080000). A run whose version keeps its
// workspace streams it, as one archive, after its harness has exited.
// agentd spools the chunks to disk, checks the archive against the digest
// the guest reported, and stores it as an input image, so a follow-up run
// gets it on its input drive. Nothing outside a VM opens the archive.

const (
	// outcomeWorkspaceUnavailable fails a run whose workspace is gone, or
	// that this deployment cannot start from one.
	outcomeWorkspaceUnavailable = "workspace_unavailable"
	// workspaceStoreTimeout bounds the upload: the run is not finished
	// until its workspace is kept or given up.
	workspaceStoreTimeout = time.Minute
	// workspaceSettleTimeout bounds recording that. Both together are shorter
	// than api.AgentConversationFilesSaveSec.
	workspaceSettleTimeout = 15 * time.Second
	// continuedFromEnv names the continued run to the harness.
	continuedFromEnv = "GREGALE_CONTINUED_FROM"
)

// WorkspaceStore records kept workspaces; *agentstore.Store implements it.
type WorkspaceStore interface {
	ReserveWorkspace(ctx context.Context, accountID, runID, token, key string) error
	SettleWorkspace(ctx context.Context, accountID, runID string, succeeded bool, w agentstore.SavedWorkspace) error
	ExpiredWorkspaces(ctx context.Context) ([]agentstore.ExpiredWorkspace, error)
	DeleteWorkspace(ctx context.Context, runID string) error
	ReserveWorkspaceImage(ctx context.Context, accountID, runID, key string) error
	KeepWorkspaceImage(ctx context.Context, accountID, runID, sha256 string, bytes int64) error

	ReserveCheckpoint(ctx context.Context, accountID, runID, token string, cp agentstore.SavedCheckpoint) error
	KeepCheckpoint(ctx context.Context, accountID, runID string, attempt, step int) error
	ReserveRewindImage(ctx context.Context, accountID, runID string, step int, key string) error
	KeepRewindImage(ctx context.Context, accountID, runID string, step int, sha256 string, bytes int64) error
	ExpiredCheckpoints(ctx context.Context) ([]agentstore.ExpiredCheckpoint, error)
	DeleteCheckpoint(ctx context.Context, cp agentstore.ExpiredCheckpoint) error
}

// Workspaces keeps finished runs' workspaces.
type Workspaces struct {
	Store   WorkspaceStore
	Storage storage.StorageBackend
	// TempDir holds archives while they arrive; empty: the OS default.
	TempDir string
}

// WithWorkspaces lets the replica keep workspaces and start runs from them.
// Without it no workspace is kept, and a run that continues another fails
// with workspace_unavailable.
func (a *Agentd) WithWorkspaces(w *Workspaces) *Agentd {
	a.workspaces = w
	return a.WithWorkspaceCleanup(w.Store, func(context.Context) (storage.StorageBackend, error) { return w.Storage, nil })
}

// WithWorkspaceCleanup only deletes expired workspaces. A replica that keeps
// none still owes that to those kept before: they are not redacted. open is
// called when there is an object to delete.
func (a *Agentd) WithWorkspaceCleanup(store WorkspaceStore, open func(context.Context) (storage.StorageBackend, error)) *Agentd {
	a.workspaceCleanup = &workspaceCleanup{store: store, open: open}
	return a
}

type workspaceCleanup struct {
	store   WorkspaceStore
	open    func(context.Context) (storage.StorageBackend, error)
	backend storage.StorageBackend
}

// remove deletes one workspace: the objects first, then its record, so a
// failure is retried and never leaves an unnamed object. A lost attempt of the
// run may have stored the one the record does not name.
func (c *workspaceCleanup) remove(ctx context.Context, w agentstore.ExpiredWorkspace) error {
	keys := []string{w.ImageKey, w.Key}
	if w.Key != "" {
		for _, key := range []string{agentrunproto.WorkspaceImageKey(w.AccountID, w.RunID), agentrunproto.WorkspaceChangesKey(w.AccountID, w.RunID)} {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	for _, key := range keys {
		if err := c.deleteObject(ctx, key); err != nil {
			return fmt.Errorf("delete workspace of run %s: %w", w.RunID, err)
		}
	}
	return c.store.DeleteWorkspace(ctx, w.RunID)
}

// deleteObject deletes key, unless it is empty or already gone.
func (c *workspaceCleanup) deleteObject(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	if c.backend == nil {
		var err error
		if c.backend, err = c.open(ctx); err != nil {
			return fmt.Errorf("open the artifact store: %w", err)
		}
	}
	if err := c.backend.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// wireWorkspace asks for the run's workspace when its version keeps it, and
// names the one a continued run starts from. It returns the input drive's
// key, empty for a fresh run.
func (a *Agentd) wireWorkspace(claim agentstore.Claim, req *agentrunproto.Request) (inputKey string, err error) {
	if claim.Continue != nil && (a.workspaces == nil || claim.Continue.Key == "") {
		return "", errors.New("the workspace of run " + claim.Continue.FromRunID + " is no longer available")
	}
	if a.workspaces == nil {
		return "", nil
	}
	idx := api.Plan(claim.Plan).PlanIndex()
	if claim.KeepWorkspace && claim.Context == nil {
		req.KeepWorkspace = &agentrunproto.KeepWorkspace{MaxBytes: api.AgentRunWorkspaceMaxBytes[idx],
			MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[idx], MaxEntries: api.AgentCheckoutEntriesMax}
		if preset, ok := agentpresets.Lookup(claim.Harness.Preset); ok {
			req.KeepWorkspace.HomePaths = preset.SessionPaths
		}
		a.wireCheckpoints(claim, req)
	}
	if c := claim.Continue; c != nil {
		// The bounds of the largest plan: the workspace was kept within its
		// own plan's, which may have been larger than today's.
		last := len(api.AgentCheckoutExtractedMaxBytes) - 1
		req.Restore = &agentrunproto.Checkout{SHA256: c.SHA256, Bytes: c.Bytes,
			MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[last], MaxEntries: api.AgentCheckoutEntriesMax}
		if c.Checkout != nil {
			req.Restore.CheckoutBytes = c.Checkout.Bytes
		}
		if c.Rewind != nil {
			req.Restore.Layers = len(c.Rewind.Checkpoints)
		}
		inputKey = c.Key
	}
	return inputKey, req.Validate()
}

// workspaceSpool is a run's archive while it arrives; only receive uses it.
type workspaceSpool struct {
	file *os.File
	hash hash.Hash
	size int64
	err  error
}

// spoolWorkspace takes one chunk. A failure is kept until the result: it
// costs the run its workspace, never its outcome.
func (r *run) spoolWorkspace(chunk []byte) {
	s := &r.workspace
	if s.err != nil || r.a.workspaces == nil {
		return
	}
	if s.file == nil {
		if s.file, s.err = os.CreateTemp(r.a.workspaces.TempDir, "agent-workspace-*.tar.gz"); s.err != nil {
			return
		}
		s.hash = sha256.New()
	}
	if _, s.err = s.file.Write(chunk); s.err == nil {
		_, _ = s.hash.Write(chunk)
		s.size += int64(len(chunk))
	}
}

func (r *run) dropWorkspaceSpool() {
	dropFile(r.workspace.file)
	r.workspace.file = nil
}

// keepWorkspace stores the archive the guest reported and returns what to
// record: nil when the run was not asked for one. A conversation's turn only
// reserves the object here: its user waits for the reply, so storeAfterEnd
// writes it once the turn has ended.
func (r *run) keepWorkspace(ctx context.Context, w *agentrunproto.Workspace) *agentstore.SavedWorkspace {
	switch {
	case !r.claim.KeepWorkspace || r.a.workspaces == nil:
		return nil
	case r.claim.Context != nil:
		return &agentstore.SavedWorkspace{Reason: "context"}
	case w == nil:
		// The harness never started, or an older node ran it.
		return &agentstore.SavedWorkspace{Reason: "not_saved"}
	case w.Reason != "":
		return &agentstore.SavedWorkspace{Reason: w.Reason}
	}
	saved, err := r.reserveWorkspace(ctx, *w)
	if err != nil {
		return r.workspaceFailed(err)
	}
	if saved.Storing = r.a.cfg.ReplyBeforeFiles && r.claim.ConversationID != ""; !saved.Storing {
		if err := r.storeWorkspace(ctx, *saved); err != nil {
			return r.workspaceFailed(err)
		}
	}
	return saved
}

func (r *run) workspaceFailed(err error) *agentstore.SavedWorkspace {
	r.a.log.Warn("agentd: keep workspace", "run_id", r.claim.RunID, "err", err)
	return &agentstore.SavedWorkspace{Reason: agentrunproto.WorkspaceFailed}
}

// storeAfterEnd stores the files of a conversation's turn that has ended, and
// starts the next one, which waited for them. A replica that dies here costs
// the next turn these files: it waits api.AgentConversationFilesSaveSec, and
// goes on from the transcript. ctx may end with the run's stream.
func (r *run) storeAfterEnd(ctx context.Context, f agentstore.Finish) {
	ctx = context.WithoutCancel(ctx)
	saved := *f.Workspace
	saved.Storing = false
	if err := r.storeWorkspace(ctx, saved); err != nil {
		stopped := saved.CheckpointsStopped
		saved = *r.workspaceFailed(err)
		saved.CheckpointsStopped = stopped
	}
	ctx, cancel := context.WithTimeout(ctx, workspaceSettleTimeout)
	defer cancel()
	if err := r.a.workspaces.Store.SettleWorkspace(ctx, r.claim.AccountID, r.claim.RunID, f.State == agentstore.StateSucceeded, saved); err != nil {
		r.a.log.Warn("agentd: record workspace", "run_id", r.claim.RunID, "err", err)
		return
	}
	r.a.advanceConversation(ctx, r.claim)
}

// reserveWorkspace checks the archive and records the object it goes to.
func (r *run) reserveWorkspace(ctx context.Context, w agentrunproto.Workspace) (*agentstore.SavedWorkspace, error) {
	s := &r.workspace
	if s.err != nil {
		return nil, fmt.Errorf("spool: %w", s.err)
	}
	if s.file == nil || s.size != w.Bytes || hex.EncodeToString(s.hash.Sum(nil)) != w.SHA256 {
		return nil, errors.New("the archive does not match its size or digest")
	}
	saved := &agentstore.SavedWorkspace{SHA256: w.SHA256, Bytes: w.Bytes, Session: w.Session}
	if w.FromCheckout {
		if r.checkout == nil {
			return nil, errNoCheckout
		}
		saved.Checkout = r.checkout
	}
	if err := r.a.workspaces.Store.ReserveWorkspace(ctx, r.claim.AccountID, r.claim.RunID, r.claim.LeaseToken, r.workspaceKey(*saved)); err != nil {
		return nil, err
	}
	return saved, nil
}

func (r *run) workspaceKey(w agentstore.SavedWorkspace) string {
	if w.Checkout != nil {
		return agentrunproto.WorkspaceChangesKey(r.claim.AccountID, r.claim.RunID)
	}
	return agentrunproto.WorkspaceImageKey(r.claim.AccountID, r.claim.RunID)
}

// storeWorkspace writes the reserved object: the input image of the next run.
// An archive that holds only what changed since the run's commit is stored as
// it is, so that the size of the repository does not hold up the run's end;
// continuedImage makes the image when a run continues this one.
func (r *run) storeWorkspace(ctx context.Context, w agentstore.SavedWorkspace) error {
	ctx, cancel := context.WithTimeout(ctx, workspaceStoreTimeout)
	defer cancel()
	began := time.Now()
	s := &r.workspace
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind: %w", err)
	}
	if w.Checkout != nil {
		if err := r.a.workspaces.Storage.Put(ctx, r.workspaceKey(w), s.file); err != nil {
			return fmt.Errorf("store the changes: %w", err)
		}
	} else if err := putInputImage(ctx, r.a.workspaces.Storage, r.workspaceKey(w), s.file, w.Bytes, [sha256.Size]byte(s.hash.Sum(nil))); err != nil {
		return err
	}
	r.a.metrics.workspaceStored(time.Since(began))
	return nil
}

// putInputImage stores archive as an input image.
func putInputImage(ctx context.Context, backend storage.StorageBackend, key string, archive io.Reader, size int64, sum [sha256.Size]byte) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(agentrunproto.WriteInputImage(pw, archive, size, sum)) }()
	if err := backend.Put(ctx, key, pr); err != nil {
		_ = pr.CloseWithError(err)
		return fmt.Errorf("store input image: %w", err)
	}
	return nil
}

// PruneWorkspacesOnce deletes expired workspaces.
func (a *Agentd) PruneWorkspacesOnce(ctx context.Context) error {
	c := a.workspaceCleanup
	if c == nil {
		return nil
	}
	return pruneObjects(ctx, a.log, "agentd: deleted expired run workspaces", c.store.ExpiredWorkspaces, c.remove)
}

// pruneObjects deletes what list returns, batch by batch. One that cannot be
// deleted is tried again next time, and does not hold up the others; it gives
// up when a whole batch fails.
func pruneObjects[T any](ctx context.Context, log *slog.Logger, done string, list func(context.Context) ([]T, error), remove func(context.Context, T) error) error {
	total := 0
	defer func() {
		if total > 0 {
			log.Info(done, "count", total)
		}
	}()
	var firstErr error
	for range pruneBatches {
		batch, err := list(ctx)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		deleted := 0
		for _, item := range batch {
			if err := remove(ctx, item); err == nil {
				deleted++
			} else if firstErr == nil {
				firstErr = err
			}
		}
		total += deleted
		if deleted == 0 {
			break
		}
	}
	return firstErr
}
