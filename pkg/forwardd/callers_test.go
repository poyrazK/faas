package forwardd_test

// adr: 20261017 connection survival, §6 mTLS between gateway and forwardd

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/forwardd"
)

type ctxStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s ctxStream) Context() context.Context { return s.ctx }

func tlsPeer(cn string) context.Context {
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: cn}}
	info := credentials.TLSInfo{State: tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{leaf}}}}
	return peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{}, AuthInfo: info})
}

// The overlay serves the gateways and schedd only; any other leaf the fleet
// CA signed, and a stream without a verified certificate, is refused before
// the handler runs.
func TestCallerPolicy(t *testing.T) {
	policy := forwardd.CallerPolicy()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want codes.Code
	}{
		{"gateway", tlsPeer("gatewayd.faas"), codes.OK},
		{"gateway, earlier name", tlsPeer("gatewayd-internal.faas"), codes.OK},
		{"schedd smoke test", tlsPeer("schedd.faas"), codes.OK},
		{"a compute node's vmmd", tlsPeer("compute-3.faas"), codes.PermissionDenied},
		{"builderd", tlsPeer("builderd.faas"), codes.PermissionDenied},
		{"no certificate", peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{}}), codes.PermissionDenied},
	} {
		ran := false
		err := policy(nil, ctxStream{ctx: tc.ctx}, &grpc.StreamServerInfo{FullMethod: "/onebox.faas.forward.v1.Forwarder/ForwardTCPStream"},
			func(any, grpc.ServerStream) error { ran = true; return nil })
		if got := status.Code(err); got != tc.want || ran != (tc.want == codes.OK) {
			t.Errorf("%s: code %v ran %v, want %v", tc.name, got, ran, tc.want)
		}
	}
}
