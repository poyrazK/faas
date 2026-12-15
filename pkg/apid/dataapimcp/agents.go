package dataapimcp

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	keystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// Per-agent scopes (ADR-20261205134954): the owner names each connected
// agent's tables, functions, subject and read-only flag on one Data API.

// Agents lists the API's agent scopes and its mode.
func (h Handler) Agents(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) {
		return
	}
	key, err := h.Store.Get(r.Context(), acct.ID, app.ID)
	if errors.Is(err, keystore.ErrNotFound) {
		api.WriteProblem(w, disabledProblem(app.Slug))
		return
	}
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agents", "Could not read the agent scopes.", "Retry shortly.", err)
		return
	}
	scopes, err := h.Store.ListAgentScopes(r.Context(), acct.ID, app.ID)
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agents", "Could not read the agent scopes.", "Retry shortly.", err)
		return
	}
	// An agent credential sees only its own scope: other agents' subjects
	// and connections are the owner's to see.
	connections, agent := h.caller(r)
	live := h.liveConnections(r, acct.ID)
	out := api.DataAPIMCPAgentsResponse{App: app.Slug, Mode: mode(key.AgentsOnlyListed), Agents: make([]api.DataAPIMCPAgentScope, 0, len(scopes))}
	for _, s := range scopes {
		if agent && !slices.Contains(connections, s.ConnectionID) {
			continue
		}
		out.Agents = append(out.Agents, scopeOut(s, live))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutAgent adds or replaces the scope named by the path.
func (h Handler) PutAgent(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) || !h.ownerOnly(w, r, app) {
		return
	}
	name := r.PathValue("name")
	if !api.ValidDataAPIMCPAgentName(name) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("agent name must be lowercase letters, digits and hyphens, starting with a letter, at most %d bytes", api.DataAPIMCPAgentNameMaxBytes)))
		return
	}
	var req api.DataAPIMCPAgentScopeRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPEnvelopeBytes) {
		return
	}
	tables, functions, err := req.Normalize()
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	scope := keystore.AgentScope{ConnectionID: req.ConnectionID, Name: name, Relations: tables, Functions: functions, Subject: req.Subject, ReadOnly: req.ReadOnly}
	if prob := h.putAgent(r, acct.ID, app, scope); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.audit(r.Context(), "data_api.mcp_agent_scope_set", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "agent": name, "connection_id": req.ConnectionID,
		"tables": tables, "functions": functions, "subject_set": req.Subject != "", "read_only": req.ReadOnly})
	stored, err := h.Store.AgentScope(r.Context(), acct.ID, app.ID, req.ConnectionID)
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agent scope", "Saved the scope but could not read it back.", "Run gregale data-api agents list.", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, scopeOut(stored, h.liveConnections(r, acct.ID)))
}

func (h Handler) putAgent(r *http.Request, accountID string, app state.App, scope keystore.AgentScope) *api.Problem {
	err := h.Store.PutAgentScope(r.Context(), accountID, app.ID, scope)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, keystore.ErrNotFound):
		return disabledProblem(app.Slug)
	case errors.Is(err, keystore.ErrAgentNameTaken):
		return api.NewProblem(http.StatusConflict, api.CodeDataAPIMCPAgentNameTaken, "Agent name taken",
			"another connection's scope on "+app.Slug+" is named "+scope.Name).WithHint("Pick another name, or remove that scope first.")
	case errors.Is(err, keystore.ErrTooManyAgentScopes):
		held := api.DataAPIMCPAgentScopesMax
		if full := (*keystore.TooManyAgentScopesError)(nil); errors.As(err, &full) {
			held = full.Count
		}
		return api.NewProblem(http.StatusConflict, api.CodeDataAPIMCPAgentScopesFull, "Too many agent scopes",
			fmt.Sprintf("%s already has %d agent scopes", app.Slug, held)).
			WithLimit(api.DataAPIMCPAgentScopesMax, int64(held)).
			WithDocs("https://gregale.dev/docs/data-api-reference#agent-scopes").
			WithHint("Remove a scope you no longer need with gregale data-api agents remove.")
	}
	httpkit.LogCustomerFailure(h.Log, "data api mcp agent scope put", err)
	return api.ErrCapacity("could not save the agent scope; retry shortly")
}

// DeleteAgent removes the scope named by the path.
func (h Handler) DeleteAgent(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) || !h.ownerOnly(w, r, app) {
		return
	}
	name := r.PathValue("name")
	err := h.Store.DeleteAgentScope(r.Context(), acct.ID, app.ID, name)
	if errors.Is(err, keystore.ErrNotFound) {
		httpkit.NotFound(w, "agent scope")
		return
	}
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agent scope delete", "Could not remove the agent scope.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_agent_scope_removed", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "agent": name})
	w.WriteHeader(http.StatusNoContent)
}

// SetAgentsMode sets whether unlisted agents may use the tools.
func (h Handler) SetAgentsMode(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if !h.available(w) || !h.ownerOnly(w, r, app) {
		return
	}
	var req api.DataAPIMCPAgentsModeRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DataAPIMCPEnvelopeBytes) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	err := h.Store.SetAgentsOnlyListed(r.Context(), acct.ID, app.ID, req.Mode == api.DataAPIMCPAgentsOnlyListed)
	if errors.Is(err, keystore.ErrNotFound) {
		api.WriteProblem(w, disabledProblem(app.Slug))
		return
	}
	if err != nil {
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "data api mcp agents mode", "Could not change the agents mode.", "Retry shortly.", err)
		return
	}
	h.audit(r.Context(), "data_api.mcp_agents_mode", acct.ID, map[string]any{"app": app.Slug, "app_id": app.ID, "mode": req.Mode})
	h.Agents(w, r, acct, app)
}

// ownerOnly refuses agent credentials: an agent must not widen its own scope.
func (h Handler) ownerOnly(w http.ResponseWriter, r *http.Request, app state.App) bool {
	if h.Caller == nil {
		return true
	}
	if _, agent := h.Caller(r); agent {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeDataAPIMCPAgentCredential, "Agents cannot change agent scopes",
			"agent scopes on "+app.Slug+" are changed by the owner, not by an agent credential").
			WithHint("Run gregale data-api agents from your own login."))
		return false
	}
	return true
}

// scopeOut renders a scope; live is liveConnections' answer.
func scopeOut(s keystore.AgentScope, live map[string]bool) api.DataAPIMCPAgentScope {
	return api.DataAPIMCPAgentScope{Name: s.Name, ConnectionID: s.ConnectionID, ConnectionLive: live == nil || live[s.ConnectionID], Tables: nonNil(s.Relations), Functions: nonNil(s.Functions),
		Subject: s.Subject, ReadOnly: s.ReadOnly, CreatedAt: s.CreatedAt.UTC(), UpdatedAt: s.UpdatedAt.UTC()}
}

func mode(onlyListed bool) string {
	if onlyListed {
		return api.DataAPIMCPAgentsOnlyListed
	}
	return api.DataAPIMCPAgentsAll
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func disabledProblem(app string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeDataAPIMCPDisabled, "MCP data tools are off for this Data API",
		"the owner has not turned on MCP data tools for "+app).
		WithHint("Run gregale data-api configure " + app + " --mcp on first.")
}
