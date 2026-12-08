// adr: 20261124075005 amendment 25
package mcpmanagement

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// desktopFakeText is a 1920x1080 desktopFakeScreen that reads "Save" once
// and "OK" twice on its screen.
func desktopFakeText(t *testing.T) *sandboxAPI {
	t.Helper()
	f := desktopFakeScreen(t, 1920, 1080)
	var shot bytes.Buffer
	if err := jpeg.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 1920, 1080)), nil); err != nil {
		t.Fatal(err)
	}
	save := `{"text":"Save","x":300,"y":150,"width":60,"height":30,"center_x":330,"center_y":165,"confidence":91,"exact":true}`
	inner := func(argv []any) map[string]any {
		q := argv[len(argv)-1]
		switch {
		case argv[0] == "find-text" && q == "save":
			return map[string]any{"stdout": `{"query":"save","screen":"1920x1080","matches":[` + save + `]}` + "\n", "exit_code": 0}
		case argv[0] == "find-text":
			return map[string]any{"stdout": `{"matches":[],"query":"nothing","screen":"1920x1080"}` + "\n", "exit_code": 0}
		case q == "Save":
			return map[string]any{"stdout": `{"query":"save","screen":"1920x1080","clicked":` + save + `}` + "\n", "exit_code": 0}
		default:
			return map[string]any{"stderr": "gregale-desktop: 'OK' is on the screen 2 times: 'OK' at (300, 150); 'OK' at (900, 600); click one by its x and y\n", "exit_code": 1}
		}
	}
	answer := f.execAnswer
	f.execAnswer = func(body map[string]any) (int, any) {
		argv, _ := body["cmd"].([]any)
		if len(argv) < 2 {
			return answer(body)
		}
		argv = argv[1:]
		if argv[0] == "find-text" || argv[0] == "click-text" {
			return http.StatusOK, inner(argv)
		}
		i := slices.Index(argv, "--")
		if argv[0] != "act" || i < 0 || argv[i+1] != "click-text" {
			return answer(body)
		}
		res := inner(argv[i+1:])
		if res["exit_code"] != 0 || !slices.Contains(argv[:i], any("--print-screenshot")) {
			return http.StatusOK, res
		}
		line, _ := json.Marshal(map[string]string{"output": res["stdout"].(string), "screenshot": base64.StdEncoding.EncodeToString(shot.Bytes())})
		return http.StatusOK, map[string]any{"stdout": string(line) + "\n", "exit_code": 0}
	}
	return f
}

// find_text answers where a text is on the scaled screenshot.
func TestDesktopFindText(t *testing.T) {
	f := desktopFakeText(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	res, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "find_text": "save"})
	if res.IsError || resultImage(res) == nil {
		t.Fatalf("find_text = %v", out)
	}
	var found desktopscale.TextAnswer
	if err := json.Unmarshal(out["text_matches"], &found); err != nil || found.Screen != "1280x720" || len(found.Matches) != 1 ||
		found.Matches[0].CenterX != 220 || found.Matches[0].CenterY != 110 || !found.Matches[0].Exact {
		t.Fatalf("text_matches = %s", out["text_matches"])
	}
	// The text is read after the screenshot, so it is of that screen or later.
	if got := execArgvs(f); got[0][0] != "screenshot" || !reflect.DeepEqual(got[len(got)-1], []any{"find-text", "--", "save"}) {
		t.Fatalf("argvs = %v", got)
	}
	_, out = desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "find_text": "nothing", "scale": false})
	if string(out["text_matches"]) != `{"matches":[],"query":"nothing","screen":"1920x1080"}` {
		t.Fatalf("no match = %s", out["text_matches"])
	}
	for _, bad := range []map[string]any{
		{"sandbox_id": "sbx-desktop", "find_text": "a\nb"},
		{"sandbox_id": "sbx-desktop", "find_text": strings.Repeat("a", 201)},
		{"sandbox_id": "sbx-desktop", "find_text": "a", "zoom": map[string]any{"x": 0, "y": 0, "width": 10, "height": 10}},
	} {
		if _, out := desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", bad); toolErrorCode(t, out) != "invalid_argument" {
			t.Fatalf("%v = %v", bad, out)
		}
	}
}

// A click with text and no point clicks the one place it is; a text there
// twice fails naming its places, on the scaled screenshot.
func TestDesktopClickText(t *testing.T) {
	f := desktopFakeText(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	desktopCall(t, cs, "gregale_screenshot_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop"})
	f.execs = nil
	res, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "right_click", "text": "Save", "settle_ms": 0})
	if res.IsError {
		t.Fatalf("click text = %v", out)
	}
	want := []any{"act", "--settle-ms", "0", "--print-screenshot", "jpeg", "--quality", "75", "--", "click-text", "--button", "right", "--", "Save"}
	if got := execArgvs(f); len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("argvs = %v", got)
	}
	clicked, ok := desktopscale.ParseTextAnswer(stringField(t, out, "output"))
	if !ok || clicked.Clicked == nil || clicked.Clicked.CenterX != 220 || clicked.Screen != "1280x720" {
		t.Fatalf("output = %s", out["output"])
	}
	_, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "click", "text": "OK"})
	if toolErrorCode(t, out) != "desktop_failed" || stringField(t, out, "message") != "'OK' is on the screen 2 times: 'OK' at (200, 100); 'OK' at (600, 400); click one by its x and y" {
		t.Fatalf("twice = %v", out)
	}
	// Steps: a click by text is not typing, and a failing one names its step.
	res, out = desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps", "steps": []any{
		map[string]any{"action": "click", "text": "Save"}, map[string]any{"action": "click", "text": "OK"}}})
	if res.IsError || string(out["failed_step"]) != "2" || !strings.Contains(stringField(t, out, "error"), "'OK' at (600, 400)") {
		t.Fatalf("steps = %v", out)
	}
	// Each click by text reads the screen: at most two per steps call.
	three := []any{map[string]any{"action": "click", "text": "a"}, map[string]any{"action": "click", "text": "b"}, map[string]any{"action": "click", "text": "c"}}
	if _, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "steps", "steps": three}); toolErrorCode(t, out) != "invalid_argument" {
		t.Fatalf("three text clicks = %v", out)
	}
	for _, bad := range []map[string]any{
		{"action": "move", "text": "Save"},
		{"action": "click", "text": "a\tb"},
		{"action": "click", "text": "Save", "button": "right"},
	} {
		bad["sandbox_id"] = "sbx-desktop"
		if _, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", bad); toolErrorCode(t, out) != "invalid_argument" {
			t.Fatalf("%v = %v", bad, out)
		}
	}
}

// A first act that clicks by text has no point to learn the screen by: its
// refusal's places are scaled once the server asks the screen's size.
func TestDesktopClickTextScalesBeforeAnyScreenshot(t *testing.T) {
	f := desktopFakeText(t)
	cs, _ := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	_, out := desktopCall(t, cs, "gregale_act_sandbox_desktop", map[string]any{"sandbox_id": "sbx-desktop", "action": "click", "text": "OK"})
	if !strings.Contains(stringField(t, out, "message"), "'OK' at (200, 100); 'OK' at (600, 400)") {
		t.Fatalf("first click by text = %v", out)
	}
}
