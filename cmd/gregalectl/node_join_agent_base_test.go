package main

// adr: 20261027090010 §2 — every compute node's imaged stages the agent
// base, so a node's first sandbox session boots from a warm cache
// (ADR-20261205174347 amendment 2: apps and sessions share compute nodes).

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestNodeJoinRendersTheAgentBaseRef(t *testing.T) {
	task := nodeJoinTask(t, "Install the agent base image imaged stages")
	copyArgs, ok := task["ansible.builtin.copy"].(map[string]any)
	if !ok || copyArgs["dest"] != "/etc/systemd/system/faas-imaged.service.d/zz-faas-agent-base.conf" {
		t.Fatalf("agent base drop-in task = %v", task)
	}
	content, _ := copyArgs["content"].(string)
	want := "Environment=FAAS_AGENT_BASE_REF={{ (faas_join_agent_base_ref | default('')) or (imaged_agent_base_ref | default('')) }}"
	if !strings.Contains(content, want) {
		t.Fatalf("drop-in does not render FAAS_AGENT_BASE_REF from the release's ref, falling back to imaged_agent_base_ref:\n%s", content)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "group_vars", "compute_nodes", "agent_base.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var vars map[string]any
	if err := yaml.Unmarshal(raw, &vars); err != nil {
		t.Fatalf("parse agent_base.yml: %v", err)
	}
	ref, _ := vars["imaged_agent_base_ref"].(string)
	// imaged verifies the image by digest: a tag would stage whatever the
	// registry serves that day.
	if !regexp.MustCompile(`^ghcr\.io/poyrazk/agent-base@sha256:[0-9a-f]{64}$`).MatchString(ref) {
		t.Fatalf("imaged_agent_base_ref = %q, want a digest-pinned ghcr.io/poyrazk/agent-base reference", ref)
	}
	// ADR-20261124075005 amendment 2: the same imaged stages the shared
	// desktop base; empty stages nothing, so a set one must be digest-pinned.
	if want := "Environment=FAAS_SANDBOX_DESKTOP_BASE_REF={{ imaged_sandbox_desktop_base_ref_override if imaged_sandbox_desktop_base_ref_override is defined else ((faas_join_sandbox_desktop_base_ref | default('')) or (imaged_sandbox_desktop_base_ref | default(''))) }}"; !strings.Contains(content, want) {
		t.Fatalf("drop-in does not render FAAS_SANDBOX_DESKTOP_BASE_REF as operator override, else the release's ref, else imaged_sandbox_desktop_base_ref:\n%s", content)
	}
	if desktop, _ := vars["imaged_sandbox_desktop_base_ref"].(string); desktop != "" &&
		!regexp.MustCompile(`^ghcr\.io/poyrazk/sandbox-desktop@sha256:[0-9a-f]{64}$`).MatchString(desktop) {
		t.Fatalf("imaged_sandbox_desktop_base_ref = %q, want empty or a digest-pinned ghcr.io/poyrazk/sandbox-desktop reference", desktop)
	}
}
