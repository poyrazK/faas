package desktoprun

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"strings"
	"testing"
)

func TestOpenAIToolUses(t *testing.T) {
	content := json.RawMessage(`[
		{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"Open the menu."}],"encrypted_content":"e1"},
		{"type":"computer_call","id":"cu_1","call_id":"c1","pending_safety_checks":[],"actions":[
			{"type":"click","button":"left","x":10,"y":20},
			{"type":"double_click","x":1,"y":2},
			{"type":"click","button":"right","x":3,"y":4},
			{"type":"click","button":"wheel","x":3,"y":4},
			{"type":"type","text":"hello"},
			{"type":"keypress","keys":["CTRL","SHIFT","T"]},
			{"type":"keypress","keys":["ENTER"]},
			{"type":"keypress","keys":["ARROWLEFT"]},
			{"type":"scroll","x":5,"y":6,"scroll_x":-250,"scroll_y":40},
			{"type":"move","x":7,"y":8},
			{"type":"drag","path":[[1,1],[9,9]]},
			{"type":"drag","path":[{"x":1,"y":1},{"x":5,"y":5},{"x":9,"y":9}]},
			{"type":"wait"},
			{"type":"click","button":"left","x":1,"y":1,"keys":["SHIFT"]},
			{"type":"click","button":"back","x":1,"y":1}
		]},
		{"type":"function_call","id":"fc_1","call_id":"f1","name":"request_help","arguments":"{\"reason\":\"captcha\"}"}
	]`)
	if !IsOpenAIContent(content) {
		t.Fatal("not read as OpenAI content")
	}
	uses, err := ToolUses(content)
	if err != nil {
		t.Fatal(err)
	}
	type want struct{ id, name, input string }
	wants := []want{
		{"c1#0", "left_click", `{"coordinate":[10,20],"text":""}`},
		{"c1#1", "double_click", `{"coordinate":[1,2],"text":""}`},
		{"c1#2", "right_click", `{"coordinate":[3,4],"text":""}`},
		{"c1#3", "middle_click", `{"coordinate":[3,4],"text":""}`},
		{"c1#4", "type", `{"text":"hello"}`},
		{"c1#5", "key", `{"text":"ctrl+shift+t"}`},
		{"c1#6", "key", `{"text":"Return"}`},
		{"c1#7", "key", `{"text":"left"}`},
		{"c1#8", "scroll", `{"coordinate":[5,6],"scroll_amount":1,"scroll_direction":"down","text":""}`},
		{"c1#8x", "scroll", `{"coordinate":[5,6],"scroll_amount":3,"scroll_direction":"left","text":""}`},
		{"c1#9", "mouse_move", `{"coordinate":[7,8]}`},
		{"c1#10", "left_click_drag", `{"coordinate":[9,9],"start_coordinate":[1,1],"text":""}`},
		{"c1#11m0", "mouse_move", `{"coordinate":[1,1]}`},
		{"c1#11d", "left_mouse_down", `null`},
		{"c1#11m1", "mouse_move", `{"coordinate":[5,5]}`},
		{"c1#11m2", "mouse_move", `{"coordinate":[9,9]}`},
		{"c1#11u", "left_mouse_up", `null`},
		{"c1#12", "wait", `{"duration":2}`},
		{"c1#13", "left_click", `{"coordinate":[1,1],"text":"shift"}`},
		{"c1#14", "back_button_click", `null`},
		{"c1#shot", "screenshot", `{}`},
		{"f1", "request_help", `{"reason":"captcha"}`},
	}
	if len(uses) != len(wants) {
		t.Fatalf("uses = %d, want %d: %+v", len(uses), len(wants), uses)
	}
	for i, w := range wants {
		u := uses[i]
		if u.ID != w.id || u.Name != w.name || string(u.Input) != w.input {
			t.Errorf("use %d = %s %s %s, want %s %s %s", i, u.ID, u.Name, u.Input, w.id, w.name, w.input)
		}
		toolset := ToolsetName
		if w.name == ToolRequestHelp {
			toolset = ""
		}
		if u.Toolset != toolset {
			t.Errorf("use %d toolset = %q", i, u.Toolset)
		}
		if u.Always != (w.id == "c1#shot") {
			t.Errorf("use %d always = %v", i, u.Always)
		}
	}
}

func TestOpenAIScreenshotLastAnswersTheCall(t *testing.T) {
	uses, err := ToolUses(json.RawMessage(`[{"type":"computer_call","call_id":"c0","actions":[{"type":"type","text":"x"},{"type":"screenshot"}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 2 || uses[1].ID != "c0#shot" || uses[1].Name != "screenshot" || !uses[1].Always || uses[0].Always {
		t.Fatalf("uses = %+v", uses)
	}
}

func TestOpenAISafetyCheck(t *testing.T) {
	content := json.RawMessage(`[{"type":"computer_call","call_id":"c1","actions":[{"type":"click","button":"left","x":1,"y":1}],
		"pending_safety_checks":[{"id":"sc_1","code":"malicious_instructions","message":"check"}]}]`)
	uses, err := ToolUses(content)
	if err != nil {
		t.Fatal(err)
	}
	if len(uses) != 2 || uses[0].Name != ToolRequestHelp || string(uses[0].Input) != `{"reason":"confirmation"}` ||
		uses[1].ID != "c1#shot" || !uses[1].Always {
		t.Fatalf("uses = %+v", uses)
	}
	outs, err := openAIOutputs(content, []Result{{ToolUseID: "c1#help", Text: "OK"}, {ToolUseID: "c1#shot", Toolset: ToolsetName, Image: "SHOT"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(outs)
	s := string(raw)
	if !strings.Contains(s, `"acknowledged_safety_checks":[{"id":"sc_1"`) || !strings.Contains(s, "base64,SHOT") ||
		!strings.Contains(s, "were not run") {
		t.Fatalf("outputs = %s", s)
	}
}

func TestOpenAIRequest(t *testing.T) {
	content := json.RawMessage(`[{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"e1"},
		{"type":"computer_call","call_id":"c1","actions":[{"type":"click","button":"left","x":1,"y":1},{"type":"type","text":"x"}]},
		{"type":"function_call","call_id":"f1","name":"request_help","arguments":"{\"reason\":\"captcha\"}"}]`)
	body, err := OpenAIRequest(Input{Model: "gpt-6.2-sol", Goal: "Find it", Typed: []TypedCredential{{Name: "gh", Hosts: []string{"github.com"}}},
		Steps: []Step{{Content: content, Results: []Result{
			{ToolUseID: "c1#0", Toolset: ToolsetName, IsError: true, Text: "point off the screenshot"},
			{ToolUseID: "c1#1", Toolset: ToolsetName, Text: NotExecuted},
			{ToolUseID: "c1#shot", Toolset: ToolsetName, Image: "SHOT"},
			{ToolUseID: "f1", Text: "A person handed the desktop back.", Image: "HELP"},
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	var req struct {
		Model   string            `json:"model"`
		Store   bool              `json:"store"`
		Include []string          `json:"include"`
		Input   []json.RawMessage `json:"input"`
		Tools   []map[string]any  `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "gpt-6.2-sol" || req.Store || len(req.Include) != 1 || len(req.Tools) != 3 || req.Tools[0]["type"] != "computer" ||
		req.Tools[2]["name"] != ToolTypeSecret {
		t.Fatalf("request = %s", body)
	}
	// goal, 3 output items, computer_call_output, function_call_output, notes
	if len(req.Input) != 7 {
		t.Fatalf("input items = %d: %s", len(req.Input), body)
	}
	if !strings.Contains(string(req.Input[1]), `"encrypted_content":"e1"`) {
		t.Fatalf("reasoning item not kept: %s", req.Input[1])
	}
	s := string(body)
	for _, want := range []string{`"type":"computer_call_output","call_id":"c1"`, `base64,SHOT`, `"detail":"original"`,
		`"type":"function_call_output","call_id":"f1","output":"A person handed the desktop back."`,
		"An action failed: point off the screenshot", "1 later action(s) in that call were not run.", `base64,HELP`} {
		if !containsJSON(s, want) {
			t.Errorf("request lacks %s: %s", want, s)
		}
	}
}

// containsJSON matches want against body whatever order its map keys were
// written in, for the simple "a":"b","c":"d" fragments the tests use.
func containsJSON(body, want string) bool {
	for _, part := range strings.Split(want, `,"`) {
		if !strings.Contains(body, strings.TrimPrefix(part, `"`)) {
			return false
		}
	}
	return true
}

func TestParseOpenAIResponse(t *testing.T) {
	turn, err := ParseOpenAIResponse([]byte(`{"object":"response","status":"completed","output":[
		{"type":"reasoning","summary":[{"type":"summary_text","text":"Done."}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"befbd30ca9"}]}],
		"usage":{"input_tokens":1000,"output_tokens":5,"input_tokens_details":{"cached_tokens":600}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if turn.Text != "befbd30ca9" || len(turn.ToolUses) != 0 || turn.Usage.InputTokens != 400 || turn.Usage.CacheReadTokens != 600 ||
		!strings.Contains(turn.Note, "Done.") {
		t.Fatalf("turn = %+v", turn)
	}
	turn, err = ParseOpenAIResponse([]byte(`{"object":"response","status":"completed","output":[
		{"type":"message","content":[{"type":"refusal","refusal":"I can't help with that."}]}],"usage":{}}`))
	if err != nil || turn.StopReason != "refusal" {
		t.Fatalf("refusal turn = %+v, %v", turn, err)
	}
	turn, err = ParseOpenAIResponse([]byte(`{"object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},
		"output":[{"type":"reasoning","summary":[]}],"usage":{}}`))
	if err != nil || turn.StopReason != "max_tokens" {
		t.Fatalf("cut-off turn = %+v, %v", turn, err)
	}
	if _, err := ParseOpenAIResponse([]byte(`{"id":"msg_1","type":"message"}`)); err == nil {
		t.Fatal("a Messages response read as a Responses one")
	}
}

func TestBlankJPEGDecodes(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(blankJPEG)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestMessagesContentStaysAnthropic(t *testing.T) {
	content := json.RawMessage(`[{"type":"thinking","thinking":"","signature":"s"},{"type":"tool_use","id":"t1","name":"screenshot","toolset_name":"computer","input":{}}]`)
	if IsOpenAIContent(content) {
		t.Fatal("Messages content read as OpenAI's")
	}
	uses, err := ToolUses(content)
	if err != nil || len(uses) != 1 || uses[0].Always {
		t.Fatalf("uses = %+v, %v", uses, err)
	}
}
