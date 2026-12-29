//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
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
//
// want is the drive's size as vmmd staged it (0: take the device as it is).
// After a restore Firecracker's rescan only raises a config interrupt; the
// kernel applies the new capacity from a workqueue, so the device is polled
// until it reaches want.
func growSandboxLayer(ctx context.Context, log *slog.Logger, want int64) (res sandboxproto.GrowWorkspaceResult, err error) {
	growLayerMu.Lock()
	defer growLayerMu.Unlock()
	dev := layerDevice()
	size, err := awaitDeviceBytes(ctx, dev, want)
	if err != nil {
		return res, err
	}
	dir, err := os.MkdirTemp("", "faas-layer-grow-")
	if err != nil {
		return res, err
	}
	if err := unix.Mount(dev, dir, "ext4", unix.MS_NOATIME|unix.MS_NODEV|unix.MS_NOSUID|unix.MS_NOEXEC, ""); err != nil {
		//nolint:forbidigo // guest-init's own private mount point
		_ = os.Remove(dir)
		return res, fmt.Errorf("mount %s: %w", dev, err)
	}
	defer func() {
		if uerr := releaseGrowMount(dir); uerr != nil {
			log.Warn("sandbox: release workspace grow mount", "dir", dir, "err", uerr)
		}
	}()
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
	res.FromBytes = int64(before.Blocks) * before.Bsize
	blocks := uint64(size) / uint64(before.Bsize)
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, root.Fd(), ext4ResizeFS, uintptr(unsafe.Pointer(&blocks))); errno != 0 { //nolint:gosec // blocks is on this goroutine's stack and the ioctl is synchronous: no escape
		return res, fmt.Errorf("resize %s to %d blocks: %w", dev, blocks, errno)
	}
	var after unix.Statfs_t
	if err := unix.Fstatfs(int(root.Fd()), &after); err != nil {
		return res, err
	}
	res.ToBytes = int64(after.Blocks) * after.Bsize
	if res.ToBytes != res.FromBytes {
		// ext4 checks the group descriptors before it replays its journal,
		// so a copy of the drive whose new groups are only in the journal
		// does not mount. A pause capture whose memory cannot restore boots
		// such a copy: write them in place now.
		if err := unix.Syncfs(int(root.Fd())); err != nil {
			return res, fmt.Errorf("sync %s after its resize: %w", dev, err)
		}
		log.Info("sandbox: workspace grown", "device", dev, "from_bytes", res.FromBytes, "to_bytes", res.ToBytes)
	}
	return res, nil
}

// releaseGrowMount unmounts the private second mount of drive1 and removes
// its directory. A busy mount is detached instead, so a failed grow never
// leaves the raw layer mounted for the rest of the session.
func releaseGrowMount(dir string) error {
	err := unix.Unmount(dir, 0)
	if err != nil {
		if derr := unix.Unmount(dir, unix.MNT_DETACH); derr != nil {
			return fmt.Errorf("unmount %s: %w", dir, errors.Join(err, derr))
		}
	}
	//nolint:forbidigo // guest-init's own private mount point
	return os.Remove(dir)
}

// growDevicePoll is how often awaitDeviceBytes rereads the device's size.
const growDevicePoll = 20 * time.Millisecond

// awaitDeviceBytes returns dev's size once it is at least want, or the
// error that it is still smaller when ctx ends.
func awaitDeviceBytes(ctx context.Context, dev string, want int64) (int64, error) {
	for {
		size, err := blockDeviceBytes(dev)
		if err != nil || size >= want {
			return size, err
		}
		select {
		case <-ctx.Done():
			return size, fmt.Errorf("%s is still %d bytes, want %d: %w", dev, size, want, ctx.Err())
		case <-time.After(growDevicePoll):
		}
	}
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
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), unix.BLKGETSIZE64, uintptr(unsafe.Pointer(&size))); errno != 0 { //nolint:gosec // size is on this goroutine's stack and the ioctl is synchronous: no escape
		return 0, fmt.Errorf("size of %s: %w", dev, errno)
	}
	return int64(size), nil
}
