package oidc

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h Handler) exchangeStagedDeploymentCheck(w http.ResponseWriter, r *http.Request, account state.Account, req ExchangeRequest, issuer string, claims Claims) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Staged deployment check unavailable for this job", detail)
	}
	if issuer != "https://token.actions.githubusercontent.com" || req.Provider != "github" ||
		claims.EventName != "deployment_status" || !PlatformAudience(req.Audience) ||
		!api.ValidGitHubActionsRunNumber(claims.RunID) || !api.ValidGitHubActionsRunNumber(claims.RunAttempt) ||
		!api.ValidGitHubActionsRunNumber(claims.CheckRunID) {
		api.WriteProblem(w, refuse("use the configured GitHub Actions job triggered by this deployment's status"))
		return
	}
	if req.DeploymentCheck == nil {
		api.WriteProblem(w, api.ErrValidation("deployment_check is required"))
		return
	}
	if h.deps.DeploymentCheck == nil {
		api.WriteProblem(w, api.ErrCapacity("staged deployment checks are unavailable"))
		return
	}
	target, problem := h.repositoryTarget(r.Context(), account.ID, issuer, claims.Subject, req.App, refuse)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	access, problem := h.deps.DeploymentCheck(r.Context(), account, target.AppID, claims, *req.DeploymentCheck)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, access)
}
