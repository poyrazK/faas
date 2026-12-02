package agentconnections

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ReduceAccess changes a personal hosted connection while preserving the
// credential. The route requires a recent browser session and is dark until
// the MCP bridge that observes reductions has been rolled out.
func ReduceAccess(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		id := r.PathValue("id")
		if uuid.Validate(id) != nil {
			connectionNotFound(w)
			return
		}
		if _, agent := agentKey(r); agent {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent access cannot be edited by an agent", "use the account settings in a signed-in browser"))
			return
		}
		var req struct {
			InspectOnly  bool      `json:"inspect_only"`
			KeepProjects *[]string `json:"keep_projects"`
		}
		if err := httpkit.DecodeJSONSized(r, &req, 12*1024); err != nil || !req.InspectOnly && req.KeepProjects == nil {
			api.WriteProblem(w, api.ErrValidation("choose inspect_only or a non-empty keep_projects selection"))
			return
		}
		store, ok := d.Store.(state.HostedConnectionAccessStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("connection access reduction is unavailable"))
			return
		}
		reduction := state.HostedConnectionReduction{InspectOnly: req.InspectOnly}
		if req.KeepProjects != nil {
			reduction.KeepProjects = *req.KeepProjects
		}
		out, err := store.ReduceHostedConnectionAccess(r.Context(), acct.ID, id, reduction)
		switch {
		case errors.Is(err, state.ErrNotFound):
			connectionNotFound(w)
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "conflict", "Choose a narrower project selection", "keep one or more currently allowed projects, or revoke the connection to remove all access"))
		case err != nil:
			api.WriteProblem(w, api.ErrCapacity("could not reduce connection access"))
		default:
			if out.Changed && d.Audit != nil {
				d.Audit(r.Context(), "agent.access_reduced", acct.ID, map[string]any{"key_id": id, "scopes": out.Scopes, "project_ids": out.Projects})
			}
			httpkit.WriteJSON(w, http.StatusOK, map[string]any{"changed": out.Changed, "scopes": out.Scopes, "project_limited": out.Limited, "project_ids": out.Projects})
		}
	}
}

func (d Deps) accessReduction(ctx context.Context, key state.APIKey, personalOrgID string) *api.AgentConnectionAccess {
	if !d.AccessReduction || personalOrgID == "" || key.OrgID != personalOrgID ||
		Kind(key) != api.AgentConnectionHostedMCP || key.Status != string(state.APIKeyStatusActive) {
		return nil
	}
	limits, ok := d.Store.(state.KeyProjectLimitStore)
	if !ok {
		return nil
	}
	ids, limited, err := limits.APIKeyProjectLimit(ctx, key.ID)
	if err != nil {
		return nil
	}
	out := &api.AgentConnectionAccess{CanSwitchToInspectOnly: slices.Contains(key.Scopes, api.ScopeDeployWrite)}
	if limited {
		for _, id := range ids {
			p, err := d.Store.ProjectByID(ctx, id)
			if err != nil || p.OrgID != personalOrgID {
				// Do not silently leave a still-authorized project out of
				// the chooser. Inspect-only can still be requested.
				out.Projects = nil
				break
			}
			out.Projects = append(out.Projects, api.AgentConnectionProject{ID: p.ID, Slug: p.Slug})
		}
	}
	if !out.CanSwitchToInspectOnly && len(out.Projects) < 2 {
		return nil
	}
	return out
}
