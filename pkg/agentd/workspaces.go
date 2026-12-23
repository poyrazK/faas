package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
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
	// continuedFromEnv names the continued run to the harness.
	continuedFromEnv = "GREGALE_CONTINUED_FROM"
)

// WorkspaceStore records kept workspaces; *agentstore.Store implements it.
type WorkspaceStore interface {
	ReserveWorkspace(ctx context.Context, accountID, runID, token, key string) error
	ExpiredWorkspaces(ctx context.Context) ([]agentstore.ExpiredWorkspace, error)
	DeleteWorkspace(ctx context.Context, runID string) error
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

// remove deletes one workspace: the object first, then its record, so a
// failure is retried and never leaves an unnamed object.
func (c *workspaceCleanup) remove(ctx context.Context, w agentstore.ExpiredWorkspace) error {
	if w.Key != "" {
		if c.backend == nil {
			var err error
			if c.backend, err = c.open(ctx); err != nil {
				return fmt.Errorf("open the artifact store: %w", err)
			}
		}
		if err := c.backend.Delete(ctx, w.Key); err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete workspace of run %s: %w", w.RunID, err)
		}
	}
	return c.store.DeleteWorkspace(ctx, w.RunID)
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
	}
	if c := claim.Continue; c != nil {
		// The bounds of the largest plan: the workspace was kept within its
		// own plan's, which may have been larger than today's.
		last := len(api.AgentCheckoutExtractedMaxBytes) - 1
		req.Restore = &agentrunproto.Checkout{SHA256: c.SHA256, Bytes: c.Bytes,
			MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[last], MaxEntries: api.AgentCheckoutEntriesMax}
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
	if f := r.workspace.file; f != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		r.workspace.file = nil
	}
}

// keepWorkspace stores the archive the guest reported and returns what to
// record: nil when the run was not asked for one.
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
	ctx, cancel := context.WithTimeout(ctx, workspaceStoreTimeout)
	defer cancel()
	if err := r.storeWorkspace(ctx, *w); err != nil {
		r.a.log.Warn("agentd: keep workspace", "run_id", r.claim.RunID, "err", err)
		return &agentstore.SavedWorkspace{Reason: agentrunproto.WorkspaceFailed}
	}
	return &agentstore.SavedWorkspace{SHA256: w.SHA256, Bytes: w.Bytes, Session: w.Session}
}

func (r *run) storeWorkspace(ctx context.Context, w agentrunproto.Workspace) error {
	s := &r.workspace
	if s.err != nil {
		return fmt.Errorf("spool: %w", s.err)
	}
	if s.file == nil || s.size != w.Bytes || hex.EncodeToString(s.hash.Sum(nil)) != w.SHA256 {
		return errors.New("the archive does not match its size or digest")
	}
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind: %w", err)
	}
	key := agentrunproto.WorkspaceImageKey(r.claim.AccountID, r.claim.RunID)
	if err := r.a.workspaces.Store.ReserveWorkspace(ctx, r.claim.AccountID, r.claim.RunID, r.claim.LeaseToken, key); err != nil {
		return err
	}
	return putInputImage(ctx, r.a.workspaces.Storage, key, s.file, w.Bytes, [sha256.Size]byte(s.hash.Sum(nil)))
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

// PruneWorkspacesOnce deletes expired workspaces. One that cannot be deleted
// is tried again next time, and does not hold up the others; it
// gives up when a whole batch fails.
func (a *Agentd) PruneWorkspacesOnce(ctx context.Context) error {
	c := a.workspaceCleanup
	if c == nil {
		return nil
	}
	total := 0
	defer func() {
		if total > 0 {
			a.log.Info("agentd: deleted expired run workspaces", "count", total)
		}
	}()
	var firstErr error
	for range pruneBatches {
		batch, err := c.store.ExpiredWorkspaces(ctx)
		if err != nil {
			return errors.Join(firstErr, err)
		}
		deleted := 0
		for _, w := range batch {
			if err := c.remove(ctx, w); err == nil {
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
