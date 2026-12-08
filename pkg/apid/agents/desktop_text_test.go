// adr: 20261124075005 amendment 25 — gregale_desktop's find_text action and
// clicks by text: recorded as desktop_find_text and desktop_click rows with
// the text, refused until the control plane offers them, and answered with
// their places in the scaled screenshot's pixels.
package agents_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/desktopscale"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestDesktopTextRecords(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	th := sessions.threads["sbx-1"]
	th.DesktopResolution = "1920x1080"
	sessions.threads["sbx-1"] = th
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps, f.h.DesktopText = true, true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, c := range []struct {
		args              map[string]any
		kind, text, butn  string
		double, stepsText bool
	}{
		{args: map[string]any{"action": "find_text", "text": "Save as"}, kind: api.SandboxDesktopActionFindText, text: "Save as"},
		{args: map[string]any{"action": "double_click", "text": "Report.pdf"}, kind: "desktop_click", text: "Report.pdf", double: true},
		{args: map[string]any{"action": "right_click", "text": "Trash"}, kind: "desktop_click", text: "Trash", butn: "right"},
		{args: map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "click", "text": "Name"},
			map[string]any{"action": "type", "text": "Ada"}}}, kind: api.SandboxDesktopActionSteps, stepsText: true},
	} {
		c.args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("text%d", i), c.args), &caller); code != http.StatusOK {
			t.Fatalf("call %d = %d", i, code)
		}
		if len(sessions.actions) != i+1 {
			t.Fatalf("call %d recorded nothing: %v", i, f.inbox.messages)
		}
		got := sessions.actions[i]
		if got.Kind != c.kind || got.Args.Text != c.text || got.Args.X != nil || got.Args.Button != c.butn || got.Args.Double != c.double ||
			got.Args.ScaleFrom != "1920x1080" {
			t.Fatalf("call %d recorded %s %+v", i, got.Kind, got.Args)
		}
		if c.stepsText && (got.Args.Steps[0].Kind != "desktop_click" || got.Args.Steps[0].Text != "Name" || got.Args.Steps[0].X != nil) {
			t.Fatalf("steps recorded %+v", got.Args.Steps)
		}
	}
	for i, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "find_text", "text": ""}, "text must be one line"},
		{map[string]any{"action": "find_text", "text": "a\nb"}, "text must be one line"},
		{map[string]any{"action": "find_text", "text": strings.Repeat("a", api.SandboxDesktopFindTextMaxChars+1)}, "text must be one line"},
		{map[string]any{"action": "click", "text": "OK", "x": 1, "y": 2}, "not both"},
	} {
		c.args["session_id"] = "sbx-1"
		f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("bad%d", i), c.args), &caller)
		if text := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.Contains(text, c.want) {
			t.Fatalf("refusal %d: %q", i, text)
		}
	}
	if len(sessions.actions) != 4 {
		t.Fatalf("a refused call acted: %+v", sessions.actions[4:])
	}
}

// Until the control plane turns text on (FAAS_AGENT_DESKTOP_TEXT), the tool
// neither lists find_text nor takes text for a click, so no row reaches a
// runtime or a desktop image that cannot read the screen.
func TestDesktopTextOff(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "find_text", "text": "OK"}, "gregale_desktop: action must be one of"},
		{map[string]any{"action": "click", "text": "OK"}, "gregale_desktop: click takes x and y, not text"},
		{map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "click", "text": "OK"}}}, "gregale_desktop: step 1: click takes x and y, not text"},
	} {
		c.args["session_id"] = "sbx-1"
		f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("off%d", i), c.args), &caller)
		if text := resultText(t, f.inbox.messages[i]); !strings.HasPrefix(text, c.want) || strings.Contains(text, "find_text") {
			t.Fatalf("text off, call %d: %q", i, text)
		}
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("text off acted: %+v", sessions.actions)
	}
	if schema := agents.DesktopToolSchema(true, false); strings.Contains(schema, "find_text") {
		t.Fatalf("text off still lists find_text: %s", schema)
	}
	if schema := agents.DesktopToolSchema(false, true); !strings.Contains(schema, "find_text") || strings.Contains(schema, "steps") {
		t.Fatalf("text on, steps off: %s", schema)
	}
}

// A scaled call's found places are on the scaled screenshot: find_text's
// matches, a click's place, a refusal's places and a step's.
func TestDesktopTextEndsScaled(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero, one := 0, 1
	found := actionEnd("d-1", "sbx-1", "call_1", api.SandboxDesktopActionFindText, 2, &zero,
		`{"query":"save","screen":"1920x1080","matches":[{"text":"Save","x":300,"y":150,"width":60,"height":30,"center_x":330,"center_y":165,"confidence":90,"exact":true}]}`)
	twice := actionEnd("d-2", "sbx-1", "call_2", "desktop_click", 3, &one,
		`gregale-desktop: 'OK' is on the screen 2 times: 'OK' at (300, 150); 'OK' at (900, 600); click one by its x and y`)
	// Step 1 clicks by text a label that reads like an element's point; step
	// 2 is an element whose point is scaled.
	steps := actionEnd("d-3", "sbx-1", "call_3", api.SandboxDesktopActionSteps, 4, &zero,
		`{"steps_done":2,"step_outputs":[{"step":1,"output":"{\"query\":\"ok\",\"screen\":\"1920x1080\",\"clicked\":{\"text\":\"OK centre 300,150\",\"x\":3,\"y\":3,\"width\":30,\"height\":15,\"center_x\":18,\"center_y\":12,\"confidence\":80,\"exact\":true}}"}],"output":"[2] button: clicked at 300,150"}`)
	steps.Args.Steps = []agentstore.SandboxDesktopStep{{Kind: "desktop_click", Text: "OK"}, {Kind: "desktop_element", Ref: 2, ElementAction: "mouse_click"}}
	sessions.ends = []agentstore.SandboxActionEnd{found, twice, steps}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
		sessions.ends[i].Args.ScaleFrom = "1920x1080"
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 3 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	a, ok := desktopscale.ParseTextAnswer(fmt.Sprint(r["output"]))
	if r["action"] != "find_text" || !ok || a.Screen != "1280x720" || a.Matches[0].CenterX != 220 || a.Matches[0].CenterY != 110 {
		t.Fatalf("find_text %v", r)
	}
	r = runResult(t, f.inbox.messages[1])
	if r["error"] != "'OK' is on the screen 2 times: 'OK' at (200, 100); 'OK' at (600, 400); click one by its x and y" {
		t.Fatalf("click twice %v", r)
	}
	r = runResult(t, f.inbox.messages[2])
	outs, _ := json.Marshal(r["step_outputs"])
	var st []struct{ Output string }
	if json.Unmarshal(outs, &st) != nil || len(st) != 1 {
		t.Fatalf("steps %v", r)
	}
	if a, ok := desktopscale.ParseTextAnswer(st[0].Output); !ok || a.Clicked.CenterX != 12 || a.Clicked.CenterY != 8 || a.Clicked.Text != "OK centre 300,150" {
		t.Fatalf("step output %q", st[0].Output)
	}
	if r["output"] != "[2] button: clicked at 200,100" {
		t.Fatalf("last step output %v", r["output"])
	}
}
