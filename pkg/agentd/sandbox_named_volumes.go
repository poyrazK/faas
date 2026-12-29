package agentd

// adr: 20261209094558 §2.4 — a session's named volumes ride its start to
// vmmd, which prepares a writer's and materialises a reader's version.
// agentd records each version a writer's vmmd stores; the final one, taken
// as the session ended, releases the writer lease. A writer that ended
// without one gives the lease up in the sweep, which also deletes the
// manifests of versions no longer kept.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// sessionNamedVolumes reads the named volumes a session attached, for its
// start. pinnedSince: a written one's pauses stored no version since then,
// so only the pause's node holds the copy the capture expects. accepted:
// the owner accepted, for every such volume, resuming from its newest
// stored version (ADR-20261209094558 amendment 1).
func (s *Sandboxes) sessionNamedVolumes(ctx context.Context, sessionID string) (out []*scheddpb.SandboxRunNamedVolume, pinnedSince time.Time, accepted bool, err error) {
	atts, err := s.store.SandboxVolumeAttachments(ctx, sessionID)
	if err != nil || len(atts) == 0 {
		return nil, time.Time{}, false, err
	}
	out = make([]*scheddpb.SandboxRunNamedVolume, 0, len(atts))
	accepted = true
	for _, a := range atts {
		if at := a.PauseVersionMissingAt; a.Mode == "rw" && !at.IsZero() {
			if pinnedSince.IsZero() || at.Before(pinnedSince) {
				pinnedSince = at
			}
			accepted = accepted && a.Accepted()
		}
		out = append(out, &scheddpb.SandboxRunNamedVolume{VolumeId: a.VolumeID, Mode: a.Mode, VersionId: a.VersionID,
			MountPath: a.MountPath, SizeGb: int32(a.SizeGB), LatestVersionId: a.LatestVersionID}) //nolint:gosec // G115: bounded volume size.
	}
	return out, pinnedSince, accepted && !pinnedSince.IsZero(), nil
}

// sandboxVolumeVersionRetry is how long agentd waits for the versions it
// asked for before asking again: a vmmd from before RunSandboxVolumeVersion
// ignores the frame.
const sandboxVolumeVersionRetry = 2 * time.Minute

// volumeVersionDue reports whether apid asked for a version of a named
// volume the running session writes and agentd has not asked vmmd for it
// yet, or asked too long ago.
func (s *Sandboxes) volumeVersionDue(ss *session, now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.lease.VolumeVersionRequested && ss.ready && ss.end == nil && !ss.pausing && !ss.paused &&
		(!ss.versionPending || now.Sub(ss.versionAsked) > sandboxVolumeVersionRetry)
}

// askVolumeVersion asks vmmd for a version of every named volume the
// session writes.
func (s *Sandboxes) askVolumeVersion(ss *session, now time.Time, send func(*scheddpb.SandboxRunRequest) error) {
	ss.mu.Lock()
	ss.versionAsked, ss.versionPending, ss.versionRequestedBy = now, true, ss.lease.RenewedAt
	ss.mu.Unlock()
	s.log.Info("agentd: asking for named volume versions", "sandbox_id", ss.claim.ID)
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_VolumeVersion{VolumeVersion: &scheddpb.SandboxRunVolumeVersion{}}}); err != nil {
		ss.mu.Lock()
		ss.versionPending = false
		ss.mu.Unlock()
	}
}

// recordNamedVolumeVersion records a version a writer's vmmd stored. A
// requested one answers every request apid took before agentd asked.
func (s *Sandboxes) recordNamedVolumeVersion(ctx context.Context, ss *session, node string, b *scheddpb.SandboxRunVolumeBackup) {
	rec := agentstore.SandboxNamedVolumeVersionRecord{VolumeID: b.GetNamedVolumeId(), VersionID: b.GetBackupId(), NodeID: node,
		SizeBytes: b.GetSizeBytes(), DataChunks: int(b.GetDataChunks()), UploadedBytes: b.GetUploadedBytes(), Final: b.GetFinal(),
		Pause: b.GetPause()}
	if b.GetRequested() {
		ss.mu.Lock()
		rec.Requested, rec.RequestedBefore = true, ss.versionRequestedBy
		ss.versionPending = false
		// The renewal that asked is stale until the next one.
		ss.lease.VolumeVersionRequested = false
		ss.mu.Unlock()
	}
	recorded, previous, err := s.store.RecordSandboxNamedVolumeVersion(ctx, ss.claim.ID, ss.claim.LeaseToken, rec)
	if err != nil {
		s.log.Warn("agentd: record sandbox named volume version", "sandbox_id", ss.claim.ID, "volume_id", b.GetNamedVolumeId(), "err", err)
		return
	}
	if !recorded {
		// The session no longer holds the lease: the version stays an
		// orphan manifest, which no row names and nothing reads.
		s.log.Warn("agentd: named volume version without the writer lease", "sandbox_id", ss.claim.ID, "volume_id", b.GetNamedVolumeId())
		return
	}
	s.metrics.volumeBackedUp(time.Duration(b.GetBackupMs())*time.Millisecond, b.GetUploadedBytes())
	if b.GetPause() {
		ss.mu.Lock()
		ss.pauseVersions = append(ss.pauseVersions, b.GetNamedVolumeId())
		ss.mu.Unlock()
	}
	if previous != "" {
		// The writer moved: the copy it left on its old node is stale, and
		// vmmd there refuses the delete while a session writes it.
		go s.deleteNodeVolume(context.WithoutCancel(ctx), previous, ss.claim.AccountID, b.GetNamedVolumeId())
	}
	if b.GetFinal() {
		s.log.Info("agentd: named volume writer released", "sandbox_id", ss.claim.ID, "volume_id", b.GetNamedVolumeId(), "version_id", b.GetBackupId())
	}
}

// sweepNamedVolumes releases the leases of writers that ended without a
// final version, deletes the manifests of versions no longer kept, and
// deletes a deleted volume's writer copy from its node.
func (s *Sandboxes) sweepNamedVolumes(ctx context.Context) error {
	var errs []error
	if n, err := s.store.CountSandboxSessionsVolumeBehind(ctx); err != nil {
		errs = append(errs, err)
	} else {
		s.metrics.volumeBehind(n)
	}
	if n, err := s.store.ReleaseEndedSandboxNamedVolumeWriters(ctx); err != nil {
		errs = append(errs, err)
	} else if n > 0 {
		s.log.Warn("agentd: named volume writers released without a final version", "volumes", n)
	}
	old, err := s.store.SupersededSandboxNamedVolumeVersions(ctx, api.SandboxVolumeVersionKeepHours, sandboxVolumeSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, v := range old {
		// Marked first: a create that attached the version meanwhile keeps
		// it, and none attaches it once marked.
		marked, err := s.store.MarkSandboxNamedVolumeVersionDeleted(ctx, v.VersionID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !marked {
			continue
		}
		key := volbackup.ManifestKey(v.AccountID, v.VolumeID, v.VersionID)
		if err := s.scfg.Workspaces.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
			// The row says deleted: nothing reads the manifest again.
			s.log.Warn("agentd: delete named volume version manifest", "version_id", v.VersionID, "err", err)
		}
	}
	if err := s.fillForkVolumes(ctx); err != nil {
		errs = append(errs, err)
	}
	if err := s.sweepVolumeUploads(ctx); err != nil {
		errs = append(errs, err)
	}
	if failed, deleted, err := s.store.SweepSandboxForkVolumes(ctx); err != nil {
		errs = append(errs, err)
	} else if failed+deleted > 0 {
		s.log.Info("agentd: swept fork volumes", "forks_failed", failed, "volumes_deleted", deleted)
	}
	copies, err := s.store.DeletedSandboxNamedVolumeCopies(ctx, sandboxVolumeSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, c := range copies {
		dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err := s.schedd.DeleteSandboxVolume(dctx, &scheddpb.DeleteSandboxVolumeRequest{NodeId: c.NodeID, AccountId: c.AccountID,
			SandboxId: c.VolumeID})
		cancel()
		if err != nil && !nodeGone(err) {
			errs = append(errs, fmt.Errorf("delete named volume %s on %s: %w", c.VolumeID, c.NodeID, err))
			continue
		}
		if err := s.store.ClearSandboxNamedVolumeNode(ctx, c.VolumeID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// fillForkVolumes marks the versions fork captures took stored once the
// shared store holds them, and gives up on ones it never got; then it fills
// the volumes waiting to be copied from a stored version
// (ADR-20261227150000 §4).
func (s *Sandboxes) fillForkVolumes(ctx context.Context) error {
	uploads, err := s.store.UploadingSandboxNamedVolumeVersions(ctx, sandboxVolumeSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, u := range uploads {
		m, err := volbackup.ReadManifest(ctx, s.scfg.Workspaces, u.AccountID, u.VolumeID, u.VersionID)
		switch {
		case err == nil:
			err = s.store.StoreSandboxNamedVolumeVersion(ctx, u.VersionID, m.SizeBytes, m.DataChunks())
		case errors.Is(err, storage.ErrNotFound) && s.now().Sub(u.CreatedAt) > sandboxCaptureUploadWindow:
			s.log.Warn("agentd: fork volume version never uploaded", "volume_id", u.VolumeID, "version_id", u.VersionID)
			err = s.store.AbandonSandboxNamedVolumeVersion(ctx, u.VersionID)
		case errors.Is(err, storage.ErrNotFound):
			err = nil
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("check named volume version %s: %w", u.VersionID, err))
		}
	}
	return errors.Join(append(errs, s.copyNamedVolumes(ctx))...)
}

// copyVolumes fills new copies as they are asked for, not at the next sweep.
func (s *Sandboxes) copyVolumes(ctx context.Context) {
	if s.scfg.Workspaces == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.copies:
		}
		if err := s.copyNamedVolumes(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("agentd: copy named volumes", "err", err)
		}
	}
}

// copyNamedVolumes stores each pending from_version copy: the source
// version's manifest under the new volume, as its first version
// (ADR-20261209094558 §2.4). The chunks are the account's, shared. The
// version ID derives from the volume and its source, so a retry after a
// failed record overwrites the same manifest.
func (s *Sandboxes) copyNamedVolumes(ctx context.Context) error {
	jobs, err := s.store.PendingSandboxNamedVolumeCopies(ctx, sandboxVolumeSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, j := range jobs {
		versionID, err := s.storeVolumeCopy(ctx, j)
		if j.LatestVersionID != "" && errors.Is(err, volbackup.ErrUnreadable) {
			// Waiting for it would keep every session off the volume.
			s.log.Error("agentd: volume not rolled back: the version cannot be read", "volume_id", j.VolumeID, "version_id", j.SourceVersionID, "err", err)
			errs = append(errs, s.store.CancelSandboxNamedVolumeRollback(ctx, j))
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("copy named volume version %s to %s: %w", j.SourceVersionID, j.VolumeID, err))
			continue
		}
		ok, err := s.store.FinishSandboxNamedVolumeCopy(ctx, j, versionID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if ok {
			// It may be the last a fork waited for.
			s.claimWake()
			s.log.Info("agentd: named volume copied", "volume_id", j.VolumeID, "from_version", j.SourceVersionID, "version_id", versionID,
				"rolled_back_from", j.LatestVersionID)
		}
	}
	return errors.Join(errs...)
}

// storeVolumeCopy stores the manifest a copy asks for and returns its
// version ID. A rollback's names the version it replaces too, so rolling
// back to one version twice makes two, and is stamped later than it.
func (s *Sandboxes) storeVolumeCopy(ctx context.Context, j agentstore.SandboxNamedVolumeCopyJob) (string, error) {
	name := "sandbox-volume-copy/" + j.VolumeID + "/" + j.SourceVersionID
	if j.LatestVersionID == "" {
		id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(name)).String()
		_, err := volbackup.CopyManifest(ctx, s.scfg.Workspaces, j.AccountID, j.SourceVolumeID, j.SourceVersionID, j.VolumeID, id)
		return id, err
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(name+"/"+j.LatestVersionID)).String()
	_, err := volbackup.RollbackManifest(ctx, s.scfg.Workspaces, j.AccountID, j.VolumeID, j.SourceVersionID, j.LatestVersionID, id, j.LatestStoredAt, s.now())
	return id, err
}
