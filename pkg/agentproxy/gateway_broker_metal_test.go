//go:build metal

// adr: 20261208174206 §3, §6 — through the real agentproxyd binary on the
// gateway topology, a registration that carries a broker makes the proxy
// terminate the agent VM's TLS for a credential host with the session CA,
// swap the placeholder in Authorization, a named header and a named query
// parameter (and nowhere else), verify the upstream's certificate, put the
// placeholder back in response headers that echo the value, refuse a
// request whose Host is not the connection's, and log the connection as
// brokered with its swap count.
// adr: 20261224200000 §3 — rules on a host without a credential let the
// requests they name through and answer any other with a 403.
package agentproxy_test

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	brokerUpstreamIP = "45.0.0.11"
	brokerHost       = "api.broker.test"
	rulesOpenHost    = "rules.broker.test"
	rulesShutHost    = "shut.broker.test"
	npmHost          = "npm.broker.test"
	modelHost        = "model.broker.test"
	forwardedHost    = "orders.broker.test"
	edgeAppHost      = "app.edge.test"
	forwardHost      = "hook.example.com" // a forward takes public names only; the test resolves it
	brokerValue      = "ghp_metalRealSecret42"
	brokerPH         = "gregale_ph_metalbrokerabcdefghijklmnopqrstu"
)

// brokerUpstream answers every GET with what it received, and echoes the
// Authorization header back in X-Echo.
const brokerUpstream = `
import http.server, json, ssl, sys
class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def do_GET(self):
        got = {"auth": self.headers.get("Authorization", ""), "api_key": self.headers.get("X-Api-Key", ""),
               "other": self.headers.get("X-Other", ""), "path": self.path, "host": self.headers.get("Host", "")}
        body = json.dumps(got).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-Echo", got["auth"])
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *a):
        pass
srv = http.server.ThreadingHTTPServer((sys.argv[1], 443), H)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(sys.argv[2], sys.argv[3])
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
print("ready", flush=True)
srv.serve_forever()
`

// brokerClient connects to ip:443 naming host, trusts only the CA file,
// sends one request with reqHost and the placeholder in Authorization, a
// named header, an unnamed header and the query, and prints the response
// or "error <reason>".
const brokerClient = `
import socket, ssl, sys
ip, host, ca, req_host, ph = sys.argv[1:6]
try:
    ctx = ssl.create_default_context(cafile=ca)
    s = socket.create_connection((ip, 443), timeout=10)
    t = ctx.wrap_socket(s, server_hostname=host)
    t.sendall(("GET /v1/user?key=" + ph + "&other=" + ph + " HTTP/1.1\r\nHost: " + req_host +
               "\r\nAuthorization: Bearer " + ph + "\r\nX-Api-Key: " + ph + "\r\nX-Other: " + ph +
               "\r\nConnection: close\r\n\r\n").encode())
    data = b""
    while True:
        b = t.recv(65536)
        if not b:
            break
        data += b
    print(data.decode("latin-1"))
except Exception as e:
    print("error", type(e).__name__, e)
`

// brokerRegister PUTs a registration body from a file and prints the
// status and the answer.
const brokerRegister = `
import sys, urllib.request
req = urllib.request.Request(sys.argv[1], data=open(sys.argv[2], "rb").read(), method="PUT",
                             headers={"Content-Type": "application/json"})
try:
    r = urllib.request.urlopen(req, timeout=5)
    print(r.status, r.read().decode())
except urllib.error.HTTPError as e:
    print(e.code, e.read().decode()[:300])
`

// brokerUpstreamCert makes a CA and a leaf for brokerHost signed by it,
// written as ca.pem, leaf.pem and key.pem in dir.
func brokerUpstreamCert(t *testing.T, dir string) (caFile, leafFile, keyFile string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "metal upstream CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: brokerHost}, DNSNames: []string{brokerHost, rulesOpenHost, rulesShutHost, npmHost, modelHost, forwardedHost, forwardHost, edgeAppHost},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	caFile, leafFile, keyFile = filepath.Join(dir, "ca.pem"), filepath.Join(dir, "leaf.pem"), filepath.Join(dir, "key.pem")
	for path, block := range map[string]*pem.Block{caFile: {Type: "CERTIFICATE", Bytes: caDER},
		leafFile: {Type: "CERTIFICATE", Bytes: leafDER}, keyFile: {Type: "PRIVATE KEY", Bytes: pk}} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return caFile, leafFile, keyFile
}

// startBrokerUpstream serves script on brokerUpstreamIP until the test ends.
func (g *gwTopo) startBrokerUpstream(script, leaf, key string) {
	t := g.t
	t.Helper()
	gwRun(t, "ip", "-n", g.inet, "addr", "add", brokerUpstreamIP+"/24", "dev", "eth0")
	g.serveTLS(g.inet, brokerUpstreamIP, script, leaf, key)
}

// serveTLS runs script in ns on addr until the test ends.
func (g *gwTopo) serveTLS(ns, addr, script, leaf, key string) {
	t := g.t
	t.Helper()
	up := exec.Command("ip", "netns", "exec", ns, "python3", g.script("upstream.py", script), addr, leaf, key)
	upOut, err := up.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	up.Stderr = os.Stderr
	if err := up.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = up.Process.Kill(); _ = up.Wait() })
	if line, _ := bufio.NewReader(upOut).ReadString('\n'); strings.TrimSpace(line) != "ready" {
		t.Fatalf("upstream did not start: %q", line)
	}
}

func TestMetalAgentEgressGatewayBrokersCredentials(t *testing.T) {
	gwRequire(t)
	certDir := t.TempDir()
	upstreamCA, leaf, key := brokerUpstreamCert(t, certDir)
	// agentproxyd verifies brokered upstreams against the system roots,
	// which Go reads from SSL_CERT_FILE; the child inherits it.
	t.Setenv("SSL_CERT_FILE", upstreamCA)
	g := newGatewayTopo(t)

	g.startBrokerUpstream(brokerUpstream, leaf, key)

	caPEM, caKeyPEM, err := agentproxy.NewSessionCA(gwSandbox, []string{brokerHost, rulesOpenHost, rulesShutHost}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sessionCA := filepath.Join(certDir, "session-ca.pem")
	if err := os.WriteFile(sessionCA, []byte(caPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := func(host, method, ph string) agentproxy.BrokerCredential {
		return agentproxy.BrokerCredential{Placeholder: ph, Name: "rules", Use: api.SandboxCredentialUseRules, Hosts: []string{host},
			Allow: []api.SandboxCredentialRule{{Methods: []string{method}, Paths: []string{"/v1/**"}}}}
	}
	body, err := json.Marshal(agentproxy.RegistrationRequest{AccountID: gwAccount, SandboxID: gwSandbox,
		Broker: &agentproxy.BrokerSpec{CACertPEM: caPEM, CAKeyPEM: caKeyPEM, Credentials: []agentproxy.BrokerCredential{
			agentproxy.RequestRulesMarker(),
			rules(rulesOpenHost, "GET", "gregale_ph_metalrulesaabcdefghijklmnopqrstu"),
			rules(rulesShutHost, "POST", "gregale_ph_metalrulesbabcdefghijklmnopqrstu"),
			{Placeholder: brokerPH, Value: brokerValue, Hosts: []string{brokerHost}, Headers: []string{"x-api-key"}, Query: []string{"key"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + g.gwAddr.String() + ":15081/v1/registrations/" + g.agentIP.String()
	got := strings.TrimSpace(g.in(g.node, "python3", g.script("register_broker.py", brokerRegister), url, g.script("broker.json", string(body))))
	if !strings.HasPrefix(got, "200 ") || !strings.Contains(got, `"brokered":3`) {
		t.Fatalf("broker registration = %q", got)
	}
	if strings.Contains(got, brokerValue) || strings.Contains(got, "PRIVATE KEY") {
		t.Fatalf("the registration answered a secret: %q", got)
	}

	request := func(reqHost string) string {
		t.Helper()
		return g.in(g.vm1, "python3", g.script("broker_client.py", brokerClient), brokerUpstreamIP, brokerHost, sessionCA, reqHost, brokerPH)
	}

	resp := request(brokerHost)
	head, payload, ok := strings.Cut(resp, "\r\n\r\n")
	if !ok || !strings.HasPrefix(head, "HTTP/1.1 200") {
		t.Fatalf("brokered request:\n%s", resp)
	}
	var seen struct{ Auth, APIKey, Other, Path, Host string }
	if err := json.Unmarshal([]byte(strings.TrimSpace(payload)), &struct {
		Auth   *string `json:"auth"`
		APIKey *string `json:"api_key"`
		Other  *string `json:"other"`
		Path   *string `json:"path"`
		Host   *string `json:"host"`
	}{&seen.Auth, &seen.APIKey, &seen.Other, &seen.Path, &seen.Host}); err != nil {
		t.Fatalf("upstream answer %q: %v", payload, err)
	}
	if seen.Auth != "Bearer "+brokerValue || seen.APIKey != brokerValue {
		t.Errorf("upstream got Authorization %q and X-Api-Key %q, want the value", seen.Auth, seen.APIKey)
	}
	if seen.Other != brokerPH {
		t.Errorf("an unnamed header was swapped: %q", seen.Other)
	}
	if seen.Path != "/v1/user?key="+brokerValue+"&other="+brokerPH {
		t.Errorf("upstream path %q: want only the named query parameter swapped", seen.Path)
	}
	if seen.Host != brokerHost {
		t.Errorf("upstream Host %q", seen.Host)
	}
	if !strings.Contains(head, "X-Echo: Bearer "+brokerPH) || strings.Contains(head, brokerValue) {
		t.Errorf("response headers echo the value, or lost the placeholder:\n%s", head)
	}

	// Domain fronting: the request names another host on the brokered
	// connection; nothing is swapped or sent on.
	fronted := request("other.broker.test")
	if !strings.HasPrefix(fronted, "HTTP/1.1 421") || strings.Contains(fronted, brokerValue) {
		t.Errorf("a fronted request:\n%s", fronted)
	}

	var brokered []map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for len(brokered) < 2 && time.Now().Before(deadline) {
		brokered = brokered[:0]
		for _, r := range g.connLog() {
			if r["brokered"] == true {
				brokered = append(brokered, r)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(brokered) != 2 {
		t.Fatalf("brokered connection records = %v, want 2", brokered)
	}
	if brokered[0]["swaps"] != float64(3) || brokered[1]["swaps"] != float64(0) {
		t.Errorf("swaps = %v and %v, want 3 then 0", brokered[0]["swaps"], brokered[1]["swaps"])
	}
	// Rules on hosts without a credential: one takes the client's GET, the
	// other only POST. Neither has the credential's value swapped in.
	ruled := func(host string) string {
		t.Helper()
		return g.in(g.vm1, "python3", g.script("rules_client.py", brokerClient), brokerUpstreamIP, host, sessionCA, host, brokerPH)
	}
	if got := ruled(rulesOpenHost); !strings.HasPrefix(got, "HTTP/1.1 200") || !strings.Contains(got, rulesOpenHost) || strings.Contains(got, brokerValue) {
		t.Errorf("a request the host's rules allow:\n%s", got)
	}
	if got := ruled(rulesShutHost); !strings.HasPrefix(got, "HTTP/1.1 403") || !strings.Contains(got, agentproxy.CodeRequestNotAllowed) {
		t.Errorf("a request the host's rules do not allow:\n%s", got)
	}
	if strings.Contains(g.read(g.proxyLog), brokerValue) {
		t.Error("agentproxyd logged the credential value")
	}
	// The upstream saw the gateway's agent address, not the VM's.
	if p := brokered[0]["egress"]; p != g.wantEgress.String() {
		t.Errorf("egress %v, want %s", p, g.wantEgress)
	}
}
