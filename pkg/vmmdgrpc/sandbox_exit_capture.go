package vmmdgrpc

// adr: 20261227155200 §3 — exit snapshots: a close that names a capture has
// the session's disk captured before the VM is destroyed.

import (
	"context"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

// closeWithCapture ends a closing session with its disk captured: the last
// records, then paused, end the stream as a pause's do. When the disk cannot
// be captured it sends pause_refused and closes as any close; the session
// ends either way. finishClose sends the last records, told whether the VM
// still runs.
func (s *Server) closeWithCapture(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity,
	captureID string, finishClose func(vmRuns bool) error) error {
	captureCtx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxExitSnapshotSec)*time.Second)
	defer cancel()
	paused, refused, err := s.pauseSandbox(captureCtx, instance, act, &vmmdpb.RunSandboxPause{CaptureId: captureID, CutCalls: true, DiskOnly: true}, true)
	if paused != nil {
		act.gone.Store(true)
		if err := finishClose(false); err != nil {
			return err
		}
		return stream.Send(paused)
	}
	if err != nil {
		// The capture failed after the VM was paused, and took it along.
		act.gone.Store(true)
		refused = &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PauseRefused{PauseRefused: &vmmdpb.RunSandboxPauseRefused{
			Reason: api.SandboxExitSnapshotCaptureFailed}}}
	}
	s.log.Warn("sandbox: closing without the exit snapshot", "instance", instance, "reason", refused.GetPauseRefused().GetReason())
	if err := stream.Send(refused); err != nil {
		return err
	}
	return finishClose(err == nil)
}
