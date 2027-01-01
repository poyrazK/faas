package fcvm

// adr: 20261228093500 — the named volume versions an app's VM reads. A wake
// takes them from the node's cache before it holds a lease or a network,
// because a download can outlast the wake, and attaches them after the VM's
// other drives as a sandbox session's are. The end of the VM ends its reads.

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ReadVolume is a stored version of a named volume, mounted read-only.
type ReadVolume struct {
	VolumeID  string
	VersionID string
	MountPath string
}

// WithVolumeReads keeps the versions apps read in c. Call it before
// AdoptRestartSurvivors.
func (m *Manager) WithVolumeReads(c *VolumeReadCache) *Manager {
	m.volumeReads = c
	return m
}

// SupportsAppVolumes reports whether this node boots apps with volumes.
func (m *Manager) SupportsAppVolumes() bool { return m != nil && m.volumeReads != nil }

// checkReadVolumes refuses volumes on a VM that cannot carry them.
func (m *Manager) checkReadVolumes(req WakeRequest) error {
	switch {
	case m.volumeReads == nil:
		return errors.New("fcvm: this node keeps no volumes for apps")
	case req.AccountID == "":
		return errors.New("fcvm: an app with volumes needs an account")
	case req.ExecutionOnly || req.ExportDir != "" || len(req.sandboxNamedVolumes) > 0:
		return errors.New("fcvm: only an app's VM reads volumes")
	case req.admission != nil || req.functionMigrationDestination != nil:
		// Both rebuild the VM's drives from its image alone.
		return errors.New("fcvm: an admitted or migrated runtime has no volumes")
	}
	for _, v := range req.ReadVolumes {
		if uuid.Validate(v.VolumeID) != nil || uuid.Validate(v.VersionID) != nil {
			return errors.New("fcvm: an app's volume needs a volume and a version")
		}
	}
	return nil
}

// acquireReadVolumes makes req's versions files on this node and attaches
// them. The caller calls Release for the instance if the wake then fails.
func (m *Manager) acquireReadVolumes(ctx context.Context, req *WakeRequest) error {
	if len(req.ReadVolumes) == 0 {
		return nil
	}
	if err := m.checkReadVolumes(*req); err != nil {
		return err
	}
	drives := make([]SandboxNamedVolumeDrive, 0, len(req.ReadVolumes))
	for _, v := range req.ReadVolumes {
		path, err := m.volumeReads.Acquire(ctx, m.storage, req.AccountID, v.VolumeID, v.VersionID, req.Instance)
		if err != nil {
			return wakeNotStarted(fmt.Errorf("fcvm: volume %s: %w", v.VolumeID, err))
		}
		drives = append(drives, SandboxNamedVolumeDrive{Path: path, ReadOnly: true, MountPath: v.MountPath})
	}
	if err := validNamedVolumeDrives(drives); err != nil {
		return err
	}
	req.sandboxNamedVolumes = drives
	return nil
}

// PrepareReadVolumes makes an account's versions files on this node, with no
// VM reading them yet. A ctx that ends leaves the downloads running.
func (m *Manager) PrepareReadVolumes(ctx context.Context, accountID string, vols []ReadVolume) error {
	reader := "prepare-" + uuid.NewString()
	if err := m.checkReadVolumes(WakeRequest{AccountID: accountID, ReadVolumes: vols}); err != nil {
		return err
	}
	defer m.volumeReads.Release(reader)
	errs := make(chan error, len(vols))
	for _, v := range vols {
		go func() {
			_, err := m.volumeReads.Acquire(ctx, m.storage, accountID, v.VolumeID, v.VersionID, reader)
			errs <- err
		}()
	}
	var failed error
	for range vols {
		failed = errors.Join(failed, <-errs)
	}
	return failed
}
