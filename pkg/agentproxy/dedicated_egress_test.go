// adr: 20261220090000 §5 — a session with a dedicated egress address leaves
// from it, only over IPv4, and only when the gateway holds the address; a
// gateway that ignores the address fails the registration closed.
package agentproxy

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestProxyDialsFromTheDedicatedAddress(t *testing.T) {
	dedicated := netip.MustParseAddr("203.0.113.40")
	v6 := netip.MustParseAddr("fd64:fa02::a4f:ff06")
	got, egress := dedicatedHarness(t, netip.MustParseAddrPort("93.184.216.34:80"), []netip.Addr{v6}, dedicated)
	if got != "upstream saw GET / HTTP/1.1\r\n" || egress != dedicated {
		t.Fatalf("proxied %q from %s, want from %s", got, egress, dedicated)
	}
	if got, _ := dedicatedHarness(t, netip.MustParseAddrPort("[2606:4700::6810:84e5]:80"), []netip.Addr{v6}, dedicated); got != "" {
		t.Fatalf("a dedicated session's IPv6 destination proxied %q from a shared address", got)
	}
}

func TestRegistryChecksTheDedicatedAddress(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	r := testRegistry(&now)
	node, vm := netip.MustParseAddr("10.78.8.1"), netip.MustParseAddr("10.78.8.9")
	held := netip.MustParseAddr("203.0.113.40")
	if _, err := r.Register(node, vm, "acct", "sb", nil, nil, held); !errors.Is(err, ErrEgressNotLocal) {
		t.Fatalf("without LocalAddr: %v", err)
	}
	r.LocalAddr = func(a netip.Addr) bool { return a == held }
	if _, err := r.Register(node, vm, "acct", "sb", nil, nil, netip.MustParseAddr("203.0.113.41")); !errors.Is(err, ErrEgressNotLocal) {
		t.Fatalf("an address the gateway lacks: %v", err)
	}
	if _, err := r.Register(node, vm, "acct", "sb", nil, nil, netip.MustParseAddr("10.0.0.5")); err == nil {
		t.Fatal("a private dedicated address was accepted")
	}
	up, err := ParseUpstream("http://proxy.customer.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Register(node, vm, "acct", "sb", up, nil, held); err == nil {
		t.Fatal("a dedicated address with an egress proxy was accepted")
	}
	reg, err := r.Register(node, vm, "acct", "sb", nil, nil, held)
	if err != nil || reg.Egress != held {
		t.Fatalf("register = %+v, %v", reg, err)
	}
	if got, _ := r.Lookup(vm); got.Egress != held {
		t.Fatalf("lookup egress = %s", got.Egress)
	}
}

func TestClientRefusesAGatewayThatIgnoresTheDedicatedAddress(t *testing.T) {
	held := netip.MustParseAddr("203.0.113.40")
	reg := NewRegistry(Slices{Tunnel: netip.MustParsePrefix("10.78.0.0/16"), NodePrefix: 22}, time.Minute, nil)
	reg.LocalAddr = func(a netip.Addr) bool { return a == held }
	h := Handler(reg, nil)
	var deletes int
	older := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "10.78.8.1:40000"
		if r.Method == http.MethodDelete {
			deletes++
		} else if older {
			// A gateway from before dedicated addresses drops the field.
			r.Body = io.NopCloser(strings.NewReader(`{"account_id":"acct","sandbox_id":"sb-1"}`))
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	vm := netip.MustParseAddr("10.78.8.2")
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, held, false); !errors.Is(err, ErrEgressIgnored) {
		t.Fatalf("register = %v", err)
	}
	if _, ok := reg.Lookup(vm); ok || deletes != 1 {
		t.Fatalf("registration kept: deletes=%d", deletes)
	}
	older = false
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, held, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := reg.Lookup(vm); got.Egress != held {
		t.Fatalf("stored egress = %s", got.Egress)
	}
	if err := c.Register(t.Context(), vm, "acct", "sb-1", "", nil, netip.MustParseAddr("203.0.113.41"), false); err == nil ||
		!strings.Contains(err.Error(), "400") {
		t.Fatalf("an address the gateway lacks: %v", err)
	}
}
