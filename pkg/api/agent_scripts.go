// adr: 20270101112736
package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Scripts of an agent (ADR-20270101112736): a run may follow one in place of
// the agent's harness, so its steps are fixed and call no model.

const (
	// AgentOutcomeScriptStopped: the script a run followed did not finish.
	AgentOutcomeScriptStopped = "script_stopped"

	// CodeAgentScriptsUnavailable: runs of this account cannot follow
	// scripts yet.
	CodeAgentScriptsUnavailable = "agent_scripts_unavailable"
	// CodeAgentScriptNotFound: the agent has no such script.
	CodeAgentScriptNotFound = "agent_script_not_found"
	// CodeAgentScriptUnsupported: the agent's version cannot run a script.
	CodeAgentScriptUnsupported = "agent_script_unsupported"
)

// The states of a run's script.
const (
	AgentRunScriptRunning   = "running"
	AgentRunScriptCompleted = "completed"
	AgentRunScriptStopped   = "stopped"
	// AgentRunScriptInterrupted: the run ended for another reason, like its
	// timeout or a cancel.
	AgentRunScriptInterrupted = "interrupted"
)

// PutAgentScriptRequest is PUT /v1/agents/{agent}/scripts/{name}. Source is
// one Python file that imports gregale_run.
type PutAgentScriptRequest struct {
	Source string `json:"source"`
}

// AgentScript is a script of an agent. Revision goes up when Source changes.
// A list leaves Source out.
type AgentScript struct {
	Name      string    `json:"name"`
	Revision  int       `json:"revision"`
	Source    string    `json:"source,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AgentScriptList is an agent's scripts by name.
type AgentScriptList struct {
	Items []AgentScript `json:"items"`
}

// AgentRunScript is the script a run follows, as it was when the run was
// created.
type AgentRunScript struct {
	Name     string `json:"name"`
	Revision int    `json:"revision"`
	State    string `json:"state"`
	// StoppedAtStep is the step at which a stopped script was; the run's
	// outcome says why.
	StoppedAtStep string `json:"stopped_at_step,omitempty"`
}

// PutAgentScript creates a script, or replaces its source.
func (c *Client) PutAgentScript(ctx context.Context, agent, name string, req PutAgentScriptRequest) (AgentScript, error) {
	var out AgentScript
	return out, c.do(ctx, http.MethodPut, agentScriptsPath(agent)+"/"+url.PathEscape(name), req, &out)
}

// ListAgentScripts lists an agent's scripts.
func (c *Client) ListAgentScripts(ctx context.Context, agent string) (AgentScriptList, error) {
	var out AgentScriptList
	return out, c.do(ctx, http.MethodGet, agentScriptsPath(agent), nil, &out)
}

// GetAgentScript reads one script with its source.
func (c *Client) GetAgentScript(ctx context.Context, agent, name string) (AgentScript, error) {
	var out AgentScript
	return out, c.do(ctx, http.MethodGet, agentScriptsPath(agent)+"/"+url.PathEscape(name), nil, &out)
}

// DeleteAgentScript deletes a script. Runs that started with it go on.
func (c *Client) DeleteAgentScript(ctx context.Context, agent, name string) error {
	return c.do(ctx, http.MethodDelete, agentScriptsPath(agent)+"/"+url.PathEscape(name), nil, nil)
}

func agentScriptsPath(agent string) string {
	return "/v1/agents/" + url.PathEscape(agent) + "/scripts"
}
