package desktoprun_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
)

func TestRequestShape(t *testing.T) {
	t.Parallel()
	body, err := desktoprun.Request(desktoprun.Input{Model: "claude-sonnet-5-5", Goal: "Open the settings",
		Schema: json.RawMessage(`{"type":"object"}`),
		Typed:  []desktoprun.TypedCredential{{Name: "acme", Hosts: []string{"login.acme.com"}}},
		Steps: []desktoprun.Step{{
			Content: json.RawMessage(`[{"type":"thinking","thinking":"","signature":"sig"},{"type":"tool_use","id":"t1","name":"screenshot","toolset_name":"computer","input":{}},{"type":"tool_use","id":"t2","name":"request_help","input":{"reason":"sign_in"}}]`),
			Results: []desktoprun.Result{{ToolUseID: "t1", Toolset: "computer", Image: "AAAA"}, {ToolUseID: "t2", Text: "handed back"}},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Model    string            `json:"model"`
		System   string            `json:"system"`
		Tools    []json.RawMessage `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	if len(req.Tools) != 3 {
		t.Fatalf("tools = %d, want toolset, request_help and type_secret", len(req.Tools))
	}
	var toolset map[string]json.RawMessage
	_ = json.Unmarshal(req.Tools[0], &toolset)
	if string(toolset["type"]) != `"computer_toolset_20260801"` {
		t.Fatalf("first tool = %s", req.Tools[0])
	}
	for _, forbidden := range []string{"name", "display_width_px", "display_height_px"} {
		if _, ok := toolset[forbidden]; ok {
			t.Errorf("toolset entry has %s", forbidden)
		}
	}
	if !strings.Contains(string(toolset["configs"]), `"cursor_position":{"enabled":false}`) {
		t.Errorf("configs = %s", toolset["configs"])
	}
	if !strings.Contains(req.System, "acme: secret for login.acme.com") {
		t.Errorf("system does not list the typed credential: %q", req.System)
	}
	if strings.Contains(req.System, "Open the settings") {
		t.Error("the goal is in the system prompt")
	}
	if len(req.Messages) != 3 || req.Messages[0].Role != "user" || req.Messages[1].Role != "assistant" || req.Messages[2].Role != "user" {
		t.Fatalf("messages = %+v", req.Messages)
	}
	if !strings.Contains(string(req.Messages[0].Content), "JSON Schema") {
		t.Errorf("goal message = %s", req.Messages[0].Content)
	}
	if !strings.Contains(string(req.Messages[1].Content), `"signature":"sig"`) {
		t.Error("the thinking block did not go back unchanged")
	}
	results := string(req.Messages[2].Content)
	if strings.Count(results, `"toolset_name":"computer"`) != 1 {
		t.Errorf("toolset_name must be on the member's result only: %s", results)
	}
	if !strings.Contains(results, `"media_type":"image/jpeg","data":"AAAA"`) {
		t.Errorf("screenshot missing: %s", results)
	}
	if req.MaxTokens <= 0 {
		t.Error("no max_tokens")
	}
}

func TestRequestNoTypedNoSchema(t *testing.T) {
	t.Parallel()
	body, err := desktoprun.Request(desktoprun.Input{Model: "m", Goal: "g"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(body)
	if strings.Contains(s, `"type_secret"`) {
		t.Error("type_secret offered without typed credentials")
	}
	if !strings.Contains(s, "plain text") {
		t.Error("a run without a schema should ask for text")
	}
	if _, err := desktoprun.Request(desktoprun.Input{Model: "m", Goal: "  "}); err == nil {
		t.Error("an empty goal was accepted")
	}
}

func TestRequestRetry(t *testing.T) {
	t.Parallel()
	body, err := desktoprun.Request(desktoprun.Input{Model: "m", Goal: "g", Schema: json.RawMessage(`{"type":"object"}`),
		Retry: &desktoprun.Retry{Content: json.RawMessage(`[{"type":"text","text":"done"}]`), Problem: "it is not JSON"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "does not match the schema (it is not JSON)") {
		t.Errorf("retry message missing: %s", body)
	}
}

func TestParseResponse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		body      string
		wantErr   bool
		tools     int
		text      string
		stop      string
		category  string
		noteHas   string
		cacheRead int64
		input     int64
	}{
		{name: "batch", body: `{"content":[{"type":"thinking","thinking":"Clicking the menu."},{"type":"tool_use","id":"a","name":"left_click","toolset_name":"computer","input":{"coordinate":[10,20]}},{"type":"tool_use","id":"b","name":"screenshot","toolset_name":"computer","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":6,"output_tokens":5,"cache_read_input_tokens":7,"cache_creation_input_tokens":4}}`,
			tools: 2, stop: "tool_use", noteHas: "Clicking the menu.", cacheRead: 7, input: 10},
		{name: "answer", body: `{"content":[{"type":"text","text":"Exported 42 rows."}],"stop_reason":"end_turn","usage":{}}`,
			text: "Exported 42 rows.", stop: "end_turn", noteHas: "Exported"},
		{name: "refusal", body: `{"content":[],"stop_reason":"refusal","stop_details":{"category":"cyber"},"usage":{}}`,
			stop: "refusal", category: "cyber"},
		{name: "not json", body: `nope`, wantErr: true},
		{name: "no content", body: `{"stop_reason":"end_turn"}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			turn, err := desktoprun.ParseResponse([]byte(tt.body))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr {
				return
			}
			if len(turn.ToolUses) != tt.tools || turn.Text != tt.text || turn.StopReason != tt.stop || turn.RefusalCategory != tt.category {
				t.Fatalf("turn = %+v", turn)
			}
			if tt.tools > 0 && turn.ToolUses[0].Toolset != "computer" {
				t.Errorf("toolset = %q", turn.ToolUses[0].Toolset)
			}
			if !strings.Contains(turn.Note, tt.noteHas) {
				t.Errorf("note = %q", turn.Note)
			}
			if turn.Usage.CacheReadTokens != tt.cacheRead || turn.Usage.InputTokens != tt.input {
				t.Errorf("usage = %+v", turn.Usage)
			}
		})
	}
}

// adr: 20261215080439 amendment 2 — one prompt, §3's, with typed
// credentials appended by name.
func TestSystemPrompt(t *testing.T) {
	plain := desktoprun.System(nil)
	if !strings.Contains(plain, "End each group of actions with a screenshot") || strings.Contains(plain, "%!") {
		t.Errorf("prompt changed or misformatted:\n%s", plain)
	}
	typed := desktoprun.System([]desktoprun.TypedCredential{{Name: "gh", Hosts: []string{"github.com"}}})
	if !strings.HasPrefix(typed, plain) || !strings.Contains(typed, "- gh: secret for github.com") {
		t.Errorf("typed credentials lost:\n%s", typed)
	}
}

// adr: 20261215080439 amendment 8 — a one-call desktop run is told where its
// files outlive the desktop, and where the browser downloads to; any other
// run is not.
func TestRequestSaysWhereFilesAreKept(t *testing.T) {
	for mode, want := range map[string]string{
		"":                                  "",
		api.SandboxDesktopRunFilesDownloads: "The browser already downloads into it",
		api.SandboxDesktopRunFilesFolder:    "The browser downloads to ~/Downloads",
	} {
		in := desktoprun.Input{Model: "m", Goal: "export the leads", FilesMode: mode}
		for name, build := range map[string]func(desktoprun.Input) ([]byte, error){"messages": desktoprun.Request, "responses": desktoprun.OpenAIRequest} {
			body, err := build(in)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(body), "/workspace/outputs"); got != (want != "") || !strings.Contains(string(body), want) {
				t.Errorf("%s, files %q: %s", name, mode, body)
			}
		}
	}
}

// adr: 20261215080439 amendment 9 — the model is told where the files its
// desktop started with are.
func TestRequestNamesTheInputFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		files []string
		want  string
	}{
		"none":    {nil, ""},
		"unnamed": {[]string{}, "The files for this are in /workspace"},
		"named":   {[]string{"orders.csv", "invoices"}, `- /workspace/orders.csv\n- /workspace/invoices`},
	} {
		in := desktoprun.Input{Model: "m", Goal: "enter the orders", InputFiles: tc.files}
		for api, build := range map[string]func(desktoprun.Input) ([]byte, error){"messages": desktoprun.Request, "responses": desktoprun.OpenAIRequest} {
			body, err := build(in)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(body), "The files for this"); got != (tc.want != "") || !strings.Contains(string(body), tc.want) {
				t.Errorf("%s, files %s: %s", api, name, body)
			}
		}
	}
}
