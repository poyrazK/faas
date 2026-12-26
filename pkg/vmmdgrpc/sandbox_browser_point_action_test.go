// adr: 20261223230500 §2 — a browser session takes the desktop kinds that
// act at a point or on the focus, as gregale-browser's own; any other
// desktop kind stays refused.

package vmmdgrpc_test

import (
	"slices"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestBrowserPointActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	at := func(d *vmmdpb.RunSandboxDesktopAction) *vmmdpb.RunSandboxDesktopAction {
		d.X, d.Y, d.HasPoint = 10, 20, true
		return d
	}
	type desktop = vmmdpb.RunSandboxDesktopAction
	for name, tc := range map[string]struct {
		a    *vmmdpb.RunSandboxAction
		want []string // nil is refused
	}{
		"click":        {&vmmdpb.RunSandboxAction{Kind: "desktop_click", Desktop: at(&desktop{})}, []string{"click_at", "--at", "10,20"}},
		"double right": {&vmmdpb.RunSandboxAction{Kind: "desktop_click", Desktop: at(&desktop{Button: "right", Double: true})}, []string{"click_at", "--at", "10,20", "--button", "right", "--clicks", "2"}},
		"click with a dialog": {&vmmdpb.RunSandboxAction{Kind: "desktop_click", Desktop: at(&desktop{}), Dialog: &vmmdpb.RunSandboxDialogAnswer{Accept: true}},
			[]string{"click_at", "--at", "10,20", "--dialog", "accept"}},
		"move":   {&vmmdpb.RunSandboxAction{Kind: "desktop_move", Desktop: at(&desktop{})}, []string{"move_to", "--at", "10,20"}},
		"drag":   {&vmmdpb.RunSandboxAction{Kind: "desktop_drag", Desktop: at(&desktop{ToX: 30, ToY: 40})}, []string{"drag_to", "--at", "10,20", "--to-at", "30,40"}},
		"press":  {&vmmdpb.RunSandboxAction{Kind: "desktop_mouse_down", Desktop: &desktop{}}, []string{"mouse_down"}},
		"scroll": {&vmmdpb.RunSandboxAction{Kind: "desktop_scroll", Direction: "left", Desktop: at(&desktop{Amount: 5})}, []string{"scroll_at", "--direction", "left", "--amount", "5", "--at", "10,20"}},
		"type":   {&vmmdpb.RunSandboxAction{Kind: "desktop_type", Text: "--dialog accept", Desktop: &desktop{}}, []string{"type_text", "--", "--dialog accept"}},
		"keys":   {&vmmdpb.RunSandboxAction{Kind: "desktop_key", Desktop: &desktop{Keys: []string{"ctrl+a", "Return"}}}, []string{"keys", "--", "ctrl+a", "Return"}},

		"a click by text":       {a: &vmmdpb.RunSandboxAction{Kind: "desktop_click", Text: "Save", Desktop: &desktop{}}},
		"a bad chord":           {a: &vmmdpb.RunSandboxAction{Kind: "desktop_key", Desktop: &desktop{Keys: []string{"a; rm"}}}},
		"a desktop screenshot":  {a: &vmmdpb.RunSandboxAction{Kind: "desktop_screenshot", Desktop: &desktop{}}},
		"a launch":              {a: &vmmdpb.RunSandboxAction{Kind: "desktop_launch", Desktop: &desktop{App: "chromium"}}},
		"a desktop type_secret": {a: &vmmdpb.RunSandboxAction{Kind: api.SandboxDesktopActionTypeSecret, Text: "acme", Desktop: &desktop{}}},
	} {
		tc.a.ActionId, tc.a.TimeoutMs, tc.a.MaxOutputBytes, tc.a.MaxChars = desktopActionID, 30_000, 4096, 4000
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if tc.want == nil {
			if problem == "" {
				t.Errorf("%s ran %q", name, argv)
			}
			continue
		}
		want := append([]string{"gregale-browser", "act", tc.want[0], "--max-chars", "1", "--timeout", "30"}, tc.want[1:]...)
		if problem != "" || !slices.Equal(argv, want) {
			t.Errorf("%s = %q %q, want %q", name, argv, problem, want)
		}
	}
	plain := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb}
	if _, problem := vmmdgrpc.SessionActionCommand(&vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: "desktop_click", Desktop: at(&desktop{}),
		TimeoutMs: 30_000, MaxOutputBytes: 4096}, plain); problem == "" {
		t.Error("a session with neither a browser nor a desktop took a click")
	}
}
