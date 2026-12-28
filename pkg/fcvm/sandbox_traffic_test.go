// adr: 20261228185458 §4 — a session's collection holds the gateway's
// traffic, acknowledged by the next one, and the lookups vmmd refused.
package fcvm

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/netns"
)

type trafficTestProxy struct {
	AgentEgressProxy
	acks  []int64
	batch agentproxy.TrafficBatch
	err   error
}

func (p *trafficTestProxy) Traffic(_ context.Context, _ netip.Addr, ack int64) (agentproxy.TrafficBatch, error) {
	p.acks = append(p.acks, ack)
	return p.batch, p.err
}

func TestCollectSandboxTraffic(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	m := newTestManager(&fakeInputRunner{}, &sandboxTestVMM{fakeVMM: &fakeVMM{}})
	req := webSandboxWake("sbx-traffic")
	req.EgressDeny = []string{"evil-site.com"}
	inst, err := m.WakeSandbox(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-traffic") })
	m.sandboxPorts = sandboxPortLists{traffic: func(context.Context, string) ([]netns.SandboxTrafficFlow, error) { return nil, nil },
		blocked: func(context.Context, string) ([]netns.EgressFlow, error) { return nil, nil }}
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	lookup := func(name string) error {
		return m.AllowResolvedEgressNamed(t.Context(), inst.Net.HostIP, owner, name, []netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0)
	}
	collect := func() agentproxy.TrafficBatch {
		t.Helper()
		b, err := m.CollectSandboxTraffic(t.Context(), "sbx-traffic")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Nothing is kept before the owner first asks.
	if lookup("www.evil-site.com") == nil {
		t.Fatal("the policy did not refuse")
	}
	if b := collect(); len(b.Refusals) != 0 {
		t.Fatalf("before the log started: %+v", b)
	}
	proxy := &trafficTestProxy{batch: agentproxy.TrafficBatch{Seq: 7, Groups: []agentproxy.TrafficGroup{{Host: "example.com", Connections: 1}}}}
	m.mu.Lock()
	m.agentEgress.cfg = &AgentEgressConfig{Proxy: proxy}
	inst.agentEgressIP = netip.MustParseAddr("10.78.8.2")
	m.mu.Unlock()
	t.Cleanup(func() {
		m.mu.Lock()
		m.agentEgress.cfg = nil
		m.mu.Unlock()
	})
	// A resolver asks for A and AAAA: one refusal.
	for range 2 {
		if lookup("www.evil-site.com") == nil {
			t.Fatal("the policy did not refuse")
		}
	}
	b := collect()
	if len(b.Groups) != 1 || len(b.Refusals) != 1 || b.Refusals[0].Host != "www.evil-site.com" || b.Refusals[0].Reason != SandboxWebRefusedPolicy || b.Refusals[0].Port != 0 {
		t.Fatalf("collected %+v", b)
	}
	if b = collect(); len(b.Refusals) != 0 {
		t.Fatalf("a refusal was reported twice: %+v", b)
	}
	// A gateway that cannot be reached keeps its part; the lookups still go up.
	_ = lookup("www.evil-site.com")
	proxy.batch, proxy.err = agentproxy.TrafficBatch{}, errors.New("unreachable")
	if b, err := m.CollectSandboxTraffic(t.Context(), "sbx-traffic"); err == nil || len(b.Refusals) != 1 {
		t.Fatalf("with the gateway gone: %+v, %v", b, err)
	}
	// One from before the log has none.
	proxy.err = agentproxy.ErrNoTraffic
	collect()
	if len(proxy.acks) != 4 || proxy.acks[0] != agentproxy.TrafficAckAll || proxy.acks[1] != 7 || proxy.acks[3] != 7 {
		t.Fatalf("acks %v", proxy.acks)
	}
	if b, err := m.CollectSandboxTraffic(t.Context(), "gone"); err != nil || len(b.Groups)+len(b.Refusals) != 0 {
		t.Fatalf("no such session: %+v, %v", b, err)
	}
}
