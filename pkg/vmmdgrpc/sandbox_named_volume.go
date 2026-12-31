package vmmdgrpc

// adr: 20261209094558 §2.4 — a session's named volumes. A writer's volume is
// a file in the sandbox volume store under the volume's ID: the node's copy
// when it is the newest version or newer, otherwise the newest version
// restored, otherwise a new, empty volume. It is backed up every
// SandboxVolumeBackupSec and once more as the session closes; each backup
// is a version, the last one final. A reader's version is materialised
// once per node under ro-<version> (an empty volume under
// ro-empty-<volume>), its journal replayed on the host, and attached
// read-only to every VM on the node reading it; the last one to end removes
// it, and vmmd removes every one a previous process left as it starts.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storage"
)

// namedVolumeReadPrefix starts every materialised read copy's name in the
// volume store, so a restart can tell them from writers' and workspace
// volumes, which are named by bare IDs.
const namedVolumeReadPrefix = "ro-"

// RemoveStaleNamedVolumeReads deletes the read copies a previous vmmd left.
// Call it before serving: no VM survives a vmmd restart (a persistent
// session's VM kept for a reattach is destroyed as vmmd stops, and a resume
// materialises its versions again), so none is in use, and a copy a
// leftover VM still holds open stays readable until it closes.
func (s *Server) RemoveStaleNamedVolumeReads() {
	if s.sandboxVolumes == nil {
		return
	}
	// Also the copies uploaded files were being written into.
	if _, err := s.sandboxVolumes.RemovePrefixed(fcvm.SandboxVolumeEditPrefix); err != nil {
		s.log.Warn("sandbox: remove stale volume copies", "err", err)
	}
	n, err := s.sandboxVolumes.RemovePrefixed(namedVolumeReadPrefix)
	if err != nil {
		s.log.Warn("sandbox: remove stale named volume copies", "removed", n, "err", err)
		return
	}
	if n > 0 {
		s.log.Info("sandbox: removed stale named volume copies", "removed", n)
	}
}

// namedVolumeWriter is a named volume a session writes.
type namedVolumeWriter struct {
	volumeID string
}

// materialised counts the VMs on this node reading each materialised
// version, keyed by account and store key. mu guards the maps only; each
// version has its own lock, which serialises its materialisation and
// removal, so one large restore never holds up another version's readers.
type materialised struct {
	mu    sync.Mutex
	refs  map[string]int
	locks map[string]*versionLock
}

// versionLock is one version's lock and how many callers hold or wait on it.
type versionLock struct {
	sync.Mutex
	users int
}

func (m *materialised) key(accountID, key string) string { return accountID + "/" + key }

// lock takes k's version lock; the func it returns unlocks it.
func (m *materialised) lock(k string) func() {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = map[string]*versionLock{}
	}
	l := m.locks[k]
	if l == nil {
		l = &versionLock{}
		m.locks[k] = l
	}
	l.users++
	m.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		m.mu.Lock()
		if l.users--; l.users == 0 {
			delete(m.locks, k)
		}
		m.mu.Unlock()
	}
}

// count reads k's reference count.
func (m *materialised) count(k string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refs[k]
}

// add changes k's reference count by d and returns the new count.
func (m *materialised) add(k string, d int) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.refs == nil {
		m.refs = map[string]int{}
	}
	m.refs[k] += d
	n := m.refs[k]
	if n <= 0 {
		delete(m.refs, k)
	}
	return n
}

// namedVolumesFromProto checks a start's named volumes.
func namedVolumesFromProto(start *vmmdpb.RunSandboxStart) ([]*vmmdpb.RunSandboxNamedVolume, *api.Problem) {
	vols := start.GetNamedVolumes()
	if len(vols) == 0 {
		return nil, nil
	}
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox session", detail)
	}
	switch {
	case len(vols) > fcvm.SandboxNamedVolumesMax:
		return nil, invalid(fmt.Sprintf("%d named volumes, at most %d", len(vols), fcvm.SandboxNamedVolumesMax))
	case start.GetReattach():
		return nil, invalid("a session with named volumes is never reattached")
	case start.GetTask() != nil:
		return nil, invalid("a sandbox task has no named volumes")
	}
	for _, v := range vols {
		switch {
		case uuid.Validate(v.GetVolumeId()) != nil:
			return nil, invalid("named volume_id must be a UUID")
		case v.GetMode() != "rw" && v.GetMode() != "ro":
			return nil, invalid("named volume mode must be rw or ro")
		case v.GetSizeGb() < fcvm.SandboxVolumeMinGB || v.GetSizeGb() > fcvm.SandboxVolumeMaxGB:
			return nil, invalid("named volume size_gb out of range")
		case v.GetVersionId() != "" && (v.GetMode() == "rw" || uuid.Validate(v.GetVersionId()) != nil):
			return nil, invalid("a named volume's version_id is a UUID, and only a reader's")
		case v.GetLatestVersionId() != "" && uuid.Validate(v.GetLatestVersionId()) != nil:
			return nil, invalid("named volume latest_version_id must be a UUID")
		case start.GetSessionCapture() && start.GetForkedFrom() != "" && (v.GetMode() == "ro" && v.GetVersionId() == "" || v.GetMode() == "rw" && v.GetLatestVersionId() == ""):
			// A fork or checkpoint restores its source's capture with the
			// same versions (ADR-20261209094558 §2.5), and a fork with its
			// own copy of what its source writes, never an empty volume
			// (ADR-20261227150000 §4).
			return nil, invalid("a fork's capture restore carries stored named volume versions only")
		case start.GetSessionCapture() && v.GetMode() == "ro" && v.GetVersionId() == "":
			// A resume mounts what the pause left mounted: a version, never
			// an empty volume made again.
			return nil, invalid("a capture restore reads named volume versions only")
		}
	}
	return vols, nil
}

// prepareNamedVolumes gives wake the session's named volumes and returns
// what the session must release when it ends. A volume it cannot prepare
// is Unavailable: the session waits and is tried again.
func (s *Server) prepareNamedVolumes(ctx context.Context, wake *fcvm.SandboxWakeRequest, vols []*vmmdpb.RunSandboxNamedVolume) (writers []namedVolumeWriter, release func(), err error) {
	var reads []string
	release = func() {
		for _, key := range reads {
			s.releaseMaterialised(wake.AccountID, key)
		}
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	if s.sandboxVolumes == nil {
		return nil, release, status.Error(codes.Unimplemented, "this vmmd keeps no sandbox volumes")
	}
	for _, v := range vols {
		drive := fcvm.SandboxNamedVolumeDrive{MountPath: v.GetMountPath(), ReadOnly: v.GetMode() == "ro"}
		if drive.ReadOnly {
			key, path, err := s.materialise(ctx, wake.AccountID, v)
			if err != nil {
				return nil, release, err
			}
			reads = append(reads, key)
			drive.Path = path
		} else {
			path, err := s.prepareVolumeFile(ctx, wake.AccountID, v.GetVolumeId(), int(v.GetSizeGb()), v.GetLatestVersionId(), v.GetVolumeId())
			if err != nil {
				return nil, release, err
			}
			drive.Path = path
			writers = append(writers, namedVolumeWriter{volumeID: v.GetVolumeId()})
		}
		wake.NamedVolumes = append(wake.NamedVolumes, drive)
	}
	return writers, release, nil
}

// materialise makes a reader's version a file on this node, once, and takes
// a reference on it.
func (s *Server) materialise(ctx context.Context, accountID string, v *vmmdpb.RunSandboxNamedVolume) (key, path string, err error) {
	key = namedVolumeReadKey(v)
	m := &s.namedVolumeReads
	k := m.key(accountID, key)
	defer m.lock(k)()
	unavailable := func(err error) error {
		s.log.Warn("sandbox: named volume version unavailable", "volume_id", v.GetVolumeId(), "version_id", v.GetVersionId(), "err", err)
		return status.Error(codes.Unavailable, "a named volume could not be prepared")
	}
	vols := s.sandboxVolumes
	if m.count(k) == 0 || !vols.Exists(accountID, key) {
		started := time.Now()
		switch {
		case v.GetVersionId() == "":
			_ = vols.Remove(accountID, key)
			_, _, err = vols.Ensure(ctx, accountID, key, int(v.GetSizeGb()))
		case s.sandboxStorage == nil:
			err = errors.New("no store")
		default:
			// Restored afresh: a copy a crash left is not trusted.
			_ = vols.Remove(accountID, key)
			if _, err = vols.RestoreBackupFrom(ctx, s.sandboxStorage, accountID, v.GetVolumeId(), key, v.GetVersionId()); err == nil {
				err = vols.ReplayJournal(ctx, accountID, key)
			}
		}
		s.ops.Observe("SandboxVolumeMaterialise", time.Since(started), err)
		if err != nil {
			_ = vols.Remove(accountID, key)
			return "", "", unavailable(err)
		}
	}
	path, err = vols.Path(accountID, key)
	if err != nil {
		return "", "", unavailable(err)
	}
	m.add(k, 1)
	return key, path, nil
}

// releaseMaterialised drops a reference; the last reader removes the file.
func (s *Server) releaseMaterialised(accountID, key string) {
	m := &s.namedVolumeReads
	k := m.key(accountID, key)
	defer m.lock(k)()
	if m.add(k, -1) > 0 {
		return
	}
	if err := s.sandboxVolumes.Remove(accountID, key); err != nil {
		s.log.Warn("sandbox: remove materialised named volume", "key", key, "err", err)
	}
}

// backupNamedVolumes backs up each volume the session writes and reports
// every stored one as a version; final marks the close's, requested one
// agentd asked for.
func (s *Server) backupNamedVolumes(ctx context.Context, act *sandboxActivity, final, requested bool) []*vmmdpb.RunSandboxEvent {
	return s.storeNamedVolumes(ctx, act, final, requested, s.sandboxVolumes.Backup)
}

// storeNamedVolumes is backupNamedVolumes with the backup to take.
func (s *Server) storeNamedVolumes(ctx context.Context, act *sandboxActivity, final, requested bool,
	backup func(ctx context.Context, store storage.StorageBackend, accountID, volumeID, id string) (fcvm.SandboxVolumeBackup, error)) []*vmmdpb.RunSandboxEvent {
	if len(act.namedWriters) == 0 || s.sandboxVolumes == nil || s.sandboxStorage == nil {
		return nil
	}
	var out []*vmmdpb.RunSandboxEvent
	for _, w := range act.namedWriters {
		started := time.Now()
		b, err := backup(ctx, s.sandboxStorage, act.accountID, w.volumeID, uuid.NewString())
		s.ops.Observe("SandboxVolumeVersion", time.Since(started), err)
		if err != nil {
			// A writer whose final version fails gives the lease up in
			// agentd's sweep; its next writer starts from the last version.
			s.log.Warn("sandbox: named volume version failed", "sandbox_id", act.sandboxID, "volume_id", w.volumeID, "final", final, "err", err)
			continue
		}
		if final {
			if act.namedFinal == nil {
				act.namedFinal = map[string]string{}
			}
			act.namedFinal[w.volumeID] = b.Manifest.ID
		}
		if b.Unchanged {
			continue
		}
		e := volumeBackupEvent(b, time.Since(started))
		e.NamedVolumeId, e.Final, e.Requested = w.volumeID, final, requested
		out = append(out, &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_VolumeBackup{VolumeBackup: e}})
	}
	return out
}

// markClosedVolumes records the final versions of a closed session whose VM is
// gone, so its volumes' copies may make room (ADR-20261231023000).
func (s *Server) markClosedVolumes(act *sandboxActivity) {
	if act.handedOff.Load() {
		return // Its VM runs on under the next vmmd.
	}
	for volumeID, version := range act.namedFinal {
		if err := s.sandboxVolumes.MarkClosed(act.accountID, volumeID, version); err != nil {
			s.log.Warn("sandbox: volume not marked closed; its idle copy may stay", "volume_id", volumeID, "err", err)
		}
	}
}

// backupNamedVolumesInBackground runs a backup unless one runs. A version
// asked for while one runs is taken once it ends, so it always starts after
// the request: the guest's filesystems are synced first, and the versions
// are marked requested.
func (s *Server) backupNamedVolumesInBackground(ctx context.Context, instance string, act *sandboxActivity) {
	if len(act.namedWriters) == 0 || !act.namedBackingUp.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for s.backupNamedVolumesOnce(ctx, instance, act) {
			act.namedBackingUp.Store(false)
			// A request that came as this backup ended found it running and
			// left it to this one: take it, unless another backup has.
			if !act.namedVersionWanted.Load() || !act.namedBackingUp.CompareAndSwap(false, true) {
				return
			}
		}
		act.namedBackingUp.Store(false)
	}()
}

// backupNamedVolumesOnce takes one background backup, synced first when a
// version was asked for, and sends its versions on. It reports false when
// the session ended meanwhile.
func (s *Server) backupNamedVolumesOnce(ctx context.Context, instance string, act *sandboxActivity) bool {
	requested := act.namedVersionWanted.Swap(false)
	if requested && !s.syncSandboxGuest(ctx, instance, act) {
		// The version may miss what the session wrote before the request, so
		// it does not answer it: agentd asks again.
		requested = false
	}
	// A version somebody asked for is stored whether or not it differs; a
	// periodic one only when it does.
	backup := s.sandboxVolumes.BackupChanged
	if requested {
		backup = s.sandboxVolumes.Backup
	}
	for _, ev := range s.storeNamedVolumes(ctx, act, false, requested, backup) {
		select {
		case act.outbox <- ev:
		case <-act.done:
			return false
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// sandboxEventSender is the stream a session's events go out on.
type sandboxEventSender interface {
	Send(*vmmdpb.RunSandboxEvent) error
}

// awaitNamedBackups waits out a background named volume backup before the
// final or pause versions, so two never read one volume at once. The
// stream's loop is waiting here, so the backup's events are sent on from
// the outbox meanwhile. No background backup starts after it: the session
// is ending or its VM is gone.
func (s *Server) awaitNamedBackups(ctx context.Context, act *sandboxActivity, stream sandboxEventSender) error {
	if len(act.namedWriters) == 0 {
		return nil
	}
	for !act.namedBackingUp.CompareAndSwap(false, true) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-act.outbox:
			if err := stream.Send(ev); err != nil {
				return err
			}
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

// sandboxGuestSyncer flushes a session guest's filesystems.
type sandboxGuestSyncer interface {
	SyncSandbox(ctx context.Context, instance string) error
}

// syncSandboxGuest flushes the guest's page cache to its drives, so a pause,
// a fork capture or a named volume version holds on the drives what the
// session wrote before it, and reports whether it did. A frozen guest is thawed and a quiet-paused one
// (ADR-1151) resumed first: neither can run sync.
func (s *Server) syncSandboxGuest(ctx context.Context, instance string, act *sandboxActivity) bool {
	syncer, ok := s.vmm.(sandboxGuestSyncer)
	if !ok {
		return false
	}
	// Marked first, so nothing pauses the guest again before the sync ends.
	s.beginActivity(instance)
	defer s.endActivity(instance)
	if err := s.thawSandbox(ctx, instance, act); err != nil {
		s.log.Warn("sandbox: thaw before a guest sync failed", "instance", instance, "err", err)
		return false
	}
	if err := s.prepareGuest(ctx, instance); err != nil {
		s.log.Warn("sandbox: resume before a guest sync failed", "instance", instance, "err", err)
		return false
	}
	if err := syncer.SyncSandbox(ctx, instance); err != nil {
		s.log.Warn("sandbox: guest sync before a capture failed", "instance", instance, "err", err)
		return false
	}
	return true
}

// writesNamedVolume reports whether a running session writes the volume.
func (s *Server) writesNamedVolume(volumeID string) bool {
	found := false
	s.sandboxRuns.Range(func(_, value any) bool {
		if act, ok := value.(*sandboxActivity); ok {
			for _, w := range act.namedWriters {
				if w.volumeID == volumeID {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// WithSandboxVolumeBackupEvery sets a named volume writer's backup interval
// (default api.SandboxVolumeBackupSec, at least a minute).
func (s *Server) WithSandboxVolumeBackupEvery(every time.Duration) *Server {
	s.namedBackupEvery = every
	return s
}

// namedVolumeBackupEvery is a writer's backup interval.
func (s *Server) namedVolumeBackupEvery() time.Duration {
	if s.namedBackupEvery <= 0 {
		return time.Duration(api.SandboxVolumeBackupSec) * time.Second
	}
	return max(s.namedBackupEvery, sandboxVolumeBackupMinEvery)
}
