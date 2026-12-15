// adr: 20261205155648 — the page where an owner or admin decides a held
// change.
package apidserver

import (
	"context"
	"net/http"
	"net/url"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/state"
)

// renderEnvironmentChangePage serves GET /dashboard/changes/{id}. It renders
// only the change's id and API path, and only to a person who may read its
// project; the page's script reads and decides through the API under the
// signed-in session.
func (s *server) renderEnvironmentChangePage(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path, ok := s.environmentChangeAPIPath(r.Context(), acct, id.String())
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	page := dashboard.Page{Title: "Held change", Body: "environment_change", Account: dashboardAccountView(acct, 0),
		Data: dashboard.EnvironmentChangePageData{ChangeID: id.String(), APIPath: path}}
	if err := dashboard.Render(w, s.log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, s.log, err)
	}
}

// environmentChangeAPIPath is the API path of held change id, when acct may
// read its project: the personal project's owner, or a current member of the
// project's organization.
func (s *server) environmentChangeAPIPath(ctx context.Context, acct state.Account, id string) (string, bool) {
	store, ok := s.environmentChanges()
	if !ok {
		return "", false
	}
	c, err := store.EnvironmentChange(ctx, id)
	if err != nil {
		return "", false
	}
	project, err := s.store.ProjectByID(ctx, c.ProjectID)
	if err != nil {
		return "", false
	}
	envs, ok := s.store.(interface {
		ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
	})
	if !ok {
		return "", false
	}
	env, err := envs.ProjectEnvironmentByID(ctx, c.EnvironmentID)
	if err != nil {
		return "", false
	}
	tail := "/projects/" + url.PathEscape(project.Slug) + "/environments/" + url.PathEscape(env.Slug) + "/changes/" + url.PathEscape(c.ID)
	if project.OrgID == "" {
		return "/v1" + tail, project.AccountID == acct.ID
	}
	org, err := s.store.OrgByID(ctx, project.OrgID)
	if err != nil {
		return "", false
	}
	if org.Personal {
		return "/v1" + tail, org.PersonalOwnerAccountID != nil && *org.PersonalOwnerAccountID == acct.ID
	}
	mem, err := s.store.OrgMemberByAccount(ctx, org.ID, acct.ID)
	if err != nil || mem.RemovedAt != nil {
		return "", false
	}
	return "/v1/orgs/" + url.PathEscape(org.Slug) + tail, true
}
