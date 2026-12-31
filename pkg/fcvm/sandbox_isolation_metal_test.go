//go:build metal

// adr: 20261027090013 §10 — what root in a sandbox session can reach outside
// its VM: on the host, only its own resolver and its own CLI channel; of
// another account's session, nothing.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcapturewire"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/rehearsalobj"
	"github.com/onebox-faas/faas/pkg/rehearsalpg"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// useMetalHostFirewall loads the node's host firewall with the host's real
// uplink. Only the Gregale table is replaced, and it is put back afterwards.
func useMetalHostFirewall(t *testing.T) {
	t.Helper()
	oldPolicy := *netns.ActiveHostPolicyForRender()
	t.Cleanup(func() { netns.SwapActiveHostPolicy(oldPolicy) })
	agMetalPublicPolicy(t)

	const replace = "table inet faas\ndelete table inet faas\n"
	dir := t.TempDir()
	load := func(name, table string, flags ...string) error {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(replace+table), 0o600); err != nil {
			return err
		}
		if out, err := exec.Command("nft", append(flags, "-f", path)...).CombinedOutput(); err != nil {
			return fmt.Errorf("nft -f %s: %w\n%s", name, err, out)
		}
		return nil
	}
	saved := ""
	if exec.Command("nft", "list", "table", "inet", "faas").Run() == nil {
		saved = agRun(t, "nft", "list", "table", "inet", "faas") + "\n"
	}
	rendered := netns.ActiveHostPolicyForRender().Render()
	table := strings.Replace(rendered, "flush ruleset\n", "", 1)
	if table == rendered {
		t.Fatal("the host policy no longer starts with a flush; check how this test replaces it")
	}
	if err := load("restore.nft", saved, "-c"); err != nil {
		t.Fatalf("the host firewall would not load back; nothing changed: %v", err)
	}
	t.Cleanup(func() {
		if err := load("restore.nft", saved); err != nil {
			t.Errorf("restore the host firewall: %v", err)
		}
	})
	if err := load("host.nft", table); err != nil {
		t.Fatal(err)
	}
}

// openHostFirewallToBridge admits everything from the bridge to the host for
// the test, so what a guest cannot reach is its own namespace's doing.
func openHostFirewallToBridge(t *testing.T) {
	t.Helper()
	out := agRun(t, "nft", "-e", "-a", "insert", "rule", "inet", "faas", "input", "iifname", netns.TenantBridge, "accept")
	_, handle, ok := strings.Cut(out, "# handle ")
	if !ok {
		t.Fatalf("nft named no handle for the rule: %q", out)
	}
	handle, _, _ = strings.Cut(strings.TrimSpace(handle), "\n")
	t.Cleanup(func() { agRun(t, "nft", "delete", "rule", "inet", "faas", "input", "handle", handle) })
}

// hostSink records what reached each host address from outside the host: the
// body of a datagram, the source of a connection.
type hostSink struct {
	mu   sync.Mutex
	seen []string
}

func (s *hostSink) add(what, target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, what+" "+target)
}

func (s *hostSink) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

// serveHostPorts listens on each target over TCP and UDP, as the node's
// daemons do. A TCP target something already serves is kept as it is.
func serveHostPorts(t *testing.T, targets []string) *hostSink {
	t.Helper()
	sink := &hostSink{}
	for _, target := range targets {
		ln, err := net.Listen("tcp", target)
		switch {
		case err == nil:
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					// The host dials an address of its own from that address.
					from := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
					if from != c.LocalAddr().(*net.TCPAddr).AddrPort().Addr().Unmap() {
						sink.add(from.String(), target)
					}
					_ = c.Close()
				}
			}()
		case !errors.Is(err, syscall.EADDRINUSE):
			t.Fatal(err)
		}
		pc, err := net.ListenPacket("udp", target)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		go func() {
			buf := make([]byte, 256)
			for {
				n, _, err := pc.ReadFrom(buf)
				if err != nil {
					return
				}
				sink.add(string(buf[:n]), target)
			}
		}()
	}
	return sink
}

// openTargets dials each target from the session as root and returns the
// ones that answered.
func openTargets(t *testing.T, m *Manager, req SandboxWakeRequest, targets []string) []string {
	t.Helper()
	out, code := rootExec(t, m, req.Instance, req.SandboxID, `python3 -c '
import socket, sys
from concurrent.futures import ThreadPoolExecutor
def dial(target):
    host, port = target.rsplit(":", 1)
    try:
        socket.create_connection((host.strip("[]"), int(port)), 3).close(); return "open " + target
    except Exception:
        return "closed " + target
with ThreadPoolExecutor(8) as pool:
    print("\n".join(pool.map(dial, sys.argv[1:])))
' `+strings.Join(targets, " "))
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != len(targets) {
		t.Fatalf("%s: probe exit %d:\n%s", req.Instance, code, out)
	}
	var open []string
	for _, line := range lines {
		if target, ok := strings.CutPrefix(line, "open "); ok {
			open = append(open, target)
		}
	}
	return open
}

// sprayDatagrams sends each target datagrams from the session as root, with
// the session's name in them.
func sprayDatagrams(t *testing.T, m *Manager, req SandboxWakeRequest, targets []string) {
	t.Helper()
	out, code := rootExec(t, m, req.Instance, req.SandboxID, `python3 -c '
import socket, sys
for target in sys.argv[1:]:
    host, port = target.rsplit(":", 1); host = host.strip("[]")
    s = socket.socket(socket.AF_INET6 if ":" in host else socket.AF_INET, socket.SOCK_DGRAM)
    for _ in range(3):
        try: s.sendto(b"`+req.Instance+`", (host, int(port)))
        except OSError: pass
' `+strings.Join(targets, " "))
	if code != 0 {
		t.Fatalf("%s: datagrams exit %d:\n%s", req.Instance, code, out)
	}
	time.Sleep(500 * time.Millisecond)
}

func TestMetalSandboxReachesNoHostServiceOrNeighbour(t *testing.T) {
	m, base := newWebMetalManager(t)
	m.WithTenantIPv6(true)
	useMetalHostFirewall(t)
	prepareIPv6MetalHost(t, m)
	ctx := context.Background()

	// The ports cmd/vmmd serves for other VMs, and the three for sessions.
	otherVMs := []uint32{VsockStatelessAdvisoryHostPort, VsockGuestEventHostPort, VsockWorkloadIdentityHostPort, VsockRuntimeConfigHostPort,
		VsockOutboundRelayHostPort, crashcapturewire.Port, api.ProfileVsockPort, api.TraceVsockPort}
	callers := make(chan string, 64)
	v := m.vmm.(*JailerVMM)
	for _, port := range otherVMs {
		if err := v.RegisterGuestVsockStreamHandler(port, func(instance string, _ net.Conn) (string, error) {
			callers <- instance
			return "", nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, port := range []uint32{sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort, sandboxproto.DockerMirrorHostPort} {
		if err := v.registerGuestVsockLeaseHandler(port, 0, func(l Lease, _ net.Conn) (string, error) {
			callers <- l.Instance
			return "", nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Neither session runs Docker, so the mirror stays closed to both.
	channels := []uint32{sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort}

	web := webMetalWake(t, base, "sbx-iso-web")
	web.EgressAllow = []string{"v6.example.com"}
	registries := webMetalWake(t, base, "sbx-iso-reg")
	registries.AccountID, registries.Network = "acct-sandbox-other", api.SandboxNetworkRegistries
	type session struct {
		req     SandboxWakeRequest
		inst    *Instance
		dnsPort int
	}
	sessions := []*session{{req: web, dnsPort: netns.SandboxWebDNSPort}, {req: registries, dnsPort: netns.SandboxRegistriesDNSPort}}
	for _, s := range sessions {
		inst, err := m.WakeSandbox(ctx, s.req)
		if err != nil {
			t.Fatalf("wake %s: %v", s.req.Instance, err)
		}
		s.inst = inst
		t.Cleanup(func() { _ = m.Destroy(context.Background(), s.req.Instance) })
	}
	bridge := netns.DefaultHostBridgeIP
	bridge6 := netns.TenantIPv6Addr(bridge)

	// sshd, the public entry, vmmd's gRPC and metrics, every proxy and every
	// resolver on the bridge.
	ports := []int{22, 80, netns.ServiceProxyHTTPSPort, 9091, 50051,
		netns.ServiceProxyPort, netns.LegacyServiceProxyPort, api.ServiceTCPProxyPort, api.DatabaseRouteProxyPort,
		rehearsalpg.ProxyPort, rehearsalobj.ProxyPort, api.EnvironmentBranchObjectRelayPort,
		netns.ServiceDiscoveryDNSPort, netns.RehearsalServiceDiscoveryDNSPort, netns.SandboxRegistriesDNSPort, netns.SandboxWebDNSPort}
	slices.Sort(ports)
	ports = slices.Compact(ports)
	uplink := metalUplinkAddr(t)
	var targets []string
	for _, host := range []string{bridge.String(), "[" + bridge6.String() + "]", uplink} {
		for _, port := range ports {
			targets = append(targets, host+":"+strconv.Itoa(port))
		}
	}

	// Two firewalls keep a session from the host: its namespace's and the
	// host's. Each is tested with the other one open.
	t.Run("host services", func(t *testing.T) {
		openHostFirewallToBridge(t)
		sink := serveHostPorts(t, targets)
		for _, target := range targets {
			c, err := net.DialTimeout("tcp", target, 3*time.Second)
			if err != nil {
				t.Fatalf("%s does not answer on the host itself: %v", target, err)
			}
			_ = c.Close()
		}
		for _, s := range sessions {
			resolver := bridge.String() + ":" + strconv.Itoa(s.dnsPort)
			// Port 53 of any IPv4 address answers too: the VM's namespace
			// sends all DNS to the session's resolver (ADR-361). Where those
			// connections land is checked on the host below.
			var want []string
			for _, target := range targets {
				if target == resolver || strings.HasSuffix(target, ":53") && !strings.HasPrefix(target, "[") {
					want = append(want, target)
				}
			}
			if open := openTargets(t, m, s.req, targets); !slices.Equal(open, want) {
				t.Errorf("%s reaches %v on the host, want %v", s.req.Instance, open, want)
			}
			sprayDatagrams(t, m, s.req, targets)
		}
		reached := map[string]bool{}
		for _, got := range sink.got() {
			reached[got] = true
		}
		for _, s := range sessions {
			for _, from := range []string{s.req.Instance, s.inst.Net.HostIP.String()} {
				own := fmt.Sprintf("%s %s:%d", from, bridge, s.dnsPort)
				if !reached[own] {
					t.Errorf("nothing reached the session's own resolver as %q", own)
				}
				delete(reached, own)
			}
		}
		if len(reached) > 0 {
			t.Errorf("a session reached host services beyond its resolver: %v", reached)
		}
	})

	t.Run("another account's session", func(t *testing.T) {
		// A VM's address forwards only the app port to its guest.
		for _, s := range sessions {
			rootExec(t, m, s.req.Instance, s.req.SandboxID, fmt.Sprintf(
				"setsid python3 -m http.server %d --bind :: --directory /etc >/dev/null 2>&1 < /dev/null & "+
					"for i in $(seq 50); do python3 -c 'import socket; socket.create_connection((\"127.0.0.1\", %[1]d), 1)' 2>/dev/null && break; sleep 0.1; done", netns.AppPort))
			// The host gets an answer, so silence below is a refusal.
			target := net.JoinHostPort(s.inst.Net.HostIP.String(), strconv.Itoa(netns.AppPort))
			c, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				t.Fatalf("%s does not answer the host on %s: %v", s.req.Instance, target, err)
			}
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.WriteString(c, "GET / HTTP/1.0\r\n\r\n")
			body, _ := io.ReadAll(c)
			_ = c.Close()
			if !strings.HasPrefix(string(body), "HTTP/1.0 200") {
				t.Fatalf("%s answers the host on %s with %q", s.req.Instance, target, body)
			}
			if addrs := agRun(t, "ip", "netns", "exec", s.inst.Net.Netns, "ip", "-6", "addr"); !strings.Contains(addrs, netns.TenantIPv6Addr(s.inst.Net.HostIP).String()+"/") {
				t.Fatalf("%s has no IPv6 address to reach:\n%s", s.req.Instance, addrs)
			}
		}
		for i, s := range sessions {
			other := sessions[1-i].inst.Net.HostIP
			var targets []string
			for _, host := range []string{other.String(), "[" + netns.TenantIPv6Addr(other).String() + "]"} {
				for _, port := range []int{22, netns.AppPort, int(sandboxproto.VsockPort)} {
					targets = append(targets, host+":"+strconv.Itoa(port))
				}
			}
			if open := openTargets(t, m, s.req, targets); len(open) > 0 {
				t.Errorf("%s reaches another account's session on %v", s.req.Instance, open)
			}
		}
	})

	t.Run("vsock", func(t *testing.T) {
		for _, s := range sessions {
			for len(callers) > 0 {
				<-callers
			}
			// Every host port (CID 2), then the VM-side port vmmd dials on
			// every other context ID a neighbour could hold.
			out, code := rootExec(t, m, s.req.Instance, s.req.SandboxID, fmt.Sprintf(`python3 -c '
import fcntl, socket, struct
from concurrent.futures import ThreadPoolExecutor
def dial(cid, port, wait):
    s = socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM); s.settimeout(wait)
    try:
        s.connect((cid, port)); return True
    except Exception:
        return False
    finally:
        s.close()
print("host", *[p for p in range(1, 20000) if dial(2, p, 2)])
with open("/dev/vsock") as f:
    own = struct.unpack("I", fcntl.ioctl(f, 0x7b9, b"\0" * 4))[0]
cids = [c for c in range(3, 259) if c != own]
with ThreadPoolExecutor(64) as pool:
    print("cids", *[c for c, ok in zip(cids, pool.map(lambda c: dial(c, %d, 2), cids)) if ok])
'`, sandboxproto.VsockPort))
			want := "host " + strings.Trim(fmt.Sprint(channels), "[]") + "\ncids\n"
			if code != 0 || out != want {
				t.Errorf("%s: vsock (exit %d):\n%s\nwant:\n%s", s.req.Instance, code, out, want)
			}
			// vmmd names the caller by its listener, never by the guest's word.
			for range channels {
				select {
				case got := <-callers:
					if got != s.req.Instance {
						t.Errorf("a channel opened by %s was credited to %s", s.req.Instance, got)
					}
				case <-time.After(5 * time.Second):
					t.Errorf("%s: a channel it opened never reached its handler", s.req.Instance)
				}
			}
		}
	})

	// Last: it leaves the session's namespace open.
	t.Run("host services from an open namespace", func(t *testing.T) {
		s := sessions[0]
		for _, family := range []string{"ip", "ip6"} {
			agRun(t, "ip", "netns", "exec", s.inst.Net.Netns, "nft", "insert", "rule", family, "faas", "forward", "iifname", s.inst.Net.Tap, "accept")
		}
		sink := serveHostPorts(t, targets)
		// The public entry on any address; on the bridge's, the proxies and
		// resolvers guests use. Never sshd or vmmd.
		closed := []int{22, 9091, 50051}
		dns := []int{netns.ServiceDiscoveryDNSPort, netns.RehearsalServiceDiscoveryDNSPort, netns.SandboxRegistriesDNSPort, netns.SandboxWebDNSPort}
		var want, wantUDP []string
		for _, target := range targets {
			host, portText, err := net.SplitHostPort(target)
			if err != nil {
				t.Fatal(err)
			}
			port, _ := strconv.Atoi(portText)
			// The namespace sends DNS for any IPv4 address to the resolver.
			resolver := port == 53 && host == uplink
			if port == 80 || port == 443 || resolver || host == bridge.String() && !slices.Contains(closed, port) {
				want = append(want, target)
			}
			// Port 53 itself goes to the session's own resolver port.
			if host == bridge.String() && port != 53 && slices.Contains(dns, port) {
				wantUDP = append(wantUDP, s.req.Instance+" "+target)
			}
		}
		if open := openTargets(t, m, s.req, targets); !slices.Equal(open, want) {
			t.Errorf("the host firewall lets %s reach %v, want %v", s.req.Instance, open, want)
		}
		sprayDatagrams(t, m, s.req, targets)
		var got []string
		for _, seen := range sink.got() {
			if strings.HasPrefix(seen, s.req.Instance+" ") {
				got = append(got, seen)
			}
		}
		slices.Sort(got)
		slices.Sort(wantUDP)
		if got = slices.Compact(got); !slices.Equal(got, wantUDP) {
			t.Errorf("the host firewall lets datagrams reach %v, want %v", got, wantUDP)
		}
	})
}

// metalUplinkAddr is the host's own address on its default route.
func metalUplinkAddr(t *testing.T) string {
	t.Helper()
	c, err := net.Dial("udp4", "1.1.1.1:53")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().String()
}
