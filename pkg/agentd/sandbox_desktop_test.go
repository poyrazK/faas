package agentd

// adr: 20261124075005 §2 — a desktop session's start and ready commands are
// agentd's constants at the session's resolution, and only a session that
// boots the desktop base (amendment 2) with a well-formed resolution gets
// them.

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestDesktopCommands(t *testing.T) {
	for _, tc := range []struct {
		name  string
		claim agentstore.SandboxClaim
		start string
		ok    bool
	}{
		{"desktop", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, DesktopResolution: "1280x800"},
			"gregale-desktop start --resolution 1280x800", true},
		{"no resolution", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop}, "", false},
		{"another preset", agentstore.SandboxClaim{Preset: api.SandboxPresetUbuntu, DesktopResolution: "1280x800"}, "", false},
		{"an image", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, ImageKey: "jobs/j.ext4", DesktopResolution: "1280x800"}, "", false},
		{"shell text", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, DesktopResolution: "1280x800; reboot"}, "", false},
		// adr: 20261204171327 §4 — the session's timezone and language.
		{"locale", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, DesktopResolution: "1280x800",
			Locale: agentstore.SessionLocale{Locale: "de-DE", Timezone: "Europe/Berlin"}},
			"TZ=Europe/Berlin LANG=de_DE.UTF-8 LANGUAGE=de_DE gregale-desktop start --resolution 1280x800", true},
		{"bad locale", agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, DesktopResolution: "1280x800",
			Locale: agentstore.SessionLocale{Timezone: "$(reboot)"}},
			"gregale-desktop start --resolution 1280x800", true},
	} {
		start, ready, timeout, ok := desktopCommands(tc.claim)
		if ok != tc.ok || start != tc.start {
			t.Errorf("%s: start %q ok %v, want %q %v", tc.name, start, ok, tc.start, tc.ok)
			continue
		}
		if ok && (ready != "gregale-desktop wait" || timeout != time.Duration(api.SandboxDesktopReadyTimeoutSec)*time.Second) {
			t.Errorf("%s: ready %q within %s", tc.name, ready, timeout)
		}
	}
}

// adr: 20261124075005 amendment 4 — a desktop session takes actions like a
// browser does, and a desktop action travels with its fields: its point
// only when it has one, its settle wait defaulted.
func TestDesktopActionFrames(t *testing.T) {
	desktop := agentstore.SandboxClaim{Preset: api.SandboxPresetDesktop, DesktopResolution: "1024x768"}
	if !takesActions(desktop) || !takesActions(agentstore.SandboxClaim{Browser: true}) || !takesActions(agentstore.SandboxClaim{Exec: true}) {
		t.Fatal("takesActions")
	}
	// A plain session no tool opened is not polled for actions.
	if takesActions(agentstore.SandboxClaim{}) {
		t.Fatal("plain session takes actions")
	}
	if takesActions(agentstore.SandboxClaim{Browser: true, Task: &agentstore.SandboxTask{}}) {
		t.Fatal("a task session takes actions")
	}
	if desktopActionFrame(agentstore.SandboxAction{Kind: "click"}) != nil {
		t.Fatal("a browser action carries desktop fields")
	}
	x, y, settle := 0, 9, 0
	d := desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_click", Args: agentstore.SandboxActionArgs{X: &x, Y: &y, Button: "right", SettleMS: &settle}})
	if d == nil || !d.GetHasPoint() || d.GetX() != 0 || d.GetY() != 9 || d.GetButton() != "right" || d.GetSettleMs() != 0 {
		t.Fatalf("click frame = %+v", d)
	}
	d = desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_scroll", Args: agentstore.SandboxActionArgs{Direction: "down", Amount: 4}})
	if d.GetHasPoint() || d.GetAmount() != 4 || int(d.GetSettleMs()) != api.SandboxDesktopSettleDefaultMS {
		t.Fatalf("scroll frame = %+v", d)
	}
	d = desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_element", Args: agentstore.SandboxActionArgs{Ref: 7, ElementAction: "set_text", Text: "x"}})
	if d.GetRef() != 7 || d.GetElementAction() != "set_text" {
		t.Fatalf("element frame = %+v", d)
	}
	d = desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_tree", Args: agentstore.SandboxActionArgs{Scope: "all", App: "chromium"}})
	if d.GetScope() != "all" || d.GetApp() != "chromium" || d.GetSettleMs() != 0 {
		t.Fatalf("tree frame = %+v", d)
	}
	// An action that changes nothing waits for nothing unless asked
	// (ADR-20261124075005 amendment 15).
	if d = desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_screenshot"}); d.GetSettleMs() != 0 {
		t.Fatalf("screenshot frame = %+v", d)
	}
	settle = 300
	if d = desktopActionFrame(agentstore.SandboxAction{Kind: "desktop_screenshot", Args: agentstore.SandboxActionArgs{SettleMS: &settle}}); d.GetSettleMs() != 300 {
		t.Fatalf("screenshot frame with settle_ms = %+v", d)
	}
	// Amendment 23: each step goes as its kind's frame.
	d = desktopActionFrame(agentstore.SandboxAction{Kind: api.SandboxDesktopActionSteps, Args: agentstore.SandboxActionArgs{SettleMS: &settle,
		Steps: []agentstore.SandboxDesktopStep{{Kind: "desktop_click", X: &x, Y: &y, Button: "right", Triple: true, Double: true},
			{Kind: "desktop_type", Text: "hi"}, {Kind: "desktop_scroll", Direction: "up", Amount: 2},
			{Kind: api.SandboxDesktopStepWait, WaitMS: 1500, UntilQuiet: true}}}})
	steps := d.GetSteps()
	if d.GetSettleMs() != 300 || len(steps) != 4 || steps[0].GetKind() != "desktop_click" || !steps[0].GetDesktop().GetHasPoint() ||
		steps[0].GetDesktop().GetX() != int32(x) || steps[0].GetDesktop().GetButton() != "right" || !steps[0].GetDesktop().GetTriple() ||
		steps[1].GetText() != "hi" || steps[2].GetDirection() != "up" || steps[2].GetDesktop().GetAmount() != 2 ||
		steps[3].GetKind() != api.SandboxDesktopStepWait || steps[3].GetDesktop().GetSettleMs() != 1500 || !steps[3].GetDesktop().GetUntilQuiet() {
		t.Fatalf("steps frame = %+v", d)
	}
}
