package agentd

import (
	"context"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"time"
)

// CloseOutcome exposes closeOutcome to the external tests.
var CloseOutcome = closeOutcome

// SavedReply exposes savedReply to the external tests.
var SavedReply = savedReply

// BrowserFormFrame exposes browserFormFrame to the external tests.
var BrowserFormFrame = browserFormFrame

// DesktopRunAction and DesktopRunImage expose a computer-use run's member
// mapping and screenshot scaling to the external tests.
var (
	DesktopRunAction = desktopRunAction
	DesktopRunImage  = desktopRunImage
)

// DesktopRunGroupPlan is a run turn's group starting at uses[i]
// (ADR-20261215080439 amendment 1): the action that runs it, the blocks it
// stands for, the folded screenshot block's index (-1 none) and whether the
// turn ends with it; ok false when uses[i] runs alone.
func DesktopRunGroupPlan(uses []desktoprun.ToolUse, i int, answered map[string]bool, w, h int, waits bool) (kind string,
	args agentstore.SandboxActionArgs, start, end, shot int, screenAfter, ok bool) {
	g, ok := planDesktopRunGroup(uses, i, answered, w, h, waits)
	kind, args = g.action()
	return kind, args, g.start, g.end, g.shot, g.screenAfter, ok
}

// DesktopRunGroupQuiet is that group's step list with its last wait ending
// once the screen is quiet (amendment 11).
func DesktopRunGroupQuiet(uses []desktoprun.ToolUse, w, h int) []agentstore.SandboxDesktopStep {
	g, ok := planDesktopRunGroup(uses, 0, nil, w, h, true)
	if !ok {
		return nil
	}
	g.untilQuiet()
	return g.steps
}

// DesktopRunGroupProgress is how far a group of n steps got by its action's
// result: steps done, the failed step's index (-1 none) and why.
func DesktopRunGroupProgress(n int, res agentstore.SandboxActionResult) (int, int, string) {
	return desktopRunGroup{steps: make([]agentstore.SandboxDesktopStep, n)}.progress(res)
}

// WorkBrowserRun works one step of a browser session's run on store
// (ADR-20261223230500), as the pump's worker does.
func WorkBrowserRun(ctx context.Context, s *Sandboxes, store desktopRunStore, claim agentstore.SandboxClaim, r agentstore.ActingSandboxDesktopRun) {
	s.workDesktopRun(ctx, store, &actionSession{ss: &session{claim: claim}}, r)
}

// SubscribeRequests exposes subscribeRequests to the external tests.
func (s *Sandboxes) SubscribeRequests(ctx context.Context) (serve func()) {
	return s.subscribeRequests(ctx)
}

// SetNow replaces the replica's clock.
func (s *Sandboxes) SetNow(now func() time.Time) { s.now = now }

// WriteVolumeUploadsOnce writes one volume's uploads (ADR-20261228053000 §3).
func (s *Sandboxes) WriteVolumeUploadsOnce(ctx context.Context) (bool, error) {
	return s.writeVolumeUploadsOnce(ctx)
}

// SweepLostDesktopRunFiles exposes sweepLostDesktopRunFiles.
func SweepLostDesktopRunFiles(ctx context.Context, s *Sandboxes, store desktopRunFileStore) error {
	return s.sweepLostDesktopRunFiles(ctx, store)
}
