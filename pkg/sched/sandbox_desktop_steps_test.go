package sched_test

// adr: 20261215080439 amendment 11 — schedd sends vmmd a wait step's time and
// that it ends once the screen is quiet. vmmd waits the whole time without
// the field, so a dropped one would show only as slower runs.

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestDesktopStepsToVMMD(t *testing.T) {
	got := sched.DesktopActionToVMMD(&sched.SandboxDesktopAction{Steps: []sched.SandboxDesktopStep{
		{Kind: "desktop_click", Desktop: &sched.SandboxDesktopAction{X: 5, Y: 6, HasPoint: true}},
		{Kind: "desktop_wait", Desktop: &sched.SandboxDesktopAction{SettleMS: 3000, UntilQuiet: true}},
	}}).GetSteps()
	if len(got) != 2 || got[0].GetDesktop().GetX() != 5 || got[0].GetDesktop().GetUntilQuiet() {
		t.Fatalf("steps %+v", got)
	}
	if w := got[1]; w.GetKind() != "desktop_wait" || w.GetDesktop().GetSettleMs() != 3000 || !w.GetDesktop().GetUntilQuiet() {
		t.Fatalf("wait step %+v", w)
	}
}
