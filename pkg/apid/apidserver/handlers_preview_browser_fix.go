package apidserver

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const dashboardPreviewBrowserFixRoute = "GET /dashboard/apps/{slug}/deployments/{id}/" + api.PreviewBrowserFixReviewPage
const dashboardPreviewBrowserFixTrackRoute = "GET /dashboard/apps/{slug}/deployments/{id}/" + previewrepro.BrowserFixTrackingPage

func (s *server) getPreviewBrowserFix(w http.ResponseWriter, r *http.Request, actor state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadPreviewForStatus(w, r, actor, r.PathValue("slug"))
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	commit, check := query["fix_commit_sha"], query["fix_browser_check_id"]
	if err != nil || len(commit) > 1 || len(check) > 1 || len(query) != len(commit)+len(check) {
		api.WriteProblem(w, api.ErrValidation("provide one fix commit, one fix browser check ID, or both"))
		return
	}
	req := api.PreviewBrowserFixRequest{FailedCheckID: r.PathValue("id"), FixCommitSHA: query.Get("fix_commit_sha"),
		FixCheckID: query.Get("fix_browser_check_id")}
	comparison, problem := s.comparePreviewBrowserFix(r, actor, app, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, comparison)
}

func (s *server) comparePreviewBrowserFix(r *http.Request, actor state.Account, root state.App,
	req api.PreviewBrowserFixRequest) (api.PreviewBrowserFixComparison, *api.Problem) {
	var out api.PreviewBrowserFixComparison
	if err := req.Validate(); err != nil {
		return out, api.ErrValidation(err.Error())
	}
	store, ok := s.store.(state.PreviewBrowserFixStore)
	if !ok {
		return out, api.ErrCapacity("browser fix verification is unavailable")
	}
	ctx := r.Context()
	missing := api.NewProblem(http.StatusNotFound, "preview_browser_check_not_found",
		"Browser check not found", "choose browser runs from this preview environment")
	if root.PreviewOfSlug == "" {
		return out, missing
	}
	before, err := store.PreviewEnvironmentBrowserCheck(ctx, root.ID, req.FailedCheckID)
	if err != nil {
		return out, api.ErrCapacity("could not read the failed browser check")
	}
	if before == nil || before.Outcome != api.PreviewBrowserCheckFailed {
		return out, missing
	}
	actor = actorAccount(r, actor)
	if problem := s.authorizeBrowserFixWorkloads(r, actor, root, *before); problem != nil {
		return out, problem
	}
	if req.FixCommitSHA == before.CommitSHA {
		return out, api.ErrValidation("choose a fix commit distinct from the failed browser check")
	}
	after, err := store.PreviewBrowserFixCandidate(ctx, root.ID, req)
	if err != nil {
		return out, api.ErrCapacity("could not read the fix browser check")
	}
	if after == nil && req.FixCheckID != "" {
		return out, missing
	}
	out = state.ComparePreviewBrowserFix(root.Slug, req, *before, after)
	if after != nil {
		if problem := s.authorizeBrowserFixWorkloads(r, actor, root, *after); problem != nil {
			return api.PreviewBrowserFixComparison{}, problem
		}
		out.ComparisonURL = api.PreviewBrowserFixReviewURL(s.platformHost(), root.Slug, *before, *after)
	}
	return out, nil
}

func (s *server) authorizeBrowserFixWorkloads(r *http.Request, actor state.Account, root state.App, check api.PreviewBrowserCheck) *api.Problem {
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview workload not found",
		"access to the recorded preview workloads is required")
	hasRoot := false
	for _, workload := range check.Workloads {
		slug, err := api.PRPreviewSlug(workload.ParentApp, root.PreviewPrNumber)
		if err != nil || slug != workload.Preview {
			return missing
		}
		parent, err := s.store.AppBySlug(r.Context(), workload.ParentApp)
		if err != nil || parent.Status == state.AppDeleted || parent.PreviewOfSlug != "" ||
			parent.AccountID != root.AccountID || parent.OrgID != root.OrgID || parent.ProjectID != root.ProjectID {
			return missing
		}
		if _, problem := appaccess.AuthorizeRoute(r.Clone(r.Context()), s.store, nil, actor, parent, "GET /v1/apps/{slug}"); problem != nil {
			return problem
		}
		hasRoot = hasRoot || (workload.Preview == root.Slug && workload.ParentApp == root.PreviewOfSlug)
	}
	if !hasRoot {
		return missing
	}
	return nil
}

func (s *server) dashboardPreviewBrowserFix(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	root, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
	owner := actor
	if err != nil || !dashboardAppOwner(r, &owner, root) {
		http.NotFound(w, r)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	tracking := r.Pattern == dashboardPreviewBrowserFixTrackRoute
	fixSelector := "fix_browser_check"
	if tracking {
		fixSelector = "commit"
	}
	failed, fix := query["failed_browser_check"], query[fixSelector]
	if err != nil || len(query) != 2 || len(failed) != 1 || len(fix) != 1 || fix[0] == "" {
		http.NotFound(w, r)
		return
	}
	req := api.PreviewBrowserFixRequest{FailedCheckID: failed[0]}
	if tracking {
		req.FixCommitSHA = fix[0]
	} else {
		req.FixCheckID = fix[0]
	}
	out, problem := s.comparePreviewBrowserFix(r, actor, root, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	selected, title := out.After, "Browser fix comparison"
	if tracking {
		selected, title = &out.Before, "Track browser fix"
	}
	if selected == nil || !slices.ContainsFunc(selected.Workloads, func(workload api.PreviewBrowserWorkload) bool {
		return workload.Preview == root.Slug && workload.DeploymentID == r.PathValue("id")
	}) {
		http.NotFound(w, r)
		return
	}
	nonce := httpsec.NonceFromContext(r.Context())
	data := struct {
		api.PreviewBrowserFixComparison
		Tracking bool
	}{out, tracking}
	if err := dashboard.Render(w, s.log, nonce, dashboard.Page{Title: title,
		Body: "preview_browser_fix", Nonce: nonce, Data: data}); err != nil {
		renderProblem(w, s.log, err)
	}
}
