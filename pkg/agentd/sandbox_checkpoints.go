package agentd

// adr: 20261209094558 §1.3 — checkpoints. apid records a checkpoint of a
// running session and asks for its capture; agentd takes it as a fork
// capture, which vmmd refuses while the session's environment holds
// variables, and records it, with the volume backup vmmd took at the same
// point, on the saving checkpoints. A checkpoint is ready once the shared
// store holds its capture and backup; a refusal that will not change fails
// the checkpoints at once, any other is tried again until the sweep fails
// them past their deadline.

import (
	"context"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Outcomes of sandbox_checkpoints_total.
const (
	checkpointCaptured       = "captured"
	checkpointRefusedOutcome = "refused"
	checkpointOrphaned       = "orphaned"
)

// finalCheckpointRefusals are vmmd refusals no retry changes: the
// checkpoint fails with the reason as its outcome code.
var finalCheckpointRefusals = map[string]string{
	"session_env_set":   "the session has environment variables set; clear them (PUT /env with {}) and checkpoint again",
	"unsupported_guest": "the session's guest is too old to be checkpointed; start a new session and checkpoint that",
	"unsupported":       "the session's node cannot take checkpoints yet",
	"unsupported_node":  "the session's node cannot take checkpoints yet",
	"invalid":           "the checkpoint capture was refused",
}

// checkpointDue reports whether apid waits for a checkpoint capture of the
// running session and no capture is being taken. A pending fork goes first.
func (s *Sandboxes) checkpointDue(ss *session, now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.forking && now.Sub(ss.forkAsked) > sandboxForkTimeout {
		ss.forking, ss.forkCheckpoint, ss.forkID, ss.forkRetryAt = false, false, "", now.Add(sandboxForkRetry)
	}
	return ss.lease.CheckpointRequested && !ss.lease.ForkRequested && ss.ready && ss.end == nil && !ss.forking &&
		!ss.pausing && !ss.paused && !now.Before(ss.forkRetryAt)
}

// checkpoint asks vmmd for a checkpoint capture of the running session.
func (s *Sandboxes) checkpoint(ctx context.Context, ss *session, send func(*scheddpb.SandboxRunRequest) error) {
	captureID := uuid.NewString()
	ss.mu.Lock()
	ss.forking, ss.forkCheckpoint, ss.forkID, ss.forkAsked = true, true, captureID, s.now()
	ss.checkpointAskedAt = time.Now()
	ss.mu.Unlock()
	s.log.Info("agentd: capturing sandbox checkpoint", "sandbox_id", ss.claim.ID, "capture_id", captureID)
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Fork{Fork: &scheddpb.SandboxRunFork{
		CaptureId: captureID, RequireNoSessionEnv: true}}}); err != nil {
		s.forkRefused(ctx, ss, "send failed")
	}
}

// markCheckpointCaptured records vmmd's checkpoint capture, and the volume
// backup taken with it, on the session's saving checkpoints. A node that
// did not check the session's environment (one from before checkpoints)
// cannot serve one: its capture is left to the sweep and the checkpoints
// fail.
func (s *Sandboxes) markCheckpointCaptured(ctx context.Context, ss *session, f *scheddpb.SandboxRunForked) error {
	ss.mu.Lock()
	captureID, node, asked, askedAt := ss.forkID, ss.placedNode, ss.forkAsked, ss.checkpointAskedAt
	ss.forking, ss.forkCheckpoint, ss.forkID = false, false, ""
	// The renewal that asked is stale until the next one.
	ss.lease.CheckpointRequested = false
	ss.mu.Unlock()
	capture := agentstore.SandboxCapture{ID: captureID, NodeID: node, SessionID: ss.claim.ID, AccountID: ss.claim.AccountID,
		StorageKey: f.GetStorageKey(), VMStateStorageKey: f.GetVmstateStorageKey(), FCVersion: f.GetFcVersion(), MemBytes: f.GetMemBytes(),
		VMStateBytes: f.GetVmstateBytes(), HasBacking: f.GetHasBacking(), VolumeBackupID: f.GetVolumeBackupId()}
	if id := f.GetVolumeBackupId(); id != "" {
		// The checkpoint's volume backup uploads after the capture, like a
		// fork's; the capture names it, so no sweep deletes it while the
		// checkpoint lives. An abandoned capture's backup is recorded too,
		// so the backup sweeps delete it.
		if _, err := s.store.RecordSandboxVolumeBackup(ctx, ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxVolumeBackup{
			ID: id, NodeID: node, Reason: agentstore.SandboxVolumeBackupFork, Uploading: true}); err != nil {
			return err
		}
	}
	if !f.GetSessionEnvChecked() {
		if err := s.store.RecordAbandonedSandboxCapture(ctx, ss.claim.ID, capture); err != nil {
			return err
		}
		s.failCheckpoints(ctx, ss, "unsupported_node", askedAt)
		return nil
	}
	n, err := s.store.RecordSandboxCheckpointCapture(ctx, ss.claim.ID, ss.claim.LeaseToken, capture, askedAt)
	if err != nil {
		return err
	}
	if n > 0 {
		go s.watchForkUpload(ctx, capture)
	}
	s.metrics.checkpointSaved(checkpointCaptured, n)
	s.log.Info("agentd: sandbox checkpoint captured", "sandbox_id", ss.claim.ID, "node", node, "capture_id", captureID,
		"checkpoints", n, "mem_bytes", f.GetMemBytes(), "volume_backup_id", f.GetVolumeBackupId(),
		"capture_ms", s.now().Sub(asked).Milliseconds())
	return nil
}

// checkpointRefused fails the session's saving checkpoints when vmmd's
// reason is final; any other refusal is tried again after sandboxForkRetry.
func (s *Sandboxes) checkpointRefused(ctx context.Context, ss *session, reason string, asked time.Time) {
	if _, final := finalCheckpointRefusals[reason]; final {
		s.failCheckpoints(ctx, ss, reason, asked)
	}
}

// failCheckpoints fails the checkpoints made by asked, when agentd asked
// vmmd for the capture that was refused.
func (s *Sandboxes) failCheckpoints(ctx context.Context, ss *session, reason string, asked time.Time) {
	ss.mu.Lock()
	ss.lease.CheckpointRequested = false
	ss.mu.Unlock()
	n, err := s.store.FailSandboxCheckpoints(ctx, ss.claim.ID, ss.claim.LeaseToken, reason, finalCheckpointRefusals[reason], asked)
	if err != nil {
		s.log.Warn("agentd: fail sandbox checkpoints", "sandbox_id", ss.claim.ID, "reason", reason, "err", err)
		return
	}
	s.metrics.checkpointSaved(checkpointRefusedOutcome, n)
	s.log.Info("agentd: sandbox checkpoint refused", "sandbox_id", ss.claim.ID, "reason", reason, "checkpoints", n)
}

// sweepCheckpoints readies saving checkpoints whose capture the shared
// store holds, fails those past their deadlines or whose source ended, and
// consumes checkpoint captures no live checkpoint holds.
func (s *Sandboxes) sweepCheckpoints(ctx context.Context) error {
	ready, failed, consumed, err := s.store.SweepSandboxCheckpoints(ctx, time.Duration(api.SandboxCheckpointCaptureSec)*time.Second,
		time.Duration(api.SandboxCheckpointUploadSec)*time.Second)
	if ready+failed+consumed > 0 {
		s.log.Info("agentd: swept sandbox checkpoints", "ready", ready, "failed", failed, "captures_consumed", consumed)
	}
	s.metrics.checkpointSaved(checkpointOrphaned, failed)
	return err
}
