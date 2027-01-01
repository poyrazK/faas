package fcvm

// adr: 20261228093500 §4 — the named volumes a job's VM attaches. It reads
// versions as an app does. The one volume it may write is a private copy of
// the base version, named after the instance: after a successful exit the copy
// becomes a new version, and after any other end it is dropped. The copy
// outlives the VM, so the upload holds no memory, and a vmmd restart, so the
// scheduler can ask again.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	// DefaultJobVolumeRoot is where vmmd keeps the copies jobs write, on the
	// XFS of the read cache they are cloned from.
	DefaultJobVolumeRoot = "/srv/fc/job-volumes"
	// jobVolumeOrphanKeep is how long a copy waits for its publication once
	// its VM is gone. It exceeds api.JobVolumePublishMax.
	jobVolumeOrphanKeep = 2 * time.Hour
)

var (
	// ErrJobVolumeGone reports a copy this node no longer has: the job's
	// output cannot be published any more.
	ErrJobVolumeGone = errors.New("fcvm: the job's volume copy is gone")
	// ErrJobVolumeInUse reports a copy whose VM has not ended.
	ErrJobVolumeInUse = errors.New("fcvm: the job's VM still runs")
)

// JobVolume is a named volume a job attaches. A writer starts from VersionID,
// or empty without one, at SizeGB.
type JobVolume struct {
	VolumeID  string
	VersionID string
	MountPath string
	Write     bool
	SizeGB    int
}

// JobVolumePublish names the version a finished job's copy becomes.
type JobVolumePublish struct {
	Instance, AccountID string
	VolumeID, VersionID string
}

// jobVolumes is a node's copies that jobs write.
type jobVolumes struct {
	volumes *SandboxVolumes

	mu sync.Mutex
	// claims gives back each copy's part of the node's volume budget, by path.
	claims     map[string]func()
	publishing map[string]*jobVolumePublication
	orphans    map[string]time.Time
}

// jobVolumePublication is one copy's upload; b and err are set before done
// closes.
type jobVolumePublication struct {
	version string
	done    chan struct{}
	b       SandboxVolumeBackup
	err     error
}

// WithJobVolumes keeps the copies jobs write in v, whose volumes load whole.
// The copies the last vmmd left count against v's budget at once.
func (m *Manager) WithJobVolumes(v *SandboxVolumes) *Manager {
	j := &jobVolumes{volumes: v, claims: map[string]func(){}, publishing: map[string]*jobVolumePublication{}, orphans: map[string]time.Time{}}
	left, _ := filepath.Glob(filepath.Join(v.Root, "*", "*.ext4"))
	for _, path := range left {
		j.claims[path] = v.ClaimRunning([]string{path})
	}
	m.jobVolumes = j
	return m
}

// remove deletes the instance's copy and gives back its disk.
func (j *jobVolumes) remove(accountID, instance string) error {
	if err := j.volumes.Remove(accountID, instance); err != nil {
		return err
	}
	path, err := j.volumes.Path(accountID, instance)
	if err != nil {
		return err
	}
	j.mu.Lock()
	release := j.claims[path]
	delete(j.claims, path)
	j.mu.Unlock()
	if release != nil {
		release()
	}
	return nil
}

func (m *Manager) checkJobVolumes(req JobBootRequest) error {
	if m.volumeReads == nil || m.jobVolumes == nil {
		return errors.New("fcvm: this node keeps no volumes for jobs")
	}
	writers := 0
	for _, v := range req.Volumes {
		if uuid.Validate(v.VolumeID) != nil || (v.VersionID != "" || !v.Write) && uuid.Validate(v.VersionID) != nil {
			return errors.New("fcvm: a job's volume needs a volume and a version")
		}
		if v.Write {
			writers++
		}
	}
	if writers > 1 {
		return errors.New("fcvm: a job writes one volume at most")
	}
	return nil
}

// acquireJobVolumes makes the job's volumes files on this node. The caller
// calls releaseJobVolumes if the boot then fails.
func (m *Manager) acquireJobVolumes(ctx context.Context, req JobBootRequest) ([]SandboxNamedVolumeDrive, error) {
	if len(req.Volumes) == 0 {
		return nil, nil
	}
	if err := m.checkJobVolumes(req); err != nil {
		return nil, err
	}
	// The VM opens its copy alone, so the copy's base is read only until it
	// is made.
	baseReader := req.Instance + "-base"
	defer m.volumeReads.Release(baseReader)
	// Every version has its reader before the copy claims its disk, which may
	// remove the ones without.
	paths := make([]string, len(req.Volumes))
	for i, v := range req.Volumes {
		if v.VersionID == "" {
			continue
		}
		reader := req.Instance
		if v.Write {
			reader = baseReader
		}
		var err error
		if paths[i], err = m.volumeReads.Acquire(ctx, m.storage, req.AccountID, v.VolumeID, v.VersionID, reader); err != nil {
			return nil, fmt.Errorf("fcvm: volume %s: %w", v.VolumeID, err)
		}
	}
	drives := make([]SandboxNamedVolumeDrive, 0, len(req.Volumes))
	for i, v := range req.Volumes {
		if v.Write {
			var err error
			if paths[i], err = m.jobVolumes.place(ctx, m.storage, req, v, paths[i]); err != nil {
				return nil, fmt.Errorf("fcvm: volume %s: %w", v.VolumeID, err)
			}
		}
		drives = append(drives, SandboxNamedVolumeDrive{Path: paths[i], ReadOnly: !v.Write, MountPath: v.MountPath})
	}
	return drives, validNamedVolumeDrives(drives)
}

// releaseJobVolumes ends the reads of an instance that did not boot and drops
// its copy.
func (m *Manager) releaseJobVolumes(req JobBootRequest) {
	if len(req.Volumes) == 0 || m.jobVolumes == nil {
		return
	}
	m.volumeReads.Release(req.Instance)
	if err := m.jobVolumes.remove(req.AccountID, req.Instance); err != nil {
		m.log.Warn("job volume copy not removed", "instance", req.Instance, "err", err)
	}
}

// place makes the instance's copy of base, a whole version's file, or an
// empty volume without one. It claims the copy's disk at full size first;
// remove gives it back.
func (j *jobVolumes) place(ctx context.Context, store storage.StorageBackend, req JobBootRequest, v JobVolume, base string) (string, error) {
	if v.SizeGB < SandboxVolumeMinGB || v.SizeGB > SandboxVolumeMaxGB {
		return "", fmt.Errorf("fcvm: volume size %d GB out of range", v.SizeGB)
	}
	path, err := j.volumes.Path(req.AccountID, req.Instance)
	if err != nil {
		return "", err
	}
	if err := j.remove(req.AccountID, req.Instance); err != nil {
		return "", err
	}
	release, err := j.volumes.Claim([]SandboxVolumeClaim{{AccountID: req.AccountID, Key: req.Instance, SizeGB: v.SizeGB}})
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	j.claims[path] = release
	j.mu.Unlock()
	size := int64(v.SizeGB) << 30
	if base == "" {
		return path, j.volumes.create(ctx, path, size)
	}
	m, err := volbackup.ReadManifest(ctx, store, req.AccountID, v.VolumeID, v.VersionID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:forbidigo // a node-owned path.
		return "", fmt.Errorf("fcvm: job volume dir: %w", err)
	}
	if _, err := storage.CloneFile(path, base); err != nil {
		return "", fmt.Errorf("fcvm: copy volume version: %w", err)
	}
	// Only the manifest, which saves uploading chunks the store has. The
	// cached file is no base to compare with: its journal was replayed, so
	// it differs from the version the manifest describes.
	if err := j.volumes.keepLoadedBackup(path, m); err != nil {
		return "", fmt.Errorf("fcvm: record volume version: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("fcvm: job volume: %w", err)
	}
	return path, j.volumes.grow(ctx, path, info.Size(), size)
}

// PublishJobVolume stores the copy of a job whose VM ended as a version.
// Asking again joins the upload, or returns the stored version. An upload
// outlives its caller.
func (m *Manager) PublishJobVolume(ctx context.Context, p JobVolumePublish) (SandboxVolumeBackup, error) {
	j := m.jobVolumes
	if j == nil || m.storage == nil {
		return SandboxVolumeBackup{}, errors.New("fcvm: this node keeps no volumes for jobs")
	}
	for _, id := range []string{p.Instance, p.AccountID, p.VolumeID, p.VersionID} {
		if uuid.Validate(id) != nil {
			return SandboxVolumeBackup{}, errors.New("fcvm: a job's volume is published by UUIDs")
		}
	}
	if m.HasInstanceOwnership(p.Instance) {
		return SandboxVolumeBackup{}, ErrJobVolumeInUse
	}
	j.mu.Lock()
	run := j.publishing[p.Instance]
	if run == nil {
		run = &jobVolumePublication{version: p.VersionID, done: make(chan struct{})}
		j.publishing[p.Instance] = run
		uctx := context.WithoutCancel(ctx)
		go func() {
			run.b, run.err = j.publish(uctx, m.storage, p)
			j.mu.Lock()
			delete(j.publishing, p.Instance)
			j.mu.Unlock()
			close(run.done)
		}()
	}
	j.mu.Unlock()
	if run.version != p.VersionID {
		return SandboxVolumeBackup{}, errors.New("fcvm: the job's volume is being published as another version")
	}
	select {
	case <-run.done:
		return run.b, run.err
	case <-ctx.Done():
		return SandboxVolumeBackup{}, ctx.Err()
	}
}

func (j *jobVolumes) publish(ctx context.Context, store storage.StorageBackend, p JobVolumePublish) (SandboxVolumeBackup, error) {
	path, err := j.volumes.Path(p.AccountID, p.Instance)
	if err != nil {
		return SandboxVolumeBackup{}, err
	}
	m, err := volbackup.ReadManifest(ctx, store, p.AccountID, p.VolumeID, p.VersionID)
	if err == nil {
		// Stored by a call whose answer was lost.
		return SandboxVolumeBackup{Manifest: m}, j.remove(p.AccountID, p.Instance)
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return SandboxVolumeBackup{}, err
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return SandboxVolumeBackup{}, ErrJobVolumeGone
	}
	if err := j.volumes.replayJournal(ctx, "-p", "-E", "journal_only", path); err != nil {
		return SandboxVolumeBackup{}, err
	}
	b, err := j.volumes.PrepareBackup(p.AccountID, p.Instance, p.VersionID)
	if err != nil {
		return SandboxVolumeBackup{}, err
	}
	b.SandboxID = p.VolumeID
	if base, ok := localManifest(path); ok {
		b.TakenAt = volbackup.TakenAfter(b.TakenAt, base)
	}
	out, err := b.Upload(ctx, store)
	if err != nil {
		b.Discard()
		return SandboxVolumeBackup{}, err
	}
	return out, j.remove(p.AccountID, p.Instance)
}

// DropJobVolume deletes the copy of a job whose output is not published.
func (m *Manager) DropJobVolume(accountID, instance string) error {
	if m.jobVolumes == nil {
		return nil
	}
	if uuid.Validate(instance) != nil {
		return errors.New("fcvm: a job's volume is named by its instance")
	}
	if m.HasInstanceOwnership(instance) {
		return ErrJobVolumeInUse
	}
	return m.jobVolumes.remove(accountID, instance)
}

// SweepJobVolumes deletes copies nobody published or dropped, which a
// scheduler that went away leaves. Call it now and then, once the VMs the
// last vmmd left are adopted.
func (m *Manager) SweepJobVolumes(now time.Time) (removed int, err error) {
	j := m.jobVolumes
	if j == nil {
		return 0, nil
	}
	paths, err := filepath.Glob(filepath.Join(j.volumes.Root, "*", "*.ext4"))
	if err != nil {
		return 0, fmt.Errorf("fcvm: list job volumes: %w", err)
	}
	seen := map[string]time.Time{}
	var errs []error
	for _, path := range paths {
		instance := strings.TrimSuffix(filepath.Base(path), ".ext4")
		j.mu.Lock()
		since, known := j.orphans[path]
		busy := j.publishing[instance] != nil
		j.mu.Unlock()
		if busy || m.HasInstanceOwnership(instance) {
			continue
		}
		if !known {
			since = now
		}
		if now.Sub(since) < jobVolumeOrphanKeep {
			seen[path] = since
			continue
		}
		if err := j.remove(filepath.Base(filepath.Dir(path)), instance); err != nil {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	j.mu.Lock()
	j.orphans = seen
	j.mu.Unlock()
	return removed, errors.Join(errs...)
}
