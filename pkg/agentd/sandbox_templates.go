package agentd

// adr: 20261129160000 — saved templates. apid saves a template from a
// running ephemeral session and asks for its capture; agentd takes it as a
// fork capture vmmd refuses while the session's environment holds
// variables, and records it on the saving templates. A template is ready
// once the shared store holds its capture; a refusal that will not change
// fails the saves at once, any other is tried again until the sweep fails
// the save past its deadline.

import (
	"context"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Outcomes of sandbox_template_saves_total.
const (
	templateSaveCaptured = "captured"
	templateSaveRefused  = "refused"
	templateSaveOrphaned = "orphaned"
)

// finalTemplateRefusals are vmmd refusals no retry changes: the save fails
// with the reason as its outcome code.
var finalTemplateRefusals = map[string]string{
	"session_env_set":   "the session has environment variables set; clear them (PUT /env with {}) and save again",
	"unsupported_guest": "the session's guest is too old to be saved as a template; start a new session and save that",
	"unsupported":       "the session's node cannot save templates yet",
	"unsupported_node":  "the session's node cannot save templates yet",
	"invalid":           "the template capture was refused",
}

// templateDue reports whether apid waits for a template capture of the
// running session and no capture is being taken. A pending fork goes first.
func (s *Sandboxes) templateDue(ss *session, now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.forking && now.Sub(ss.forkAsked) > sandboxForkTimeout {
		ss.forking, ss.forkTemplate, ss.forkID, ss.forkRetryAt = false, false, "", now.Add(sandboxForkRetry)
	}
	return ss.lease.TemplateSaveRequested && !ss.lease.ForkRequested && ss.ready && ss.end == nil && !ss.forking &&
		!ss.pausing && !ss.paused && !now.Before(ss.forkRetryAt)
}

// saveTemplate asks vmmd for a template capture of the running session.
func (s *Sandboxes) saveTemplate(ctx context.Context, ss *session, send func(*scheddpb.SandboxRunRequest) error) {
	captureID := uuid.NewString()
	ss.mu.Lock()
	ss.forking, ss.forkTemplate, ss.forkID, ss.forkAsked = true, true, captureID, s.now()
	ss.mu.Unlock()
	s.log.Info("agentd: capturing sandbox template", "sandbox_id", ss.claim.ID, "capture_id", captureID)
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Fork{Fork: &scheddpb.SandboxRunFork{
		CaptureId: captureID, RequireNoSessionEnv: true}}}); err != nil {
		s.forkRefused(ctx, ss, "send failed")
	}
}

// markTemplateCaptured records vmmd's template capture on the session's
// saving templates. A node that did not check the session's environment
// (one from before saved templates) cannot serve one: its capture is left
// to the sweep and the saves fail.
func (s *Sandboxes) markTemplateCaptured(ctx context.Context, ss *session, f *scheddpb.SandboxRunForked) error {
	ss.mu.Lock()
	captureID, node, asked := ss.forkID, ss.placedNode, ss.forkAsked
	ss.forking, ss.forkTemplate, ss.forkID = false, false, ""
	// The renewal that asked is stale until the next one.
	ss.lease.TemplateSaveRequested = false
	ss.mu.Unlock()
	capture := agentstore.SandboxCapture{ID: captureID, NodeID: node, SessionID: ss.claim.ID, AccountID: ss.claim.AccountID,
		StorageKey: f.GetStorageKey(), VMStateStorageKey: f.GetVmstateStorageKey(), FCVersion: f.GetFcVersion(), MemBytes: f.GetMemBytes(),
		VMStateBytes: f.GetVmstateBytes(), HasBacking: f.GetHasBacking()}
	if !f.GetSessionEnvChecked() || f.GetVolumeBackupId() != "" {
		if err := s.store.RecordAbandonedSandboxCapture(ctx, ss.claim.ID, capture); err != nil {
			return err
		}
		s.failTemplateSaves(ctx, ss, "unsupported_node")
		return nil
	}
	n, err := s.store.RecordSandboxTemplateCapture(ctx, ss.claim.ID, ss.claim.LeaseToken, capture)
	if err != nil {
		return err
	}
	if n > 0 {
		go s.watchForkUpload(ctx, capture)
	}
	s.metrics.templateSave(templateSaveCaptured, n)
	s.log.Info("agentd: sandbox template captured", "sandbox_id", ss.claim.ID, "node", node, "capture_id", captureID,
		"templates", n, "mem_bytes", f.GetMemBytes(), "capture_ms", s.now().Sub(asked).Milliseconds())
	return nil
}

// templateRefused fails the session's saving templates when vmmd's reason
// is final; any other refusal is tried again after sandboxForkRetry.
func (s *Sandboxes) templateRefused(ctx context.Context, ss *session, reason string) {
	if _, final := finalTemplateRefusals[reason]; final {
		s.failTemplateSaves(ctx, ss, reason)
	}
}

func (s *Sandboxes) failTemplateSaves(ctx context.Context, ss *session, reason string) {
	ss.mu.Lock()
	ss.lease.TemplateSaveRequested = false
	ss.mu.Unlock()
	n, err := s.store.FailSandboxTemplateSaves(ctx, ss.claim.ID, ss.claim.LeaseToken, reason, finalTemplateRefusals[reason])
	if err != nil {
		s.log.Warn("agentd: fail sandbox template saves", "sandbox_id", ss.claim.ID, "reason", reason, "err", err)
		return
	}
	s.metrics.templateSave(templateSaveRefused, n)
	s.log.Info("agentd: sandbox template save refused", "sandbox_id", ss.claim.ID, "reason", reason, "templates", n)
}

// sweepTemplates readies saving templates whose capture the shared store
// holds, fails saves past their deadlines or whose source ended, and
// consumes template captures no template holds.
func (s *Sandboxes) sweepTemplates(ctx context.Context) error {
	ready, failed, consumed, err := s.store.SweepSandboxTemplates(ctx, time.Duration(api.SandboxTemplateSaveCaptureSec)*time.Second,
		time.Duration(api.SandboxTemplateSaveUploadSec)*time.Second)
	if ready+failed+consumed > 0 {
		s.log.Info("agentd: swept sandbox templates", "ready", ready, "failed", failed, "captures_consumed", consumed)
	}
	s.metrics.templateSave(templateSaveOrphaned, failed)
	return err
}
