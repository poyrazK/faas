//go:build metal

// adr: 20261210094342 §4 — a running web session's domain policy changes in
// place: an address only a now-refused name holds leaves the VM's egress
// sets at once, its open flows are cut, the refused name is not granted
// again, an address an allowed name holds stays reachable, and widening the
// policy lets the name back in.
package fcvm

import (
	"context"
	"net/netip"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// conntrackTo lists the VM namespace's tracked flows to addr.
func conntrackTo(t *testing.T, namespace, addr string) string {
	t.Helper()
	out, err := exec.Command("ip", "netns", "exec", namespace, "conntrack", "-L", "-d", addr).Output()
	if err != nil {
		t.Fatalf("conntrack -L -d %s in %s: %v", addr, namespace, err)
	}
	return strings.TrimSpace(string(out))
}

func TestMetalSandboxNetworkUpdate(t *testing.T) {
	if _, err := exec.LookPath("conntrack"); err != nil {
		t.Skip("conntrack is not installed on this host")
	}
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-web-update")
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	grant := func(name, addr string) error {
		return m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, name, []netip.Addr{netip.MustParseAddr(addr)}, time.Minute, 0)
	}
	if err := grant("one.one.one.one", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if err := grant("dns.google", "8.8.8.8"); err != nil {
		t.Fatal(err)
	}
	probe := sandboxWebProbe + "1.1.1.1:443 8.8.8.8:443"
	if out, _ := rootExec(t, m, req.Instance, req.SandboxID, probe); out != "1.1.1.1 443 open\n8.8.8.8 443 open\n" {
		t.Fatalf("before the update:\n%s", out)
	}

	// An open flow to the address the update revokes.
	hold := `setsid python3 -c 'import socket,time; s=socket.create_connection(("1.1.1.1",443)); time.sleep(120)' </dev/null >/dev/null 2>&1 & sleep 2; echo held`
	if out, code := rootExec(t, m, req.Instance, req.SandboxID, hold); code != 0 || !strings.Contains(out, "held") {
		t.Fatalf("hold a flow (exit %d): %q", code, out)
	}
	if conntrackTo(t, inst.Net.Netns, "1.1.1.1") == "" {
		t.Fatal("the held flow is not tracked")
	}

	begun := time.Now()
	if err := m.UpdateSandboxNetwork(ctx, req.Instance, SandboxNetworkUpdate{Revision: 1, EgressAllow: []string{"dns.google"}}); err != nil {
		t.Fatalf("update: %v", err)
	}
	t.Logf("update applied in %d ms", time.Since(begun).Milliseconds())
	if flows := conntrackTo(t, inst.Net.Netns, "1.1.1.1"); flows != "" {
		t.Fatalf("flows to the revoked address survived the update:\n%s", flows)
	}
	if out, _ := rootExec(t, m, req.Instance, req.SandboxID, probe); out != "1.1.1.1 443 closed\n8.8.8.8 443 open\n" {
		t.Fatalf("after narrowing to dns.google:\n%s", out)
	}
	if err := grant("one.one.one.one", "1.1.1.1"); err == nil {
		t.Fatal("the narrowed policy granted one.one.one.one again")
	}

	// Widening: no session rules, so the name is granted again.
	if err := m.UpdateSandboxNetwork(ctx, req.Instance, SandboxNetworkUpdate{Revision: 2}); err != nil {
		t.Fatalf("widen: %v", err)
	}
	if err := grant("one.one.one.one", "1.1.1.1"); err != nil {
		t.Fatalf("grant after widening: %v", err)
	}
	if out, _ := rootExec(t, m, req.Instance, req.SandboxID, probe); out != "1.1.1.1 443 open\n8.8.8.8 443 open\n" {
		t.Fatalf("after widening:\n%s", out)
	}
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
}
