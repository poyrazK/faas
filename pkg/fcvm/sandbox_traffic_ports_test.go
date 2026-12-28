// adr: 20261228185458 §3 — a collection holds how a session's other-port
// counters grew, by the name it resolved, and what its firewall blocked.
package fcvm

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/netns"
)

func TestCollectSandboxPorts(t *testing.T) {
	flow := func(addr, proto string, port uint16) netns.EgressFlow {
		return netns.EgressFlow{Addr: netip.MustParseAddr(addr), Protocol: proto, Port: port}
	}
	var traffic []netns.SandboxTrafficFlow
	var blocked []netns.EgressFlow
	at := time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)
	m := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	m.sandboxPorts = sandboxPortLists{now: func() time.Time { return at },
		traffic: func(context.Context, string) ([]netns.SandboxTrafficFlow, error) { return slices.Clone(traffic), nil },
		blocked: func(context.Context, string) ([]netns.EgressFlow, error) { return slices.Clone(blocked), nil }}
	inst := sbnWebInstance()
	inst.Net.SandboxWeb, inst.Net.Netns = true, "fc-sbx"
	inst.sandboxGrantNames = nil
	recordSandboxGrantNames(inst, "db.example.com", []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("8.8.4.4")})
	recordSandboxGrantNames(inst, "a.example.com", []netip.Addr{netip.MustParseAddr("9.9.9.9")})
	recordSandboxGrantNames(inst, "b.example.com", []netip.Addr{netip.MustParseAddr("9.9.9.9")})
	m.mu.Lock()
	m.live["sbx"] = inst
	m.mu.Unlock()
	collect := func() agentproxy.TrafficBatch {
		t.Helper()
		b, err := m.CollectSandboxTraffic(t.Context(), "sbx")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	db, db2, shared, resolver := flow("8.8.8.8", "tcp", 5432), flow("8.8.4.4", "tcp", 5432), flow("9.9.9.9", "udp", 3478), flow("10.100.0.1", "udp", 53)
	traffic = []netns.SandboxTrafficFlow{{EgressFlow: db, Connections: 5, BytesUp: 50, BytesDown: 500}}
	blocked = []netns.EgressFlow{flow("1.1.1.1", "tcp", 22)}
	if b := collect(); len(b.Groups)+len(b.Refusals) != 0 {
		t.Fatalf("the first collection reported %+v", b)
	}
	traffic = []netns.SandboxTrafficFlow{{EgressFlow: db, Connections: 7, BytesUp: 80, BytesDown: 900}, {EgressFlow: db2, Connections: 1, BytesUp: 1, BytesDown: 2},
		{EgressFlow: shared, Connections: 1, BytesUp: 9}, {EgressFlow: resolver, Connections: 4, BytesUp: 4}}
	blocked = append(blocked, flow("1.1.1.1", "tcp", 2222), flow("10.0.0.5", "tcp", 80), flow("1.1.1.1", "tcp", 587))
	b := collect()
	minute := at.Truncate(time.Minute)
	want := []agentproxy.TrafficGroup{
		{Minute: minute, Host: "9.9.9.9", Port: 3478, Protocol: "udp", Result: "allowed", Connections: 1, BytesUp: 9},
		{Minute: minute, Host: "db.example.com", Port: 5432, Protocol: "tcp", Result: "allowed", Connections: 3, BytesUp: 31, BytesDown: 402}}
	if !slices.Equal(b.Groups, want) {
		t.Fatalf("groups = %+v\nwant %+v", b.Groups, want)
	}
	reasons := map[int]string{}
	for _, r := range b.Refusals {
		reasons[r.Port] = r.Reason
	}
	if len(b.Refusals) != 3 || reasons[2222] != SandboxWebRefusedPolicy || reasons[80] != SandboxWebRefusedPlatform || reasons[587] != SandboxWebRefusedPlatform {
		t.Fatalf("refusals = %+v", b.Refusals)
	}
	// An expired element starts again from zero.
	traffic = []netns.SandboxTrafficFlow{{EgressFlow: db, Connections: 1, BytesUp: 10, BytesDown: 20}}
	if b = collect(); len(b.Refusals) != 0 || len(b.Groups) != 1 || b.Groups[0].Connections != 1 || b.Groups[0].BytesDown != 20 {
		t.Fatalf("after an element expired = %+v", b)
	}
}
