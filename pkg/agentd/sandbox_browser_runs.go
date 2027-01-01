package agentd

// Hosted runs on a browser session (ADR-20261223230500 §2): each view's
// tools, each call one browser action whose page or viewport the model
// reads. The
// rest of a run (claims, results, waiting for a person) is a desktop run's.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/desktopscale"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runBrowserRunTool runs one text view tool call. A zero result means the
// run ended underneath.
func (s *Sandboxes) runBrowserRunTool(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse) agentstore.SandboxDesktopRunResult {
	c, refusal := desktoprun.BrowserAction(u.Name, u.Input)
	if refusal != "" {
		return desktopRunError(u, refusal)
	}
	if !work.screens && c.Kind == api.SandboxBrowserActionTypeSecret && c.Ref == 0 {
		// Only a model that works from the picture has no refs; a call that
		// left its ref out must not type wherever the focus is.
		return desktopRunError(u, "type_secret needs the ref of the field, from the latest page")
	}
	args := agentstore.SandboxActionArgs{URL: c.URL, Ref: c.Ref, Text: c.Text, Submit: c.Submit, Values: c.Values, Key: c.Key,
		Direction: c.Direction, WaitFor: c.WaitFor, WaitMS: c.WaitMS, Tab: c.Tab, MaxChars: c.MaxChars, Screenshot: c.Screenshot}
	args.Checked, args.Dialog, args.Selector = c.Checked, c.Dialog, c.Selector
	if work.screens {
		args.Screenshot = true
	}
	claim := work.as.ss.claim
	timeoutSec := 0
	if plan := api.Plan(claim.Plan); plan.Valid() {
		timeoutSec = api.SandboxBrowserActionTimeoutSec[plan.PlanIndex()]
	}
	if refusal := agentstore.ValidateSandboxAction(c.Kind, args, claim.Network, timeoutSec); refusal != "" {
		return desktopRunError(u, refusal)
	}
	return s.runBrowserRunAction(ctx, work, key, u, c.Kind, args, nil)
}

// browserViewport is the size of a browser session's pages, which is its
// screenshots': its device's, or the guest's default.
func browserViewport(d agentstore.SessionDevice) (int, int) {
	if d.Viewport != nil {
		return d.Viewport.Width, d.Viewport.Height
	}
	return api.SandboxBrowserViewportWidth, api.SandboxBrowserViewportHeight
}

// runBrowserRunMember runs a computer toolset member, click_dialog or drag on
// the page's viewport (ADR-20261223230500 §2, screenshots) as the desktop
// action it is on a desktop.
func (s *Sandboxes) runBrowserRunMember(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse) agentstore.SandboxDesktopRunResult {
	name, input := u.Name, u.Input
	var dialog *api.SandboxBrowserDialogAnswer
	if name == desktoprun.ToolClickDialog {
		var in struct {
			X      int    `json:"x"`
			Y      int    `json:"y"`
			Accept bool   `json:"accept"`
			Text   string `json:"text"`
		}
		if json.Unmarshal(input, &in) != nil {
			return desktopRunError(u, name+"'s input is not what the tool takes")
		}
		dialog = &api.SandboxBrowserDialogAnswer{Accept: in.Accept}
		if in.Accept {
			dialog.Text = in.Text
		}
		if refusal := api.ValidateSandboxBrowserDialogAnswer("click", dialog); refusal != "" {
			return desktopRunError(u, refusal)
		}
		name = "left_click"
		input, _ = json.Marshal(map[string]any{"coordinate": []int{in.X, in.Y}})
	}
	if name == desktoprun.ToolDrag {
		var refusal string
		if name, input, refusal = desktoprun.BrowserDrag(input); refusal != "" {
			return desktopRunError(u, refusal)
		}
	}
	kind, args, crop, refusal := desktopRunAction(name, input, work.screenW, work.screenH)
	if refusal != "" {
		return desktopRunError(u, strings.ReplaceAll(refusal, "this desktop", "this browser"))
	}
	for _, p := range [][2]*int{{args.X, args.Y}, {args.ToX, args.ToY}} {
		// A viewport the model sees unscaled passes its points unchecked.
		if p[0] != nil && p[1] != nil && (*p[0] < 0 || *p[1] < 0 || *p[0] >= work.screenW || *p[1] >= work.screenH) {
			return desktopRunError(u, desktopscale.OffScreenshot("the point", work.screenW, work.screenH))
		}
	}
	if refusal := agentstore.ValidateDesktopAction(kind, args); refusal != "" {
		return desktopRunError(u, refusal)
	}
	if kind == "desktop_screenshot" {
		kind = "snapshot"
	}
	args.Dialog = dialog
	return s.runBrowserRunAction(ctx, work, key, u, kind, args, crop)
}

// runBrowserRunAction records the action, waits for its end and answers
// with its page, and its viewport (cut to crop for a zoom) when it kept
// one. In the screenshots view the page is only what the viewport does not
// show.
func (s *Sandboxes) runBrowserRunAction(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse, kind string,
	args agentstore.SandboxActionArgs, crop *desktopscale.Region) agentstore.SandboxDesktopRunResult {
	res, seq, problem := s.desktopRunActionResult(ctx, work, key, kind, args)
	if problem != "" {
		return agentstore.SandboxDesktopRunResult{}
	}
	out := agentstore.SandboxDesktopRunResult{ToolUseID: u.ID, Toolset: u.Toolset, Member: u.Name, Input: u.Input, Seq: seq}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		out.IsError, out.Text = true, desktopRunActionError(res)
		return out
	}
	out.Text = desktoprun.BrowserPage(res.Output)
	if work.screens {
		out.Text = desktoprun.BrowserScreen(res.Output)
	}
	if res.Screenshot.Key == "" {
		return out
	}
	img, err := s.desktopRunScreenshot(ctx, res.Screenshot, crop)
	if err != nil {
		// The page's text still tells the model where it is.
		out.Text += "\n\nThe screenshot could not be read: " + err.Error()
		return out
	}
	out.Image, out.ShotSeq = img, seq
	return out
}
