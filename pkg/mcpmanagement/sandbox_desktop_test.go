// adr: 20261124075005
package mcpmanagement

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// desktopFake answers gregale-desktop execs: screenshot with a 64x48 JPEG,
// windows with two windows, act --print-screenshot as its command and that
// screen in one JSON line (amendment 15), and every other command with
// success.
func desktopFake(t *testing.T) *sandboxAPI {
	t.Helper()
	return desktopFakeScreen(t, 64, 48)
}

// desktopFakeScreen is desktopFake with a w x h screen.
func desktopFakeScreen(t *testing.T, w, h int) *sandboxAPI {
	t.Helper()
	var shot bytes.Buffer
	if err := jpeg.Encode(&shot, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	f := newSandboxAPI()
	var answer func(argv []any) map[string]any
	answer = func(argv []any) map[string]any {
		switch argv[0] {
		case "act":
			i := slices.Index(argv, "--")
			res := answer(argv[i+1:])
			if res["exit_code"] != 0 || !slices.Contains(argv[:i], any("--print-screenshot")) {
				return res
			}
			line, _ := json.Marshal(map[string]string{"output": res["stdout"].(string), "screenshot": base64.StdEncoding.EncodeToString(shot.Bytes())})
			return map[string]any{"stdout": string(line) + "\n", "exit_code": 0}
		case "screenshot":
			return map[string]any{"stdout": base64.StdEncoding.EncodeToString(shot.Bytes()) + "\n", "exit_code": 0}
		case "size":
			return map[string]any{"stdout": fmt.Sprintf("%dx%d\n", w, h), "exit_code": 0}
		case "windows":
			return map[string]any{"stdout": "41943043\tmousepad.Mousepad\tUntitled 1\n41943050\tfirefox.Firefox\tGregale\n", "exit_code": 0}
		case "window":
			return map[string]any{"stdout": "41943050\t\tGregale\n", "exit_code": 0}
		case "tree":
			return map[string]any{"stdout": fmt.Sprintf("screen %dx%d, 2 elements\n", w, h) + "[1] frame \"Page\" @0,0 64x48\n  [2] button \"Go\" @1,2 30x20 actions=press\n", "exit_code": 0}
		case "element":
			if argv[1] == "9" {
				return map[string]any{"stderr": "gregale-desktop: ref 9 is not in the last tree; take a new tree\n", "exit_code": 1}
			}
			return map[string]any{"stdout": "[2] button \"Go\": press (accessibility)\n", "exit_code": 0}
		case "click":
			if argv[1] == "1500" {
				return map[string]any{"stderr": "gregale-desktop: x must be within the 1024-pixel screen; got 1500\n", "exit_code": 2}
			}
		}
		return map[string]any{"stdout": "", "exit_code": 0}
	}
	f.execAnswer = func(body map[string]any) (int, any) {
		argv, _ := body["cmd"].([]any)
		if len(argv) < 2 || argv[0] != desktopCommand {
			return http.StatusOK, map[string]any{"stdout": "", "stderr": "", "exit_code": 0}
		}
		return http.StatusOK, answer(argv[1:])
	}
	return f
}

// desktopFakeOld is desktopFake on an image older than amendment 15: act
// refuses --print-screenshot as argparse does, before running anything.
func desktopFakeOld(t *testing.T) *sandboxAPI {
	t.Helper()
	f := desktopFake(t)
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); len(argv) > 1 && argv[1] == "act" {
			return http.StatusOK, map[string]any{"stderr": "gregale-desktop: unrecognized arguments: --print-screenshot\n", "exit_code": 2}
		}
		return answer(body)
	}
	return f
}

func desktopCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, map[string]json.RawMessage) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]json.RawMessage
	raw, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(raw, &out)
	return res, out
}

func resultImage(res *mcp.CallToolResult) *mcp.ImageContent {
	for _, c := range res.Content {
		if img, ok := c.(*mcp.ImageContent); ok {
			return img
		}
	}
	return nil
}

func TestDesktopToolsJoinTheSandboxToolset(t *testing.T) {
	f := desktopFake(t)
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, ctx, cs)
	for _, name := range desktopTools {
		if !names[name] {
			t.Fatalf("sandbox toolset misses %s", name)
		}
	}
	cs, ctx = connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	names = listedTools(t, ctx, cs)
	if !names["gregale_screenshot_sandbox_desktop"] || names["gregale_act_sandbox_desktop"] {
		t.Fatalf("a read-only connection lists %v", names)
	}
	cs, ctx = connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetAll}, Org: "acme"}, nil)
	for name := range listedTools(t, ctx, cs) {
		if slices.Contains(desktopTools, name) {
			t.Fatalf("an organization connection lists %s", name)
		}
	}
}

func TestScreenshotAnswersWithTheScreenAsAnImage(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	res, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "windows": true})
	if res.IsError {
		t.Fatalf("screenshot failed: %v", out)
	}
	img := resultImage(res)
	if img == nil || img.MIMEType != "image/jpeg" {
		t.Fatalf("content = %+v", res.Content)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(img.Data)); err != nil || cfg.Width != 64 || cfg.Height != 48 {
		t.Fatalf("image = %v %+v", err, cfg)
	}
	var shot struct {
		Width, Height int
		MIMEType      string `json:"mime_type"`
	}
	_ = json.Unmarshal(out["screenshot"], &shot)
	if shot.Width != 64 || shot.Height != 48 || shot.MIMEType != "image/jpeg" {
		t.Fatalf("screenshot = %s", out["screenshot"])
	}
	if !strings.Contains(string(out["windows"]), "firefox.Firefox") || string(out["focused_window"]) != `"41943050"` {
		t.Fatalf("windows = %s focused = %s", out["windows"], out["focused_window"])
	}
	// The image rides only in the image content, not the JSON.
	if strings.Contains(res.Content[0].(*mcp.TextContent).Text, base64.StdEncoding.EncodeToString(img.Data)[:40]) {
		t.Fatal("the JSON repeats the image")
	}
	want := []any{desktopCommand, "screenshot", "--format", "jpeg", "--quality", "75", "--base64"}
	if got := f.execs[0]["cmd"]; !reflect.DeepEqual(got, want) || f.execs[0]["env"].(map[string]any)["DISPLAY"] != ":0" {
		t.Fatalf("exec = %v", f.execs[0])
	}
	if f.dataAuth[0] != "Bearer "+testSessionToken {
		t.Fatalf("data plane auth = %q", f.dataAuth[0])
	}
}

func execArgvs(f *sandboxAPI) [][]any {
	var argvs [][]any
	for _, e := range f.execs {
		argvs = append(argvs, e["cmd"].([]any)[1:])
	}
	return argvs
}

// TestActOnAnOlderImageRunsTheSteps: a desktop whose image predates
// amendment 15 refuses act --print-screenshot before running anything; the
// tool then runs the action's steps, waits and takes the screen, as before.
func TestActOnAnOlderImageRunsTheSteps(t *testing.T) {
	f := desktopFakeOld(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "scroll", "x": 100, "y": 200, "direction": "down", "settle_ms": 0})
	if res.IsError || resultImage(res) == nil {
		t.Fatalf("scroll = %v content=%+v", out, res.Content)
	}
	want := [][]any{{"size"}, {"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "scroll", "down", "3", "--at", "100", "200"},
		{"move", "100", "200"}, {"scroll", "down", "3"}, {"screenshot", "--format", "jpeg", "--quality", "75", "--base64"}}
	if got := execArgvs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "element", "ref": 2, "element_action": "press", "settle_ms": 0})
	if res.IsError || stringField(t, out, "output") != `[2] button "Go": press (accessibility)` || resultImage(res) == nil {
		t.Fatalf("element = %v", out)
	}
}

// TestActPressAtAPoint: a mouse_down at a point is one act command, the
// point its --at; a desktop whose image predates amendment 22 refuses --at
// before running anything, and the tool runs a move and the press instead.
func TestActPressAtAPoint(t *testing.T) {
	f := desktopFake(t)
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); len(argv) > 1 && argv[1] == "act" && slices.Contains(argv, any("--at")) {
			return http.StatusOK, map[string]any{"stderr": "gregale-desktop: error: unrecognized arguments: --at 5 6\n", "exit_code": 2}
		}
		return answer(body)
	}
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "mouse_down", "x": 5, "y": 6, "settle_ms": 0})
	if res.IsError || resultImage(res) == nil {
		t.Fatalf("mouse_down = %v content=%+v", out, res.Content)
	}
	want := [][]any{{"size"}, {"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "down", "--button", "left", "--at", "5", "6"},
		{"move", "5", "6"}, {"down", "--button", "left"}, {"screenshot", "--format", "jpeg", "--quality", "75", "--base64"}}
	if got := execArgvs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
}

// TestActRunsTheActionThenAnswersWithTheScreen: the action, the settle wait
// and the screen are one guest command (ADR-20261124075005 amendment 15),
// a move before a scroll its --at.
func TestActRunsTheActionThenAnswersWithTheScreen(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "scroll", "x": 100, "y": 200, "direction": "down", "settle_ms": 0,
		"tree": true})
	if res.IsError || resultImage(res) == nil || stringField(t, out, "action") != "scroll" || !strings.Contains(stringField(t, out, "tree"), `[2] button "Go"`) {
		t.Fatalf("scroll = %v content=%+v", out, res.Content)
	}
	want := [][]any{{"size"}, {"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "scroll", "down", "3", "--at", "100", "200"},
		{"tree", "--scope", "window"}}
	if got := execArgvs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
	var shot struct {
		Width    int
		MIMEType string `json:"mime_type"`
	}
	if _ = json.Unmarshal(out["screenshot"], &shot); shot.Width != 64 || shot.MIMEType != "image/jpeg" {
		t.Fatalf("screenshot = %s", out["screenshot"])
	}

	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "element", "ref": 2,
		"element_action": "press", "format": "png"})
	if res.IsError || resultImage(res).MIMEType != "image/png" || stringField(t, out, "output") != `[2] button "Go": press (accessibility)` {
		t.Fatalf("element = %v", out)
	}
	want = [][]any{{"act", "--settle-ms", "500", "--print-screenshot", "png", "--", "element", "2", "press"}}
	if got := execArgvs(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("argvs = %v", got)
	}
	res, _ = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "element", "ref": 9, "element_action": "press"})
	if text := res.Content[0].(*mcp.TextContent).Text; !res.IsError || !strings.Contains(text, "take a new tree") || strings.Contains(text, "still be starting") {
		t.Fatalf("a stale ref through act = %s", text)
	}

	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "type", "text": "--help me", "screenshot": false})
	if res.IsError || resultImage(res) != nil || len(f.execs) != 1 {
		t.Fatalf("type = %v execs=%v", out, f.execs)
	}
	if got := f.execs[0]["cmd"].([]any)[1:]; !reflect.DeepEqual(got, []any{"type", "--", "--help me"}) {
		t.Fatalf("type argv = %v", got)
	}
}

// TestTreeOnRequest: a screenshot or act answer carries the focused
// window's tree only when the call asks for it, with tree true or a tree
// scope or app (ADR-20261124075005 amendment 13). After an action a tree
// that cannot be read is tree_error beside the screen.
func TestTreeOnRequest(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	lastArgv := func() []any { return f.execs[len(f.execs)-1]["cmd"].([]any)[1:] }

	res, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop"})
	if res.IsError || out["tree"] != nil || len(f.execs) != 1 {
		t.Fatalf("default screenshot = %v, runs %v", out, f.execs)
	}
	res, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree": true})
	if res.IsError || !strings.Contains(stringField(t, out, "tree"), `[2] button "Go"`) || !reflect.DeepEqual(lastArgv(), []any{"tree", "--scope", "window"}) {
		t.Fatalf("tree true = %v, last run %v", out, lastArgv())
	}
	res, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree_app": "chromium"})
	if res.IsError || !reflect.DeepEqual(lastArgv(), []any{"tree", "--scope", "window", "--app", "chromium"}) {
		t.Fatalf("tree_app alone = %v, last run %v", out, lastArgv())
	}
	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "key", "keys": []string{"Return"},
		"settle_ms": 0})
	if res.IsError || out["tree"] != nil || len(f.execs) != 1 {
		t.Fatalf("default act = %v, runs %v", out, f.execs)
	}
	f.execs = nil
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "key", "keys": []string{"Return"},
		"settle_ms": 0, "tree": true})
	if res.IsError || !strings.Contains(stringField(t, out, "tree"), `[2] button "Go"`) || len(f.execs) != 2 {
		t.Fatalf("act tree true = %v, runs %v", out, f.execs)
	}
	res, _ = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "key", "keys": []string{"Return"},
		"screenshot": false, "tree": true})
	if !res.IsError {
		t.Fatal("tree without the screenshot was accepted")
	}

	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		if argv, _ := body["cmd"].([]any); len(argv) > 1 && argv[1] == "tree" {
			return http.StatusOK, map[string]any{"stderr": "gregale-desktop: the focused program has no accessibility\n", "exit_code": 1}
		}
		return answer(body)
	}
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "key", "keys": []string{"Return"},
		"settle_ms": 0, "tree": true})
	if res.IsError || resultImage(res) == nil || !strings.Contains(stringField(t, out, "tree_error"), "no accessibility") {
		t.Fatalf("act whose tree fails = %v", out)
	}
	if res, _ = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree": true}); !res.IsError {
		t.Fatal("a tree asked for by name that fails did not fail the call")
	}
	if res, _ = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree_scope": "all"}); !res.IsError {
		t.Fatal("a tree asked for by its scope that fails did not fail the call")
	}
}

// TestTreeAfterActionNeverFails: once an action ran, a tree that cannot be
// read, even because the call ran out of time, is tree_error: a failed call
// would have the agent run the action again.
func TestTreeAfterActionNeverFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := &management{desktopExec: func(ctx context.Context, _ string, _ []string, _ map[string]string, _ time.Duration, _ int) (DesktopExecResult, error) {
		return DesktopExecResult{}, ctx.Err()
	}}
	out := map[string]any{}
	if err := m.desktopTree(ctx, "sbx-desktop", []string{"tree", "--scope", "window"}, false, true, out); err != nil || out["tree_error"] == nil {
		t.Fatalf("after an action: err %v, answer %v; want tree_error", err, out)
	}
	if err := m.desktopTree(ctx, "sbx-desktop", []string{"tree", "--scope", "window"}, false, false, map[string]any{}); err == nil {
		t.Fatal("a screenshot whose time ran out answered")
	}
}

// TestTreeTooLargeSaysHowToNarrowIt: a tree over the output limit says how
// to get a smaller tree, not a smaller screenshot.
func TestTreeTooLargeSaysHowToNarrowIt(t *testing.T) {
	m := &management{desktopExec: func(context.Context, string, []string, map[string]string, time.Duration, int) (DesktopExecResult, error) {
		return DesktopExecResult{OutputTruncated: true}, nil
	}}
	out := map[string]any{}
	if err := m.desktopTree(context.Background(), "sbx-desktop", []string{"tree", "--scope", "all"}, false, false, out); err != nil {
		t.Fatal(err)
	}
	if msg, _ := out["tree_error"].(string); !strings.Contains(msg, "tree_app") || strings.Contains(msg, "jpeg") {
		t.Fatalf("tree_error = %q", msg)
	}
}

func TestTreeAndElement(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	res, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree": true,
		"tree_scope": "all", "tree_app": "chromium"})
	if res.IsError || !strings.Contains(stringField(t, out, "tree"), `[2] button "Go"`) {
		t.Fatalf("tree = %v", out)
	}
	if got := f.execs[len(f.execs)-1]["cmd"].([]any)[1:]; !reflect.DeepEqual(got, []any{"tree", "--scope", "all", "--app", "chromium"}) {
		t.Fatalf("tree argv = %v", got)
	}
	res, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "tree": false, "tree_scope": "all"})
	if !res.IsError {
		t.Fatalf("tree_scope with tree false = %v", out)
	}

	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "element", "ref": 2,
		"element_action": "press", "screenshot": false})
	if res.IsError || stringField(t, out, "output") != `[2] button "Go": press (accessibility)` {
		t.Fatalf("element = %v", out)
	}
	res, _ = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "element", "ref": 9,
		"element_action": "press", "screenshot": false})
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError || !strings.Contains(text, "take a new tree") || strings.Contains(text, "still be starting") {
		t.Fatalf("a stale ref = %s", text)
	}
}

func TestDesktopActionArgv(t *testing.T) {
	n := func(v int) *int { return &v }
	cases := []struct {
		name string
		args actSandboxDesktopArgs
		want [][]string
		err  string
	}{
		{"click", actSandboxDesktopArgs{Action: "click", X: n(1), Y: n(2)}, [][]string{{"click", "1", "2"}}, ""},
		{"double", actSandboxDesktopArgs{Action: "double_click", X: n(1), Y: n(2)}, [][]string{{"click", "1", "2", "--double"}}, ""},
		{"triple", actSandboxDesktopArgs{Action: "triple_click", X: n(3), Y: n(4)}, [][]string{{"click", "3", "4", "--triple"}}, ""},
		{"right", actSandboxDesktopArgs{Action: "right_click", X: n(1), Y: n(2)}, [][]string{{"click", "1", "2", "--button", "right"}}, ""},
		{"drag", actSandboxDesktopArgs{Action: "drag", X: n(1), Y: n(2), ToX: n(3), ToY: n(4)}, [][]string{{"drag", "1", "2", "3", "4"}}, ""},
		{"down", actSandboxDesktopArgs{Action: "mouse_down"}, [][]string{{"down", "--button", "left"}}, ""},
		{"down at a point", actSandboxDesktopArgs{Action: "mouse_down", X: n(5), Y: n(6)}, [][]string{{"move", "5", "6"}, {"down", "--button", "left"}}, ""},
		{"up at a point", actSandboxDesktopArgs{Action: "mouse_up", X: n(7), Y: n(8), Button: "right"}, [][]string{{"move", "7", "8"}, {"up", "--button", "right"}}, ""},
		{"down with x only", actSandboxDesktopArgs{Action: "mouse_down", X: n(5)}, nil, "both x and y, or neither"},
		{"down with to_x", actSandboxDesktopArgs{Action: "mouse_down", ToX: n(5), ToY: n(6)}, nil, "to_x does not go with mouse_down"},
		{"scroll in place", actSandboxDesktopArgs{Action: "scroll", Direction: "up", Amount: 5}, [][]string{{"scroll", "up", "5"}}, ""},
		{"keys", actSandboxDesktopArgs{Action: "key", Keys: []string{"ctrl+l", "Return"}}, [][]string{{"key", "--", "ctrl+l", "Return"}}, ""},
		{"launch", actSandboxDesktopArgs{Action: "launch", App: "firefox", Args: []string{"https://example.com"}}, [][]string{{"launch", "firefox", "--", "https://example.com"}}, ""},
		{"open", actSandboxDesktopArgs{Action: "open", Target: "/workspace/a.pdf"}, [][]string{{"open", "/workspace/a.pdf"}}, ""},
		{"click without point", actSandboxDesktopArgs{Action: "click", X: n(1)}, nil, "needs x and y"},
		{"negative", actSandboxDesktopArgs{Action: "move", X: n(-1), Y: n(0)}, nil, "coordinates"},
		{"click with text", actSandboxDesktopArgs{Action: "click", X: n(1), Y: n(2), Text: "a"}, nil, "text does not go with click"},
		{"scroll half point", actSandboxDesktopArgs{Action: "scroll", Direction: "up", X: n(1)}, nil, "both x and y"},
		{"scroll amount", actSandboxDesktopArgs{Action: "scroll", Direction: "up", Amount: 51}, nil, "amount"},
		{"key flag", actSandboxDesktopArgs{Action: "key", Keys: []string{"--delay"}}, nil, "key name"},
		{"type long", actSandboxDesktopArgs{Action: "type", Text: strings.Repeat("é", api.SandboxDesktopMCPTypeMaxChars+1)}, nil, "at most"},
		{"launch path", actSandboxDesktopArgs{Action: "launch", App: "/bin/sh"}, nil, "program name"},
		{"open flag", actSandboxDesktopArgs{Action: "open", Target: "--version"}, nil, "does not start with -"},
		{"choose_file", actSandboxDesktopArgs{Action: "choose_file", Target: "-a b.pdf"}, [][]string{{"choose-file", "--", "-a b.pdf"}}, ""},
		{"choose_file no target", actSandboxDesktopArgs{Action: "choose_file"}, nil, "choose_file needs target"},
		{"choose_file two lines", actSandboxDesktopArgs{Action: "choose_file", Target: "a\nb"}, nil, "choose_file needs target"},
		{"element", actSandboxDesktopArgs{Action: "element", Ref: 4, ElementAction: "press"}, [][]string{{"element", "4", "press"}}, ""},
		{"set_text", actSandboxDesktopArgs{Action: "element", Ref: 4, ElementAction: "set_text", Text: "--x"},
			[][]string{{"element", "4", "set_text", "--", "--x"}}, ""},
		{"element without ref", actSandboxDesktopArgs{Action: "element", ElementAction: "press"}, nil, "needs ref"},
		{"element flag", actSandboxDesktopArgs{Action: "element", Ref: 1, ElementAction: "-x"}, nil, "element_action"},
		{"element text", actSandboxDesktopArgs{Action: "element", Ref: 1, ElementAction: "press", Text: "x"}, nil, "only set_text"},
		{"element point", actSandboxDesktopArgs{Action: "element", Ref: 1, ElementAction: "press", X: n(1), Y: n(1)}, nil, "takes ref"},
		{"unknown", actSandboxDesktopArgs{Action: "zoom"}, nil, "action must be"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := desktopActionArgv(tc.args)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("argv = %v err = %v", got, err)
			}
		})
	}
}

func TestDesktopRefusalsAreActionable(t *testing.T) {
	f := desktopFake(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	_, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "click", "x": 1500, "y": 1})
	if toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("off-screen click = %v", out)
	}

	f.execAnswer = func(map[string]any) (int, any) {
		return 0, api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxCommandStartFailed, "Command did not start", "no such file")
	}
	_, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-ready"})
	if toolErrorCode(t, out) != "sandbox_not_desktop" {
		t.Fatalf("not a desktop = %v", out)
	}

	f.execAnswer = func(map[string]any) (int, any) {
		return http.StatusOK, map[string]any{"stderr": "gregale-desktop: X server is not up\n", "exit_code": 1}
	}
	_, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop"})
	if toolErrorCode(t, out) != "desktop_failed" || !strings.Contains(stringField(t, out, "message"), "X server is not up") {
		t.Fatalf("failed = %v", out)
	}

	_, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-paused", "action": "key", "keys": []string{"Return"}})
	if toolErrorCode(t, out) != "sandbox_paused" {
		t.Fatalf("paused = %v", out)
	}
}

func TestCreateSandboxPassesTheDesktopResolution(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{"preset": "desktop", "resolution": "1280x800", "wait_seconds": 0}, false)
	if len(f.created) != 1 || f.created[0].Preset != "desktop" || f.created[0].Resolution != "1280x800" {
		t.Fatalf("create = %+v", f.created)
	}
	got := callTool(t, ctx, cs, "gregale_get_sandbox", map[string]any{"sandbox_id": "sbx-desktop"}, false)
	if !strings.Contains(stringField(t, got, "next"), "gregale_screenshot_sandbox_desktop") {
		t.Fatalf("desktop next = %v", got)
	}
}

// TestDesktopToolTimeoutsCoverEveryRun: the act tool's budget covers two
// action runs, the longest settle, a screenshot and the tree, each run up to
// desktopActionTimeout; the screenshot tool's covers the screen and the
// window list (ADR-20261124075005 amendment 3).
// TestActOnceLimits: the one act command gets the action's time, the settle
// bound and a screenshot margin; its action output keeps the text cap; and
// an older image's refusal is known by the flag, whatever argparse's
// language.
func TestActOnceLimits(t *testing.T) {
	var gotTimeout time.Duration
	stdout := `{"output":"","screenshot":""}`
	m := &management{desktopExec: func(_ context.Context, _ string, _ []string, _ map[string]string, timeout time.Duration, _ int) (DesktopExecResult, error) {
		gotTimeout = timeout
		return DesktopExecResult{Stdout: stdout}, nil
	}}
	argv := []string{"act", "--settle-ms", "5000", "--print-screenshot", "png", "--", "type", "--", "x"}
	if _, _, err := m.desktopActOnce(context.Background(), "sbx-desktop", argv, 5000); err != nil {
		t.Fatal(err)
	}
	if want := desktopActionTimeout + 5*time.Second + desktopActOnceMargin; gotTimeout != want {
		t.Fatalf("act timeout %s, want %s", gotTimeout, want)
	}
	if act := managementToolTimeout("gregale_act_sandbox_desktop", 0); act < gotTimeout+desktopActionTimeout {
		t.Fatalf("act tool timeout %s does not cover the act command and a tree", act)
	}

	line, _ := json.Marshal(map[string]string{"output": strings.Repeat("x", desktopTextOutputMax+1), "screenshot": ""})
	stdout = string(line)
	_, _, err := m.desktopActOnce(context.Background(), "sbx-desktop", []string{"act", "--", "element", "2", "press"}, 0)
	var in *inputError
	if !errors.As(err, &in) || in.code != "response_too_large" || !strings.Contains(in.message, "element") || strings.Contains(in.message, "jpeg") {
		t.Fatalf("large output = %v", err)
	}

	for msg, want := range map[string]bool{
		"unrecognized arguments: --print-screenshot":                 true,
		"unrecognized arguments: --at 5 6":                           true,
		"gregale-desktop: error: unrecognized arguments: --at 5 6\n": true,
		"arguments non reconnus : --at 5 6":                          true,
		"down takes --at only with x and y; got --at 5":              false,
		"(5, 6) is outside the screen; drop --at or use x":           false,
		"arguments non reconnus : --print-screenshot jpeg":           true,
		"x must be within the 1024-pixel screen; got 1500":           false,
		"screenshot and print-screenshot do not go together":         false,
	} {
		if got := desktopActOnceUnknown(invalid("invalid_argument", msg)); got != want {
			t.Errorf("desktopActOnceUnknown(%q) = %v, want %v", msg, got, want)
		}
	}
}

func TestDesktopToolTimeoutsCoverEveryRun(t *testing.T) {
	fallback := 30 * time.Second
	act := managementToolTimeout("gregale_act_sandbox_desktop", fallback)
	if act < 4*desktopActionTimeout+time.Duration(api.SandboxDesktopSettleMaxMS)*time.Millisecond {
		t.Errorf("act tool timeout %s does not cover four runs and the settle", act)
	}
	if shot := managementToolTimeout("gregale_screenshot_sandbox_desktop", fallback); shot < 4*desktopActionTimeout {
		t.Errorf("screenshot tool timeout %s does not cover four runs (screenshot, windows, window, tree)", shot)
	}
	if got := managementToolTimeout("gregale_run_sandbox_command", fallback); got != sandboxToolTimeout {
		t.Errorf("run command timeout %s, want %s", got, sandboxToolTimeout)
	}
	if got := managementToolTimeout("gregale_list_sandboxes", fallback); got != fallback {
		t.Errorf("list timeout %s, want the fallback", got)
	}
}
