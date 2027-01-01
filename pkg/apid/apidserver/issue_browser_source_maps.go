// adr: 20261230093736
package apidserver

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/issuebrowser"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) registerIssueBrowserSourceMapRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.publishIssueBrowserSourceMaps))))
	mux.HandleFunc("GET /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.listIssueBrowserSourceMaps)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/deployments/{deployment_id}/issue-browser-source-maps", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteIssueBrowserSourceMaps))))
}

func (s *server) issueBrowserSourceMapStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.IssueBrowserSourceMapStore, state.App, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return nil, app, false
	}
	if _, ok = s.issueStore(w, acct); !ok {
		return nil, app, false
	}
	if _, err := uuid.Parse(r.PathValue("deployment_id")); err != nil {
		writeIssueError(w, state.ErrNotFound)
		return nil, app, false
	}
	store, ok := s.store.(state.IssueBrowserSourceMapStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("issues persistence is unavailable"))
	}
	return store, app, ok
}

func (s *server) publishIssueBrowserSourceMaps(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserSourceMapStore(w, r, acct)
	if !ok {
		return
	}
	var in api.PublishIssueBrowserSourceMapsRequest
	if !decodeJSONLimit(w, r, &in, api.IssueBrowserSourceMapsUploadMaxBytes) {
		return
	}
	maps, problem := issuebrowser.ParseMaps(in)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	deployment := r.PathValue("deployment_id")
	if err := store.PublishIssueBrowserSourceMaps(r.Context(), app.AccountID, app.ID, deployment, maps); err != nil {
		writeIssueError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "issue.browser_source_maps_published", &acct.ID, map[string]any{"app_id": app.ID, "deployment_id": deployment, "maps": len(maps)})
	s.writeIssueBrowserSourceMaps(w, r, store, app)
}

func (s *server) listIssueBrowserSourceMaps(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserSourceMapStore(w, r, acct)
	if ok {
		s.writeIssueBrowserSourceMaps(w, r, store, app)
	}
}

func (s *server) writeIssueBrowserSourceMaps(w http.ResponseWriter, r *http.Request, store state.IssueBrowserSourceMapStore, app state.App) {
	items, err := store.ListIssueBrowserSourceMaps(r.Context(), app.AccountID, app.ID, r.PathValue("deployment_id"))
	if err != nil {
		writeIssueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, api.ListIssueBrowserSourceMapsResponse{Items: items})
}

func (s *server) deleteIssueBrowserSourceMaps(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.issueBrowserSourceMapStore(w, r, acct)
	if !ok {
		return
	}
	deployment := r.PathValue("deployment_id")
	if err := store.DeleteIssueBrowserSourceMaps(r.Context(), app.AccountID, app.ID, deployment); err != nil {
		writeIssueError(w, err)
		return
	}
	s.audit.Emit(r.Context(), "issue.browser_source_maps_deleted", &acct.ID, map[string]any{"app_id": app.ID, "deployment_id": deployment})
	w.WriteHeader(http.StatusNoContent)
}
