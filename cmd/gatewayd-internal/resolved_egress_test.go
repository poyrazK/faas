// adr: 373 — DNS-gated egress hook to the local vmmd; 20261026150000 — bound database ports.
package main

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type recordingResolvedEgressClient struct {
	identity *vmmdpb.ResolveServiceCallerResponse
	req      *vmmdpb.AllowResolvedEgressRequest
	err      error
	refused  bool
}

func (c *recordingResolvedEgressClient) AllowResolvedEgress(_ context.Context, in *vmmdpb.AllowResolvedEgressRequest, _ ...grpc.CallOption) (*vmmdpb.AllowResolvedEgressAck, error) {
	c.req = in
	return &vmmdpb.AllowResolvedEgressAck{Matched: !c.refused}, c.err
}

func TestAllowResolvedEgressRequest(t *testing.T) {
	cli := &recordingResolvedEgressClient{}
	addrs := []netip.Addr{netip.MustParseAddr("198.51.100.10"), netip.MustParseAddr("2001:db8::1")}
	if err := allowResolvedEgress(context.Background(), cli, "10.100.0.7", "example.com", resolvedEgressOwner{instance: "instance", generation: "generation"}, addrs, 90*time.Second, 0); err != nil {
		t.Fatal(err)
	}
	if cli.req.GetInstanceId() != "instance" || cli.req.GetNetworkGeneration() != "generation" || cli.req.GetSourceIp() != "10.100.0.7" || cli.req.GetTtlSeconds() != 90 || len(cli.req.GetAddresses()) != 2 ||
		cli.req.GetAddresses()[1] != "2001:db8::1" {
		t.Fatalf("request = %+v", cli.req)
	}
	// A database answer carries its name and port, which a contained branch
	// instance matches against its own databases (ADR-20261031193635).
	if err := allowResolvedEgress(context.Background(), cli, "10.100.0.7", "ep-branch.eu.neon.tech", resolvedEgressOwner{instance: "instance", generation: "generation"}, addrs, time.Minute, 5432); err != nil {
		t.Fatal(err)
	}
	if cli.req.GetName() != "ep-branch.eu.neon.tech" || cli.req.GetDatabasePort() != 5432 {
		t.Fatalf("database request = %+v", cli.req)
	}
	cli.err = status.Error(codes.Unimplemented, "old vmmd")
	if err := allowResolvedEgress(context.Background(), cli, "10.100.0.7", "example.com", resolvedEgressOwner{instance: "instance", generation: "generation"}, addrs, time.Minute, 0); err != nil {
		t.Fatalf("an older vmmd must not be an error: %v", err)
	}
	cli.err = errors.New("unavailable")
	if err := allowResolvedEgress(context.Background(), cli, "10.100.0.7", "example.com", resolvedEgressOwner{instance: "instance", generation: "generation"}, addrs, time.Minute, 0); err == nil {
		t.Fatal("a real failure must surface")
	}
	// rc.324: vmmd refused every builder's grants and nothing said so.
	cli.err, cli.refused = nil, true
	if err := allowResolvedEgress(context.Background(), cli, "10.100.0.7", "example.com", resolvedEgressOwner{instance: "instance", generation: "generation"}, addrs, time.Minute, 0); !errors.Is(err, errResolvedEgressRefused) {
		t.Fatalf("a refused grant must surface, got %v", err)
	}
}

type namedNodes struct {
	ids   map[string]string
	calls int
}

func (n *namedNodes) ComputeNodeByName(_ context.Context, name string) (state.ComputeNode, error) {
	n.calls++
	id, ok := n.ids[name]
	if !ok {
		return state.ComputeNode{}, state.ErrNotFound
	}
	return state.ComputeNode{ID: id, Name: name}, nil
}

type vmmdByID struct {
	clients map[string]*recordingResolvedEgressClient
	asked   []string
}

type resolvedEgressVmmd struct {
	vmmdpb.VmmdClient
	rec *recordingResolvedEgressClient
}

func (v resolvedEgressVmmd) AllowResolvedEgress(ctx context.Context, in *vmmdpb.AllowResolvedEgressRequest, opts ...grpc.CallOption) (*vmmdpb.AllowResolvedEgressAck, error) {
	return v.rec.AllowResolvedEgress(ctx, in, opts...)
}

func (v resolvedEgressVmmd) ResolveServiceCaller(_ context.Context, req *vmmdpb.ResolveServiceCallerRequest, _ ...grpc.CallOption) (*vmmdpb.ResolveServiceCallerResponse, error) {
	if v.rec.identity != nil {
		return v.rec.identity, nil
	}
	app := "app-bound"
	if req.GetSourceIp() == "10.100.0.3" {
		app = "app-other"
	}
	return &vmmdpb.ResolveServiceCallerResponse{Matched: true, InstanceId: "instance", NetworkGeneration: "generation", AppId: app}, nil
}

func finishResolvedQuery(prepare gateway.ResolvedEgressPreparation, ctx context.Context, remote, name string, addrs []netip.Addr, ttl time.Duration) error {
	hook, _, err := prepare(ctx, remote, name)
	if err != nil {
		return err
	}
	return hook(ctx, remote, name, addrs, ttl)
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }

func (v *vmmdByID) ClientFor(_ context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool) {
	v.asked = append(v.asked, nodeID)
	rec, ok := v.clients[nodeID]
	if !ok {
		return nil, nil, false
	}
	return resolvedEgressVmmd{rec: rec}, nopCloser{}, true
}

// The vmmd client cache is keyed by compute_nodes.id, but gatewayd-internal
// knows its node by manifest name. The hook looked the name up as an id, so
// on production-us every guest DNS answer failed with "local vmmd fsn-2.faas
// unavailable" and DNS-gated egress dropped every guest connection.
func TestResolvedEgressHookUsesTheLocalNodeID(t *testing.T) {
	const name, id = "fsn-2.faas", "da3fb5d2-b517-47cb-921f-b4212378a35d"
	nodes := &namedNodes{ids: map[string]string{name: id}}
	rec := &recordingResolvedEgressClient{}
	clients := &vmmdByID{clients: map[string]*recordingResolvedEgressClient{id: rec}}
	local := newLocalNodeID(nodes, name)
	hook := newResolvedEgressHook(clients, local, nil)
	addrs := []netip.Addr{netip.MustParseAddr("104.20.22.46")}

	for i := 0; i < 3; i++ {
		if err := finishResolvedQuery(hook, context.Background(), "10.100.0.2:9186", "api.example.com", addrs, time.Minute); err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
	}
	for _, asked := range clients.asked {
		if asked != id {
			t.Fatalf("vmmd looked up by %q, want the node id %q", asked, id)
		}
	}
	if nodes.calls != 1 {
		t.Fatalf("name resolved %d times, want it cached after the first query", nodes.calls)
	}
	if rec.req.GetSourceIp() != "10.100.0.2" || len(rec.req.GetAddresses()) != 1 {
		t.Fatalf("request = %+v", rec.req)
	}

	// A missing client marks the id for a re-resolve, so a re-registered
	// node is picked up; it runs in the background while the cached id
	// keeps answering, so DNS answers never wait on the control plane.
	delete(clients.clients, id)
	if err := finishResolvedQuery(hook, context.Background(), "10.100.0.2:1", "api.example.com", addrs, time.Minute); err == nil {
		t.Fatal("an unavailable local vmmd must surface")
	}
	clients.clients[id] = rec
	if err := finishResolvedQuery(hook, context.Background(), "10.100.0.2:1", "api.example.com", addrs, time.Minute); err != nil {
		t.Fatal(err)
	}
	local.mu.Lock()
	done := local.recheckDone
	local.mu.Unlock()
	if done == nil {
		t.Fatal("no re-resolve started after the miss")
	}
	<-done
	if nodes.calls != 2 {
		t.Fatalf("name resolved %d times after a miss, want 2", nodes.calls)
	}

	unknown := newResolvedEgressHook(clients, newLocalNodeID(nodes, "fsn-9.faas"), nil)
	if err := finishResolvedQuery(unknown, context.Background(), "10.100.0.2:1", "api.example.com", addrs, time.Minute); err == nil {
		t.Fatal("an unregistered node name must surface")
	}
}

type egressEndpoints struct {
	rows  []state.ManagedPostgresEgressEndpoint
	err   error
	reads int
}

func (e *egressEndpoints) ManagedPostgresEgressEndpoints(context.Context) ([]state.ManagedPostgresEgressEndpoint, error) {
	e.reads++
	return e.rows, e.err
}

// ADR-20261026150000: a bound database's name carries its port for the bound
// app captured before resolution. Every query captures its runtime owner.
func TestResolvedEgressHookOpensBoundDatabasePorts(t *testing.T) {
	const name, id = "fsn-2.faas", "da3fb5d2-b517-47cb-921f-b4212378a35d"
	rec := &recordingResolvedEgressClient{}
	clients := &vmmdByID{clients: map[string]*recordingResolvedEgressClient{id: rec}}
	endpoints := &egressEndpoints{rows: []state.ManagedPostgresEgressEndpoint{{AppID: "app-bound", Host: "ep-1-pooler.example.com", Port: 5432}}}
	index := newDatabaseEgressIndex(endpoints)
	clock := time.Unix(1000, 0)
	index.now = func() time.Time { return clock }
	hook := newResolvedEgressHook(clients, newLocalNodeID(&namedNodes{ids: map[string]string{name: id}}, name), index)
	addrs := []netip.Addr{netip.MustParseAddr("198.51.100.20")}
	for _, tc := range []struct {
		remote, name string
		port         uint32
	}{
		{"10.100.0.2:1", "ep-1-pooler.example.com", 5432},
		{"10.100.0.3:1", "ep-1-pooler.example.com", 0}, // another app's database
		{"10.100.0.2:1", "api.example.com", 0},         // not a database
	} {
		if err := finishResolvedQuery(hook, context.Background(), tc.remote, tc.name, addrs, time.Minute); err != nil {
			t.Fatal(err)
		}
		if rec.req.GetDatabasePort() != tc.port {
			t.Fatalf("%s from %s: database port %d, want %d", tc.name, tc.remote, rec.req.GetDatabasePort(), tc.port)
		}
	}
	if endpoints.reads != 1 {
		t.Fatalf("index reads %d (want 1)", endpoints.reads)
	}
	// A failed refresh keeps the previous index until the next interval.
	clock = clock.Add(databaseEgressIndexRefresh)
	endpoints.err = errors.New("database down")
	if got := index.lookup(context.Background(), "ep-1-pooler.example.com"); got["app-bound"] != 5432 || endpoints.reads != 2 {
		t.Fatalf("lookup after a failed refresh = %v (reads %d)", got, endpoints.reads)
	}
	index.lookup(context.Background(), "ep-1-pooler.example.com")
	if endpoints.reads != 2 {
		t.Fatal("a failed refresh must back off until the next interval")
	}
}

func TestResolvedEgressQueryRetainsOriginalOwner(t *testing.T) {
	rec := &recordingResolvedEgressClient{identity: &vmmdpb.ResolveServiceCallerResponse{
		Matched: true, InstanceId: "old-instance", NetworkGeneration: "old-generation", AppId: "old-app",
	}}
	clients := &vmmdByID{clients: map[string]*recordingResolvedEgressClient{"node-id": rec}}
	local := newLocalNodeID(&namedNodes{ids: map[string]string{"node-name": "node-id"}}, "node-name")
	index := newDatabaseEgressIndex(&egressEndpoints{rows: []state.ManagedPostgresEgressEndpoint{
		{AppID: "old-app", Host: "db.example.com", Port: 5432},
		{AppID: "new-app", Host: "db.example.com", Port: 6543},
	}})
	prepare := newResolvedEgressHook(clients, local, index)
	finish, ipv6, err := prepare(t.Context(), "10.100.0.2:1234", "db.example.com")
	if err != nil || ipv6 {
		t.Fatal(ipv6, err)
	}
	// Reuse the same response object as well as the address: capture must copy it.
	rec.identity.InstanceId = "new-instance"
	rec.identity.NetworkGeneration = "new-generation"
	rec.identity.AppId = "new-app"
	if err := finish(t.Context(), "10.100.0.2:1234", "db.example.com", []netip.Addr{netip.MustParseAddr("198.51.100.10")}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if rec.req.GetInstanceId() != "old-instance" || rec.req.GetNetworkGeneration() != "old-generation" || rec.req.GetDatabasePort() != 5432 || len(clients.asked) != 2 {
		t.Fatalf("DNS completion changed owners: %v, lookups=%v", rec.req, clients.asked)
	}
}

func TestResolvedEgressRejectsMissingOwnershipProof(t *testing.T) {
	for _, identity := range []*vmmdpb.ResolveServiceCallerResponse{
		{}, {Matched: true, InstanceId: "legacy"}, {Matched: true, NetworkGeneration: "generation"},
	} {
		rec := &recordingResolvedEgressClient{identity: identity}
		clients := &vmmdByID{clients: map[string]*recordingResolvedEgressClient{"node-id": rec}}
		prepare := newResolvedEgressHook(clients, newLocalNodeID(&namedNodes{ids: map[string]string{"node": "node-id"}}, "node"), nil)
		if finish, _, err := prepare(t.Context(), "10.100.0.2:1", "example.com"); err == nil || finish != nil || rec.req != nil {
			t.Fatalf("unfenced source authorized: finish=%v err=%v", finish != nil, err)
		}
	}
}

// fencedVmmd grants only to the current owner, as vmmd does, and has a new
// owner from the first grant on.
type fencedVmmd struct {
	vmmdpb.VmmdClient
	owner, next *vmmdpb.ResolveServiceCallerResponse
	grants      int
	granted     *vmmdpb.AllowResolvedEgressRequest
}

func (v *fencedVmmd) ClientFor(context.Context, string) (vmmdpb.VmmdClient, io.Closer, bool) {
	return v, nopCloser{}, true
}

func (v *fencedVmmd) ResolveServiceCaller(context.Context, *vmmdpb.ResolveServiceCallerRequest, ...grpc.CallOption) (*vmmdpb.ResolveServiceCallerResponse, error) {
	return v.owner, nil
}

func (v *fencedVmmd) AllowResolvedEgress(_ context.Context, in *vmmdpb.AllowResolvedEgressRequest, _ ...grpc.CallOption) (*vmmdpb.AllowResolvedEgressAck, error) {
	v.grants++
	v.owner = v.next
	if in.GetInstanceId() != v.owner.GetInstanceId() || in.GetNetworkGeneration() != v.owner.GetNetworkGeneration() {
		return &vmmdpb.AllowResolvedEgressAck{}, nil
	}
	v.granted = in
	return &vmmdpb.AllowResolvedEgressAck{Matched: true}, nil
}

// A vmmd restart gives a surviving guest a new network generation. An answer
// that was looked up across it is still opened for that guest, and for no other.
func TestResolvedEgressGrantFollowsItsGuestAcrossAVmmdRestart(t *testing.T) {
	owner := func(instance, generation, app string) *vmmdpb.ResolveServiceCallerResponse {
		return &vmmdpb.ResolveServiceCallerResponse{Matched: true, InstanceId: instance, NetworkGeneration: generation, AppId: app}
	}
	for _, tc := range []struct {
		name   string
		next   *vmmdpb.ResolveServiceCallerResponse
		opened bool
		grants int
	}{
		{"same guest, new generation", owner("a", "g2", "app"), true, 2},
		{"address went to another guest", owner("b", "g2", "app"), false, 1},
		{"another app", owner("a", "g2", "other"), false, 1},
		{"guest is gone", &vmmdpb.ResolveServiceCallerResponse{}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vmmd := &fencedVmmd{owner: owner("a", "g1", "app"), next: tc.next}
			hook := newResolvedEgressHook(vmmd, newLocalNodeID(&namedNodes{ids: map[string]string{"node": "id"}}, "node"), nil)
			err := finishResolvedQuery(hook, t.Context(), "10.100.0.2:1", "api.example.com", []netip.Addr{netip.MustParseAddr("198.51.100.10")}, time.Minute)
			if tc.opened != (err == nil) || !tc.opened && !errors.Is(err, errResolvedEgressRefused) {
				t.Fatalf("grant = %v, want opened %v", err, tc.opened)
			}
			if vmmd.grants != tc.grants || (vmmd.granted != nil) != tc.opened {
				t.Fatalf("%d grants (want %d), granted %v", vmmd.grants, tc.grants, vmmd.granted)
			}
		})
	}
}
