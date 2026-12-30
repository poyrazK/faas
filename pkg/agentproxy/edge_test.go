package agentproxy

// adr: 20261230090000 — each sandbox calls the platform's own edge from an
// address of its own, so one sandbox cannot use up another's limits there;
// the fleet-wide domain cap does not count those calls.

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"slices"
	"syscall"
	"testing"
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
	for name, tc := range map[string]struct {
		errno syscall.Errno
		want  []netip.Addr
	}{
		"not on the namespace": {syscall.EADDRNOTAVAIL, []netip.Addr{reg.Edge.Source, shared}},
		"refused by the edge":  {syscall.ECONNREFUSED, []netip.Addr{reg.Edge.Source}},
	} {
		var from []netip.Addr
		p := &Proxy{Addresses: []netip.Addr{shared}, Dial: func(_ context.Context, local netip.Addr, _ netip.AddrPort) (net.Conn, error) {
			from = append(from, local)
			return nil, &net.OpError{Op: "dial", Err: os.NewSyscallError("bind", tc.errno)}
		}}
		_, err := p.dialDirect(t.Context(), reg, reg.Edge.Source, netip.AddrPortFrom(testEdge, 443))
		if !errors.Is(err, tc.errno) || !slices.Equal(from, tc.want) {
			t.Errorf("%s: dialed from %v, want %v (%v)", name, from, tc.want, err)
		}
	}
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
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, netip.Addr{}); err != nil {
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
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := reg.Lookup(vm); got.Edge.Source.IsValid() {
		t.Errorf("a gateway elsewhere got %+v", got.Edge)
	}
}
