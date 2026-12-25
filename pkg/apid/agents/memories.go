package agents

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// What an agent's runs remember (ADR-20261224201500 §8): the owner lists,
// accepts, edits and deletes facts. These routes answer while the platform
// flag is off too, so turning it off never strands a fact.

// ListMemories handles GET /v1/agents/{agent}/memories.
func (h *Handler) ListMemories(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, prob := pageSize(r)
	q := r.URL.Query()
	f := agentstore.RunMemoryFilter{Tenant: memoryTenant(q.Get("tenant")), State: q.Get("state"), After: q.Get("after"), Limit: limit + 1}
	if prob == nil && f.State != "" && f.State != api.AgentMemoryActive && f.State != api.AgentMemoryPending {
		prob = api.ErrValidation(fmt.Sprintf("state must be %q or %q", api.AgentMemoryActive, api.AgentMemoryPending))
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	list, err := h.Store.RunMemories(r.Context(), acct.ID, r.PathValue("agent"), f)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.memory", err))
		return
	}
	out := api.AgentRunMemoryList{Items: make([]api.AgentRunMemory, 0, min(len(list), limit))}
	for i, m := range list {
		if i == limit {
			out.NextAfter = list[i-1].Cursor()
			break
		}
		out.Items = append(out.Items, memoryJSON(m))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// ChangeMemory handles PATCH /v1/agents/{agent}/memories/{memory}.
func (h *Handler) ChangeMemory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var body api.ChangeAgentRunMemoryRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	change, prob := memoryChange(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	change.By = decidedBy(r)
	m, err := h.Store.ChangeRunMemory(r.Context(), acct.ID, r.PathValue("agent"), r.PathValue("memory"), change)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.memory", err))
		return
	}
	h.Audit(r.Context(), "agent.memory_changed", acct.ID, map[string]any{"agent": r.PathValue("agent"), "memory_id": m.ID,
		"edited": change.Text != "", "accepted": change.Accept})
	httpkit.WriteJSON(w, http.StatusOK, memoryJSON(m))
}

// DeleteMemory handles DELETE /v1/agents/{agent}/memories/{memory}; it is
// also how a pending fact is rejected.
func (h *Handler) DeleteMemory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	agent, id := r.PathValue("agent"), r.PathValue("memory")
	if err := h.Store.DeleteRunMemory(r.Context(), acct.ID, agent, id); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.memory", err))
		return
	}
	h.Audit(r.Context(), "agent.memory_deleted", acct.ID, map[string]any{"agent": agent, "memory_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// DeleteMemories handles DELETE /v1/agents/{agent}/memories?tenant=: it
// forgets one tenant. The tenant is required, so a call that lost its query
// cannot forget every tenant.
func (h *Handler) DeleteMemories(w http.ResponseWriter, r *http.Request, acct state.Account) {
	agent, tenant := r.PathValue("agent"), memoryTenant(r.URL.Query().Get("tenant"))
	if !tenant.Set {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("tenant is required: a tenant ID, or %q for the account's own runs", api.AgentMemoryOwnRuns)))
		return
	}
	n, err := h.Store.DeleteRunMemories(r.Context(), acct.ID, agent, tenant)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.memory", err))
		return
	}
	h.Audit(r.Context(), "agent.memories_deleted", acct.ID, map[string]any{"agent": agent, "tenant_id": tenant.ID, "deleted": n})
	httpkit.WriteJSON(w, http.StatusOK, api.DeletedAgentRunMemories{Deleted: n})
}

func memoryTenant(value string) agentstore.MemoryTenant {
	switch value {
	case "":
		return agentstore.MemoryTenant{}
	case api.AgentMemoryOwnRuns:
		return agentstore.MemoryTenant{Set: true}
	}
	return agentstore.MemoryTenant{Set: true, ID: value}
}

func memoryChange(body api.ChangeAgentRunMemoryRequest) (agentstore.RunMemoryChange, *api.Problem) {
	text := strings.TrimSpace(body.Text)
	switch {
	case body.State != "" && body.State != api.AgentMemoryActive:
		return agentstore.RunMemoryChange{}, api.ErrValidation(fmt.Sprintf("state must be %q, or omitted; delete a fact to reject it", api.AgentMemoryActive))
	case text == "" && body.State == "":
		return agentstore.RunMemoryChange{}, api.ErrValidation("give text, state, or both")
	case !utf8.ValidString(text):
		return agentstore.RunMemoryChange{}, api.ErrValidation("text must be valid UTF-8")
	}
	if text != "" {
		text = agentcontent.Clean(text)
	}
	if len(text) > api.AgentMemoryFactMaxBytes {
		return agentstore.RunMemoryChange{}, api.ErrValidation(fmt.Sprintf("text is %d bytes; a fact is at most %d", len(text), api.AgentMemoryFactMaxBytes))
	}
	return agentstore.RunMemoryChange{Text: text, Accept: body.State != ""}, nil
}

// validMemory requires what remembering reads and calls: recorded content
// and one of the version's own model integrations.
func validMemory(in *api.AgentMemory, recordContent bool, integrations map[string]string) (*api.AgentMemory, *api.Problem) {
	if in == nil {
		return nil, nil
	}
	provider := in.Provider
	if provider == "" && len(integrations) == 1 {
		for provider = range integrations {
		}
	}
	switch {
	case !recordContent:
		return nil, api.ErrValidation("memory needs record_content: facts are read from a run's recorded content")
	case len(integrations) == 0:
		return nil, api.ErrValidation("memory needs a model integration in integrations")
	case integrations[provider] == "":
		return nil, api.ErrValidation("memory.provider must name one of the version's integrations")
	case in.Model == "" || len(in.Model) > api.AgentMemoryModelMaxBytes || !utf8.ValidString(in.Model):
		return nil, api.ErrValidation(fmt.Sprintf("memory.model is required, at most %d bytes", api.AgentMemoryModelMaxBytes))
	}
	return &api.AgentMemory{Provider: provider, Model: in.Model}, nil
}

func (h *Handler) memoryProblem(acct state.Account, asked bool) *api.Problem {
	if !asked || h.MemoryEnabled != nil && h.MemoryEnabled(acct) {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentMemoryUnavailable, "Agent memory is not available yet",
		"leave memory out of the version until agent memory is available to this account")
}

func memoryJSON(m agentstore.RunMemory) api.AgentRunMemory {
	return api.AgentRunMemory{ID: m.ID, TenantID: m.TenantID, Text: m.Text, State: m.State, RunID: m.SourceRunID, Replaces: m.Replaces,
		DecidedBy: m.DecidedBy, CreatedAt: m.CreatedAt, ConfirmedAt: m.ConfirmedAt, ExpiresAt: m.ExpiresAt}
}
