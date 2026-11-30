package apidserver

import (
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/state"
)

// listOrgApps exposes only safe inventory fields for apps persisted to the
// verified organization. Detailed app access uses the reviewed appaccess policy.
func (s *server) listOrgApps(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionView) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	lister, ok := s.store.(state.OrgAppLister)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("workspace app inventory is unavailable"))
		return
	}
	apps, err := lister.ListAppsByOrg(r.Context(), mem.OrgID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list workspace apps"))
		return
	}
	// A key limited to projects lists only their apps (ADR-20261104085712).
	if _, key, _ := authmw.AccountFromContext(r); key != nil && key.ProjectLimited {
		apps = slices.DeleteFunc(apps, func(app state.App) bool { return authmw.AppOutsideKeyProjects(key, app) })
	}
	s.writeOrgAppList(r, w, apps)
}

// writeOrgAppList also carries each app's public URL, so `gregale --org X
// apps` can show the team's apps the way `apps` shows the caller's own.
func (s *server) writeOrgAppList(r *http.Request, w http.ResponseWriter, apps []state.App) {
	domains, _ := s.defaultCustomDomains(r.Context(), apps)
	response := api.OrgAppListResponse{Apps: make([]api.OrgAppSummary, 0, len(apps))}
	for _, app := range apps {
		response.Apps = append(response.Apps, api.OrgAppSummary{
			ID: app.ID, Slug: app.Slug, Type: string(app.Type), Runtime: app.Runtime,
			ProjectID: app.ProjectID, Status: string(app.Status), CreatedAt: api.FormatAlertTime(app.CreatedAt),
			URL: s.appResponseWithDomain(app, api.PlanFree, domains[app.ID]).URL,
		})
	}
	writeJSON(w, http.StatusOK, response)
}

// createOrgApp creates an app whose persisted organization is the
// LoadOrg-verified workspace and reserves a slot in its shared app budget.
// Storage keeps its stable namespace; adopted organizations supply runtime and
// billing policy. Reviewed operations authorize the organization's current roles.
func (s *server) createOrgApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireOrgAction(w, r, authz.OrgActionCreateApp) {
		return
	}
	mem, ok := s.requireMembership(w, r)
	if !ok {
		return
	}
	s.createAppInOrg(w, r, acct, mem.OrgID)
}
