// adr: 20261124075005 amendments 4 and 9 — a desktop session runs each desktop_
// action as one gregale-desktop act command, built from validated fields
// with every value a single argv entry, and keeps the screenshot where
// vmmd reads an action's; desktop and browser kinds run only in their own
// kind of session.

package vmmdgrpc_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

const desktopActionID = "0b9d6f7e-0f4e-4b9a-9d55-6f1d3c2a1b00"

func desktopWake() fcvm.SandboxWakeRequest {
	return fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb,
		BaseKey: storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")}
}

func desktopAction(kind, text, direction string, d *vmmdpb.RunSandboxDesktopAction) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, Text: text, Direction: direction, TimeoutMs: 30_000,
		MaxOutputBytes: 4096, MaxChars: 1, Screenshot: true, Desktop: d}
}

func TestDesktopActionCommands(t *testing.T) {
	head := []string{"gregale-desktop", "act", "--settle-ms", "500", "--screenshot", "/workspace/.gregale-screenshot-" + desktopActionID + ".jpg"}
	for _, tc := range []struct {
		name  string
		a     *vmmdpb.RunSandboxAction
		inner []string
	}{
		{"screenshot", desktopAction("desktop_screenshot", "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}), nil},
		{"click", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 0, Y: 7, HasPoint: true, SettleMs: 500}),
			[]string{"click", "0", "7", "--button", "left"}},
		{"double right click", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 3, Y: 4, HasPoint: true, Button: "right",
			Double: true, SettleMs: 500}), []string{"click", "3", "4", "--button", "right", "--double"}},
		{"triple click", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 3, Y: 4, HasPoint: true, Button: "left",
			Double: true, Triple: true, SettleMs: 500}), []string{"click", "3", "4", "--button", "left", "--triple"}},
		{"drag", desktopAction("desktop_drag", "", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 2, HasPoint: true, ToX: 30, ToY: 40, SettleMs: 500}),
			[]string{"drag", "1", "2", "30", "40"}},
		{"mouse down", desktopAction("desktop_mouse_down", "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"down", "--button", "left"}},
		{"mouse up at", desktopAction("desktop_mouse_up", "", "", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true, Button: "right", SettleMs: 500}),
			[]string{"up", "--button", "right"}},
		{"scroll at", desktopAction("desktop_scroll", "", "down", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true, SettleMs: 500}),
			[]string{"scroll", "down", "3", "--at", "5", "6"}},
		{"type a flag", desktopAction("desktop_type", "--help; rm -rf /", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"type", "--", "--help; rm -rf /"}},
		{"keys", desktopAction("desktop_key", "", "", &vmmdpb.RunSandboxDesktopAction{Keys: []string{"ctrl+l", "Return"}, SettleMs: 500}),
			[]string{"key", "--", "ctrl+l", "Return"}},
		{"launch", desktopAction("desktop_launch", "", "", &vmmdpb.RunSandboxDesktopAction{App: "firefox", AppArgs: []string{"-new-tab", "https://e.com"},
			SettleMs: 500}), []string{"launch", "firefox", "--", "-new-tab", "https://e.com"}},
		{"open", desktopAction("desktop_open", "", "", &vmmdpb.RunSandboxDesktopAction{Target: "/workspace/a.pdf", SettleMs: 500}),
			[]string{"open", "/workspace/a.pdf"}},
		{"choose file", desktopAction("desktop_choose_file", "", "", &vmmdpb.RunSandboxDesktopAction{Target: "-a b.pdf", SettleMs: 500}),
			[]string{"choose-file", "--", "-a b.pdf"}},
		{"request help", desktopAction("desktop_request_help", "sign_in", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"request-help"}},
		{"type secret", desktopAction("desktop_type_secret", "acme-2fa", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"type-secret", "--name", "acme-2fa"}},
		{"windows", desktopAction("desktop_windows", "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}), []string{"windows"}},
		{"tree", desktopAction("desktop_tree", "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"tree", "--scope", "window"}},
		{"tree of an app", desktopAction("desktop_tree", "", "", &vmmdpb.RunSandboxDesktopAction{Scope: "all", App: "chromium", SettleMs: 500}),
			[]string{"tree", "--scope", "all", "--app", "chromium"}},
		{"element press", desktopAction("desktop_element", "", "", &vmmdpb.RunSandboxDesktopAction{Ref: 12, ElementAction: "expand or contract",
			SettleMs: 500}), []string{"element", "12", "expand or contract"}},
		{"element set_text", desktopAction("desktop_element", "--help; rm -rf /", "", &vmmdpb.RunSandboxDesktopAction{Ref: 3,
			ElementAction: "set_text", SettleMs: 500}), []string{"element", "3", "set_text", "--", "--help; rm -rf /"}},
		{"find text", desktopAction("desktop_find_text", "--help Save", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"find-text", "--", "--help Save"}},
		{"click text", desktopAction("desktop_click", "Save", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 500}),
			[]string{"click-text", "--button", "left", "--", "Save"}},
		{"double right click text", desktopAction("desktop_click", "OK", "", &vmmdpb.RunSandboxDesktopAction{Button: "right", Double: true, SettleMs: 500}),
			[]string{"click-text", "--button", "right", "--double", "--", "OK"}},
		{"click a point, not text", desktopAction("desktop_click", "OK", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 2, HasPoint: true, SettleMs: 500}),
			[]string{"click", "1", "2", "--button", "left"}},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, desktopWake())
		want := slices.Clone(head)
		if tc.inner != nil {
			want = append(append(want, "--"), tc.inner...)
		}
		if problem != "" || !slices.Equal(argv, want) {
			t.Errorf("%s: argv %q, problem %q; want %q", tc.name, argv, problem, want)
		}
	}
}

// A mouse_down or mouse_up at a point moves there in a command of its own
// first, which a desktop on any image takes; down|up --at is newer
// (ADR-20261124075005 amendment 22).
func TestDesktopPointerMoveBeforeAPress(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"down at", desktopAction("desktop_mouse_down", "", "", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true}),
			[]string{"gregale-desktop", "move", "5", "6"}},
		{"up at", desktopAction("desktop_mouse_up", "", "", &vmmdpb.RunSandboxDesktopAction{X: 0, Y: 799, HasPoint: true}),
			[]string{"gregale-desktop", "move", "0", "799"}},
		{"down where the pointer is", desktopAction("desktop_mouse_down", "", "", &vmmdpb.RunSandboxDesktopAction{}), nil},
		{"click", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true}), nil},
	} {
		if got := vmmdgrpc.DesktopPointerMove(tc.a); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if _, problem := vmmdgrpc.SessionActionCommand(desktopAction("desktop_mouse_up", "", "",
		&vmmdpb.RunSandboxDesktopAction{X: 1920, Y: 1, HasPoint: true}), desktopWake()); !strings.Contains(problem, "on the screen") {
		t.Errorf("an off-screen release: problem %q", problem)
	}
}

// The move and the press share the action's timeout: the press gets what
// the move left, and a move that fails or uses it all ends the action.
func TestDesktopPointerMoveSharesTheTimeout(t *testing.T) {
	down := desktopAction("desktop_mouse_down", "", "", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true})
	var ran [][]string
	left, done := vmmdgrpc.RunDesktopPointerMove(t.Context(), func(argv []string, _ time.Duration) (fcvm.SandboxTaskResult, error) {
		ran = append(ran, argv)
		time.Sleep(20 * time.Millisecond)
		return fcvm.SandboxTaskResult{}, nil
	}, down, time.Second)
	if done != nil || left > time.Second-20*time.Millisecond || left <= 0 || len(ran) != 1 || ran[0][1] != "move" {
		t.Fatalf("left %s, done %+v, ran %q", left, done, ran)
	}
	_, done = vmmdgrpc.RunDesktopPointerMove(t.Context(), func([]string, time.Duration) (fcvm.SandboxTaskResult, error) {
		return fcvm.SandboxTaskResult{ExitCode: 1, Output: []byte("no display")}, nil
	}, down, time.Second)
	if got := done.GetActionDone(); got.GetExitCode() != 1 || string(got.GetOutput()) != "no display" {
		t.Fatalf("failed move = %+v", done)
	}
	_, done = vmmdgrpc.RunDesktopPointerMove(t.Context(), func([]string, time.Duration) (fcvm.SandboxTaskResult, error) {
		time.Sleep(15 * time.Millisecond)
		return fcvm.SandboxTaskResult{}, nil
	}, down, 10*time.Millisecond)
	if !done.GetActionDone().GetTimedOut() {
		t.Fatalf("a move that used the whole timeout = %+v", done)
	}
	click := desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 5, Y: 6, HasPoint: true})
	if left, done := vmmdgrpc.RunDesktopPointerMove(t.Context(), nil, click, time.Second); left != time.Second || done != nil {
		t.Fatalf("a click: left %s, done %+v", left, done)
	}
}

func TestDesktopActionRefusals(t *testing.T) {
	browser := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true, BaseKey: "base/runner-agent-amd64.ext4"}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		wake fcvm.SandboxWakeRequest
		want string
	}{
		{"desktop kind in a browser", desktopAction("desktop_screenshot", "", "", &vmmdpb.RunSandboxDesktopAction{}), browser, "takes no desktop_screenshot"},
		{"browser kind on a desktop", &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: "snapshot", TimeoutMs: 1000, MaxOutputBytes: 1, MaxChars: 1},
			desktopWake(), "no browser actions"},
		{"no fields", desktopAction("desktop_screenshot", "", "", nil), desktopWake(), "desktop fields"},
		{"long settle", desktopAction("desktop_screenshot", "", "", &vmmdpb.RunSandboxDesktopAction{SettleMs: 5001}), desktopWake(), "settle_ms"},
		{"off screen", desktopAction("desktop_move", "", "", &vmmdpb.RunSandboxDesktopAction{X: 1920, Y: 1, HasPoint: true}), desktopWake(), "on the screen"},
		{"no point", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "needs x and y"},
		{"bad button", desktopAction("desktop_mouse_down", "", "", &vmmdpb.RunSandboxDesktopAction{Button: "side"}), desktopWake(), "button"},
		{"key flag", desktopAction("desktop_key", "", "", &vmmdpb.RunSandboxDesktopAction{Keys: []string{"--sync"}}), desktopWake(), "key name"},
		{"app path", desktopAction("desktop_launch", "", "", &vmmdpb.RunSandboxDesktopAction{App: "/bin/sh"}), desktopWake(), "program name"},
		{"target flag", desktopAction("desktop_open", "", "", &vmmdpb.RunSandboxDesktopAction{Target: "-x"}), desktopWake(), "target"},
		{"long text", desktopAction("desktop_type", strings.Repeat("a", api.SandboxDesktopActionTypeMaxChars+1), "",
			&vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "text"},
		{"tree scope", desktopAction("desktop_tree", "", "", &vmmdpb.RunSandboxDesktopAction{Scope: "screen"}), desktopWake(), "scope"},
		{"tree app", desktopAction("desktop_tree", "", "", &vmmdpb.RunSandboxDesktopAction{App: "-x"}), desktopWake(), "program name"},
		{"no ref", desktopAction("desktop_element", "", "", &vmmdpb.RunSandboxDesktopAction{ElementAction: "click"}), desktopWake(), "ref"},
		{"ref past the tree", desktopAction("desktop_element", "", "", &vmmdpb.RunSandboxDesktopAction{Ref: int32(api.SandboxDesktopTreeMaxElements + 1),
			ElementAction: "click"}), desktopWake(), "ref"},
		{"element action flag", desktopAction("desktop_element", "", "", &vmmdpb.RunSandboxDesktopAction{Ref: 1, ElementAction: "--x"}),
			desktopWake(), "element_action"},
		{"text for click", desktopAction("desktop_element", "x", "", &vmmdpb.RunSandboxDesktopAction{Ref: 1, ElementAction: "click"}),
			desktopWake(), "only set_text"},
		{"find no text", desktopAction("desktop_find_text", "", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "text"},
		{"find two lines", desktopAction("desktop_find_text", "a\nb", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "text"},
		{"find long text", desktopAction("desktop_find_text", strings.Repeat("a", api.SandboxDesktopFindTextMaxChars+1), "",
			&vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "text"},
		{"click two lines", desktopAction("desktop_click", "a\nb", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "text"},
		{"choose no file", desktopAction("desktop_choose_file", "", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "target"},
		{"choose two lines", desktopAction("desktop_choose_file", "", "", &vmmdpb.RunSandboxDesktopAction{Target: "a\nb"}), desktopWake(), "target"},
		{"help in free text", desktopAction("desktop_request_help", "please email me at x@y", "", &vmmdpb.RunSandboxDesktopAction{}),
			desktopWake(), "reason must be one of"},
		{"secret by flag", desktopAction("desktop_type_secret", "--site", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "typed credential"},
		{"unknown", desktopAction("desktop_exec", "", "", &vmmdpb.RunSandboxDesktopAction{}), desktopWake(), "no browser actions"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, tc.wake); !strings.Contains(problem, tc.want) {
			t.Errorf("%s: argv %q, problem %q; want %q", tc.name, argv, problem, tc.want)
		}
	}
}

// Reading the screen's text (amendment 25) runs within
// SandboxDesktopTextTimeoutSec; a click at a point keeps the plan's time.
func TestDesktopTextActionTimeout(t *testing.T) {
	long := int64(api.SandboxDesktopTextTimeoutSec) * 1000
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		ok   bool
	}{
		{"find text", desktopAction("desktop_find_text", "Save", "", &vmmdpb.RunSandboxDesktopAction{}), true},
		{"click text", desktopAction("desktop_click", "Save", "", &vmmdpb.RunSandboxDesktopAction{}), true},
		{"click a point", desktopAction("desktop_click", "", "", &vmmdpb.RunSandboxDesktopAction{X: 1, Y: 2, HasPoint: true}), false},
	} {
		tc.a.TimeoutMs = long
		_, problem := vmmdgrpc.SessionActionCommand(tc.a, desktopWake())
		if tc.ok != (problem == "") {
			t.Errorf("%s with %d ms: problem %q", tc.name, long, problem)
		}
		tc.a.TimeoutMs = long + 1
		if _, problem := vmmdgrpc.SessionActionCommand(tc.a, desktopWake()); !strings.Contains(problem, "timeout_ms") {
			t.Errorf("%s past the text time: problem %q", tc.name, problem)
		}
	}
}
