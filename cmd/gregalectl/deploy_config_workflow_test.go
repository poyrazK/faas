package main

import (
	"strings"
	"testing"
)

// TestDeployConfigGatesMatchNightly: the gates that parse, lint and render
// deploy/ansible, the Prometheus rules and the nftables renderers run nightly
// (ci.yml) and on dispatch (deploy-config.yml), and both workflows run the
// same commands. Pull requests do not run them (ADR-20261029121500,
// amendment 1).
func TestDeployConfigGatesMatchNightly(t *testing.T) {
	dispatched := readWorkflow(t, "deploy-config.yml")
	nightly := readWorkflow(t, "ci.yml")
	if !strings.Contains(dispatched, "\n  workflow_dispatch:\n") {
		t.Error("deploy-config.yml cannot be dispatched")
	}
	// Its own nightly job: ci.yml's checks job skips the gates whenever an
	// earlier step fails.
	if !strings.Contains(dispatched, "\n  workflow_call:\n") || !strings.Contains(nightly, "    uses: ./.github/workflows/deploy-config.yml\n") {
		t.Error("ci.yml does not call deploy-config.yml nightly")
	}
	for _, gate := range []string{
		"scripts/ci/deploy_config_gates.sh promtool-install",
		"scripts/ci/deploy_config_gates.sh rules",
		"scripts/ci/deploy_config_gates.sh syntax",
		"scripts/ci/deploy_config_gates.sh templates",
		"make ansible-lint",
		"make prometheus-alert-metadata-check",
		"make alertmanager-config-check",
		"make notification-delivery-check",
		"make egress-check",
	} {
		if !strings.Contains(dispatched, gate) {
			t.Errorf("deploy-config.yml does not run %q", gate)
		}
		if !strings.Contains(nightly, gate) {
			t.Errorf("ci.yml does not run %q", gate)
		}
	}
}
