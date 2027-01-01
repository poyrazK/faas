//go:build metal

// adr: 20261226200000 — an agent written in TypeScript from the CLI's deploy
// to a run that serves a customer, through every real part: a builder microVM
// makes its image, its test case gates the release, and its tool calls an API
// through the agent egress gateway with a secret that secretd sealed and only
// the gateway's proxy ever puts into a request. The test case's run gets the
// test value, the released agent's run the live one. The model and the API
// are stand-ins in the gateway's namespace. FAAS_E2E_ANTHROPIC_KEY_FILE names
// a file with an Anthropic key, and makes the model the real one: the test
// case and the run then cost a few cents. With FAAS_E2E_ANTHROPIC_ORIGIN, such
// as https://ai.gregale.dev/i/<integration>, the key is what that gateway takes.
//
// It changes the host's firewall and routes, so it runs only in a network
// namespace of its own that has internet access: FAAS_E2E_PRIVATE_NETNS=1
// says that it does.
package agentchain_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/manifest"
)

const (
	codeTunnelCIDR = "10.77.0.0/16"
	codeGateway    = "agc_gw"
	// codeUpstreamIP is a public address that the gateway's namespace holds.
	// sslip.io answers a name with the address that is in it, for the guest's
	// resolver and for outboundd alike.
	codeUpstreamIP = "45.0.0.11"
	codeEgressIP   = "45.0.0.50"
	codeAPIHost    = "api.45-0-0-11.sslip.io"
	codeModelHost  = "model.45-0-0-11.sslip.io"
	codeOtherHost  = "other.45-0-0-11.sslip.io"
	codeLiveValue  = "live-value-of-the-price-key"
	codeTestValue  = "test-value-of-the-price-key"
)

// codeUpstream is the model, which calls the agent's tool and then answers
// with the tool's result, and the API that the tool calls. It logs the API's
// requests.
const codeUpstream = `
import http.server, json, ssl, sys
ip, cert, key, log = sys.argv[1:5]
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def answer(self, body):
        body = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def note(self):
        with open(log, "a") as f:
            f.write(json.dumps({"host": self.headers.get("Host", ""), "path": self.path, "auth": self.headers.get("Authorization", ""),
                                "from": self.client_address[0]}) + "\n")
    def do_GET(self):
        self.note()
        self.answer({"price": "12 USD"})
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        last = body["messages"][-1]["content"]
        results = [b for b in last if isinstance(b, dict) and b.get("type") == "tool_result"] if isinstance(last, list) else []
        if results:
            text = json.dumps(results[0]["content"])
            block = {"type": "tool_use", "id": "b", "name": "submit_result", "input": {"answer": text}}
        else:
            block = {"type": "tool_use", "id": "a", "name": "lookup_price", "input": {"id": "x1"}}
        self.answer({"id": "msg_1", "type": "message", "role": "assistant", "model": body.get("model", ""), "content": [block],
                     "stop_reason": "tool_use", "usage": {"input_tokens": 1, "output_tokens": 1}})
    def log_message(self, *a):
        pass
srv = http.server.ThreadingHTTPServer((ip, 443), H)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(cert, key)
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
print("ready", flush=True)
srv.serve_forever()
`

// codeAgent reports what its tool saw: the API's answer, that the variable
// holds a placeholder, and that a host it does not name is closed.
const codeAgent = `import { anthropic, defineAgent, defineTool } from '@gregale/sdk-node/preview/agents';
import { z } from 'zod';

const reach = async (url: string, init?: RequestInit) => {
  try {
    return await (await fetch(url, { ...init, signal: AbortSignal.timeout(15_000) })).text();
  } catch (e) {
    return 'closed';
  }
};
const lookup = defineTool({
  name: 'lookup_price', description: 'Looks up a price.',
  inputSchema: z.object({ id: z.string().min(1) }),
  run: async ({ id }) => ({
    price: await reach('https://` + codeAPIHost + `/v1/prices/' + id, { headers: { authorization: 'Bearer ' + process.env.PRICE_KEY } }),
    other: await reach('https://` + codeOtherHost + `/'),
    variable: process.env.PRICE_KEY,
  }),
});
export default defineAgent({
  model: anthropic({ model: 'claude-sonnet-5-6', maxTokens: 1024 }),
  system: 'Look up the price of the given id with the tool, and submit an answer that states the price as the tool wrote it.', tools: [lookup],
  output: z.object({ answer: z.string() }), budgetUsd: '0.50',
  secrets: { PRICE_KEY: { from: 'payments/PRICE_KEY', testFrom: 'payments/PRICE_KEY_TEST', hosts: ['` + codeAPIHost + `'] } },
  tests: [{ name: 'finds-a-price', inputs: { id: 'x1' }, allowTools: ['lookup_price'], expect: [{ pointer: '/answer', contains: '12 USD' }] }],
});
`

func codeRun(t *testing.T, argv ...string) string {
	t.Helper()
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(argv, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// codeCertificate makes the stand-ins' certificate and returns the trust
// bundle that has the host's roots and the stand-ins' CA.
func codeCertificate(t *testing.T, dir string) (bundle, cert, key string) {
	t.Helper()
	fail := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	fail(err)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	fail(err)
	from, until := time.Now().Add(-time.Hour), time.Now().Add(6*time.Hour)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "agent chain upstream CA"}, NotBefore: from, NotAfter: until,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	fail(err)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: codeAPIHost}, NotBefore: from, NotAfter: until,
		DNSNames: []string{codeAPIHost, codeModelHost, codeOtherHost}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	fail(err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	fail(err)
	roots, err := os.ReadFile("/etc/ssl/certs/ca-certificates.crt")
	fail(err)
	bundle, cert, key = filepath.Join(dir, "bundle.pem"), filepath.Join(dir, "leaf.pem"), filepath.Join(dir, "leaf.key")
	fail(os.WriteFile(bundle, append(roots, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...), 0o644))
	fail(os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), 0o644))
	fail(os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
	return bundle, cert, key
}

// startCodeGateway puts an agent egress gateway and the stand-ins beside this
// node, and returns vmmd's settings for it and the stand-ins' request log.
func startCodeGateway(t *testing.T, proxyBinary, bundle, cert, key string) (env []string, requests, proxyLog string) {
	t.Helper()
	dir := t.TempDir()
	slice, node, err := manifest.AgentNodeSlice(codeTunnelCIDR, manifest.AgentNodePrefixDefault, "compute-1")
	if err != nil {
		t.Fatal(err)
	}
	gwPrefix, err := manifest.AgentGatewayAddress(codeTunnelCIDR)
	if err != nil {
		t.Fatal(err)
	}
	gw := gwPrefix.Addr()
	wgKey := func(name string) (path, public string) {
		private := codeRun(t, "wg", "genkey")
		path = filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(private+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("wg", "pubkey")
		cmd.Stdin = strings.NewReader(private)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return path, strings.TrimSpace(string(out))
	}
	nodeKey, nodePublic := wgKey("node.key")
	gwKey, gwPublic := wgKey("gw.key")
	in := func(argv ...string) { codeRun(t, append([]string{"ip", "netns", "exec", codeGateway}, argv...)...) }

	codeRun(t, "ip", "netns", "add", codeGateway)
	t.Cleanup(func() {
		for _, argv := range [][]string{{"netns", "del", codeGateway}, {"link", "del", "wg-agent"}, {"link", "del", "agc0"}} {
			_ = exec.Command("ip", argv...).Run()
		}
	})
	codeRun(t, "ip", "link", "add", "agc0", "type", "veth", "peer", "name", "agc0", "netns", codeGateway)
	codeRun(t, "ip", "addr", "add", "172.31.250.1/30", "dev", "agc0")
	codeRun(t, "ip", "link", "set", "agc0", "up")
	in("ip", "link", "set", "lo", "up")
	in("ip", "addr", "add", "172.31.250.2/30", "dev", "agc0")
	in("ip", "link", "set", "agc0", "up")
	in("ip", "addr", "add", codeUpstreamIP+"/32", "dev", "lo")
	in("ip", "addr", "add", codeEgressIP+"/32", "dev", "lo")
	// outboundd's way to the model.
	codeRun(t, "ip", "route", "add", codeUpstreamIP+"/32", "via", "172.31.250.2")

	in("ip", "link", "add", "wg-agent", "type", "wireguard")
	in("wg", "set", "wg-agent", "private-key", gwKey, "listen-port", "51821", "peer", nodePublic, "allowed-ips", slice.String())
	in("ip", "addr", "add", gw.String()+"/32", "dev", "wg-agent")
	in("ip", "link", "set", "wg-agent", "mtu", "1420", "up")
	in("ip", "route", "add", slice.String(), "dev", "wg-agent")
	codeRun(t, "ip", "link", "add", "wg-agent", "type", "wireguard")
	codeRun(t, "wg", "set", "wg-agent", "private-key", nodeKey, "peer", gwPublic, "endpoint", "172.31.250.2:51821",
		"allowed-ips", "0.0.0.0/0", "persistent-keepalive", "25")
	codeRun(t, "ip", "addr", "add", node.String()+"/32", "dev", "wg-agent")
	codeRun(t, "ip", "link", "set", "wg-agent", "mtu", "1420", "up")
	codeRun(t, "sysctl", "-qw", "net.ipv4.conf.wg-agent.rp_filter=2")
	codeRun(t, "ip", "route", "replace", "default", "dev", "wg-agent", "table", "51821")
	codeRun(t, "ip", "route", "replace", gw.String()+"/32", "dev", "wg-agent", "src", node.String())
	codeRun(t, "ping", "-c", "1", "-W", "10", gw.String())
	in("nft", "add table ip agc; add chain ip agc pre { type nat hook prerouting priority dstnat; }; "+
		"add rule ip agc pre iifname wg-agent ip daddr != "+gw.String()+" tcp dport 80 redirect to :15080; "+
		"add rule ip agc pre iifname wg-agent ip daddr != "+gw.String()+" tcp dport 443 redirect to :15443")

	requests, proxyLog = filepath.Join(dir, "requests.jsonl"), filepath.Join(dir, "agentproxyd.log")
	script := filepath.Join(dir, "upstream.py")
	if err := os.WriteFile(script, []byte(codeUpstream), 0o600); err != nil {
		t.Fatal(err)
	}
	upstream := exec.Command("ip", "netns", "exec", codeGateway, "python3", script, codeUpstreamIP, cert, key, requests)
	out, err := upstream.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	upstream.Stderr = os.Stderr
	startUntilEnd(t, upstream)
	if line, _ := bufio.NewReader(out).ReadString('\n'); strings.TrimSpace(line) != "ready" {
		t.Fatalf("the stand-ins did not start: %q", line)
	}

	log, err := os.Create(proxyLog)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	proxy := exec.Command("ip", "netns", "exec", codeGateway, proxyBinary, "-tunnel-cidr", codeTunnelCIDR, "-addresses", codeEgressIP,
		"-http-listen", gw.String()+":15080", "-tls-listen", gw.String()+":15443", "-registration-listen", gw.String()+":15081",
		"-metrics-listen", "127.0.0.1:9473")
	proxy.Env = append(os.Environ(), "SSL_CERT_FILE="+bundle)
	proxy.Stdout, proxy.Stderr = log, log
	startUntilEnd(t, proxy)
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(readText(proxyLog), "agentproxyd: serving"); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("agentproxyd did not start:\n%s", readText(proxyLog))
		}
	}
	return []string{"FAAS_AGENT_EGRESS_GATEWAY=1", "FAAS_AGENT_EGRESS_IFACE=wg-agent", "FAAS_AGENT_EGRESS_SLICE=" + slice.String(),
		"FAAS_AGENT_EGRESS_PROXY_URL=http://" + netip.AddrPortFrom(gw, 15081).String()}, requests, proxyLog
}

func startUntilEnd(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
}

func readText(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

type codeRequest struct{ Host, Path, Auth, From string }

func codeRequests(t *testing.T, path string) []codeRequest {
	t.Helper()
	var out []codeRequest
	for line := range strings.Lines(readText(path)) {
		var r codeRequest
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("request log line %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func TestMetalAgentInTypeScriptFromDeployToRun(t *testing.T) {
	base, source := os.Getenv("FAAS_E2E_AGENT_RUN_BASE"), os.Getenv("FAAS_E2E_AGENT_PACKAGE")
	bins := os.Getenv("FAAS_E2E_BIN_DIR")
	if base == "" || source == "" || bins == "" || os.Getenv("FAAS_TEST_KERNEL") == "" || os.Getenv("FAAS_BUILDER_BASE_PATH") == "" ||
		os.Getenv(e2etest.FleetIdentityEnv) == "" || os.Getenv("FAAS_E2E_PRIVATE_NETNS") != "1" {
		t.Skip("set FAAS_E2E_PRIVATE_NETNS=1 in a network namespace of its own, FAAS_TEST_KERNEL, FAAS_BUILDER_BASE_PATH, " +
			"FAAS_E2E_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init), FAAS_E2E_BIN_DIR (with gregale and agentproxyd), " +
			e2etest.FleetIdentityEnv + " (the host's fleet.age), and FAAS_E2E_AGENT_PACKAGE (a folder with the package.json, the lockfile " +
			"and the packed SDK of an agent)")
	}
	ctx := context.Background()
	bundle, cert, key := codeCertificate(t, t.TempDir())
	egress, requests, proxyLog := startCodeGateway(t, filepath.Join(bins, "agentproxyd"), bundle, cert, key)
	admitAgentBase(t, ctx, base)
	pool := pgtest.OpenMigrated(t)
	h := e2etest.Start(t, pool, e2etest.APID|e2etest.Schedd|e2etest.VMMD|e2etest.Imaged|e2etest.Gatewayd|e2etest.Builderd|
		e2etest.Agentd|e2etest.Outboundd|e2etest.AgentSecretd, append(egress,
		// secretd gives a proxy only values that apid bound to their account.
		"FAAS_RUNTIME_SECRET_BINDING=account",
		"SSL_CERT_FILE="+bundle, "FAAS_AI_GATEWAY_ENABLED=1", "FAAS_SCHEDD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_NODES=default-local",
		"FAAS_VMMD_AGENT_RUNS=1", "FAAS_SCHEDD_AGENT_RUN_BASE_KEY="+base,
		"FAAS_SCHEDD_AGENT_RUN_LAYER_KEY="+agentLayer(t, t.TempDir()))...)
	defer func() {
		if t.Failed() {
			h.DumpLogs(t)
			t.Logf("agentproxyd:\n%s\nrequests:\n%s", readText(proxyLog), readText(requests))
		}
	}()
	client := apiClient{t: t, base: h.APIDURL, token: h.SeedAccount(ctx, api.PlanPro, "agent-code")}

	modelOrigin, modelKey := "https://"+codeModelHost, "sk-ant-e2e-placeholder"
	realModel := os.Getenv("FAAS_E2E_ANTHROPIC_KEY_FILE") != ""
	if realModel {
		modelOrigin, modelKey = "https://api.anthropic.com", strings.TrimSpace(readText(os.Getenv("FAAS_E2E_ANTHROPIC_KEY_FILE")))
		if modelKey == "" {
			t.Fatal("FAAS_E2E_ANTHROPIC_KEY_FILE has no key")
		}
		if origin := os.Getenv("FAAS_E2E_ANTHROPIC_ORIGIN"); origin != "" {
			modelOrigin = origin
		}
	}
	var integration api.OutboundIntegrationOffer
	client.do(http.MethodPost, "/v1/outbound/integrations", api.CreateOutboundIntegrationRequest{Name: "anthropic", Origin: modelOrigin,
		AllowedMethods: []string{http.MethodPost}, AllowedPathPrefixes: []string{"/v1"}, AIProvider: "anthropic"}, &integration)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/credential",
		api.PutOutboundCredentialRequest{Authorization: modelKey}, nil)
	client.do(http.MethodPut, "/v1/outbound/integrations/"+integration.ID+"/ai-prices", api.PutOutboundAIPricesRequest{Entries: []api.OutboundAIPriceEntry{
		{ModelPrefix: "claude-", InputMillicentsPerMTok: 300_000, OutputMillicentsPerMTok: 1_500_000}}}, nil)

	const app = "price-agents"
	client.do(http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: app, Type: "app"}, nil)
	client.do(http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: "payments"}, nil)
	for key, value := range map[string]string{"PRICE_KEY": codeLiveValue, "PRICE_KEY_TEST": codeTestValue} {
		client.do(http.MethodPut, "/v1/secret-groups/payments/values/"+key, api.SetSecretGroupValueRequest{Value: value}, nil)
	}

	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.CopyFS(dir, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"agents/prices.ts": codeAgent,
		"gregale.yaml": "agents_only: true\nagents:\n  - { name: prices, code: agents/prices.ts }\n"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	deploy := func(reason string) (string, error) {
		cmd := exec.CommandContext(ctx, filepath.Join(bins, "gregale"), "deploy", "--json", "--name", app, "--path", dir, "--wait", "--timeout", "25m",
			"--yes", "--reason", reason)
		cmd.Env = append(os.Environ(), "FAAS_API="+h.APIDURL, "FAAS_TOKEN="+client.token, "HOME="+t.TempDir())
		began := time.Now()
		out, err := cmd.CombinedOutput()
		t.Logf("deploy (%s) took %s: %v", reason, time.Since(began).Round(time.Second), err)
		return string(out), err
	}

	// The code names a group that nobody linked to the app.
	if out, err := deploy("the group is not linked"); err == nil || !strings.Contains(out, api.CodeAgentSecretNotLinked) && !strings.Contains(out, "not linked") {
		t.Fatalf("a deploy whose secrets are not linked: %v\n%s", err, out)
	}
	client.do(http.MethodPost, "/v1/secret-groups/payments/links", api.CreateSecretGroupLinkRequest{App: app, Scope: api.DefaultEnvScope}, nil)
	if out, err := deploy("the group is linked"); err != nil {
		t.Fatalf("deploy: %v\n%s", err, out)
	}

	// The release's test case ran the tool against the API, with the test value.
	check := func(who, value string, got []codeRequest) {
		t.Helper()
		if len(got) == 0 {
			t.Fatalf("%s: the API got no request", who)
		}
		for _, r := range got {
			if r.Host != codeAPIHost || r.Path != "/v1/prices/x1" || r.Auth != "Bearer "+value || r.From != codeEgressIP {
				t.Errorf("%s: the API got %+v, want the %s value from %s", who, r, value, codeEgressIP)
			}
		}
	}
	tested := codeRequests(t, requests)
	check("the test case", codeTestValue, tested)

	var run struct{ ID, State string }
	client.do(http.MethodPost, "/v1/agents/prices/runs", map[string]any{"inputs": map[string]any{"id": "x1"}}, &run)
	for deadline := time.Now().Add(5 * time.Minute); run.State != "succeeded"; time.Sleep(time.Second) {
		if run.State == "failed" || run.State == "canceled" || time.Now().After(deadline) {
			t.Fatalf("run %+v", run)
		}
		client.do(http.MethodGet, "/v1/agent-runs/"+run.ID, nil, &run)
	}
	check("the customer's run", codeLiveValue, codeRequests(t, requests)[len(tested):])

	var outputs json.RawMessage
	client.do(http.MethodGet, "/v1/agent-runs/"+run.ID+"/outputs", nil, &outputs)
	seen := string(outputs)
	wants := []string{"12 USD", "gregale_ph_", "closed"}
	if realModel {
		wants = wants[:1] // it answers in its own words
		t.Logf("the real model's run: %s", seen)
	}
	for _, want := range wants {
		if !strings.Contains(seen, want) {
			t.Errorf("no %q in the run's outputs %s", want, seen)
		}
	}
	for _, value := range []string{codeLiveValue, codeTestValue, modelKey} {
		if strings.Contains(seen, value) || strings.Contains(readText(proxyLog), value) {
			t.Errorf("a secret's value is in the run's outputs or in agentproxyd's log")
		}
	}
	var audited int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_credential_seal_audit WHERE created_by = 'run:' || $1`, run.ID).Scan(&audited); err != nil || audited == 0 {
		t.Errorf("secretd's audit has %d rows for the run: %v", audited, err)
	}
}
