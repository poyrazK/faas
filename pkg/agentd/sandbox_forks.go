package agentd

// adr: 20261122132055 §3 — forks. apid queues forks of a session; a paused
// source's forks restore its pause capture, and a running source is asked
// for a fork capture, which agentd takes here without ending it. A fork
// starts once the shared store holds its whole capture.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	// sandboxForkRetry is how long a refused fork waits before the next try.
	sandboxForkRetry = 5 * time.Second
	// sandboxForkTimeout bounds a fork vmmd never answers (one from before
	// forks); the request stays and is tried again.
	sandboxForkTimeout = 10 * time.Minute
)

// forkDue reports whether apid waits for a fork capture of the running
// session and none is being taken.
func (s *Sandboxes) forkDue(ss *session, now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.forking && now.Sub(ss.forkAsked) > sandboxForkTimeout {
		ss.forkTimedOut(now)
	}
	return ss.lease.ForkRequested && ss.ready && ss.end == nil && !ss.forking && !ss.pausing && !ss.paused &&
		!now.Before(ss.forkRetryAt)
}

// forkTimedOut gives up a capture vmmd has not answered; ss.mu is held. A
// late answer is recorded as abandoned, so the sweep deletes what it wrote.
func (ss *session) forkTimedOut(now time.Time) {
	ss.lateForkID = ss.forkID
	ss.forking, ss.forkCheckpoint, ss.forkID, ss.forkRetryAt = false, false, "", now.Add(sandboxForkRetry)
}

// fork asks vmmd for a fork capture of the running session.
func (s *Sandboxes) fork(ctx context.Context, ss *session, send func(*scheddpb.SandboxRunRequest) error) {
	captureID := uuid.NewString()
	ss.mu.Lock()
	ss.forking, ss.forkID, ss.forkAsked = true, captureID, s.now()
	ss.mu.Unlock()
	s.log.Info("agentd: forking sandbox", "sandbox_id", ss.claim.ID, "capture_id", captureID)
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Fork{Fork: &scheddpb.SandboxRunFork{CaptureId: captureID}}}); err != nil {
		s.forkRefused(ctx, ss, "send failed")
	}
}

// markForked records vmmd's fork capture: the forks waiting for one
// restore it once it is uploaded. The session runs on. A checkpoint
// capture goes to its saving checkpoints instead (ADR-20261209094558).
func (s *Sandboxes) markForked(ctx context.Context, ss *session, f *scheddpb.SandboxRunForked) error {
	ss.mu.Lock()
	captureID, node, asked, checkpoint, late := ss.forkID, ss.placedNode, ss.forkAsked, ss.forkCheckpoint, ss.lateForkID
	if captureID == "" {
		ss.lateForkID = ""
	}
	ss.mu.Unlock()
	if checkpoint && captureID != "" {
		return s.markCheckpointCaptured(ctx, ss, f)
	}
	if captureID == "" && late != "" {
		return s.abandonLateFork(ctx, ss, node, late, f)
	}
	if captureID == "" {
		return errors.New("vmmd forked a session agentd did not fork")
	}
	if id := f.GetVolumeBackupId(); id != "" {
		// The fork's volume backup uploads after the fork, like a pause's.
		if _, err := s.store.RecordSandboxVolumeBackup(ctx, ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxVolumeBackup{
			ID: id, NodeID: node, Reason: agentstore.SandboxVolumeBackupFork, Uploading: true}); err != nil {
			return err
		}
	}
	capture := agentstore.SandboxCapture{ID: captureID, NodeID: node, SessionID: ss.claim.ID, AccountID: ss.claim.AccountID,
		StorageKey: f.GetStorageKey(), VMStateStorageKey: f.GetVmstateStorageKey(), FCVersion: f.GetFcVersion(), MemBytes: f.GetMemBytes(),
		VMStateBytes: f.GetVmstateBytes(), HasBacking: f.GetHasBacking(), VolumeBackupID: f.GetVolumeBackupId(),
		NamedVersions: forkedVersions(ss.claim.AccountID, f)}
	forks, err := s.store.RecordSandboxFork(ctx, ss.claim.ID, ss.claim.LeaseToken, capture)
	if err != nil {
		return err
	}
	if forks > 0 {
		go s.watchForkUpload(ctx, capture)
	}
	s.metrics.sandboxForked(forks, s.now().Sub(asked))
	ss.mu.Lock()
	ss.forking, ss.forkID = false, ""
	// The renewal that asked is stale until the next one.
	ss.lease.ForkRequested = false
	ss.mu.Unlock()
	s.log.Info("agentd: sandbox forked", "sandbox_id", ss.claim.ID, "node", node, "capture_id", captureID, "forks", forks,
		"mem_bytes", f.GetMemBytes(), "fork_ms", f.GetForkMs())
	return nil
}

// forkedVersions are the versions a fork capture took of the named volumes
// its session writes (ADR-20261227150000 §4).
func forkedVersions(accountID string, f *scheddpb.SandboxRunForked) []agentstore.SandboxNamedVolumeVersionRef {
	var out []agentstore.SandboxNamedVolumeVersionRef
	for _, v := range f.GetNamedVersions() {
		out = append(out, agentstore.SandboxNamedVolumeVersionRef{AccountID: accountID, VolumeID: v.GetVolumeId(), VersionID: v.GetVersionId()})
	}
	return out
}

// abandonLateFork records a capture vmmd took after agentd stopped waiting
// for it, and its volume backup, as abandoned: the sweeps delete them. The
// request it answered is asked for again.
func (s *Sandboxes) abandonLateFork(ctx context.Context, ss *session, node, captureID string, f *scheddpb.SandboxRunForked) error {
	if id := f.GetVolumeBackupId(); id != "" {
		if _, err := s.store.RecordSandboxVolumeBackup(ctx, ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxVolumeBackup{
			ID: id, NodeID: node, Reason: agentstore.SandboxVolumeBackupFork, Uploading: true, Abandoned: true}); err != nil {
			return err
		}
	}
	if named := forkedVersions(ss.claim.AccountID, f); len(named) > 0 {
		if err := s.store.RecordSandboxForkVolumeVersions(ctx, ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxCapture{ID: captureID,
			NodeID: node, NamedVersions: named}); err != nil {
			return err
		}
	}
	if err := s.store.RecordAbandonedSandboxCapture(ctx, ss.claim.ID, agentstore.SandboxCapture{ID: captureID, NodeID: node,
		StorageKey: f.GetStorageKey(), VMStateStorageKey: f.GetVmstateStorageKey()}); err != nil {
		return err
	}
	s.log.Warn("agentd: late sandbox fork capture abandoned", "sandbox_id", ss.claim.ID, "capture_id", captureID)
	return nil
}

// forkRefused leaves the request for the next try after sandboxForkRetry;
// a checkpoint capture's final refusal fails its checkpoints.
func (s *Sandboxes) forkRefused(ctx context.Context, ss *session, reason string) {
	ss.mu.Lock()
	if !ss.forking {
		// The answer to a capture agentd stopped waiting for: nothing was
		// taken, and the request is asked for again.
		ss.lateForkID = ""
		ss.mu.Unlock()
		return
	}
	checkpoint, askedAt := ss.forkCheckpoint, ss.checkpointAskedAt
	ss.forking, ss.forkCheckpoint, ss.forkID, ss.forkRetryAt = false, false, "", s.now().Add(sandboxForkRetry)
	ss.mu.Unlock()
	s.log.Info("agentd: sandbox fork refused", "sandbox_id", ss.claim.ID, "reason", reason, "checkpoint", checkpoint)
	if checkpoint {
		s.checkpointRefused(ctx, ss, reason, askedAt)
	}
}

// sweepForks marks the captures forks wait for uploaded once the shared
// store holds them, consumes fork captures no fork waits for, and fails
// forks whose source ended first.
func (s *Sandboxes) sweepForks(ctx context.Context) error {
	consumed, failed, err := s.store.SweepSandboxForks(ctx)
	if consumed+failed > 0 {
		s.log.Info("agentd: swept sandbox forks", "captures_consumed", consumed, "forks_failed", failed)
	}
	s.metrics.forkOutcome(forkOrphaned, failed)
	if err != nil || s.scfg.Workspaces == nil {
		return err
	}
	captures, err := s.store.UnuploadedSandboxForkCaptures(ctx, sandboxCaptureSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range captures {
		if _, err := s.markForkCaptureUploaded(ctx, c); err != nil {
			errs = append(errs, fmt.Errorf("check fork capture %s: %w", c.ID, err))
		}
	}
	return errors.Join(errs...)
}
