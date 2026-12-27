//go:build metal && linux

// adr: 20261225075804 §1 — an app connects to a sandbox session end to end on
// real VMs: the app's guest resolves the session's name on the bridge
// resolver, its connection leaves through the instance ruleset, the host
// DNATs it to the service TCP proxy, and vmmd's port_connect carries it to a
// server on the session's localhost. Who let whom in is a fake here; the
// queries and the access check have store and gatewayd-internal tests.
package fcvm_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/miekg/dns"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/netns"
)

// callerApp is an app whose /dial opens `conns` connections to host:port,
// echoes `bytes` random bytes on each and reports what it saw.
const callerApp = `
import http.server, json, os, socket, threading, time, urllib.parse
def echo(host, port, n):
    c = socket.create_connection((host, port), 10); c.settimeout(20)
    data = os.urandom(n)
    threading.Thread(target=c.sendall, args=(data,), daemon=True).start()
    got = b""
    while len(got) < n:
        b = c.recv(65536)
        if not b: raise OSError("closed")
        got += b
    c.close()
    if got != data: raise OSError("corrupt")
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        q = {k: v[0] for k, v in urllib.parse.parse_qs(urllib.parse.urlsplit(self.path).query).items()}
        out = {"address": "", "ok": 0, "error": ""}
        begun = time.time()
        if "host" in q:
            try:
                out["address"] = socket.getaddrinfo(q["host"], None, 0, socket.SOCK_STREAM)[0][4][0]
            except OSError as e:
                out["error"] = "lookup"
            if out["address"]:
                def one():
                    try:
                        echo(q["host"], int(q["port"]), int(q.get("bytes", "16"))); out["ok"] += 1
                    except OSError as e:
                        out["error"] = type(e).__name__ + ": " + str(e)
                ts = [threading.Thread(target=one) for _ in range(int(q.get("conns", "1")))]
                [t.start() for t in ts]; [t.join() for t in ts]
        out["ms"] = int(1000 * (time.time() - begun))
        self.send_response(200); self.end_headers(); self.wfile.write(json.dumps(out).encode())
    def log_message(self, *a): pass
http.server.ThreadingHTTPServer(("0.0.0.0", 8080), H).serve_forever()
`

type callerReport struct {
	Address string `json:"address"`
	OK      int    `json:"ok"`
	Error   string `json:"error"`
	MS      int    `json:"ms"`
}

// TestMetalAppCallsSandbox needs a network namespace of its own: it makes the
// tenant bridge and loads the host ruleset. Run it under `unshare -n -m`.
func TestMetalAppCallsSandbox(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" || os.Getenv("FAAS_TEST_PRIVATE_NETNS") != "1" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_AGENT_RUN_BASE and, in a private network namespace, FAAS_TEST_PRIVATE_NETNS=1")
	}
	bridge := netns.DefaultHostBridgeIP
	prepareCallerHost(t, bridge)
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	m, _ := pausableManager(t, kernel, base)
	ctx := context.Background()
	account, sessionID := uuid.NewString(), uuid.NewString()
	const session = "sbx-called"
	address, _ := api.ServiceAddressForIndex(api.SandboxAddressIndexMin)

	apps := map[string]string{} // host IP → app
	callerOf := func(remote string) string {
		host, _, _ := net.SplitHostPort(remote)
		return apps[host]
	}
	var paused atomic.Bool
	forwarder := &sandboxtcp.Forwarder{Nodes: tcpPublicNodes{serveVmmdOverGRPC(t, m)}, MaxConns: api.SandboxPrivateConnsPerPeer}
	sandboxes := &gateway.ServiceTCPSandboxes{
		Resolve: func(_ context.Context, app, _ string, dst netip.Addr) (gateway.SandboxSessionTarget, bool, error) {
			if app != "orders" || dst != address {
				return gateway.SandboxSessionTarget{}, false, nil
			}
			if paused.Load() {
				return gateway.SandboxSessionTarget{}, false, gateway.ErrServiceTCPTargetUnavailable
			}
			return gateway.SandboxSessionTarget{SandboxID: sessionID, AccountID: account, NodeID: "node-1", InstanceID: session,
				CallerAccountID: account, CallerPlan: api.PlanPro}, true, nil
		},
		Forward: forwarder.ServeConn,
	}

	// The apps boot before the listeners start: callerOf reads apps from
	// other goroutines afterwards.
	layer := callerAppLayer(t, bridge)
	hosts := map[string]string{}
	for _, app := range []string{"orders", "stranger"} {
		inst, err := m.Wake(ctx, fcvm.WakeRequest{Instance: "app-" + app, AccountID: account, AppID: app, Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer(), VcpuCount: 1, MemSizeMiB: 512})
		if err != nil {
			t.Fatalf("boot %s: %v", app, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), "app-"+app) })
		hosts[app] = inst.Lease.HostIP.String()
		apps[hosts[app]] = app
		if _, err := fcvm.FirstResponseForTest("http://"+hosts[app]+":8080/", 30*time.Second); err != nil {
			t.Fatalf("%s never answered: %v", app, err)
		}
	}
	serveCallerNetwork(t, bridge, sandboxes, callerOf, func(_ context.Context, remote, id string) (netip.Addr, bool, error) {
		return address, id == sessionID && callerOf(remote) == "orders", nil
	})

	req := fcvm.SandboxWakeRequest{Instance: session, SandboxID: sessionID, AccountID: account, Plan: api.PlanPro, Network: api.SandboxNetworkNone,
		BaseKey: base, LayerKey: fcvm.SandboxRootLayerForTest(t), VcpuCount: 1, MemSizeMiB: fcvm.MetalSandboxMemMiBForTest(t), CPUMillicores: 1000}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot the session: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), session) })
	startGuestEcho(t, m, session, sessionID)

	name := sessionID + ".sandbox.internal"
	dial := func(t *testing.T, app, host string, port, conns, size int) callerReport {
		t.Helper()
		q := url.Values{"host": {host}, "port": {strconv.Itoa(port)}, "conns": {strconv.Itoa(conns)}, "bytes": {strconv.Itoa(size)}}
		client := &http.Client{Timeout: 60 * time.Second}
		res, err := client.Get("http://" + hosts[app] + ":8080/dial?" + q.Encode())
		if err != nil {
			t.Fatalf("ask %s: %v", app, err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		var out callerReport
		if err := json.Unmarshal(raw, &out); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("%s answered %d %q", app, res.StatusCode, raw)
		}
		return out
	}
	reaches := func(t *testing.T) {
		t.Helper()
		if got := dial(t, "orders", name, tcpEchoPort, 8, 1<<20); got.OK != 8 || got.Address != address.String() {
			t.Fatalf("8 connections of 1 MiB: %+v, want address %s", got, address)
		} else {
			t.Logf("8 connections echoed 1 MiB each in %d ms", got.MS)
		}
	}
	refused := func(t *testing.T, app, host string, port int) {
		t.Helper()
		if got := dial(t, app, host, port, 1, 16); got.OK != 0 || got.Error == "" || got.MS > 8000 {
			t.Errorf("%s to %s:%d: %+v, want a prompt failure", app, host, port, got)
		}
	}
	t.Run("the app reaches the session's localhost", reaches)
	t.Run("refusals", func(t *testing.T) {
		if got := dial(t, "stranger", name, tcpEchoPort, 1, 16); got.Address != "" || got.Error != "lookup" {
			t.Errorf("an app the session did not let in resolved it: %+v", got)
		}
		refused(t, "stranger", address.String(), tcpEchoPort)
		refused(t, "orders", uuid.NewString()+".sandbox.internal", tcpEchoPort)
		refused(t, "orders", "198.19.128.99", tcpEchoPort)
		refused(t, "orders", name, tcpEchoPort+1) // nothing listens
		refused(t, "orders", name, 25)
	})
	t.Run("a paused session fails and works again after its resume", func(t *testing.T) {
		out, kept, err := m.PauseSandbox(ctx, fcvm.SandboxPause{Instance: session, SandboxID: sessionID, AccountID: account, CaptureID: uuid.NewString()})
		if err != nil || kept {
			t.Fatalf("pause: %v (vm kept %v)", err, kept)
		}
		paused.Store(true)
		refused(t, "orders", name, tcpEchoPort)
		resume := req
		resume.Snapshot, resume.SessionCapture = out.Snapshot, true
		if got, err := m.WakeSandbox(ctx, resume); err != nil || got.Method != fcvm.WakeRestore {
			t.Fatalf("resume: %+v, %v", got, err)
		}
		paused.Store(false)
		reaches(t)
	})
}

// prepareCallerHost makes this namespace a node: the tenant bridge, the host
// ruleset with the service TCP policy, and vmmd's service address default.
func prepareCallerHost(t *testing.T, bridge netip.Addr) {
	t.Helper()
	if err := exec.Command("ip", "link", "show", netns.TenantBridge).Run(); err == nil {
		t.Fatalf("%s exists: this is not a private network namespace", netns.TenantBridge)
	}
	for _, argv := range [][]string{{"ip", "link", "set", "lo", "up"}, {"ip", "link", "add", netns.TenantBridge, "type", "bridge"},
		{"ip", "addr", "add", bridge.String() + "/16", "dev", netns.TenantBridge}, {"ip", "link", "set", netns.TenantBridge, "up"}} {
		if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", argv, err, out)
		}
	}
	policy := netns.DefaultHostPolicy
	policy.ServiceTCP = netns.NewServiceTCPHostPolicy(api.ServiceAddressCIDR(), bridge, api.ServiceTCPProxyPort, false)
	load := exec.Command("nft", "-f", "-")
	load.Stdin = strings.NewReader(policy.Render())
	if out, err := load.CombinedOutput(); err != nil {
		t.Fatalf("load the host ruleset: %v %s", err, out)
	}
	prior := netns.DefaultServiceAddressCIDR
	netns.SetDefaultServiceAddressCIDR(api.ServiceAddressCIDR())
	t.Cleanup(func() { netns.SetDefaultServiceAddressCIDR(prior) })
}

// serveCallerNetwork runs gatewayd-internal's bridge resolver and service TCP
// proxy.
func serveCallerNetwork(t *testing.T, bridge netip.Addr, sandboxes *gateway.ServiceTCPSandboxes, callerOf func(string) string, lookup gateway.SandboxSessionAddressLookup) {
	t.Helper()
	handler, err := gateway.NewServiceDiscoveryDNSHandler(bridge, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler.WithSandboxSessionAddresses(lookup)
	packets, err := net.ListenPacket("udp", bridge.String()+":53")
	if err != nil {
		t.Fatal(err)
	}
	resolver := &dns.Server{PacketConn: packets, Handler: handler}
	go func() { _ = resolver.ActivateAndServe() }()
	t.Cleanup(func() { _ = resolver.Shutdown() })

	services := gateway.NewServiceProxy(gateway.ServiceProxyConfig{Provider: noServiceEndpoints{},
		Authorize: func(context.Context, string, string) (gateway.ServiceCaller, error) {
			return gateway.ServiceCaller{}, gateway.ErrServiceProxyUnavailable
		},
		ResolveCallerIdentity: func(_ context.Context, remote string) (string, string, error) { return callerOf(remote), "dep", nil }})
	proxy, err := gateway.NewServiceTCPProxy(gateway.ServiceTCPProxyConfig{Services: services,
		Resolve: func(context.Context, string, netip.Addr) (gateway.ServiceTCPTarget, bool, error) {
			return gateway.ServiceTCPTarget{}, false, nil
		},
		Forward: func(context.Context, net.Conn, gateway.Target, time.Duration) error {
			return gateway.ErrServiceProxyUnavailable
		},
		OriginalDestination: gateway.TCPOriginalDestination, AddressCIDR: api.ServiceAddressCIDR(), ReservedPorts: api.ServiceTCPReservedPorts(),
		SessionsPerAccount: func(plan api.Plan) int { return plan.ServiceTCPSessionsPerAccount() },
		MaxSessions:        64, WakeTimeout: 10 * time.Second, Sandboxes: sandboxes})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(bridge.String(), strconv.Itoa(api.ServiceTCPProxyPort)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = proxy.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); _ = ln.Close(); <-done })
}

type noServiceEndpoints struct{}

func (noServiceEndpoints) ServiceEndpoints(_ context.Context, appID string) (gateway.ServiceEndpointsSnapshot, error) {
	return gateway.ServiceEndpointsSnapshot{AppID: appID}, nil
}

// callerAppLayer returns a maker of layers that run callerApp with the bridge
// as the resolver.
func callerAppLayer(t *testing.T, bridge netip.Addr) func() string {
	t.Helper()
	manifest, err := json.Marshal(map[string]any{"entrypoint": []string{"python3", "-u", "-c", callerApp}, "port": 8080, "working_dir": "/"})
	if err != nil {
		t.Fatal(err)
	}
	return func() string {
		t.Helper()
		skel := t.TempDir()
		for name, body := range map[string]string{"upper/etc/faas/app.json": string(manifest), "upper/etc/resolv.conf": "nameserver " + bridge.String() + "\n"} {
			path := filepath.Join(skel, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		layer := filepath.Join(t.TempDir(), "app-layer.ext4")
		for _, argv := range [][]string{{"truncate", "-s", "256M", layer}, {"mkfs.ext4", "-q", "-O", "^has_journal", "-d", skel, "-F", layer}} {
			if out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v %s", argv, err, out)
			}
		}
		return layer
	}
}
