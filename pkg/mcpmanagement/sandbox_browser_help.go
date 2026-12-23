package mcpmanagement

// A browser agent asks a person for help on the hosted MCP server
// (ADR-20261202083459 amendment 1), as gregale_act_sandbox_desktop's
// request_help does on a desktop.

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

const browserHelpTool = "gregale_sandbox_browser_request_help"

type browserHelpArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Reason    string `json:"reason" jsonschema:"payment, sign_in, verification_code, captcha, confirmation or other"`
}

func init() {
	toolsetOf[browserHelpTool] = ToolsetSandbox
	toolCapability[browserHelpTool] = sandboxCapability
	sandboxForegroundTools[browserHelpTool] = true
	sandboxToolTimeouts[browserHelpTool] = browserToolTimeout
}

func registerSandboxBrowserHelp(s *mcp.Server, m *management) {
	desc := "Ask the account holder to help in a browser session's live view, by email and the account's bound channels: with payment " +
		"details (which agents do not type), a sign-in you have no credential for, a code sent to them, a CAPTCHA, or a confirmation only " +
		"they may give. Leave the page where they are needed first. It returns at once and sends at most one message per session every " +
		"15 minutes. While they hold control the browser tools answer sandbox_browser_human_control; take a snapshot later to go on."
	registerTool(s, m, browserHelpTool, desc, false, func(ctx context.Context, a browserHelpArgs) (any, error) {
		return m.browserHelpCall(ctx, a.SandboxID, a.Reason)
	})
}

// browserHelpCall records the request, waits for the page's snapshot and
// answers which page the person was asked about.
func (m *management) browserHelpCall(ctx context.Context, id, reason string) (any, error) {
	if err := validateSegment(id, "sandbox_id"); err != nil {
		return nil, err
	}
	if problem := api.ValidateSandboxBrowserHelp(reason); problem != "" {
		return nil, invalid("invalid_argument", problem)
	}
	accepted, err := m.client.CreateSandboxAction(ctx, id, api.SandboxActionRequest{Kind: api.SandboxBrowserActionRequestHelp, Reason: reason})
	if err != nil {
		return nil, err
	}
	res, err := m.waitBrowserAction(ctx, id, accepted.Seq)
	if err != nil {
		return nil, err
	}
	if err := browserActionEndStatus(res); err != nil {
		return nil, err
	}
	var page struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(res.Result, &page) // The request stands without the page.
	return map[string]any{"sandbox_id": id, "seq": res.Seq, "reason": reason, "asked": true, "url": page.URL, "title": page.Title,
		"notice": agenttools.BrowserHelpNotice}, nil
}
