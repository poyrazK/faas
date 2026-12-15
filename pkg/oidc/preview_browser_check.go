package oidc

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h Handler) exchangePreviewBrowserCheck(w http.ResponseWriter, r *http.Request, account state.Account, req ExchangeRequest, issuer string, claims Claims) {
	if issuer != "https://token.actions.githubusercontent.com" || req.Provider != "github" ||
		claims.EventName != "deployment_status" || !PlatformAudience(req.Audience) ||
		!api.ValidGitHubActionsRunNumber(claims.RunID) || !api.ValidGitHubActionsRunNumber(claims.RunAttempt) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Preview browser check unavailable for this workflow", "use GitHub Actions from the bound repository on deployment_status"))
		return
	}
	if req.BrowserCheck == nil {
		api.WriteProblem(w, api.ErrValidation("browser_check is required"))
		return
	}
	if h.deps.BrowserCheck == nil {
		api.WriteProblem(w, api.ErrCapacity("preview browser checks are unavailable"))
		return
	}
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Preview browser check unavailable for this workflow", detail)
	}
	target, problem := h.repositoryTarget(r.Context(), account.ID, issuer, claims.Subject, req.App, refuse)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	result, problem := h.deps.BrowserCheck(r.Context(), account, target.AppID, claims, *req.BrowserCheck)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}
