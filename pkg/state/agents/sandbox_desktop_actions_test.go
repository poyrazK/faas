// adr: 20261124075005 amendment 4 — a gregale_desktop session opens with a
// screenshot as its first action, records its mouse and keyboard actions
// as desktop_ kinds with their fields, and the table refuses any other
// kind; ValidateDesktopAction applies vmmd's rules up front.
package agents_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestDesktopSessions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const endpoint = "66666666-6666-6666-6666-666666666666"
	if _, err := pool.Exec(ctx, `INSERT INTO managed_realtime_endpoints VALUES ($1)`, endpoint); err != nil {
		t.Fatal(err)
	}
	call := agents.SandboxTaskCall{EndpointID: endpoint, ThreadID: "thread-d", ToolCallID: "call_open", IssuedAt: time.Now().UTC()}
	desktop := sandboxAdmission(agents.SandboxAdmission{Preset: api.SandboxPresetDesktop, RAMMB: 2048, NetworkMode: "web",
		DesktopResolution: "1280x800"})
	if _, _, err := s.CreateDesktopSession(ctx, sandboxAdmission(agents.SandboxAdmission{}), agents.SandboxActionArgs{}, call); err == nil {
		t.Fatal("a session that is not a desktop opened as one")
	}
	sb, existing, err := s.CreateDesktopSession(ctx, desktop, agents.SandboxActionArgs{Screenshot: true}, call)
	if err != nil || existing {
		t.Fatalf("open = %+v, %v, %v", sb, existing, err)
	}
	if again, existing, err := s.CreateDesktopSession(ctx, desktop, agents.SandboxActionArgs{Screenshot: true}, call); err != nil || !existing || again.ID != sb.ID {
		t.Fatalf("a retried open = %+v, %v, %v", again, existing, err)
	}
	if th, err := s.BrowserSessionThread(ctx, account, sb.ID); err != nil || th.ThreadID != "thread-d" || th.Actions != 1 || !th.Desktop {
		t.Fatalf("thread = %+v, %v", th, err)
	}
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5))
	if err != nil || !found || claim.ID != sb.ID || claim.DesktopResolution != "1280x800" {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	next, err := s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Kind != "desktop_screenshot" || !next[0].Args.Screenshot {
		t.Fatalf("first = %+v, %v", next, err)
	}
	code := 0
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start = %v, %v", ok, err)
	}
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, nil, agents.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	x, y := 0, 799
	click := agents.SandboxActionArgs{X: &x, Y: &y, Button: "right", Double: true, Screenshot: true}
	call.ToolCallID = "call_click"
	if _, _, err := s.CreateSandboxAction(ctx, account, sb.ID, "desktop_click", click, call); err != nil {
		t.Fatal(err)
	}
	next, err = s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Kind != "desktop_click" || next[0].Args.X == nil || *next[0].Args.X != 0 ||
		*next[0].Args.Y != 799 || next[0].Args.Button != "right" || !next[0].Args.Double {
		t.Fatalf("click = %+v, %v", next, err)
	}
	// Amendment 23: a steps action keeps its steps in order.
	steps := agents.SandboxActionArgs{Screenshot: true, Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", X: &x, Y: &y},
		{Kind: "desktop_type", Text: "hi"}}}
	call.ToolCallID = "call_steps"
	if _, _, err := s.CreateSandboxAction(ctx, account, sb.ID, api.SandboxDesktopActionSteps, steps, call); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.StartSandboxAction(ctx, next[0].ID, "tok"); err != nil || !ok {
		t.Fatalf("start click = %v, %v", ok, err)
	}
	if err := s.FinishSandboxAction(ctx, next[0].ID, "tok", &code, nil, agents.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	next, err = s.NextSandboxActions(ctx, []string{sb.ID})
	if err != nil || len(next) != 1 || next[0].Kind != api.SandboxDesktopActionSteps || len(next[0].Args.Steps) != 2 ||
		next[0].Args.Steps[0].Kind != "desktop_click" || *next[0].Args.Steps[0].Y != 799 || next[0].Args.Steps[1].Text != "hi" {
		t.Fatalf("steps = %+v, %v", next, err)
	}
	call.ToolCallID = "call_bad"
	if _, _, err := s.CreateSandboxAction(ctx, account, sb.ID, "desktop_shell", agents.SandboxActionArgs{}, call); err == nil {
		t.Fatal("the table took a kind it does not know")
	}
}

func TestValidateDesktopAction(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, tc := range []struct {
		kind string
		args agents.SandboxActionArgs
		want string
	}{
		{"desktop_screenshot", agents.SandboxActionArgs{}, ""},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", X: n(1), Y: n(2)},
			{Kind: "desktop_key", Keys: []string{"Return"}}}}, ""},
		{"desktop_steps", agents.SandboxActionArgs{}, "1 to 10 steps"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: make([]agents.SandboxDesktopStep, 11)}, "1 to 10 steps"},
		{"desktop_steps", agents.SandboxActionArgs{X: n(1), Steps: []agents.SandboxDesktopStep{{Kind: "desktop_move", X: n(1), Y: n(1)}}}, "in its step"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_tree"}}}, "step 1: kind must be"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_steps"}}}, "step 1: kind must be"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_wait", WaitMS: -1}}}, "step 1: wait_ms must be"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_wait", WaitMS: 20_000},
			{Kind: "desktop_wait", WaitMS: 20_000}}}, "steps wait at most"},
		{"desktop_wait", agents.SandboxActionArgs{}, "kind must be one of"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_key", Keys: []string{"Tab"}},
			{Kind: "desktop_click", X: n(1)}}}, "step 2: desktop_click needs x and y"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_type", Text: strings.Repeat("a", 600)},
			{Kind: "desktop_type", Text: strings.Repeat("b", 600)}}}, "together"},
		{"desktop_click", agents.SandboxActionArgs{X: n(0), Y: n(0)}, ""},
		{"desktop_click", agents.SandboxActionArgs{X: n(1)}, "needs x and y"},
		{"desktop_click", agents.SandboxActionArgs{Text: "Save as"}, ""},
		{"desktop_click", agents.SandboxActionArgs{Text: "Save", X: n(1), Y: n(2)}, "not both"},
		{"desktop_click", agents.SandboxActionArgs{Text: "a\nb"}, "one line"},
		{"desktop_find_text", agents.SandboxActionArgs{Text: "Save as"}, ""},
		{"desktop_find_text", agents.SandboxActionArgs{Text: strings.Repeat("é", api.SandboxDesktopFindTextMaxChars)}, ""},
		{"desktop_find_text", agents.SandboxActionArgs{Text: strings.Repeat("é", api.SandboxDesktopFindTextMaxChars+1)}, "one line"},
		{"desktop_find_text", agents.SandboxActionArgs{}, "one line"},
		{"desktop_find_text", agents.SandboxActionArgs{Text: "a\tb"}, "one line"},
		{"desktop_choose_file", agents.SandboxActionArgs{Target: "~/Documents/receipt 1.pdf"}, ""},
		{"desktop_choose_file", agents.SandboxActionArgs{Target: "-x.pdf"}, ""},
		{"desktop_choose_file", agents.SandboxActionArgs{}, "choose_file needs target"},
		{"desktop_choose_file", agents.SandboxActionArgs{Target: "a\nb"}, "choose_file needs target"},
		{"desktop_choose_file", agents.SandboxActionArgs{Target: strings.Repeat("a", api.SandboxDesktopTargetMaxBytes+1)}, "choose_file needs target"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", X: n(1), Y: n(2)},
			{Kind: "desktop_choose_file", Target: "~/a.pdf"}}}, ""},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", Text: strings.Repeat("a", 200)},
			{Kind: "desktop_type", Text: strings.Repeat("b", 1000)}}}, ""},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_find_text", Text: "a"}}}, "step 1: kind must be"},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", Text: "a"},
			{Kind: "desktop_click", Text: "b"}, {Kind: "desktop_click", X: n(1), Y: n(2)}}}, ""},
		{"desktop_steps", agents.SandboxActionArgs{Steps: []agents.SandboxDesktopStep{{Kind: "desktop_click", Text: "a"},
			{Kind: "desktop_click", Text: "b"}, {Kind: "desktop_click", Text: "c"}}}, "click by text at most 2 times"},
		{"desktop_move", agents.SandboxActionArgs{X: n(1920), Y: n(0)}, "must be a pixel"},
		{"desktop_drag", agents.SandboxActionArgs{X: n(1), Y: n(1)}, "needs to_x and to_y"},
		{"desktop_mouse_down", agents.SandboxActionArgs{Button: "side"}, "button must be"},
		{"desktop_mouse_down", agents.SandboxActionArgs{X: n(5), Y: n(6)}, ""},
		{"desktop_mouse_up", agents.SandboxActionArgs{Y: n(6)}, "both x and y"},
		{"desktop_mouse_up", agents.SandboxActionArgs{X: n(1920), Y: n(6)}, "must be a pixel"},
		{"desktop_scroll", agents.SandboxActionArgs{Direction: "left", Amount: 50}, ""},
		{"desktop_scroll", agents.SandboxActionArgs{Direction: "in"}, "direction"},
		{"desktop_scroll", agents.SandboxActionArgs{Direction: "up", X: n(1)}, "both x and y"},
		{"desktop_type", agents.SandboxActionArgs{Text: strings.Repeat("é", api.SandboxDesktopActionTypeMaxChars)}, ""},
		{"desktop_type", agents.SandboxActionArgs{Text: strings.Repeat("é", api.SandboxDesktopActionTypeMaxChars+1)}, "type needs text"},
		{"desktop_type", agents.SandboxActionArgs{Text: "a\x00b"}, "type needs text"},
		{"desktop_key", agents.SandboxActionArgs{Keys: []string{"ctrl+shift+t", "Return"}}, ""},
		{"desktop_key", agents.SandboxActionArgs{Keys: []string{"ctrl+"}}, "each key"},
		{"desktop_launch", agents.SandboxActionArgs{App: "xfce4-terminal", AppArgs: []string{"--hold"}}, ""},
		{"desktop_launch", agents.SandboxActionArgs{App: "../sh"}, "launch needs app"},
		{"desktop_open", agents.SandboxActionArgs{Target: "https://example.com"}, ""},
		{"desktop_open", agents.SandboxActionArgs{Target: "--help"}, "open needs target"},
		{"desktop_windows", agents.SandboxActionArgs{SettleMS: n(5001)}, "settle_ms"},
		{"desktop_tree", agents.SandboxActionArgs{}, ""},
		{"desktop_tree", agents.SandboxActionArgs{Scope: "all", App: "chromium"}, ""},
		{"desktop_tree", agents.SandboxActionArgs{Scope: "screen"}, "scope must be"},
		{"desktop_tree", agents.SandboxActionArgs{App: "a b"}, "app must be"},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "click"}, ""},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "expand or contract"}, ""},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "set_text", Text: "Ada"}, ""},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "set_text"}, ""},
		{"desktop_element", agents.SandboxActionArgs{ElementAction: "click"}, "needs ref"},
		{"desktop_element", agents.SandboxActionArgs{Ref: api.SandboxDesktopTreeMaxElements + 1, ElementAction: "click"}, "needs ref"},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "do;rm"}, "element_action"},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "click", Text: "x"}, "only set_text"},
		{"desktop_element", agents.SandboxActionArgs{Ref: 3, ElementAction: "set_text",
			Text: strings.Repeat("é", api.SandboxDesktopActionTypeMaxChars+1)}, "at most"},
		{"desktop_exec", agents.SandboxActionArgs{}, "kind must be"},
	} {
		got := agents.ValidateDesktopAction(tc.kind, tc.args)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("%s %+v = %q, want %q", tc.kind, tc.args, got, tc.want)
		}
	}
}
