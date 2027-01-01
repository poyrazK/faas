//go:build metal

// adr: 20261117185346 §3–§4 — a sandbox session on a node with the agent
// egress gateway boots only after vmmd registered its tunnel address with
// the gateway's proxy, leaves the node only through the agent tunnel from
// that address, fails closed when the tunnel has no route, and gives the
// address and its rules back when it is destroyed.
//
// The gateway's side (its nftables template and agentproxyd) has its own
// metal tests in pkg/agentproxy; here the gateway is a WireGuard peer in a
// namespace with a server that records who connected, so what is proven is
// vmmd's side with a real guest: registration, the rendered host policy,
// the routing rules and the per-VM source address.
package fcvm

import (
	"bufio"
	"context"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

const (
	agMetalIface   = "wg-fcag"
	agMetalTable   = 51829
	agMetalGateway = "fcag_gw"
	// agMetalInet is the gateway side's "internet" address: TEST-NET-3,
	// which no public route carries, so a leak cannot reach a third party.
	agMetalInet = "203.0.113.10"
)

var agMetalSlice = netip.MustParsePrefix("10.79.4.0/22")

// agMetalServer accepts on the "internet" address, on the web and on a
// database port, and prints each peer.
const agMetalServer = `
import select, socket, sys
def listen(port):
    s = socket.socket(); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind((sys.argv[1], port)); s.listen(64)
    return s
servers = [listen(443), listen(5432)]
print("ready", flush=True)
while True:
    for s in select.select(servers, [], [])[0]:
        c, peer = s.accept()
        print(peer[0], flush=True)
        c.close()
`

// recordingProxy is the gateway proxy's registration API, recording calls.
type recordingProxy struct {
	mu    sync.Mutex
	calls []string
}

func (p *recordingProxy) Register(_ context.Context, addr netip.Addr, accountID, sandboxID, upstream string, _ *agentproxy.BrokerSpec,
	_ netip.Addr, _ bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, fmt.Sprintf("register %s %s %s %q", addr, accountID, sandboxID, upstream))
	return nil
}

func (p *recordingProxy) Unregister(_ context.Context, addr netip.Addr) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, "unregister "+addr.String())
	return nil
}

func (p *recordingProxy) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// nftRenderer loads the active host policy the way vmmd's renderer does,
// without vmmd's staging file. Once closed it loads nothing: a Manager
// still tearing down after the test must not overwrite the host's ruleset
// once it is restored.
type nftRenderer struct {
	dir    string
	closed *atomic.Bool
}

// SetStaticEgressRules is unused: the Manager swaps them into the active
// policy, which Render reads.
func (nftRenderer) SetStaticEgressRules([]netns.StaticEgressRule) {}

func (r nftRenderer) Render(ctx context.Context) error {
	if r.closed.Load() {
		return nil
	}
	path := filepath.Join(r.dir, "host.nft")
	if err := os.WriteFile(path, []byte(netns.ActiveHostPolicyForRender().Render()), 0o600); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "nft", "-f", path).CombinedOutput(); err != nil {
		return fmt.Errorf("nft -f: %w: %s", err, out)
	}
	return nil
}

func agRun(t *testing.T, argv ...string) string {
	t.Helper()
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", argv, err, out)
	}
	return strings.TrimSpace(string(out))
}

// agMetalHost keeps the host's ruleset and routing rules as it found them,
// and returns the renderer that loads the test's policy until then.
func agMetalHost(t *testing.T, dir string) nftRenderer {
	t.Helper()
	// Only a host whose firewall is Gregale's own host table is touched: a
	// replay of that listing restores it, and a check-only load proves so
	// before anything changes.
	if tables := agRun(t, "nft", "list", "tables"); tables != "table inet faas" {
		t.Skipf("the host's firewall is not only Gregale's host table (%q); the test would not restore it faithfully", tables)
	}
	restore := filepath.Join(dir, "restore.nft")
	if err := os.WriteFile(restore, []byte("flush ruleset\n"+agRun(t, "nft", "list", "ruleset")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("nft", "-c", "-f", restore).CombinedOutput(); err != nil {
		t.Skipf("the host's ruleset does not load back as listed: %v\n%s", err, out)
	}
	oldPolicy := *netns.ActiveHostPolicyForRender()
	renderer := nftRenderer{dir: dir, closed: &atomic.Bool{}}
	t.Cleanup(func() {
		renderer.closed.Store(true)
		netns.SwapActiveHostPolicy(oldPolicy)
		if out, err := exec.Command("nft", "-f", restore).CombinedOutput(); err != nil {
			t.Errorf("restore the host ruleset from %s: %v\n%s", restore, err, out)
		}
		for _, prio := range []string{agentEgressLookupPriority, agentEgressUnreachablePriority} {
			for exec.Command("ip", "-4", "rule", "del", "priority", prio).Run() == nil {
			}
		}
	})
	agMetalPublicPolicy(t)
	return renderer
}

// agMetalPublicPolicy makes the host's default route's interface the node's
// public interface in this process's host policy.
func agMetalPublicPolicy(t *testing.T) {
	t.Helper()
	fields := strings.Fields(agRun(t, "ip", "-4", "route", "show", "default"))
	public := ""
	for i := 0; i+1 < len(fields); i++ {
		if fields[i] == "dev" {
			public = fields[i+1]
		}
	}
	if public == "" {
		t.Fatal("the host has no default route")
	}
	next := *netns.ActiveHostPolicyForRender()
	next.PublicIface = public
	netns.SwapActiveHostPolicy(next)
}

// agMetalTunnel builds the agent tunnel: wg-fcag on the host with the
// node's address and the agent table's default route, and its peer in the
// gateway namespace, which holds the "internet" address itself. It answers
// the node's tunnel address.
func agMetalTunnel(t *testing.T, dir string) netip.Addr {
	t.Helper()
	key := func(name string) (string, string) {
		priv := agRun(t, "wg", "genkey")
		cmd := exec.Command("wg", "pubkey")
		cmd.Stdin = strings.NewReader(priv)
		pub, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name+".key")
		if err := os.WriteFile(path, []byte(priv+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path, strings.TrimSpace(string(pub))
	}
	nodeKey, nodePub := key("node")
	gwKey, gwPub := key("gw")
	nodeAddr := agMetalSlice.Addr().Next()

	_ = exec.Command("ip", "netns", "del", agMetalGateway).Run()
	_ = exec.Command("ip", "link", "del", agMetalIface).Run()
	_ = exec.Command("ip", "link", "del", "fcag-h").Run()
	agRun(t, "ip", "netns", "add", agMetalGateway)
	t.Cleanup(func() {
		_ = exec.Command("ip", "netns", "del", agMetalGateway).Run()
		_ = exec.Command("ip", "link", "del", agMetalIface).Run()
		_ = exec.Command("ip", "link", "del", "fcag-h").Run()
		_ = exec.Command("ip", "-4", "route", "flush", "table", fmt.Sprint(agMetalTable)).Run()
	})
	gw := func(argv ...string) string {
		return agRun(t, append([]string{"ip", "netns", "exec", agMetalGateway}, argv...)...)
	}
	// The tunnel's transport: a veth between the host and the gateway.
	agRun(t, "ip", "link", "add", "fcag-h", "type", "veth", "peer", "name", "fcag-g", "netns", agMetalGateway)
	agRun(t, "ip", "addr", "add", "172.31.250.1/30", "dev", "fcag-h")
	agRun(t, "ip", "link", "set", "fcag-h", "up")
	gw("ip", "addr", "add", "172.31.250.2/30", "dev", "fcag-g")
	gw("ip", "link", "set", "fcag-g", "up")
	gw("ip", "link", "set", "lo", "up")
	gw("ip", "addr", "add", agMetalInet+"/32", "dev", "lo")

	gw("ip", "link", "add", "wg0", "type", "wireguard")
	gw("wg", "set", "wg0", "private-key", gwKey, "listen-port", "51901", "peer", nodePub, "allowed-ips", agMetalSlice.String())
	gw("ip", "addr", "add", "10.79.0.1/16", "dev", "wg0")
	gw("ip", "link", "set", "wg0", "up")

	// The node dials the gateway, so the gateway's replies are established
	// traffic to the host's ruleset.
	agRun(t, "ip", "link", "add", agMetalIface, "type", "wireguard")
	agRun(t, "wg", "set", agMetalIface, "private-key", nodeKey, "listen-port", "51900", "peer", gwPub,
		"endpoint", "172.31.250.2:51901", "allowed-ips", "0.0.0.0/0", "persistent-keepalive", "1")
	agRun(t, "ip", "addr", "add", nodeAddr.String()+"/16", "dev", agMetalIface)
	agRun(t, "ip", "link", "set", agMetalIface, "up")
	agRun(t, "ip", "-4", "route", "replace", "default", "dev", agMetalIface, "table", fmt.Sprint(agMetalTable))

	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, fresh := latestHandshakeOf(agRun(t, "wg", "show", agMetalIface, "latest-handshakes")); fresh {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never shook hands", agMetalIface)
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nodeAddr
}

func latestHandshakeOf(out string) (time.Time, bool) {
	latest, err := latestHandshake(out)
	return latest, err == nil
}

// agMetalServe starts the server in the gateway namespace and returns the
// peers it has seen so far.
func agMetalServe(t *testing.T, dir string) func() []string {
	t.Helper()
	script := filepath.Join(dir, "server.py")
	if err := os.WriteFile(script, []byte(agMetalServer), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ip", "netns", "exec", agMetalGateway, "python3", script, agMetalInet)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	lines := bufio.NewScanner(out)
	if !lines.Scan() || lines.Text() != "ready" {
		t.Fatalf("server did not start: %q", lines.Text())
	}
	var mu sync.Mutex
	var peers []string
	go func() {
		for lines.Scan() {
			mu.Lock()
			peers = append(peers, lines.Text())
			mu.Unlock()
		}
	}()
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), peers...)
	}
}

// agEventually polls get for up to five seconds until it holds n entries.
func agEventually(get func() []string, n int) []string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := get()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// agMetalDiagnose logs where a connection through the tunnel stopped.
func agMetalDiagnose(t *testing.T, hostIP netip.Addr, vmns string) {
	t.Helper()
	mark := fmt.Sprintf("%#x", netns.AgentEgressRoutingMark)
	for _, argv := range [][]string{
		{"ip", "-4", "rule", "show"},
		{"ip", "-4", "route", "show", "table", fmt.Sprint(agMetalTable)},
		{"ip", "-4", "route", "get", agMetalInet, "from", hostIP.String(), "iif", netns.TenantBridge, "mark", mark},
		{"wg", "show", agMetalIface},
		{"sysctl", "net.ipv4.conf.all.rp_filter", "net.ipv4.conf." + agMetalIface + ".rp_filter", "net.ipv4.ip_forward"},
		{"conntrack", "-L", "-d", agMetalInet},
		{"ip", "netns", "exec", agMetalGateway, "wg", "show", "wg0"},
		{"ip", "netns", "exec", agMetalGateway, "ip", "-s", "link", "show", "wg0"},
		{"nft", "list", "ruleset"},
		{"ip", "netns", "exec", vmns, "nft", "list", "ruleset"},
		{"ip", "netns", "exec", vmns, "conntrack", "-L"},
		{"ip", "netns", "exec", vmns, "ip", "-4", "route", "show"},
	} {
		out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
		t.Logf("$ %s (err %v)\n%s", strings.Join(argv, " "), err, out)
	}
}

func TestMetalSandboxBootsThroughAgentEgressGateway(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	for _, bin := range []string{"ip", "nft", "wg", "python3", "conntrack"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	m, base := newWebMetalManager(t)
	dir := t.TempDir()
	renderer := agMetalHost(t, dir)
	nodeAddr := agMetalTunnel(t, dir)
	peers := agMetalServe(t, dir)

	proxy := &recordingProxy{}
	if err := m.SetAgentEgress(AgentEgressConfig{Iface: agMetalIface, Slice: agMetalSlice, Table: agMetalTable,
		HandshakeMaxAge: time.Duration(api.AgentEgressHandshakeMaxAgeSec) * time.Second, Proxy: proxy, ProxyRenewEvery: time.Minute}); err != nil {
		t.Fatal(err)
	}
	m.SetHostRenderer(renderer)

	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-agent-gw")
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatalf("wake through the agent gateway: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })

	// Its own tunnel address, registered with the gateway before the boot.
	agentIP := inst.agentEgressIP
	if !agMetalSlice.Contains(agentIP) || agentIP == nodeAddr {
		t.Fatalf("agent address %s: want one of the node's slice %s other than the node's %s", agentIP, agMetalSlice, nodeAddr)
	}
	wantReg := fmt.Sprintf("register %s %s %s %q", agentIP, req.AccountID, req.SandboxID, "")
	if got := proxy.seen(); len(got) != 1 || got[0] != wantReg {
		t.Fatalf("proxy calls %q, want [%q]", got, wantReg)
	}
	ruleset := agRun(t, "nft", "list", "ruleset")
	if !strings.Contains(ruleset, "snat ip to "+agentIP.String()) {
		t.Fatalf("host ruleset has no SNAT to %s:\n%s", agentIP, ruleset)
	}

	// A granted address on a web port is reached through the tunnel, from
	// the VM's tunnel address; another port is not.
	if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, resolvedOwner(t, m, inst.Net.HostIP), "gateway.example.net",
		[]netip.Addr{netip.MustParseAddr(agMetalInet)}, time.Minute, 0); err != nil {
		t.Fatal(err)
	}
	probe := sandboxWebProbe + agMetalInet + ":443 " + agMetalInet + ":22"
	want := agMetalInet + " 443 open\n" + agMetalInet + " 22 closed\n"
	if out, code := rootExec(t, m, req.Instance, req.SandboxID, probe); code != 0 || out != want {
		agMetalDiagnose(t, inst.Net.HostIP, inst.Net.Netns)
		t.Fatalf("through the tunnel (exit %d):\n%s\nwant:\n%s", code, out, want)
	}
	// The server records a connection after the guest's handshake ends.
	if got := agEventually(func() []string { return peers() }, 1); len(got) != 1 || got[0] != agentIP.String() {
		t.Fatalf("the gateway saw %q, want one connection from %s", got, agentIP)
	}

	// The tunnel loses its route: the session fails closed, not out of the
	// node's own address.
	agRun(t, "ip", "-4", "route", "del", "default", "dev", agMetalIface, "table", fmt.Sprint(agMetalTable))
	mark := fmt.Sprintf("%#x", netns.AgentEgressRoutingMark)
	if out, err := exec.Command("ip", "-4", "route", "get", agMetalInet, "from", inst.Net.HostIP.String(), "iif", netns.TenantBridge,
		"mark", mark).CombinedOutput(); err == nil {
		t.Fatalf("with the tunnel's route gone the session's traffic still routes: %s", out)
	}
	// A flow that left by any interface is tracked; one refused at routing
	// is not. Forget the tunnel's earlier flow first.
	_ = exec.Command("conntrack", "-D", "-d", agMetalInet).Run()
	if out, code := rootExec(t, m, req.Instance, req.SandboxID, sandboxWebProbe+agMetalInet+":443"); code != 0 || out != agMetalInet+" 443 closed\n" {
		t.Fatalf("with the tunnel's route gone (exit %d): %s", code, out)
	}
	if out := agRun(t, "conntrack", "-L", "-d", agMetalInet); strings.Contains(out, "src=") {
		t.Fatalf("with the tunnel's route gone a flow left the node:\n%s", out)
	}
	if got := peers(); len(got) != 1 {
		t.Fatalf("the gateway saw %q after the tunnel lost its route", got)
	}
	agRun(t, "ip", "-4", "route", "replace", "default", "dev", agMetalIface, "table", fmt.Sprint(agMetalTable))

	// Destroyed: the registration and the address's rules are gone.
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
	// The address is unregistered after Destroy returns.
	if got := agEventually(proxy.seen, 2); len(got) != 2 || got[1] != "unregister "+agentIP.String() {
		t.Fatalf("proxy calls after destroy %q, want the address unregistered", got)
	}
	if ruleset := agRun(t, "nft", "list", "ruleset"); strings.Contains(ruleset, agentIP.String()) {
		t.Fatalf("host ruleset still names %s after destroy:\n%s", agentIP, ruleset)
	}
}
