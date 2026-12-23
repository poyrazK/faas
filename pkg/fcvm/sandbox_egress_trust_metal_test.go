//go:build metal

// adr: 20261208174206 §5 — in a real session VM, egress_trust writes the
// session CA, appends it once to the system bundle, gives every command the
// placeholders and the CA variables (never a value), so the guest's TLS
// trusts a leaf the CA issued for a credential host and its name
// constraints refuse one for any other host.
package fcvm

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wire"
)

// egressTrustTLSCheck serves LEAF/KEY on loopback and connects with the
// guest's default trust, naming HOST; it prints "verified" or "refused
// <reason>".
const egressTrustTLSCheck = `
import os, socket, ssl, threading
open("/tmp/leaf.pem", "w").write(os.environ["LEAF"]); open("/tmp/key.pem", "w").write(os.environ["KEY"])
srv = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); srv.load_cert_chain("/tmp/leaf.pem", "/tmp/key.pem")
ls = socket.socket(); ls.bind(("127.0.0.1", 0)); ls.listen(1)
def serve():
    c, _ = ls.accept()
    try:
        srv.wrap_socket(c, server_side=True).close()
    except Exception:
        c.close()
threading.Thread(target=serve, daemon=True).start()
s = socket.create_connection(("127.0.0.1", ls.getsockname()[1]), timeout=5)
try:
    ssl.create_default_context().wrap_socket(s, server_hostname=os.environ["HOST"])
    print("verified")
except ssl.SSLCertVerificationError as e:
    print("refused", e.verify_message)
`

// egressTrustLeaf issues a server leaf for host from a session CA.
func egressTrustLeaf(t *testing.T, caPEM, caKeyPEM, host string) (leafPEM, keyPEM string) {
	t.Helper()
	cb, _ := pem.Decode([]byte(caPEM))
	kb, _ := pem.Decode([]byte(caKeyPEM))
	if cb == nil || kb == nil {
		t.Fatal("session CA PEM")
	}
	ca, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))
}

func TestMetalSandboxEgressTrust(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	const instance, sandboxID = "sbx-trust", "sbx-trust-1"
	ctx := context.Background()
	if _, err := m.WakeSandbox(ctx, SandboxWakeRequest{Instance: instance, SandboxID: sandboxID, AccountID: "acct-sandbox",
		Plan: api.PlanPro, BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	dialer, ok := m.vmm.(SandboxDialer)
	if !ok {
		t.Fatal("the metal VMM cannot dial sessions")
	}

	const host, placeholder = "api.github.com", "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	// ADR-20261207161113 §12: one registry login rides the same operation.
	const registry, registryUser, registryPlaceholder = "ghcr.io", "octo", "gregale_ph_234567abcdefghijklmnopqrstuvwxyz"
	caPEM, caKeyPEM, err := agentproxy.NewSessionCA(sandboxID, []string{host, registry}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	creds := &sandboxCredentials{caPEM: caPEM, env: map[string]string{"GH_TOKEN": placeholder},
		dockerAuths: []sandboxproto.DockerAuth{{Registry: registry, Username: registryUser, Placeholder: registryPlaceholder, Hosts: []string{registry}}}}
	// Twice, as a restore does: the bundle holds the CA once.
	for range 2 {
		if err := installSandboxEgressTrust(ctx, dialer, instance, creds); err != nil {
			t.Fatalf("egress_trust: %v", err)
		}
	}

	caLine := strings.Split(strings.TrimSpace(caPEM), "\n")[1]
	out, code := userExec(t, m, instance, sandboxID, `printf '%s|%s|%s\n' "$GH_TOKEN" "$NODE_EXTRA_CA_CERTS" "$SSL_CERT_FILE"
cat /etc/gregale/egress-ca.pem
grep -c '`+caLine+`' "$SSL_CERT_FILE"`)
	lines := strings.SplitN(out, "\n", 2)
	if code != 0 || len(lines) < 2 {
		t.Fatalf("env and bundle (exit %d):\n%s", code, out)
	}
	vars := strings.Split(lines[0], "|")
	if vars[0] != placeholder || vars[1] != "/etc/gregale/egress-ca.pem" || vars[2] == "" {
		t.Fatalf("command env GH_TOKEN|NODE_EXTRA_CA_CERTS|SSL_CERT_FILE = %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], caPEM) || strings.TrimSpace(strings.TrimPrefix(lines[1], caPEM)) != "1" {
		t.Fatalf("CA file and bundle count:\n%s", lines[1])
	}
	t.Logf("CA appended once to %s", vars[2])

	// The session's own variable wins over the platform's.
	var set sandboxproto.SessionEnvResult
	if _, err := sandboxDo(t, m, instance, sandboxID, sandboxproto.Request{Op: sandboxproto.OpSessionEnv,
		Env: map[string]string{"OWN": "mine"}}, &set); err != nil {
		t.Fatalf("session_env: %v", err)
	}
	if out, _ := userExec(t, m, instance, sandboxID, `printf '%s|%s' "$GH_TOKEN" "$OWN"`); out != placeholder+"|mine" {
		t.Fatalf("after session_env: %q", out)
	}

	tls := func(leafHost string) string {
		t.Helper()
		leaf, key := egressTrustLeaf(t, caPEM, caKeyPEM, leafHost)
		var res sandboxproto.ExecResult
		frames, err := sandboxDo(t, m, instance, sandboxID, sandboxproto.Request{Op: sandboxproto.OpExec,
			Argv:          []string{"/bin/sh", "-c", `python3 -c "$PY"`},
			Env:           map[string]string{"PY": egressTrustTLSCheck, "LEAF": leaf, "KEY": key, "HOST": leafHost},
			TimeoutMillis: 30_000, MaxOutputBytes: 64 << 10}, &res)
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("tls check for %s (exit %d): %v\n%s", leafHost, res.ExitCode, err, frames)
		}
		return strings.TrimSpace(frames)
	}
	if got := tls(host); got != "verified" {
		t.Fatalf("a leaf for the credential host: %s", got)
	}
	// The CA is name-constrained to its hosts: it cannot vouch for any other.
	if got := tls("evil.example.org"); !strings.HasPrefix(got, "refused") {
		t.Fatalf("a leaf for another host: %s", got)
	}

	// The registry login: the session user's and root's Docker configs hold
	// username:placeholder, Docker's certs.d trusts the session CA for the
	// registry, and no command's environment carries the placeholder.
	const readAuth = `python3 -c 'import base64,json,os;print(base64.b64decode(json.load(open(os.path.expanduser("~/.docker/config.json")))["auths"]["` + registry + `"]["auth"]).decode())'`
	want := registryUser + ":" + registryPlaceholder
	if out, code := userExec(t, m, instance, sandboxID, readAuth+`; env | grep -c `+registryPlaceholder+` || true`); code != 0 || strings.TrimSpace(out) != want+"\n0" {
		t.Fatalf("the session user's Docker login (exit %d): %q, want %q and no variable", code, out, want)
	}
	if out, code := rootExec(t, m, instance, sandboxID, readAuth+` && cmp /etc/docker/certs.d/`+registry+`/ca.crt /etc/gregale/egress-ca.pem && echo same`); code != 0 || strings.TrimSpace(out) != want+"\nsame" {
		t.Fatalf("root's Docker login and certs.d (exit %d): %q", code, out)
	}
}
