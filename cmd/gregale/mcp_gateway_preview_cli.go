package main

// adr: 20261122194324 — gateway-enforced MCP access (api-key, oauth-proxy),
// tool limits, replay, tool insights and MCP keys are released per account by
// the mcp_gateway_auth platform flag; apid refuses their policies until it
// does. The CLI shows `mcp auth`, `mcp replay`, `mcp insights`, `mcp keys`
// and `mcp deploy --replay` to the accounts apid's capability view releases
// them to (mcp-gateway-auth not hidden), as for API monetization, and keeps
// them out of help, completions, man pages, the generated reference and
// dispatch otherwise. FAAS_MCP_GATEWAY_PREVIEW_ENABLED in the shell shows
// them everywhere.

import (
	"os"
	"strings"
)

// mcpGatewayAuthCapability is the capability apid hides from an account the
// mcp_gateway_auth flag does not release.
const mcpGatewayAuthCapability = "mcp-gateway-auth"

// mcpGatewayPreviewCLI is the static gate: the operator variable in the
// shell. The public reference and offline error paths follow it alone.
func mcpGatewayPreviewCLI() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FAAS_MCP_GATEWAY_PREVIEW_ENABLED"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// mcpGatewayInView reports whether a capability view shows the MCP gateway
// commands: the static gate, or an account view apid confirmed that does not
// hide them. Logged out, unconfirmed, or with
// FAAS_CAPABILITY_FLAGS_RELEASE_ALL, they stay hidden.
func mcpGatewayInView(view capabilityView) bool {
	return mcpGatewayPreviewCLI() || !view.tier && !view.all && !view.hides(mcpGatewayAuthCapability)
}

// mcpGatewayForAccount decides running an MCP gateway command or flag for
// the logged-in account. An unconfirmed view (the capability read failed)
// runs it and lets apid answer, rather than calling a released seller's
// command unknown.
func mcpGatewayForAccount() bool {
	if mcpGatewayPreviewCLI() {
		return true
	}
	view := discoveryCapabilityView()
	return view.unconfirmed || mcpGatewayInView(view)
}

// mcpGatewayPreviewSubcommands are the mcp subcommands the release adds.
var mcpGatewayPreviewSubcommands = map[string]bool{"auth": true, "replay": true, "insights": true, "keys": true, "credentials": true}

// withoutMCPGatewayPreview is command as the CLI shows it while the
// commands are hidden. It never modifies the shared manifest.
func withoutMCPGatewayPreview(command cliCommand) cliCommand {
	if command.Name != "mcp" || command.Subcommands == nil {
		return command
	}
	subs := make([]cliSub, 0, len(command.Subcommands))
	for _, sub := range command.Subcommands {
		if mcpGatewayPreviewSubcommands[sub.Name] {
			continue
		}
		if sub.Name == "deploy" {
			sub.Flags = withoutFlag(sub.Flags, "replay")
		}
		subs = append(subs, sub)
	}
	command.Subcommands = subs
	return command
}

// withoutFlag is flags without name, in a new slice.
func withoutFlag(flags []cliFlag, name string) []cliFlag {
	out := make([]cliFlag, 0, len(flags))
	for _, f := range flags {
		if f.Name != name {
			out = append(out, f)
		}
	}
	return out
}
