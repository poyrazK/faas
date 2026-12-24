package agents

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// AdoptStore is the store side of an adoption; *agentstore.Store implements it.
type AdoptStore interface {
	Adopt(ctx context.Context, accountID, name, appID string) (agentstore.Agent, error)
}

// Adopt handles POST /v1/agents/{agent}/adoption: it hands an agent made
// through the API to an app, whose gregale.yaml manages it from its next
// deploy (ADR-20261223120000 §7).
func (h *Handler) Adopt(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(AdoptStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent adoption is unavailable on this control-plane host"))
		return
	}
	var body api.AdoptAgentRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if body.App == "" {
		api.WriteProblem(w, api.ErrValidation("app is required: the app whose gregale.yaml will manage the agent"))
		return
	}
	target, prob := h.devTarget(r.Context(), acct, body.App)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	agent, err := store.Adopt(r.Context(), acct.ID, r.PathValue("agent"), target.AppID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.adopt", err))
		return
	}
	h.Audit(r.Context(), "agent.adopted", acct.ID, map[string]any{"agent_id": agent.ID, "agent": agent.Name, "app_id": agent.AppID})
	httpkit.WriteJSON(w, http.StatusOK, api.AdoptAgentResponse{Agent: agent.Name, App: body.App, Version: agent.LatestVersion})
}
