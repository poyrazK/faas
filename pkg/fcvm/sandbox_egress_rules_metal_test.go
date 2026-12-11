//go:build metal

// adr: 20261211105334 §3 — on a real VM, a range rule opens its range on its
// port only, a domain rule with a port opens its answered addresses on that
// port only, a deny range wins over a grant, and a live update moves both.
package fcvm

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

func TestMetalSandboxPortAndRangeRules(t *testing.T) {
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-web-rules")
	// Cloudflare's resolvers answer 80 and 443 on their addresses.
	req.EgressAllow = []string{"1.0.0.0/24:443", "one.one.one.one:80"}
	req.EgressDeny = []string{"1.1.1.2/32"}
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	probe := func(want string, targets string) {
		t.Helper()
		out, code := rootExec(t, m, req.Instance, req.SandboxID, sandboxWebProbe+targets)
		if code != 0 || out != want {
			t.Fatalf("probe %s (exit %d):\n%s\nwant:\n%s", targets, code, out, want)
		}
	}

	// The range is open on its port before any lookup; nothing else is.
	probe("1.0.0.1 443 open\n1.0.0.1 80 closed\n1.1.1.1 80 closed\n1.1.1.1 443 closed\n",
		"1.0.0.1:443 1.0.0.1:80 1.1.1.1:80 1.1.1.1:443")

	// A name only a port rule opens: its addresses on that port, not 443;
	// the deny range keeps 1.1.1.2 closed though the answer held it.
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, "one.one.one.one",
		[]netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("1.1.1.2")}, time.Minute, 0); err != nil {
		t.Fatalf("grant: %v", err)
	}
	probe("1.1.1.1 80 open\n1.1.1.1 443 closed\n1.1.1.2 80 closed\n", "1.1.1.1:80 1.1.1.1:443 1.1.1.2:80")

	// A live update drops the range and opens the name on the web ports.
	if err := m.UpdateSandboxNetwork(ctx, req.Instance, SandboxNetworkUpdate{Revision: 1, EgressAllow: []string{"one.one.one.one"}}); err != nil {
		t.Fatalf("update: %v", err)
	}
	probe("1.0.0.1 443 closed\n1.1.1.1 443 open\n1.1.1.1 80 open\n1.1.1.2 80 open\n", "1.0.0.1:443 1.1.1.1:443 1.1.1.1:80 1.1.1.2:80")
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
}
