package apidgrpc_test

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
)

// fakeTenantLinkServer answers every tenant with a link. echo false is an
// apid that predates the features field.
type fakeTenantLinkServer struct {
	apidpb.UnimplementedAuthServer
	echo bool
}

func (f fakeTenantLinkServer) PlatformTenantUpgradeLink(_ context.Context, req *apidpb.PlatformTenantUpgradeLinkRequest) (*apidpb.ConsumerUpgradeLinkResponse, error) {
	resp := &apidpb.ConsumerUpgradeLinkResponse{Url: "https://plans.example", ExpiresAtUnixMs: time.Now().Add(time.Hour).UnixMilli()}
	if f.echo {
		resp.CheckedFeatures = req.GetFeatures()
	}
	return resp, nil
}

// adr: 20261221215854 — an apid that does not echo the features did not
// check them, so its link is not used for a feature refusal.
func TestTenantFeatureUpgradeLinkNeedsEcho(t *testing.T) {
	for name, echo := range map[string]bool{"checked": true, "older apid": false} {
		t.Run(name, func(t *testing.T) {
			lis := bufconn.Listen(1 << 20)
			srv := grpc.NewServer()
			apidpb.RegisterAuthServer(srv, fakeTenantLinkServer{echo: echo})
			go func() { _ = srv.Serve(lis) }()
			t.Cleanup(srv.Stop)
			conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			links := apidgrpc.TenantUpgradeLinks{Auth: apidgrpc.NewAuthClient(conn)}
			link, _, err := links.TenantFeatureUpgradeLink(t.Context(), "acct", "tenant", []string{"exports"})
			if err != nil || (link != "") != echo {
				t.Errorf("feature link = %q, %v; want one: %t", link, err, echo)
			}
			if link, _, err := links.TenantUpgradeLink(t.Context(), "acct", "tenant"); err != nil || link == "" {
				t.Errorf("plan link = %q, %v", link, err)
			}
		})
	}
}
