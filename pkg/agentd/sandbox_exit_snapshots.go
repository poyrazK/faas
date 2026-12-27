package agentd

// adr: 20261227155200 — exit snapshots. The close of an ephemeral session
// created with snapshot_on_exit names a capture: vmmd captures the disk, then
// ends the stream with paused, which is recorded as a checkpoint. The session
// ends with the outcome already decided whether or not that works.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Outcomes of sandbox_checkpoints_total for exit snapshots.
const (
	exitSnapshotSaved  = "exit_saved"
	exitSnapshotFailed = "exit_failed"
)

// exitSnapshotOutcomes are the ends whose disk is saved. Any other one is
// forced by Gregale on the account or the session, or has no VM to save.
var exitSnapshotOutcomes = map[string]bool{
	sandboxOutcomeClosed:                        true,
	sandboxOutcomeIdle:                          true,
	sandboxOutcomeLifetime:                      true,
	sandboxOutcomeEvacuated:                     true,
	sandboxOutcomeNetworkUpdate:                 true,
	agentstore.SandboxOutcomeKeyRevoked:         true,
	agentstore.SandboxOutcomeBudgetExceeded:     true,
	agentstore.SandboxOutcomeAllowanceExhausted: true,
	agentstore.SandboxOutcomeSpendCapReached:    true,
}

// sendClose asks vmmd to end the session's VM, capturing its disk first when
// the session asked for that and its decided end keeps it.
func (s *Sandboxes) sendClose(ss *session, send func(*scheddpb.SandboxRunRequest) error) {
	c := &scheddpb.SandboxRunClose{}
	ss.mu.Lock()
	if ss.claim.ExitSnapshot && ss.ready && ss.end != nil && exitSnapshotOutcomes[ss.end.code] && ss.exitCaptureID == "" {
		ss.exitCaptureID = uuid.NewString()
		c.ExitCaptureId = ss.exitCaptureID
	}
	ss.mu.Unlock()
	_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: c}})
}

// exitCaptured takes the paused frame of a closing session's exit capture;
// false when the session asked for none. A capture that cannot be kept is
// left to recordAbandoned, whose sweep deletes it.
func (s *Sandboxes) exitCaptured(ctx context.Context, ss *session, p *scheddpb.SandboxRunPaused) bool {
	ss.mu.Lock()
	id, node := ss.exitCaptureID, ss.placedNode
	ss.mu.Unlock()
	if id == "" {
		return false
	}
	code := ""
	if !p.GetDiskOnly() {
		// The memory may hold the session's environment variables.
		code = api.SandboxExitSnapshotUnsupportedNode
	} else {
		code = s.recordExitSnapshot(ctx, ss, agentstore.SandboxCapture{ID: id, SessionID: ss.claim.ID, AccountID: ss.claim.AccountID, NodeID: node,
			StorageKey: p.GetStorageKey(), VMStateStorageKey: p.GetVmstateStorageKey(), FCVersion: p.GetFcVersion(), DiskOnly: true})
	}
	ss.mu.Lock()
	ss.exitSaved, ss.exitError = code == "", code
	ss.mu.Unlock()
	return true
}

// recordExitSnapshot keeps the capture as the session's checkpoint and
// returns why it could not, "" when it did.
func (s *Sandboxes) recordExitSnapshot(ctx context.Context, ss *session, c agentstore.SandboxCapture) string {
	idx := api.Plan(ss.claim.Plan).PlanIndex()
	id, err := s.store.RecordSandboxExitSnapshot(context.WithoutCancel(ctx), agentstore.SandboxExitSnapshot{AccountID: ss.claim.AccountID,
		SessionID: ss.claim.ID, LeaseToken: ss.claim.LeaseToken, Capture: c, Max: api.SandboxCheckpointsMax[idx],
		Retention: time.Duration(api.SandboxSnapshotRetentionDays[idx]) * 24 * time.Hour})
	var limit *agentstore.LimitError
	switch {
	case err == nil:
		s.metrics.checkpointSaved(exitSnapshotSaved, 1)
		s.log.Info("agentd: sandbox exit snapshot saved", "sandbox_id", ss.claim.ID, "checkpoint_id", id, "capture_id", c.ID, "node", c.NodeID)
		go s.watchForkUpload(ctx, c)
		return ""
	case errors.As(err, &limit):
		return api.SandboxExitSnapshotCheckpointLimit
	case errors.Is(err, agentstore.ErrCheckpointExists):
		return api.SandboxExitSnapshotNameTaken
	default:
		s.log.Warn("agentd: record sandbox exit snapshot failed", "sandbox_id", ss.claim.ID, "capture_id", c.ID, "err", err)
		return api.SandboxExitSnapshotNotCaptured
	}
}

// exitRefused keeps vmmd's reason for closing without the capture; false
// when the session asked for none.
func (s *Sandboxes) exitRefused(ss *session, reason string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.exitCaptureID == "" {
		return false
	}
	ss.exitError = api.SandboxExitSnapshotCaptureFailed
	if reason == api.SandboxExitSnapshotGuestNotSynced {
		ss.exitError = reason
	}
	return true
}

// settleExitSnapshot records why a session that asked for an exit snapshot
// ends without one. It runs while the session's lease is still held.
func (s *Sandboxes) settleExitSnapshot(ctx context.Context, ss *session, end *sessionEnd) {
	ss.mu.Lock()
	code := ss.exitError
	switch {
	case !ss.claim.ExitSnapshot || ss.exitSaved:
		ss.mu.Unlock()
		return
	case code != "":
	case ss.ready && !exitSnapshotOutcomes[end.code]:
		code = api.SandboxExitSnapshotEndedByPlatform
	default:
		code = api.SandboxExitSnapshotNotCaptured
	}
	ss.mu.Unlock()
	s.metrics.checkpointSaved(exitSnapshotFailed, 1)
	s.log.Info("agentd: sandbox ended without its exit snapshot", "sandbox_id", ss.claim.ID, "reason", code, "outcome", end.code)
	if err := s.store.FailSandboxExitSnapshot(context.WithoutCancel(ctx), ss.claim.ID, ss.claim.LeaseToken, code); err != nil {
		s.log.Warn("agentd: record sandbox exit snapshot failure", "sandbox_id", ss.claim.ID, "err", err)
	}
}
