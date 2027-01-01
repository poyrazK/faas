package api

import (
	"encoding/json"
	"time"
)

// Caller tools (ADR-20261227160000 §2): tools of a version's capability
// policy that the account's own code runs. A run's call waits in outboundd;
// the account learns of it from the agent_run.tool_call_requested webhook or
// by polling, and posts the answer.

// AgentCallerTool is one tool the account's own code runs. ReadOnly is the
// account's statement that the tool changes nothing. Trusted says that no
// outsider wrote what it returns, so its answers do not taint the run. Mode
// is allow unless set: the account's code can refuse a call itself.
type AgentCallerTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	Trusted     bool            `json:"trusted,omitempty"`
	Mode        string          `json:"mode,omitempty"`
	// TimeoutSec is how long a call waits for its answer; 0 is
	// AgentCallerToolTimeoutDefaultSec.
	TimeoutSec int `json:"timeout_sec,omitempty"`
}

// EffectiveMode is the tool's mode: the one set, or allow.
func (t AgentCallerTool) EffectiveMode() string {
	if t.Mode != "" {
		return t.Mode
	}
	return AgentCapabilityAllow
}

// Timeout is how long a call waits for its answer.
func (t AgentCallerTool) Timeout() time.Duration {
	if t.TimeoutSec > 0 {
		return time.Duration(t.TimeoutSec) * time.Second
	}
	return AgentCallerToolTimeoutDefaultSec * time.Second
}

// CallerTool finds the caller tool a run calls by name.
func (p *AgentCapabilityPolicy) CallerTool(name string) (AgentCallerTool, bool) {
	if p != nil {
		for _, t := range p.CallerTools {
			if t.Name == name {
				return t, true
			}
		}
	}
	return AgentCallerTool{}, false
}

// Caller tool call states.
const (
	AgentRunToolCallPending  = "pending"
	AgentRunToolCallAnswered = "answered"
	AgentRunToolCallExpired  = "expired"
	// AgentRunToolCallClosed: the run stopped waiting before an answer came.
	AgentRunToolCallClosed = "closed"
)

// AgentRunCallerCall is one call of a caller tool. Arguments are untrusted
// agent text, and are kept only while the call waits.
type AgentRunCallerCall struct {
	ID        string          `json:"id"`
	RunID     string          `json:"run_id"`
	AgentID   string          `json:"agent_id"`
	Tenant    string          `json:"tenant,omitempty"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// Tainted: the run had read content an outsider may have written.
	Tainted   bool      `json:"tainted,omitempty"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// AgentRunCallerCallList is a list of calls, oldest first.
type AgentRunCallerCallList struct {
	Items []AgentRunCallerCall `json:"items"`
}

// AnswerAgentRunCallerCallRequest is the body of
// POST /v1/agent-runs/{id}/tool-calls/{call_id}. Content is what the agent
// reads; IsError says that the call failed.
type AnswerAgentRunCallerCallRequest struct {
	Content string `json:"content"`
	IsError bool   `json:"is_error,omitempty"`
}

// AgentRunToolCallRequestedWebhookPayload is agent_run.tool_call_requested.
type AgentRunToolCallRequestedWebhookPayload struct {
	CallID  string `json:"call_id"`
	RunID   string `json:"run_id"`
	AgentID string `json:"agent_id"`
	Tenant  string `json:"tenant,omitempty"`
	Tool    string `json:"tool"`
	// Arguments are left out over AgentCallerToolWebhookArgumentsMaxBytes;
	// ArgumentsOmitted then says to read the call.
	Arguments        json.RawMessage `json:"arguments,omitempty"`
	ArgumentsOmitted bool            `json:"arguments_omitted,omitempty"`
	Tainted          bool            `json:"tainted,omitempty"`
	ExpiresAt        time.Time       `json:"expires_at"`
}
