package apidserver

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/previewregression"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const dashboardPreviewRegressionRoute = "GET /dashboard/apps/{slug}/deployments/{id}/preview-regression"

func (s *server) dashboardPreviewRegression(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	request := previewregression.Request{FailedDeploymentID: r.PathValue("id")}
	if request.Validate() != nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	app, err := s.store.AppBySlug(ctx, r.PathValue("slug"))
	owner := actor
	if err != nil || !dashboardAppOwner(r, &owner, app) {
		http.NotFound(w, r)
		return
	}
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted ||
		parent.AccountID != app.AccountID || parent.OrgID != app.OrgID || parent.ProjectID != app.ProjectID {
		http.NotFound(w, r)
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, dashboardPreviewRegressionRoute); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	failed, err := s.store.DeploymentByID(ctx, request.FailedDeploymentID)
	preview := api.AppResponse{ID: app.ID, Slug: app.Slug, PreviewOfSlug: app.PreviewOfSlug, PreviewPRNumber: app.PreviewPrNumber}
	anchor := regressionDeployment(failed)
	if err != nil || previewregression.ValidateTarget(preview, request, anchor) != nil {
		http.NotFound(w, r)
		return
	}
	var history []api.DeploymentResponse
	if failed.Revision > 1 {
		rows, err := s.listDeploymentsForAppBefore(ctx, preview.ID, previewregression.HistoryBefore(failed.CreatedAt), previewregression.HistoryLimit+1)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read preview deployment history"))
			return
		}
		history = make([]api.DeploymentResponse, 0, len(rows))
		for _, row := range rows {
			history = append(history, regressionDeployment(row))
		}
	}
	result := previewregression.Analyze(preview, anchor, history, "")
	if r.URL.Query().Get("changes") == "1" && result.FirstFailing != nil && result.LastPassing != nil {
		result.SetChanges(api.ReleaseDiff{})
		from, fromErr := s.store.DeploymentByID(ctx, result.LastPassing.DeploymentID)
		to, toErr := s.store.DeploymentByID(ctx, result.FirstFailing.DeploymentID)
		if fromErr == nil && toErr == nil && from.AppID == app.ID && to.AppID == app.ID {
			baseline := api.ReleaseDiffBaseline{Source: api.ReleaseDiffExplicitPair}
			result.SetChanges(s.computeReleaseDiff(ctx, app, &from, to, baseline, false, nil))
		}
	}
	page := struct {
		previewregression.Result
		Reproduction *previewrepro.DeploymentPlan
	}{Result: result}
	if result.FirstFailing != nil {
		for _, deployment := range history {
			if deployment.ID == result.FirstFailing.DeploymentID && deployment.CommitSHA == result.FirstFailing.CommitSHA {
				page.Reproduction = s.dashboardPreviewReproduction(ctx, preview, deployment)
				break
			}
		}
	}
	nonce := httpsec.NonceFromContext(ctx)
	if err := dashboard.Render(w, s.log, nonce, dashboard.Page{Title: "Preview regression", Nonce: nonce,
		Account: dashboardAccountView(owner, 0), Body: "preview_regression", Data: page}); err != nil {
		renderProblem(w, s.log, err)
	}
}

func (s *server) dashboardPreviewReproduction(ctx context.Context, preview api.AppResponse, deployment api.DeploymentResponse) *previewrepro.DeploymentPlan {
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return nil
	}
	env, err := state.PRPreviewWorkloadEnvironment(ctx, reader, preview.ID)
	if err != nil || env.Member(preview.ID) == nil || env.Set.PRNumber != preview.PreviewPRNumber {
		return nil
	}
	plan, _ := previewrepro.ForDeployment(preview, env.Set.RepoFullName, deployment)
	if len(env.Members) > 1 && (plan == nil || plan.RecordedBuild == nil) {
		return nil
	}
	plan.UseReviewHost(s.platformHost())
	return plan
}

func regressionDeployment(d state.Deployment) api.DeploymentResponse {
	return api.DeploymentResponse{ID: d.ID, AppID: d.AppID, Revision: d.Revision, Kind: string(d.Kind), Status: string(d.Status),
		Scope: string(d.Scope), PRNumber: d.PRNumber, CommitSHA: d.CommitSHA, SourceURL: d.SourceURL, SourceRoot: d.SourceRoot,
		StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt}
}
