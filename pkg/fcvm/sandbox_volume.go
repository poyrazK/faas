package fcvm

// adr: 20261122132055 §4 — a persistent session's /workspace is a volume:
// a sparse ext4 file on the node's /srv/fc, attached to the session's VM as
// its third virtio-blk drive and mounted by guest-init. It outlives the VM:
// a pause keeps it beside the capture, a resume attaches it again, and it
// grows (never shrinks) while the session is paused.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/guestdisk"
	"github.com/onebox-faas/faas/pkg/storage"
)

const (
	// DriveSandboxVolume is a persistent session's workspace volume. It
	// follows the base and the sandbox layer, so the guest sees it as drive 2.
	DriveSandboxVolume = "sandbox-volume"
	// sandboxVolumeImageName is the volume's name inside the jail.
	sandboxVolumeImageName = "sandbox-volume.ext4"
	// SandboxVolumeLabel is the ext4 label guest-init looks for before it
	// mounts drive 2 at /workspace.
	SandboxVolumeLabel = "gregale-ws"
	// SandboxVolumeMinGB and SandboxVolumeMaxGB bound a volume's size; the
	// plan's own caps are api.SandboxVolumeMaxGB and SandboxNamedVolumeMaxGB.
	SandboxVolumeMinGB = 1
	SandboxVolumeMaxGB = 1024
	// DefaultSandboxVolumeRoot is where vmmd keeps volumes: on /srv/fc, the
	// node's XFS with reflinks, beside the jails' images.
	DefaultSandboxVolumeRoot = "/srv/fc/sandbox-volumes"
	// sandboxVolumeOwnerUID is guest-init's sandboxUID, the session's user.
	sandboxVolumeOwnerUID = 1000
)

// ErrSandboxVolumeShrink refuses a smaller size: ext4 under a session's
// workspace is never shrunk.
var ErrSandboxVolumeShrink = errors.New("fcvm: a sandbox volume cannot shrink")

// SandboxVolumes keeps persistent sessions' volumes under one directory, one
// file per session: <root>/<account>/<sandbox>.ext4. The root is on the
// node's /srv/fc (XFS), so a backup's reflink snapshot shares its blocks.
type SandboxVolumes struct {
	Root string
	// run runs mkfs.ext4, dumpe2fs, e2fsck and resize2fs; tests replace it.
	run func(ctx context.Context, name string, args ...string) ([]byte, error)

	mu    sync.Mutex
	locks map[string]*sync.Mutex

	// loader restores volumes on demand (EnableLoads); nil restores them
	// whole.
	loader *volumeLoader

	// budget is the disk promised to live sessions' volumes (Claim), shared
	// with the node's other volume files (ShareBudget).
	budget *volumeBudget
	// changedRanges is storage.ChangedRanges and reflink storage.ReflinkFile,
	// for sharesBackup; tests replace them. checking is held while it does.
	changedRanges func(prev, cur string) ([]storage.Range, error)
	reflink       func(dst, src string) error
	checking      sync.Mutex
	// marking holds a read of a volume's taken mark and its write together.
	marking sync.Mutex

	// editor opens volumes to write files into (EnableFileWrites).
	editor func() (*guestdisk.Editor, error)
}

// NewSandboxVolumes keeps volumes under root.
func NewSandboxVolumes(root string) *SandboxVolumes {
	return &SandboxVolumes{Root: root, budget: &volumeBudget{}, changedRanges: storage.ChangedRanges, reflink: storage.ReflinkFile, run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}}
}

// Path is the session's volume file. Account and sandbox IDs are UUIDs; any
// other shape is refused so a key never leaves the root.
func (v *SandboxVolumes) Path(accountID, sandboxID string) (string, error) {
	if v == nil || v.Root == "" {
		return "", errors.New("fcvm: sandbox volumes are not configured")
	}
	if !safeVolumeSegment(accountID) || !safeVolumeSegment(sandboxID) {
		return "", fmt.Errorf("fcvm: sandbox volume for %q/%q: invalid id", accountID, sandboxID)
	}
	return filepath.Join(v.Root, accountID, sandboxID+".ext4"), nil
}

func safeVolumeSegment(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-'; !ok {
			return false
		}
	}
	return true
}

// Ensure returns the session's volume at sizeGB, creating it when the node
// has none and growing it when it is smaller. created reports a new, empty
// volume: the caller restores a backup into it when the session has one.
func (v *SandboxVolumes) Ensure(ctx context.Context, accountID, sandboxID string, sizeGB int) (path string, created bool, err error) {
	if sizeGB < SandboxVolumeMinGB || sizeGB > SandboxVolumeMaxGB {
		return "", false, fmt.Errorf("fcvm: sandbox volume size %d GB out of range", sizeGB)
	}
	path, err = v.Path(accountID, sandboxID)
	if err != nil {
		return "", false, err
	}
	size := int64(sizeGB) << 30
	info, statErr := os.Stat(path)
	switch {
	case statErr == nil && info.Mode().IsRegular():
		if err := v.grow(ctx, path, info.Size(), size); err != nil {
			return "", false, err
		}
		return path, false, nil
	case statErr == nil:
		return "", false, fmt.Errorf("fcvm: sandbox volume %s is not a regular file", path)
	case !errors.Is(statErr, os.ErrNotExist):
		return "", false, fmt.Errorf("fcvm: sandbox volume: %w", statErr)
	}
	if err := v.create(ctx, path, size); err != nil {
		return "", false, err
	}
	return path, true, nil
}

// create makes a sparse file and formats it, through a temporary name so a
// crash never leaves a half-made volume under the session's path.
func (v *SandboxVolumes) create(ctx context.Context, path string, size int64) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fcvm: sandbox volume dir: %w", err)
	}
	tmp := path + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("fcvm: create sandbox volume: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Truncate(size); err != nil {
		_ = f.Close()
		return fmt.Errorf("fcvm: size sandbox volume: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("fcvm: close sandbox volume: %w", err)
	}
	if out, err := v.run(ctx, "mkfs.ext4", sandboxVolumeMkfsArgs(tmp)...); err != nil {
		return fmt.Errorf("fcvm: mkfs sandbox volume: %w: %s", err, out)
	}
	if err = os.Rename(tmp, path); err != nil {
		return fmt.Errorf("fcvm: place sandbox volume: %w", err)
	}
	return nil
}

// sandboxVolumeMkfsArgs formats a volume whose root the session's user owns
// (guest-init's sandboxUID), so /workspace is writable without a chown.
func sandboxVolumeMkfsArgs(path string) []string {
	owner := strconv.Itoa(sandboxVolumeOwnerUID)
	return []string{"-q", "-F", "-m", "0", "-L", SandboxVolumeLabel,
		"-E", "lazy_itable_init=1,lazy_journal_init=1,root_owner=" + owner + ":" + owner, path}
}

// grow enlarges a volume that no VM has open to size, offline. A volume
// already as large is left alone; one whose file grew but whose filesystem
// did not (a crash between the two) is finished.
func (v *SandboxVolumes) grow(ctx context.Context, path string, current, size int64) error {
	if size < current {
		return ErrSandboxVolumeShrink
	}
	if size > current {
		if err := os.Truncate(path, size); err != nil {
			return fmt.Errorf("fcvm: extend sandbox volume: %w", err)
		}
	}
	super, err := v.run(ctx, "dumpe2fs", "-h", path)
	if err != nil {
		return fmt.Errorf("fcvm: read sandbox volume superblock: %w", err)
	}
	fs, err := ext4FilesystemBytes(super)
	if err != nil {
		return err
	}
	if fs >= size {
		return nil
	}
	// resize2fs grows an unmounted filesystem only after a full check;
	// e2fsck -p exits 1 when it corrected something, which is fine.
	if out, err := v.run(ctx, "e2fsck", "-p", "-f", path); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return fmt.Errorf("fcvm: check sandbox volume: %w: %s", err, out)
		}
	}
	if out, err := v.run(ctx, "resize2fs", path); err != nil {
		return fmt.Errorf("fcvm: grow sandbox volume: %w: %s", err, out)
	}
	return nil
}

// Remove deletes the session's volume from this node.
func (v *SandboxVolumes) Remove(accountID, sandboxID string) error {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return err
	}
	unlock := v.lockVolume(path)
	defer unlock()
	return v.removeVolumeFiles(path)
}

// removeVolumeFiles ends the volume's load and deletes the volume and what
// the node keeps beside it. The volume goes before the record that it lacks
// data, so a crash between the two leaves nothing that reads as whole.
func (v *SandboxVolumes) removeVolumeFiles(path string) error {
	v.loader.stop(path)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("fcvm: remove sandbox volume: %w", err)
	}
	v.dropBackupBase(path)
	v.dropLoadRecord(path)
	_ = os.Remove(path + volumeEvictedSuffix)
	return nil
}

func (v *SandboxVolumes) dropLoadRecord(path string) {
	_ = os.Remove(path + volumeLoadingManifestSuffix)
	_ = os.Remove(path + volumeLoadingTakenSuffix)
	_ = os.Remove(path + volumeLoadingSuffix)
	_ = os.Remove(path + volumeLoadedSuffix)
}

// RemovePrefixed deletes every account's volume file whose name starts with
// prefix, and reports how many it removed. vmmd uses it at start for files
// only a VM of the previous process could have used (ADR-20261209094558
// §2.4).
func (v *SandboxVolumes) RemovePrefixed(prefix string) (int, error) {
	if v == nil || v.Root == "" {
		return 0, nil
	}
	if !safeVolumeSegment(prefix) {
		return 0, fmt.Errorf("fcvm: sandbox volume prefix %q: invalid", prefix)
	}
	// The volume files and their backup clones (<file>.backup-…), which
	// outlive their volume if a crash came between the two removals.
	matches, err := filepath.Glob(filepath.Join(v.Root, "*", prefix+"*.ext4*"))
	if err != nil {
		return 0, fmt.Errorf("fcvm: list sandbox volumes: %w", err)
	}
	removed := 0
	var errs []error
	for _, path := range matches {
		if !safeVolumeSegment(filepath.Base(filepath.Dir(path))) {
			continue
		}
		volume := strings.HasSuffix(path, ".ext4")
		if volume {
			unlock := v.lockVolume(path)
			v.loader.stop(path)
			err = os.Remove(path)
			unlock()
		} else {
			err = os.Remove(path)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if volume {
			removed++
		}
	}
	return removed, errors.Join(errs...)
}

// ext4FilesystemBytes reads an ext4 filesystem's size from `dumpe2fs -h`.
func ext4FilesystemBytes(dumpe2fs []byte) (int64, error) {
	var blocks, blockSize int64
	for _, line := range strings.Split(string(dumpe2fs), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		switch strings.TrimSpace(key) {
		case "Block count":
			if err == nil {
				blocks = n
			}
		case "Block size":
			if err == nil {
				blockSize = n
			}
		}
	}
	if blocks <= 0 || blockSize <= 0 {
		return 0, errors.New("fcvm: sandbox volume superblock has no block count or size")
	}
	return blocks * blockSize, nil
}

// ReplayJournal replays the journal of a volume no VM has open, so a
// read-only mount that cannot replay it (ADR-20261209094558 §2.4) sees a
// consistent filesystem: a version is a clone of a running volume. e2fsck
// exits 1 when it replayed or corrected something, which is fine.
func (v *SandboxVolumes) ReplayJournal(ctx context.Context, accountID, sandboxID string) error {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return err
	}
	args := []string{"-p", "-f", path}
	if v.Loading(accountID, sandboxID) {
		// A full check reads the metadata of the whole volume, which would
		// be downloaded first. The journal alone makes it consistent.
		args = []string{"-p", "-E", "journal_only", path}
	}
	return v.replayJournal(ctx, args...)
}

func (v *SandboxVolumes) replayJournal(ctx context.Context, args ...string) error {
	if out, err := v.run(ctx, "e2fsck", args...); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return fmt.Errorf("fcvm: replay sandbox volume journal: %w: %s", err, out)
		}
	}
	return nil
}
