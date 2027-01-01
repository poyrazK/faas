package agentd

// adr: 20261218142233 §8 — the first burst of calls of a new tool version
// spreads over the agent nodes, and a node without the version's capture
// reads it from the shared store while the calls wait (12 to 14 s on
// production, against under a second from local files). So once the store
// holds a version's ready checkpoint, agentd has the other nodes fetch it.
// Best effort: nothing waits for a copy, and none is tried again.

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Outcomes of sandbox_capture_copies_total, one per node.
const (
	captureCopied     = "copied"
	captureHeld       = "held"
	captureCopyFailed = "failed"
)

// captureCopyAnswer is added to the time a node has for its copy, so schedd
// still answers for the other nodes when one hangs.
const captureCopyAnswer = 30 * time.Second

// toolCaptureStore tells a tool version's ready checkpoint from any other
// capture; *agentstore.Store implements it.
type toolCaptureStore interface {
	SandboxToolCaptureShape(ctx context.Context, captureID string) (agentstore.SandboxToolCapture, error)
}

// copyToolCapture copies an uploaded capture to the other agent nodes when
// it is the ready checkpoint of a live tool version: only a version being
// published uploads one, so older versions are never copied again.
func (s *Sandboxes) copyToolCapture(ctx context.Context, c agentstore.SandboxCapture) {
	store, ok := s.store.(toolCaptureStore)
	if !ok || c.DiskOnly || c.NodeID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Duration(api.SandboxCaptureCopySec)*time.Second+captureCopyAnswer)
	defer cancel()
	shape, err := store.SandboxToolCaptureShape(ctx, c.ID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return // another kind of capture.
	}
	if err != nil {
		s.log.Warn("agentd: tool capture not copied", "capture_id", c.ID, "err", err)
		return
	}
	started := time.Now()
	resp, err := s.schedd.CopySandboxCapture(ctx, &scheddpb.CopySandboxCaptureRequest{AccountId: c.AccountID,
		StorageKey: c.StorageKey, NodeId: c.NodeID, RamMb: int32(shape.RAMMB), Vcpu: int32(shape.VCPU), //nolint:gosec // G115: bounded session shape.
		Base: sandboxBase(agentstore.SandboxClaim{Preset: shape.Preset, ImageKey: shape.ImageKey})})
	if status.Code(err) == codes.Unimplemented {
		return // a schedd from before copies.
	}
	if err != nil {
		s.metrics.captureCopy(captureCopyFailed, 1)
		s.log.Warn("agentd: tool capture not copied", "capture_id", c.ID, "err", err)
		return
	}
	s.metrics.captureCopy(captureCopied, int(resp.GetCopied()))
	s.metrics.captureCopy(captureHeld, int(resp.GetHeld()))
	s.metrics.captureCopy(captureCopyFailed, int(resp.GetFailed()))
	s.log.Info("agentd: tool capture copied", "capture_id", c.ID, "copied", resp.GetCopied(), "held", resp.GetHeld(),
		"failed", resp.GetFailed(), "copy_ms", time.Since(started).Milliseconds())
}
