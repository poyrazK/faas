package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Checkpoints (ADR-20261224211500). A run whose version takes them sends its
// workspace as it was before each model call, each time only what changed.
// agentd spools every archive and stores it in the background, in order. The
// first one it cannot store ends that: a later one would miss its changes.
// It costs the run no more than that, never its outcome.
//
// A run that goes back to a step needs every archive up to it, one after
// another on its input drive. That image is made when a step is first asked
// for, and kept for the next run that goes back there.

// wireCheckpoints asks for the run's checkpoints when its version takes them
// and its harness has a session to go back to.
func (a *Agentd) wireCheckpoints(claim agentstore.Claim, req *agentrunproto.Request) {
	preset, ok := agentpresets.Lookup(claim.Harness.Preset)
	ownCommand := len(claim.Harness.Run) == 0 || slices.Equal(claim.Harness.Run, preset.Run)
	if !a.cfg.Checkpoints || !claim.Checkpoints || req.KeepWorkspace == nil || !ok || !ownCommand || len(preset.Continue) == 0 {
		return
	}
	limit := api.AgentRunCheckpointsMaxBytes[api.Plan(claim.Plan).PlanIndex()]
	if limit == 0 {
		return
	}
	req.Checkpoints = &agentrunproto.Checkpoints{MaxBytes: limit, MaxSteps: api.AgentRunCheckpointsMax, SessionResultKey: preset.SessionResultKey,
		ConversationHeaders: preset.ConversationHeaders}
}

// checkpointLeaveTimeout bounds storing what arrived before a hand-over; it
// leaves the rest of api.AgentRunHandoverDrainSec to the hand-over itself.
const checkpointLeaveTimeout = 5 * time.Second

// checkpointSaver stores one run's checkpoints. receive calls everything but
// work, which runs on its own goroutine.
type checkpointSaver struct {
	run    *run
	coming agentrunproto.Checkpoint
	file   *os.File
	hash   hash.Hash
	size   int64

	queue  chan spooledCheckpoint
	done   chan struct{}
	cancel context.CancelFunc

	mu      sync.Mutex
	stopped string
}

type spooledCheckpoint struct {
	agentrunproto.Checkpoint
	file *os.File
}

func (s *checkpointSaver) stop(reason string, step int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != "" {
		return
	}
	s.stopped = reason
	s.run.a.log.Warn("agentd: keep checkpoint", "run_id", s.run.claim.RunID, "step", step, "err", err)
}

func (s *checkpointSaver) reason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// receive takes one chunk of either checkpoint stream.
func (s *checkpointSaver) receive(ctx context.Context, stream string, chunk []byte) {
	if s.run.a.workspaces == nil || s.reason() != "" {
		return
	}
	if err := s.spool(ctx, stream, chunk); err != nil {
		s.stop(agentrunproto.CheckpointsFailed, s.coming.Step, err)
	}
}

func (s *checkpointSaver) spool(ctx context.Context, stream string, chunk []byte) error {
	if stream == agentrunproto.StreamCheckpoint {
		if s.file != nil {
			return errors.New("the checkpoint before is incomplete")
		}
		s.coming = agentrunproto.Checkpoint{}
		if err := json.Unmarshal(chunk, &s.coming); err != nil {
			return fmt.Errorf("decode checkpoint: %w", err)
		}
		var err error
		s.file, err = os.CreateTemp(s.run.a.workspaces.TempDir, "agent-checkpoint-*.tar.gz")
		s.hash, s.size = sha256.New(), 0
		return err
	}
	if s.file == nil {
		return errors.New("checkpoint data without a checkpoint")
	}
	if _, err := s.file.Write(chunk); err != nil {
		return fmt.Errorf("spool: %w", err)
	}
	_, _ = s.hash.Write(chunk)
	if s.size += int64(len(chunk)); s.size < s.coming.Bytes {
		return nil
	}
	if s.size != s.coming.Bytes || hex.EncodeToString(s.hash.Sum(nil)) != s.coming.SHA256 {
		return errors.New("the archive does not match its size or digest")
	}
	if s.queue == nil {
		ctx, s.cancel = context.WithCancel(ctx)
		// Never full: the request bounds how many there are.
		s.queue, s.done = make(chan spooledCheckpoint, api.AgentRunCheckpointsMax+1), make(chan struct{})
		go s.work(ctx)
	}
	select {
	case s.queue <- spooledCheckpoint{Checkpoint: s.coming, file: s.file}:
		s.file = nil
		return nil
	default:
		return errors.New("more checkpoints than asked for")
	}
}

func (s *checkpointSaver) work(ctx context.Context) {
	defer close(s.done)
	failed := false // here only: a bad arrival costs none of those before it
	for cp := range s.queue {
		if !failed {
			if err := s.store(ctx, cp); err != nil {
				failed = true
				s.stop(agentrunproto.CheckpointsFailed, cp.Step, err)
			}
		}
		dropFile(cp.file)
	}
}

func (s *checkpointSaver) store(ctx context.Context, cp spooledCheckpoint) error {
	ctx, cancel := context.WithTimeout(ctx, workspaceStoreTimeout)
	defer cancel()
	claim, w := s.run.claim, s.run.a.workspaces
	var checkout *agentstore.CheckoutArchive
	if cp.FromCheckout {
		if checkout = s.run.checkout; checkout == nil {
			return errNoCheckout
		}
	}
	key := agentrunproto.CheckpointKey(claim.AccountID, claim.RunID, claim.Attempt, cp.Step)
	if err := w.Store.ReserveCheckpoint(ctx, claim.AccountID, claim.RunID, claim.LeaseToken, agentstore.SavedCheckpoint{Step: cp.Step, Key: key,
		SHA256: cp.SHA256, Bytes: cp.Bytes, Session: cp.Session, Checkout: checkout}); err != nil {
		return err
	}
	if _, err := cp.file.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind: %w", err)
	}
	if err := w.Storage.Put(ctx, key, cp.file); err != nil {
		return fmt.Errorf("store checkpoint: %w", err)
	}
	return w.Store.KeepCheckpoint(ctx, claim.AccountID, claim.RunID, claim.Attempt, cp.Step)
}

// finish waits up to limit for the checkpoints still being stored, and
// returns why they stopped early, if they did.
func (s *checkpointSaver) finish(limit time.Duration) string {
	if s.queue != nil {
		timeout := time.AfterFunc(limit, func() {
			s.stop(agentrunproto.CheckpointsTimeout, s.coming.Step, errors.New("not stored in time"))
			s.cancel()
		})
		close(s.queue)
		<-s.done
		timeout.Stop()
		s.cancel()
		s.queue = nil
	}
	if s.file != nil {
		s.stop(agentrunproto.CheckpointsFailed, s.coming.Step, errors.New("only a part of it arrived"))
	}
	return s.reason()
}

// leave stores what arrived before the run is handed over. One the next
// agentd would get only the rest of ends them, as one that is not stored.
func (s *checkpointSaver) leave() { s.finish(checkpointLeaveTimeout) }

// drop stops storing and removes what is spooled.
func (s *checkpointSaver) drop() {
	if s.queue != nil {
		s.cancel()
		s.finish(workspaceStoreTimeout)
	}
	dropFile(s.file)
	s.file = nil
}

func dropFile(f *os.File) {
	if f != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
	}
}

// continuedImage returns the input image of a run that goes back to a step, or
// that continues a workspace holding only changes. It makes the image when no
// run needed it before. A *CheckoutError fails the run; any other error may
// pass.
func (a *Agentd) continuedImage(ctx context.Context, claim agentstore.Claim) (agentstore.Continuation, error) {
	c := *claim.Continue
	parts := []agentstore.SavedCheckpoint{{Key: c.ChangesKey, SHA256: c.SHA256, Bytes: c.Bytes}}
	if c.Rewind != nil {
		parts = c.Rewind.Checkpoints
	}
	if a.workspaces == nil || len(parts) == 0 {
		return c, continuedUnavailable(c, errors.New("its saved files are gone"))
	}
	if c.Key != "" {
		return c, nil
	}
	image, err := a.workspaces.spoolImage(ctx, claim.AccountID, c.Checkout)
	if errors.Is(err, errCheckoutGone) {
		return c, continuedUnavailable(c, err)
	}
	if err != nil {
		return c, fmt.Errorf("agentd: %w", err)
	}
	defer dropFile(image.file)
	for _, part := range parts {
		if err := a.fetchCheckpoint(ctx, image, part); err != nil {
			if errors.Is(err, errCheckpointDamaged) {
				return c, continuedUnavailable(c, err)
			}
			return c, fmt.Errorf("agentd: %w", err)
		}
	}
	sum, err := image.finish()
	if errors.Is(err, errImageTooLarge) {
		return c, continuedUnavailable(c, err)
	}
	if err != nil {
		return c, fmt.Errorf("agentd: %w", err)
	}
	store := a.workspaces.Store
	key := agentrunproto.WorkspaceImageKey(claim.AccountID, c.FromRunID)
	if c.Rewind != nil {
		key = agentrunproto.RewindImageKey(claim.AccountID, c.FromRunID, c.Rewind.Step)
		err = store.ReserveRewindImage(ctx, claim.AccountID, c.FromRunID, c.Rewind.Step, key)
	} else {
		err = store.ReserveWorkspaceImage(ctx, claim.AccountID, c.FromRunID, key)
	}
	if err != nil {
		return c, fmt.Errorf("agentd: %w", err)
	}
	if err := putInputImage(ctx, a.workspaces.Storage, key, image.file, image.size, sum); err != nil {
		return c, fmt.Errorf("agentd: %w", err)
	}
	c.Key, c.SHA256, c.Bytes = key, hex.EncodeToString(sum[:]), image.size
	if c.Rewind != nil {
		err = store.KeepRewindImage(ctx, claim.AccountID, c.FromRunID, c.Rewind.Step, c.SHA256, c.Bytes)
	} else {
		err = store.KeepWorkspaceImage(ctx, claim.AccountID, c.FromRunID, c.SHA256, c.Bytes)
	}
	if err != nil {
		return c, fmt.Errorf("agentd: %w", err)
	}
	return c, nil
}

// errCheckpointDamaged means a stored checkpoint is missing or not what was
// stored.
var errCheckpointDamaged = errors.New("a stored archive is missing or damaged")

// fetchCheckpoint copies a stored archive, a checkpoint or a workspace's
// changes, to w.
func (a *Agentd) fetchCheckpoint(ctx context.Context, w io.Writer, cp agentstore.SavedCheckpoint) error {
	object, err := a.workspaces.Storage.Get(ctx, cp.Key)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return errCheckpointDamaged
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", cp.Key, err)
	}
	defer func() { _ = object.Close() }()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, sum), io.LimitReader(object, cp.Bytes+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", cp.Key, err)
	}
	if n != cp.Bytes || hex.EncodeToString(sum.Sum(nil)) != cp.SHA256 {
		return errCheckpointDamaged
	}
	return nil
}

func continuedUnavailable(c agentstore.Continuation, why error) error {
	what := "the workspace"
	if c.Rewind != nil {
		what = fmt.Sprintf("step %d", c.Rewind.Step)
	}
	return &CheckoutError{Code: outcomeWorkspaceUnavailable,
		Err: fmt.Errorf("%s of run %s is no longer available: %w", what, c.FromRunID, why)}
}

// PruneCheckpointsOnce deletes expired checkpoints, as PruneWorkspacesOnce
// does workspaces.
func (a *Agentd) PruneCheckpointsOnce(ctx context.Context) error {
	c := a.workspaceCleanup
	if c == nil {
		return nil
	}
	return pruneObjects(ctx, a.log, "agentd: deleted expired run checkpoints", c.store.ExpiredCheckpoints,
		func(ctx context.Context, cp agentstore.ExpiredCheckpoint) error {
			for _, key := range []string{cp.ImageKey, cp.Key} {
				if err := c.deleteObject(ctx, key); err != nil {
					return fmt.Errorf("delete step %d of run %s: %w", cp.Step, cp.RunID, err)
				}
			}
			return c.store.DeleteCheckpoint(ctx, cp)
		})
}
