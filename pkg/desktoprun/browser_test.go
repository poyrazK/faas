// adr: 20261223230500 §2, §3 — a browser run's text view: strict function
// tools on both providers, no computer tool, and pages as text.
package desktoprun_test

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
)

func TestBrowserTextRequest(t *testing.T) {
	in := desktoprun.Input{Model: "m", Goal: "find the price", View: api.SandboxBrowserRunViewText, Confirm: api.SandboxBrowserRunConfirmAsk}
	for name, build := range map[string]func(desktoprun.Input) ([]byte, error){"anthropic": desktoprun.Request, "openai": desktoprun.OpenAIRequest} {
		body, err := build(in)
		if err != nil {
			t.Fatal(err)
		}
		var req struct {
			System       string `json:"system"`
			Instructions string `json:"instructions"`
			Tools        []struct {
				Type, Name  string
				Strict      bool
				InputSchema json.RawMessage `json:"input_schema"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		prompt := req.System + req.Instructions
		if !strings.Contains(prompt, "web browser") || !strings.Contains(prompt, "request_help with confirmation") || strings.Contains(prompt, "find the price") {
			t.Errorf("%s prompt = %s", name, prompt)
		}
		if one := map[string]string{"anthropic": `"disable_parallel_tool_use":true`, "openai": `"parallel_tool_calls":false`}[name]; !strings.Contains(string(body), one) {
			t.Errorf("%s may call several tools a turn: no %s", name, one)
		}
		if len(req.Tools) != 19 {
			t.Fatalf("%s has %d tools", name, len(req.Tools))
		}
		for _, tool := range req.Tools {
			var schema struct {
				Required             []string
				AdditionalProperties *bool
				Properties           map[string]json.RawMessage
			}
			raw := tool.InputSchema
			if len(raw) == 0 {
				raw = tool.Parameters
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			if tool.Name == "" || !tool.Strict || tool.Type != map[string]string{"anthropic": "", "openai": "function"}[name] ||
				len(schema.Required) != len(schema.Properties) || schema.AdditionalProperties == nil || *schema.AdditionalProperties {
				t.Errorf("%s tool %s is not strict: %s", name, tool.Name, raw)
			}
		}
	}
	in.Confirm = api.SandboxBrowserRunConfirmNever
	body, _ := desktoprun.Request(in)
	if strings.Contains(string(body), "request_help with confirmation") || !strings.Contains(string(body), "request_help with payment") {
		t.Errorf("confirm never still asks, or lets card entry go ahead: %s", body)
	}
}

func TestBrowserAction(t *testing.T) {
	for _, tc := range []struct {
		name, input, refusal string
		check                func(c desktoprun.BrowserCall) bool
	}{
		{name: "navigate", input: `{"url":"https://a.example"}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Kind == "navigate" && c.URL == "https://a.example"
		}},
		{name: "type", input: `{"ref":3,"text":"x","submit":true}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Kind == "type" && c.Ref == 3 && c.Text == "x" && c.Submit
		}},
		{name: "check", input: `{"ref":3,"checked":false}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Checked != nil && !*c.Checked
		}},
		{name: "screenshot", input: `{}`, check: func(c desktoprun.BrowserCall) bool { return c.Kind == "snapshot" && c.Screenshot }},
		{name: "wait_for_text", input: `{"text":"Done"}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Kind == "wait" && c.WaitFor == "text" && c.Text == "Done"
		}},
		{name: "wait", input: `{"seconds":900}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Kind == "wait" && c.WaitFor == "ms" && c.WaitMS == 20_000
		}},
		{name: "snapshot", input: `{"max_chars":9999999}`, check: func(c desktoprun.BrowserCall) bool { return c.MaxChars == api.SandboxBrowseMaxChars }},
		{name: "click", input: `{"ref":3,"dialog":"none","dialog_text":""}`, check: func(c desktoprun.BrowserCall) bool { return c.Ref == 3 && c.Dialog == nil }},
		{name: "click", input: `{"ref":3,"dialog":"accept","dialog_text":"yes"}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Dialog != nil && c.Dialog.Accept && c.Dialog.Text == "yes"
		}},
		{name: "click", input: `{"ref":3,"dialog":"dismiss","dialog_text":"yes"}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Dialog != nil && !c.Dialog.Accept && c.Dialog.Text == ""
		}},
		{name: "answer_dialog", input: `{"accept":true,"text":"7"}`, check: func(c desktoprun.BrowserCall) bool {
			return c.Kind == "snapshot" && c.Text == "" && c.Dialog != nil && c.Dialog.Accept && c.Dialog.Text == "7"
		}},
		{name: "drag", input: `{"x":1,"y":2,"to_x":3,"to_y":4}`, refusal: "no tool named"},
		{name: "evaluate", input: `{}`, refusal: "no tool named"},
		{name: "request_help", input: `{"reason":"captcha"}`, refusal: "no tool named"},
		{name: "click", input: `{"ref":"three"}`, refusal: "not what the tool takes"},
	} {
		c, refusal := desktoprun.BrowserAction(tc.name, json.RawMessage(tc.input))
		if tc.refusal != "" {
			if !strings.Contains(refusal, tc.refusal) {
				t.Errorf("%s %s: refusal %q", tc.name, tc.input, refusal)
			}
			continue
		}
		if refusal != "" || !tc.check(c) {
			t.Errorf("%s %s = %+v, %q", tc.name, tc.input, c, refusal)
		}
	}
}

func TestBrowserPage(t *testing.T) {
	got := desktoprun.BrowserPage([]byte(`{"url":"https://a.example/","title":"Shop","status":404,"wait_met":false,"truncated":true,
		"elements":[{"ref":1,"role":"button","name":"Buy"}],"tabs":[{"tab":1}],"text":"Price\u0000 $5","challenge":null}`))
	for _, want := range []string{"URL: https://a.example/", "Title: Shop", "HTTP status: 404", "before its condition", `{"ref":1,"role":"button","name":"Buy"}`,
		"Price $5", "the text is cut"} {
		if !strings.Contains(got, want) {
			t.Errorf("page lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Tabs:") || strings.Contains(got, "CAPTCHA") || strings.ContainsRune(got, 0) {
		t.Errorf("page:\n%s", got)
	}
	if got := desktoprun.BrowserPage([]byte("not a page\n")); got != "not a page" {
		t.Errorf("other output = %q", got)
	}
}

// adr: 20261223230500 §2 — the screenshots view has the computer tools and,
// beside them, what a browser without its bars needs.
func TestBrowserScreenshotsViewRequest(t *testing.T) {
	in := desktoprun.Input{Model: "m", Goal: "g", View: api.SandboxBrowserRunViewScreenshots, Confirm: api.SandboxBrowserRunConfirmAsk}
	for name, build := range map[string]func(desktoprun.Input) ([]byte, error){"anthropic": desktoprun.Request, "openai": desktoprun.OpenAIRequest} {
		body, err := build(in)
		if err != nil {
			t.Fatal(err)
		}
		var req struct {
			Tools []struct{ Type, Name string }
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range req.Tools {
			names = append(names, cmp.Or(tool.Name, tool.Type))
		}
		computer := map[string]string{"anthropic": desktoprun.ToolsetType, "openai": desktoprun.OpenAIComputerTool}[name]
		want := []string{computer, "click_dialog", "navigate", "back", "answer_dialog", "tab_switch", "tab_close", "request_help"}
		if !slices.Equal(names, want) {
			t.Errorf("%s tools = %q", name, names)
		}
		if s := string(body); strings.Contains(s, "parallel_tool") || strings.Contains(s, "Linux desktop") || !strings.Contains(s, "no address bar") ||
			!strings.Contains(s, "request_help with confirmation") {
			t.Errorf("%s request: %s", name, s)
		}
	}
}

// §6: a one-call run's session opens on an empty page, so both providers
// are told where to start.
func TestStartURLIsInTheGoal(t *testing.T) {
	in := desktoprun.Input{Model: "m", Goal: "find the price", Confirm: api.SandboxBrowserRunConfirmAsk}
	const want = "Start with navigate to https://shop.example.com/a"
	for name, build := range map[string]func(desktoprun.Input) ([]byte, error){"anthropic": desktoprun.Request, "openai": desktoprun.OpenAIRequest} {
		for start, told := range map[string]bool{"": false, "https://shop.example.com/a": true} {
			for _, view := range api.SandboxBrowserRunViews {
				in.StartURL, in.View = start, view
				if body, err := build(in); err != nil || strings.Contains(string(body), want) != told {
					t.Errorf("%s, view %s, with start %q told = %v, %v; want %v", name, view, start, !told, err, told)
				}
			}
		}
	}
}

// §3: with typed credentials a run has type_secret, by ref in the text view
// and into the focused field in the screenshots view, and the prompt names
// them; without, it has neither.
func TestBrowserTypesACredential(t *testing.T) {
	typed := []desktoprun.TypedCredential{{Name: "shop", Hosts: []string{"login.example.com"}}, {Name: "shop-code", Hosts: []string{"login.example.com"}, TOTP: true}}
	for _, view := range api.SandboxBrowserRunViews {
		for name, build := range map[string]func(desktoprun.Input) ([]byte, error){"anthropic": desktoprun.Request, "openai": desktoprun.OpenAIRequest} {
			in := desktoprun.Input{Model: "m", Goal: "g", View: view, Confirm: api.SandboxBrowserRunConfirmAsk}
			bare, err := build(in)
			if err != nil || strings.Contains(string(bare), "type_secret") || !strings.Contains(string(bare), "When you meet a sign-in, a verification code") {
				t.Fatalf("%s %s without credentials (%v): %s", name, view, err, bare)
			}
			in.Typed = typed
			body, err := build(in)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`"name":"type_secret"`, `"enum":["shop","shop-code"]`, "- shop: secret for login.example.com",
				"- shop-code: current one-time code for login.example.com", "a sign-in you have no typed credential for"} {
				if !strings.Contains(string(body), want) {
					t.Errorf("%s %s has no %q", name, view, want)
				}
			}
			if focused := strings.Contains(string(body), "Click the field first"); focused != (view == api.SandboxBrowserRunViewScreenshots) {
				t.Errorf("%s %s types into the focused field: %v", name, view, focused)
			}
		}
	}
	if c, refusal := desktoprun.BrowserAction("type_secret", json.RawMessage(`{"ref":4,"name":"shop","submit":true}`)); refusal != "" ||
		c.Kind != api.SandboxBrowserActionTypeSecret || c.Text != "shop" || c.Ref != 4 || c.Selector != "" || !c.Submit {
		t.Errorf("by ref = %+v, %q", c, refusal)
	}
	if c, _ := desktoprun.BrowserAction("type_secret", json.RawMessage(`{"name":"shop","submit":false}`)); c.Ref != 0 || c.Selector != ":focus" {
		t.Errorf("into the focused field = %+v", c)
	}
	if !desktoprun.BrowserRefTool("type_secret") {
		t.Error("type_secret with an old ref would type into another field")
	}
}
