package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/state"
)

// stopAppScope stops serving a standalone app's non-production scope
// (ADR-20261219113705 amendment 1): POST
// /v1/apps/{slug}/environments/{environment}/stop. The scope keeps its
// settings, so a later deploy to it serves again.
func (s *server) stopAppScope(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope := r.PathValue("environment")
	if problem := api.ValidateScope(scope); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	stopper, ok := s.store.(state.AppScopeStopper)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("stopping scopes is unavailable"))
		return
	}
	stopped, err := stopper.StopAppScope(r.Context(), state.AppScopeStop{
		AccountID: app.AccountID, OrgID: app.OrgID, AppID: app.ID, Scope: scope, Principal: actorAccount(r, acct).ID,
	})
	if err != nil {
		if problem := projectapps.ScopeStopProblem(err, app.Slug, scope); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not stop the scope"))
		return
	}
	s.audit.Emit(r.Context(), "app.scope.stopped", &acct.ID, map[string]any{
		"app_id": app.ID, "app": app.Slug, "scope": scope, "cancelled": stopped.Cancelled, "superseded": stopped.Superseded,
	})
	writeJSON(w, http.StatusOK, api.StopAppScopeResponse{App: app.Slug, Scope: scope, Cancelled: stopped.Cancelled, Superseded: stopped.Superseded})
}
