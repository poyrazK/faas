// adr: 20261027090010, 20261027090014
package main

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261205174347 — a replica's session cap is a setting, bounded by
// api.AgentdSandboxConcurrencyMax.
func TestSandboxConfigFromEnv(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "FAAS_AGENTD_SANDBOX_CONCURRENCY" {
				return v
			}
			return ""
		}
	}
	for v, want := range map[string]int{"": api.AgentdSandboxConcurrencyDefault, "600": 600, "4000": 4000} {
		scfg, err := sandboxConfigFromEnv(env(v))
		if err != nil || scfg.Concurrency != want {
			t.Errorf("FAAS_AGENTD_SANDBOX_CONCURRENCY=%q: %d, %v; want %d", v, scfg.Concurrency, err, want)
		}
	}
	for _, v := range []string{"0", "-1", "4001", "many"} {
		if _, err := sandboxConfigFromEnv(env(v)); err == nil {
			t.Errorf("FAAS_AGENTD_SANDBOX_CONCURRENCY=%q accepted", v)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := func(values map[string]string) func(string) string { return func(k string) string { return values[k] } }
	cfg, target, tlsCfg, err := configFromEnv(env(nil))
	if err != nil || target != "unix:///run/faas/schedd.sock" || tlsCfg != nil || cfg.Owner == "" {
		t.Fatalf("defaults: %+v %q %v %v", cfg, target, tlsCfg, err)
	}
	cfg, _, _, err = configFromEnv(env(map[string]string{"FAAS_AGENTD_CONCURRENCY": "16", "FAAS_AGENTD_LEASE_TTL": "45s"}))
	if err != nil || cfg.Concurrency != 16 || cfg.LeaseTTL != 45*time.Second {
		t.Fatalf("set: %+v %v", cfg, err)
	}
	for name, values := range map[string]map[string]string{
		"bad concurrency": {"FAAS_AGENTD_CONCURRENCY": "0"},
		"short lease":     {"FAAS_AGENTD_LEASE_TTL": "1s"},
		"missing key":     {"FAAS_AGENTD_SCHEDD_TLS_CERT_PATH": "/nope/cert.pem"},
	} {
		if _, _, _, err := configFromEnv(env(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
