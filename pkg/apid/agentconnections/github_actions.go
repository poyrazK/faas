package agentconnections

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// oidcAudience is the aud a keyless CI run requests its GitHub token for; the
// exchange admits only it (pkg/oidc.DefaultAudience).
const oidcAudience = "gregale"

// SetGitHubActions handles PUT /v1/agent-connections/{id}/github-actions
// (ADR-20261211105719): it lets one repository's workflow on one branch
// exchange its OIDC token for an hour's token acting as the connection's
// agent key. Only an agent key connection takes one.
func SetGitHubActions(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, ok := d.Store.(state.AgentGitHubActionsTrustStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("keyless CI connections unavailable"))
			return
		}
		var req api.AgentGitHubActionsTrustRequest
		if err := httpkit.DecodeJSON(r, &req); err != nil {
			api.WriteProblem(w, api.ErrValidation("body must be a GitHub Actions trust"))
			return
		}
		if err := req.Normalize(); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
		k, err := d.Store.GetAPIKey(r.Context(), acct.ID, r.PathValue("id"))
		if errors.Is(err, state.ErrNotFound) || err == nil && (Kind(k) != api.AgentConnectionAgentKey || !usable(k, time.Now())) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Agent connection not found",
				"no usable agent key connection with this id belongs to this account"))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read agent connection"))
			return
		}
		trust, err := store.PutAgentGitHubActionsTrust(r.Context(), state.AgentGitHubActionsTrust{
			KeyID: k.ID, AccountID: acct.ID, Repository: req.Repository, RepositoryID: req.RepositoryID,
			RepositoryOwnerID: req.RepositoryOwnerID, WorkflowPath: req.WorkflowPath, Ref: "refs/heads/" + req.Branch,
		})
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Agent connection not found",
				"no usable agent key connection with this id belongs to this account"))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not save the GitHub Actions trust"))
			return
		}
		if d.Audit != nil {
			d.Audit(r.Context(), "agent_connection.github_actions_trusted", acct.ID, map[string]any{
				"key_id": k.ID, "repository": trust.Repository, "repository_id": trust.RepositoryID,
				"workflow_ref": trust.WorkflowRef(),
			})
		}
		httpkit.WriteJSON(w, http.StatusOK, gitHubActionsResponse(trust))
	}
}

func gitHubActionsResponse(t state.AgentGitHubActionsTrust) api.AgentGitHubActionsTrustResponse {
	return api.AgentGitHubActionsTrustResponse{
		ConnectionID: t.KeyID, Repository: t.Repository, RepositoryID: t.RepositoryID,
		RepositoryOwnerID: t.RepositoryOwnerID, WorkflowPath: t.WorkflowPath, Ref: t.Ref,
		Audience:  oidcAudience,
		CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: t.UpdatedAt.UTC().Format(time.RFC3339),
	}
}
