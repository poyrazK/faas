package main

// adr: 20261208174206 §5 — egress_trust writes the session CA and its SPKI
// hash, appends the CA once to each system bundle (a link to one counts
// once), and gives commands the placeholders and CA variables beneath the
// session's own environment.

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestSandboxEgressTrustInstallsTheCAAndPlaceholders(t *testing.T) {
	f := newSandboxFixture(t)
	root := t.TempDir()
	f.srv.fsRoot = root
	certs := filepath.Join(root, "etc/ssl/certs")
	if err := os.MkdirAll(certs, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(certs, "ca-certificates.crt")
	if err := os.WriteFile(bundle, []byte("-----BEGIN CERTIFICATE-----\nold\n-----END CERTIFICATE-----"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("certs/ca-certificates.crt", filepath.Join(root, "etc/ssl/cert.pem")); err != nil {
		t.Fatal(err)
	}
	caPEM, _, err := agentproxy.NewSessionCA("sb-1", []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ph := "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	req := sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: caPEM, Env: map[string]string{"GITHUB_TOKEN": ph}}
	for range 2 {
		res := f.call(t, req, nil, nil)
		if res.err != nil {
			t.Fatal(res.err)
		}
		var got sandboxproto.EgressTrustResult
		if err := json.Unmarshal(res.raw, &got); err != nil || len(got.Bundles) != 1 || got.Bundles[0] != "/etc/ssl/certs/ca-certificates.crt" {
			t.Fatalf("result = %s %v", res.raw, err)
		}
	}
	b, _ := os.ReadFile(bundle)
	if strings.Count(string(b), strings.TrimSpace(caPEM)) != 1 || !strings.HasPrefix(string(b), "-----BEGIN CERTIFICATE-----\nold") {
		t.Fatalf("bundle = %q", b)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "etc/gregale/egress-ca.pem")); string(got) != caPEM {
		t.Fatalf("ca file = %q", got)
	}
	want, _ := agentproxy.CASPKIHash(caPEM)
	if got, _ := os.ReadFile(filepath.Join(root, "etc/gregale/egress-ca.spki")); strings.TrimSpace(string(got)) != want {
		t.Fatalf("spki = %q, want %q", got, want)
	}

	// The session's own env and a command's go over the platform's.
	if res := f.call(t, sandboxproto.Request{Op: sandboxproto.OpSessionEnv, Env: map[string]string{"OTHER": "1"}}, nil, nil); res.err != nil {
		t.Fatal(res.err)
	}
	env := f.srv.commandEnv(map[string]string{"NODE_EXTRA_CA_CERTS": "/mine.pem"})
	if env["GITHUB_TOKEN"] != ph || env["OTHER"] != "1" || env["NODE_EXTRA_CA_CERTS"] != "/mine.pem" ||
		env["SSL_CERT_FILE"] != "/etc/ssl/certs/ca-certificates.crt" {
		t.Fatalf("env = %v", env)
	}
	env = f.srv.commandEnv(nil)
	if env["NODE_EXTRA_CA_CERTS"] != "/etc/gregale/egress-ca.pem" {
		t.Fatalf("env = %v", env)
	}
}

func TestSandboxEgressTrustRefusesWhatIsNotACA(t *testing.T) {
	f := newSandboxFixture(t)
	f.srv.fsRoot = t.TempDir()
	for _, ca := range []string{"", "not pem", "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"} {
		// A refusal may come before the call is acknowledged or after.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		host, guest := net.Pipe()
		go f.srv.serve(ctx, guest)
		var res sandboxproto.EgressTrustResult
		err := sandboxproto.Do(ctx, host, sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: ca},
			func(uint32, []byte) error { return nil }, &res)
		_ = host.Close()
		cancel()
		if err == nil || !strings.Contains(err.Error(), "egress_ca") {
			t.Errorf("%q: err = %v, want a refused egress_ca", ca, err)
		}
	}
	if !sandboxproto.IsHostOnly(sandboxproto.OpEgressTrust) {
		t.Fatal("a caller could send egress_trust")
	}
}

// adr: 20261208174206 §5 — a cold boot's sandbox-egress-trust.json is read
// before the template's commands; a missing file is no broker, a broken one
// fails the boot.
func TestReadSandboxEgressTrustBoot(t *testing.T) {
	root := t.TempDir()
	if _, ok, err := readSandboxEgressTrustBoot(root); ok || err != nil {
		t.Fatalf("no file: ok %v err %v", ok, err)
	}
	p := filepath.Join(root, sandboxEgressTrustBootRelativePath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"egress_ca":"pem","env":{"T":"gregale_ph_x"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b, ok, err := readSandboxEgressTrustBoot(root)
	if !ok || err != nil || b.EgressCA != "pem" || b.Env["T"] != "gregale_ph_x" {
		t.Fatalf("file: %+v ok %v err %v", b, ok, err)
	}
	withAuths := `{"egress_ca":"pem","docker_auths":[{"registry":"ghcr.io","username":"octo","placeholder":"gregale_ph_x","hosts":["ghcr.io"]}]}`
	if err := os.WriteFile(p, []byte(withAuths), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _, err := readSandboxEgressTrustBoot(root); err != nil || len(b.DockerAuths) != 1 || b.DockerAuths[0].Username != "octo" {
		t.Fatalf("registry logins: %+v %v", b, err)
	}
	if err := os.WriteFile(p, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readSandboxEgressTrustBoot(root); err == nil {
		t.Fatal("a broken file read as no broker")
	}
}
