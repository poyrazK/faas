package mcpmanagement

// A browser agent types a credential it knows only by name on the hosted
// MCP server (ADR-20261202083459 amendment 2), as
// gregale_act_sandbox_desktop's type_secret does on a desktop.

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const browserSecretTool = "gregale_sandbox_browser_type_secret"

// browserSecretArgs names the field by CSS selector only: the snapshot refs
// of the other browser tools are Playwright's, not the actions API's.
type browserSecretArgs struct {
	SandboxID string `json:"sandbox_id" jsonschema:"Browser session (gregale_create_sandbox with browser: true)"`
	Name      string `json:"name" jsonschema:"Name of a credential the session was created with (use: type)"`
	Selector  string `json:"selector" jsonschema:"CSS selector of the text or password field, e.g. input[type=password]"`
	Submit    bool   `json:"submit,omitempty" jsonschema:"Press Enter after typing"`
}

func init() {
	toolsetOf[browserSecretTool] = ToolsetSandbox
	toolCapability[browserSecretTool] = sandboxCapability
	sandboxForegroundTools[browserSecretTool] = true
	sandboxToolTimeouts[browserSecretTool] = browserToolTimeout
}

func registerSandboxBrowserSecret(s *mcp.Server, m *management) {
	desc := "Type one of a browser session's credentials into a text or password field without seeing it. Give the credentials to " +
		"gregale_create_sandbox with use: type, a name, the secret group and key, and the sites as hosts; totp: true types the seed's " +
		"current 6-digit code. It types only into a field of an https page on one of the credential's sites. Use it for every password " +
		"and one-time code a credential covers; never ask for one in text."
	registerTool(s, m, browserSecretTool, desc, false, func(ctx context.Context, a browserSecretArgs) (any, error) {
		return m.browserSecretCall(ctx, a)
	})
}

// browserSecretCall runs type_secret and answers where the value went and
// the page after it, never the value.
func (m *management) browserSecretCall(ctx context.Context, a browserSecretArgs) (any, error) {
	if err := validateSegment(a.SandboxID, "sandbox_id"); err != nil {
		return nil, err
	}
	if problem := api.ValidateSandboxBrowserTypeSecret(a.Name); problem != "" {
		return nil, invalid("invalid_argument", problem)
	}
	if problem := api.ValidateSandboxBrowserSelector("selector", a.Selector); problem != "" {
		return nil, invalid("invalid_argument", problem)
	}
	accepted, err := m.client.CreateSandboxAction(ctx, a.SandboxID, api.SandboxActionRequest{Kind: api.SandboxBrowserActionTypeSecret,
		Name: a.Name, Submit: a.Submit, SandboxBrowserForm: api.SandboxBrowserForm{Selector: a.Selector}})
	if err != nil {
		return nil, err
	}
	res, err := m.waitBrowserAction(ctx, a.SandboxID, accepted.Seq)
	if err != nil {
		return nil, err
	}
	if err := browserActionEndStatus(res); err != nil {
		return nil, err
	}
	var page struct {
		URL         string          `json:"url"`
		Title       string          `json:"title"`
		TypedSecret json.RawMessage `json:"typed_secret"`
	}
	_ = json.Unmarshal(res.Result, &page) // The value was typed even if the page is unreadable.
	return map[string]any{"sandbox_id": a.SandboxID, "seq": res.Seq, "name": a.Name, "typed": true, "url": page.URL, "title": page.Title,
		"typed_secret": page.TypedSecret}, nil
}
