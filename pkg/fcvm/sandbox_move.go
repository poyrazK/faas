package fcvm

// adr: 20270101161500 — a live move carries a running session to another
// node. Each round is a capture taken like a fork's: the guest pauses only
// while Firecracker writes the snapshot and its volume is cloned. A round is
// kept as plain files on this node, never uploaded, and the next node copies
// what changed since the round before (storage.SendNodeCopy). The last round
// is the session's ordinary pause capture, read from this node's cache.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// DefaultSandboxMoveRoot is where vmmd keeps moves' rounds: on /srv/fc, whose
// XFS shares blocks between a round and the one before.
const DefaultSandboxMoveRoot = "/srv/fc/sandbox-moves"

// The objects of a move: a capture's four and the session's volume.
const (
	SandboxMoveMem     = "mem"
	SandboxMoveVMState = "vmstate"
	SandboxMoveDrive   = "drive"
	SandboxMoveBacking = "backing"
	SandboxMoveVolume  = "volume"
)

var (
	// ErrSandboxMoveUnsupported: this session cannot move live.
	ErrSandboxMoveUnsupported = errors.New("fcvm: the sandbox cannot move live")
	// ErrSandboxMoveObject: the node does not hold the object asked for.
	ErrSandboxMoveObject = errors.New("fcvm: no such sandbox move object")
	// ErrSandboxMoveDisk: the node lacks the disk to take the move.
	ErrSandboxMoveDisk = errors.New("fcvm: not enough disk for the sandbox move")
)

// SandboxMoves keeps moves' rounds under one directory:
// <root>/<account>/<sandbox>/<capture>/<object>.
type SandboxMoves struct {
	Root    string
	Volumes *SandboxVolumes
	// free is freeDiskBytes; tests replace it.
	free func(dir string) (int64, error)
}

// NewSandboxMoves keeps rounds under root.
func NewSandboxMoves(root string, volumes *SandboxVolumes) *SandboxMoves {
	return &SandboxMoves{Root: root, Volumes: volumes, free: freeDiskBytes}
}

// Clear deletes every round: a restarted vmmd continues no move.
func (s *SandboxMoves) Clear() error {
	if s == nil || s.Root == "" {
		return nil
	}
	accounts, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("fcvm: clear sandbox moves: %w", err)
	}
	var errs []error
	for _, a := range accounts {
		errs = append(errs, os.RemoveAll(filepath.Join(s.Root, a.Name())))
	}
	return errors.Join(errs...)
}

// captureID is the capture a session memory key of the account names.
func captureID(accountID, memKey string) (string, error) {
	if !storagekey.IsSandboxSessionSnapshotKey(memKey, accountID) {
		return "", fmt.Errorf("fcvm: %q is no session capture of the account", memKey)
	}
	id := path.Base(path.Dir(path.Dir(memKey)))
	if uuid.Validate(id) != nil {
		return "", fmt.Errorf("fcvm: capture id %q is no UUID", id)
	}
	return id, nil
}

// dir is the directory of a move's capture on this node.
func (s *SandboxMoves) dir(accountID, sandboxID, memKey string) (string, error) {
	if s == nil || s.Root == "" {
		return "", ErrSandboxMoveUnsupported
	}
	if !safeVolumeSegment(accountID) || !safeVolumeSegment(sandboxID) {
		return "", fmt.Errorf("fcvm: sandbox move of %q/%q: invalid id", accountID, sandboxID)
	}
	id, err := captureID(accountID, memKey)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Root, accountID, sandboxID, id), nil
}

// Make makes the directory of a move's capture.
func (s *SandboxMoves) Make(accountID, sandboxID, memKey string) (string, error) {
	dir, err := s.dir(accountID, sandboxID, memKey)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("fcvm: sandbox move: %w", err)
	}
	return dir, nil
}

// Drop deletes a round, and the session's directory with its last one.
func (s *SandboxMoves) Drop(accountID, sandboxID, memKey string) error {
	dir, err := s.dir(accountID, sandboxID, memKey)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("fcvm: drop sandbox move round: %w", err)
	}
	// Each fails, and may, while it holds another round or session.
	_ = os.Remove(filepath.Dir(dir))
	_ = os.Remove(filepath.Dir(filepath.Dir(dir)))
	return nil
}

// SetFree replaces how the moves' free disk is read, for tests.
func (s *SandboxMoves) SetFree(free func(dir string) (int64, error)) { s.free = free }

// Room checks that want more bytes leave floor free on the moves' disk.
func (s *SandboxMoves) Room(want, floor int64) error {
	free, err := s.free(s.Root)
	if err != nil {
		return fmt.Errorf("fcvm: free space for a sandbox move: %w", err)
	}
	if free-want < floor {
		return fmt.Errorf("%w: %d bytes free, %d needed beside %d kept free", ErrSandboxMoveDisk, free, want, floor)
	}
	return nil
}

// Object is the file of one object of a move's capture on this node: a
// round's, or that of the session's pause capture, which the node's cache
// holds, and of the volume as the pause left it.
func (s *SandboxMoves) Object(store storage.StorageBackend, accountID, sandboxID, memKey, object string) (string, error) {
	key, err := moveObjectKey(memKey, object)
	if err != nil {
		return "", err
	}
	dir, err := s.dir(accountID, sandboxID, memKey)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(dir); err == nil {
		return regularFile(filepath.Join(dir, object))
	}
	if object == SandboxMoveVolume {
		file, err := s.Volumes.Path(accountID, sandboxID)
		if err != nil {
			return "", err
		}
		return regularFile(file)
	}
	if store == nil {
		return "", ErrSandboxMoveObject
	}
	file, ok, err := storage.LocalPathWithoutTouch(store, key)
	if err != nil {
		return "", fmt.Errorf("fcvm: sandbox move object: %w", err)
	}
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrSandboxMoveObject, object)
	}
	return regularFile(file)
}

func regularFile(file string) (string, error) {
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s", ErrSandboxMoveObject, filepath.Base(file))
	}
	if err != nil {
		return "", fmt.Errorf("fcvm: sandbox move object: %w", err)
	}
	return file, nil
}

// moveObjectKey is the storage key of a capture's object; the volume has none.
func moveObjectKey(memKey, object string) (string, error) {
	snap := state.Snapshot{StorageKey: memKey}
	switch object {
	case SandboxMoveMem:
		return memKey, nil
	case SandboxMoveVMState:
		return state.SnapshotVMStateKey(snap), nil
	case SandboxMoveDrive:
		return state.SnapshotDriveKey(snap), nil
	case SandboxMoveBacking:
		return state.SnapshotBackingKey(snap), nil
	case SandboxMoveVolume:
		return "", nil
	}
	return "", fmt.Errorf("%w: %q", ErrSandboxMoveObject, object)
}

// moveRoundStore takes one round's objects as files named after the last
// segment of their keys. A file source is cloned, so a round shares its
// unchanged blocks with the capture it came from.
type moveRoundStore struct{ dir string }

func (s moveRoundStore) file(key string) (string, error) {
	switch name := path.Base(key); name {
	case SandboxMoveMem, SandboxMoveVMState, SandboxMoveDrive, SandboxMoveBacking:
		return filepath.Join(s.dir, name), nil
	default:
		return "", fmt.Errorf("fcvm: sandbox move round takes no %q", key)
	}
}

func (s moveRoundStore) Put(ctx context.Context, key string, r io.Reader) error {
	file, err := s.file(key)
	if err != nil {
		return err
	}
	if d, ok := r.(storage.DriveDeltaSource); ok {
		r = d.File
	}
	if src, ok := r.(*os.File); ok {
		if _, err := storage.CloneOpenFile(file, src); err != nil {
			return fmt.Errorf("fcvm: sandbox move round: %w", err)
		}
		return nil
	}
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:forbidigo // a round's own directory.
	if err != nil {
		return fmt.Errorf("fcvm: sandbox move round: %w", err)
	}
	_, err = io.Copy(out, r)
	if err := errors.Join(err, out.Close(), ctx.Err()); err != nil {
		return fmt.Errorf("fcvm: sandbox move round: %w", err)
	}
	return nil
}

func (s moveRoundStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	file, err := s.file(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(file) //nolint:forbidigo // a round's own directory.
	if errors.Is(err, os.ErrNotExist) {
		return nil, storage.ErrNotFound
	}
	return f, err
}

func (s moveRoundStore) Delete(_ context.Context, key string) error {
	file, err := s.file(key)
	if err != nil {
		return err
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SandboxMoveRound names one round of a running session's move. Volume: the
// session has a workspace volume, cloned with the capture.
type SandboxMoveRound struct {
	Instance  string
	SandboxID string
	AccountID string
	CaptureID string
	Volume    bool
	Moves     *SandboxMoves
	// Resumed, when set, runs as soon as the guest runs again; the round's
	// files take longer.
	Resumed func()
}

// SandboxMoveCaptured is a round on this node.
type SandboxMoveCaptured struct {
	StorageKey  string
	FCVersion   string
	MemBytes    int64
	VolumeBytes int64
}

// sandboxMoveResumeTimeout bounds the resume after a round that ran out of time.
const sandboxMoveResumeTimeout = 30 * time.Second

// CaptureSandboxMove takes one round of sandboxID's VM and leaves it running.
// A caller that gives the round up does not stop it half way, which could
// leave the guest paused: the round ends, and its files are deleted.
func (m *Manager) CaptureSandboxMove(ctx context.Context, r SandboxMoveRound) (out SandboxMoveCaptured, err error) {
	if m == nil || m.vmm == nil || r.Moves == nil {
		return out, ErrSandboxMoveUnsupported
	}
	if id, err := uuid.Parse(r.CaptureID); err != nil || id.String() != r.CaptureID {
		return out, errors.New("fcvm: a sandbox move round needs a capture UUID")
	}
	m.mu.Lock()
	inst, ok := m.live[r.Instance]
	ours := ok && inst != nil && inst.SandboxID == r.SandboxID && inst.ExecutionOnly
	m.mu.Unlock()
	if !ours {
		return out, ErrSandboxNotFound
	}
	if m.isFrozen(inst) {
		return out, fmt.Errorf("fcvm: move sandbox %s: %w", r.Instance, ErrInstanceFrozen)
	}
	if r.Volume && r.Moves.Volumes.Loading(r.AccountID, r.SandboxID) {
		return out, fmt.Errorf("%w: its volume is still loading", ErrSandboxMoveUnsupported)
	}
	memKey := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace(r.AccountID), "", r.CaptureID)
	dir, err := r.Moves.Make(r.AccountID, r.SandboxID, memKey)
	if err != nil {
		return out, err
	}
	defer func() {
		if err != nil {
			_ = r.Moves.Drop(r.AccountID, r.SandboxID, memKey)
		}
	}()
	spec := SnapshotSpec{StorageKey: memKey, VMStateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: memKey}),
		Storage: moveRoundStore{dir: dir}, whenResumed: r.Resumed}
	if r.Volume {
		volume, err := r.Moves.Volumes.Path(r.AccountID, r.SandboxID)
		if err != nil {
			return out, err
		}
		// A copy instead of a clone would hold the guest paused for it.
		spec.whilePaused = func() error { return r.Moves.Volumes.reflink(filepath.Join(dir, SandboxMoveVolume), volume) }
	}
	snapCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(api.SandboxMoveRoundSec)*time.Second)
	defer cancel()
	info, err := m.WarmSnapshot(snapCtx, r.Instance, spec)
	if err != nil && snapCtx.Err() != nil {
		// WarmSnapshot resumes no guest once its context has ended.
		resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxMoveResumeTimeout)
		defer cancel()
		err = errors.Join(err, m.resumeWithRehearsalNetwork(resumeCtx, inst))
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return out, fmt.Errorf("fcvm: move sandbox %s: %w", r.Instance, err)
	}
	out = SandboxMoveCaptured{StorageKey: memKey, FCVersion: m.fcVersion, MemBytes: info.MemBytes}
	if r.Volume {
		out.VolumeBytes = allocatedBytesOrLogical(filepath.Join(dir, SandboxMoveVolume), 0)
	}
	return out, nil
}

// FirecrackerVersion is the Firecracker this node restores captures of.
func (m *Manager) FirecrackerVersion() string {
	if m == nil {
		return ""
	}
	return m.fcVersion
}

// SandboxMoveObject is the file of one object this node holds of a move.
func (m *Manager) SandboxMoveObject(moves *SandboxMoves, accountID, sandboxID, memKey, object string) (string, error) {
	if m == nil {
		return "", ErrSandboxMoveUnsupported
	}
	return moves.Object(m.storage, accountID, sandboxID, memKey, object)
}

// InstallSandboxMove makes the pulled files in the capture's directory this
// node's copy of the session's pause capture: node-first, as if the session
// had paused here, and pinned until the shared store holds it too.
func (m *Manager) InstallSandboxMove(ctx context.Context, moves *SandboxMoves, accountID, sandboxID, memKey string) error {
	if m == nil || m.storage == nil {
		return ErrSandboxMoveUnsupported
	}
	dir, err := moves.dir(accountID, sandboxID, memKey)
	if err != nil {
		return err
	}
	dst := storage.NodeFirst(m.storage)
	var done []string
	for _, object := range []string{SandboxMoveDrive, SandboxMoveVMState, SandboxMoveBacking, SandboxMoveMem} {
		key, err := moveObjectKey(memKey, object)
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(dir, object)) //nolint:forbidigo // a round's own directory.
		if errors.Is(err, os.ErrNotExist) && object == SandboxMoveBacking {
			continue
		}
		if err == nil {
			err = errors.Join(dst.Put(ctx, key, f), f.Close())
		}
		if err != nil {
			for _, key := range done {
				_ = storage.UnpinLocal(m.storage, key)
			}
			return fmt.Errorf("fcvm: install sandbox move %s: %w", object, err)
		}
		done = append(done, key)
	}
	return nil
}

// SettleSandboxMove ends a moved capture's pin once the shared store holds
// every object of it. It reports false while it does not.
func (m *Manager) SettleSandboxMove(ctx context.Context, memKey string) (bool, error) {
	if m == nil || m.storage == nil {
		return true, nil
	}
	keys := sandboxCaptureKeys(memKey)
	for _, key := range keys {
		if key == "" || !storage.LocalOnly(m.storage, key) {
			continue
		}
		held, _, err := storage.Exists(ctx, m.storage, key)
		if err != nil || !held {
			return false, err
		}
	}
	return true, m.UnpinSandboxCapture(memKey)
}

// InstallMoved makes file the session's volume on this node, as its source
// node's pause left it in backup id. It returns the volume's own backup of
// that id, for this node to upload should the source not get to it.
func (v *SandboxVolumes) InstallMoved(accountID, sandboxID, file, id string) (*PendingVolumeBackup, error) {
	volume, err := v.Path(accountID, sandboxID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(volume), 0o700); err != nil {
		return nil, fmt.Errorf("fcvm: sandbox volume dir: %w", err)
	}
	unlock := v.lockVolume(volume)
	err = v.removeVolumeFiles(volume)
	if err == nil {
		err = os.Rename(file, volume)
	}
	unlock()
	if err != nil {
		return nil, fmt.Errorf("fcvm: install moved sandbox volume: %w", err)
	}
	if id == "" {
		return nil, nil
	}
	return v.PrepareBackup(accountID, sandboxID, id)
}
