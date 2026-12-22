// adr: 20261124075005 amendment 4 — gregale_desktop opens a desktop only
// for the app's own credential and only once desktops are on, records each
// action as its desktop_ kind with a screenshot unless asked for none, acts
// only on a live session of the calling thread, and answers each action
// once with its screenshot_url.
package agents_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeDesktop struct {
	calls      int
	resolution string
	first      agentstore.SandboxActionArgs
	call       agentstore.SandboxTaskCall
	creds      []api.SandboxCredential
}

func (f *fakeDesktop) admit(_ context.Context, _ state.Account, resolution string, creds []api.SandboxCredential,
	first agentstore.SandboxActionArgs, call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
	f.calls++
	f.resolution, f.first, f.call, f.creds = resolution, first, call, creds
	return agentstore.Sandbox{ID: "sbx-new"}, false, nil
}

func desktopInvocation(token, thread, id string, args any) map[string]any {
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_desktop"
	return inv
}

func intp(v int) *int { return &v }

// desktopSessions makes the browser fixture's sessions desktops, and adds
// sbx-browser, a gregale_browser session of the same thread.
func desktopSessions(s *fakeBrowserSessions) {
	for id, th := range s.threads {
		th.Desktop = true
		s.threads[id] = th
	}
	s.threads["sbx-browser"] = agentstore.SandboxThread{State: "ready", EndpointID: "ep-1", ThreadID: "t-1", Actions: 1}
}

func TestDesktopOpensAndActsForItsThread(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	desk := &fakeDesktop{}
	f.h.DesktopOpen = desk.admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	openArgs := map[string]any{"action": "open", "resolution": "1280x800"}
	if code := f.invoke(t, desktopInvocation(token, "t-1", "call_1", openArgs)); code != http.StatusUnauthorized || desk.calls != 0 {
		t.Fatalf("the callback URL alone: invoke = %d, opened %d", code, desk.calls)
	}
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, desktopInvocation(token, "t-1", "call_1", openArgs), &caller); code != http.StatusOK {
		t.Fatalf("open = %d", code)
	}
	if desk.resolution != "1280x800" || !desk.first.Screenshot || desk.call.ToolCallID != "call_1" || len(f.inbox.messages) != 0 {
		t.Fatalf("open %+v, inbox %d", desk, len(f.inbox.messages))
	}

	for i, tc := range []struct {
		args map[string]any
		kind string
		want agentstore.SandboxActionArgs
	}{
		{map[string]any{"action": "click", "x": 10, "y": 20}, "desktop_click", agentstore.SandboxActionArgs{X: intp(10), Y: intp(20), Screenshot: true}},
		{map[string]any{"action": "double_click", "x": 0, "y": 0, "settle_ms": 0}, "desktop_click",
			agentstore.SandboxActionArgs{X: intp(0), Y: intp(0), Double: true, SettleMS: intp(0), Screenshot: true}},
		{map[string]any{"action": "triple_click", "x": 5, "y": 6}, "desktop_click",
			agentstore.SandboxActionArgs{X: intp(5), Y: intp(6), Double: true, Triple: true, Screenshot: true}},
		{map[string]any{"action": "right_click", "x": 1, "y": 2}, "desktop_click", agentstore.SandboxActionArgs{X: intp(1), Y: intp(2), Button: "right", Screenshot: true}},
		{map[string]any{"action": "type", "text": "hello", "screenshot": false}, "desktop_type", agentstore.SandboxActionArgs{Text: "hello"}},
		{map[string]any{"action": "key", "keys": []string{"ctrl+l"}}, "desktop_key", agentstore.SandboxActionArgs{Keys: []string{"ctrl+l"}, Screenshot: true}},
		{map[string]any{"action": "scroll", "direction": "down", "amount": 5}, "desktop_scroll", agentstore.SandboxActionArgs{Direction: "down", Amount: 5, Screenshot: true}},
		{map[string]any{"action": "launch", "app": "firefox", "args": []string{"https://e.com"}}, "desktop_launch",
			agentstore.SandboxActionArgs{App: "firefox", AppArgs: []string{"https://e.com"}, Screenshot: true}},
		{map[string]any{"action": "open_target", "target": "/workspace/a.pdf"}, "desktop_open", agentstore.SandboxActionArgs{Target: "/workspace/a.pdf", Screenshot: true}},
		{map[string]any{"action": "screenshot"}, "desktop_screenshot", agentstore.SandboxActionArgs{Screenshot: true}},
		{map[string]any{"action": "tree", "scope": "all", "app": "chromium", "screenshot": false}, "desktop_tree",
			agentstore.SandboxActionArgs{Scope: "all", App: "chromium"}},
		{map[string]any{"action": "element", "ref": 12, "element_action": "set_text", "text": "Ada"}, "desktop_element",
			agentstore.SandboxActionArgs{Ref: 12, ElementAction: "set_text", Text: "Ada", Screenshot: true}},
	} {
		tc.args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("act_%d", i), tc.args), &caller); code != http.StatusOK {
			t.Fatalf("%v = %d", tc.args, code)
		}
		got := sessions.actions[len(sessions.actions)-1]
		if got.Kind != tc.kind || got.SessionID != "sbx-1" || !reflect.DeepEqual(got.Args, tc.want) {
			t.Fatalf("%v recorded %s %+v", tc.args, got.Kind, got.Args)
		}
	}
	if len(f.inbox.messages) != 0 {
		t.Fatalf("an accepted action answered at once: %d", len(f.inbox.messages))
	}
}

func TestDesktopRefusalsAreToolResults(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"no action", map[string]any{"x": 1}, "gregale_desktop: action must be"},
		{"an unknown argument", map[string]any{"action": "open", "shell": "x"}, "gregale_desktop: arguments must be"},
		{"no session", map[string]any{"action": "screenshot"}, "gregale_desktop: screenshot needs the session_id"},
		{"a click without a point", map[string]any{"action": "click", "session_id": "sbx-1", "x": 1}, "gregale_desktop: desktop_click needs x and y"},
		{"off the screen", map[string]any{"action": "move", "session_id": "sbx-1", "x": 5000, "y": 1}, "gregale_desktop: x and y must be a pixel"},
		{"a flag as a key", map[string]any{"action": "key", "session_id": "sbx-1", "keys": []string{"--delay"}}, "gregale_desktop: each key"},
		{"a path as an app", map[string]any{"action": "launch", "session_id": "sbx-1", "app": "/bin/sh"}, "gregale_desktop: launch needs app"},
		{"a flag as a target", map[string]any{"action": "open_target", "session_id": "sbx-1", "target": "-x"}, "gregale_desktop: open needs target"},
		{"too much text", map[string]any{"action": "type", "session_id": "sbx-1",
			"text": strings.Repeat("y", api.SandboxDesktopActionTypeMaxChars+1)}, "gregale_desktop: type needs text"},
		{"a long settle", map[string]any{"action": "screenshot", "session_id": "sbx-1", "settle_ms": 9000}, "gregale_desktop: settle_ms must be"},
		{"a tree of the screen", map[string]any{"action": "tree", "session_id": "sbx-1", "scope": "screen"}, "gregale_desktop: scope must be"},
		{"an element without a ref", map[string]any{"action": "element", "session_id": "sbx-1", "element_action": "click"},
			"gregale_desktop: element needs ref"},
		{"a flag as an element action", map[string]any{"action": "element", "session_id": "sbx-1", "ref": 1, "element_action": "--x"},
			"gregale_desktop: element needs element_action"},
		{"another thread's session", map[string]any{"action": "screenshot", "session_id": "sbx-other"}, "gregale_desktop: no desktop session"},
		{"an ended session", map[string]any{"action": "screenshot", "session_id": "sbx-ended"}, "gregale_desktop: the session ended"},
		{"a full session", map[string]any{"action": "screenshot", "session_id": "sbx-full"}, "gregale_desktop: the session ran its"},
		{"a browser session", map[string]any{"action": "screenshot", "session_id": "sbx-browser"}, `gregale_desktop: session "sbx-browser" is a gregale_browser session`},
		{"closing a browser session", map[string]any{"action": "close", "session_id": "sbx-browser"}, `gregale_desktop: session "sbx-browser" is a gregale_browser session`},
	} {
		code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("c%d", i), tc.args), &caller)
		if code != http.StatusOK || len(f.inbox.messages) != i+1 || !strings.HasPrefix(resultText(t, f.inbox.messages[i]), tc.want) {
			got := ""
			if len(f.inbox.messages) == i+1 {
				got = resultText(t, f.inbox.messages[i])
			}
			t.Errorf("%s: invoke = %d, got %q, want a result starting %q", tc.name, code, got, tc.want)
		}
	}
	if len(sessions.actions) != 0 || len(sessions.closed) != 0 {
		t.Fatalf("a refused call acted: %+v, closed %v", sessions.actions, sessions.closed)
	}
	f.h.DesktopOpen = nil
	f.invokeAs(t, desktopInvocation(token, "t-1", "c-off", map[string]any{"action": "open"}), &caller)
	if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.HasPrefix(got, "gregale_desktop: desktops are not on") {
		t.Fatalf("desktops off: %q", got)
	}
}

func TestDesktopActionEndsCarryTheirScreenshot(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	zero, one := 0, 1
	opened := actionEnd("d-1", "sbx-1", "call_1", "desktop_screenshot", 1, &zero, "")
	opened.Args.Screenshot, opened.ScreenshotBytes = true, 40_000
	windows := actionEnd("d-2", "sbx-1", "call_2", "desktop_windows", 2, &zero, "4194\tfirefox.Firefox\tHome\n")
	windows.Args.Screenshot = true
	failed := actionEnd("d-3", "sbx-1", "call_3", "desktop_click", 3, &one, "gregale-desktop: x must be within the 1024-pixel screen; got 1500\n")
	failed.Args.Screenshot = true
	sessions.ends = []agentstore.SandboxActionEnd{opened, windows, failed}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 3 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[0])
	if r["action"] != "open" || r["screenshot_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/1/screenshot" || r["elements"] != nil {
		t.Fatalf("open %v", r)
	}
	r = runResult(t, f.inbox.messages[1])
	if r["action"] != "windows" || !strings.Contains(r["output"].(string), "firefox.Firefox") ||
		!strings.HasPrefix(r["screenshot_error"].(string), "the screenshot was not kept") {
		t.Fatalf("windows %v", r)
	}
	r = runResult(t, f.inbox.messages[2])
	if r["error"] != "x must be within the 1024-pixel screen; got 1500" || r["screenshot_error"] != nil {
		t.Fatalf("failed click %v", r)
	}
}

// TestDesktopScalesALargeScreen: on a 1920x1080 desktop a call's points are
// on the 1280x720 screenshot and are mapped to the screen's, and its result
// serves the screenshot and tree scaled (ADR-20261124075005 amendment 17);
// scale false and a screen that fits keep screen pixels.
func TestDesktopScalesALargeScreen(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	setResolution := func(res string) {
		th := sessions.threads["sbx-1"]
		th.DesktopResolution = res
		sessions.threads["sbx-1"] = th
	}
	setResolution("1920x1080")
	desk := &fakeDesktop{}
	f.h.DesktopOpen = desk.admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	if code := f.invokeAs(t, desktopInvocation(token, "t-1", "open", map[string]any{"action": "open", "resolution": "1920x1080"}), &caller); code != http.StatusOK {
		t.Fatalf("open = %d", code)
	}
	if desk.first.ScaleFrom != "1920x1080" {
		t.Fatalf("open's screenshot is not scaled: %+v", desk.first)
	}
	for i, tc := range []struct {
		args map[string]any
		want agentstore.SandboxActionArgs
	}{
		{map[string]any{"action": "click", "x": 640, "y": 360}, agentstore.SandboxActionArgs{X: intp(960), Y: intp(540), Screenshot: true, ScaleFrom: "1920x1080"}},
		{map[string]any{"action": "drag", "x": 0, "y": 0, "to_x": 1279, "to_y": 719},
			agentstore.SandboxActionArgs{X: intp(0), Y: intp(0), ToX: intp(1919), ToY: intp(1079), Screenshot: true, ScaleFrom: "1920x1080"}},
		{map[string]any{"action": "tree", "screenshot": false}, agentstore.SandboxActionArgs{ScaleFrom: "1920x1080"}},
		{map[string]any{"action": "click", "x": 1700, "y": 10, "scale": false}, agentstore.SandboxActionArgs{X: intp(1700), Y: intp(10), Screenshot: true}},
	} {
		tc.args["session_id"] = "sbx-1"
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("s%d", i), tc.args), &caller); code != http.StatusOK {
			t.Fatalf("%v = %d", tc.args, code)
		}
		if got := sessions.actions[len(sessions.actions)-1].Args; !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%v recorded %+v", tc.args, got)
		}
	}
	n := len(sessions.actions)
	f.invokeAs(t, desktopInvocation(token, "t-1", "off", map[string]any{"action": "click", "session_id": "sbx-1", "x": 1300, "y": 5}), &caller)
	if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.HasPrefix(got, "gregale_desktop: x and y must be pixels on the 1280x720 screenshot") ||
		len(sessions.actions) != n {
		t.Fatalf("a point off the scaled screenshot: %q", got)
	}
	// A screen that fits is not scaled.
	setResolution("1024x768")
	f.invokeAs(t, desktopInvocation(token, "t-1", "fits", map[string]any{"action": "click", "session_id": "sbx-1", "x": 1000, "y": 700}), &caller)
	if got := sessions.actions[len(sessions.actions)-1].Args; *got.X != 1000 || got.ScaleFrom != "" {
		t.Fatalf("a fitting screen's click = %+v", got)
	}

	zero := 0
	shot := actionEnd("d-1", "sbx-1", "call_1", "desktop_click", 2, &zero, "")
	shot.Args.Screenshot, shot.Args.ScaleFrom, shot.ScreenshotBytes = true, "1920x1080", 40_000
	tree := actionEnd("d-2", "sbx-1", "call_2", "desktop_tree", 3, &zero, "screen 1920x1080, 1 elements\n[1] button \"Go\" @960,540 90x30\n")
	tree.Args.ScaleFrom = "1920x1080"
	element := actionEnd("d-3", "sbx-1", "call_3", "desktop_element", 4, &zero, "push button \"Save\": clicked at 1500,900\n")
	element.Args.ScaleFrom = "1920x1080"
	sessions.ends = []agentstore.SandboxActionEnd{shot, tree, element}
	for i := range sessions.ends {
		sessions.ends[i].Call.IssuedAt = f.now
	}
	before := len(f.inbox.messages)
	if settled, err := f.h.DeliverSandboxActions(context.Background()); err != nil || settled != 3 {
		t.Fatalf("deliver = %d, %v", settled, err)
	}
	r := runResult(t, f.inbox.messages[before])
	if r["screenshot_url"] != "https://api.example.test/v1/sandboxes/sbx-1/actions/2/screenshot?fit=1280x720" ||
		r["screen_width"] != float64(1920) || r["screen_height"] != float64(1080) {
		t.Fatalf("scaled click %v", r)
	}
	r = runResult(t, f.inbox.messages[before+1])
	if r["output"] != "screen 1280x720, 1 elements\n[1] button \"Go\" @640,360 60x20" {
		t.Fatalf("scaled tree %v", r)
	}
	r = runResult(t, f.inbox.messages[before+2])
	if r["output"] != "push button \"Save\": clicked at 1000,600" {
		t.Fatalf("scaled element %v", r)
	}
}

// TestDesktopScaleFollowsTheLastScreenshot: a call without scale on a
// session whose last screenshot was full size gives screen pixels; one
// after a scaled screenshot, or before any, is scaled (amendment 17).
func TestDesktopScaleFollowsTheLastScreenshot(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	for i, tc := range []struct {
		lastShot  bool
		scaleFrom string
		x         int
	}{{true, "", 600}, {true, "1920x1080", 900}, {false, "", 900}} {
		th := sessions.threads["sbx-1"]
		th.DesktopResolution, th.LastShot, th.LastShotScaleFrom = "1920x1080", tc.lastShot, tc.scaleFrom
		sessions.threads["sbx-1"] = th
		args := map[string]any{"action": "click", "session_id": "sbx-1", "x": 600, "y": 400}
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", fmt.Sprintf("f%d", i), args), &caller); code != http.StatusOK {
			t.Fatalf("click = %d", code)
		}
		if got := sessions.actions[len(sessions.actions)-1].Args; *got.X != tc.x {
			t.Errorf("last shot %v scaled from %q: x = %d, want %d", tc.lastShot, tc.scaleFrom, *got.X, tc.x)
		}
	}
}

// TestDesktopZoom: zoom answers at once with a crop URL of the session's
// last kept screenshot, its region mapped from that screenshot's pixels to
// the screen's, and records no action (amendment 19).
func TestDesktopZoom(t *testing.T) {
	f, _, sessions := newBrowserFixture(t)
	desktopSessions(sessions)
	f.h.DesktopOpen = (&fakeDesktop{}).admit
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t-1"})
	caller := keyCaller(callbackAccount)
	setKept := func(seq int, scaleFrom string) {
		th := sessions.threads["sbx-1"]
		th.DesktopResolution, th.KeptShotSeq, th.KeptShotScaleFrom, th.LastShotSeq = "1920x1080", seq, scaleFrom, seq
		sessions.threads["sbx-1"] = th
	}
	zoom := func(id string, x, y, w, h int, extra ...any) string {
		t.Helper()
		args := map[string]any{"action": "zoom", "session_id": "sbx-1", "x": x, "y": y, "width": w, "height": h}
		for i := 0; i+1 < len(extra); i += 2 {
			args[extra[i].(string)] = extra[i+1]
		}
		if code := f.invokeAs(t, desktopInvocation(token, "t-1", id, args), &caller); code != http.StatusOK {
			t.Fatalf("zoom = %d", code)
		}
		return resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
	}
	n := len(sessions.actions)
	setKept(0, "")
	if got := zoom("z0", 0, 0, 10, 10); !strings.Contains(got, "has none yet") {
		t.Fatalf("zoom without a screenshot = %q", got)
	}
	setKept(4, "1920x1080")
	if got := zoom("z1", 100, 50, 101, 21); !strings.Contains(got, `"screenshot_url":"https://api.example.test/v1/sandboxes/sbx-1/actions/4/screenshot?crop=150,75,152,32"`) {
		t.Fatalf("scaled zoom = %q", got)
	}
	if got := zoom("z2", 1200, 0, 100, 10); !strings.Contains(got, "wholly on the last screenshot, 1280x720") {
		t.Fatalf("zoom off the scaled screenshot = %q", got)
	}
	// scale false takes screen pixels even after a scaled screenshot.
	if got := zoom("z2s", 1500, 900, 200, 100, "scale", false); !strings.Contains(got, "/actions/4/screenshot?crop=1500,900,200,100") {
		t.Fatalf("zoom with scale false = %q", got)
	}
	// Huge values do not wrap past the bounds check.
	if got := zoom("z2o", 1<<62, 0, 1, 1); !strings.Contains(got, "wholly on the last screenshot") {
		t.Fatalf("zoom at a huge x = %q", got)
	}
	// A later screenshot that was not kept is not replaced by this one.
	th := sessions.threads["sbx-1"]
	th.LastShotSeq = 6
	sessions.threads["sbx-1"] = th
	if got := zoom("z2k", 0, 0, 10, 10); !strings.Contains(got, "last screenshot was not kept") {
		t.Fatalf("zoom after an unkept screenshot = %q", got)
	}
	setKept(5, "")
	if got := zoom("z3", 1800, 1000, 120, 80); !strings.Contains(got, "/actions/5/screenshot?crop=1800,1000,120,80") {
		t.Fatalf("full-size zoom = %q", got)
	}
	if len(sessions.actions) != n {
		t.Fatalf("zoom recorded %d actions", len(sessions.actions)-n)
	}
	args := map[string]any{"action": "zoom", "session_id": "sbx-1", "x": 1, "y": 1}
	f.invokeAs(t, desktopInvocation(token, "t-1", "z4", args), &caller)
	if got := resultText(t, f.inbox.messages[len(f.inbox.messages)-1]); !strings.Contains(got, "zoom needs x, y, width and height") {
		t.Fatalf("zoom without a size = %q", got)
	}
}
