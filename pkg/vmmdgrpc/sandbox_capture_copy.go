package vmmdgrpc

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// sandboxCaptureCopier fetches a session capture into this node's cache
// (ADR-20261218142233 §8); *fcvm.Manager implements it.
type sandboxCaptureCopier interface {
	CopySandboxCapture(ctx context.Context, accountID, memKey string) (int, error)
}

// CopySandboxCapture fetches a session capture into this node's cache. A
// node runs SandboxCaptureCopiesMax at a time; another waits its turn.
func (s *Server) CopySandboxCapture(ctx context.Context, req *vmmdpb.CopySandboxCaptureRequest) (resp *vmmdpb.CopySandboxCaptureResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("CopySandboxCapture", time.Since(started), err) }()
	copier, ok := s.vmm.(sandboxCaptureCopier)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "this vmmd copies no captures")
	}
	select {
	case s.captureCopies <- struct{}{}:
		defer func() { <-s.captureCopies }()
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxCaptureCopySec)*time.Second)
	defer cancel()
	fetched, err := copier.CopySandboxCapture(ctx, req.GetAccountId(), req.GetStorageKey())
	switch {
	case errors.Is(err, fcvm.ErrNotSandboxCapture):
		return nil, status.Error(codes.InvalidArgument, "storage_key must be a session capture of account_id")
	case ctx.Err() != nil && err != nil:
		return nil, status.FromContextError(ctx.Err()).Err()
	case err != nil:
		s.log.Warn("sandbox: capture copy failed", "storage_key", req.GetStorageKey(), "err", err)
		return nil, status.Error(codes.Unavailable, "the capture could not be copied to this node")
	}
	s.log.Info("sandbox: capture copied", "storage_key", req.GetStorageKey(), "fetched", fetched,
		"copy_ms", time.Since(started).Milliseconds())
	return &vmmdpb.CopySandboxCaptureResponse{Fetched: int32(fetched)}, nil //nolint:gosec // G115: at most a capture's four objects.
}
