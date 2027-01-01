package fcvm

// adr: 20261220090000 §5 — a session with a dedicated egress address gets it
// routed into the node's agent gateway, added there and mapped from its
// tunnel address before it registers; it is IPv4 only; the address stays
// while any session holds it; and a node that cannot carry it refuses the
// boot rather than send the session out from a shared address.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

var testDedicated = netip.MustParseAddr("203.0.113.40")

func dedicatedTestManager(t *testing.T) (*Manager, *fakeInputRunner, *fakeAgentProxy) {
	t.Helper()
	previous := *netns.ActiveHostPolicyForRender()
	policy := netns.DefaultHostPolicy
	policy.AgentGatewayUplink = &netns.LocalUplink{Iface: "agwup-h", Prefix: netip.MustParsePrefix("10.79.255.5/30")}
	netns.SwapActiveHostPolicy(policy)
	t.Cleanup(func() { netns.SwapActiveHostPolicy(previous) })
	runner := &fakeInputRunner{}
	now := time.Unix(1_800_000_000, 0)
	probe := &agentProbe{handshakes: fmt.Sprintf("gwkey=\t%d\n", now.Add(-30*time.Second).Unix())}
	m := newTestManager(runner, &fakeVMM{}).WithCaptureRunner(probe)
	m.SetHostRenderer(&fakeHostRenderer{})
	proxy := &fakeAgentProxy{unregistered: make(chan netip.Addr, 4)}
	if err := m.SetAgentEgress(AgentEgressConfig{Iface: "wg-agent", Slice: netip.MustParsePrefix("10.78.8.0/22"), Table: 51821,
		HandshakeMaxAge: 180 * time.Second, Proxy: proxy, ProxyRenewEvery: time.Minute,
		Dedicated: &AgentDedicatedEgress{Netns: "faas-agentgw", HostIface: "agwup-h", PeerIface: "agwup-g",
			PeerAddr: netip.MustParseAddr("10.79.255.6"), PublicIface: "eth0"}}); err != nil {
		t.Fatal(err)
	}
	m.agentEgress.now = func() time.Time { return now }
	return m, runner, proxy
}

func dedicatedWake(id string) (WakeRequest, Lease) {
	req, lease := agentWake(id)
	req.sandboxDedicatedEgress = testDedicated
	return req, lease
}

func TestDedicatedEgressIsInstalledBeforeRegistration(t *testing.T) {
	m, runner, proxy := dedicatedTestManager(t)
	req, lease := dedicatedWake("vm-9")
	undo, err := m.prepareAgentEgressWake(t.Context(), req, lease)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ip -n faas-agentgw addr replace 203.0.113.40/32 dev agwup-g label agwup-g:sd",
		"ip route replace 203.0.113.40/32 via 10.79.255.6 dev agwup-h",
		"ip neigh replace proxy 203.0.113.40 dev eth0",
	} {
		if !runner.ran(want) {
			t.Errorf("missing %q: %v", want, runner.commands)
		}
	}
	if got := strings.Join(runner.inputArgv, " "); got != "ip netns exec faas-agentgw nft -f -" {
		t.Fatalf("table loaded with %q", got)
	}
	if script := string(runner.input); !strings.Contains(script, "elements = { 10.78.8.2 : 203.0.113.40 }") ||
		!strings.Contains(script, "priority srcnat - 2") || !strings.Contains(script, `oifname "agwup-g" snat ip to ip saddr map @egress`) {
		t.Fatalf("table = %s", script)
	}
	if got := proxy.log(); len(got) != 1 || got[0] != "PUT 10.78.8.2 acct sb-vm-9 from 203.0.113.40" {
		t.Fatalf("registration = %v", got)
	}
	if p := netns.ActiveHostPolicyForRender(); len(p.AgentGatewayDedicated) != 1 || p.AgentGatewayDedicated[0] != testDedicated {
		t.Fatalf("host policy dedicated = %v", p.AgentGatewayDedicated)
	}
	// A dedicated session is never adopted across a vmmd restart: the
	// successor clears what this vmmd installed for it.
	inst := &Instance{Lease: lease, agentEgressIP: netip.MustParseAddr("10.78.8.2")}
	m.mu.Lock()
	adoptable := m.agentEgressAdoptableLocked(inst)
	m.mu.Unlock()
	if adoptable {
		t.Fatal("a session with a dedicated address is adoptable")
	}
	if m.tenantIPv6For(t.Context(), req) {
		t.Fatal("a dedicated session got IPv6")
	}

	// A second session of the account shares the address; the first's
	// failed boot leaves it in place for the second.
	req2, lease2 := dedicatedWake("vm-10")
	undo2, err := m.prepareAgentEgressWake(t.Context(), req2, lease2)
	if err != nil {
		t.Fatal(err)
	}
	undo()
	if err := m.syncAgentDedicatedEgress(t.Context()); err != nil {
		t.Fatal(err)
	}
	if runner.ran("ip route del 203.0.113.40/32") {
		t.Fatal("the address was removed while a session holds it")
	}
	if script := string(runner.input); !strings.Contains(script, "elements = { 10.78.8.3 : 203.0.113.40 }") {
		t.Fatalf("table after the first left = %s", script)
	}
	undo2()
	if err := m.syncAgentDedicatedEgress(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ip neigh del proxy 203.0.113.40 dev eth0", "ip route del 203.0.113.40/32 dev agwup-h",
		"ip -n faas-agentgw addr del 203.0.113.40/32 dev agwup-g"} {
		if !runner.ran(want) {
			t.Errorf("missing removal %q", want)
		}
	}
	if script := string(runner.input); strings.Contains(script, "elements") {
		t.Fatalf("table kept a mapping = %s", script)
	}
	if p := netns.ActiveHostPolicyForRender(); len(p.AgentGatewayDedicated) != 0 {
		t.Fatalf("host policy kept %v", p.AgentGatewayDedicated)
	}
}

func TestDedicatedEgressFailsClosed(t *testing.T) {
	t.Run("no gateway on the node", func(t *testing.T) {
		m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
		withAgentProxy(t, m, &fakeAgentProxy{})
		req, lease := dedicatedWake("vm-9")
		if _, err := m.prepareAgentEgressWake(t.Context(), req, lease); !errors.Is(err, ErrDedicatedEgressUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("node egress", func(t *testing.T) {
		m := newTestManager(&fakeRunner{}, &fakeVMM{})
		req, lease := dedicatedWake("vm-9")
		if _, err := m.prepareAgentEgressWake(t.Context(), req, lease); !errors.Is(err, ErrDedicatedEgressUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("the gateway refuses the address", func(t *testing.T) {
		m, _, proxy := dedicatedTestManager(t)
		proxy.failRegister = true
		req, lease := dedicatedWake("vm-9")
		if _, err := m.prepareAgentEgressWake(t.Context(), req, lease); !errors.Is(err, ErrDedicatedEgressUnavailable) {
			t.Fatalf("err = %v", err)
		}
		m.mu.Lock()
		left := len(m.agentDedicatedPairsLocked())
		m.mu.Unlock()
		if left != 0 {
			t.Fatal("a refused session kept its mapping")
		}
	})
	t.Run("a mode without egress", func(t *testing.T) {
		m, _, _ := dedicatedTestManager(t)
		req, lease := dedicatedWake("vm-9")
		req.sandboxNetwork = api.SandboxNetworkNone
		if _, err := m.prepareAgentEgressWake(t.Context(), req, lease); !errors.Is(err, ErrDedicatedEgressUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestDedicatedEgressConfigAndCleanup(t *testing.T) {
	for name, d := range map[string]AgentDedicatedEgress{
		"no namespace":   {HostIface: "agwup-h", PeerIface: "agwup-g", PeerAddr: netip.MustParseAddr("10.79.255.6"), PublicIface: "eth0"},
		"no peer addr":   {Netns: "faas-agentgw", HostIface: "agwup-h", PeerIface: "agwup-g", PublicIface: "eth0"},
		"long interface": {Netns: "faas-agentgw", HostIface: "agwup-h", PeerIface: "agwup-gateway1", PeerAddr: netip.MustParseAddr("10.79.255.6"), PublicIface: "eth0"},
	} {
		if err := d.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	out := []byte("7: agwup-g    inet 10.79.255.6/30 scope global agwup-g\n" +
		"7: agwup-g    inet 203.0.113.40/32 scope global agwup-g:sd\n" +
		"7: agwup-g    inet 198.51.100.9/32 scope global agwup-g\n")
	if got := labeledHostAddrs(out, "agwup-g:sd"); len(got) != 1 || got[0] != testDedicated {
		t.Fatalf("labeled = %v", got)
	}
}

// adr: 20261230090000 — the host's route comes first, so a proxy that can bind
// a sandbox's edge address also gets its answers back.
func TestAgentEdgeSourcesAreRouted(t *testing.T) {
	m, runner, _ := dedicatedTestManager(t)
	if err := m.SyncAgentEdgeSources(t.Context()); err != nil || len(runner.commands) != 0 {
		t.Fatalf("without a range: %v, ran %v", err, runner.commands)
	}
	m.agentEgress.cfg.Dedicated.EdgeSources = netip.MustParsePrefix("10.79.248.0/22")
	if err := m.SyncAgentEdgeSources(t.Context()); err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, argv := range runner.commands {
		ran = append(ran, strings.Join(argv, " "))
	}
	host := slices.Index(ran, "ip route replace 10.79.248.0/22 via 10.79.255.6 dev agwup-h")
	ns := slices.Index(ran, "ip -n faas-agentgw route replace local 10.79.248.0/22 dev lo")
	if host < 0 || ns < host {
		t.Fatalf("ran %v", ran)
	}
}

// A sync that waited for another one must not remove the address a session
// took meanwhile.
func TestDedicatedEgressSyncReadsCurrentSessions(t *testing.T) {
	m, runner, _ := dedicatedTestManager(t)
	s := &m.agentEgress
	s.dedicatedMu.Lock() // another session's sync is running.
	synced := make(chan error, 1)
	go func() { synced <- m.syncAgentDedicatedEgress(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	m.mu.Lock()
	addr, ok := s.allocateLocked("vm-9")
	s.dedicated[addr] = testDedicated
	m.mu.Unlock()
	s.dedicatedInstalled = map[netip.Addr]bool{testDedicated: true}
	s.dedicatedMu.Unlock()
	if err := <-synced; err != nil || !ok {
		t.Fatalf("sync: %v, allocated %v", err, ok)
	}
	if runner.ran("ip route del 203.0.113.40/32") {
		t.Fatal("a waiting sync removed a live session's address")
	}
	if script := string(runner.input); !strings.Contains(script, ": 203.0.113.40 }") {
		t.Fatalf("table lost the session = %s", script)
	}
}
