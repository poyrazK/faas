package mcpmanagement

// adr: 20261202083459 amendment 2 — an MCP client has a browser type a
// credential by name; the tool takes no value and answers none.

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserTypeSecretTool(t *testing.T) {
	f := newSandboxAPI()
	exit := 0
	f.actionAnswer = func(api.SandboxActionRequest) api.SandboxActionResult {
		return api.SandboxActionResult{ExitCode: &exit,
			Result: json.RawMessage(`{"url":"https://crm.example/login","title":"Sign in","typed_secret":{"name":"crm","site":"crm.example"}}`)}
	}
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	if !listedTools(t, ctx, cs)[browserSecretTool] {
		t.Fatalf("%s is not listed", browserSecretTool)
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "name": "crm", "selector": "input[type=password]", "submit": true}
	res, out := desktopCall(t, cs, browserSecretTool, args)
	if res.IsError || string(out["typed"]) != "true" || len(f.actions) != 1 {
		t.Fatalf("answered %s, sent %+v", out, f.actions)
	}
	if got := f.actions[0]; got.Kind != api.SandboxBrowserActionTypeSecret || got.Name != "crm" || got.Selector != "input[type=password]" ||
		!got.Submit || got.Text != nil {
		t.Fatalf("sent %+v", got)
	}
	for _, bad := range []map[string]any{
		{"sandbox_id": "sbx-ready", "name": "CRM Password", "selector": "#p"},
		{"sandbox_id": "sbx-ready", "name": "crm", "selector": ""},
	} {
		if res, out := desktopCall(t, cs, browserSecretTool, bad); !res.IsError || toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%v: %s", bad, out)
		}
	}
	if len(f.actions) != 1 {
		t.Fatalf("a refused call acted: %+v", f.actions)
	}
	exit = 1
	if res, out := desktopCall(t, cs, browserSecretTool, args); !res.IsError {
		t.Fatalf("a refused field reads as typed: %s", out)
	}
}
