package receivers

import (
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// TestSideStreamsEndOnDrain holds each long-lived stream apid's side gRPC
// servers carry open and idle, as gatewayd does between records. It checks
// that the stream holds GracefulStop until the drain begins, and that the
// drain then ends it at once. Before the receivers waited with
// wire.RecvUntilDone, every apid stop waited out the full 10 s side-server
// grace for these streams (2026-12-17).
func TestSideStreamsEndOnDrain(t *testing.T) {
	tests := []struct {
		name     string
		register func(*grpc.Server)
		open     func(context.Context, *grpc.ClientConn) error
	}{
		{
			name:     "app errors",
			register: func(s *grpc.Server) { RegisterAppErrorsReceiver(s, nil, nil, true) },
			open: func(ctx context.Context, conn *grpc.ClientConn) error {
				_, err := apidpb.NewAppErrorsClient(conn).IncrementAppError(ctx)
				return err
			},
		},
		{
			name:     "request telemetry",
			register: func(s *grpc.Server) { RegisterRequestTelemetryReceiver(s, nil, nil, nil, true) },
			open: func(ctx context.Context, conn *grpc.ClientConn) error {
				_, err := apidpb.NewRequestTelemetryClient(conn).IncrementRequestTelemetry(ctx)
				return err
			},
		},
		{
			name: "request-ID lookups",
			register: func(s *grpc.Server) {
				RegisterRequestIDLookups(s, NewRequestIDLookupHub(slog.New(slog.NewTextHandler(io.Discard, nil))))
			},
			open: func(ctx context.Context, conn *grpc.ClientConn) error {
				stream, err := apidpb.NewRequestIDLookupsClient(conn).Serve(ctx)
				if err != nil {
					return err
				}
				return stream.Send(&apidpb.RequestIDLookupAnswer{Node: "node-a"})
			},
		},
		{
			name: "request-ID lookups before hello",
			register: func(s *grpc.Server) {
				RegisterRequestIDLookups(s, NewRequestIDLookupHub(slog.New(slog.NewTextHandler(io.Discard, nil))))
			},
			open: func(ctx context.Context, conn *grpc.ClientConn) error {
				_, err := apidpb.NewRequestIDLookupsClient(conn).Serve(ctx)
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			drain := wire.NewStreamDrain()
			srv := grpc.NewServer(drain.ServerOption())
			tt.register(srv)
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = srv.Serve(lis) }()
			t.Cleanup(srv.Stop)

			conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if err := tt.open(ctx, conn); err != nil {
				t.Fatal(err)
			}

			stopped := make(chan struct{})
			go func() {
				srv.GracefulStop()
				close(stopped)
			}()
			select {
			case <-stopped:
				t.Fatal("GracefulStop returned with the idle stream open: the test holds nothing")
			case <-time.After(300 * time.Millisecond):
			}
			drain.Begin()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Fatal("GracefulStop still waits for the idle stream after the drain began")
			}
		})
	}
}

// blockingAppErrorsStore holds the first write until released and records
// whether the write's context was still live when it finished.
type blockingAppErrorsStore struct {
	entered chan struct{}
	release chan struct{}
	ctxErr  chan error
}

func (s *blockingAppErrorsStore) IncrementAppError(ctx context.Context, _ sqlc.IncrementAppErrorParams) (bool, error) {
	close(s.entered)
	<-s.release
	s.ctxErr <- ctx.Err()
	return true, ctx.Err()
}

func (s *blockingAppErrorsStore) InsertAppErrorRequest(context.Context, sqlc.InsertAppErrorRequestParams) error {
	return nil
}

// A record apid has already read is still written and answered when the
// drain begins mid-write: the gateway must not retry a db_error, so a write
// cancelled by the drain would lose the record for good.
func TestAppErrorInFlightSurvivesDrain(t *testing.T) {
	store := &blockingAppErrorsStore{entered: make(chan struct{}), release: make(chan struct{}), ctxErr: make(chan error, 1)}
	drain := wire.NewStreamDrain()
	srv := grpc.NewServer(drain.ServerOption())
	RegisterAppErrorsReceiver(srv, store, nil, true)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := apidpb.NewAppErrorsClient(conn).IncrementAppError(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	req := &apidpb.IncrementAppErrorRequest{AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(), RequestId: uuid.NewString(), RouteTemplate: "GET /orders", HttpStatus: 500, ErrorClass: "unhandled", Fingerprint: strings.Repeat("a", 64), ReceivedAtUnixMs: time.Now().UnixMilli(), RequestRowOmitted: true}
	if err := stream.Send(req); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the record never reached the store")
	}

	drain.Begin()
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	time.Sleep(100 * time.Millisecond)
	close(store.release)

	if err := <-store.ctxErr; err != nil {
		t.Fatalf("the in-flight write's context was cancelled by the drain: %v", err)
	}
	out, err := stream.Recv()
	if err != nil {
		t.Fatalf("the in-flight record got no outcome: %v", err)
	}
	if out.GetOutcome() == OutcomeDBError {
		t.Fatalf("outcome = %q, want the record written", out.GetOutcome())
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("GracefulStop still waits after the in-flight record was answered")
	}
}
