package fcvm

// adr: 20261213134629 §1, §2, §6 — which VMs get IPv6 egress, how the boot
// line changes for them, and how the node check reads the uplink's route
// and address.

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestTenantIPv6For(t *testing.T) {
	pin := netip.MustParseAddr("203.0.113.9")
	m := newTestManager(&fakeRunner{}, &fakeVMM{}).WithTenantIPv6(true)
	m.perAppStaticIP = map[string]*netip.Addr{"pinned": &pin}
	m.perAppStaticBlocked = map[string]bool{"blocked": true}
	for _, tc := range []struct {
		name string
		req  WakeRequest
		want bool
	}{
		{"app", WakeRequest{AppID: "a"}, true},
		{"app with a static egress pin", WakeRequest{AppID: "pinned"}, false},
		{"app whose pin is blocked", WakeRequest{AppID: "blocked"}, false},
		{"request with a static egress address", WakeRequest{AppID: "a", StaticEgressIP: "203.0.113.9"}, false},
		{"web session", WakeRequest{ExecutionOnly: true, sandboxNetwork: api.SandboxNetworkWeb}, true},
		{"registries session", WakeRequest{ExecutionOnly: true, sandboxNetwork: api.SandboxNetworkRegistries}, true},
		{"networkless execution", WakeRequest{ExecutionOnly: true}, false},
		{"builder", WakeRequest{AppID: "a", ExportDir: "/tmp/out"}, false},
		{"quarantined app", WakeRequest{AppID: "a", Quarantine: true}, false},
		{"rehearsal", WakeRequest{AppID: "a", RehearsalRunID: "r"}, false},
	} {
		if got := m.tenantIPv6For(tc.req); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if newTestManager(&fakeRunner{}, &fakeVMM{}).tenantIPv6For(WakeRequest{AppID: "a"}) {
		t.Error("IPv6 without the node switch")
	}
}

func TestWithGuestIPv6(t *testing.T) {
	got := withGuestIPv6(coldBootArgs)
	if strings.Contains(got, guestNoIPv6Args) || !strings.Contains(got, guestIPv6Args) || !strings.HasSuffix(got, " "+api.TenantIPv6BootArg) {
		t.Fatalf("boot line:\n%s", got)
	}
	if !strings.Contains(got, "ip=10.0.0.2::10.0.0.1:255.255.255.252::eth0:off") {
		t.Fatalf("the IPv4 link is gone:\n%s", got)
	}
	cfg := BuildColdBootConfig(ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 128, Tap: "tap0", IPv6: true}, 0)
	if !strings.Contains(cfg.BootSource.BootArgs, api.TenantIPv6BootArg) {
		t.Fatalf("an IPv6 spec boots with %q", cfg.BootSource.BootArgs)
	}
	cfg = BuildColdBootConfig(ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 128, Tap: "tap0"}, 0)
	if strings.Contains(cfg.BootSource.BootArgs, api.TenantIPv6BootArg) || !strings.Contains(cfg.BootSource.BootArgs, guestNoIPv6Args) {
		t.Fatalf("an IPv4 spec boots with %q", cfg.BootSource.BootArgs)
	}
}

func TestTenantIPv6UplinkParsing(t *testing.T) {
	dir := t.TempDir()
	routes := filepath.Join(dir, "ipv6_route")
	addrs := filepath.Join(dir, "if_inet6")
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	zero := strings.Repeat("0", 32)
	write(routes, "fe800000000000000000000000000000 40 "+zero+" 00 "+zero+" 00000100 00000001 00000000 00000001 eno1np0\n"+
		zero+" 00 "+zero+" 00 26075300020399ff00ff00ff00ff00ff 00000400 00000001 00000000 00000003 eno1np0\n")
	write(addrs, "26075300020399e6c0000000000000000 02 40 00 80 eno1np0\nfe80000000000000025056fffe8a1b2c 02 40 20 80 eno1np0\n")
	iface, err := ipv6DefaultRouteIface(routes)
	if err != nil || iface != "eno1np0" {
		t.Fatalf("default route iface %q, %v", iface, err)
	}
	if ok, err := ipv6GlobalAddressOn(addrs, "eno1np0"); !ok || err != nil {
		t.Fatalf("global address on eno1np0: %v %v", ok, err)
	}
	write(addrs, "fe80000000000000025056fffe8a1b2c 02 40 20 80 eno1np0\n")
	if ok, _ := ipv6GlobalAddressOn(addrs, "eno1np0"); ok {
		t.Fatal("a link-local address counted as global")
	}
	write(routes, "fe800000000000000000000000000000 40 "+zero+" 00 "+zero+" 00000100 00000001 00000000 00000001 eno1np0\n")
	if _, err := ipv6DefaultRouteIface(routes); err == nil {
		t.Fatal("found a default route in a table without one")
	}
}

// adr: 20261213134629 §3 — a restarted vmmd adopts an IPv6 guest with IPv6
// still on, so a later policy rebuild keeps its NAT66 and source rules.
func TestTenantIPv6SurvivesAdoption(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	l := Lease{Instance: "i-6", Netns: "fc-i-6", VethHost: "vh6", VethPeer: "vp6", HostIP: netip.MustParseAddr("10.100.0.6")}
	for _, on := range []bool{false, true} {
		inst := &Instance{Lease: l}
		inst.Net.IPv6 = on
		block := m.adoptionBlockFor(inst, time.Now())
		if block.Network.IPv6 != on {
			t.Fatalf("journaled IPv6 %v, want %v", block.Network.IPv6, on)
		}
		if got := m.adoptedInstance(l, &block).Net.IPv6; got != on {
			t.Fatalf("adopted IPv6 %v, want %v", got, on)
		}
	}
}
