package fcvm

// adr: 20261122132055 §4 — a volume's backup is taken from a point-in-time
// clone of it, so the VM may keep running: the clone is crash-consistent
// (ext4's journal recovers it as after a power cut) and a paused session's
// is exact. The node keeps the clone the newest backup read; the next backup
// reads only the blocks that differ between that clone and its own
// (storage.ChangedRanges), so on the node's XFS a backup costs the blocks
// written since the last one. Where the filesystem cannot share blocks the
// clone is a sparse copy and every chunk is read; the chunks the store
// already holds are still not uploaded again.
//
// A backup is prepared (cloned) and uploaded in two steps, so a pause clones
// the volume as its capture left it and uploads it in the background; a
// pending clone survives a vmmd restart and is uploaded then.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// The node's files beside a volume <v>: <v>.backup-pending-<id> is a clone a
// backup has yet to upload, <v>.backup-base-<id> the clone the newest backup
// read, and <v>.backup.json that backup's manifest. The manifest names its
// base, so the two always match: a crash between keeping a base and writing
// the manifest leaves the older pair in force.
const (
	volumeBackupPendingInfix   = ".backup-pending-"
	volumeBackupBaseInfix      = ".backup-base-"
	volumeBackupManifestSuffix = ".backup.json"
	// volumeBackupTakenSuffix names the newest backup this node cloned the
	// volume for, uploaded or not: until the volume changes, the node's
	// copy is that backup.
	volumeBackupTakenSuffix = ".backup-taken"
)

// SandboxVolumeBackup is one backup as the node reports it.
type SandboxVolumeBackup struct {
	Manifest volbackup.Manifest
	Stats    volbackup.Stats
	// Incremental reports a backup that read only the changed chunks.
	Incremental bool
	// Unchanged reports that nothing was stored: the volume is as its last
	// backup, whose manifest this is (BackupChanged).
	Unchanged bool
}

// PendingVolumeBackup is a prepared clone of a volume, not yet uploaded.
type PendingVolumeBackup struct {
	v                    *SandboxVolumes
	AccountID, SandboxID string
	ID                   string
	// TakenAt is when the clone was made: the backup's time.
	TakenAt time.Time
	volume  string
	clone   string
	// Aside keeps the clone from becoming the base of the volume's next
	// backup: a fork's version belongs to its forks and is deleted with
	// them, and the volume still needs a version of its own.
	Aside bool
	// takenBefore is the volume's taken mark before this backup's.
	takenBefore string
}

// lockVolume serializes uploads, restores and removals of one volume.
func (v *SandboxVolumes) lockVolume(path string) func() {
	v.mu.Lock()
	if v.locks == nil {
		v.locks = map[string]*sync.Mutex{}
	}
	l := v.locks[path]
	if l == nil {
		l = &sync.Mutex{}
		v.locks[path] = l
	}
	v.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// PrepareBackup clones the session's volume as it is now, for backup id.
func (v *SandboxVolumes) PrepareBackup(accountID, sandboxID, id string) (*PendingVolumeBackup, error) {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return nil, err
	}
	if !safeVolumeSegment(id) {
		return nil, fmt.Errorf("fcvm: sandbox volume backup id %q is invalid", id)
	}
	taken := time.Now().UTC()
	clone, err := v.cloneVolume(path, id)
	if err != nil {
		return nil, fmt.Errorf("fcvm: sandbox volume backup: %w", err)
	}
	// Best effort: without the mark a resume here restores the backup from
	// the store once it is uploaded, as before.
	before := v.markTaken(path, id)
	return &PendingVolumeBackup{v: v, AccountID: accountID, SandboxID: sandboxID, ID: id, TakenAt: taken, volume: path, clone: clone,
		takenBefore: before}, nil
}

// markTaken makes id the newest backup this node cloned the volume at path
// for, and returns the one before.
func (v *SandboxVolumes) markTaken(path, id string) (before string) {
	v.marking.Lock()
	defer v.marking.Unlock()
	before = takenMark(path)
	mark, stale := path+volumeBackupTakenSuffix, path+volumeLoadingTakenSuffix
	if volumeLoading(path) {
		mark, stale = stale, mark
	}
	if os.WriteFile(mark+".tmp", []byte(id), 0o600) == nil && os.Rename(mark+".tmp", mark) == nil {
		_ = os.Remove(stale)
	}
	return before
}

// takenMark is the newest backup this node cloned the volume at path for.
func takenMark(path string) string {
	suffixes := []string{volumeBackupTakenSuffix, volumeLoadingTakenSuffix}
	if volumeLoading(path) {
		slices.Reverse(suffixes)
	}
	for _, suffix := range suffixes {
		if raw, err := os.ReadFile(path + suffix); err == nil { //nolint:forbidigo // a node-owned file beside the volume.
			return string(raw)
		}
	}
	return ""
}

// unmark puts back the taken mark from before a backup that nobody will ask
// the volume for by its ID; a later backup's mark stays. With the mark left,
// the volume would read as holding what no stored backup does (backedUpWhole).
func (p *PendingVolumeBackup) unmark() {
	p.v.marking.Lock()
	defer p.v.marking.Unlock()
	if takenMark(p.volume) != p.ID {
		return
	}
	for _, suffix := range []string{volumeBackupTakenSuffix, volumeLoadingTakenSuffix} {
		mark := p.volume + suffix
		if raw, err := os.ReadFile(mark); err != nil || string(raw) != p.ID { //nolint:forbidigo // a node-owned file beside the volume.
			continue
		}
		if p.takenBefore == "" {
			_ = os.Remove(mark)
		} else if os.WriteFile(mark+".tmp", []byte(p.takenBefore), 0o600) == nil {
			_ = os.Rename(mark+".tmp", mark)
		}
	}
}

// cloneVolume clones the volume at path for backup id. A volume still
// loading is cloned with the list of chunks the clone lacks, written first:
// a clone without it would back those up as zeros.
func (v *SandboxVolumes) cloneVolume(path, id string) (clone string, err error) {
	tmp := path + ".backup-cloning-" + id
	missing, loading, err := v.loader.clone(tmp, path)
	if err == nil && !loading {
		clone = path + volumeBackupPendingInfix + id
		_, err = storage.CloneFile(clone, path)
		return clone, err
	}
	clone = path + volumeLoadingPendingInfix + id
	if err == nil {
		err = writePartial(path, id, missing)
	}
	if err == nil {
		err = os.Rename(tmp, clone)
	}
	if err != nil {
		_ = os.Remove(tmp)
		_ = os.Remove(path + volumeLoadingPartialInfix + id)
	}
	return clone, err
}

// Upload stores the backup. It may be retried after an error; Discard
// drops a backup that will never be uploaded.
func (p *PendingVolumeBackup) Upload(ctx context.Context, store storage.StorageBackend) (SandboxVolumeBackup, error) {
	if store == nil {
		return SandboxVolumeBackup{}, errors.New("fcvm: sandbox volume backup needs a store")
	}
	unlock := p.v.lockVolume(p.volume)
	defer unlock()
	prev, changed := p.v.lastBackup(p.volume, p.clone)
	missing, err := readPartial(p.volume, p.ID)
	if err != nil {
		return SandboxVolumeBackup{}, fmt.Errorf("fcvm: sandbox volume backup: %w", err)
	}
	m, st, err := volbackup.BackupPartial(ctx, store, p.AccountID, p.SandboxID, p.ID, p.clone, prev, changed, missing, p.TakenAt)
	if err != nil {
		return SandboxVolumeBackup{}, err
	}
	if p.Aside {
		p.Discard()
	} else if err := p.v.keepBackupBase(p.volume, p.clone, m); err != nil {
		return SandboxVolumeBackup{}, err
	}
	return SandboxVolumeBackup{Manifest: m, Stats: st, Incremental: prev != nil && changed != nil}, nil
}

// Discard removes the pending clone. The volume stays marked as backup ID,
// which a paused session may ask for.
func (p *PendingVolumeBackup) Discard() {
	if p.Aside {
		p.unmark()
	}
	_ = os.Remove(p.clone)
	_ = os.Remove(p.volume + volumeLoadingPartialInfix + p.ID)
}

// Backup prepares and uploads backup id of the session's volume.
func (v *SandboxVolumes) Backup(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id string) (SandboxVolumeBackup, error) {
	p, err := v.PrepareBackup(accountID, sandboxID, id)
	if err != nil {
		return SandboxVolumeBackup{}, err
	}
	b, err := p.Upload(ctx, store)
	if err != nil {
		p.Discard()
		p.unmark()
	}
	return b, err
}

// BackupChanged is Backup, unless nothing was written to the volume since its
// last backup: a volume backed up every minute would otherwise store a
// manifest a minute while idle. It still stores one every unchangedMax, in
// case the last was never recorded as the volume's newest.
func (v *SandboxVolumes) BackupChanged(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id string) (SandboxVolumeBackup, error) {
	p, err := v.PrepareBackup(accountID, sandboxID, id)
	if err != nil {
		return SandboxVolumeBackup{}, err
	}
	unlock := v.lockVolume(p.volume)
	prev, changed := v.lastBackup(p.volume, p.clone)
	unlock()
	if prev != nil && changed != nil && len(changed) == 0 && time.Since(manifestKeptAt(p.volume)) < unchangedMax {
		if info, err := os.Stat(p.clone); err == nil && info.Size() == prev.SizeBytes {
			p.Discard()
			p.unmark()
			return SandboxVolumeBackup{Manifest: *prev, Incremental: true, Unchanged: true}, nil
		}
	}
	b, err := p.Upload(ctx, store)
	if err != nil {
		p.Discard()
		p.unmark()
	}
	return b, err
}

// PendingBackups lists the clones a restart left unuploaded.
func (v *SandboxVolumes) PendingBackups() []*PendingVolumeBackup {
	if v == nil || v.Root == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"+volumeBackupPendingInfix+"*"))
	partial, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"+volumeLoadingPendingInfix+"*"))
	var out []*PendingVolumeBackup
	for _, clone := range append(matches, partial...) {
		volume, id, ok := strings.Cut(clone, volumeBackupPendingInfix)
		if !ok {
			volume, id, ok = strings.Cut(clone, volumeLoadingPendingInfix)
		}
		if !ok || !safeVolumeSegment(id) || strings.HasPrefix(filepath.Base(volume), SandboxVolumeEditPrefix) {
			continue // the last: a crashed file write's, which nothing records
		}
		info, err := os.Stat(clone)
		if err != nil {
			continue
		}
		out = append(out, &PendingVolumeBackup{v: v, AccountID: filepath.Base(filepath.Dir(volume)),
			SandboxID: strings.TrimSuffix(filepath.Base(volume), ".ext4"), ID: id, TakenAt: info.ModTime().UTC(),
			volume: volume, clone: clone})
	}
	return out
}

// localManifest is the node's newest backup of the volume at path. A crash
// or a load that ended meanwhile may leave both files.
func localManifest(path string) (volbackup.Manifest, bool) {
	m, ok := readLocalManifest(path + volumeBackupManifestSuffix)
	if l, loading := readLocalManifest(path + volumeLoadingManifestSuffix); loading && (!ok || l.CreatedAt.After(m.CreatedAt)) {
		return l, true
	}
	return m, ok
}

// unchangedMax is the longest BackupChanged goes without storing a backup.
var unchangedMax = time.Duration(api.SandboxVolumeBackupSec) * time.Second

// manifestKeptAt is when the node kept its newest backup's manifest.
func manifestKeptAt(path string) (at time.Time) {
	for _, suffix := range []string{volumeBackupManifestSuffix, volumeLoadingManifestSuffix} {
		if info, err := os.Stat(path + suffix); err == nil && info.ModTime().After(at) {
			at = info.ModTime()
		}
	}
	return at
}

func readLocalManifest(file string) (volbackup.Manifest, bool) {
	raw, err := os.ReadFile(file) //nolint:forbidigo // a node-owned file beside the volume.
	if err != nil {
		return volbackup.Manifest{}, false
	}
	var m volbackup.Manifest
	if json.Unmarshal(raw, &m) != nil || m.ID == "" {
		return volbackup.Manifest{}, false
	}
	return m, true
}

// LastBackup is the newest backup this node took or restored of the
// session's volume.
func (v *SandboxVolumes) LastBackup(accountID, sandboxID string) (volbackup.Manifest, bool) {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return volbackup.Manifest{}, false
	}
	return localManifest(path)
}

// TookBackup reports whether backup id is the newest this node cloned the
// session's volume for: the node's copy is that backup, whether or not its
// upload finished (ADR-20261122132055 §4).
func (v *SandboxVolumes) TookBackup(accountID, sandboxID, id string) bool {
	path, err := v.Path(accountID, sandboxID)
	if err != nil || id == "" {
		return false
	}
	for _, suffix := range []string{volumeBackupTakenSuffix, volumeLoadingTakenSuffix} {
		raw, err := os.ReadFile(path + suffix) //nolint:forbidigo // a node-owned file beside the volume.
		if err == nil && string(raw) == id {
			return true
		}
	}
	return false
}

// Exists reports whether this node holds the session's volume.
func (v *SandboxVolumes) Exists(accountID, sandboxID string) bool {
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// lastBackup is the node's newest backup of the volume and the ranges of
// clone that changed since. Without one it is nil and the clone's data
// ranges, so a first backup skips the sparse volume's holes; nil ranges
// read it all.
func (v *SandboxVolumes) lastBackup(path, clone string) (*volbackup.Manifest, []storage.Range) {
	m, ok := localManifest(path)
	if !ok {
		data, err := storage.DataRanges(clone)
		if err != nil {
			return nil, nil
		}
		if data == nil {
			data = []storage.Range{}
		}
		return nil, data
	}
	base := path + volumeBackupBaseInfix + m.ID
	if _, err := os.Stat(base); err != nil {
		base = path + volumeLoadingBaseInfix + m.ID
	}
	changed, err := storage.ChangedRanges(base, clone)
	if err != nil {
		// No clone to compare with, or a filesystem without extent maps:
		// the manifest still names the chunks the store holds.
		return &m, nil
	}
	if changed == nil {
		changed = []storage.Range{}
	}
	return &m, changed
}

// keepBackupBase makes clone the base the next backup compares with and m
// its manifest, unless the node already keeps a newer backup (a pause's
// upload finishing after a later one), in which case the clone goes.
func (v *SandboxVolumes) keepBackupBase(path, clone string, m volbackup.Manifest) error {
	old, hadOld := localManifest(path)
	if hadOld && old.CreatedAt.After(m.CreatedAt) {
		_ = os.Remove(clone)
		_ = os.Remove(path + volumeLoadingPartialInfix + m.ID)
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	base := path + volumeBackupBaseInfix + m.ID
	if strings.HasPrefix(clone, path+volumeLoadingPendingInfix) {
		base = path + volumeLoadingBaseInfix + m.ID
	}
	if err := os.Rename(clone, base); err != nil {
		return fmt.Errorf("fcvm: keep sandbox volume backup: %w", err)
	}
	manifest, stale := path+volumeBackupManifestSuffix, path+volumeLoadingManifestSuffix
	if volumeLoading(path) {
		manifest, stale = stale, manifest
	}
	tmp := manifest + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("fcvm: keep sandbox volume backup: %w", err)
	}
	if err := os.Rename(tmp, manifest); err != nil {
		return fmt.Errorf("fcvm: keep sandbox volume backup: %w", err)
	}
	_ = os.Remove(stale)
	if hadOld && old.ID != m.ID {
		_ = os.Remove(path + volumeBackupBaseInfix + old.ID)
		_ = os.Remove(path + volumeLoadingBaseInfix + old.ID)
		_ = os.Remove(path + volumeLoadingPartialInfix + old.ID)
	}
	return nil
}

// keepLoadedBackup records m as the volume's newest backup, for a volume
// that starts as m and loads on demand: there is no whole clone to keep as
// its base, so the next backup reads each chunk the volume holds by then.
func (v *SandboxVolumes) keepLoadedBackup(path string, m volbackup.Manifest) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFileSync(path+volumeLoadingManifestSuffix, raw)
}

// RestoreBackup replaces the session's volume on this node with backup id,
// for a session whose node copy is gone or older (ADR-20261122132055 §4).
// The next backup compares with the restored volume.
func (v *SandboxVolumes) RestoreBackup(ctx context.Context, store storage.StorageBackend, accountID, sandboxID, id string) (string, error) {
	return v.RestoreBackupFrom(ctx, store, accountID, sandboxID, sandboxID, id)
}

// RestoreBackupFrom makes sandboxID's volume on this node backup id of
// sourceID's volume: a fork's volume starts as its source's at the fork
// (ADR-20261122132055 §3). The chunks are the account's, shared by both.
func (v *SandboxVolumes) RestoreBackupFrom(ctx context.Context, store storage.StorageBackend, accountID, sourceID, sandboxID, id string) (string, error) {
	if store == nil {
		return "", errors.New("fcvm: sandbox volume restore needs a store")
	}
	path, err := v.Path(accountID, sandboxID)
	if err != nil {
		return "", err
	}
	if sourceID != sandboxID {
		if ok, err := v.cloneLocalBackup(accountID, sourceID, path, id); err != nil || ok {
			return path, err
		}
	}
	m, err := volbackup.ReadManifest(ctx, store, accountID, sourceID, id)
	if err != nil {
		return "", err
	}
	unlock := v.lockVolume(path)
	defer unlock()
	v.loader.stop(path)
	v.dropBackupBase(path)
	if v.loader != nil {
		// The old volume goes first: a crash below must not leave it beside
		// the records of the new one.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("fcvm: replace sandbox volume: %w", err)
		}
		v.dropLoadRecord(path)
		if err := v.placeLazily(accountID, path, "", m); err == nil {
			return path, nil
		}
		// Not gated: restored whole below, as without on-demand loading.
	}
	v.dropLoadRecord(path)
	if err := volbackup.Restore(ctx, store, accountID, m, path); err != nil {
		return "", err
	}
	clone := path + volumeBackupPendingInfix + id
	if _, err := storage.CloneFile(clone, path); err == nil {
		if err := v.keepBackupBase(path, clone, m); err != nil {
			_ = os.Remove(clone)
		}
	}
	return path, nil
}

// placeLazily makes path backup m, loading on demand.
func (v *SandboxVolumes) placeLazily(accountID, path, base string, m volbackup.Manifest) error {
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = v.keepLoadedBackup(path, m)
	}
	if err == nil {
		err = v.loader.loadLazily(accountID, path, base, m.SizeBytes, missingChunks(m))
	}
	if err != nil {
		v.dropBackupBase(path)
		v.loader.logger().Warn("sandbox: volume not loaded on demand; restoring it whole", "volume", path, "err", err)
	}
	return err
}

// cloneLocalBackup makes path a clone of backup id of sourceID's volume when
// this node still holds that backup's clone: pending while it uploads, the
// base once it has (same-node forks, ADR-20261122132055 §3). The fork then
// starts without the shared store; its first backup reads all its data.
// It reports false when the node holds neither.
func (v *SandboxVolumes) cloneLocalBackup(accountID, sourceID, path, id string) (bool, error) {
	src, err := v.Path(accountID, sourceID)
	if err != nil || !safeVolumeSegment(id) {
		return false, nil //nolint:nilerr // no local copy to use: restore from the store
	}
	unlock := v.lockVolume(path)
	defer unlock()
	// The upload renames pending to base; try both, in that order.
	for _, candidate := range []string{src + volumeBackupPendingInfix + id, src + volumeBackupBaseInfix + id,
		src + volumeLoadingPendingInfix + id, src + volumeLoadingBaseInfix + id} {
		if _, statErr := os.Stat(candidate); statErr != nil {
			continue
		}
		v.loader.stop(path)
		v.dropBackupBase(path)
		_ = os.Remove(path)
		v.dropLoadRecord(path)
		// A clone taken while its volume loaded lacks chunks: this volume
		// loads them too.
		missing, err := readPartial(src, id)
		if err != nil {
			return false, fmt.Errorf("fcvm: clone sandbox volume backup %s: %w", id, err)
		}
		if len(missing) > 0 {
			if v.loader == nil {
				continue // the store has it, once uploaded
			}
			info, err := os.Stat(candidate)
			if err != nil {
				continue
			}
			if err := v.loader.loadLazily(accountID, path, candidate, info.Size(), missing); err != nil {
				return false, fmt.Errorf("fcvm: clone sandbox volume backup %s: %w", id, err)
			}
			return true, nil
		}
		if _, err := storage.CloneFile(path, candidate); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // renamed or dropped between the stat and the clone
			}
			return false, fmt.Errorf("fcvm: clone sandbox volume backup %s: %w", id, err)
		}
		return true, nil
	}
	return false, nil
}

// dropBackupBase forgets the node's backups of the volume.
func (v *SandboxVolumes) dropBackupBase(path string) {
	for _, f := range volumeSideFiles(path) {
		_ = os.Remove(f)
	}
}

// volumeSideFiles are the node's backups of the volume at path: every file
// beside it but its load's record and log.
func volumeSideFiles(path string) []string {
	files, _ := filepath.Glob(path + ".backup*")
	named, _ := filepath.Glob(path + volumeLoadingSuffix + "-*")
	dotted, _ := filepath.Glob(path + volumeLoadingSuffix + ".*")
	return slices.Concat(files, named, dotted)
}
