package desktoprun

// OpenAI computer use (ADR-20261215080439 amendment 3): the Responses API
// request with the computer tool, and the reading of its output items into
// the toolset members agentd already serves. A turn's content is the
// response's output items, kept unchanged (reasoning items carry their
// encrypted content, as the request is stateless: store false). Each
// computer_call becomes its actions as members, then a screenshot that
// runs even after a failed action, since computer_call_output must carry
// the screen.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Provider reports whether a run can use an integration of this AI
// provider: Anthropic (§3) or OpenAI (amendment 3).
func Provider(p string) bool {
	return p == api.OutboundAIProviderAnthropic || p == api.OutboundAIProviderOpenAI
}

// OpenAIComputerTool is the Responses API's computer tool.
const OpenAIComputerTool = "computer"

// Suffixes of the tool-use IDs a computer_call's members get: the call's
// call_id, then "#<n>" for its nth action, "#shot" for the screenshot that
// answers it, "#help" for a pending safety check's request_help.
const (
	openAIShotSuffix = "#shot"
	openAIHelpSuffix = "#help"
)

// openAIKeys maps the Responses API's key names to the desktop's (the
// guest's key aliases take the rest).
var openAIKeys = map[string]string{
	"arrowleft": "left", "arrowright": "right", "arrowup": "up", "arrowdown": "down",
	"ctrl": "ctrl", "control": "ctrl", "shift": "shift", "alt": "alt", "option": "alt",
	"cmd": "super", "meta": "super", "super": "super", "win": "super",
	"enter": "Return", "return": "Return", "esc": "Escape", "escape": "Escape", "space": "space",
	"backspace": "BackSpace", "delete": "Delete", "tab": "Tab", "home": "Home", "end": "End",
	"pageup": "Prior", "pagedown": "Next", "insert": "Insert", "capslock": "Caps_Lock",
}

// openAIItemTypes are the output item types that mark a turn as OpenAI's.
var openAIItemTypes = map[string]bool{"computer_call": true, "function_call": true, "reasoning": true, "message": true}

// IsOpenAIContent reports whether a stored turn's content is Responses API
// output items rather than Messages content blocks.
func IsOpenAIContent(content json.RawMessage) bool {
	var items []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &items) != nil {
		return false
	}
	for _, it := range items {
		if openAIItemTypes[it.Type] {
			return true
		}
	}
	return false
}

type openAIItem struct {
	Type                string            `json:"type"`
	CallID              string            `json:"call_id"`
	Name                string            `json:"name"`
	Arguments           string            `json:"arguments"`
	Actions             []json.RawMessage `json:"actions"`
	Action              json.RawMessage   `json:"action"`
	PendingSafetyChecks []json.RawMessage `json:"pending_safety_checks"`
	Content             []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
	Summary []struct {
		Text string `json:"text"`
	} `json:"summary"`
}

type openAIAction struct {
	Type    string          `json:"type"`
	Button  string          `json:"button"`
	X       *int            `json:"x"`
	Y       *int            `json:"y"`
	ScrollX int             `json:"scroll_x"`
	ScrollY int             `json:"scroll_y"`
	Text    string          `json:"text"`
	Keys    []string        `json:"keys"`
	Path    json.RawMessage `json:"path"`
}

// memberUse is a toolset member call with its input.
func memberUse(id, name string, in map[string]any) ToolUse {
	raw, _ := json.Marshal(in)
	return ToolUse{ID: id, Name: name, Toolset: ToolsetName, Input: raw}
}

// openAIMembers maps one computer action to members. A refusal is a member
// agentd refuses with its reason (an unknown name), so the call's later
// actions are not run.
func openAIMembers(id string, raw json.RawMessage) []ToolUse {
	var a openAIAction
	if json.Unmarshal(raw, &a) != nil {
		return []ToolUse{memberUse(id, "unreadable_action", nil)}
	}
	at := func() []int {
		if a.X == nil || a.Y == nil {
			return nil
		}
		return []int{*a.X, *a.Y}
	}
	// Held modifier keys on a mouse action go to agentd as text, which it
	// refuses as unsupported, as it does Anthropic's.
	mods := strings.Join(openAIKeyNames(a.Keys), "+")
	switch a.Type {
	case "click":
		name := map[string]string{"": "left_click", "left": "left_click", "right": "right_click", "wheel": "middle_click", "middle": "middle_click"}[a.Button]
		if name == "" {
			return []ToolUse{memberUse(id, a.Button+"_button_click", nil)}
		}
		return []ToolUse{memberUse(id, name, map[string]any{"coordinate": at(), "text": mods})}
	case "double_click":
		return []ToolUse{memberUse(id, "double_click", map[string]any{"coordinate": at(), "text": mods})}
	case "move":
		return []ToolUse{memberUse(id, "mouse_move", map[string]any{"coordinate": at()})}
	case "type":
		return []ToolUse{memberUse(id, "type", map[string]any{"text": a.Text})}
	case "keypress":
		if len(a.Keys) == 0 {
			return []ToolUse{memberUse(id, "key", map[string]any{"text": ""})}
		}
		return []ToolUse{memberUse(id, "key", map[string]any{"text": strings.Join(openAIKeyNames(a.Keys), "+")})}
	case "wait":
		return []ToolUse{memberUse(id, "wait", map[string]any{"duration": 2})}
	case "screenshot":
		return []ToolUse{memberUse(id, "screenshot", nil)}
	case "scroll":
		return openAIScroll(id, at(), a.ScrollX, a.ScrollY, mods)
	case "drag":
		return openAIDrag(id, a.Path, mods)
	}
	return []ToolUse{memberUse(id, a.Type, nil)}
}

// openAIKeyNames maps key names to the desktop's.
func openAIKeyNames(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		l := strings.ToLower(k)
		if m, ok := openAIKeys[l]; ok {
			out = append(out, m)
			continue
		}
		out = append(out, l)
	}
	return out
}

// openAIScroll is a scroll's members: one per axis, its pixels as wheel
// clicks (100 a click, at least one).
func openAIScroll(id string, at []int, dx, dy int, mods string) []ToolUse {
	clicks := func(d int) int { return max((abs(d)+50)/100, 1) }
	var uses []ToolUse
	if dy != 0 {
		dir := "down"
		if dy < 0 {
			dir = "up"
		}
		uses = append(uses, memberUse(id, "scroll", map[string]any{"coordinate": at, "scroll_direction": dir, "scroll_amount": clicks(dy), "text": mods}))
	}
	if dx != 0 {
		dir := "right"
		if dx < 0 {
			dir = "left"
		}
		uses = append(uses, memberUse(id+"x", "scroll", map[string]any{"coordinate": at, "scroll_direction": dir, "scroll_amount": clicks(dx), "text": mods}))
	}
	if len(uses) == 0 {
		uses = append(uses, memberUse(id, "scroll", map[string]any{"coordinate": at, "scroll_direction": "down", "scroll_amount": 1, "text": mods}))
	}
	return uses
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// openAIDrag is a drag's members: a two-point path is left_click_drag; a
// longer one presses, moves through each point and releases.
func openAIDrag(id string, raw json.RawMessage, mods string) []ToolUse {
	var pts [][]int
	var asArrays [][]int
	var asObjects []struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	switch {
	case json.Unmarshal(raw, &asArrays) == nil:
		pts = asArrays
	case json.Unmarshal(raw, &asObjects) == nil:
		for _, p := range asObjects {
			pts = append(pts, []int{p.X, p.Y})
		}
	}
	if len(pts) < 2 {
		return []ToolUse{memberUse(id, "left_click_drag", map[string]any{"text": mods})}
	}
	if len(pts) == 2 || mods != "" {
		return []ToolUse{memberUse(id, "left_click_drag", map[string]any{"start_coordinate": pts[0], "coordinate": pts[1], "text": mods})}
	}
	uses := []ToolUse{memberUse(id+"m0", "mouse_move", map[string]any{"coordinate": pts[0]}), memberUse(id+"d", "left_mouse_down", nil)}
	for i, p := range pts[1:] {
		uses = append(uses, memberUse(fmt.Sprintf("%sm%d", id, i+1), "mouse_move", map[string]any{"coordinate": p}))
	}
	return append(uses, memberUse(id+"u", "left_mouse_up", nil))
}

// openAIToolUses reads a turn's output items as tool calls, in order.
func openAIToolUses(content json.RawMessage) ([]ToolUse, error) {
	var items []openAIItem
	if err := json.Unmarshal(content, &items); err != nil {
		return nil, errors.New("desktoprun: a turn's content is not a list of output items")
	}
	var uses []ToolUse
	for _, it := range items {
		switch it.Type {
		case "function_call":
			uses = append(uses, ToolUse{ID: it.CallID, Name: it.Name, Input: json.RawMessage(orEmptyObject(it.Arguments))})
		case "computer_call":
			if len(it.PendingSafetyChecks) > 0 {
				// A person reviews the screen; the call's actions are not
				// run, and the model looks again (amendment 3).
				help, _ := json.Marshal(map[string]string{"reason": "confirmation"})
				uses = append(uses, ToolUse{ID: it.CallID + openAIHelpSuffix, Name: ToolRequestHelp, Input: help},
					ToolUse{ID: it.CallID + openAIShotSuffix, Name: "screenshot", Toolset: ToolsetName, Input: json.RawMessage("{}"), Always: true})
				continue
			}
			actions := it.Actions
			if len(actions) == 0 && len(it.Action) > 0 {
				actions = []json.RawMessage{it.Action}
			}
			start := len(uses)
			for i, a := range actions {
				uses = append(uses, openAIMembers(fmt.Sprintf("%s#%d", it.CallID, i), a)...)
			}
			if n := len(uses); n > start && uses[n-1].Name == "screenshot" {
				// The call's own last screenshot answers it.
				uses[n-1].ID, uses[n-1].Always = it.CallID+openAIShotSuffix, true
				continue
			}
			uses = append(uses, ToolUse{ID: it.CallID + openAIShotSuffix, Name: "screenshot", Toolset: ToolsetName, Input: json.RawMessage("{}"), Always: true})
		}
	}
	return uses, nil
}

func orEmptyObject(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}

// openAITools is the request's tools: the computer tool, unless the run
// reads pages as text, and the run's own tools as function tools.
func openAITools(in Input) []any {
	tools := []any{}
	if in.View != api.SandboxBrowserRunViewText {
		tools = append(tools, map[string]any{"type": OpenAIComputerTool})
	}
	for _, t := range in.tools() {
		m, ok := t.(map[string]any)
		if !ok || m["name"] == nil {
			continue
		}
		tools = append(tools, map[string]any{"type": "function", "name": m["name"], "description": m["description"],
			"parameters": m["input_schema"], "strict": true})
	}
	return tools
}

func userText(text string) map[string]any {
	return map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}}
}

// openAIOutputs is a step's results as Responses input items: one
// computer_call_output per computer_call with the screen that answers it,
// one function_call_output per function call, and a user message with what
// did not run or failed and the screens function calls brought back.
func openAIOutputs(content json.RawMessage, results []Result) ([]any, error) {
	var items []openAIItem
	if err := json.Unmarshal(content, &items); err != nil {
		return nil, errors.New("desktoprun: a turn's content is not a list of output items")
	}
	byID := make(map[string]Result, len(results))
	for _, r := range results {
		byID[r.ToolUseID] = r
	}
	var out []any
	var notes []string
	var images []string
	for _, it := range items {
		switch it.Type {
		case "function_call":
			r, ok := byID[it.CallID]
			text := r.Text
			if !ok || text == "" {
				text = "OK"
			}
			if r.IsError {
				text = "Error: " + text
			}
			out = append(out, map[string]any{"type": "function_call_output", "call_id": it.CallID, "output": text})
			if r.Image != "" {
				images = append(images, r.Image)
			}
		case "computer_call":
			shot := byID[it.CallID+openAIShotSuffix]
			item := map[string]any{"type": "computer_call_output", "call_id": it.CallID}
			if shot.Image != "" {
				if shot.Text != "" {
					// What a browser's viewport does not show.
					notes = append(notes, shot.Text)
				}
				item["output"] = map[string]any{"type": "computer_screenshot", "image_url": "data:image/jpeg;base64," + shot.Image, "detail": "original"}
			} else {
				item["output"] = map[string]any{"type": "computer_screenshot", "image_url": "data:image/jpeg;base64," + blankJPEG, "detail": "original"}
				notes = append(notes, "The screen could not be captured after your actions"+errSuffix(shot)+"; take a screenshot.")
			}
			if len(it.PendingSafetyChecks) > 0 {
				help := byID[it.CallID+openAIHelpSuffix]
				if !help.IsError {
					item["acknowledged_safety_checks"] = it.PendingSafetyChecks
				}
				notes = append(notes, "A person reviewed the desktop for the safety check; your actions in that call were not run. Look at the screen and continue.")
			}
			out = append(out, item)
			notes = append(notes, openAIFailures(it.CallID, results)...)
		}
	}
	if len(notes) > 0 || len(images) > 0 {
		content := []any{}
		for _, n := range notes {
			content = append(content, map[string]any{"type": "input_text", "text": n})
		}
		for _, img := range images {
			content = append(content, map[string]any{"type": "input_text", "text": "The screen now:"},
				map[string]any{"type": "input_image", "image_url": "data:image/jpeg;base64," + img, "detail": "original"})
		}
		out = append(out, map[string]any{"role": "user", "content": content})
	}
	return out, nil
}

func errSuffix(r Result) string {
	if r.IsError && r.Text != "" {
		return " (" + r.Text + ")"
	}
	return ""
}

// openAIFailures is what failed in a computer_call's actions, and that the
// rest did not run.
func openAIFailures(callID string, results []Result) []string {
	var notes []string
	prefix := callID + "#"
	skipped := 0
	for _, r := range results {
		if !strings.HasPrefix(r.ToolUseID, prefix) || strings.HasSuffix(r.ToolUseID, openAIShotSuffix) || strings.HasSuffix(r.ToolUseID, openAIHelpSuffix) {
			continue
		}
		switch {
		case r.Text == NotExecuted:
			skipped++
		case r.IsError:
			notes = append(notes, "An action failed: "+r.Text)
		}
	}
	if skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d later action(s) in that call were not run.", skipped))
	}
	return notes
}

// blankJPEG is a 1x1 grey JPEG, sent when no screen could be captured:
// computer_call_output must carry an image.
var blankJPEG = func() string {
	img := image.NewGray(image.Rect(0, 0, 1, 1))
	img.Pix[0] = 0x80
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}()

// OpenAIRequest is the Responses API request body for one model call
// (amendment 3). Like Request, the history is append-only: every step's
// output items go back unchanged, then their results.
func OpenAIRequest(in Input) ([]byte, error) {
	if in.Model == "" || strings.TrimSpace(in.Goal) == "" {
		return nil, errors.New("desktoprun: a request needs a model and a goal")
	}
	input := []any{userText(goalMessage(in.Goal, in.Schema))}
	for _, st := range in.Steps {
		var items []json.RawMessage
		if err := json.Unmarshal(st.Content, &items); err != nil {
			return nil, errors.New("desktoprun: a turn's content is not a list of output items")
		}
		for _, it := range items {
			input = append(input, it)
		}
		outs, err := openAIOutputs(st.Content, st.Results)
		if err != nil {
			return nil, err
		}
		input = append(input, outs...)
	}
	if in.Retry != nil {
		var items []json.RawMessage
		if err := json.Unmarshal(in.Retry.Content, &items); err == nil {
			for _, it := range items {
				input = append(input, it)
			}
		}
		input = append(input, userText("Your answer does not match the schema ("+in.Retry.Problem+"). Answer again with only the JSON value."))
	}
	body := map[string]any{
		"model":             in.Model,
		"instructions":      in.system(),
		"input":             input,
		"tools":             openAITools(in),
		"store":             false,
		"include":           []string{"reasoning.encrypted_content"},
		"max_output_tokens": api.SandboxDesktopRunMaxOutputTokens,
	}
	if in.View == api.SandboxBrowserRunViewText {
		// A ref is good only until the next call.
		body["parallel_tool_calls"] = false
	}
	return json.Marshal(body)
}

// ParseOpenAIResponse reads a Responses API response into a Turn whose
// Content is the output items.
func ParseOpenAIResponse(raw []byte) (Turn, error) {
	var resp struct {
		Object            string          `json:"object"`
		Status            string          `json:"status"`
		Output            json.RawMessage `json:"output"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage struct {
			InputTokens        int64 `json:"input_tokens"`
			OutputTokens       int64 `json:"output_tokens"`
			InputTokensDetails struct {
				CachedTokens int64 `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Object != "response" {
		return Turn{}, errors.New("the model's response is not a Responses API response")
	}
	t := Turn{Content: resp.Output, Usage: Usage{InputTokens: resp.Usage.InputTokens - resp.Usage.InputTokensDetails.CachedTokens,
		OutputTokens: resp.Usage.OutputTokens, CacheReadTokens: resp.Usage.InputTokensDetails.CachedTokens}}
	if resp.Status == "incomplete" && resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason == "max_output_tokens" {
		t.StopReason = "max_tokens"
	}
	if len(resp.Output) == 0 || string(resp.Output) == "null" {
		return Turn{}, errors.New("the model's response has no output")
	}
	var items []openAIItem
	if err := json.Unmarshal(resp.Output, &items); err != nil {
		return Turn{}, errors.New("the model's response output is not a list of items")
	}
	var text, note []string
	for _, it := range items {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				switch c.Type {
				case "output_text":
					text = append(text, c.Text)
					note = append(note, c.Text)
				case "refusal":
					t.StopReason = "refusal"
					t.RefusalCategory = cut(c.Refusal, 200)
				}
			}
		case "reasoning":
			for _, s := range it.Summary {
				if v := strings.TrimSpace(s.Text); v != "" {
					note = append(note, v)
				}
			}
		}
	}
	uses, err := openAIToolUses(resp.Output)
	if err != nil {
		return Turn{}, err
	}
	t.ToolUses = uses
	if t.StopReason == "refusal" && len(uses) > 0 {
		t.StopReason = ""
	}
	t.Text = strings.TrimSpace(strings.Join(text, "\n"))
	t.Note = cut(strings.TrimSpace(strings.Join(note, "\n")), api.SandboxDesktopRunNoteMaxChars)
	return t, nil
}
