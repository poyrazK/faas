package wire_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// reportServiceDesc is a client-streaming RPC shaped like schedd's
// ReportCapacity: the peer sends reports now and then and keeps the stream
// open in between.
var reportServiceDesc = grpc.ServiceDesc{
	ServiceName: "wiretest.Reports",
	HandlerType: (*any)(nil),
	Streams: []grpc.StreamDesc{{
		StreamName:    "Report",
		ClientStreams: true,
		Handler: func(_ any, ss grpc.ServerStream) error {
			for {
				_, err := wire.RecvUntilDone(ss.Context(), func() (*emptypb.Empty, error) {
					m := new(emptypb.Empty)
					return m, ss.RecvMsg(m)
				})
				if err != nil {
					return err
				}
			}
		},
	}},
}

// The handler returns while its Recv is still blocked on the real gRPC
// stream, and gRPC finishes the stream under it. Run with -race: the late
// RecvMsg and the stream's teardown must not race, and GracefulStop must not
// wait out a grace for the idle peer.
func TestRecvUntilDoneOnAnIdleGRPCStream(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	drain := wire.NewStreamDrain()
	srv := grpc.NewServer(drain.ServerOption())
	srv.RegisterService(&reportServiceDesc, nil)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := conn.NewStream(context.Background(), &reportServiceDesc.Streams[0], "/wiretest.Reports/Report")
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SendMsg(&emptypb.Empty{}); err != nil {
		t.Fatal(err)
	}
	// Give the server time to take the report and block in the next Recv.
	time.Sleep(50 * time.Millisecond)

	drain.Begin()
	stopped := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("GracefulStop still waiting on the idle client stream after the drain began")
	}
	err = stream.RecvMsg(new(emptypb.Empty))
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("stream ended with %v, want Unavailable so the peer reconnects", err)
	}
}
