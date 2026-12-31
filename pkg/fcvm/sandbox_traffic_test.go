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
	// queued answers come first, one a call.
	queued []agentproxy.TrafficBatch
}

func (p *trafficTestProxy) Traffic(_ context.Context, _ netip.Addr, ack int64) (agentproxy.TrafficBatch, error) {
	p.acks = append(p.acks, ack)
	if len(p.queued) > 0 {
		b := p.queued[0]
		p.queued = p.queued[1:]
		return b, nil
	}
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
	// A batch sent again is followed by what came since: the VM may end.
	proxy.err, proxy.queued = nil, []agentproxy.TrafficBatch{
		{Seq: 8, Resent: true, Groups: []agentproxy.TrafficGroup{{Host: "lost.example.com"}}, RefusalsDropped: 1},
		{Seq: 9, Groups: []agentproxy.TrafficGroup{{Host: "since.example.com"}}, RefusalsDropped: 2}}
	if b = collect(); len(b.Groups) != 2 || b.Groups[1].Host != "since.example.com" || b.RefusalsDropped != 3 {
		t.Fatalf("after a lost answer: %+v", b)
	}
	if n := len(proxy.acks); n != 6 || proxy.acks[4] != 7 || proxy.acks[5] != 8 {
		t.Fatalf("acks %v", proxy.acks)
	}
	proxy.acks = proxy.acks[:4]
	// A name a guest asks for can hold any bytes.
	inst.traffic.refuse("a\xffb", SandboxWebRefusedPolicy, time.Now())
	if b = collect(); len(b.Refusals) != 1 || b.Refusals[0].Host != "" {
		t.Fatalf("a malformed name: %+v", b.Refusals)
	}
	proxy.acks = proxy.acks[:4]
	if len(proxy.acks) != 4 || proxy.acks[0] != agentproxy.TrafficAckAll || proxy.acks[1] != 7 || proxy.acks[3] != 7 {
		t.Fatalf("acks %v", proxy.acks)
	}
	if b, err := m.CollectSandboxTraffic(t.Context(), "gone"); err != nil || len(b.Groups)+len(b.Refusals) != 0 {
		t.Fatalf("no such session: %+v, %v", b, err)
	}
}

// With the log on, a session's count starts with its VM: the first report
// holds what it did before its owner first asked, such as in its commands.
func TestSandboxTrafficFromBoot(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	m := newTestManager(&fakeInputRunner{}, &sandboxTestVMM{fakeVMM: &fakeVMM{}})
	db := netns.EgressFlow{Addr: netip.MustParseAddr("8.8.8.8"), Protocol: "tcp", Port: 5432}
	m.sandboxPorts = sandboxPortLists{traffic: func(context.Context, string) ([]netns.SandboxTrafficFlow, error) {
		return []netns.SandboxTrafficFlow{{EgressFlow: db, Connections: 2, BytesUp: 5}}, nil
	}, blocked: func(context.Context, string) ([]netns.EgressFlow, error) {
		return []netns.EgressFlow{{Addr: db.Addr, Protocol: "tcp", Port: 22}}, nil
	}}
	req := webSandboxWake("sbx-boot")
	req.EgressDeny, req.TrafficLog = []string{"evil-site.com"}, true
	inst, err := m.WakeSandbox(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "sbx-boot") })
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	_ = m.AllowResolvedEgressNamed(t.Context(), inst.Net.HostIP, owner, "evil-site.com", []netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0)
	b, err := m.CollectSandboxTraffic(t.Context(), "sbx-boot")
	if err != nil || len(b.Groups) != 1 || b.Groups[0].Connections != 2 || len(b.Refusals) != 2 {
		t.Fatalf("the first report = %+v, %v", b, err)
	}
	if b, err = m.CollectSandboxTraffic(t.Context(), "sbx-boot"); err != nil || len(b.Groups)+len(b.Refusals) != 0 {
		t.Fatalf("the second = %+v, %v", b, err)
	}
}

// bootTrafficProxy is a gateway that also answers the traffic log.
type bootTrafficProxy struct {
	*fakeAgentProxy
	traffic trafficTestProxy
}

func (p *bootTrafficProxy) Traffic(ctx context.Context, addr netip.Addr, ack int64) (agentproxy.TrafficBatch, error) {
	return p.traffic.Traffic(ctx, addr, ack)
}

func TestGatewayCountsFromTheRegistration(t *testing.T) {
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	proxy := &bootTrafficProxy{fakeAgentProxy: &fakeAgentProxy{}, traffic: trafficTestProxy{err: errors.New("unreachable")}}
	withAgentProxy(t, m, proxy.fakeAgentProxy)
	m.agentEgress.cfg.Proxy = proxy
	for i, id := range []string{"vm-9", "vm-10"} {
		req, lease := agentWake(id)
		req.sandboxTrafficLog = i == 1
		if _, err := m.prepareAgentEgressWake(t.Context(), req, lease); err != nil {
			t.Fatalf("the log must never stop a session: %v", err)
		}
		if len(proxy.traffic.acks) != i {
			t.Fatalf("after %s the gateway was asked %v", id, proxy.traffic.acks)
		}
	}
	if proxy.traffic.acks[0] != agentproxy.TrafficAckAll || sandboxTrafficFromBoot(WakeRequest{sandboxTrafficLog: true}) != nil {
		t.Fatalf("acks %v, or a session without web egress has a log", proxy.traffic.acks)
	}
}
