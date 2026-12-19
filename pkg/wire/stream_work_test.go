package wire_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"
)

type workValueKey struct{}

// A stream's work context outlives the drain, keeps the values later
// interceptors put on the stream context, and still ends when the peer goes
// away.
func TestStreamWorkContextOutlivesDrainNotPeer(t *testing.T) {
	type contexts struct{ stream, work context.Context }
	got := make(chan contexts, 1)
	release := make(chan struct{})
	desc := grpc.ServiceDesc{
		ServiceName: "wiretest.Work",
		HandlerType: (*any)(nil),
		Streams: []grpc.StreamDesc{{
			StreamName:    "Hold",
			ClientStreams: true,
			Handler: func(_ any, ss grpc.ServerStream) error {
				got <- contexts{ss.Context(), wire.StreamWorkContext(ss.Context())}
				<-release
				return nil
			},
		}},
	}
	// Runs after the drain, as the trace interceptors do in apid.
	tag := grpc.ChainStreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		return h(srv, &valueStream{ServerStream: ss, ctx: context.WithValue(ss.Context(), workValueKey{}, "span")})
	})
	drain := wire.NewStreamDrain()
	srv := grpc.NewServer(drain.ServerOption(), tag)
	srv.RegisterService(&desc, nil)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	t.Cleanup(func() { close(release) })

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := conn.NewStream(ctx, &desc.Streams[0], "/wiretest.Work/Hold")
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SendMsg(&emptypb.Empty{}); err != nil {
		t.Fatal(err)
	}
	var c contexts
	select {
	case c = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never ran")
	}
	if v := c.work.Value(workValueKey{}); v != "span" {
		t.Fatalf("work context value = %v, want the stream context's", v)
	}

	drain.Begin()
	select {
	case <-c.stream.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the drain did not cancel the stream context")
	}
	if err := c.work.Err(); err != nil {
		t.Fatalf("the drain cancelled the work context: %v", err)
	}

	cancel()
	select {
	case <-c.work.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the work context outlived the peer")
	}
}

// Outside a drained stream the work context is the context itself.
func TestStreamWorkContextWithoutDrain(t *testing.T) {
	ctx := context.WithValue(context.Background(), workValueKey{}, "x")
	if wire.StreamWorkContext(ctx) != ctx {
		t.Fatal("StreamWorkContext changed a context that no drain wraps")
	}
}

type valueStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *valueStream) Context() context.Context { return s.ctx }
