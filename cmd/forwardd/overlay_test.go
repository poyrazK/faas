package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/forwardd"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/wire"
)

// The overlay listener completes mTLS with forwardd's feature leaf (its CN
// the node's name, its SAN forwardd.faas) and serves a gateway leaf; a
// fleet leaf of another daemon fails the handshake (connection-survival
// ADR §6).
func TestOverlayServesGatewaysOnly(t *testing.T) {
	ca := t.TempDir()
	caCert, caKey, err := pki.EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	node := t.TempDir()
	if _, err := pki.EnsureFeatureLeavesForNode(ca, node, pki.FeatureForwarder, "compute-only", "compute-3.faas"); err != nil {
		t.Fatal(err)
	}
	server := pki.FeatureRoles(pki.FeatureForwarder, "compute-only")[0]
	certPath, keyPath := pki.LeafPaths(node, server)
	caPath, _ := pki.CARoot(ca)

	addr := freeLoopbackAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	impl := forwardd.New(t.TempDir(), slog.New(slog.DiscardHandler), nil)
	srv, lis, err := overlayServer(ctx, Config{ListenAddr: "tcp://" + addr, TLSCertPath: certPath, TLSKeyPath: keyPath, TLSCAPath: caPath}, impl, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	dial := func(role pki.Role) error {
		clients := t.TempDir()
		if err := pki.EnsureLeaf(clients, role, caCert, caKey, false); err != nil {
			t.Fatal(err)
		}
		cert, key := pki.LeafPaths(clients, role)
		tlsCfg, err := wire.LoadClientTLSConfig(cert, key, caPath)
		if err != nil {
			t.Fatal(err)
		}
		tlsCfg.ServerName = pki.ForwarddServerName
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		stream, err := forwardpb.NewForwarderClient(conn).ForwardUDPStream(t.Context())
		if err != nil {
			return err
		}
		if err := stream.Send(&vmmdpb.ForwardUDPRequest{Frame: &vmmdpb.ForwardUDPRequest_Init{Init: &vmmdpb.ForwardUDPRequestInit{Instance: "i1", WakeId: "w1", Port: 53}}}); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		_, err = stream.Recv()
		return err
	}
	gateway := pki.Role{CommonName: "gatewayd.faas", Kind: pki.KindClient, Directory: "gatewayd", Filename: "vmmd-client", AltNames: pki.ProductionSANs("gatewayd.faas")}
	// Admitted: the registry has no bridge for the wake, so the handler runs
	// and answers NotFound.
	if err := dial(gateway); status.Code(err) != codes.NotFound {
		t.Fatalf("gateway: %v, want NotFound from the handler", err)
	}
	builder := pki.Role{CommonName: "builderd.faas", Kind: pki.KindClient, Directory: "builderd", Filename: "vmmd-client", AltNames: pki.ProductionSANs("builderd.faas")}
	if err := dial(builder); err == nil || status.Code(err) == codes.NotFound {
		t.Fatalf("builderd reached the handler: %v", err)
	}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}
