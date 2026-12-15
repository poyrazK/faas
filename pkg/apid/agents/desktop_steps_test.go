// adr: 20261124075005 amendment 23 — gregale_desktop's steps action records
// several actions as one desktop_steps row, each step its kind and fields,
// with its points scaled as the call's are; and answers how far the steps
// got, which failed and why, with the screen then.
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestDesktopStepsRecordOneAction(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	args := map[string]any{"action": "steps", "session_id": "sbx-1", "settle_ms": 0, "steps": []any{
		map[string]any{"action": "triple_click", "x": 10, "y": 20},
		map[string]any{"action": "type", "text": "Ada"},
		map[string]any{"action": "right_click", "x": 1, "y": 2},
		map[string]any{"action": "key", "keys": []string{"Return"}},
	}}
	if code := f.invokeAs(t, desktopInvocation(token, "t-1", "steps_1", args), &caller); code != http.StatusOK {
		t.Fatalf("steps = %d", code)
	}
	got := sessions.actions[len(sessions.actions)-1]
	want := agentstore.SandboxActionArgs{Screenshot: true, SettleMS: intp(0), Steps: []agentstore.SandboxDesktopStep{
		{Kind: "desktop_click", X: intp(10), Y: intp(20), Double: true, Triple: true},
		{Kind: "desktop_type", Text: "Ada"},
		{Kind: "desktop_click", X: intp(1), Y: intp(2), Button: "right"},
		{Kind: "desktop_key", Keys: []string{"Return"}},
	}}
	if got.Kind != api.SandboxDesktopActionSteps || !reflect.DeepEqual(got.Args, want) {
		t.Fatalf("recorded %s %+v", got.Kind, got.Args)
	}
	if len(f.inbox.messages) != 0 {
		t.Fatalf("an accepted steps call answered at once: %d", len(f.inbox.messages))
	}
}

func TestDesktopStepsRefusals(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	click := map[string]any{"action": "click", "x": 1, "y": 2}
	eleven := make([]any, api.SandboxDesktopActionStepsMax+1)
	for i := range eleven {
		eleven[i] = click
	}
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"no steps", map[string]any{"action": "steps"}, "gregale_desktop: steps needs 1 to 10 steps"},
		{"eleven", map[string]any{"action": "steps", "steps": eleven}, "gregale_desktop: steps needs 1 to 10 steps"},
		{"a screenshot step", map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "screenshot"}}},
			"gregale_desktop: step 1: action must be one of click"},
		{"steps in a step", map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "steps"}}},
			"gregale_desktop: step 1: action must be one of click"},
		{"a bad step", map[string]any{"action": "steps", "steps": []any{click, map[string]any{"action": "click", "x": 1}}},
			"gregale_desktop: step 2: desktop_click needs x and y"},
		{"fields beside steps", map[string]any{"action": "steps", "x": 1, "y": 1, "steps": []any{click}},
			"gregale_desktop: steps takes each action's fields in its step"},
		{"steps on a click", map[string]any{"action": "click", "x": 1, "y": 1, "steps": []any{click}}, "gregale_desktop: steps goes with action steps"},
		{"an unknown step field", map[string]any{"action": "steps", "steps": []any{map[string]any{"action": "click", "shell": "x"}}},
			"gregale_desktop: arguments must be"},
		{"typed too much", map[string]any{"action": "steps", "steps": []any{
			map[string]any{"action": "type", "text": strings.Repeat("a", 600)}, map[string]any{"action": "type", "text": strings.Repeat("b", 600)}}},
			"gregale_desktop: steps type at most"},
	} {
		tc.args["session_id"] = "sbx-1"
		code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("r%d", i), tc.args), &caller)
		if code != http.StatusOK || len(f.inbox.messages) != i+1 || !strings.HasPrefix(resultText(t, f.inbox.messages[i]), tc.want) {
			got := ""
			if len(f.inbox.messages) == i+1 {
				got = resultText(t, f.inbox.messages[i])
			}
			t.Errorf("%s: invoke = %d, got %q, want a result starting %q", tc.name, code, got, tc.want)
		}
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("a refused call acted: %+v", sessions.actions)
	}
}

// A steps call can fit its 8 KiB invocation and pass every step's check
// yet not fit its row's args (SandboxActionArgsMaxBytes): U+2028 is 3 bytes
// in the call and 6 in the stored JSON. The call is refused, not a 5xx.
func TestDesktopStepsOverTheArgsCap(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	sep := string(rune(0x2028))
	launch := map[string]any{"action": "launch", "app": "firefox", "args": []string{strings.Repeat(sep, 250), strings.Repeat(sep, 250)}}
	args := map[string]any{"action": "steps", "session_id": "sbx-1", "steps": []any{
		map[string]any{"action": "type", "text": strings.Repeat(sep, api.SandboxDesktopActionTypeMaxChars)}, launch}}
	body, _ := json.Marshal(desktopInvocation(token, "t-1", "big", args))
	// json.Marshal escapes U+2028; a client need not.
	body = bytes.ReplaceAll(body, []byte(`\`+"u2028"), []byte(sep))
	w := httptest.NewRecorder()
	f.h.InvokeTool(w, httptest.NewRequest(http.MethodPost, "/v1/agent-tools/invoke", bytes.NewReader(body)), &caller)
	if w.Code != http.StatusOK || len(f.inbox.messages) != 1 {
		t.Fatalf("invoke %d bytes = %d, %d results", len(body), w.Code, len(f.inbox.messages))
	}
	if text := resultText(t, f.inbox.messages[0]); !strings.HasPrefix(text, "gregale_desktop: the action's fields are over 8192 bytes") {
		t.Fatalf("got %q", text)
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("an oversized call acted: %+v", sessions.actions)
	}
}

// Until the control plane turns steps on (FAAS_AGENT_DESKTOP_STEPS), the tool
// does not list steps and refuses it, so no row reaches an agentd, schedd or
// vmmd that cannot run it.
func TestDesktopStepsOff(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	click := map[string]any{"action": "click", "x": 1, "y": 2}
	for i, args := range []map[string]any{
		{"action": "steps", "session_id": "sbx-1", "steps": []any{click}},
		{"action": "click", "session_id": "sbx-1", "x": 1, "y": 1, "steps": []any{click}},
	} {
		f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("off%d", i), args), &caller)
		if text := resultText(t, f.inbox.messages[i]); !strings.HasPrefix(text, "gregale_desktop: action must be one of") || strings.Contains(text, "steps") {
			t.Fatalf("steps off, call %d: %q", i, text)
		}
	}
	if len(sessions.actions) != 0 {
		t.Fatalf("steps off acted: %+v", sessions.actions)
	}
	schema := fmt.Sprint(agents.DesktopToolSchema(false, false))
	if strings.Contains(schema, "steps") {
		t.Fatalf("steps off still lists steps: %s", schema)
	}
	if !strings.Contains(fmt.Sprint(agents.DesktopToolSchema(true, false)), "steps") {
		t.Fatal("steps on does not list steps")
	}
}

// A steps call's points are on the scaled screenshot, as a call's are.
func TestDesktopStepsScalePoints(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	th := sessions.threads["sbx-1"]
	th.DesktopResolution = "1920x1080"
	sessions.threads["sbx-1"] = th
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	f.h.DesktopSteps = true
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	args := map[string]any{"action": "steps", "session_id": "sbx-1", "steps": []any{
		map[string]any{"action": "drag", "x": 640, "y": 360, "to_x": 1279, "to_y": 719},
		map[string]any{"action": "key", "keys": []string{"Tab"}},
	}}
	if code := f.invokeAs(t, desktopInvocation(token, "t-1", "scaled", args), &caller); code != http.StatusOK {
		t.Fatalf("steps = %d", code)
	}
	got := sessions.actions[len(sessions.actions)-1].Args
	if got.ScaleFrom != "1920x1080" || *got.Steps[0].X != 960 || *got.Steps[0].Y != 540 || *got.Steps[0].ToX != 1919 || *got.Steps[0].ToY != 1079 {
		t.Fatalf("recorded %+v, step 1 %+v", got, got.Steps[0])
	}
	args["steps"] = []any{map[string]any{"action": "click", "x": 1300, "y": 5}}
	f.invokeAs(t, desktopInvocation(token, "t-1", "off", args), &caller)
	if text := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.HasPrefix(text, "gregale_desktop: step 1: x and y must be pixels on the 1280x720 screenshot") {
		t.Fatalf("off the scaled screenshot: %q", text)
	}
}

func TestDesktopStepsEnds(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero, one, refused := 0, 1, -1
	done := actionEnd("d-1", "sbx-1", "call_1", api.SandboxDesktopActionSteps, 2, &zero,
		`{"steps_done":3,"step_outputs":[{"step":1,"output":"0x1"}],"output":"ok"}`)
	done.Args.Screenshot, done.ScreenshotBytes = true, 40_000
	failed := actionEnd("d-2", "sbx-1", "call_2", api.SandboxDesktopActionSteps, 3, &one,
		`{"steps_done":1,"failed_step":2,"error":"no window","truncated":true}`)
	failed.Args.Screenshot, failed.ScreenshotBytes = true, 40_000
	old := actionEnd("d-3", "sbx-1", "call_3", api.SandboxDesktopActionSteps, 4, &refused, "this session takes no browser actions")
	sessions.ends = []agentstore.SandboxActionEnd{done, failed, old}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 3 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if r["action"] != "steps" || r["steps_done"] != float64(3) || r["failed_step"] != nil || r["error"] != nil || r["output"] != "ok" || r["output_truncated"] != nil ||
		r["screenshot_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/2/screenshot" || r["step_outputs"] == nil {
		t.Fatalf("done %v", r)
	}
	r = runResult(t, f.inbox.messages[1])
	if r["steps_done"] != float64(1) || r["failed_step"] != float64(2) || r["output_truncated"] != true || r["error"] != "step 2 failed: no window" ||
		r["screenshot_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/3/screenshot" {
		t.Fatalf("failed %v", r)
	}
	// A vmmd that does not know the kind answers no steps JSON: its refusal
	// stays the error.
	r = runResult(t, f.inbox.messages[2])
	if r["error"] != "this session takes no browser actions" || r["steps_done"] != nil {
		t.Fatalf("an older vmmd %v", r)
	}
}
