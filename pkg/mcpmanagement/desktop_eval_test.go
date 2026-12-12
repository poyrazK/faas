// adr: 20261124075005
package mcpmanagement

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeEvalDesktop answers gregale-desktop runs like the desktop image does.
type fakeEvalDesktop struct {
	mu   sync.Mutex
	runs [][]string
}

func (f *fakeEvalDesktop) exec(_ context.Context, id string, cmd []string, env map[string]string, _ time.Duration, _ int) (DesktopExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id != "gde-1" {
		return DesktopExecResult{ExitCode: desktopNotADesktop}, nil
	}
	if env["DISPLAY"] != ":0" || cmd[0] != desktopCommand {
		return DesktopExecResult{ExitCode: 2, Stderr: "bad call"}, nil
	}
	f.runs = append(f.runs, cmd[1:])
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4, 3)))
	switch cmd[1] {
	case "screenshot":
		return DesktopExecResult{Stdout: base64.StdEncoding.EncodeToString(buf.Bytes())}, nil
	case "size":
		return DesktopExecResult{Stdout: "4x3\n"}, nil
	case "act":
		// act --print-screenshot (amendment 15): the command, then the screen.
		line, _ := json.Marshal(map[string]string{"output": "", "screenshot": base64.StdEncoding.EncodeToString(buf.Bytes())})
		return DesktopExecResult{Stdout: string(line) + "\n"}, nil
	case "tree":
		return DesktopExecResult{Stdout: "[1] push button \"Save\" @10,10 actions=press\n"}, nil
	}
	return DesktopExecResult{}, nil
}

func connectDesktopEval(t *testing.T, pixels bool) (*mcp.ClientSession, *fakeEvalDesktop) {
	t.Helper()
	fake := &fakeEvalDesktop{}
	s, err := NewDesktopEvalServer(DesktopEvalOptions{Exec: fake.exec, PixelsOnly: pixels})
	if err != nil {
		t.Fatal(err)
	}
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "desktop-eval-test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, fake
}

func evalCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := ""
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return res, text
}

func TestDesktopEvalServerToolsAndSchemas(t *testing.T) {
	for _, tc := range []struct {
		pixels   bool
		hasTree  bool
		describe string
	}{{false, true, strings.Replace(desktopActDescription, desktopActHelpNote, "", 1)}, {true, false, desktopActPixelsDescription}} {
		cs, _ := connectDesktopEval(t, tc.pixels)
		list, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		props := map[string][]string{}
		for _, tool := range list.Tools {
			names = append(names, tool.Name)
			raw, _ := json.Marshal(tool.InputSchema)
			var schema struct {
				Properties map[string]any `json:"properties"`
			}
			_ = json.Unmarshal(raw, &schema)
			for p := range schema.Properties {
				props[tool.Name] = append(props[tool.Name], p)
			}
			if tool.Name == "gregale_act_sandbox_desktop" && tool.Description != tc.describe {
				t.Errorf("pixels=%v: act description %q", tc.pixels, tool.Description)
			}
			// The pixels variant refuses element, so its schema never offers it.
			if tool.Name == "gregale_act_sandbox_desktop" && tc.pixels && strings.Contains(string(raw), "element") {
				t.Errorf("pixels act schema offers element: %s", raw)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, []string{"gregale_act_sandbox_desktop", "gregale_screenshot_sandbox_desktop"}) {
			t.Fatalf("tools = %v", names)
		}
		for tool, field := range map[string]string{"gregale_screenshot_sandbox_desktop": "tree", "gregale_act_sandbox_desktop": "ref"} {
			if got := slices.Contains(props[tool], field); got != tc.hasTree {
				t.Errorf("pixels=%v: %s has %s = %v", tc.pixels, tool, field, got)
			}
		}
	}
}

func TestDesktopEvalServerRunsTheToolsThroughExec(t *testing.T) {
	cs, fake := connectDesktopEval(t, false)
	res, text := evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "tree": true})
	if res.IsError || !strings.Contains(text, `"width":4`) || !strings.Contains(text, "push button") || len(res.Content) != 2 {
		t.Fatalf("screenshot: error=%v %s", res.IsError, text)
	}
	if _, ok := res.Content[1].(*mcp.ImageContent); !ok {
		t.Fatalf("second content is %T, want the screen image", res.Content[1])
	}
	res, text = evalCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "element", "ref": 1, "element_action": "press", "screenshot": false})
	if res.IsError || !strings.Contains(text, `"done":true`) {
		t.Fatalf("element: error=%v %s", res.IsError, text)
	}
	if want := []string{"element", "1", "press"}; !slices.ContainsFunc(fake.runs, func(r []string) bool { return slices.Equal(r, want) }) {
		t.Fatalf("runs = %v, want %v among them", fake.runs, want)
	}
	res, text = evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "other"})
	if !res.IsError || !strings.Contains(text, "sandbox_not_desktop") {
		t.Fatalf("another container: error=%v %s", res.IsError, text)
	}
}

// TestDesktopEvalTreeVariants: the product answers with the tree only on
// request; tree-always (amendment 11) answers every screenshot with it.
func TestDesktopEvalTreeVariants(t *testing.T) {
	for _, always := range []bool{false, true} {
		cs := connectDesktopEvalOpts(t, DesktopEvalOptions{Exec: (&fakeEvalDesktop{}).exec, TreeAlways: always})
		// The tree field tells the agent the variant's default.
		list, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{false: "default false", true: "default true"}[always]
		for _, tool := range list.Tools {
			raw, _ := json.Marshal(tool.InputSchema)
			var schema struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			}
			_ = json.Unmarshal(raw, &schema)
			if got := schema.Properties["tree"].Description; !strings.Contains(got, want) {
				t.Errorf("always %v: %s tree description %q, want %q in it", always, tool.Name, got, want)
			}
		}
		for _, call := range []struct {
			name string
			args map[string]any
		}{
			{"gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1"}},
			{"gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "click", "x": 1, "y": 2, "settle_ms": 0}},
		} {
			res, text := evalCall(t, cs, call.name, call.args)
			if res.IsError || strings.Contains(text, "push button") != always {
				t.Fatalf("always %v: %s: error=%v %s", always, call.name, res.IsError, text)
			}
		}
		res, text := evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "tree": true})
		if res.IsError || !strings.Contains(text, "push button") {
			t.Fatalf("always %v: tree true: %s", always, text)
		}
		res, text = evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "tree": false})
		if res.IsError || strings.Contains(text, "push button") {
			t.Fatalf("always %v: tree false: %s", always, text)
		}
	}
	if _, err := NewDesktopEvalServer(DesktopEvalOptions{Exec: (&fakeEvalDesktop{}).exec, TreeAlways: true, PixelsOnly: true}); err == nil {
		t.Fatal("PixelsOnly with TreeAlways was accepted")
	}
}

// TestDesktopEvalFullSize: the full-size variant has no scale field and
// answers screenshots at the screen's size.
func TestDesktopEvalFullSize(t *testing.T) {
	cs := connectDesktopEvalOpts(t, DesktopEvalOptions{Exec: (&fakeEvalDesktop{}).exec, FullSize: true})
	list, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		raw, _ := json.Marshal(tool.InputSchema)
		if strings.Contains(string(raw), `"scale"`) {
			t.Errorf("%s offers scale", tool.Name)
		}
		if strings.Contains(tool.Description, "1280x800") {
			t.Errorf("%s says its screenshots are scaled: %s", tool.Name, tool.Description)
		}
	}
	if res, text := evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1"}); res.IsError || !strings.Contains(text, `"width":4`) {
		t.Fatalf("screenshot: %s", text)
	}
}

func connectDesktopEvalOpts(t *testing.T, opts DesktopEvalOptions) *mcp.ClientSession {
	t.Helper()
	s, err := NewDesktopEvalServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "desktop-eval-test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestDesktopEvalPixelsRefusesTheTree(t *testing.T) {
	cs, fake := connectDesktopEval(t, true)
	res, _ := evalCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "element", "screenshot": false})
	if !res.IsError {
		t.Fatal("pixels variant ran an element action")
	}
	res, text := evalCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "action": "click", "x": 5, "y": 6, "screenshot": false})
	if res.IsError {
		t.Fatalf("click: %s", text)
	}
	if want := []string{"click", "5", "6"}; !slices.ContainsFunc(fake.runs, func(r []string) bool { return slices.Equal(r, want) }) || slices.ContainsFunc(fake.runs, func(r []string) bool { return r[0] == "element" || r[0] == "tree" }) {
		t.Fatalf("runs = %v", fake.runs)
	}
	fake.runs = nil
	if res, text := evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1"}); res.IsError || strings.Contains(text, "push button") {
		t.Fatalf("pixels screenshot: %s", text)
	}
	if res, _ := evalCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "gde-1", "tree": true}); !res.IsError {
		t.Fatal("pixels variant read the tree")
	}
	if slices.ContainsFunc(fake.runs, func(r []string) bool { return r[0] == "tree" }) {
		t.Fatalf("runs = %v", fake.runs)
	}
}
