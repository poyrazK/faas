package agentproxy

// adr: 20261230090000 — each sandbox calls the platform's own edge from an
// address of its own, so one sandbox cannot use up another's limits there;
// the fleet-wide domain cap does not count those calls.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/onebox-faas/faas/pkg/manifest"
)

var (
	testEdge  = netip.MustParseAddr("51.1.1.1")
	testOther = netip.MustParseAddr("93.184.216.34")
)

func TestEdgeSourcesMatchTheManifest(t *testing.T) {
	if EdgeSources != manifest.AgentEdgeSources {
		t.Fatalf("agentproxy %s, manifest %s", EdgeSources, manifest.AgentEdgeSources)
	}
}

func TestEdgeSourceForIsOnePerVMOfASlice(t *testing.T) {
	seen := map[netip.Addr]bool{}
	slice := netip.MustParsePrefix("10.78.8.0/22")
	for a := slice.Addr(); slice.Contains(a); a = a.Next() {
		src := EdgeSourceFor(a)
		if !EdgeSources.Contains(src) || seen[src] {
			t.Fatalf("%s leaves from %s, outside the range or taken", a, src)
		}
		seen[src] = true
	}
}

func TestEdgeRouteValidate(t *testing.T) {
	src := EdgeSourceFor(netip.MustParseAddr("10.78.8.2"))
	for name, tc := range map[string]struct {
		route EdgeRoute
		ok    bool
	}{
		"none":                {EdgeRoute{}, true},
		"valid":               {EdgeRoute{Source: src, Addrs: []netip.Addr{testEdge}}, true},
		"no addresses":        {EdgeRoute{Source: src}, false},
		"no source":           {EdgeRoute{Addrs: []netip.Addr{testEdge}}, false},
		"source elsewhere":    {EdgeRoute{Source: netip.MustParseAddr("10.79.255.6"), Addrs: []netip.Addr{testEdge}}, false},
		"private destination": {EdgeRoute{Source: src, Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.1")}}, false},
	} {
		if err := tc.route.validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEdgeCallsLeaveFromTheVMsOwnAddress(t *testing.T) {
	shared, dedicated := netip.MustParseAddr("10.79.255.6"), netip.MustParseAddr("203.0.113.40")
	vm := netip.MustParseAddr("10.78.8.2")
	reg := Registration{Addr: vm, Edge: EdgeRoute{Source: EdgeSourceFor(vm), Addrs: []netip.Addr{testEdge}}}
	if got := reg.sourceFor(shared, testEdge); got != reg.Edge.Source {
		t.Errorf("an edge call leaves from %s", got)
	}
	if got := reg.sourceFor(shared, testOther); got != shared {
		t.Errorf("a call elsewhere leaves from %s", got)
	}
	reg.Egress = dedicated
	if got := reg.sourceFor(dedicated, testEdge); got != dedicated {
		t.Errorf("a dedicated session's edge call leaves from %s", got)
	}
}

func TestDialDirectFallsBackOnlyWithoutTheEdgeRoute(t *testing.T) {
	shared, vm := netip.MustParseAddr("10.79.255.6"), netip.MustParseAddr("10.78.8.2")
	reg := Registration{Addr: vm, Edge: EdgeRoute{Source: EdgeSourceFor(vm), Addrs: []netip.Addr{testEdge}}}
	failed := func(errno syscall.Errno) error {
		return &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", errno)}
	}
	for name, tc := range map[string]struct {
		local  netip.Addr
		err    error // nil: no answer until the dial's context ends
		parent time.Duration
		want   []netip.Addr
		took   time.Duration
	}{
		"not on the namespace":     {reg.Edge.Source, failed(syscall.EADDRNOTAVAIL), time.Minute, []netip.Addr{reg.Edge.Source, shared}, 0},
		"refused by the edge":      {reg.Edge.Source, failed(syscall.ECONNREFUSED), time.Minute, []netip.Addr{reg.Edge.Source}, 0},
		"no route back":            {reg.Edge.Source, nil, 10 * time.Second, []netip.Addr{reg.Edge.Source, shared}, 10 * time.Second},
		"the caller gave up first": {reg.Edge.Source, nil, time.Second, []netip.Addr{reg.Edge.Source}, time.Second},
		"another destination":      {shared, nil, 10 * time.Second, []netip.Addr{shared}, 10 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var from []netip.Addr
				var second time.Duration
				start := time.Now()
				p := &Proxy{Addresses: []netip.Addr{shared}, Dial: func(ctx context.Context, local netip.Addr, _ netip.AddrPort) (net.Conn, error) {
					from = append(from, local)
					second = time.Since(start)
					if tc.err != nil {
						return nil, tc.err
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}}
				ctx, cancel := context.WithTimeout(t.Context(), tc.parent)
				defer cancel()
				_, err := p.dialDirect(ctx, reg, tc.local, netip.AddrPortFrom(testEdge, 443))
				if err == nil || !slices.Equal(from, tc.want) || time.Since(start) != tc.took {
					t.Errorf("dialed from %v in %s, want %v in %s (%v)", from, time.Since(start), tc.want, tc.took, err)
				}
				if tc.err == nil && len(from) == 2 && second != edgeDialTimeout {
					t.Errorf("fell back after %s, want %s", second, edgeDialTimeout)
				}
			})
		})
	}
}

func TestEdgeAddrsKeepsOnlyWhatARegistrationTakes(t *testing.T) {
	private := netip.MustParseAddr("172.31.5.10")
	if got := EdgeAddrs([]netip.Addr{private, testEdge}); !slices.Equal(got, []netip.Addr{testEdge}) {
		t.Fatalf("addresses = %v", got)
	}
	many := make([]netip.Addr, 0, edgeAddrsMax+1)
	for a := testEdge; len(many) <= edgeAddrsMax; a = a.Next() {
		many = append(many, a)
	}
	route := EdgeRoute{Source: EdgeSourceFor(netip.MustParseAddr("10.78.8.2")), Addrs: EdgeAddrs(many)}
	if err := route.validate(); err != nil || len(route.Addrs) != edgeAddrsMax {
		t.Fatalf("%d addresses: %v", len(route.Addrs), err)
	}
}

// A customer's proxy connects to the name the sandbox sent, so dialing the
// edge's address does not take the connection out of that name's cap.
func TestFleetDomainCapHoldsThroughACustomerProxy(t *testing.T) {
	dst := netip.AddrPortFrom(testEdge, 80)
	dial, registry, lines := proxyHarnessLog(t, dst, Caps{PerVM: 4, PerAccountDomain: 4, PerDomainFleet: 0}, "")
	loopback := netip.MustParseAddr("127.0.0.1")
	reg, _ := registry.Lookup(loopback)
	reg.Edge = EdgeRoute{Source: loopback, Addrs: []netip.Addr{testEdge}}
	const request = "GET / HTTP/1.1\r\nHost: victim.example.com\r\n\r\n"
	registry.regs[loopback] = reg
	if got := roundTrip(t, dial(), request); got == "" {
		t.Fatal("a direct call to the own edge met the fleet cap")
	}
	up, err := ParseUpstream("http://proxy.customer.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	reg.Upstream = up
	registry.mu.Lock()
	registry.regs[loopback] = reg
	registry.mu.Unlock()
	if got := roundTrip(t, dial(), request); got != "" {
		t.Fatalf("a customer proxy's call skipped the fleet cap: %q", got)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, l := range lines() {
			if l["outcome"] == OutcomeCapDomainFleet {
				return
			}
		}
	}
	t.Fatalf("log = %v", lines())
}

func TestFleetDomainCapSkipsTheOwnEdge(t *testing.T) {
	l := newLimiter(Caps{PerVM: 10, PerAccountDomain: 1, PerDomainFleet: 1})
	vm := func(i byte) netip.Addr { return netip.AddrFrom4([4]byte{10, 78, 8, i}) }
	var releases []func()
	for i, account := range []string{"a", "b", "c"} {
		release, why := l.acquire(vm(byte(i+2)), account, "gregale.app", true)
		if why != "" {
			t.Fatalf("account %s's edge call was refused: %s", account, why)
		}
		releases = append(releases, release)
	}
	if _, why := l.acquire(vm(9), "a", "gregale.app", true); why != OutcomeCapAccountDomain {
		t.Fatalf("one account's second edge call = %q", why)
	}
	// The same domain elsewhere keeps the cap, and edge calls do not fill it.
	release, why := l.acquire(vm(9), "d", "gregale.app", false)
	if why != "" {
		t.Fatalf("edge calls filled the fleet cap: %s", why)
	}
	if _, why := l.acquire(vm(10), "e", "gregale.app", false); why != OutcomeCapDomainFleet {
		t.Fatalf("past the fleet cap = %q", why)
	}
	release()
	for _, r := range releases {
		r()
	}
	if len(l.vm)+len(l.accountDomain)+len(l.domain) != 0 {
		t.Fatalf("counts left: %v %v %v", l.vm, l.accountDomain, l.domain)
	}
}

func TestEdgeRouteReachesTheRegistryAndASuccessor(t *testing.T) {
	slices22 := Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}
	node, vm := netip.MustParseAddr("10.78.8.1"), netip.MustParseAddr("10.78.8.2")
	reg := NewRegistry(slices22, time.Minute, nil)
	h := Handler(reg, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = node.String() + ":4000"
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), EdgeAddrs: []netip.Addr{testEdge}}
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, netip.Addr{}, false); err != nil {
		t.Fatal(err)
	}
	next := NewRegistry(slices22, time.Minute, nil)
	next.adopt(reg.handoffState())
	for name, r := range map[string]*Registry{"registered": reg, "handed off": next} {
		got, ok := r.Lookup(vm)
		if !ok || got.Edge.Source != EdgeSourceFor(vm) || !got.Edge.reaches(testEdge) {
			t.Errorf("%s = %+v", name, got.Edge)
		}
	}
	c.EdgeAddrs = nil
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, netip.Addr{}, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := reg.Lookup(vm); got.Edge.Source.IsValid() {
		t.Errorf("a gateway elsewhere got %+v", got.Edge)
	}
}
