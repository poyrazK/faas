package scheddgrpc_test

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// idleCapacityStream is vmmd's capacity stream between two reports: Recv
// blocks until the peer sends again, which it does not within the test.
type idleCapacityStream struct {
	grpc.ServerStream
	ctx     context.Context
	release chan struct{}
}

func (s *idleCapacityStream) Context() context.Context { return s.ctx }

func (s *idleCapacityStream) Recv() (*scheddpb.CapacityReport, error) {
	<-s.release
	return nil, io.EOF
}

func (s *idleCapacityStream) SendAndClose(*scheddpb.ReportCapacityAck) error { return nil }

// A schedd stop drains streams by cancelling their context. vmmd's capacity
// stream sits in Recv between reports, so ReportCapacity must return on the
// cancel rather than hold GracefulStop for its whole grace (every compute
// schedd stop took 5 s, 2026-12-10).
func TestReportCapacity_ReturnsWhenTheDrainCancelsAnIdleStream(t *testing.T) {
	var (
		mu       sync.Mutex
		received []sched.CapacityReport
	)
	server := scheddgrpc.New(&capturingEngine{mu: &mu, recv: &received}, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	stream := &idleCapacityStream{ctx: ctx, release: make(chan struct{})}
	defer close(stream.release)

	done := make(chan error, 1)
	go func() { done <- server.ReportCapacity(stream) }()
	cancel()
	select {
	case err := <-done:
		if status.Code(err) != codes.Canceled {
			t.Fatalf("ReportCapacity ended with %v, want Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReportCapacity still blocked in Recv after its context was cancelled")
	}
}
