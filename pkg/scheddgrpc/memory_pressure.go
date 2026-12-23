package scheddgrpc

import (
	"context"
	"errors"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type memoryPressureCapturer interface {
	QueueMemoryPressureCapture(ctx context.Context, instanceID string, availableMB, totalMB, anonMB int) (bool, string, error)
}

// memoryPressureRecorder keeps the app's memory-pressure rollup for app
// health (ADR-20261102124306).
type memoryPressureRecorder interface {
	RecordMemoryPressure(ctx context.Context, instanceID string, availableMB, totalMB, anonMB int) error
}

// ReportMemoryPressure records a guest's memory-pressure episode for app
// health (ADR-20261102124306) and, while a profile collector is active,
// queues an automatic heap capture (ADR-1155). Reports are advisory: an
// instance owned by another scheduler, a failed record or a skipped capture
// is acknowledged with queued=false and a reason rather than an error.
func (s *Server) ReportMemoryPressure(ctx context.Context, req *scheddpb.ReportMemoryPressureRequest) (resp *scheddpb.ReportMemoryPressureAck, err error) {
	const op = "ReportMemoryPressure"
	start := time.Now()
	defer func() { s.ops.Observe(op, time.Since(start), err) }()
	if req.GetInstanceId() == "" {
		return nil, status.Error(codes.InvalidArgument, "instance_id is required")
	}
	if _, authErr := s.authorizeInstance(ctx, req.GetInstanceId()); authErr != nil {
		// The rollup is app-health telemetry, not an instance mutation, so
		// the schedd whose node hosts the VM records it even when another
		// schedd owns the app, as liveness failures are relayed (issue
		// #3359). Without this a VM placed off its app's node never showed
		// memory pressure, and the deploy verdict could not name it (prod
		// 2026-12-20). Captures still need the owner.
		if !s.hostsForeignInstance(ctx, authErr, req.GetInstanceId(), req.GetSourceNodeId()) {
			return &scheddpb.ReportMemoryPressureAck{Reason: "instance is owned by another scheduler"}, nil
		}
		if err := s.recordMemoryPressure(ctx, req); err != nil {
			return nil, err
		}
		return &scheddpb.ReportMemoryPressureAck{Reason: "recorded; instance is owned by another scheduler"}, nil
	}
	if err := s.recordMemoryPressure(ctx, req); err != nil {
		return nil, err
	}
	// An older vmmd leaves profiling_active unset; its guests reported only
	// while profiling.
	if req.ProfilingActive != nil && !req.GetProfilingActive() {
		return &scheddpb.ReportMemoryPressureAck{Reason: "no profile collector is active"}, nil
	}
	capturer, ok := s.engine.(memoryPressureCapturer)
	if !ok {
		return &scheddpb.ReportMemoryPressureAck{Reason: "this schedd does not queue automatic captures"}, nil
	}
	queued, reason, qerr := capturer.QueueMemoryPressureCapture(ctx, req.GetInstanceId(), int(req.GetAvailableMb()), int(req.GetTotalMb()), int(req.GetAnonMb()))
	if errors.Is(qerr, state.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "instance not found")
	}
	if qerr != nil {
		return nil, status.Error(codes.Internal, "automatic profile capture could not be queued")
	}
	return &scheddpb.ReportMemoryPressureAck{Queued: queued, Reason: reason}, nil
}

// recordMemoryPressure folds the report into the app's rollup. A failed
// record is logged, not returned: the report is advisory.
func (s *Server) recordMemoryPressure(ctx context.Context, req *scheddpb.ReportMemoryPressureRequest) error {
	recorder, ok := s.engine.(memoryPressureRecorder)
	if !ok {
		return nil
	}
	rerr := recorder.RecordMemoryPressure(ctx, req.GetInstanceId(), int(req.GetAvailableMb()), int(req.GetTotalMb()), int(req.GetAnonMb()))
	if errors.Is(rerr, state.ErrNotFound) {
		return status.Error(codes.NotFound, "instance not found")
	}
	if rerr != nil {
		s.log.WarnContext(ctx, "schedd: memory pressure record failed", "instance_id", req.GetInstanceId(), "err", rerr)
	}
	return nil
}
