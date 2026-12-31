package wire_test

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/wire"
)

// A node that accepts connections and never answers is given up on after
// NodeConnectTimeout, not gRPC's 20 seconds.
func TestDialNodeGivesUpOnASilentNode(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	conn, err := wire.DialNode(context.Background(), "tcp://"+ln.Addr().String(), &tls.Config{ServerName: "node", MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	begun := time.Now()
	_, err = grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if took := time.Since(begun); status.Code(err) != codes.Unavailable || took > wire.NodeConnectTimeout+3*time.Second {
		t.Fatalf("the call ended with %v after %s", err, took)
	}
}

func TestDialNodeNeedsTLS(t *testing.T) {
	if _, err := wire.DialNode(context.Background(), "tcp://127.0.0.1:1", nil); err == nil {
		t.Fatal("a node was dialed without TLS")
	}
}
