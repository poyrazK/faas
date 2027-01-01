package fcvm

// Sandbox fork (ADR-20261122132055 §3). A fork captures a running session VM
// without ending it: the warm-snapshot path pauses the guest only while
// Firecracker writes the snapshot and the session's volume is cloned, then
// resumes it before the capture is published. The capture is a session
// capture like a pause's, under the account's session namespace and
// published node-first; each fork restores it into a session of its own
// (WakeSandbox with SessionCapture), taking a new instance identity, with a
// volume restored from the clone's backup.

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// SandboxFork names one fork capture of a running session. Volumes and
// VolumeBackupID, when set, clone the session's volume as the capture
// leaves it, for backup VolumeBackupID. NamedVolumes clones each named volume
// the session writes the same way (ADR-20261227150000 §4), from Volumes.
type SandboxFork struct {
	Instance       string
	SandboxID      string
	AccountID      string
	CaptureID      string
	Volumes        *SandboxVolumes
	VolumeBackupID string
	NamedVolumes   []SandboxForkVolume
}

// SandboxForkVolume is a named volume a fork clones, for version VersionID.
type SandboxForkVolume struct {
	VolumeID  string
	VersionID string
}

// SandboxForked is a fork's capture and, for a session with a volume, the
// volume's clone at the capture, still to upload.
type SandboxForked struct {
	SandboxPaused
	Volume *PendingVolumeBackup
	// Named are the named volumes' clones, in the order asked for.
	Named []*PendingVolumeBackup
}

// cloneVolumes clones the fork's volumes, all while the guest is paused, so
// they and the capture's memory are one moment.
func (f SandboxFork) cloneVolumes() (volume *PendingVolumeBackup, named []*PendingVolumeBackup, err error) {
	if f.VolumeBackupID != "" {
		if volume, err = f.Volumes.PrepareBackup(f.AccountID, f.SandboxID, f.VolumeBackupID); err != nil {
			return nil, nil, err
		}
	}
	for _, v := range f.NamedVolumes {
		p, err := f.Volumes.PrepareBackup(f.AccountID, v.VolumeID, v.VersionID)
		if err != nil {
			discardClones(volume, named)
			return nil, nil, err
		}
		p.Aside = true
		named = append(named, p)
	}
	return volume, named, nil
}

func discardClones(volume *PendingVolumeBackup, named []*PendingVolumeBackup) {
	if volume != nil {
		volume.Discard()
		volume.unmark()
	}
	for _, p := range named {
		p.Discard()
	}
}

// ForkSandbox captures sandboxID's VM and leaves it running. A frozen VM is
// refused: the caller thaws it first, as for a pause.
func (m *Manager) ForkSandbox(ctx context.Context, f SandboxFork) (SandboxForked, error) {
	if m == nil || m.vmm == nil {
		return SandboxForked{}, errors.New("fcvm: sandbox sessions are not configured")
	}
	id, err := uuid.Parse(f.CaptureID)
	if err != nil || id.String() != f.CaptureID || f.AccountID == "" || f.SandboxID == "" {
		return SandboxForked{}, errors.New("fcvm: a sandbox fork needs a session, an account and a capture UUID")
	}
	clones := f.VolumeBackupID != "" || len(f.NamedVolumes) > 0
	if (f.Volumes != nil) != clones {
		return SandboxForked{}, errors.New("fcvm: a sandbox fork clones a volume with both its volumes and a backup ID")
	}
	m.mu.Lock()
	inst, ok := m.live[f.Instance]
	ours := ok && inst != nil && inst.SandboxID == f.SandboxID && inst.ExecutionOnly
	var networkless bool
	if ours {
		networkless = inst.Lease.Networkless
	}
	m.mu.Unlock()
	if !ours {
		return SandboxForked{}, ErrSandboxNotFound
	}
	if m.isFrozen(inst) {
		return SandboxForked{}, fmt.Errorf("fcvm: fork sandbox %s: %w", f.Instance, ErrInstanceFrozen)
	}
	memKey := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace(f.AccountID), "", f.CaptureID)
	if !storagekey.IsSandboxSessionSnapshotKey(memKey, f.AccountID) || state.SnapshotDriveKey(state.Snapshot{StorageKey: memKey}) == "" {
		return SandboxForked{}, errors.New("fcvm: a sandbox fork capture must be a v2 key of the account's session namespace")
	}
	spec := SnapshotSpec{StorageKey: memKey, VMStateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: memKey})}
	if m.storage != nil {
		spec.Storage = storage.NodeFirst(m.storage)
	}
	var volume *PendingVolumeBackup
	var named []*PendingVolumeBackup
	cloned := false
	if clones {
		spec.whilePaused = func() (err error) {
			volume, named, err = f.cloneVolumes()
			cloned = err == nil
			return err
		}
	}
	info, err := m.WarmSnapshot(ctx, f.Instance, spec)
	if err != nil {
		discardClones(volume, named)
		return SandboxForked{}, fmt.Errorf("fcvm: fork sandbox %s: %w", f.Instance, err)
	}
	if clones && !cloned {
		return SandboxForked{}, fmt.Errorf("fcvm: fork sandbox %s: the volume was not cloned with the capture", f.Instance)
	}
	snap := &Snapshot{StorageKey: memKey, VMStateStorageKey: spec.VMStateStorageKey, FCVersion: m.fcVersion,
		MemBytes: info.MemBytes, Networkless: networkless}
	backing := state.SnapshotBackingKey(state.Snapshot{StorageKey: memKey})
	return SandboxForked{SandboxPaused: SandboxPaused{Snapshot: snap, Info: info, HasBacking: m.holdsObject(ctx, backing)},
		Volume: volume, Named: named}, nil
}
