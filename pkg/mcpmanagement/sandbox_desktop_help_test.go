// adr: 20261124075005 amendment 27
package mcpmanagement

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// request_help and type_secret go through the session's actions API, not
// exec: a reason or a credential's name, never a value. A held desktop
// answers sandbox_desktop_human_control.
func TestDesktopActHelpAndTypeSecret(t *testing.T) {
	f := newSandboxAPI()
	exit := 0
	f.actionAnswer = func(req api.SandboxActionRequest) api.SandboxActionResult {
		if req.Kind == api.SandboxDesktopActionTypeSecret {
			return api.SandboxActionResult{ExitCode: &exit, Output: `{"typed":true,"name":"crm","site":"crm.example.com","field":"password text"}`}
		}
		return api.SandboxActionResult{ExitCode: &exit, Output: `{"asked":true,"origin":"https://crm.example.com","controlled":false}`}
	}
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-ready", "action": "request_help", "reason": "captcha"})
	if res.IsError || string(out["asked"]) != "true" || out["notice"] == nil {
		t.Fatalf("request_help: %s", out)
	}
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-ready", "action": "type_secret", "name": "crm"})
	if res.IsError || string(out["typed"]) != "true" || string(out["site"]) != `"crm.example.com"` {
		t.Fatalf("type_secret: %s", out)
	}
	if len(f.actions) != 2 || f.actions[0].Kind != api.SandboxDesktopActionRequestHelp || f.actions[0].Reason != "captcha" ||
		f.actions[1].Kind != api.SandboxDesktopActionTypeSecret || f.actions[1].Name != "crm" || f.actions[1].Text != nil {
		t.Fatalf("actions = %+v", f.actions)
	}
	for _, args := range []map[string]any{
		{"action": "request_help"},
		{"action": "type_secret"},
		{"action": "type_secret", "name": "crm", "text": "hunter2"},
		{"action": "request_help", "reason": "other", "name": "crm"},
		{"action": "click", "x": 1, "y": 1, "reason": "other"},
	} {
		args["sandbox_id"] = "sbx-ready"
		res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", args)
		if !res.IsError || toolErrorCode(t, out) != "invalid_argument" {
			t.Errorf("%v: error %v (%s), want invalid_argument", args, res.IsError, out)
		}
	}
	held := desktopHeld
	f.actionAnswer = func(api.SandboxActionRequest) api.SandboxActionResult {
		return api.SandboxActionResult{ExitCode: &held}
	}
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-ready", "action": "type_secret", "name": "crm"})
	if !res.IsError || toolErrorCode(t, out) != "sandbox_desktop_human_control" {
		t.Fatalf("held: %v %s", res.IsError, out)
	}
}
