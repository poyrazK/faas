package agents

// gregale_sandbox for an agent run, through the capability gateway
// (ADR-20261027090016 amendment 4, rollout step 5). The arguments are the
// RAP tool's, less credentials. open admits an exec session linked to the
// run; every other action names a session, which must be one this run
// opened with this tool. An exec is bounded by the gateway's own call
// timeout, so its timeout_s is at most AgentRunToolExecTimeoutSec.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunExecOpener admits a gregale_sandbox session for an agent run's open;
// the sandboxes handler's AdmitRunExecSession is one.
type RunExecOpener func(ctx context.Context, acct state.Account, open agentstore.ExecOpen,
	call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem)

// admitRunSandbox admits one gregale_sandbox call of a run.
func (h *Handler) admitRunSandbox(ctx context.Context, acct state.Account, raw json.RawMessage,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	if h.RunExecOpen == nil || h.RunSessionAct == nil || h.BrowserSessions == nil {
		return api.AgentRunToolCall{}, api.ErrCapacity("sandbox sessions are not on for this control plane yet")
	}
	args, act, refusal := sandboxArgs(acct.Plan, raw)
	if refusal == "" {
		refusal = runSandboxOmitted(raw)
	}
	if refusal != "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolSandbox + ": " + refusal)
	}
	if args.Action == "open" {
		return h.openRunSandbox(ctx, acct, args, call)
	}
	if problem := h.runToolSession(ctx, acct, call, toolSandbox, "sandbox", args.SessionID); problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if args.Action == "close" {
		if _, err := h.BrowserSessions.CloseSandbox(ctx, acct.ID, args.SessionID); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return api.AgentRunToolCall{}, h.problem(acct, "close sandbox session", err)
		}
		text, _ := json.Marshal(map[string]any{"session_id": args.SessionID, "action": "close", "closed": true})
		return api.AgentRunToolCall{SandboxID: args.SessionID, Result: string(text)}, nil
	}
	kind := sandboxToolKinds[args.Action]
	if kind == api.SandboxExecActionExec {
		limit := api.AgentRunToolExecTimeoutSec[acct.Plan.PlanIndex()]
		if act.TimeoutS > limit {
			return api.AgentRunToolCall{}, api.ErrValidation(fmt.Sprintf(
				"%s: timeout_s is at most %d for an agent run on this plan (AgentRunToolExecTimeoutSec); run a longer command on your own machine",
				toolSandbox, limit))
		}
		if act.TimeoutS == 0 {
			act.TimeoutS = limit
		}
	}
	row := agentstore.SandboxActionArgs{Exec: &act}
	if !sandboxArgsFit(row) {
		return api.AgentRunToolCall{}, api.ErrValidation(toolSandbox + ": the action's fields are too large to keep; " +
			"send a shorter command, or write the file in smaller parts")
	}
	seq, existing, problem := h.RunSessionAct(ctx, acct, call, args.SessionID, kind, row)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	return api.AgentRunToolCall{SandboxID: args.SessionID, ActionSeq: seq, Existing: existing}, nil
}

// runSandboxOmitted refuses what the gateway's declaration leaves out
// (agenttools.SandboxGateway).
func runSandboxOmitted(raw json.RawMessage) string {
	var given map[string]json.RawMessage
	_ = json.Unmarshal(raw, &given)
	for _, name := range agenttools.SandboxGatewayOmits {
		if _, ok := given[name]; ok {
			return "an agent run's sandbox takes no " + name
		}
	}
	return ""
}

// openRunSandbox admits the session open asks for; its first action, the
// listing of /workspace, is the call's result.
func (h *Handler) openRunSandbox(ctx context.Context, acct state.Account, args sandboxArguments,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	sb, existing, problem := h.RunExecOpen(ctx, acct, agentstore.ExecOpen{Preset: args.Preset, Image: args.Image,
		Template: args.Template, Network: args.Network, RAMMB: args.RAMMB, LifetimeS: args.LifetimeS}, call)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_sandbox.opened", acct.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolSandbox, "run_id": call.Run.RunID})
	}
	return api.AgentRunToolCall{SandboxID: sb.ID, ActionSeq: 1, Existing: existing}, nil
}
