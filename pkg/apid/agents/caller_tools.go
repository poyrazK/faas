package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Caller tools (ADR-20261227160000 §2): a run's call of a tool the account's
// own code runs waits in outboundd until the account posts the answer here.

// callerToolPattern keeps clear of a connection's tools (<name>__<tool>) and
// is what model providers accept.
var callerToolPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)

// validCallerTools checks capability_policy.caller_tools.
func validCallerTools(in []api.AgentCallerTool) ([]api.AgentCallerTool, *api.Problem) {
	if len(in) > api.AgentPolicyCallerToolsMax {
		return nil, api.ErrValidation(fmt.Sprintf("capability_policy.caller_tools has %d entries; at most %d are allowed",
			len(in), api.AgentPolicyCallerToolsMax))
	}
	var out []api.AgentCallerTool
	seen := map[string]bool{}
	for i, t := range in {
		field := fmt.Sprintf("capability_policy.caller_tools[%d]", i)
		t.Description = strings.TrimSpace(t.Description)
		switch {
		case !callerToolPattern.MatchString(t.Name) || len(t.Name) > api.AgentConnectionToolNameMax:
			return nil, api.ErrValidation(fmt.Sprintf("%s.name must be 1 to %d lowercase letters, digits and single underscores, starting with a letter",
				field, api.AgentConnectionToolNameMax))
		case strings.HasPrefix(t.Name, "gregale_") || t.Name == api.AgentCapabilityWebSearch || slices.Contains(api.AgentCapabilityTools, t.Name):
			return nil, api.ErrValidation(fmt.Sprintf("%s: %s is the name of a Gregale tool", field, t.Name))
		case seen[t.Name]:
			return nil, api.ErrValidation(fmt.Sprintf("%s: %s is named twice", field, t.Name))
		case t.Description == "" || len(t.Description) > api.AgentCallerToolDescriptionMaxBytes || !validToolText(t.Description):
			return nil, api.ErrValidation(fmt.Sprintf("%s.description must tell the agent what the tool does, in at most %d bytes",
				field, api.AgentCallerToolDescriptionMaxBytes))
		case t.Mode != "" && t.Mode != api.AgentCapabilityAllow && t.Mode != api.AgentCapabilityApprove && t.Mode != api.AgentCapabilityDeny:
			return nil, api.ErrValidation(fmt.Sprintf("%s.mode must be %q, %q or %q", field,
				api.AgentCapabilityAllow, api.AgentCapabilityApprove, api.AgentCapabilityDeny))
		case t.TimeoutSec < 0 || t.TimeoutSec > api.AgentCallerToolTimeoutMaxSec:
			return nil, api.ErrValidation(fmt.Sprintf("%s.timeout_sec must be 1 to %d, or omitted for %d", field,
				api.AgentCallerToolTimeoutMaxSec, api.AgentCallerToolTimeoutDefaultSec))
		}
		seen[t.Name] = true
		schema, problem := validCallerToolSchema(field, t.InputSchema)
		if problem != nil {
			return nil, problem
		}
		t.InputSchema = schema
		out = append(out, t)
	}
	return out, nil
}

// validCallerToolSchema requires an object schema, which is what an MCP
// tool takes, in the subset the platform checks offline.
func validCallerToolSchema(field string, raw json.RawMessage) (json.RawMessage, *api.Problem) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	if len(raw) > api.AgentCallerToolSchemaMaxBytes {
		return nil, api.ErrValidation(fmt.Sprintf("%s.input_schema is %d bytes; at most %d are allowed", field, len(raw), api.AgentCallerToolSchemaMaxBytes))
	}
	var head struct {
		Type any `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Type != "object" {
		return nil, api.ErrValidation(field + `.input_schema must be a JSON Schema with "type": "object"`)
	}
	schema, problem := validResultSchema(raw)
	if problem != nil {
		return nil, api.ErrValidation(field + ": " + strings.ReplaceAll(problem.Detail, "result_schema", "input_schema"))
	}
	return schema, nil
}

func validToolText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// ListRunCallerCalls handles GET /v1/agent-runs/{id}/tool-calls: a run's
// calls of caller tools, oldest first.
func (h *Handler) ListRunCallerCalls(w http.ResponseWriter, r *http.Request, acct state.Account) {
	calls, err := h.Store.RunCallerCalls(r.Context(), acct.ID, r.PathValue("id"))
	h.writeCallerCalls(w, acct, calls, err)
}

// ListWaitingCallerCalls handles GET /v1/agent-tool-calls: the calls of the
// account's runs that wait for an answer, oldest first. An account without a
// public address polls it.
func (h *Handler) ListWaitingCallerCalls(w http.ResponseWriter, r *http.Request, acct state.Account) {
	calls, err := h.Store.WaitingCallerCalls(r.Context(), acct.ID)
	h.writeCallerCalls(w, acct, calls, err)
}

func (h *Handler) writeCallerCalls(w http.ResponseWriter, acct state.Account, calls []agentstore.CallerCall, err error) {
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.get", err))
		return
	}
	now := h.now()
	out := api.AgentRunCallerCallList{Items: make([]api.AgentRunCallerCall, 0, len(calls))}
	for _, c := range calls {
		out.Items = append(out.Items, callerCallJSON(c, now))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// AnswerRunCallerCall handles POST /v1/agent-runs/{id}/tool-calls/{call_id}:
// the account's answer to one waiting call, once.
func (h *Handler) AnswerRunCallerCall(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.AnswerAgentRunCallerCallRequest
	// A JSON string may take six bytes for one of the content's.
	if !httpkit.DecodeJSONLimit(w, r, &body, 6*api.AgentCallerToolAnswerMaxBytes+1024) {
		return
	}
	if len(body.Content) > api.AgentCallerToolAnswerMaxBytes || !validToolText(body.Content) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("content must be text of at most %d bytes without NUL characters",
			api.AgentCallerToolAnswerMaxBytes)))
		return
	}
	call, err := h.Store.AnswerCallerCall(r.Context(), acct.ID, r.PathValue("id"), r.PathValue("call_id"), body.Content, body.IsError)
	if errors.Is(err, agentstore.ErrCallerCallClosed) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentRunToolCallClosed, "Tool call closed",
			fmt.Sprintf("the call is %s; an answer is accepted once, and only while the call is pending", call.State(h.now()))))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_run.tool_call", err))
		return
	}
	h.Audit(r.Context(), "agent_run.tool_call_answered", acct.ID, map[string]any{"run_id": call.RunID, "call_id": call.ID,
		"tool": call.Tool, "is_error": body.IsError})
	httpkit.WriteJSON(w, http.StatusOK, callerCallJSON(call, h.now()))
}

func callerCallJSON(c agentstore.CallerCall, now time.Time) api.AgentRunCallerCall {
	out := api.AgentRunCallerCall{ID: c.ID, RunID: c.RunID, AgentID: c.AgentID, Tenant: c.TenantID, Tool: c.Tool, Tainted: c.Tainted,
		State: c.State(now), CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt}
	if out.State == api.AgentRunToolCallPending && json.Valid([]byte(c.Arguments)) {
		out.Arguments = json.RawMessage(c.Arguments)
	}
	return out
}
