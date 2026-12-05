package main_test

import (
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// The MCP gateway commands (`mcp auth`, `keys`, `insights`, `replay`) follow
// the account's capability view: an account the mcp_gateway_auth flag
// releases them to sees and runs them without
// FAAS_MCP_GATEWAY_PREVIEW_ENABLED in its shell (ADR-20261122194324).
func TestMCPGatewayCommandsFollowAccountView(t *testing.T) {
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_MCP_GATEWAY_PREVIEW_ENABLED", "")
	if main.MCPGatewayInView(true) {
		t.Fatal("tier defaults (logged out, unconfirmed) must hide the MCP gateway commands")
	}
	if !main.MCPGatewayInView(false) {
		t.Fatal("an account view that hides nothing must show the MCP gateway commands")
	}
	if main.MCPGatewayInView(false, "mcp-gateway-auth") {
		t.Fatal("an account apid hides mcp-gateway-auth from must not see the MCP gateway commands")
	}

	gateway := []string{"auth", "replay", "keys"}
	in := main.VerbsDiscoveredBy("mcp")
	for _, verb := range gateway {
		if !slices.Contains(in, verb) {
			t.Errorf("discovery for a released account leaves out mcp %s: %v", verb, in)
		}
	}
	out := main.VerbsDiscoveredBy("mcp", "mcp-gateway-auth")
	for _, verb := range append(gateway, "insights") {
		if slices.Contains(out, verb) {
			t.Errorf("discovery for an unreleased account lists mcp %s: %v", verb, out)
		}
	}

	// `mcp keys` calls the consumers routes, and `mcp insights` the tool
	// insights route: each also follows its own capability.
	if slices.Contains(main.VerbsDiscoveredBy("mcp", "api-consumers"), "keys") {
		t.Error("discovery lists mcp keys while api-consumers is hidden")
	}
	if slices.Contains(main.VerbsDiscoveredBy("mcp", "mcp-tool-insights"), "insights") {
		t.Error("discovery lists mcp insights while mcp-tool-insights is hidden")
	}

	t.Setenv("FAAS_MCP_GATEWAY_PREVIEW_ENABLED", "1")
	if !main.MCPGatewayInView(true) || !slices.Contains(main.VerbsDiscoveredBy("mcp", "mcp-gateway-auth"), "auth") {
		t.Error("FAAS_MCP_GATEWAY_PREVIEW_ENABLED must show the MCP gateway commands everywhere")
	}
}

func TestMCPGatewayCommandsRunForReleasedAccount(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_MCP_GATEWAY_PREVIEW_ENABLED", "")
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))

	api.setHidden("mcp-gateway-auth")
	code, stderr := runMCPVerb(t, "keys", "list", "--app", "my-server")
	if code == 0 || !strings.Contains(stderr, `unknown mcp subcommand "keys"`) {
		t.Fatalf("unreleased mcp keys = %d %q, want unknown subcommand", code, stderr)
	}

	main.ResetCapabilityView()
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden()
	if _, stderr := runMCPVerb(t, "keys", "list", "--app", "my-server"); strings.Contains(stderr, "unknown mcp subcommand") {
		t.Fatalf("released mcp keys must run: %q", stderr)
	}
}

// runMCPVerb runs `mcp <args>` with os.Stderr captured: the dispatch refusal
// writes there directly.
func runMCPVerb(t *testing.T, args ...string) (int, string) {
	t.Helper()
	stderr, restore := main.CaptureStderr(t)
	code, _, pkgErr := runCLI(t, append([]string{"mcp"}, args...)...)
	restore()
	return code, stderr.String() + pkgErr
}
