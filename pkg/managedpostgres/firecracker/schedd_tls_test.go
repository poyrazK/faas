// adr: 1027
package firecracker

import (
	"context"
	"crypto/x509"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/wire"
)

// The internal-PKI renewal replaces apid's certificate on disk and only
// signals apid. A connection to schedd opened after that must present the
// new one, or it fails once the old one expires.
func TestScheddConnectionPresentsTheRenewedCertificate(t *testing.T) {
	root := t.TempDir()
	caCert, caKey, err := pki.EnsureCA(root, false)
	if err != nil {
		t.Fatal(err)
	}
	server := pki.Role{Directory: "schedd", Filename: "server", CommonName: "schedd.faas", Kind: pki.KindServer, AltNames: pki.LocalDevSANs()}
	client := pki.Role{Directory: "apid", Filename: "githubd-client", CommonName: "apid.faas", Kind: pki.KindClient, AltNames: pki.LocalDevSANs()}
	issue := func(role pki.Role) (certPath, keyPath string) {
		if err := pki.EnsureLeaf(root, role, caCert, caKey, true); err != nil {
			t.Fatal(err)
		}
		return pki.LeafPaths(root, role)
	}
	caPath, _ := pki.CARoot(root)
	serverCert, serverKey := issue(server)
	clientCert, clientKey := issue(client)

	presented := make(chan *x509.Certificate, 1)
	serve := func(addr string) (*grpc.Server, string) {
		tlsCfg, err := wire.LoadServerTLSConfig(serverCert, serverKey, caPath)
		if err != nil {
			t.Fatal(err)
		}
		lis, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(tlsCfg)), grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
			if p, ok := peer.FromContext(stream.Context()); ok {
				presented <- p.AuthInfo.(credentials.TLSInfo).State.PeerCertificates[0]
			}
			return errDescribeOnly
		}))
		go func() { _ = srv.Serve(lis) }()
		t.Cleanup(srv.Stop)
		return srv, lis.Addr().String()
	}
	srv, addr := serve("127.0.0.1:0")

	pool, err := pgxpool.New(t.Context(), "postgres://gregale@127.0.0.1:1/gregale?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	provider, err := newFromBackend(pool, managedpostgres.BackendConfig{
		ID: "native-eu", Driver: Driver, Region: "eu-central", Namespace: "native",
		Settings: map[string]string{"host_suffix": "db.gregale.dev", settingScheddTarget: "tcp://" + addr,
			settingScheddClientCert: clientCert, settingScheddClientKey: clientKey, settingScheddClientCA: caPath},
		SecretEnv: map[string]string{credentialKeySecret: "KEY"},
	}, func(string) string { return strings.Repeat("k", MinCredentialKeyBytes) })
	if err != nil {
		t.Fatal(err)
	}
	// serial is the certificate schedd sees on a call. The first call after a
	// restart can still go out on the closing connection, so it retries.
	serial := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		for {
			_, err := provider.(*Provider).scheduler.GetDatabase(ctx, &scheddpb.DatabaseRef{DatabaseId: uuid.NewString()}, grpc.WaitForReady(true))
			select {
			case cert := <-presented:
				return cert.SerialNumber.String()
			case <-ctx.Done():
				t.Fatalf("schedd saw no call: %v", err)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	reconnect := func() {
		srv.Stop()
		srv, _ = serve(addr)
	}

	first := serial()
	issue(client)
	reconnect()
	renewed := serial()
	if renewed == first {
		t.Fatal("reconnected with the certificate apid started with, not the renewed one")
	}

	// A certificate that cannot be read keeps the last one in use.
	if err := os.Remove(clientCert); err != nil {
		t.Fatal(err)
	}
	reconnect()
	if got := serial(); got != renewed {
		t.Fatalf("with an unreadable certificate, presented %s, want the last good one %s", got, renewed)
	}
}
