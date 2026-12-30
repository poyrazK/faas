package agents

// gregale_browser for an agent run, through the capability gateway
// (ADR-20261027090016 amendment 4, rollout step 5). The arguments are the
// RAP tool's. open admits a session linked to the run; every other action
// names a session, which must be one this run opened. An action is a
// sandbox_actions row, as the HTTP API records them: the gateway waits for
// its end and reads it. close answers at once.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunBrowserOpener admits a gregale_browser session for an agent run's
// open; the sandboxes handler's AdmitRunBrowserSession is one.
type RunBrowserOpener func(ctx context.Context, acct state.Account, open agentstore.BrowserOpen,
	call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem)

// RunSessionActor records an agent run's action on a session it opened and
// returns the action's sequence number; the sandboxes handler's
// RunSessionAction is one.
type RunSessionActor func(ctx context.Context, acct state.Account, call agentstore.RunToolCall, sessionID, kind string,
	args agentstore.SandboxActionArgs) (seq int, existing bool, problem *api.Problem)

// admitRunBrowser admits one gregale_browser call of a run. The gateway
// declares the tool without the switched actions (extract, and the form
// and page actions), so they are refused here too.
func (h *Handler) admitRunBrowser(ctx context.Context, acct state.Account, raw json.RawMessage,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	if h.RunBrowserOpen == nil || h.RunSessionAct == nil || h.BrowserSessions == nil {
		return api.AgentRunToolCall{}, runToolOff("browser sessions are not on for this control plane yet")
	}
	args, act, refusal := browserArgs(raw, browserSwitches{})
	if len(args.Credentials) > 0 {
		refusal = "an agent run's browser takes no credentials"
	}
	if refusal == "" {
		refusal = runBrowserOmitted(raw, args.Action)
	}
	if refusal != "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolBrowser + ": " + refusal)
	}
	switch args.Action {
	case "open":
		return h.openRunBrowser(ctx, acct, args, act, call)
	case "close":
		return h.closeRunSession(ctx, acct, call, toolBrowser, "browser", args.SessionID)
	}
	if problem := h.runToolSession(ctx, acct, call, toolBrowser, "browser", args.SessionID); problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	seq, existing, problem := h.RunSessionAct(ctx, acct, call, args.SessionID, args.Action, act)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	return api.AgentRunToolCall{SandboxID: args.SessionID, ActionSeq: seq, Existing: existing}, nil
}

// runBrowserOmitted refuses what the gateway's declaration leaves out
// (agenttools.BrowserGateway): a run holds no credential that reads a
// screenshot, a PDF or a recording.
func runBrowserOmitted(raw json.RawMessage, action string) string {
	if action == agenttools.BrowserGatewayOmitsAction {
		return "an agent run cannot read a PDF, so it has no " + action + " action"
	}
	var given map[string]json.RawMessage
	_ = json.Unmarshal(raw, &given)
	for _, name := range agenttools.BrowserGatewayOmits {
		if _, ok := given[name]; ok {
			return "an agent run's browser takes no " + name
		}
	}
	return ""
}

// openRunBrowser admits the session open asks for; its first action, the
// navigation to open's url, is the call's result.
func (h *Handler) openRunBrowser(ctx context.Context, acct state.Account, args browserArguments, act agentstore.SandboxActionArgs,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	sb, existing, problem := h.RunBrowserOpen(ctx, acct, agentstore.BrowserOpen{URL: args.URL, MaxChars: act.MaxChars,
		Record: args.Record, EgressProxy: args.EgressProxy, LifetimeS: args.LifetimeS, MaxActions: args.MaxActions,
		Locale: args.Locale, Timezone: args.Timezone, Geolocation: args.Geolocation, Device: args.Device, Viewport: args.Viewport,
		UserAgent: args.UserAgent, CaptureBodies: args.CaptureBodies, Dialogs: args.Dialogs,
		RequestRules: api.SandboxBrowserRequestRules{RequestRules: args.RequestRules, BlockResourceTypes: args.BlockResourceTypes}}, call)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_browser.opened", acct.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolBrowser, "run_id": call.Run.RunID})
	}
	return api.AgentRunToolCall{SandboxID: sb.ID, ActionSeq: 1, Existing: existing}, nil
}

// closeRunSession closes a session the run opened with tool and answers at
// once. A session that already ended is closed as well: the gateway tries a
// close again when apid's answer to it was lost, and that retry must not
// read as a failure. A session the run did not open is refused as
// runToolSession refuses it.
func (h *Handler) closeRunSession(ctx context.Context, acct state.Account, call agentstore.RunToolCall, tool, noun,
	sessionID string) (api.AgentRunToolCall, *api.Problem) {
	if problem := h.runSessionOpener(ctx, acct, call, tool, noun, sessionID); problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if _, err := h.BrowserSessions.CloseSandbox(ctx, acct.ID, sessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return api.AgentRunToolCall{}, h.problem(acct, "close "+noun+" session", err)
	}
	text, _ := json.Marshal(map[string]any{"session_id": sessionID, "action": "close", "closed": true})
	return api.AgentRunToolCall{SandboxID: sessionID, Result: string(text)}, nil
}

// runSessionOpener refuses a session the run did not open with tool. The
// refusal for another run's session is the one for no session at all.
func (h *Handler) runSessionOpener(ctx context.Context, acct state.Account, call agentstore.RunToolCall, tool, noun,
	sessionID string) *api.Problem {
	opener, err := h.RunCalls.RunSandboxSessionTool(ctx, acct.ID, call.Run.RunID, sessionID)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && opener != tool {
		return runNoSession(tool, noun, sessionID)
	}
	if err != nil {
		return h.problem(acct, noun+" session", err)
	}
	return nil
}

// runNoSession is the refusal of a session the run cannot name.
func runNoSession(tool, noun, sessionID string) *api.Problem {
	return api.ErrValidation(tool + ": this run has no " + noun + " session " + strconv.Quote(sessionID) + "; open one")
}

// runToolSession refuses a session the run cannot act on with tool: one it
// did not open, whoever's it is, one another tool opened, and one that
// ended. The refusal for another run's session is the one for no session
// at all, so a run learns nothing about a session that is not its own.
// noun is what the tool calls its session.
func (h *Handler) runToolSession(ctx context.Context, acct state.Account, call agentstore.RunToolCall, tool, noun, sessionID string) *api.Problem {
	_, problem := h.runToolSessionThread(ctx, acct, call, tool, noun, sessionID)
	return problem
}

// runToolSessionThread is runToolSession, with the session it allows.
func (h *Handler) runToolSessionThread(ctx context.Context, acct state.Account, call agentstore.RunToolCall, tool, noun,
	sessionID string) (agentstore.SandboxThread, *api.Problem) {
	var no agentstore.SandboxThread
	if problem := h.runSessionOpener(ctx, acct, call, tool, noun, sessionID); problem != nil {
		return no, problem
	}
	th, err := h.BrowserSessions.BrowserSessionThread(ctx, acct.ID, sessionID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return no, runNoSession(tool, noun, sessionID)
	}
	if err != nil {
		return no, h.problem(acct, noun+" session", err)
	}
	if browserSessionEnded(th.State) {
		return no, api.ErrValidation(tool + ": the session ended; open a new one")
	}
	return th, nil
}
