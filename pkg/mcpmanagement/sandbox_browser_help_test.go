package mcpmanagement

// adr: 20261202083459 amendment 1 — an MCP client asks the account holder to
// help in a browser session's live view, with one of the known reasons.

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserHelpTool(t *testing.T) {
	f := newSandboxAPI()
	exit := 0
	f.actionAnswer = func(api.SandboxActionRequest) api.SandboxActionResult {
		return api.SandboxActionResult{ExitCode: &exit, Result: json.RawMessage(`{"url":"https://shop.example/pay","title":"Pay","text":"long page"}`)}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	if !listedTools(t, ctx, cs)[browserHelpTool] {
		t.Fatalf("%s is not listed", browserHelpTool)
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "reason": "payment"}
	res, out := desktopCall(t, cs, browserHelpTool, args)
	if res.IsError || string(out["asked"]) != "true" || string(out["url"]) != `"https://shop.example/pay"` || len(f.actions) != 1 ||
		f.actions[0].Kind != api.SandboxBrowserActionRequestHelp || f.actions[0].Reason != "payment" {
		t.Fatalf("answered %s, sent %+v", out, f.actions)
	}
	res, out = desktopCall(t, cs, browserHelpTool, map[string]any{"sandbox_id": "sbx-ready", "reason": "bored"})
	if !res.IsError || toolErrorCode(t, out) != "invalid_argument" || len(f.actions) != 1 {
		t.Fatalf("an unknown reason: %s, %d actions", out, len(f.actions))
	}
	exit = browserHumanControl
	if res, out = desktopCall(t, cs, browserHelpTool, args); !res.IsError || toolErrorCode(t, out) != "sandbox_browser_human_control" {
		t.Fatalf("while a person holds control: %s", out)
	}
}
