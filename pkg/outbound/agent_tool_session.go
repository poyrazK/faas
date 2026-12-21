package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// agentSessionCall is one call of a catalog tool that drives a session the
// run opened (ADR-20261027090016 amendment 4, rollout step 5): apid admits
// the action, and the gateway waits for that action of that session and
// reads its end.
type agentSessionCall struct {
	name    string
	apid    AgentToolAdmitter
	actions AgentToolActions
	poll    time.Duration
	// late tells the agent what to do about an action that outlived the
	// call.
	late string
	// result is the ended action as the tool's result, and whether it is
	// an error.
	result func(agenttools.ActionEnd) (string, bool)
}

// agentSessionOutcome is how a call went. An action that ended is in end,
// for the tool to answer; anything else is already an answer, text, and
// answered says apid gave it at once (admitted names what it is about).
type agentSessionOutcome struct {
	text     string
	isError  bool
	answered bool
	admitted api.AgentRunToolCall
	end      *agenttools.ActionEnd
}

// do admits the action and returns its result. What apid refuses, and an
// action that failed, is a result the agent sees; err is the gateway's own
// fault.
func (c agentSessionCall) do(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, bool, error) {
	out, err := c.call(ctx, run, args)
	if err != nil || out.end == nil {
		return out.text, out.isError, err
	}
	text, isError := c.result(*out.end)
	return text, isError, nil
}

// call admits the action and waits for its end.
func (c agentSessionCall) call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (agentSessionOutcome, error) {
	callID, err := newAgentToolCallID()
	if err != nil {
		return agentSessionOutcome{}, err
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	admitted, problem, err := c.apid.AdmitRunToolCall(ctx, api.AgentRunToolCallRequest{Tool: c.name, CallID: callID, Arguments: args,
		ApprovalID: runToolApproval(ctx), Run: agentToolCaller(run)})
	if err != nil {
		if !errors.Is(err, errApidNoRunCalls) && agentSessionOpens(args) {
			// apid may have admitted the session although its answer was
			// lost, and the run cannot name a session it was never told of.
			go c.releaseLostOpen(context.WithoutCancel(ctx), run, callID)
		}
		if agentCallCancelled(ctx, err) {
			return agentSessionOutcome{text: c.name + ": " + agentCallCancelledText, isError: true}, nil
		}
		return agentSessionOutcome{}, fmt.Errorf("%s: admit: %w", c.name, err)
	}
	if problem != nil {
		return agentSessionOutcome{text: fmt.Sprintf("%s: %s", c.name, problemText(problem)), isError: true}, nil
	}
	if admitted.Result != "" {
		// close answers at once.
		return agentSessionOutcome{text: admitted.Result, answered: true, admitted: admitted}, nil
	}
	end, err := awaitAgentTool(ctx, c.poll, func(ctx context.Context) (agenttools.ActionEnd, bool, error) {
		return c.actions.RunSandboxAction(ctx, run, admitted.SandboxID, admitted.ActionSeq)
	})
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// The action is not undone by the call's end, so the agent gets
		// the session to look at again.
		text, _ := json.Marshal(map[string]any{"session_id": admitted.SandboxID, "seq": admitted.ActionSeq,
			"error": "the action did not finish in time; it may still finish. " + c.late})
		return agentSessionOutcome{text: string(text), isError: true}, nil
	case agentCallCancelled(ctx, err):
		text, _ := json.Marshal(map[string]any{"session_id": admitted.SandboxID, "seq": admitted.ActionSeq,
			"error": agentCallCancelledText + "; the action may still finish"})
		return agentSessionOutcome{text: string(text), isError: true}, nil
	case err != nil:
		return agentSessionOutcome{}, fmt.Errorf("%s: read action: %w", c.name, err)
	}
	return agentSessionOutcome{admitted: admitted, end: &end}, nil
}

// agentLostOpenTimeout bounds the search for a session whose open's answer
// was lost: an admission apid is still committing has this long to appear.
const agentLostOpenTimeout = 30 * time.Second

// agentSessionOpens says args are a session tool's open.
func agentSessionOpens(args json.RawMessage) bool {
	var a struct {
		Action string `json:"action"`
	}
	return json.Unmarshal(args, &a) == nil && a.Action == "open"
}

// releaseLostOpen closes the session of an open whose admission failed on
// the gateway's side, so it does not hold one of the run's session slots
// (AgentRunToolSessionsMax) and bill until it idles out. It only reads
// whether apid linked a session to the call: it never asks apid to admit
// the open again, which would boot a session when the first attempt never
// reached apid. It is best effort; the idle close remains the backstop.
func (c agentSessionCall) releaseLostOpen(ctx context.Context, run AgentRunIdentity, callID string) {
	lookup, ok := c.actions.(AgentToolSessionLookup)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, agentLostOpenTimeout)
	defer cancel()
	poll := c.poll
	if poll <= 0 {
		poll = time.Duration(api.AgentCapabilityResultPollMillis) * time.Millisecond
	}
	for {
		id, found, err := lookup.RunSessionOfCall(ctx, run, callID)
		if err == nil && found {
			c.closeLostOpen(ctx, run, id)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(poll):
		}
	}
}

// closeLostOpen asks apid to close the run's session id.
func (c agentSessionCall) closeLostOpen(ctx context.Context, run AgentRunIdentity, id string) {
	closeID, err := newAgentToolCallID()
	if err != nil {
		return
	}
	args, _ := json.Marshal(map[string]string{"action": "close", "session_id": id})
	_, _, _ = c.apid.AdmitRunToolCall(ctx, api.AgentRunToolCallRequest{Tool: c.name, CallID: closeID, Arguments: args, Run: agentToolCaller(run)})
}

// agentCallCancelledText is the answer to a call whose request went away.
const agentCallCancelledText = "the call was cancelled"

// agentCallCancelled says a catalog tool's call failed because its request
// went away: the run was cancelled, or its connection closed. That is no
// fault of the gateway's, so the call answers instead of failing, and is
// not counted as failed.
func agentCallCancelled(ctx context.Context, err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled))
}

// agentSessionCallTimeout bounds one call of a session-backed catalog tool
// on plan: the plan's task timeout, and AgentCapabilitySessionStartSec more
// for the admission, the session's queue wait and its boot, which the
// task's own timer does not count. Zero on a plan with no tasks.
func agentSessionCallTimeout(plan api.Plan) time.Duration {
	task := api.SandboxTaskTimeoutSec[plan.PlanIndex()]
	if task <= 0 {
		return 0
	}
	return time.Duration(task+api.AgentCapabilitySessionStartSec) * time.Second
}

// agentToolCaller is the run as apid's host-to-host routes take it. It
// carries the run's lease: never log it.
func agentToolCaller(run AgentRunIdentity) api.AgentRunToolCaller {
	return api.AgentRunToolCaller{AccountID: run.AccountID, RunID: run.RunID, LeaseToken: run.LeaseToken, TenantID: run.TenantID,
		AgentID: run.AgentID, AgentVersion: run.AgentVersion}
}

// fitAgentToolResult is a result's JSON, shortened step by step until it
// is at most limit bytes or nothing is left to drop.
func fitAgentToolResult[R interface{ JSON() string }](result R, shorter func(R) (R, bool), limit int) string {
	for {
		text := result.JSON()
		if len(text) <= limit {
			return text
		}
		next, ok := shorter(result)
		if !ok {
			return text
		}
		result = next
	}
}
