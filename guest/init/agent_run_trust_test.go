package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

// adr: 20261226200000 §6 — a run's programs trust its broker's CA and see the
// placeholders; the variables the platform sets win over them.
func TestAgentRunTrustEnv(t *testing.T) {
	caPEM, _, err := agentproxy.NewSessionCA("run-1", []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const placeholder = "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	root := t.TempDir()
	req := agentrunproto.Request{Env: map[string]string{"ANTHROPIC_BASE_URL": "http://relay"},
		EgressTrust: &agentrunproto.EgressTrust{CA: caPEM, Env: map[string]string{"API_KEY": placeholder, "ANTHROPIC_BASE_URL": placeholder}}}
	env, err := agentRunTrustEnv(root, req)
	if err != nil {
		t.Fatal(err)
	}
	if env["API_KEY"] != placeholder || env["ANTHROPIC_BASE_URL"] != "http://relay" || env["NODE_EXTRA_CA_CERTS"] != "/etc/gregale/egress-ca.pem" {
		t.Fatalf("env = %v", env)
	}
	if got, err := os.ReadFile(filepath.Join(root, "etc/gregale/egress-ca.pem")); err != nil || string(got) != caPEM {
		t.Fatalf("CA file = %q, %v", got, err)
	}
	req.EgressTrust.CA = "not pem"
	if _, err := agentRunTrustEnv(root, req); err == nil {
		t.Fatal("a broken CA was accepted")
	}
	empty := t.TempDir()
	req.EgressTrust = nil
	req.SecretEnv = map[string]string{"DATABASE_URL": "postgres://db", "ANTHROPIC_BASE_URL": "http://elsewhere"}
	if env, err := agentRunTrustEnv(empty, req); err != nil || len(env) != 2 || env["DATABASE_URL"] != "postgres://db" || env["ANTHROPIC_BASE_URL"] != "http://relay" {
		t.Fatalf("with an exposed secret: %v, %v", env, err)
	}
	req.SecretEnv = nil
	if env, err := agentRunTrustEnv(empty, req); err != nil || len(env) != 1 {
		t.Fatalf("without secrets: %v, %v", env, err)
	}
	if entries, _ := os.ReadDir(empty); len(entries) != 0 {
		t.Fatalf("a run without secrets changed its files: %v", entries)
	}
}
