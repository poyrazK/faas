package oidc

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h Handler) exchangeProductionSmoke(w http.ResponseWriter, r *http.Request, account state.Account, req ExchangeRequest, issuer string, claims Claims) {
	refuse := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Production smoke report unavailable for this workflow", detail)
	}
	if issuer != "https://token.actions.githubusercontent.com" || req.Provider != "github" ||
		claims.EventName != "deployment_status" || !PlatformAudience(req.Audience) {
		api.WriteProblem(w, refuse("use a GitHub Actions deployment_status run from the bound repository"))
		return
	}
	if req.ProductionSmoke == nil {
		api.WriteProblem(w, api.ErrValidation("production_smoke is required"))
		return
	}
	if h.deps.ProductionSmoke == nil {
		api.WriteProblem(w, api.ErrCapacity("production smoke reporting is unavailable"))
		return
	}
	target, problem := h.repositoryTarget(r.Context(), account.ID, issuer, claims.Subject, req.App, refuse)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := h.deps.ProductionSmoke(r.Context(), account, target.AppID, claims, *req.ProductionSmoke); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
