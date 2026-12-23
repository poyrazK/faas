package mcpmanagement

// Browser session request control on the hosted MCP server
// (ADR-20261214102716 §6): gregale_create_sandbox's request_rules and
// block_resource_types set a session's rules from its first page, and
// gregale_sandbox_browser_request_rules reads or replaces them, as
// Playwright MCP's browser_route family.

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const browserRequestRulesTool = "gregale_sandbox_browser_request_rules"

type browserRequestRulesArgs struct {
	SandboxID          string                          `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Rules              []api.SandboxBrowserRequestRule `json:"rules,omitempty" jsonschema:"Replace the rules with these, matched in order: {id, url (glob: ** anything, * anything but /), resource_types, methods, action: block|modify|mock, set_headers, remove_headers, redirect_url (modify), status, headers, body|body_base64|body_path (mock)}"`
	BlockResourceTypes []string                        `json:"block_resource_types,omitempty" jsonschema:"Replace the rules, adding one that blocks these resource types (image, media, font, stylesheet, script, ...)"`
	Clear              bool                            `json:"clear,omitempty" jsonschema:"Remove every rule"`
}

func init() {
	toolsetOf[browserRequestRulesTool] = ToolsetSandbox
	toolCapability[browserRequestRulesTool] = sandboxCapability
	sandboxForegroundTools[browserRequestRulesTool] = true
	sandboxToolTimeouts[browserRequestRulesTool] = browserToolTimeout
}

func registerSandboxBrowserRequestRules(s *mcp.Server, m *management) {
	registerTool(s, m, browserRequestRulesTool, fmt.Sprintf("Read, replace or clear a browser session's request rules, as Playwright MCP's browser_route: block requests (ads, images, fonts), modify them (headers, URL) or mock them (a fixed response, never sent). With no rules, block_resource_types or clear it reads them and each rule's hits. At most %d rules; a mock answers only hosts the session's network allows, and a secret header (Authorization, Cookie, ...) takes only a brokered credential's placeholder.",
		api.SandboxBrowserRequestRulesMax), false,
		func(ctx context.Context, a browserRequestRulesArgs) (any, error) {
			return m.browserRequestRules(ctx, a)
		})
}

func (m *management) browserRequestRules(ctx context.Context, a browserRequestRulesArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	set := api.SandboxBrowserRequestRules{RequestRules: a.Rules, BlockResourceTypes: a.BlockResourceTypes}
	if a.Clear && !set.Empty() {
		return nil, invalid("invalid_argument", "clear takes no rules or block_resource_types")
	}
	if !a.Clear && set.Empty() {
		return m.client.GetSandboxBrowserRequestRules(ctx, a.SandboxID)
	}
	if p := api.ValidateSandboxBrowserRequestRules(set); p != nil {
		return nil, invalid("invalid_argument", p.Detail)
	}
	return m.client.SetSandboxBrowserRequestRules(ctx, a.SandboxID, set)
}
