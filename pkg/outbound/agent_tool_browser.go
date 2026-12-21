package outbound

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// gregale_browser on the capability gateway (ADR-20261027090016 amendment
// 4, rollout step 5). apid admits each call: open as a browser session the
// run owns, and every other action as the next action of a session this
// run opened. outboundd waits for the action to end and returns the page's
// snapshot. A session ID an agent sends is checked against the run by apid
// and again by the read here, so it can only ever name the run's own.

// AgentToolActions reads one action of a session the run opened. done is
// false while the action can still end. A session the run did not open is
// an error, never another run's result.
type AgentToolActions interface {
	RunSandboxAction(ctx context.Context, run AgentRunIdentity, sandboxID string, seq int) (end agenttools.ActionEnd, done bool, err error)
}

// AgentToolSessionLookup finds the session a run's opening call admitted.
// AgentToolActions implementations that have it let the gateway close a
// session whose open it admitted but whose answer it lost.
type AgentToolSessionLookup interface {
	RunSessionOfCall(ctx context.Context, run AgentRunIdentity, callID string) (sandboxID string, found bool, err error)
}

// AgentToolBrowser is the gateway's gregale_browser, as the agent tool
// catalog declares it for the gateway.
type AgentToolBrowser struct {
	// On is FAAS_OUTBOUND_AGENT_TOOL_BROWSER. Off, the tool is never listed.
	On      bool
	Apid    AgentToolAdmitter
	Actions AgentToolActions
	// Poll is the longest the tool waits between reads of the action; zero
	// means AgentCapabilityResultPollMillis.
	Poll time.Duration
}

var browserDeclaration = agenttools.BrowserGateway()

func (t *AgentToolBrowser) Name() string        { return browserDeclaration.Name }
func (t *AgentToolBrowser) Description() string { return browserDeclaration.Description }
func (t *AgentToolBrowser) InputSchema() map[string]any {
	return agenttools.BrowserGateway().InputSchema
}
func (t *AgentToolBrowser) Enabled() bool {
	return t != nil && t.On && t.Apid != nil && t.Actions != nil
}

// CallTimeout covers a session's start and one action, which
// SandboxBrowserActionTimeoutSec bounds below the plan's task timeout
// (agentSessionCallTimeout).
func (t *AgentToolBrowser) CallTimeout(plan api.Plan) time.Duration {
	return agentSessionCallTimeout(plan)
}

// Call admits the action through apid, waits for it and returns the page's
// snapshot. What apid refuses, and an action that failed, is a result the
// agent sees; err is the gateway's own fault.
func (t *AgentToolBrowser) Call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, bool, error) {
	return agentSessionCall{name: t.Name(), apid: t.Apid, actions: t.Actions, poll: t.Poll,
		late: "Take a snapshot to see the page",
		result: func(end agenttools.ActionEnd) (string, bool) {
			result := agenttools.BrowserEnd(end)
			return fitAgentToolResult(result, agenttools.BrowserResult.Shorter, api.AgentCapabilityResultMaxBytes), result.Error != ""
		}}.do(ctx, run, args)
}

var _ CatalogCapabilityTool = (*AgentToolBrowser)(nil)
