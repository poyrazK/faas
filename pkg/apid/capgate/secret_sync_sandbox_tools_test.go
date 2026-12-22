// adr: 20261218082208, 20261218142233 — organization secret syncs and
// sandbox tool statements and grants follow the flag of their feature. They
// had no capability, so they answered accounts the flag leaves out.
package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

func TestSecretSyncAndSandboxToolRoutesFollowTheirFlags(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	const other = "22222222-2222-4222-8222-222222222222"
	allow := true
	flags := map[string]platformflags.Definition{}
	for _, capability := range []string{"secrets", "agents", "secret-sync", "sandbox-tools"} {
		if key, ok := platformflags.CapabilityFlag(capability); ok {
			flags[key] = platformflags.Definition{Enabled: true, Default: capability == "secrets" || capability == "agents"}
		}
	}
	for _, capability := range []string{"secret-sync", "sandbox-tools"} {
		key, ok := platformflags.CapabilityFlag(capability)
		if !ok {
			t.Fatalf("%s has no flag", capability)
		}
		flags[key] = platformflags.Definition{Enabled: true, Rules: []platformflags.Rule{{ID: "preview", Accounts: []string{account}, Value: &allow}}}
	}
	gate := New(catalog, platformflags.NewSet(flags).Snapshot)
	for pattern, capability := range map[string]string{
		"GET /v1/orgs/{organization}/secret-syncs":            "secret-sync",
		"PUT /v1/orgs/{organization}/secret-syncs/{id}/token": "secret-sync",
		"GET /v1/sandbox-tools-granted":                       "sandbox-tools",
		"GET /v1/sandbox-tool-statements":                     "sandbox-tools",
		"POST /v1/sandbox-tool-statements/{id}/invoice":       "sandbox-tools",
	} {
		if got, _ := gate.Capability(pattern); got != capability {
			t.Errorf("%s is owned by %q, want %q", pattern, got, capability)
		}
		if !gate.Allowed(pattern, platformflags.Subject{AccountID: account, Plan: "pro"}) {
			t.Errorf("%s is hidden from an account %s names", pattern, capability)
		}
		if gate.Allowed(pattern, platformflags.Subject{AccountID: other, Plan: "pro"}) {
			t.Errorf("%s answers an account without %s", pattern, capability)
		}
	}
}
