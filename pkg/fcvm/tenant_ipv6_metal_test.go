//go:build metal

// adr: 20261213134629 §2–§4 — on a real VM with IPv6 on, a web session's
// guest holds fd00:fa::2/126, reaches an IPv6 host it was granted through
// NAT66 to its per-VM address, cannot reach one it was not granted, and the
// tap guard drops (and counts) IPv6 from any other guest address while its
// own neighbour discovery passes uncounted.
//
// The test host needs no IPv6 uplink: a documentation-range address on a
// dummy interface stands in for the internet host, and the host firewall's
// existing br-tenants :443 input rule lets the session reach it.
package fcvm

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

const (
	ipv6MetalHost   = "2001:db8:fa::1"
	ipv6MetalDenied = "2001:db8:fa::2"
	ipv6MetalDummy  = "faas6test0"
)

// ipv6Probe connects to "host port" pairs over whichever family the host
// is, and prints open or closed for each.
const ipv6Probe = `python3 -c '
import socket, sys
args = sys.argv[1:]
for host, port in zip(args[0::2], args[1::2]):
    try:
        socket.create_connection((host, int(port)), 3).close(); print(host, port, "open")
    except Exception:
        print(host, port, "closed")
' `

func TestMetalTenantIPv6WebSession(t *testing.T) {
	m, base := newWebMetalManager(t)
	m.WithTenantIPv6(true)
	ctx := context.Background()
	prepareIPv6MetalHost(t, m)

	req := webMetalWake(t, base, "sbx-ipv6")
	req.EgressAllow = []string{"v6.example.com"}
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if !inst.Net.IPv6 {
		t.Fatal("the session's network has IPv6 off")
	}
	exec6 := func(script string) string {
		t.Helper()
		out, code := rootExec(t, m, req.Instance, req.SandboxID, script)
		if code != 0 {
			t.Fatalf("%s (exit %d):\n%s", script, code, out)
		}
		return out
	}

	if out := exec6("ip -6 addr show dev eth0 scope global; ip -6 route show default"); !strings.Contains(out, "fd00:fa::2/126") || !strings.Contains(out, "via fd00:fa::1") {
		t.Fatalf("guest IPv6 link:\n%s", out)
	}
	drops := guardDrops(t, inst.Net.Netns)

	// Nothing is granted yet: the DNS gate holds IPv6 as it holds IPv4.
	if out := exec6(ipv6Probe + ipv6MetalHost + " 443"); out != ipv6MetalHost+" 443 closed\n" {
		t.Fatalf("before the grant:\n%s", out)
	}
	// guest-init's stage line confirms the link, so the resolver gives the
	// session AAAA answers (ADR-20261213134629 §5, §8).
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if id, ok := m.ResolveServiceCaller(inst.Net.HostIP); ok && id.IPv6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the resolver never heard the session's IPv6")
		}
	}
	owner := resolvedOwner(t, m, inst.Net.HostIP)
	if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, "v6.example.com", []netip.Addr{netip.MustParseAddr(ipv6MetalHost)}, time.Minute, 0); err != nil {
		t.Fatalf("grant: %v", err)
	}
	want := ipv6MetalHost + " 443 open\n" + ipv6MetalDenied + " 443 closed\n"
	if out := exec6(ipv6Probe + ipv6MetalHost + " 443 " + ipv6MetalDenied + " 443"); out != want {
		t.Fatalf("after the grant:\n%s\nwant:\n%s", out, want)
	}
	if got := guardDrops(t, inst.Net.Netns); got != drops {
		t.Fatalf("ordinary IPv6 traffic counted %d spoofed frames", got-drops)
	}

	// Root in the guest moves to another inner address: the guard drops it.
	// eth0 skips duplicate detection already (accept_dad=0); the image's
	// busybox ip knows no nodad.
	exec6("ip -6 addr add fd00:fa::3/126 dev eth0")
	if out := exec6(`python3 -c '
import socket
s = socket.socket(socket.AF_INET6); s.settimeout(3); s.bind(("fd00:fa::3", 0))
try:
    s.connect(("` + ipv6MetalHost + `", 443)); print("open")
except Exception:
    print("closed")
'`); out != "closed\n" {
		t.Fatalf("spoofed source: %s", out)
	}
	if got := guardDrops(t, inst.Net.Netns); got <= drops {
		t.Fatalf("the guard counted no spoofed IPv6 frame (%d)", got)
	}
}

// ipv6MetalSources records the source address of every connection the
// stand-in IPv6 hosts accept.
type ipv6MetalSources struct {
	mu   sync.Mutex
	seen map[netip.Addr]int
}

// counts returns how many connections came from each source so far.
func (s *ipv6MetalSources) counts() map[netip.Addr]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[netip.Addr]int, len(s.seen))
	for a, n := range s.seen {
		out[a] = n
	}
	return out
}

// waitFor waits until more than after connections came from src.
func (s *ipv6MetalSources) waitFor(t *testing.T, src netip.Addr, after int, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); ; time.Sleep(100 * time.Millisecond) {
		s.mu.Lock()
		n := s.seen[src]
		all := fmt.Sprint(s.seen)
		s.mu.Unlock()
		if n > after {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no new IPv6 connection from %s within %s (had %d); sources seen: %s", src, within, after, all)
		}
	}
}

// prepareIPv6MetalHost readies the host for IPv6 egress as vmmd does at
// start-up, and stands in for two internet hosts (ipv6MetalHost,
// ipv6MetalDenied) listening on :443 on a dummy interface.
func prepareIPv6MetalHost(t *testing.T, m *Manager) *ipv6MetalSources {
	t.Helper()
	ctx := context.Background()
	mustRun := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	bridge6 := netip.PrefixFrom(netns.TenantIPv6Addr(netns.DefaultHostBridgeIP), netns.TenantIPv6Prefix.Bits()).String()
	const forwarding = "/proc/sys/net/ipv6/conf/all/forwarding"
	if prior, err := os.ReadFile(forwarding); err == nil && strings.TrimSpace(string(prior)) != "1" {
		mustRun("sysctl", "-qw", "net.ipv6.conf.all.forwarding=1")
		t.Cleanup(func() { _ = os.WriteFile(forwarding, prior, 0o644) })
	}
	// vmmd's own start-up step, which ensureTenantIPv6Bridge relies on.
	if err := m.PrepareTenantIPv6Bridge(ctx, netns.DefaultHostBridgeIP); err != nil {
		t.Fatalf("prepare the bridge: %v", err)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "-6", "addr", "del", bridge6, "dev", netns.TenantBridge).Run() })
	mustRun("ip", "link", "add", ipv6MetalDummy, "type", "dummy")
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", ipv6MetalDummy).Run() })
	for _, a := range []string{ipv6MetalHost, ipv6MetalDenied} {
		mustRun("ip", "-6", "addr", "add", a+"/128", "dev", ipv6MetalDummy, "nodad")
	}
	mustRun("ip", "link", "set", ipv6MetalDummy, "up")
	src := &ipv6MetalSources{seen: map[netip.Addr]int{}}
	for _, a := range []string{ipv6MetalHost, ipv6MetalDenied} {
		ln, err := net.Listen("tcp6", "["+a+"]:443")
		if err != nil {
			t.Fatalf("listen on %s: %v", a, err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				if ap, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
					src.mu.Lock()
					src.seen[ap.Addr().Unmap()]++
					src.mu.Unlock()
				}
				_ = c.Close()
			}
		}()
	}
	return src
}
