package apidserver

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const dashboardDeploymentChecksAction = "deployment_check_policy"
const dashboardDeploymentChecksCookie = "faas_csrf_deployment_check_policy"

func (s *server) dashboardDeploymentChecks(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) *dashboard.DeploymentCheckPolicyView {
	if !supportsReleaseAutomation(app) || !acct.Plan.TrafficSplitAllowed() {
		return nil
	}
	view := &dashboard.DeploymentCheckPolicyView{}
	policy, err := s.readDeploymentCheckPolicy(r.Context(), app.ID)
	if err != nil {
		view.Error = "Deployment checks are temporarily unavailable."
		return view
	}
	view.Revision = policy.Revision
	view.Checks = strings.Join(policy.RequiredChecks, "\n")
	if s.sessions == nil {
		return view
	}
	token, err := middleware.IssueForAuthenticatedNamed(s.sessions, dashboardDeploymentChecksAction, actorAccount(r, acct).ID, dashboardDeploymentChecksCookie)
	if err != nil {
		view.Error = "Deployment check editing is temporarily unavailable."
		return view
	}
	view.CSRF = token
	http.SetCookie(w, &http.Cookie{Name: dashboardDeploymentChecksCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: s.domain != "", SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
	return view
}

func (s *server) dashboardSaveDeploymentChecks(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil || middleware.VerifyAuthenticatedNamed(s.sessions, r, dashboardDeploymentChecksAction, acct.ID, dashboardDeploymentChecksCookie) != nil {
		api.WriteProblem(w, api.ErrValidation("reload the deployment checks page before saving"))
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("expected_revision"), 10, 64)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("the current policy revision is required"))
		return
	}
	checks := []string{}
	for _, line := range strings.Split(r.PostForm.Get("required_checks"), "\n") {
		if check := strings.TrimSpace(line); check != "" {
			checks = append(checks, check)
		}
	}
	app, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || !dashboardAppOwner(r, &acct, app) {
		http.NotFound(w, r)
		return
	}
	slug := url.PathEscape(app.Slug)
	req := api.SetDeploymentCheckPolicyRequest{ExpectedRevision: &revision, RequiredChecks: checks}
	handler := s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deploymentCheckPolicy))
	response := s.forwardDashboardEdgeRuleJSON(r, acct, http.MethodPut, "/v1/apps/"+slug+"/deployment-check-policy", "", req, dashboardJSONHandler(handler))
	if response.Code != http.StatusOK {
		copyMCPAlertProblem(w, response.Code, response.Body.Bytes())
		return
	}
	http.Redirect(w, r, "/dashboard/apps/"+slug+"#deployment-checks", http.StatusSeeOther)
}
