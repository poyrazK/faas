package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Input requests are informational. The human routes use normal account
// auth and per-app authorization, never workload bearer or RAP callbacks.
func (h *Handler) inputReader(w http.ResponseWriter, r *http.Request, caller CallbackCaller) bool {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := httpkit.PrincipalFrom(r)
	k := p.Key
	if !ok || p.Acct.ID != caller.Account.ID || caller.AppID != "" || k != nil && (k.AppID != "" || k.PlatformTenantID != "" ||
		k.AgentRunTokenID != "" || k.HostingSiteID != "" || k.ProjectLimited || k.Label == api.MCPLoginKeyLabel || slices.Contains(k.Scopes, api.ScopeAgent)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account sign-in required", "Open the dashboard or use a non-agent CLI account credential"))
		return false
	}
	if h.inputStore() == nil || !h.callbacksConfigured() {
		api.WriteProblem(w, api.ErrCapacity("human inputs unavailable"))
		return false
	}
	return true
}

func (h *Handler) visibleInput(r *http.Request, caller CallbackCaller, q agentstore.HumanInput) *api.Problem {
	if _, problem := caller.endpoint(r.Context(), h.Inbox, q.Owner.EndpointID); problem != nil {
		return problem
	}
	if _, err := h.liveToolOwner(r.Context(), q.Owner, q.IssuedAt); err != nil {
		if errors.Is(err, agentstore.ErrNotFound) {
			return errCallbackGone
		}
		return h.problem(caller.Account, "agent_input.check", err)
	}
	return nil
}

func (h *Handler) ListInputs(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	if !h.inputReader(w, r, caller) {
		return
	}
	rows, err := h.inputStore().PendingInputs(r.Context(), caller.Account.ID, h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(caller.Account, "agent_input.list", err))
		return
	}
	out := api.AgentInputList{Items: make([]api.AgentInput, 0, len(rows))}
	for _, q := range rows {
		if problem := h.visibleInput(r, caller, q); problem != nil {
			if problem.Status == http.StatusNotFound || problem.Status == http.StatusForbidden {
				continue
			}
			api.WriteProblem(w, problem)
			return
		}
		out.Items = append(out.Items, q.Input)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) AnswerInput(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	if !h.inputReader(w, r, caller) {
		return
	}
	id := r.PathValue("id")
	if !eventUUID(id) {
		api.WriteProblem(w, errCallbackGone)
		return
	}
	var req api.AnswerAgentInputRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, toolInvocationMaxBytes) {
		return
	}
	q, problem := h.openInput(r, caller, id)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	answer, ok := validateAnswer(q.AgentQuestion, req.Answer)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid answer",
			fmt.Sprintf("Supply a nonblank answer matching the choices and required fields within %d escaped bytes", api.AgentInputAnswerMaxBytes)))
		return
	}
	actor := decidedBy(r)
	row, err := h.inputStore().AnswerInput(r.Context(), caller.Account.ID, id, actor, answer, h.now())
	if errors.Is(err, agentstore.ErrInputConflict) {
		api.WriteProblem(w, closedInput())
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(caller.Account, "agent_input.answer", err))
		return
	}
	h.auditAnswer(r, caller, id, actor, q.App)
	httpkit.WriteJSON(w, http.StatusOK, row.Input)
}

func (h *Handler) openInput(r *http.Request, caller CallbackCaller, id string) (api.AgentInput, *api.Problem) {
	q, err := h.inputStore().Input(r.Context(), caller.Account.ID, id, h.now())
	if errors.Is(err, agentstore.ErrNotFound) {
		return api.AgentInput{}, errCallbackGone
	}
	if err != nil {
		return api.AgentInput{}, h.problem(caller.Account, "agent_input.find", err)
	}
	if problem := h.visibleInput(r, caller, q); problem != nil {
		return api.AgentInput{}, problem
	}
	if !q.Registered || q.Input.State != "pending" {
		return api.AgentInput{}, closedInput()
	}
	return q.Input, nil
}

func (h *Handler) auditAnswer(r *http.Request, caller CallbackCaller, id, actor, app string) {
	if h.Audit != nil {
		h.Audit(r.Context(), "agent_input.answered", caller.Account.ID, map[string]any{"input_id": id, "actor": actor, "app": app})
	}
}

func closedInput() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Question closed", "Only a pending input request accepts an answer")
}

// Accept only the declared shape. No arbitrary JSON, URLs to fetch, or
// permissions are inferred from an answer. Re-encode before persistence.
func validateAnswer(q api.AgentQuestion, raw json.RawMessage) ([]byte, bool) {
	valid := func(v string, choices []string) bool {
		return inputText(v) && (len(choices) == 0 || slices.Contains(choices, v))
	}
	var value any
	if len(q.Fields) == 0 {
		var s string
		if json.Unmarshal(raw, &s) != nil || !valid(s, q.Choices) {
			return nil, false
		}
		value = s
	} else {
		var fields map[string]string
		if json.Unmarshal(raw, &fields) != nil || len(fields) == 0 {
			return nil, false
		}
		n := 0
		for _, field := range q.Fields {
			v, ok := fields[field.Name]
			if !ok && !field.Required {
				continue
			}
			if !ok || strings.TrimSpace(v) == "" || !valid(v, field.Choices) {
				return nil, false
			}
			n++
		}
		if n != len(fields) {
			return nil, false
		}
		value = fields
	}
	if !inputFits(value, api.AgentInputAnswerMaxBytes) {
		return nil, false
	}
	body, err := json.Marshal(value)
	return body, err == nil
}
