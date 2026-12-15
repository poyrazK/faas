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
}
