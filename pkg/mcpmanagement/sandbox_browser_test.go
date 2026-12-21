// adr: 20261202083459
package mcpmanagement

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// browserFake ends every mcp action with a tool result, the screenshot tool
// with a kept screenshot, and actions on sbx-held as a person holding
// control.
func browserFake() *sandboxAPI {
	f := newSandboxAPI()
	f.shot = []byte("\xff\xd8JPEG")
	zero, held := 0, 75
	f.actionAnswer = func(req api.SandboxActionRequest) api.SandboxActionResult {
		switch {
		case req.Tool == "browser_press_key":
			return api.SandboxActionResult{ExitCode: &held, Output: "a person is controlling this browser in its live view; take a snapshot after they hand back"}
		case req.Tool == "browser_hover":
			return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"tool":"browser_hover","is_error":true,"text":"### Error\nRef e9 not found"}`)}
		case req.Tool == api.SandboxBrowserMCPScreenshotTool:
			return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"tool":"browser_take_screenshot","text":"shot","screenshot_bytes":6}`),
				ScreenshotURL: "/v1/sandboxes/sbx-ready/actions/1/screenshot"}
		}
		return api.SandboxActionResult{ExitCode: &zero, Result: json.RawMessage(`{"tool":"` + req.Tool + `","is_error":false,"text":"- button \"Sign in\" [ref=e12]",` +
			`"truncated":false,"url":"https://example.com/login","challenge":{"kind":"captcha","provider":"recaptcha"}}`)}
	}
	return f
}

func TestBrowserToolsNeedWritesAndTheAccount(t *testing.T) {
	f := browserFake()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, ctx, cs)
	for name := range browserTools {
		if !names[name] {
			t.Fatalf("sandbox toolset misses %s", name)
		}
	}
	for _, opts := range []Options{{Toolsets: []string{ToolsetSandbox}}, {AllowWrites: true, Toolsets: []string{ToolsetAll}, Org: "acme"}} {
		cs, ctx = connectSandboxClient(t, f, opts, nil)
		for name := range listedTools(t, ctx, cs) {
			if _, ok := browserTools[name]; ok {
				t.Fatalf("connection %+v lists %s", opts, name)
			}
		}
	}
	for name := range browserTools {
		if toolsetOf[name] != ToolsetSandbox || !openWorldTools[name] || sandboxToolTimeouts[name] != browserToolTimeout {
			t.Fatalf("%s: toolset %q, open world %v, timeout %s", name, toolsetOf[name], openWorldTools[name], sandboxToolTimeouts[name])
		}
		if _, ok := api.SandboxBrowserMCPTools[browserTools[name]]; !ok {
			t.Fatalf("%s calls %s, which mcp actions do not take", name, browserTools[name])
		}
	}
}

func TestBrowserToolsRecordMCPActions(t *testing.T) {
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_sandbox_browser_click", map[string]any{"sandbox_id": "sbx-ready", "target": "e12",
		"element": "Sign in", "double_click": true})
	if res.IsError {
		t.Fatalf("click failed: %s", out)
	}
	got := f.actions[0]
	var args map[string]any
	_ = json.Unmarshal(got.Arguments, &args)
	if got.Kind != api.SandboxBrowserActionMCP || got.Tool != "browser_click" || got.MaxChars != api.SandboxBrowseDefaultChars ||
		args["target"] != "e12" || args["element"] != "Sign in" || args["doubleClick"] != true || len(args) != 3 {
		t.Fatalf("action = %+v, arguments %v", got, args)
	}
	var text, notice string
	_ = json.Unmarshal(out["text"], &text)
	_ = json.Unmarshal(out["notice"], &notice)
	if text != `- button "Sign in" [ref=e12]` || notice != browserChallengeNotice || string(out["challenge"]) == "" {
		t.Fatalf("answer = %s", out)
	}

	res, out = desktopCall(t, cs, "gregale_sandbox_browser_navigate", map[string]any{"sandbox_id": "sbx-ready", "url": "https://example.com/", "max_chars": 500})
	if res.IsError || f.actions[1].MaxChars != 500 || string(f.actions[1].Arguments) != `{"url":"https://example.com/"}` {
		t.Fatalf("navigate: %s, action %+v", out, f.actions[1])
	}
}

func TestBrowserToolsAnswerTheScreenshotAsAnImage(t *testing.T) {
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_sandbox_browser_screenshot", map[string]any{"sandbox_id": "sbx-ready"})
	img := resultImage(res)
	if res.IsError || img == nil || img.MIMEType != "image/jpeg" || string(img.Data) != string(f.shot) {
		t.Fatalf("screenshot: %s, image %v", out, img)
	}
	if f.actions[0].Tool != api.SandboxBrowserMCPScreenshotTool || string(f.actions[0].Arguments) != "{}" {
		t.Fatalf("action = %+v", f.actions[0])
	}
	if _, ok := out["text"]; ok {
		t.Fatalf("screenshot answer carries text: %s", out)
	}
	// adr: 20261208072512 §1 — full_page asks Playwright MCP for the whole page.
	if res, out := desktopCall(t, cs, "gregale_sandbox_browser_screenshot", map[string]any{"sandbox_id": "sbx-ready", "full_page": true}); res.IsError ||
		string(f.actions[1].Arguments) != `{"fullPage":true}` {
		t.Fatalf("full page: %s, action %+v", out, f.actions[1])
	}
}

func TestBrowserToolsReportRefusals(t *testing.T) {
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	for _, c := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"gregale_sandbox_browser_press_key", map[string]any{"key": "Enter"}, "sandbox_browser_human_control"},
		{"gregale_sandbox_browser_hover", map[string]any{"target": "e9"}, "browser_tool_error"},
		{"gregale_sandbox_browser_wait_for", map[string]any{}, "invalid_argument"},
		{"gregale_sandbox_browser_wait_for", map[string]any{"time": 60}, "invalid_argument"},
		{"gregale_sandbox_browser_snapshot", map[string]any{"max_chars": 200_000}, "invalid_argument"},
	} {
		c.args["sandbox_id"] = "sbx-ready"
		res, out := desktopCall(t, cs, c.tool, c.args)
		if !res.IsError || toolErrorCode(t, out) != c.code {
			t.Errorf("%s %v: error %v code %q, want %s (%s)", c.tool, c.args, res.IsError, toolErrorCode(t, out), c.code, out)
		}
	}
}

func TestCreateSandboxTakesABrowserAndItsProxy(t *testing.T) {
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "browser": true, "network": "web",
		"egress_proxy": "office", "wait_seconds": 0})
	if res.IsError {
		t.Fatalf("create: %s", out)
	}
	if req := f.created[0]; !req.Browser || req.Network == nil || req.Network.Mode != api.SandboxNetworkWeb || req.Network.EgressProxy != "office" {
		t.Fatalf("request = %+v", req)
	}
	res, out = desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "browser": true, "egress_proxy": "office"})
	if !res.IsError || toolErrorCode(t, out) != "invalid_argument" || len(f.created) != 1 {
		t.Fatalf("a proxy without network web: %s", out)
	}
}

// adr: 20261208174206 §8 — an agent asks for secret group values only, and
// credentials imply network web.
func TestCreateSandboxBrokersSecretGroupCredentials(t *testing.T) {
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	cred := map[string]any{"env": "OPENAI_API_KEY", "hosts": []string{"api.openai.com"}, "group": "ai", "key": "OPENAI"}
	res, out := desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "credentials": []any{cred}, "wait_seconds": 0})
	if res.IsError {
		t.Fatalf("create: %s", out)
	}
	req := f.created[0]
	if req.Network == nil || req.Network.Mode != api.SandboxNetworkWeb || len(req.Credentials) != 1 {
		t.Fatalf("request = %+v", req)
	}
	if c := req.Credentials[0]; c.Env != "OPENAI_API_KEY" || c.Value != "" || c.Secret == nil || c.Secret.Group != "ai" || c.Secret.Key != "OPENAI" {
		t.Fatalf("credential = %+v", c)
	}
	res, out = desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "network": "none", "credentials": []any{cred}})
	if !res.IsError || toolErrorCode(t, out) != "invalid_argument" || len(f.created) != 1 {
		t.Fatalf("credentials without a network: %s", out)
	}
	res, out = desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex",
		"credentials": []any{map[string]any{"env": "X", "hosts": []string{"a.example"}, "value": "sk-1"}}})
	if !res.IsError || len(f.created) != 1 {
		t.Fatalf("an inline value went through the model: %s", out)
	}
}

func TestCreateSandboxAsksForDocker(t *testing.T) {
	// adr: 20261207161113 §1
	f := browserFake()
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "docker": true, "wait_seconds": 0})
	if res.IsError {
		t.Fatalf("create: %s", out)
	}
	if req := f.created[0]; !req.Docker || req.Browser {
		t.Fatalf("request = %+v", req)
	}
}
