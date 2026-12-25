package agentd

// Hosted runs on a browser session (ADR-20261223230500 §2): the text view's
// tools, each one browser action whose page output the model reads. The
// rest of a run (claims, results, waiting for a person) is a desktop run's.

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runBrowserRunTool runs one text view tool call. A zero result means the
// run ended underneath.
func (s *Sandboxes) runBrowserRunTool(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse) agentstore.SandboxDesktopRunResult {
	c, refusal := desktoprun.BrowserAction(u.Name, u.Input)
	if refusal != "" {
		return desktopRunError(u, refusal)
	}
	args := agentstore.SandboxActionArgs{URL: c.URL, Ref: c.Ref, Text: c.Text, Submit: c.Submit, Values: c.Values, Key: c.Key,
		Direction: c.Direction, WaitFor: c.WaitFor, WaitMS: c.WaitMS, Tab: c.Tab, MaxChars: c.MaxChars, Screenshot: c.Screenshot}
	args.Checked, args.Dialog = c.Checked, c.Dialog
	claim := work.as.ss.claim
	timeoutSec := 0
	if plan := api.Plan(claim.Plan); plan.Valid() {
		timeoutSec = api.SandboxBrowserActionTimeoutSec[plan.PlanIndex()]
	}
	if refusal := agentstore.ValidateSandboxAction(c.Kind, args, claim.Network, timeoutSec); refusal != "" {
		return desktopRunError(u, refusal)
	}
	return s.runBrowserRunAction(ctx, work, key, u, c.Kind, args)
}

// runBrowserRunAction records the action, waits for its end and answers
// with its page, and its viewport when it kept one.
func (s *Sandboxes) runBrowserRunAction(ctx context.Context, work *desktopRunWork, key string, u desktoprun.ToolUse, kind string,
	args agentstore.SandboxActionArgs) agentstore.SandboxDesktopRunResult {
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
	if res.Screenshot.Key == "" {
		return out
	}
	img, err := s.desktopRunScreenshot(ctx, res.Screenshot, nil)
	if err != nil {
		// The page's text still tells the model where it is.
		out.Text += "\n\nThe screenshot could not be read: " + err.Error()
		return out
	}
	out.Image, out.ShotSeq = img, seq
	return out
}
