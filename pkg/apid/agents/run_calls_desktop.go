package agents

// gregale_desktop for an agent run, through the capability gateway
// (ADR-20261027090016 amendment 4, rollout step 5). The arguments are the
// RAP tool's with none of its switched actions: no steps, found text, file
// dialogs, help from a person or typed secrets, and so no credentials. open
// admits a desktop session linked to the run; every other action names a
// session, which must be one this run opened with this tool.
//
// A run holds no credential that reads a screenshot URL, so the gateway
// fetches the picture from apid (RunScreenshot) and hands it to the run in
// the tool's result. zoom records no action: it answers at once with the
// region of the last kept screenshot the gateway is to fetch.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunDesktopOpener admits a gregale_desktop session at resolution for an
// agent run's open; the sandboxes handler's AdmitRunDesktopSession is one.
type RunDesktopOpener func(ctx context.Context, acct state.Account, resolution string, first agentstore.SandboxActionArgs,
	call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem)

// RunScreenshotReader reads the JPEG action seq of the account's session
// kept, scaled into fit (WIDTHxHEIGHT) and cut to crop (X,Y,WIDTH,HEIGHT)
// when they are given; the sandboxes handler's RunActionScreenshot is one.
type RunScreenshotReader func(ctx context.Context, acct state.Account, sandboxID string, seq int, fit, crop string) ([]byte, *api.Problem)

// runDesktopOptions are the switched actions a run's desktop has: none.
var runDesktopOptions = desktopToolOptions{}

// admitRunDesktop admits one gregale_desktop call of a run.
func (h *Handler) admitRunDesktop(ctx context.Context, acct state.Account, raw json.RawMessage,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	if h.RunDesktopOpen == nil || h.RunSessionAct == nil || h.BrowserSessions == nil {
		return api.AgentRunToolCall{}, api.ErrCapacity("desktops are not on for this control plane yet")
	}
	args, kind, act, refusal := desktopArgs(raw, runDesktopOptions)
	if len(args.Credentials) > 0 {
		refusal = "an agent run's desktop takes no credentials"
	}
	if refusal != "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolDesktop + ": " + refusal)
	}
	if args.Action == "open" {
		// open has no points, and its default screen fits.
		_ = desktopScaleCall(&act, args.Scale, args.Resolution)
		return h.openRunDesktop(ctx, acct, args.Resolution, act, call)
	}
	th, problem := h.runToolSessionThread(ctx, acct, call, toolDesktop, "desktop", args.SessionID)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	switch args.Action {
	case "close":
		if _, err := h.BrowserSessions.CloseSandbox(ctx, acct.ID, args.SessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return api.AgentRunToolCall{}, h.problem(acct, "close desktop session", err)
		}
		text, _ := json.Marshal(map[string]any{"session_id": args.SessionID, "action": "close", "closed": true})
		return api.AgentRunToolCall{SandboxID: args.SessionID, Result: string(text)}, nil
	case "zoom":
		return runDesktopZoom(args, th)
	}
	if refusal := desktopScaleCall(&act, desktopSessionScale(args.Scale, th), th.DesktopResolution); refusal != "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolDesktop + ": " + refusal)
	}
	if !sandboxArgsFit(act) {
		return api.AgentRunToolCall{}, api.ErrValidation(fmt.Sprintf("%s: the action's fields are over %d bytes together; send less text",
			toolDesktop, api.SandboxActionArgsMaxBytes))
	}
	seq, existing, problem := h.RunSessionAct(ctx, acct, call, args.SessionID, kind, act)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	return api.AgentRunToolCall{SandboxID: args.SessionID, ActionSeq: seq, Existing: existing}, nil
}

// runDesktopZoom answers a run's zoom: the action whose kept screenshot
// the gateway is to fetch, and the region of it to cut.
func runDesktopZoom(args desktopArguments, th agentstore.SandboxThread) (api.AgentRunToolCall, *api.Problem) {
	region, refusal := desktopZoomRegion(args, th)
	if refusal != "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolDesktop + ": " + refusal)
	}
	text, _ := json.Marshal(map[string]any{"session_id": args.SessionID, "action": "zoom", "seq": th.KeptShotSeq,
		"screen_region": map[string]int{"x": region.X, "y": region.Y, "width": region.Width, "height": region.Height}})
	return api.AgentRunToolCall{SandboxID: args.SessionID, ActionSeq: th.KeptShotSeq, Result: string(text), Crop: region.String()}, nil
}

// openRunDesktop admits the session open asks for; its first action, a
// screenshot of the desktop once it is ready, is the call's result.
func (h *Handler) openRunDesktop(ctx context.Context, acct state.Account, resolution string, act agentstore.SandboxActionArgs,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	sb, existing, problem := h.RunDesktopOpen(ctx, acct, resolution, act, call)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_desktop.opened", acct.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolDesktop, "run_id": call.Run.RunID})
	}
	return api.AgentRunToolCall{SandboxID: sb.ID, ActionSeq: 1, Existing: existing}, nil
}

// RunScreenshot handles POST /v1/agent-tools/run-screenshots: the JPEG an
// action of a run's gregale_desktop session kept, for the capability
// gateway to hand the run. It is host-to-host and authenticated as RunCall
// is, by the run's lease; a run that is not running under it, and a
// session the run did not open with gregale_desktop, answer like an
// unknown route. The picture goes to no one who could not already ask the
// session for its screen.
func (h *Handler) RunScreenshot(w http.ResponseWriter, r *http.Request) {
	if h.RunCalls == nil || h.RunAccount == nil || h.RunScreenshots == nil {
		api.WriteProblem(w, api.ErrCapacity("agent run tools are unavailable on this control-plane host"))
		return
	}
	var req api.AgentRunScreenshotRequest
	if httpkit.DecodeJSONSized(r, &req, toolInvocationMaxBytes) != nil || req.Seq < 1 {
		api.WriteProblem(w, api.ErrValidation("the body must be a JSON agent run screenshot request"))
		return
	}
	acct, ok, problem := h.runScreenshotCaller(r.Context(), req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	shot, problem := h.RunScreenshots(r.Context(), acct, req.SandboxID, req.Seq, req.Fit, req.Crop)
	if problem != nil {
		writeCallbackProblem(w, r, problem)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(shot)
}

// runScreenshotCaller is the account of the run behind a screenshot
// request, and whether the run may read it: it is running under the lease,
// its version's policy names gregale_desktop, and it opened the session
// with that tool.
func (h *Handler) runScreenshotCaller(ctx context.Context, req api.AgentRunScreenshotRequest) (state.Account, bool, *api.Problem) {
	run := agentstore.RunCaller{AccountID: req.Run.AccountID, RunID: req.Run.RunID, LeaseToken: req.Run.LeaseToken,
		TenantID: req.Run.TenantID, AgentID: req.Run.AgentID, AgentVersion: req.Run.AgentVersion}
	policy, ok, err := h.RunCalls.RunCapabilityPolicy(ctx, run)
	if err != nil {
		return state.Account{}, false, h.problem(state.Account{ID: run.AccountID}, "agent_run.screenshot", err)
	}
	if !ok || !policy.Lists(toolDesktop) {
		return state.Account{}, false, nil
	}
	acct, enabled := h.RunAccount(ctx, run.AccountID)
	if !enabled {
		return state.Account{}, false, nil
	}
	opener, err := h.RunCalls.RunSandboxSessionTool(ctx, acct.ID, run.RunID, req.SandboxID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && opener != toolDesktop {
		return state.Account{}, false, nil
	}
	if err != nil {
		return state.Account{}, false, h.problem(acct, "agent_run.screenshot", err)
	}
	return acct, true, nil
}
