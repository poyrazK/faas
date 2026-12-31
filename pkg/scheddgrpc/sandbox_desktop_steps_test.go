package scheddgrpc

// adr: 20261124075005 amendment 23 — schedd relays a desktop_steps action's
// steps to vmmd as agentd sent them, each with its own fields; a step's own
// steps are dropped, as vmmd refuses them.

import (
	"testing"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
)

func TestDesktopStepsRelay(t *testing.T) {
	got := desktopActionFromProto(&scheddpb.SandboxRunDesktopAction{SettleMs: 300, Steps: []*scheddpb.SandboxRunDesktopStep{
		{Kind: "desktop_click", Desktop: &scheddpb.SandboxRunDesktopAction{X: 5, Y: 6, HasPoint: true, Button: "right", Triple: true}},
		{Kind: "desktop_type", Text: "hi", Desktop: &scheddpb.SandboxRunDesktopAction{}},
		{Kind: "desktop_scroll", Direction: "up", Desktop: &scheddpb.SandboxRunDesktopAction{Amount: 2}},
		{Kind: "desktop_click", Desktop: &scheddpb.SandboxRunDesktopAction{Steps: []*scheddpb.SandboxRunDesktopStep{{Kind: "desktop_click"}}}},
		{Kind: "desktop_wait", Desktop: &scheddpb.SandboxRunDesktopAction{SettleMs: 3000, UntilQuiet: true}},
	}})
	if got.SettleMS != 300 || len(got.Steps) != 5 {
		t.Fatalf("relayed %+v", got)
	}
	click, typed, scroll, nested := got.Steps[0], got.Steps[1], got.Steps[2], got.Steps[3]
	if click.Kind != "desktop_click" || click.Desktop == nil || click.Desktop.X != 5 || !click.Desktop.HasPoint || click.Desktop.Button != "right" ||
		!click.Desktop.Triple || typed.Text != "hi" || scroll.Direction != "up" || scroll.Desktop.Amount != 2 {
		t.Fatalf("steps %+v %+v %+v", click, typed, scroll)
	}
	if wait := got.Steps[4].Desktop; wait == nil || wait.SettleMS != 3000 || !wait.UntilQuiet {
		t.Fatalf("wait step %+v", wait)
	}
	if nested.Desktop != nil {
		t.Fatalf("a step's own steps were relayed: %+v", nested.Desktop)
	}
}
