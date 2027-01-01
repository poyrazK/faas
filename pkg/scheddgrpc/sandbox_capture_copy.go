package scheddgrpc

import (
	"context"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// CopySandboxCapture copies an uploaded session capture to the other agent
// nodes for agentd (ADR-20261218142233 §8).
func (s *Server) CopySandboxCapture(ctx context.Context, req *scheddpb.CopySandboxCaptureRequest) (resp *scheddpb.CopySandboxCaptureResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("CopySandboxCapture", time.Since(started), err) }()
	if s.sandboxRuns == nil {
		return nil, status.Error(codes.Unimplemented, "schedd sandbox sessions are not enabled")
	}
	if req.GetNodeId() == "" || !storagekey.IsSandboxSessionSnapshotKey(req.GetStorageKey(), req.GetAccountId()) {
		return nil, status.Error(codes.InvalidArgument, "node_id and a session capture of account_id are required")
	}
	out, err := s.sandboxRuns.CopySandboxCapture(ctx, sched.SandboxCaptureCopy{AccountID: req.GetAccountId(),
		StorageKey: req.GetStorageKey(), NodeID: req.GetNodeId(), RAMMB: int(req.GetRamMb()), VCPU: int(req.GetVcpu()), Base: req.GetBase()})
	if err != nil {
		return nil, agentRunStatus(err)
	}
	return &scheddpb.CopySandboxCaptureResponse{Copied: int32(out.Copied), Held: int32(out.Held), Failed: int32(out.Failed)}, nil //nolint:gosec // G115: at most SandboxCaptureCopyNodesMax.
}
