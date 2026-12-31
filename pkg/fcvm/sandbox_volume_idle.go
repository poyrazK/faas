package fcvm

// adr: 20261231023000 — a volume's copy stays on its node after its session,
// so the next one there starts without a download. Idle copies may take what
// live sessions leave of the node's volume budget; past it, or when the disk
// has no room for another session, the longest unused go first. One goes only
// while the store holds a backup with everything in it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// volumeEvictedSuffix names the backup an evicted copy was. It may be newer
// than the one its owner has on record: a node that lost its connection as
// the session ended stored it all the same.
const volumeEvictedSuffix = ".evicted.json"

// volumeClosedSuffix names the backup a session closed the volume at. That
// backup is taken while the VM still runs, so the guest's filesystem may write
// a few blocks after it; the session's result is the backup, not those.
const volumeClosedSuffix = ".backup-closed"

// MarkClosed records that a session ended cleanly with backup id as the
// volume's final version. Call it once the session's VM is gone and before its
// claim is released. The volume's next user takes the mark away (Ensure).
func (v *SandboxVolumes) MarkClosed(accountID, id, backupID string) error {
	path, err := v.Path(accountID, id)
	if err != nil {
		return err
	}
	if err := writeFileSync(path+volumeClosedSuffix, []byte(backupID)); err != nil {
		return fmt.Errorf("fcvm: mark sandbox volume closed: %w", err)
	}
	return nil
}

// EvictedVolume is the backup that holds what an evicted copy held.
type EvictedVolume struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
}

// IdleVolumes is what a reclaim found and did.
type IdleVolumes struct {
	// Bytes is the disk idle copies take, after the reclaim.
	Bytes int64
	// Evicted copies went, and EvictedBytes with them. Kept ones should have
	// gone too, but hold something no stored backup is known to hold.
	Evicted      int
	EvictedBytes int64
	Kept         int
}

type idleVolume struct {
	accountID, id, path string
	bytes               int64
	used                time.Time
}

// ReclaimIdle removes the longest unused idle copies until they fit. Call it
// only once every VM that may have a volume open has claimed it.
func (v *SandboxVolumes) ReclaimIdle(ctx context.Context, store storage.StorageBackend) (IdleVolumes, error) {
	idle := v.idleVolumes()
	var out IdleVolumes
	for _, c := range idle {
		out.Bytes += c.bytes
	}
	excess, err := v.idleExcess(out.Bytes)
	if err != nil || excess <= 0 || store == nil {
		return out, err
	}
	var errs []error
	for _, c := range idle {
		if excess <= 0 || ctx.Err() != nil {
			break
		}
		gone, err := v.evict(ctx, store, c)
		if err != nil {
			errs = append(errs, err)
		}
		if !gone {
			out.Kept++
			continue
		}
		out.Evicted++
		out.EvictedBytes += c.bytes
		out.Bytes -= c.bytes
		excess -= c.bytes
	}
	return out, errors.Join(errs...)
}

// idleVolumes lists the copies no session has claimed, the longest unused
// first.
func (v *SandboxVolumes) idleVolumes() []idleVolume {
	if v == nil || v.Root == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"))
	var out []idleVolume
	for _, path := range files {
		id := strings.TrimSuffix(filepath.Base(path), ".ext4")
		// Readers' versions and copies files are written into have other
		// names, and go with their users.
		if uuid.Validate(id) != nil || v.budget.holds(path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, idleVolume{accountID: filepath.Base(filepath.Dir(path)), id: id, path: path, bytes: allocatedBytes(info), used: info.ModTime()})
	}
	slices.SortFunc(out, func(a, b idleVolume) int { return a.used.Compare(b.used) })
	return out
}

// idleExcess is how much of the idle copies' bytes has to go: what is past
// the budget the live sessions leave, or what the largest session would lack
// to start with the free-disk floor kept.
func (v *SandboxVolumes) idleExcess(idle int64) (int64, error) {
	room := int64(api.LargestSandboxVolumeSessionGB()) << 30
	var excess int64
	if limit := v.budget.limitBytes(); limit > 0 {
		left := max(limit-v.ClaimedBytes(), 0)
		excess, room = idle-left, min(room, left)
	}
	if v.budget.floor == nil {
		return excess, nil
	}
	floor := v.budget.floor()
	if floor <= 0 {
		return excess, nil
	}
	free, err := v.budget.free(v.Root)
	if err != nil {
		return excess, fmt.Errorf("fcvm: free space for idle sandbox volumes: %w", err)
	}
	return max(excess, floor+room-free), nil
}

// evict removes an idle copy if the store holds a backup with everything in
// it. gone is false when it does not, or a session took the copy meanwhile.
func (v *SandboxVolumes) evict(ctx context.Context, store storage.StorageBackend, c idleVolume) (gone bool, err error) {
	m, ok := v.backedUpWhole(c.path)
	if !ok {
		return false, nil
	}
	// The platform may have deleted the backup since: then this copy may be
	// the only one.
	stored, supported, err := storage.Exists(ctx, store, volbackup.ManifestKey(c.accountID, c.id, m.ID))
	if err != nil {
		return false, fmt.Errorf("fcvm: idle volume %s's backup: %w", c.id, err)
	}
	if !supported || !stored {
		return false, nil
	}
	// No session claims the copy from here until it is gone.
	v.budget.claiming.Lock()
	defer v.budget.claiming.Unlock()
	if v.budget.holds(c.path) {
		return false, nil
	}
	defer v.lockVolume(c.path)()
	if now, ok := v.backedUpWhole(c.path); !ok || now.ID != m.ID {
		return false, nil
	}
	// A VM's volumes are claimed, so nothing should have it open.
	if open, err := volumeOpenElsewhere(c.path); err != nil || open {
		return false, err
	}
	raw, err := json.Marshal(EvictedVolume{ID: m.ID, CreatedAt: m.CreatedAt})
	if err != nil {
		return false, err
	}
	if err := writeFileSync(c.path+volumeEvictedSuffix, raw); err != nil {
		return false, fmt.Errorf("fcvm: note idle volume %s's backup: %w", c.id, err)
	}
	if err := os.Remove(c.path); err != nil {
		return false, fmt.Errorf("fcvm: remove idle volume: %w", err)
	}
	v.dropBackupBase(c.path)
	v.dropLoadRecord(c.path)
	return true, nil
}

func volumeOpenElsewhere(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	id, err := volumeFileIDOfInfo(info)
	if err != nil {
		return false, err
	}
	return len(fileUsers("/proc", map[volumeFileID]bool{id: true})) > 0, nil
}

// backedUpWhole returns the uploaded backup that holds all the volume at path
// has to keep: a session closed it at that backup, or the node still has the
// backup's clone and the two share every block. A volume written to since, still loading or with a clone still to
// upload is not one.
func (v *SandboxVolumes) backedUpWhole(path string) (volbackup.Manifest, bool) {
	m, ok := readLocalManifest(path + volumeBackupManifestSuffix)
	if !ok || volumeLoading(path) {
		return m, false
	}
	for _, f := range volumeSideFiles(path) {
		rest := strings.TrimPrefix(f, path)
		if strings.HasPrefix(rest, volumeBackupPendingInfix) || strings.HasPrefix(rest, volumeLoadingSuffix) {
			return m, false
		}
	}
	// A pause the node cloned the volume for and could not upload is only
	// here, and its session asks for it by ID.
	if taken, err := os.ReadFile(path + volumeBackupTakenSuffix); err == nil && string(taken) != m.ID { //nolint:forbidigo // a node-owned file beside the volume.
		return m, false
	}
	if closed, err := os.ReadFile(path + volumeClosedSuffix); err == nil && string(closed) == m.ID { //nolint:forbidigo // as above.
		return m, true
	}
	return m, v.sharesBackup(path, m)
}

// volumeCheckSuffix names the clone sharesBackup compares.
const volumeCheckSuffix = ".backup-check"

// sharesBackup reports whether the volume at path shares every block with the
// clone backup m was read from. It compares a clone of the volume: XFS leaves
// blocks that are allocated but unwritten out of a clone, so the volume itself
// differs from any clone of it.
func (v *SandboxVolumes) sharesBackup(path string, m volbackup.Manifest) bool {
	if v.copies.Load() {
		return false
	}
	base := path + volumeBackupBaseInfix + m.ID
	a, errA := os.Stat(base)
	b, errB := os.Stat(path)
	if errA != nil || errB != nil || a.Size() != b.Size() || b.Size() != m.SizeBytes {
		return false
	}
	check := path + volumeCheckSuffix
	_ = os.Remove(check)
	defer func() { _ = os.Remove(check) }()
	cloned, err := v.clone(check, path)
	if err != nil {
		return false
	}
	if !cloned {
		// Copied: this filesystem shares no blocks, so do not copy again.
		v.copies.Store(true)
		return false
	}
	changed, err := v.changedRanges(base, check)
	return err == nil && len(changed) == 0
}

// Evicted is the backup this node's last copy of the volume was, when it was
// evicted.
func (v *SandboxVolumes) Evicted(accountID, id string) (EvictedVolume, bool) {
	var e EvictedVolume
	path, err := v.Path(accountID, id)
	if err != nil {
		return e, false
	}
	raw, err := os.ReadFile(path + volumeEvictedSuffix) //nolint:forbidigo // a node-owned file beside the volume.
	if err != nil || json.Unmarshal(raw, &e) != nil || !safeVolumeSegment(e.ID) {
		return EvictedVolume{}, false
	}
	return e, true
}
