package outbound

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// gregale_browse on the capability gateway (ADR-20261027090016 amendment 4,
// rollout step 4). A browser session is customer intent, so apid admits it:
// outboundd asks apid for the run's call, waits for the task's session to
// end, and returns what the browser read. No session row is written here,
// and the page is loaded from the session's own egress, not from this host.

// AgentToolAdmitter asks apid to admit a run's catalog tool call. A refusal
// the agent can act on is a problem; err is a fault of the path to apid.
type AgentToolAdmitter interface {
	AdmitRunToolCall(ctx context.Context, req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem, error)
}

// AgentToolTasks reads the task session one of the run's calls admitted.
// ended is false while the session is still live. A session the run did not
// admit is an error, never another run's result.
type AgentToolTasks interface {
	RunSandboxTask(ctx context.Context, run AgentRunIdentity, sandboxID string) (end agenttools.BrowseTaskEnd, ended bool, err error)
}

// AgentToolBrowse is the gateway's gregale_browse, as the agent tool
// catalog declares it.
type AgentToolBrowse struct {
	// On is FAAS_OUTBOUND_AGENT_TOOL_BROWSE. Off, the tool is never listed.
	On    bool
	Apid  AgentToolAdmitter
	Tasks AgentToolTasks
	// Poll is how often the tool reads the task; zero means
	// AgentCapabilityResultPollMillis.
	Poll time.Duration
}

var browseDeclaration = agenttools.Browse()

func (t *AgentToolBrowse) Name() string                { return browseDeclaration.Name }
func (t *AgentToolBrowse) Description() string         { return browseDeclaration.GatewayDescription }
func (t *AgentToolBrowse) InputSchema() map[string]any { return agenttools.Browse().InputSchema }
func (t *AgentToolBrowse) Enabled() bool {
	return t != nil && t.On && t.Apid != nil && t.Tasks != nil
}

// CallTimeout is the plan's task timeout: the fetch cannot run longer.
func (t *AgentToolBrowse) CallTimeout(plan api.Plan) time.Duration {
	return time.Duration(api.SandboxTaskTimeoutSec[plan.PlanIndex()]) * time.Second
}

// Call admits the fetch through apid, waits for it and returns the page.
// What apid refuses, and what the browser could not read, is a result the
// agent sees; err is the gateway's own fault.
func (t *AgentToolBrowse) Call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, bool, error) {
	callID, err := newAgentToolCallID()
	if err != nil {
		return "", false, err
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	admitted, problem, err := t.Apid.AdmitRunToolCall(ctx, api.AgentRunToolCallRequest{Tool: t.Name(), CallID: callID, Arguments: args,
		Run: api.AgentRunToolCaller{AccountID: run.AccountID, RunID: run.RunID, LeaseToken: run.LeaseToken, TenantID: run.TenantID,
			AgentID: run.AgentID, AgentVersion: run.AgentVersion}})
	if err != nil {
		return "", false, fmt.Errorf("%s: admit: %w", t.Name(), err)
	}
	if problem != nil {
		return fmt.Sprintf("%s: %s", t.Name(), problemText(problem)), true, nil
	}
	end, err := t.await(ctx, run, admitted.SandboxID)
	if errors.Is(err, context.DeadlineExceeded) {
		return t.Name() + ": the page did not finish loading in time", true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("%s: read task: %w", t.Name(), err)
	}
	result := agenttools.BrowseEnd(end)
	return fitAgentToolResult(result, agenttools.BrowseResult.Shorter, api.AgentCapabilityResultMaxBytes), result.Error != "", nil
}

// await reads the task until its session ends or ctx does.
func (t *AgentToolBrowse) await(ctx context.Context, run AgentRunIdentity, sandboxID string) (agenttools.BrowseTaskEnd, error) {
	return awaitAgentTool(ctx, t.Poll, func(ctx context.Context) (agenttools.BrowseTaskEnd, bool, error) {
		return t.Tasks.RunSandboxTask(ctx, run, sandboxID)
	})
}

// awaitAgentTool reads what a catalog tool waits for until read reports it
// done, or ctx ends. It reads at once, then after an eighth of poll, and
// doubles that wait up to poll, so a quick action answers quickly and a
// slow one is read no more often than poll. Zero poll means
// AgentCapabilityResultPollMillis.
func awaitAgentTool[T any](ctx context.Context, poll time.Duration, read func(context.Context) (T, bool, error)) (T, error) {
	var zero T
	if poll <= 0 {
		poll = time.Duration(api.AgentCapabilityResultPollMillis) * time.Millisecond
	}
	wait := max(poll/8, time.Millisecond)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		got, done, err := read(ctx)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return zero, ctxErr
			}
			return zero, err
		}
		if done {
			return got, nil
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-timer.C:
		}
		wait = min(wait*2, poll)
	}
}

// problemText is an apid refusal as the agent reads it.
func problemText(p *api.Problem) string {
	switch {
	case p.Title != "" && p.Detail != "":
		return p.Title + ": " + p.Detail
	case p.Detail != "":
		return p.Detail
	case p.Title != "":
		return p.Title
	}
	return http.StatusText(p.Status)
}

// newAgentToolCallID names one gateway call for apid, which links the
// session it admits to it, so a retried admission finds that session.
func newAgentToolCallID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("agent tool call id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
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

var _ CatalogCapabilityTool = (*AgentToolBrowse)(nil)
