package agents

// ADR-20261218143724 §2.2: the account owner reads the directory of its
// agents, across organizations. The server gates the routes on the
// agent_directory flag before calling these.
import (
	"encoding/json"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) directoryOwner(w http.ResponseWriter) (directoryStore, bool) {
	s, ok := h.Store.(directoryStore)
	if !ok || h.DirectoryReleased == nil {
		api.WriteProblem(w, api.ErrCapacity("the agent directory is unavailable on this control-plane host"))
		return nil, false
	}
	return s, true
}

// ListDirectory handles GET /v1/agent-directory?q=&after=.
func (h *Handler) ListDirectory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.directoryOwner(w)
	if !ok {
		return
	}
	q, after := r.URL.Query().Get("q"), r.URL.Query().Get("after")
	if len(q) > api.AgentDirectoryQueryMaxBytes || len(after) > api.AppSlugMaxLength {
		api.WriteProblem(w, api.ErrValidation("q or after is too long"))
		return
	}
	limit := api.AgentDirectoryOwnerPageSize
	rows, err := store.AgentDirectory(r.Context(), agentstore.DirectoryQuery{AccountID: acct.ID, Query: q, After: after, Limit: limit + 1})
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_directory.list", err))
		return
	}
	out := api.AgentDirectoryList{Items: rows[:min(len(rows), limit)]}
	if len(rows) > limit {
		out.NextAfter = rows[limit-1].App
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetDirectoryAgent handles GET /v1/agent-directory/{app}: one agent's live
// card, also in the A2A AgentCard data model.
func (h *Handler) GetDirectoryAgent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.directoryOwner(w)
	if !ok {
		return
	}
	app := r.PathValue("app")
	if !api.ValidAppSlug(app) {
		api.WriteProblem(w, notFound("agent_directory.get"))
		return
	}
	rows, err := store.AgentDirectory(r.Context(), agentstore.DirectoryQuery{AccountID: acct.ID, App: app, Limit: 1})
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_directory.get", err))
		return
	}
	if len(rows) == 0 {
		api.WriteProblem(w, notFound("agent_directory.get"))
		return
	}
	out := rows[0]
	if out.A2ACard, err = json.Marshal(agentcard.A2A(out.Card, out.DeploymentID)); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not encode the agent card"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
