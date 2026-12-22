// adr: 20261213134629 amendment 2026-12-18 G2–G3 — the agent tunnel's IPv6
// addresses map the IPv4 ones, an IPv6 source finds the VM's IPv4
// registration, and IPv6 destinations are dialed from an IPv6 agent address.
package agentproxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/manifest"
)

func TestMapIPv4(t *testing.T) {
	v4 := netip.MustParseAddr("10.78.4.2")
	got := MapIPv4(TunnelIPv6Prefix, v4)
	if got != netip.MustParseAddr("fd64:fa01::a4e:402") {
		t.Fatalf("MapIPv4 = %s", got)
	}
	if back := TunnelIPv4(got); back != v4 {
		t.Fatalf("TunnelIPv4(%s) = %s", got, back)
	}
	if TunnelIPv4(v4) != v4 || TunnelIPv4(netip.MustParseAddr("::ffff:10.78.4.2")) != v4 {
		t.Fatal("an IPv4 source must stand for itself")
	}
	for _, a := range []string{"fd64:fa02::a4e:402", "2001:db8::1", "fd64:fa00::a64:102"} {
		if got := TunnelIPv4(netip.MustParseAddr(a)); got.IsValid() {
			t.Errorf("TunnelIPv4(%s) = %s, want none", a, got)
		}
	}
	if p := MapIPv4Prefix(TunnelIPv6Prefix, netip.MustParsePrefix("10.78.4.0/22")); p != netip.MustParsePrefix("fd64:fa01::a4e:400/118") {
		t.Fatalf("MapIPv4Prefix = %s", p)
	}
	if MapIPv4(TunnelIPv6Prefix, netip.MustParseAddr("2001:db8::1")).IsValid() ||
		MapIPv4(netip.MustParsePrefix("fd64:fa01::/64"), v4).IsValid() {
		t.Fatal("MapIPv4 must refuse a non-IPv4 input and a prefix other than a /96")
	}
}

func TestPublicV6(t *testing.T) {
	for a, want := range map[string]bool{
		"2606:4700::6810:84e5": true,
		"2a00:1450:4001::200e": true,
		"fd00::1":              false,
		"fe80::1":              false,
		"ff02::1":              false,
		"::1":                  false,
		"::ffff:93.184.216.34": false,
		"2002:c000:204::1":     false,
		"2001:0:4136::1":       false,
		"2001:db8::1":          false,
		"64:ff9b::808:808":     false,
		"93.184.216.34":        false,
	} {
		if got := publicV6(netip.MustParseAddr(a)); got != want {
			t.Errorf("publicV6(%s) = %v, want %v", a, got, want)
		}
	}
}

// ipv6Harness serves one connection to dst through a proxy whose Dial
// records the egress address it was asked to leave from.
func ipv6Harness(t *testing.T, dst netip.AddrPort, addresses6 []netip.Addr) (proxied string, egress netip.Addr) {
	t.Helper()
	return dedicatedHarness(t, dst, addresses6, netip.Addr{})
}

// proxyHarness is ipv6Harness for a VM registered with dedicated, its
// dedicated egress address when valid.
func dedicatedHarness(t *testing.T, dst netip.AddrPort, addresses6 []netip.Addr, dedicated netip.Addr) (proxied string, egress netip.Addr) {
	t.Helper()
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upstream.Close() })
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				_, _ = io.WriteString(c, "upstream saw "+line)
			}()
		}
	}()
	now := time.Now()
	registry := testRegistry(&now)
	vm := netip.MustParseAddr("127.0.0.1")
	registry.regs[vm] = Registration{Addr: vm, Node: netip.MustParseAddr("10.78.8.1"), AccountID: "acct", SandboxID: "sb",
		Expires: now.Add(time.Hour), Egress: dedicated}
	var mu sync.Mutex
	p := &Proxy{Registry: registry, Blocklist: &Blocklist{}, Addresses: []netip.Addr{netip.MustParseAddr("198.51.100.7")},
		Addresses6:          addresses6,
		OriginalDestination: func(net.Conn) (netip.AddrPort, error) { return dst, nil },
		Dial: func(ctx context.Context, local netip.Addr, _ netip.AddrPort) (net.Conn, error) {
			mu.Lock()
			egress = local
			mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", upstream.Addr().String())
		},
		PeekTimeout: 2 * time.Second}
	p.Configure(Caps{PerVM: 4, PerAccountDomain: 4, PerDomainFleet: 4})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = p.Serve(ctx, ln) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	proxied = roundTrip(t, c, "GET / HTTP/1.1\r\nHost: www.example.com\r\n\r\n")
	mu.Lock()
	defer mu.Unlock()
	return proxied, egress
}

func TestProxyDialsIPv6DestinationsFromAnIPv6Address(t *testing.T) {
	v6 := netip.MustParseAddr("fd64:fa02::a4f:ff06")
	got, egress := ipv6Harness(t, netip.MustParseAddrPort("[2606:4700::6810:84e5]:80"), []netip.Addr{v6})
	if got != "upstream saw GET / HTTP/1.1\r\n" || egress != v6 {
		t.Fatalf("proxied %q from %s, want from %s", got, egress, v6)
	}
	if got, egress := ipv6Harness(t, netip.MustParseAddrPort("93.184.216.34:80"), []netip.Addr{v6}); got == "" ||
		egress != netip.MustParseAddr("198.51.100.7") {
		t.Fatalf("IPv4 destination proxied %q from %s", got, egress)
	}
}

func TestProxyRefusesIPv6WithoutIPv6Egress(t *testing.T) {
	if got, _ := ipv6Harness(t, netip.MustParseAddrPort("[2606:4700::6810:84e5]:80"), nil); got != "" {
		t.Fatalf("IPv6 destination without IPv6 egress proxied %q", got)
	}
	for _, dst := range []string{"[fd00::5]:80", "[2002:c000:204::1]:443", "[64:ff9b::808:808]:80", "[2606:4700::6810:84e5]:22"} {
		if got, _ := ipv6Harness(t, netip.MustParseAddrPort(dst), []netip.Addr{netip.MustParseAddr("fd64:fa02::a4f:ff06")}); got != "" {
			t.Errorf("%s: proxied %q", dst, got)
		}
	}
}

// The manifest renders the same prefixes the proxy maps sources back from.
func TestIPv6PrefixesMatchTheManifest(t *testing.T) {
	if TunnelIPv6Prefix != manifest.AgentTunnelIPv6Prefix || UplinkIPv6Prefix != manifest.AgentUplinkIPv6Prefix {
		t.Fatalf("agentproxy %s/%s, manifest %s/%s", TunnelIPv6Prefix, UplinkIPv6Prefix,
			manifest.AgentTunnelIPv6Prefix, manifest.AgentUplinkIPv6Prefix)
	}
}
