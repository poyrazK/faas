package agents

// ADR-20261229103500 §2: who fills the outside roles of an app's teams.
import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func teamRole(r *http.Request, acct state.Account, app state.App) agentstore.TeamRole {
	return agentstore.TeamRole{AccountID: acct.ID, OrgID: app.OrgID, AppID: app.ID, App: app.Slug, Team: r.PathValue("name"), Role: r.PathValue("role")}
}

// ListTeamRoles handles GET /v1/apps/{slug}/agent-teams/{name}/roles.
func (h *Handler) ListTeamRoles(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	store, ok := h.teams(w)
	if !ok {
		return
	}
	items, err := store.TeamRoles(r.Context(), teamRole(r, acct, app), h.now())
	if err != nil {
		api.WriteProblem(w, h.teamProblem(acct, "agent_team.roles", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentTeamRoleList{Items: items})
}

// FillTeamRole handles PUT /v1/apps/{slug}/agent-teams/{name}/roles/{role}.
// caller is who invites, or joins with their own login.
func (h *Handler) FillTeamRole(w http.ResponseWriter, r *http.Request, acct, caller state.Account, app state.App) {
	store, ok := h.teams(w)
	if !ok {
		return
	}
	var req api.FillAgentTeamRoleRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AgentRequestMaxBytes) {
		return
	}
	if req.Self == (req.KeyID != "") || req.KeyID != "" && uuid.Validate(req.KeyID) != nil {
		api.WriteProblem(w, api.ErrValidation("name exactly one of key_id, the ID of an API key, and self"))
		return
	}
	in, prob := teamRole(r, acct, app), (*api.Problem)(nil)
	if in.Actor, prob = missionActor(r, caller, ""); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	in.KeyID = req.KeyID
	out, err := store.FillTeamRole(r.Context(), in, h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		api.WriteProblem(w, h.teamProblem(acct, "agent_team.role_filled", err))
		return
	}
	h.missionAudit(r, "agent_team.role_filled", acct, map[string]any{"app_id": app.ID, "team": in.Team, "role": in.Role, "kind": out.Kind, "key_id": in.KeyID})
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// OpenTeamRole handles DELETE /v1/apps/{slug}/agent-teams/{name}/roles/{role}.
func (h *Handler) OpenTeamRole(w http.ResponseWriter, r *http.Request, acct, caller state.Account, app state.App) {
	store, ok := h.teams(w)
	if !ok {
		return
	}
	in, prob := teamRole(r, acct, app), (*api.Problem)(nil)
	if in.Actor, prob = missionActor(r, caller, ""); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if err := store.OpenTeamRole(r.Context(), in); err != nil {
		api.WriteProblem(w, h.teamProblem(acct, "agent_team.role_opened", err))
		return
	}
	h.missionAudit(r, "agent_team.role_opened", acct, map[string]any{"app_id": app.ID, "team": in.Team, "role": in.Role})
	w.WriteHeader(http.StatusNoContent)
}

// nameTeams says which team started each listed mission, so an agent can find
// the missions of its team.
func (h *Handler) nameTeams(ctx context.Context, items []api.AgentMission) error {
	store, ok := h.Store.(teamStore)
	if !ok || len(items) == 0 {
		return nil
	}
	ids := make([]string, len(items))
	for i, m := range items {
		ids[i] = m.ID
	}
	teams, err := store.MissionTeams(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Team = teams[items[i].ID]
	}
	return nil
}
