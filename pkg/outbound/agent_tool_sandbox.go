package outbound

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// gregale_sandbox on the capability gateway (ADR-20261027090016 amendment
// 4, rollout step 5): a second microVM the run opens, for commands and
// files it wants apart from its own. apid admits the session and each
// action, as for gregale_browser; no session row is written here.

// AgentToolSandbox is the gateway's gregale_sandbox, as the agent tool
// catalog declares it for the gateway.
type AgentToolSandbox struct {
	// On is FAAS_OUTBOUND_AGENT_TOOL_SANDBOX. Off, the tool is never listed.
	On      bool
	Apid    AgentToolAdmitter
	Actions AgentToolActions
	// Poll is the longest the tool waits between reads of the action; zero
	// means AgentCapabilityResultPollMillis.
	Poll time.Duration
}

var sandboxDeclaration = agenttools.SandboxGateway()

func (t *AgentToolSandbox) Name() string        { return sandboxDeclaration.Name }
func (t *AgentToolSandbox) Description() string { return sandboxDeclaration.Description }
func (t *AgentToolSandbox) InputSchema() map[string]any {
	return agenttools.SandboxGateway().InputSchema
}
func (t *AgentToolSandbox) Enabled() bool {
	return t != nil && t.On && t.Apid != nil && t.Actions != nil
}

// CallTimeout covers a session's start and one action
// (agentSessionCallTimeout). An exec's own timeout is at most
// AgentRunToolExecTimeoutSec, below the plan's task timeout.
func (t *AgentToolSandbox) CallTimeout(plan api.Plan) time.Duration {
	return agentSessionCallTimeout(plan)
}

// Call admits the action through apid, waits for it and returns what it
// left: an exec's exit code and output, a file, or a listing. A command
// that exits non-zero is a result, not an error of the tool.
func (t *AgentToolSandbox) Call(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, bool, error) {
	return agentSessionCall{name: t.Name(), apid: t.Apid, actions: t.Actions, poll: t.Poll,
		late: "List the files or run a command to see where it got to",
		result: func(end agenttools.ActionEnd) (string, bool) {
			result := agenttools.SandboxEnd(end)
			return fitAgentToolResult(result, agenttools.SandboxResult.Shorter, api.AgentCapabilityResultMaxBytes), result.Error != ""
		}}.do(ctx, run, args)
}

var _ CatalogCapabilityTool = (*AgentToolSandbox)(nil)
