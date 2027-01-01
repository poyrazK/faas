// adr: 20261027090013 item 17 — a live session's public TCP port is bound
// by tcpd and carried to the guest port with half-close; a paused, starting
// or ended session, or a port no longer exposed, is refused without a dial
// (public TCP never resumes a session); a session takes at most
// SandboxTCPConnsPerSession connections per gateway.
package sandboxtcp_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/ingressroute"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tcpd"
)

const sandboxID = "0b9a3c0e-6c39-4a57-9d0f-1f3f0c2d9a11"

type fakeStore struct {
	mu        sync.Mutex
	listeners []agentstore.SandboxTCPListener
	route     agentstore.SandboxPreviewRoute
	routeErr  error
	// reads counts listener reads; gate, when set, holds each until closed.
	reads atomic.Int32
	gate  chan struct{}
}

func (f *fakeStore) SandboxTCPListeners(context.Context) ([]agentstore.SandboxTCPListener, error) {
	f.reads.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentstore.SandboxTCPListener(nil), f.listeners...), nil
}

func (f *fakeStore) PreviewRoute(context.Context, string) (agentstore.SandboxPreviewRoute, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.route, f.routeErr
}

type nodes struct{}

func (nodes) ClientFor(context.Context, string) (vmmdpb.VmmdClient, io.Closer, bool) {
	return nil, io.NopCloser(nil), true
}

// echo is the guest port: it echoes until the client half-closes, then
// writes "bye" and closes.
func echo(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
				_, _ = c.Write([]byte("bye"))
			}()
		}
	}()
	return ln.Addr().String()
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestPublicPortCarriesToGuest(t *testing.T) {
	guest := echo(t)
	public := freePort(t)
	store := &fakeStore{
		listeners: []agentstore.SandboxTCPListener{{SandboxID: sandboxID, AccountID: "acct", Port: 5432, PublicPort: public}},
		route: agentstore.SandboxPreviewRoute{AccountID: "acct", Plan: string(api.PlanPro), State: agentstore.SandboxReady, NodeID: "node-1", InstanceID: "inst-1",
			Ports: map[int]string{5432: agentstore.SandboxPortPrivate}, TCPPorts: map[int]int{5432: public}},
	}
	var dials atomic.Int32
	fwd := &sandboxtcp.Forwarder{Nodes: nodes{}, Dial: func(_ context.Context, _ vmmdpb.VmmdClient, instance, id string, port int, _ func()) (net.Conn, error) {
		dials.Add(1)
		if instance != "inst-1" || id != sandboxID || port != 5432 {
			t.Errorf("dial %s %s %d", instance, id, port)
		}
		return net.Dial("tcp", guest)
	}}
	listeners := &sandboxtcp.Listeners{Store: store}
	ready := make(chan struct{})
	sup := &tcpd.Supervisor{BindHost: "127.0.0.1", Source: listeners, Routes: listeners, Targets: &sandboxtcp.Targets{Store: store},
		Forwarder: fwd, RefreshInterval: 50 * time.Millisecond, OnReady: func() { close(ready) }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("supervisor stopped: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor never became ready")
	}

	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(public)))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	_ = c.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(c)
	_ = c.Close()
	if err != nil || string(got) != "pingbye" {
		t.Fatalf("read %q, %v; want the echo, then the guest's reply after the half-close", got, err)
	}

	// A paused session is refused without a dial: public TCP never resumes it.
	store.mu.Lock()
	store.route.State = agentstore.SandboxPaused
	store.mu.Unlock()
	time.Sleep(sandboxtcp.CacheTTL + 100*time.Millisecond)
	c, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(public)))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if got, _ := io.ReadAll(c); len(got) != 0 {
		t.Fatalf("a paused session answered %q", got)
	}
	_ = c.Close()
	if n := dials.Load(); n != 1 {
		t.Fatalf("dials = %d, want 1", n)
	}

	// A port given up is unbound on the next refresh.
	store.mu.Lock()
	store.listeners = nil
	store.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(public)))
		if err != nil {
			break
		}
		_ = c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the port stayed bound after it was given up")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Resolve serves the supervisor's snapshot without a store read, and a
// snapshot past SnapshotMaxAge is read once for a burst of connections.
func TestResolveServesTheSnapshot(t *testing.T) {
	store := &fakeStore{listeners: []agentstore.SandboxTCPListener{{SandboxID: sandboxID, AccountID: "acct", Port: 5432, PublicPort: 50001}}}
	now := time.Unix(1_800_000_000, 0)
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	listeners := &sandboxtcp.Listeners{Store: store, Now: func() time.Time { return time.Unix(0, clock.Load()) }}
	if _, err := listeners.ListEnabledTCPListeners(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock.Store(now.Add(sandboxtcp.SnapshotMaxAge - time.Second).UnixNano())
	for range 3 {
		if route, ok, err := listeners.Resolve(context.Background(), 50001); err != nil || !ok || route.AppID != sandboxID {
			t.Fatalf("resolve = %+v %v %v", route, ok, err)
		}
	}
	if n := store.reads.Load(); n != 1 {
		t.Fatalf("store reads = %d, want only the supervisor's", n)
	}

	clock.Store(now.Add(sandboxtcp.SnapshotMaxAge + time.Second).UnixNano())
	store.gate = make(chan struct{})
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok, err := listeners.Resolve(context.Background(), 50001); err != nil || !ok {
				t.Errorf("resolve = %v %v", ok, err)
			}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(store.gate)
	wg.Wait()
	if n := store.reads.Load(); n != 2 {
		t.Fatalf("store reads = %d, want one more for the burst", n)
	}
}

func TestTargetsRefuse(t *testing.T) {
	route := tcpd.Route{AppID: sandboxID, GuestPort: 5432, PublicPort: 50001, ListenerName: "port-5432", Protocol: "tcp"}
	live := agentstore.SandboxPreviewRoute{Plan: string(api.PlanPro), State: agentstore.SandboxReady, NodeID: "n", InstanceID: "i", Ports: map[int]string{5432: "public"},
		TCPPorts: map[int]int{5432: 50001}}
	for _, tc := range []struct {
		name  string
		route agentstore.SandboxPreviewRoute
		err   error
	}{
		{"no session", agentstore.SandboxPreviewRoute{}, agentstore.ErrNotFound},
		{"starting", agentstore.SandboxPreviewRoute{State: agentstore.SandboxStarting, Ports: live.Ports}, nil},
		{"resuming", agentstore.SandboxPreviewRoute{State: agentstore.SandboxResuming, NodeID: "n", InstanceID: "i", Ports: live.Ports}, nil},
		{"closed", agentstore.SandboxPreviewRoute{State: agentstore.SandboxClosed, NodeID: "n", InstanceID: "i", Ports: live.Ports}, nil},
		{"port removed", agentstore.SandboxPreviewRoute{State: agentstore.SandboxReady, NodeID: "n", InstanceID: "i"}, nil},
		// Exposed again without tcp: the preview stays, the public port went
		// back to the pool and may be another session's now.
		{"public port released", agentstore.SandboxPreviewRoute{State: agentstore.SandboxReady, NodeID: "n", InstanceID: "i", Ports: live.Ports}, nil},
		{"public port changed", agentstore.SandboxPreviewRoute{Plan: live.Plan, State: agentstore.SandboxReady, NodeID: "n", InstanceID: "i", Ports: live.Ports,
			TCPPorts: map[int]int{5432: 50002}}, nil},
		// Downgraded to a plan with no public TCP ports: none stays open.
		{"plan without public TCP", agentstore.SandboxPreviewRoute{Plan: string(api.PlanFree), State: agentstore.SandboxReady, NodeID: "n", InstanceID: "i",
			Ports: live.Ports, TCPPorts: live.TCPPorts}, nil},
	} {
		targets := &sandboxtcp.Targets{Store: &fakeStore{route: tc.route, routeErr: tc.err}}
		if _, err := targets.ResolveTarget(context.Background(), route); !errors.Is(err, ingressroute.ErrRefused) {
			t.Errorf("%s: %v, want refused", tc.name, err)
		}
	}
	for _, state := range []string{agentstore.SandboxReady, agentstore.SandboxFrozen} {
		r := live
		r.State = state
		got, err := (&sandboxtcp.Targets{Store: &fakeStore{route: r}}).ResolveTarget(context.Background(), route)
		if err != nil || got != (gateway.Target{AppID: sandboxID, NodeID: "n", InstanceID: "i", Port: 5432}) {
			t.Errorf("%s: %+v, %v", state, got, err)
		}
	}
}

func TestForwarderSessionCap(t *testing.T) {
	t.Run("public", func(t *testing.T) { testForwarderSessionCap(t, 0, api.SandboxTCPConnsPerSession) })
	t.Run("private", func(t *testing.T) {
		testForwarderSessionCap(t, api.SandboxPrivateConnsPerPeer, api.SandboxPrivateConnsPerPeer)
	})
}

func testForwarderSessionCap(t *testing.T, set, want int) {
	t.Helper()
	var mu sync.Mutex
	var guests []net.Conn
	fwd := &sandboxtcp.Forwarder{Nodes: nodes{}, MaxConns: set, Dial: func(context.Context, vmmdpb.VmmdClient, string, string, int, func()) (net.Conn, error) {
		a, b := net.Pipe()
		mu.Lock()
		guests = append(guests, b)
		mu.Unlock()
		return a, nil
	}}
	target := gateway.Target{AppID: sandboxID, NodeID: "n", InstanceID: "i", Port: 5432}
	var wg sync.WaitGroup
	clients := make([]net.Conn, 0, want)
	for range want {
		a, b := net.Pipe()
		clients = append(clients, b)
		wg.Add(1)
		go func() { defer wg.Done(); _ = fwd.ServeConn(context.Background(), a, target) }()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(guests)
		mu.Unlock()
		if n == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d connections dialed", n, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
	a, _ := net.Pipe()
	if err := fwd.ServeConn(context.Background(), a, target); !errors.Is(err, sandboxtcp.ErrSessionConns) {
		t.Fatalf("past the cap = %v", err)
	}
	for _, c := range clients {
		_ = c.Close()
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b, _ := net.Pipe()
	if err := fwd.ServeConn(ctx, b, target); errors.Is(err, sandboxtcp.ErrSessionConns) {
		t.Fatal("the cap was not released")
	}
}

// A public connection quiet past its idle timeout, or past its bytes, is
// closed both ways, so an idle stranger cannot hold the session's slots.
func TestSpliceLimits(t *testing.T) {
	client, clientPeer := net.Pipe()
	guest, guestPeer := net.Pipe()
	defer clientPeer.Close()
	defer guestPeer.Close()
	start := time.Now()
	if err := sandboxtcp.Splice(context.Background(), client, guest, sandboxtcp.Limits{IdleTimeout: 100 * time.Millisecond}); !errors.Is(err, sandboxtcp.ErrIdle) {
		t.Fatalf("idle = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("idle cut after %s", d)
	}

	client, clientPeer = net.Pipe()
	guest, guestPeer = net.Pipe()
	defer clientPeer.Close()
	defer guestPeer.Close()
	go func() { _, _ = io.Copy(io.Discard, guestPeer) }()
	go func() { _, _ = clientPeer.Write([]byte("0123456789")) }()
	if err := sandboxtcp.Splice(context.Background(), client, guest, sandboxtcp.Limits{IdleTimeout: 5 * time.Second, MaxBytes: 4}); !errors.Is(err, sandboxtcp.ErrTooManyBytes) {
		t.Fatalf("past the bytes = %v", err)
	}
}

// brokenConn is a guest whose reads fail with err, after data.
type brokenConn struct {
	net.Conn
	data string
	err  error
}

func (c *brokenConn) Read(b []byte) (int, error) {
	if c.data != "" {
		n := copy(b, c.data)
		c.data = c.data[n:]
		return n, nil
	}
	return 0, c.err
}

// adr: 20270101075000 — a connection that never reached the guest's port says
// so, and one that the client broke does not.
func TestSpliceTellsWhatWasNotReached(t *testing.T) {
	for name, tc := range map[string]struct {
		data      string
		err, want error
	}{
		"no VM":              {"", sandboxstream.ErrNoSession, sandboxstream.ErrNoSession},
		"guest failed":       {"", sandboxstream.ErrGuest, sandboxtcp.ErrGuestUnreached},
		"node lost":          {"", io.ErrUnexpectedEOF, sandboxtcp.ErrGuestUnreached},
		"failed after bytes": {"hi", io.ErrUnexpectedEOF, nil},
	} {
		client, clientPeer := net.Pipe()
		guest, guestPeer := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, clientPeer) }()
		if err := sandboxtcp.Splice(t.Context(), client, &brokenConn{Conn: guest, data: tc.data, err: tc.err}, sandboxtcp.Limits{}); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		_, _ = clientPeer.Close(), guestPeer.Close()
	}
	for range 50 {
		client, clientPeer := net.Pipe()
		guest, guestPeer := net.Pipe()
		if err := sandboxtcp.Splice(t.Context(), &brokenConn{Conn: client, err: io.ErrUnexpectedEOF}, guest, sandboxtcp.Limits{}); err != nil {
			t.Fatalf("the client left: %v", err)
		}
		_, _ = clientPeer.Close(), guestPeer.Close()
	}
}

// adr: 20261224140700 §4 — a port's IP allowlist holds for its public TCP
// port, and a peer the edge cannot name is refused.
func TestTargetsCheckTheAllowlist(t *testing.T) {
	route := tcpd.Route{AppID: sandboxID, GuestPort: 5432, PublicPort: 50001, ListenerName: "port-5432", Protocol: "tcp"}
	targets := &sandboxtcp.Targets{Store: &fakeStore{route: agentstore.SandboxPreviewRoute{Plan: string(api.PlanPro), State: agentstore.SandboxReady,
		NodeID: "n", InstanceID: "i", Ports: map[int]string{5432: "public"}, TCPPorts: map[int]int{5432: 50001},
		AllowedIPs: api.SandboxAllowlists{Ports: map[int][]netip.Prefix{5432: {netip.MustParsePrefix("203.0.113.0/24")}}}}}}
	if _, err := targets.ResolveTarget(ingressroute.WithPeer(context.Background(), netip.MustParseAddr("203.0.113.7")), route); err != nil {
		t.Errorf("an allowed client: %v", err)
	}
	for name, ctx := range map[string]context.Context{
		"elsewhere": ingressroute.WithPeer(context.Background(), netip.MustParseAddr("198.51.100.7")),
		"unknown":   context.Background(),
	} {
		if _, err := targets.ResolveTarget(ctx, route); !errors.Is(err, ingressroute.ErrRefused) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
}
