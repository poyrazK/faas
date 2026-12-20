package fcvm

// adr: 20261213134629 §1, §2, §6 — which VMs get IPv6 egress, how the boot
// line changes for them, and how the node check reads the uplink's route
// and address.

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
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
		{"contained environment branch", WakeRequest{AppID: "a", environmentBranch: &environmentBranchContainment{}}, false},
	} {
		if got := m.tenantIPv6For(t.Context(), tc.req); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	if newTestManager(&fakeRunner{}, &fakeVMM{}).tenantIPv6For(t.Context(), WakeRequest{AppID: "a"}) {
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

// adr: 20261213134629 §6 — tenant IPv6 needs a global address on the uplink;
// the agent gateway's policy-table default (out wg-agent) is not the uplink.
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
	write(addrs, "2607530002039e6c0000000000000001 02 40 00 80 eno1np0\nfe80000000000000025056fffe8a1b2c 02 40 20 80 eno1np0\n")
	ifaces, err := ipv6DefaultRouteIfaces(routes)
	if err != nil || len(ifaces) != 1 || ifaces[0] != "eno1np0" {
		t.Fatalf("default route ifaces %q, %v", ifaces, err)
	}
	// The agent gateway's policy table (51821) lists its default first.
	write(routes, zero+" 00 "+zero+" 00 "+zero+" 00000400 00000001 00000000 00000001 wg-agent\n"+
		zero+" 00 "+zero+" 00 26075300020399ff00ff00ff00ff00ff 00000400 00000001 00000000 00000003 eno1np0\n")
	if ifaces, err := ipv6DefaultRouteIfaces(routes); err != nil || len(ifaces) != 2 || ifaces[0] != "wg-agent" || ifaces[1] != "eno1np0" {
		t.Fatalf("default route ifaces with the agent table %q, %v", ifaces, err)
	}
	if iface, err := tenantIPv6UplinkFrom(routes, addrs); err != nil || iface != "eno1np0" {
		t.Fatalf("uplink with the agent table = %q, %v; want eno1np0", iface, err)
	}
	if ok, err := ipv6GlobalAddressOn(addrs, "eno1np0"); !ok || err != nil {
		t.Fatalf("global address on eno1np0: %v %v", ok, err)
	}
	write(addrs, "fe80000000000000025056fffe8a1b2c 02 40 20 80 eno1np0\n")
	if ok, _ := ipv6GlobalAddressOn(addrs, "eno1np0"); ok {
		t.Fatal("a link-local address counted as global")
	}
	for name, line := range map[string]string{
		"ula":         "fd120000000000000000000000000005 02 40 00 80 eno1np0\n",
		"tentative":   "2607530002039e6c0000000000000001 02 40 00 c0 eno1np0\n",
		"dadfailed":   "2607530002039e6c0000000000000001 02 40 00 88 eno1np0\n",
		"deprecated":  "2607530002039e6c0000000000000001 02 40 00 a0 eno1np0\n",
		"other iface": "2607530002039e6c0000000000000001 02 40 00 80 eno2\n",
	} {
		write(addrs, line)
		if ok, _ := ipv6GlobalAddressOn(addrs, "eno1np0"); ok {
			t.Errorf("%s address counted as a usable uplink address", name)
		}
	}
	write(routes, "fe800000000000000000000000000000 40 "+zero+" 00 "+zero+" 00000100 00000001 00000000 00000001 eno1np0\n")
	if _, err := ipv6DefaultRouteIfaces(routes); err == nil {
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
		inst.guestIPv6 = on
		block = m.adoptionBlockFor(inst, time.Now())
		if got := m.adoptedInstance(l, &block).guestIPv6; got != on {
			t.Fatalf("adopted guest IPv6 %v, want %v", got, on)
		}
	}
}

// adr: 20261213134629 §1 — an app allowlist that names only IPv4 prefixes
// closes the ip6 family, so the VM gets no IPv6.
func TestAllowlistClosesIPv6(t *testing.T) {
	for _, tc := range []struct {
		allow []string
		want  bool
	}{
		{nil, false},
		{[]string{"203.0.113.0/24"}, true},
		{[]string{"203.0.113.0/24", "2001:db8::/32"}, false},
		{[]string{"::ffff:203.0.113.0/120"}, true},
	} {
		var prefixes []netip.Prefix
		for _, p := range tc.allow {
			prefixes = append(prefixes, netip.MustParsePrefix(p))
		}
		if got := allowlistClosesIPv6(prefixes); got != tc.want {
			t.Errorf("%v: closes=%v, want %v", tc.allow, got, tc.want)
		}
	}
}

// adr: 20261213134629 §5, §8 — the resolver hears IPv6 only for a guest
// that holds its link: the hook asks for the namespace's state, and the
// guest's answer decides.
func TestResumeNetworkDecidesGuestIPv6(t *testing.T) {
	if resumeNetworkIPv6(t.Context()) != nil {
		t.Fatal("a hook without a request asked the guest to change eth0")
	}
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	for _, tc := range []struct{ ns, guest, want bool }{
		{true, true, true}, {true, false, false}, {false, true, false}, {false, false, false},
	} {
		inst := &Instance{Lease: Lease{Instance: "i-r"}}
		inst.Net.IPv6 = tc.ns
		err := m.resumeHookWithNetwork(t.Context(), inst, func(ctx context.Context) error {
			if got := resumeNetworkIPv6(ctx); got == nil || *got != tc.ns {
				t.Errorf("hook asked %v, want %v", got, tc.ns)
			}
			resumeNetworkFromContext(ctx).guest.Store(tc.guest)
			return nil
		})
		if err != nil || inst.guestIPv6 != tc.want {
			t.Errorf("ns=%v guest=%v: guestIPv6=%v err=%v, want %v", tc.ns, tc.guest, inst.guestIPv6, err, tc.want)
		}
	}
}

// adr: 20261213134629 §3 — the bridge check finds the address in if_inet6.
func TestIPv6AddressOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "if_inet6")
	if err := os.WriteFile(path, []byte("fd64fa0000000000000000000a640001 05 60 00 80 br-tenants\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddr("fd64:fa00::a64:1")
	if ok, err := ipv6AddressOn(path, "br-tenants", addr); !ok || err != nil {
		t.Fatalf("bridge address not found: %v %v", ok, err)
	}
	if ok, _ := ipv6AddressOn(path, "br-other", addr); ok {
		t.Fatal("address found on the wrong interface")
	}
}

// adr: 20261213134629 §5, §8 — a revoked VM stays IPv4 to the resolver: a
// later resume asks the guest to keep IPv6 off, and a hook answering after
// the revoke cannot turn it back on.
func TestTenantIPv6RevokeIsSticky(t *testing.T) {
	runner := &fakeRunner{}
	m := newTestManager(runner, &fakeVMM{})
	inst := &Instance{Lease: Lease{Instance: "i-v", HostIP: netip.MustParseAddr("10.100.0.9")}, guestIPv6: true}
	inst.Net.IPv6, inst.Net.Netns = true, "fc-i-v"
	m.live["i-v"] = inst
	err := m.resumeHookWithNetwork(t.Context(), inst, func(ctx context.Context) error {
		m.revokeTenantIPv6(ctx, inst) // lands while the hook runs
		resumeNetworkFromContext(ctx).guest.Store(true)
		return nil
	})
	if err != nil || inst.guestIPv6 || !inst.ipv6Revoked {
		t.Fatalf("after revoke mid-hook: guestIPv6=%v revoked=%v err=%v", inst.guestIPv6, inst.ipv6Revoked, err)
	}
	_ = m.resumeHookWithNetwork(t.Context(), inst, func(ctx context.Context) error {
		if got := resumeNetworkIPv6(ctx); got == nil || *got {
			t.Errorf("a resume after the revoke asked for IPv6: %v", got)
		}
		return nil
	})
	if id, ok := m.ResolveServiceCaller(inst.Lease.HostIP); !ok || id.IPv6 {
		t.Fatalf("resolver identity after revoke: %+v %v", id, ok)
	}
	block := m.adoptionBlockFor(inst, time.Now())
	if !block.Network.IPv6Revoked || m.adoptedInstance(inst.Lease, &block).ipv6Revoked != true {
		t.Fatal("the revoke did not survive adoption")
	}
}

// adr: 20261213134629 §5 — sandbox sessions wake as execution guests and
// still report their IPv6 to the resolver.
func TestServiceCallerIPv6ForSandboxSessions(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	inst := &Instance{Lease: Lease{Instance: "s-1", HostIP: netip.MustParseAddr("10.100.0.10")}, ExecutionOnly: true, SandboxID: "sb", guestIPv6: true}
	inst.Net.IPv6 = true
	m.live["s-1"] = inst
	if id, ok := m.ResolveServiceCaller(inst.Lease.HostIP); !ok || !id.IPv6 {
		t.Fatalf("sandbox session identity: %+v %v", id, ok)
	}
}

// adr: 20261213134629 §7 — a session's booted frame reports whether its VM
// was given IPv6 egress; a revoke takes it back.
func TestSandboxIPv6(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	if m.SandboxIPv6("s-1") {
		t.Fatal("an unknown instance has IPv6")
	}
	inst := &Instance{Lease: Lease{Instance: "s-1"}, ExecutionOnly: true, SandboxID: "sb"}
	m.live["s-1"] = inst
	if m.SandboxIPv6("s-1") {
		t.Fatal("an IPv4-only session has IPv6")
	}
	inst.Net.IPv6 = true
	if !m.SandboxIPv6("s-1") {
		t.Fatal("a session given IPv6 reports none")
	}
	inst.ipv6Revoked = true
	if m.SandboxIPv6("s-1") {
		t.Fatal("a revoked session still has IPv6")
	}
}

type consoleMarkerVMM struct {
	*fakeVMM
	shown atomic.Bool
}

func (v *consoleMarkerVMM) consoleShows(_, marker string) bool {
	return marker == tenantIPv6StageMarker && v.shown.Load()
}

// adr: 20261213134629 §8 — a cold boot's guest is IPv6 to the resolver only
// once guest-init writes its stage line; the booting owner carries the
// confirmation to the published instance.
func TestColdBootGuestIPv6NeedsTheStageLine(t *testing.T) {
	vmm := &consoleMarkerVMM{fakeVMM: &fakeVMM{}}
	m := newTestManager(&fakeRunner{}, vmm)
	lease := Lease{Instance: "c-1", Netns: "fc-c-1", HostIP: netip.MustParseAddr("10.100.0.11")}
	nc := netns.Config{Netns: "fc-c-1", IPv6: true}
	m.registerBootingEgressOwner(lease, nc, WakeRequest{AppID: "a"}, false)
	m.watchGuestIPv6Boot(t.Context(), "c-1", "fc-c-1")
	time.Sleep(150 * time.Millisecond)
	if id, _ := m.ResolveServiceCaller(lease.HostIP); id.IPv6 {
		t.Fatal("IPv6 before guest-init confirmed its link")
	}
	vmm.shown.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if id, _ := m.ResolveServiceCaller(lease.HostIP); id.IPv6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stage line never confirmed the booting owner")
		}
		time.Sleep(20 * time.Millisecond)
	}
	inst := &Instance{Lease: lease, Net: nc}
	m.mu.Lock()
	m.adoptBootingEgressLocked(inst)
	m.live["c-1"] = inst
	m.mu.Unlock()
	if !inst.guestIPv6 {
		t.Fatal("publication dropped the boot-time confirmation")
	}
}
