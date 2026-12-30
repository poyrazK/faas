//go:build metal

// adr: 20261224200000 §4-§6 — through the real agentproxyd binary on the
// gateway topology: an npm token goes with package reads only, a model
// credential goes to its integration's path only, and a forward reaches the
// customer's service, resolved at the gateway, signed and without the value.
package agentproxy_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
)

// usesUpstream answers any request with its method, path and headers.
const usesUpstream = `
import http.server, json, ssl, sys
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def answer(self):
        got = self.rfile.read(int(self.headers.get("Content-Length") or 0)).decode()
        body = json.dumps({"method": self.command, "path": self.path, "body": got, "peer": self.client_address[0],
                           "headers": {k.lower(): v for k, v in self.headers.items()}}).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    do_GET = do_PUT = do_POST = answer
    def log_message(self, *a):
        pass
srv = http.server.ThreadingHTTPServer((sys.argv[1], 443), H)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(sys.argv[2], sys.argv[3])
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
print("ready", flush=True)
srv.serve_forever()
`

// usesClient sends one request to ip naming host and prints
// {"status":...,"body":...} or {"error":...}.
const usesClient = `
import http.client, json, socket, ssl, sys
ip, ca, method, host, path, auth, body = sys.argv[1:8]
src = sys.argv[8] if len(sys.argv) > 8 else ""
wait = sys.argv[9] if len(sys.argv) > 9 else "20"
try:
    ctx = ssl.create_default_context(cafile=ca)
    c = http.client.HTTPSConnection(host, timeout=20, context=ctx)
    c.sock = ctx.wrap_socket(socket.create_connection((ip, 443), timeout=int(wait), source_address=(src, 0) if src else None), server_hostname=host)
    c.request(method, path, body=body or None, headers={"Authorization": auth} if auth else {})
    r = c.getresponse()
    print(json.dumps({"status": r.status, "body": r.read().decode()}))
except Exception as e:
    print(json.dumps({"error": type(e).__name__ + " " + str(e)}))
`

type usesSeen struct {
	Method, Path, Body, Peer string
	Headers                  map[string]string
}

func TestMetalAgentEgressGatewayCredentialUses(t *testing.T) {
	gwRequire(t)
	const (
		npmValue, modelValue, forwardValue = "npm_metalRealToken", "metal-model-token", "metal-forward-key"
		npmPH                              = "gregale_ph_metalnpmabcdefghijklmnopqrstuvwx"
		modelPH                            = "gregale_ph_metalmodelabcdefghijklmnopqrstuv"
		forwardPH                          = "gregale_ph_metalforwdabcdefghijklmnopqrstuv"
	)
	certDir := t.TempDir()
	upstreamCA, leaf, key := brokerUpstreamCert(t, certDir)
	t.Setenv("SSL_CERT_FILE", upstreamCA)
	// agentproxyd resolves a forward's service itself. ip netns exec gives
	// the gateway namespace this hosts file as its /etc/hosts.
	nsEtc := "/etc/netns/ag_gw"
	if err := os.MkdirAll(nsEtc, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(nsEtc) })
	if err := os.WriteFile(filepath.Join(nsEtc, "hosts"), []byte("127.0.0.1 localhost\n"+brokerUpstreamIP+" "+forwardHost+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := newGatewayTopo(t)
	g.startBrokerUpstream(usesUpstream, leaf, key)

	caPEM, caKeyPEM, err := agentproxy.NewSessionCA(gwSandbox, []string{npmHost, modelHost, forwardedHost}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sessionCA := filepath.Join(certDir, "session-ca.pem")
	if err := os.WriteFile(sessionCA, []byte(caPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(agentproxy.RegistrationRequest{AccountID: gwAccount, SandboxID: gwSandbox,
		Broker: &agentproxy.BrokerSpec{CACertPEM: caPEM, CAKeyPEM: caKeyPEM, Credentials: []agentproxy.BrokerCredential{
			agentproxy.RequestRulesMarker(),
			{Placeholder: npmPH, Value: npmValue, Name: "npm", Use: api.SandboxCredentialUseNPM, Hosts: []string{npmHost}},
			// apid turns a model credential into one with an implied rule.
			{Placeholder: modelPH, Value: modelValue, Name: "OPENAI_API_KEY", Hosts: []string{modelHost}, Headers: []string{"X-Api-Key"},
				Allow: []api.SandboxCredentialRule{{Paths: []string{"/i/mine/**"}}}},
			{Placeholder: forwardPH, Value: forwardValue, Name: "forward", Use: api.SandboxCredentialUseForward, Hosts: []string{forwardedHost},
				URL: "https://" + forwardHost + "/base"}}}})
	if err != nil {
		t.Fatal(err)
	}
	reg := "http://" + g.gwAddr.String() + ":15081/v1/registrations/" + g.agentIP.String()
	if got := strings.TrimSpace(g.in(g.node, "python3", g.script("register_uses.py", brokerRegister), reg, g.script("uses.json", string(body)))); !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"brokered":3`) {
		t.Fatalf("registration = %q", got)
	}

	client := g.script("uses_client.py", usesClient)
	do := func(method, host, path, auth, body string) (int, string) {
		t.Helper()
		out := g.in(g.vm1, "python3", client, brokerUpstreamIP, sessionCA, method, host, path, auth, body)
		var r struct {
			Status      int
			Body, Error string
		}
		if err := json.Unmarshal([]byte(out), &r); err != nil || r.Error != "" {
			t.Fatalf("%s %s%s: %s (%v)", method, host, path, out, err)
		}
		return r.Status, r.Body
	}
	served := func(method, host, path, auth, body string) usesSeen {
		t.Helper()
		status, raw := do(method, host, path, auth, body)
		var seen usesSeen
		if err := json.Unmarshal([]byte(raw), &seen); status != 200 || err != nil {
			t.Fatalf("%s %s%s = %d %s", method, host, path, status, raw)
		}
		return seen
	}

	if got := served("GET", npmHost, "/@acme%2flib", "", ""); got.Headers["authorization"] != "Bearer "+npmValue || got.Path != "/@acme%2flib" {
		t.Errorf("a package read arrived as %+v", got)
	}
	if got := served("PUT", npmHost, "/@acme%2flib", "", "{}"); got.Headers["authorization"] != "" {
		t.Errorf("a publish carried %q", got.Headers["authorization"])
	}

	if got := served("POST", modelHost, "/i/mine/v1/chat/completions", "Bearer "+modelPH, "{}"); got.Headers["authorization"] != "Bearer "+modelValue || got.Body != "{}" {
		t.Errorf("a model call arrived as %+v", got)
	}
	if status, raw := do("POST", modelHost, "/i/other/v1/chat/completions", "Bearer "+modelPH, "{}"); status != 403 || !strings.Contains(raw, agentproxy.CodeRequestNotAllowed) {
		t.Errorf("another integration's path = %d %s", status, raw)
	}

	got := served("POST", forwardedHost, "/orders?q=1", "Bearer own", "hello")
	h := func(name string) string { return got.Headers[strings.ToLower(name)] }
	asked := "https://" + forwardedHost + "/orders?q=1"
	want := api.SandboxForwardSignature(forwardValue, h(agentproxy.ForwardIDHeader), h(agentproxy.ForwardTimestampHeader), gwSandbox, "POST", asked)
	if got.Path != "/base/orders?q=1" || got.Body != "hello" || h("Host") != forwardHost || h(agentproxy.ForwardURLHeader) != asked || h(agentproxy.ForwardSignatureHeader) != want {
		t.Errorf("the service received %+v", got)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), forwardValue) {
		t.Error("the service was sent the signing key")
	}
	log := g.read(g.proxyLog)
	for _, v := range []string{npmValue, modelValue, forwardValue} {
		if strings.Contains(log, v) {
			t.Errorf("agentproxyd logged %s", v)
		}
	}
}
