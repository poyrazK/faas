//go:build linux

package main

import (
	"fmt"
	"log/slog"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// ext4ResizeFS is EXT4_IOC_RESIZE_FS, _IOW('f', 16, __u64): grow a mounted
// ext4 filesystem to a block count.
const ext4ResizeFS = 0x40086610

// growLayerMu serializes grow_workspace: vmmd sends it once per boot, but a
// retried call must not race the first one's mount.
var growLayerMu sync.Mutex

// growSandboxLayer grows drive1's ext4, the overlay upper every write of an
// ephemeral session lands on, to fill its drive, which vmmd extended to the
// plan's workspace. The overlay's own mount of drive1 is gone after
// pivot_root, so it mounts the device again on a private directory (the
// kernel hands back the same superblock), resizes through it and unmounts.
// A filesystem that already fills its drive is left as it is.
func growSandboxLayer(log *slog.Logger) (sandboxproto.GrowWorkspaceResult, error) {
	growLayerMu.Lock()
	defer growLayerMu.Unlock()
	dev := layerDevice()
	size, err := blockDeviceBytes(dev)
	if err != nil {
		return sandboxproto.GrowWorkspaceResult{}, err
	}
	dir, err := os.MkdirTemp("", "faas-layer-grow-")
	if err != nil {
		return sandboxproto.GrowWorkspaceResult{}, err
	}
	//nolint:forbidigo // guest-init's own private mount point
	defer func() { _ = os.Remove(dir) }()
	if err := unix.Mount(dev, dir, "ext4", unix.MS_NOATIME|unix.MS_NODEV|unix.MS_NOSUID|unix.MS_NOEXEC, ""); err != nil {
		return sandboxproto.GrowWorkspaceResult{}, fmt.Errorf("mount %s: %w", dev, err)
	}
	defer func() { _ = unix.Unmount(dir, 0) }()
	//nolint:forbidigo // guest-init's own private mount point
	root, err := os.Open(dir)
	if err != nil {
		return sandboxproto.GrowWorkspaceResult{}, err
	}
	defer func() { _ = root.Close() }()
	var before unix.Statfs_t
	if err := unix.Fstatfs(int(root.Fd()), &before); err != nil {
		return sandboxproto.GrowWorkspaceResult{}, err
	}
	res := sandboxproto.GrowWorkspaceResult{FromBytes: int64(before.Blocks) * before.Bsize}
	blocks := uint64(size) / uint64(before.Bsize)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, root.Fd(), ext4ResizeFS, uintptr(unsafe.Pointer(&blocks))); errno != 0 {
		return res, fmt.Errorf("resize %s to %d blocks: %w", dev, blocks, errno)
	}
	var after unix.Statfs_t
	if err := unix.Fstatfs(int(root.Fd()), &after); err != nil {
		return res, err
	}
	res.ToBytes = int64(after.Blocks) * after.Bsize
	if res.ToBytes != res.FromBytes {
		log.Info("sandbox: workspace grown", "device", dev, "from_bytes", res.FromBytes, "to_bytes", res.ToBytes)
	}
	return res, nil
}

// blockDeviceBytes is a block device's size as the kernel now sees it.
func blockDeviceBytes(dev string) (int64, error) {
	//nolint:forbidigo // a block device vmmd attached, not a customer path
	f, err := os.Open(dev)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	var size uint64
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.BLKGETSIZE64, uintptr(unsafe.Pointer(&size))); errno != 0 {
		return 0, fmt.Errorf("size of %s: %w", dev, errno)
	}
	return int64(size), nil
}
