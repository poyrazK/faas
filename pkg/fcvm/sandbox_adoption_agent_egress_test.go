package fcvm

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
)

// adr: 20261122132055 amendment "adoption across a vmmd restart" — a session
// on the agent tunnel is journaled with its address when its gateway
// registration holds no secret; one with a customer proxy or a credential
// broker stays an execution and is evacuated at a restart.
func TestSandboxAdoptionOfAgentTunnelSessions(t *testing.T) {
	addr := netip.MustParseAddr("10.78.8.2")
	tests := []struct {
		name  string
		proxy bool
		reg   *agentEgressRegistration
		want  bool
	}{
		{"gateway without proxy", false, nil, true},
		{"registered, nothing secret", true, &agentEgressRegistration{instance: idLive, accountID: "acct-1", sandboxID: "sbx-1"}, true},
		{"customer proxy", true, &agentEgressRegistration{instance: idLive, upstream: "http://u:p@proxy.example:3128"}, false},
		{"credential broker", true, &agentEgressRegistration{instance: idLive, broker: &agentproxy.BrokerSpec{}}, false},
		{"another VM's registration", true, &agentEgressRegistration{instance: "vm-other"}, false},
		{"not registered", true, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
			if tc.proxy {
				withAgentProxy(t, m, &fakeAgentProxy{})
			}
			m.adoptSandboxSessions = true
			inst := sandboxAdoptionInstance()
			inst.agentEgressIP = addr
			m.agentEgress.addrs[addr] = idLive
			if tc.reg != nil {
				m.agentEgress.registered[addr] = *tc.reg
			}
			block := m.adoptionBlockFor(inst, time.Now())
			if !tc.want {
				if block.Kind != adoptionKindExecution || block.Sandbox != nil {
					t.Fatalf("block kind %q sandbox %s; want an execution", block.Kind, block.Sandbox)
				}
				return
			}
			if block.Kind != adoptionKindSandbox {
				t.Fatalf("block kind %q; want sandbox", block.Kind)
			}
			got, err := decodeSandboxAdoption(&block)
			if err != nil {
				t.Fatal(err)
			}
			if got.AgentEgressIP != addr.String() {
				t.Fatalf("agent egress address = %q; want %s", got.AgentEgressIP, addr)
			}
		})
	}
}

func TestDecodeSandboxAdoptionAgentEgressAddress(t *testing.T) {
	for _, tc := range []struct{ name, block string }{
		{"not an address", `{"sandbox_id":"s1","network":"web","agent_egress_ip":"nope","session":{}}`},
		{"IPv6", `{"sandbox_id":"s1","network":"web","agent_egress_ip":"fd00::2","session":{}}`},
		{"without network", `{"sandbox_id":"s1","agent_egress_ip":"10.78.8.2","session":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &resourceAdoption{Kind: adoptionKindSandbox, Sandbox: json.RawMessage(tc.block)}
			a.Instance.AccountID = "acct-1"
			if _, err := decodeSandboxAdoption(a); err == nil {
				t.Fatal("decodeSandboxAdoption accepted the block")
			}
		})
	}
}

// An adopted tunnel session gets its address back and is registered with
// the proxy before it is live, and a failure leaves nothing held.
func TestAdoptAgentEgress(t *testing.T) {
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	proxy := &fakeAgentProxy{unregistered: make(chan netip.Addr, 4)}
	withAgentProxy(t, m, proxy)
	inst := sandboxAdoptionInstance()

	for _, bad := range []string{"10.78.8.0", "10.78.8.1", "10.78.11.255", "10.79.0.2", "garbage"} {
		if err := m.adoptAgentEgress(t.Context(), inst, bad); err == nil {
			t.Fatalf("adopted address %q outside the slice's VM addresses", bad)
		}
	}
	m.mu.Lock()
	m.agentEgress.addrs[netip.MustParseAddr("10.78.8.9")] = "vm-other"
	m.mu.Unlock()
	if err := m.adoptAgentEgress(t.Context(), inst, "10.78.8.9"); err == nil || !strings.Contains(err.Error(), "held by") {
		t.Fatalf("adopted an address another VM holds: %v", err)
	}
	if got := proxy.log(); len(got) != 0 {
		t.Fatalf("refused adoptions called the proxy: %v", got)
	}

	if err := m.adoptAgentEgress(t.Context(), inst, "10.78.8.7"); err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddr("10.78.8.7")
	m.mu.Lock()
	owner := m.agentEgress.addrs[addr]
	reg, registered := m.agentEgress.registered[addr]
	adoptable := m.agentEgressAdoptableLocked(inst)
	m.mu.Unlock()
	if inst.agentEgressIP != addr || owner != idLive || !registered || reg.instance != idLive || !adoptable {
		t.Fatalf("adopted: ip=%v owner=%q registered=%v %+v adoptable=%v", inst.agentEgressIP, owner, registered, reg, adoptable)
	}
	if got := proxy.log(); !slices.Equal(got, []string{"PUT 10.78.8.7 acct-1 sbx-1"}) {
		t.Fatalf("proxy calls = %v", got)
	}
	m.mu.Lock()
	rules := m.agentEgressRulesLocked()
	m.mu.Unlock()
	if len(rules) != 0 {
		t.Fatalf("rules before the session is live = %+v", rules)
	}
	m.mu.Lock()
	m.live[idLive] = inst
	rules = m.agentEgressRulesLocked()
	m.mu.Unlock()
	if len(rules) != 1 || rules[0].AgentIP != addr || rules[0].PerVMHostIP != inst.Lease.HostIP || rules[0].SandboxID != "sbx-1" {
		t.Fatalf("host rules of the adopted session = %+v", rules)
	}

	// An adoption that fails later gives the address back through the proxy.
	m.mu.Lock()
	delete(m.live, idLive)
	m.mu.Unlock()
	m.releaseAdoptedAgentEgress(inst)
	select {
	case got := <-proxy.unregistered:
		if got != addr {
			t.Fatalf("unregistered %s; want %s", got, addr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("released address never removed from the proxy")
	}
	if inst.agentEgressIP.IsValid() {
		t.Fatal("released session keeps its address")
	}
}

func TestAdoptAgentEgressFailsClosed(t *testing.T) {
	t.Run("gateway off", func(t *testing.T) {
		m := newTestManager(&fakeRunner{}, &fakeVMM{})
		if err := m.adoptAgentEgress(t.Context(), sandboxAdoptionInstance(), "10.78.8.2"); err == nil {
			t.Fatal("adopted a tunnel session with the gateway off")
		}
	})
	t.Run("proxy refuses", func(t *testing.T) {
		m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
		proxy := &fakeAgentProxy{failRegister: true, unregistered: make(chan netip.Addr, 1)}
		withAgentProxy(t, m, proxy)
		inst := sandboxAdoptionInstance()
		if err := m.adoptAgentEgress(t.Context(), inst, "10.78.8.2"); err == nil {
			t.Fatal("adopted a session the proxy could not register")
		}
		if inst.agentEgressIP.IsValid() {
			t.Fatal("unregistered session holds its address")
		}
		m.mu.Lock()
		owner, held := m.agentEgress.addrs[netip.MustParseAddr("10.78.8.2")]
		m.mu.Unlock()
		if held && owner != "" {
			t.Fatalf("address still owned by %q", owner)
		}
	})
}
