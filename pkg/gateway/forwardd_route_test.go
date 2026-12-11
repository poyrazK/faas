// adr: 20261017 connection survival §1, P2 slice 7a (prefer forwardd, per-forward fallback to vmmd)
package gateway

import (
	"context"
	"net"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	forwardpb "github.com/onebox-faas/faas/api/proto/onebox/faas/forward/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
)

// routeFake answers ForwardTCPStream: refuse, when set, before any header;
// otherwise it sends headers and echoes the init's instance in a response
// init's error field so the test sees which daemon carried the stream.
type routeFake struct {
	name   string
	refuse error
	mu     sync.Mutex
	inits  []*vmmdpb.ForwardTCPRequestInit
}

func (f *routeFake) serve(stream grpc.BidiStreamingServer[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse]) error {
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.inits = append(f.inits, frame.GetInit())
	f.mu.Unlock()
	if f.refuse != nil {
		return f.refuse
	}
	if err := stream.SendHeader(metadata.Pairs("faas-forward-route", f.name)); err != nil {
		return err
	}
	return stream.Send(&vmmdpb.ForwardTCPResponse{Frame: &vmmdpb.ForwardTCPResponse_Init{Init: &vmmdpb.ForwardTCPResponseInit{Error: f.name}}})
}

func (f *routeFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.inits)
}

type fakeForwarder struct {
	forwardpb.UnimplementedForwarderServer
	*routeFake
}

func (f fakeForwarder) ForwardTCPStream(s grpc.BidiStreamingServer[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse]) error {
	return f.serve(s)
}

type fakeRouteVmmd struct {
	vmmdpb.UnimplementedVmmdServer
	*routeFake
}

func (f fakeRouteVmmd) ForwardTCPStream(s grpc.BidiStreamingServer[vmmdpb.ForwardTCPRequest, vmmdpb.ForwardTCPResponse]) error {
	return f.serve(s)
}

func bufConn(t *testing.T, register func(*grpc.Server)) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1 << 16)
	srv := grpc.NewServer()
	register(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestForwarddClientRoutes(t *testing.T) {
	frozen := grpcerr.ToStatus(api.NewProblem(503, api.CodeInstanceFrozen, "Instance frozen", "frozen"))
	cases := []struct {
		name       string
		routed     bool
		refuse     error
		wantRoute  string // daemon whose name comes back
		wantErr    codes.Code
		wantFwd    int
		wantVmmd   int
		wantMetric [3]string // route, reason; empty route skips
	}{
		{name: "forwardd carries", routed: true, wantRoute: "forwardd", wantFwd: 1, wantMetric: [3]string{forwardRouteForwardd, routeReasonServed}},
		{name: "not found falls back", routed: true, refuse: status.Error(codes.NotFound, "no bridge"), wantRoute: "vmmd", wantFwd: 1, wantVmmd: 1, wantMetric: [3]string{forwardRouteVmmd, codes.NotFound.String()}},
		{name: "unavailable falls back", routed: true, refuse: status.Error(codes.Unavailable, "registry"), wantRoute: "vmmd", wantFwd: 1, wantVmmd: 1, wantMetric: [3]string{forwardRouteVmmd, codes.Unavailable.String()}},
		{name: "sealed headers fall back", routed: true, refuse: status.Error(codes.FailedPrecondition, "sealed"), wantRoute: "vmmd", wantFwd: 1, wantVmmd: 1, wantMetric: [3]string{forwardRouteVmmd, codes.FailedPrecondition.String()}},
		{name: "frozen passes through", routed: true, refuse: frozen, wantErr: codes.Unavailable, wantFwd: 1},
		{name: "unrouted goes to vmmd", wantRoute: "vmmd", wantVmmd: 1, wantMetric: [3]string{forwardRouteVmmd, routeReasonIneligible}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fwd := &routeFake{name: "forwardd", refuse: tc.refuse}
			vmmd := &routeFake{name: "vmmd"}
			fconn := bufConn(t, func(s *grpc.Server) { forwardpb.RegisterForwarderServer(s, fakeForwarder{routeFake: fwd}) })
			vconn := bufConn(t, func(s *grpc.Server) { vmmdpb.RegisterVmmdServer(s, fakeRouteVmmd{routeFake: vmmd}) })
			routes := NewForwardRouteMetric()
			cli := forwarddClient{VmmdClient: vmmdpb.NewVmmdClient(vconn), fwd: forwardpb.NewForwarderClient(fconn), node: "n1", routes: routes}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.routed {
				ctx = withForwarddRoute(ctx, "wake-1", false)
			}
			stream, err := cli.ForwardTCPStream(ctx)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			init := &vmmdpb.ForwardTCPRequestInit{Instance: "i1", Port: 8080, WakeId: "wake-1"}
			err = stream.Send(&vmmdpb.ForwardTCPRequest{Frame: &vmmdpb.ForwardTCPRequest_Init{Init: init}})
			if tc.wantErr != codes.OK {
				if status.Code(err) != tc.wantErr || !instanceFrozenRefusal(err) {
					t.Fatalf("send = %v, want frozen %s", err, tc.wantErr)
				}
			} else {
				if err != nil {
					t.Fatalf("send: %v", err)
				}
				resp, err := stream.Recv()
				if err != nil {
					t.Fatalf("recv: %v", err)
				}
				if got := resp.GetInit().GetError(); got != tc.wantRoute {
					t.Fatalf("carried by %q, want %q", got, tc.wantRoute)
				}
			}
			if fwd.count() != tc.wantFwd || vmmd.count() != tc.wantVmmd {
				t.Fatalf("inits forwardd=%d vmmd=%d, want %d and %d", fwd.count(), vmmd.count(), tc.wantFwd, tc.wantVmmd)
			}
			if tc.wantVmmd > 0 && vmmd.inits[0].GetInstance() != "i1" {
				t.Fatalf("vmmd init = %v, want the resent init", vmmd.inits[0])
			}
			if tc.wantMetric[0] != "" {
				if got := testutil.ToFloat64(routes.WithLabelValues(tc.wantMetric[0], tc.wantMetric[1])); got != 1 {
					t.Fatalf("gateway_forward_route_total{%s,%s} = %v, want 1", tc.wantMetric[0], tc.wantMetric[1], got)
				}
			}
		})
	}
}

// A node's client prefers forwardd only when the node has a forwardd
// connection; a failed forwardd dial leaves the node on vmmd alone.
func TestNodeClientCacheForwarders(t *testing.T) {
	vconn := bufConn(t, func(s *grpc.Server) { vmmdpb.RegisterVmmdServer(s, fakeRouteVmmd{routeFake: &routeFake{name: "vmmd"}}) })
	fconn := bufConn(t, func(s *grpc.Server) {
		forwardpb.RegisterForwarderServer(s, fakeForwarder{routeFake: &routeFake{name: "forwardd"}})
	})
	targets := map[string]string{"with": "tcp://fwd:50054", "dialfail": "tcp://bad:50054"}
	cache := NewNodeClientCache(nil, nil).WithForwarders(
		func(_ context.Context, node string) (string, string, bool) {
			target, ok := targets[node]
			return target, node, ok
		},
		func(_ context.Context, target, _ string) (*grpc.ClientConn, error) {
			if target == "tcp://bad:50054" {
				return nil, status.Error(codes.Unavailable, "refused")
			}
			return fconn, nil
		}, nil)
	for node, want := range map[string]bool{"with": true, "dialfail": false, "without": false} {
		entry := &nodeConn{conn: vconn, fwd: cache.dialForwarder(context.Background(), node)}
		if _, got := cache.client(node, entry).(forwarddClient); got != want {
			t.Errorf("node %s prefers forwardd = %v, want %v", node, got, want)
		}
	}
}

func TestWithForwarddRouteNeedsWake(t *testing.T) {
	if forwarddRouted(withForwarddRoute(context.Background(), "", false)) {
		t.Fatal("a forward without a wake must not prefer forwardd")
	}
	if forwarddRouted(withForwarddRoute(context.Background(), "w", true)) {
		t.Fatal("a forward with sealed edge headers must not prefer forwardd")
	}
	if !forwarddRouted(withForwarddRoute(context.Background(), "w", false)) {
		t.Fatal("a forward naming its wake should prefer forwardd")
	}
	if got := routingWake(Target{WakeID: "a", routingWakeID: "b"}); got != "b" {
		t.Fatalf("routingWake = %q, want the routing lifetime", got)
	}
}
