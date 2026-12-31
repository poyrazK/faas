//go:build metal

// adr: 20261226200000 §6 — in a real run VM an agent reaches the host it
// names, through the agent gateway and from the run's own address, and no
// other; its programs trust the run's broker and see placeholders; a run
// without network settings has no network device. A name with a port opens that
// port only, and an exposed secret is in the process and in nothing it writes.
package fcvm

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// agentRunEgressProbe prints the network devices, what connects, whether Node
// trusts a leaf of the run's CA, and the run's variable. FIND is split so that
// the search does not find itself.
const agentRunEgressProbe = `
const net = require('node:net'), https = require('node:https'), fs = require('node:fs'), { execSync } = require('node:child_process');
const open = (host, port) => new Promise((done) => { const s = net.connect({ host, port, timeout: 3000 });
  s.on('connect', () => { s.destroy(); done('open'); }); s.on('error', () => done('closed')); s.on('timeout', () => { s.destroy(); done('closed'); }); });
(async () => {
  console.log('devices ' + fs.readdirSync('/sys/class/net').filter((d) => fs.existsSync('/sys/class/net/' + d + '/device')).join(','));
  for (const t of process.env.TARGETS.split(' ').filter(Boolean)) { const [h, p] = t.split(':'); console.log(t + ' ' + await open(h, +p)); }
  if (process.env.DATABASE_URL) {
    const url = process.env.DATABASE_URL;
    process.stdout.write('url ' + url.length + ' ' + url.slice(0, 20)); await new Promise((r) => setTimeout(r, 200)); console.log(url.slice(20));
    fs.mkdirSync('/work/output', { recursive: true }); fs.writeFileSync('/work/output/result.json', JSON.stringify({ url }));
  }
  if (process.env.LEAF) {
    const srv = https.createServer({ cert: process.env.LEAF, key: process.env.KEY }, (q, r) => r.end(q.headers['x-key'])).listen(18443, '127.0.0.1', () => {
      https.get({ host: '127.0.0.1', port: 18443, servername: 'api.example.com', headers: { 'x-key': process.env.API_KEY } }, (r) => {
        r.on('data', (d) => console.log('sent ' + d)); r.on('end', () => srv.close()); }).on('error', (e) => { console.log('untrusted ' + e.message); srv.close(); });
    });
  }
  try { console.log('found ' + execSync("grep -rIls '" + process.env.FIND.split('_').join('-') + "' /etc /input /work /run /tmp /proc/self/environ 2>/dev/null || true").toString().trim() + '.'); } catch (e) { console.log(e.message); }
})();
`

func TestMetalAgentRunNetworkAndSecrets(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	for _, bin := range []string{"ip", "nft", "wg", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not on PATH", bin)
		}
	}
	m, base := newWebMetalManager(t)
	dir := t.TempDir()
	renderer := agMetalHost(t, dir)
	agMetalTunnel(t, dir)
	peers := agMetalServe(t, dir)
	proxy := &recordingProxy{}
	if err := m.SetAgentEgress(AgentEgressConfig{Iface: agMetalIface, Slice: agMetalSlice, Table: agMetalTable,
		HandshakeMaxAge: time.Duration(api.AgentEgressHandshakeMaxAgeSec) * time.Second, Proxy: proxy, ProxyRenewEvery: time.Minute}); err != nil {
		t.Fatal(err)
	}
	m.SetHostRenderer(renderer)
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m.SetHostIdentities([]*agekey.Identity{fleet})

	const set, placeholder = "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61", "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	caCert, caKey, err := agentproxy.NewSessionCA(set, []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	leaf, leafKey := egressTrustLeaf(t, caCert, caKey, "api.example.com")
	plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey, Credentials: []api.SandboxSealedCredential{
		{Env: "API_KEY", Placeholder: placeholder, Value: "live-value-of-the-key", Hosts: []string{"api.example.com"}}}})
	blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	var last agentrunproto.Result
	run := func(id string, egress *AgentRunEgress, env map[string]string) string {
		t.Helper()
		env["FIND"] = "live_value_of_the_key"
		inst, err := m.WakeAgentRun(ctx, AgentRunWakeRequest{Instance: id, AccountID: "acct-agent-run", Plan: api.PlanPro,
			BaseKey: base, LayerKey: agentRunLayer(t), VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, Egress: egress})
		if err != nil {
			t.Fatalf("wake %s: %v", id, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
		if egress != nil && len(egress.Allow) > 0 {
			owner := resolvedOwner(t, m, inst.Net.HostIP)
			addr := []netip.Addr{netip.MustParseAddr(agMetalInet)}
			if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, "attacker.net", addr, time.Minute, 0); ResolvedEgressRefusal(err) == "" {
				t.Fatalf("a name outside the agent's list: %v", err)
			}
			if err := m.AllowResolvedEgressNamed(ctx, inst.Net.HostIP, owner, "api.example.com", addr, time.Minute, 0); err != nil {
				t.Fatal(err)
			}
		}
		last, _, err = m.RunAgent(ctx, id, agentrunproto.Request{Version: agentrunproto.Version, RunID: id,
			Command: []string{"node", "/input/probe.cjs"}, Env: env, Files: []agentrunproto.File{{Path: "probe.cjs", Content: []byte(agentRunEgressProbe)}},
			TimeoutSec: 60, MaxLogBytes: 1 << 20, MaxResultBytes: 1 << 10, MaxOutputFiles: 1, MaxOutputBytes: 1 << 10}, nil, nil)
		if err != nil {
			t.Fatalf("run %s: %v", id, err)
		}
		return string(last.Stdout) + string(last.Stderr)
	}

	const targets = agMetalInet + ":443 " + agMetalInet + ":22 1.1.1.1:443 169.254.169.254:80"
	out := run("agent-net", &AgentRunEgress{Allow: []string{"api.example.com"}, CredentialsSealed: blob, CredentialSet: set},
		map[string]string{"TARGETS": targets, "LEAF": leaf, "KEY": leafKey})
	for _, want := range []string{"devices eth0\n", agMetalInet + ":443 open\n", agMetalInet + ":22 closed\n", "1.1.1.1:443 closed\n",
		"169.254.169.254:80 closed\n", "sent " + placeholder + "\n", "found .\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	calls := agEventually(proxy.seen, 2)
	if len(calls) != 2 || !strings.HasPrefix(calls[0], "register ") || !strings.HasPrefix(calls[1], "unregister ") {
		t.Fatalf("proxy calls %q, want the run registered and unregistered", calls)
	}
	address := strings.Fields(calls[0])[1]
	if got := agEventually(peers, 1); len(got) != 1 || got[0] != address {
		t.Errorf("the gateway saw %q, want one connection from the run's address %s", got, address)
	}

	out = run("agent-plain", nil, map[string]string{"TARGETS": "1.1.1.1:443"})
	if !strings.Contains(out, "devices \n") || !strings.Contains(out, "1.1.1.1:443 closed\n") {
		t.Errorf("a run without network settings:\n%s", out)
	}
	if got := proxy.seen(); len(got) != 2 {
		t.Errorf("a run without network settings registered: %q", got)
	}

	const exposedSet = "5f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61"
	plain, _ = json.Marshal(api.SandboxCredentialsSealed{Exposed: []api.SandboxExposedValue{{Env: "DATABASE_URL", Value: "postgres://app:live-value-of-the-key@db/x"}}})
	exposed, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(exposedSet), plain, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	const digest = "url 41 ***\n" // the length the code sees, and the value masked
	out = run("agent-exposed", &AgentRunEgress{CredentialsSealed: exposed, CredentialSet: exposedSet}, map[string]string{"TARGETS": "1.1.1.1:443"})
	if !strings.Contains(out, "devices \n") || !strings.Contains(out, digest) || strings.Contains(out, "live-value") || string(last.Result) != `{"url":"***"}` {
		t.Errorf("a run with an exposed secret alone: result %s\n%s", last.Result, out)
	}
	out = run("agent-db", &AgentRunEgress{Allow: []string{"api.example.com:5432"}, CredentialsSealed: exposed, CredentialSet: exposedSet},
		map[string]string{"TARGETS": agMetalInet + ":5432 " + agMetalInet + ":443 " + agMetalInet + ":22"})
	for _, want := range []string{"devices eth0\n", agMetalInet + ":5432 open\n", agMetalInet + ":443 closed\n", agMetalInet + ":22 closed\n", digest} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}
