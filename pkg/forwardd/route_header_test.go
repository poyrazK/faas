package forwardd_test

import (
	"io"
	"net"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/forwardd"
)

// forwardd sends its route header once it has the bridge, and refuses
// without one, so a gateway may still resend the init to vmmd (slice 7).
func TestForwardRouteHeaderOnlyOnceBridged(t *testing.T) {
	f := newFixture(t)
	port := tcpGuest(t, func(c net.Conn) { _, _ = io.Copy(io.Discard, c) })
	stream, init := openTCP(t, f, wakeID, port)
	if init.GetError() != "" {
		t.Fatalf("init error: %s", init.GetError())
	}
	md, err := stream.Header()
	if err != nil || len(md.Get(forwardd.RouteHeader)) != 1 || md.Get(forwardd.RouteHeader)[0] != "forwardd" {
		t.Fatalf("header = %v, %v; want %s: forwardd", md, err, forwardd.RouteHeader)
	}
	_ = stream.CloseSend()

	refused, err := f.client.ForwardTCPStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := refused.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_Init{Init: &vmmdpb.ForwardTCPRequestInit{
		Instance: instance, WakeId: "w-old", Port: port,
	}}}); err != nil {
		t.Fatal(err)
	}
	// Ended without headers: nil metadata, and the status from Recv.
	if md, err := refused.Header(); md != nil || err != nil {
		t.Fatalf("refusal header = %v, %v; want none", md, err)
	}
	if _, err := refused.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("refusal status %v, want NotFound", err)
	}
}
