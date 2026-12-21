package main

// adr: 20261213134629 §4, §6 — egress.tenant_ipv6 gives compute hosts the
// vmmd switch and the host masquerade of the tenant IPv6 prefix; the
// control plane gets nothing, and it is off by default.

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/manifest"
)

func TestManifestAnsibleTenantIPv6(t *testing.T) {
	// pkg/netns TestTenantIPv6Addr pins netns.TenantIPv6Prefix to the same
	// literal.
	if tenantIPv6Prefix != "fd64:fa00::/96" {
		t.Fatalf("tenantIPv6Prefix %s", tenantIPv6Prefix)
	}
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	for _, on := range []bool{false, true} {
		yaml := base
		if on {
			yaml += "egress:\n  tenant_ipv6: true\n"
		}
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatalf("renderManifestAnsibleFiles: %v", err)
		}
		var cpVars, computeVars string
		for _, file := range files {
			switch {
			case strings.HasSuffix(file.Path, "fsn-1.yml"):
				cpVars = string(file.Body)
			case strings.HasSuffix(file.Path, "fsn-2.yml"):
				computeVars = string(file.Body)
			}
		}
		want := "faas_tenant_ipv6: true\nmasquerade_cidr_v6: fd64:fa00::/96\n"
		if got := strings.Contains(computeVars, want); got != on {
			t.Errorf("on=%t: compute host vars carry tenant IPv6 = %t:\n%s", on, got, computeVars)
		}
		if strings.Contains(cpVars, "faas_tenant_ipv6") {
			t.Errorf("control-plane host received tenant IPv6:\n%s", cpVars)
		}
	}
}
