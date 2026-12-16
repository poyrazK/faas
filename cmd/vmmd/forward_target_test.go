package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// TestRegisterComputeNode_ForwardTargetURL pins that vmmd's value wins
// on conflict: setting it publishes forwardd's overlay target, and a
// later registration without it clears the column, so one node turns
// forwardd forwarding on and off by itself.
func TestRegisterComputeNode_ForwardTargetURL(t *testing.T) {
	st := state.NewMemStore()
	cfg := ComputeNodeConfig{
		NodeName: "box-east-1",
		VPCPUs:   160, MemMB: 56000,
		MaxConcurrency: 200, AdmissionCeilingMB: 47600,
		ForwardTargetURL: " tcp://100.64.0.7:7443 ",
	}
	got, err := registerComputeNode(context.Background(), st, cfg, "unix:///x", nil, testLogger())
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if got.ForwardTargetURL == nil || *got.ForwardTargetURL != "tcp://100.64.0.7:7443" {
		t.Fatalf("forward_target_url = %v, want tcp://100.64.0.7:7443", got.ForwardTargetURL)
	}

	// An operator POST does not own the column and must not clear it.
	if _, err := st.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name: got.Name, TargetURL: "unix:///x", VPCPUs: 160, MemMB: 56000,
		MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 160,
	}); err != nil {
		t.Fatalf("operator upsert: %v", err)
	}
	node, err := st.ComputeNodeByName(context.Background(), got.Name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if node.ForwardTargetURL == nil {
		t.Fatal("operator upsert cleared forward_target_url")
	}

	cfg.ForwardTargetURL = ""
	got, err = registerComputeNode(context.Background(), st, cfg, "unix:///x", nil, testLogger())
	if err != nil {
		t.Fatalf("re-register: %v", err)
	}
	if got.ForwardTargetURL != nil {
		t.Fatalf("forward_target_url = %q after registering without it, want nil", *got.ForwardTargetURL)
	}
}

func TestLoadConfig_ForwardTargetURL(t *testing.T) {
	cases := []struct {
		name, value, env, want, err string
	}{
		{name: "unset", want: ""},
		{name: "overlay ip", value: "tcp://100.64.0.7:7443", want: "tcp://100.64.0.7:7443"},
		{name: "fqdn", value: "tcp://forwardd.bhs-2.faas:7443", want: "tcp://forwardd.bhs-2.faas:7443"},
		{name: "env overrides", value: "tcp://100.64.0.7:7443", env: "tcp://100.64.0.8:7443", want: "tcp://100.64.0.8:7443"},
		{name: "unix rejected", value: "unix:///run/faas/forwardd.sock", err: "want tcp://host:port"},
		{name: "no port", value: "tcp://100.64.0.7", err: "want tcp://host:port"},
		{name: "path rejected", value: "tcp://100.64.0.7:7443/x", err: "want tcp://host:port"},
		{name: "wildcard rejected", value: "tcp://0.0.0.0:7443", err: "bind form"},
		{name: "env wildcard rejected", env: "tcp://[::]:7443", err: "bind form"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAAS_FORWARD_TARGET_URL", tc.env)
			body := "[compute_node]\nname = \"box-east-1\"\n"
			if tc.value != "" {
				body += "forward_target_url = \"" + tc.value + "\"\n"
			}
			path := filepath.Join(t.TempDir(), "vmmd.toml")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "forward_target_url") {
					t.Fatalf("LoadConfig error = %v, want forward_target_url and %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.ComputeNode.ForwardTargetURL != tc.want {
				t.Fatalf("forward_target_url = %q, want %q", cfg.ComputeNode.ForwardTargetURL, tc.want)
			}
		})
	}
}
