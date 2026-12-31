package fcvm

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxLayerBytes is the drive1 size of a sandbox session on plan: its
// workspace (SandboxWorkspaceMaxMB). An ephemeral session writes everything,
// /workspace included, to drive1's overlay upper, so drive1 is its
// workspace's real cap. A session with a volume keeps its layer's own size:
// its workspace is the volume.
func sandboxLayerBytes(plan api.Plan, volume string) int64 {
	if volume != "" || !plan.Valid() {
		return 0
	}
	return int64(api.SandboxWorkspaceMaxMB[plan.PlanIndex()]) << 20
}

// ErrSandboxDiskLow refuses a sandbox session, agent run or code run whose drive1
// would be extended on a filesystem below the operator's free-disk floor
// (sandbox_node_min_free_disk_gb); vmmd answers it as a capacity refusal so
// schedd tries again.
var ErrSandboxDiskLow = errors.New("fcvm: the node's sandbox disk is below its free-space floor")

// sandboxDiskFloor holds sandbox_node_min_free_disk_gb in bytes. Its zero
// value is the default floor, so a vmmd that never read the setting still
// keeps it. Whatever live code runs may still write comes on top.
type sandboxDiskFloor struct {
	set   atomic.Bool
	value atomic.Int64
	// reserved is the disk promised to live code runs, which their sparse
	// drives do not take from the filesystem until they write (run_disk.go).
	reserved func() int64
	// volumes is what live sessions may still write to their volumes
	// (CountVolumeDisk).
	volumes func() int64
}

func (f *sandboxDiskFloor) bytes() int64 {
	floor := int64(api.SandboxNodeMinFreeDiskGBDefault) << 30
	if f.set.Load() {
		floor = f.value.Load()
	}
	if floor > 0 && f.reserved != nil {
		floor += f.reserved()
	}
	if floor > 0 && f.volumes != nil {
		floor += f.volumes()
	}
	return floor
}

// SandboxMinFreeDiskBytes is sandbox_node_min_free_disk_gb in bytes (0: no
// floor); the Docker Hub cache keeps to it too (ADR-20261207161113 §6).
func (v *JailerVMM) SandboxMinFreeDiskBytes() int64 { return v.sandboxMinFreeDisk.bytes() }

// SetSandboxMinFreeDiskGB applies sandbox_node_min_free_disk_gb; 0 turns the
// floor off.
func (v *JailerVMM) SetSandboxMinFreeDiskGB(gb int) error {
	if !api.ValidSandboxNodeMinFreeDiskGB(gb) {
		return fmt.Errorf("fcvm: sandbox free-disk floor %d GB is outside 0..%d", gb, api.SandboxNodeMinFreeDiskGBMax)
	}
	v.sandboxMinFreeDisk.value.Store(int64(gb) << 30)
	v.sandboxMinFreeDisk.set.Store(true)
	return nil
}

// growStagedDrive sparse-extends a writable drive staged in the jail at
// root/name to size before the VM starts, and reports whether it did; the
// guest grows its filesystem online. It runs while no guest code does. A
// copy staged into the jail's tmpfs keeps its size: its bytes would be host
// RAM. It refuses with ErrSandboxDiskLow while the drive's filesystem has
// less than minFree bytes free (0: no floor).
func growStagedDrive(root, name string, size, minFree int64) (bool, error) {
	if size <= 0 {
		return false, nil
	}
	grown, err := growDiskBackedFile(filepath.Join(root, name), size, minFree)
	if errors.Is(err, ErrSandboxDiskLow) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("vmm: grow %s to %d bytes: %w", name, size, err)
	}
	return grown, nil
}

// errRunDiskOutdated means an agent preset or a code run template holds a
// smaller disk than runs now get. The run cold boots.
var errRunDiskOutdated = errors.New("fcvm: the snapshot was captured with a smaller run disk")

// checkRestoredRunDisk checks an agent or code run's staged drive1 before its
// snapshot loads (ADR-20261027090010 amendment 3, ADR-171 amendment 15). A capture holds the drive
// at full size, so one that staging had to grow is outdated: the restored
// guest would not see the added space. A full-size drive never met
// growStagedDrive's free-disk floor, so it does here.
func checkRestoredRunDisk(root string, grown bool, minFree int64) error {
	if grown {
		return errRunDiskOutdated
	}
	err := checkDiskBackedFloor(filepath.Join(root, layerImageName), minFree)
	if err != nil && !errors.Is(err, ErrSandboxDiskLow) {
		return fmt.Errorf("free space under %s: %w", layerImageName, err)
	}
	return err
}

// sandboxLayerRescanner has Firecracker re-read a running VM's drive1 size,
// which raises the guest's virtio config interrupt so its block device
// takes the new capacity.
type sandboxLayerRescanner interface {
	RescanSandboxLayer(ctx context.Context, instance string) error
}

// RescanSandboxLayer patches drive1 with its own jail path: Firecracker
// reopens it, takes its new length and tells the guest.
func (v *JailerVMM) RescanSandboxLayer(ctx context.Context, instance string) error {
	return v.apiPatch(ctx, instance, "/drives/"+DriveLayer, map[string]any{"drive_id": DriveLayer, "path_on_host": layerImageName})
}

// sandboxGrowTimeout bounds the rescan and the guest's online resize.
const sandboxGrowTimeout = 10 * time.Second

// growSandboxWorkspace grows a session's drive1 filesystem to the drive vmmd
// extended at staging. A restored VM's guest still sees the drive's size at
// capture, so Firecracker rescans it first. A failure only logs: the
// session runs on with the space it has, as with a guest-init from before
// grow_workspace.
func (m *Manager) growSandboxWorkspace(ctx context.Context, dialer SandboxDialer, instance string, restored bool, layerBytes int64) {
	growCtx, cancel := context.WithTimeout(ctx, sandboxGrowTimeout)
	defer cancel()
	res, err := m.growSandboxWorkspaceOnce(growCtx, dialer, instance, restored, layerBytes)
	if err != nil {
		m.log.Warn("fcvm: sandbox workspace not grown", "instance", instance, "restored", restored, "err", err)
		return
	}
	m.log.Info("fcvm: sandbox workspace grown", "instance", instance, "restored", restored,
		"from_bytes", res.FromBytes, "to_bytes", res.ToBytes)
}

func (m *Manager) growSandboxWorkspaceOnce(ctx context.Context, dialer SandboxDialer, instance string, restored bool, layerBytes int64) (sandboxproto.GrowWorkspaceResult, error) {
	var res sandboxproto.GrowWorkspaceResult
	if restored {
		rescanner, ok := m.vmm.(sandboxLayerRescanner)
		if !ok {
			return res, errors.New("the vmm cannot rescan drives")
		}
		if err := rescanner.RescanSandboxLayer(ctx, instance); err != nil {
			return res, fmt.Errorf("rescan drive1: %w", err)
		}
	}
	conn, err := dialer.DialSandbox(ctx, instance)
	if err != nil {
		return res, err
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpGrowWorkspace, DeviceBytes: layerBytes},
		func(uint32, []byte) error { return nil }, &res)
	return res, err
}
