package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/state"
)

// addAppToProject moves a standalone app into the project in place
// (ADR-20261219113705, slice 1).
func (s *server) addAppToProject(w http.ResponseWriter, r *http.Request, acct state.Account) {
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	var req api.AddProjectAppRequest
	if err := decodeJSON(r, &req); err != nil || !api.ValidAppSlug(req.App) {
		api.WriteProblem(w, api.ErrValidation("app must name an app slug"))
		return
	}
	app, ok := s.loadApp(w, r, acct, req.App)
	if !ok {
		return
	}
	if problem := projectapps.OwnerProblem(app, project); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	adder, ok := s.store.(state.ProjectAppAdder)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("moving apps into projects is unavailable"))
		return
	}
	moved, err := adder.AddAppToProject(s.managedProjectContext(r.Context()), state.ProjectAppAddition{
		AccountID: project.AccountID, OrgID: project.OrgID, ProjectID: project.ID, AppID: app.ID,
		StopScopes: req.StopScopes, Principal: actorAccount(r, acct).ID,
	})
	if err != nil {
		if problem := projectapps.Problem(err, app.Slug, project.Slug); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not move the app into the project"))
		return
	}
	s.audit.Emit(r.Context(), "project.app.added", &acct.ID, map[string]any{
		"project_id": project.ID, "project": project.Slug, "app_id": moved.ID, "app": moved.Slug, "stop_scopes": req.StopScopes,
	})
	writeJSON(w, http.StatusOK, s.appResponseWithContext(r.Context(), moved, acct.Plan))
}
