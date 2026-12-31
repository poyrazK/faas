package gateway

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/wire"
)

// A forward to a machine that does not answer waits for one connect attempt:
// forwardd's and vmmd's connections are tried together, and vmmd's once.
func TestForwardToASilentMachineWaitsOnce(t *testing.T) {
	silent := func() *grpc.ClientConn {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		conn, err := wire.DialNode(context.Background(), "tcp://"+ln.Addr().String(), &tls.Config{ServerName: "node", MinVersion: tls.VersionTLS13})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	fwd, vmmd := silent(), silent()
	c := forwarddClient{fwd: forwardpb.NewForwarderClient(fwd), fwdConn: fwd, vmmdConn: vmmd, node: "node-1",
		VmmdClient: restartHoldClient{VmmdClient: vmmdpb.NewVmmdClient(vmmd), conn: vmmd, node: "node-1", notices: &restartNotices{store: &noticeTable{}, now: time.Now}}}
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), forwarddRouteKey{}, true), 30*time.Second)
	defer cancel()
	begun := time.Now()
	_, err := c.ForwardHTTPStream(ctx)
	if took := time.Since(begun); status.Code(err) != codes.Unavailable || took > wire.NodeConnectTimeout+3*time.Second {
		t.Fatalf("the forward ended with %v after %s", err, took)
	}
}
