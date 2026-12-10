package apidserver

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

const dashboardPreviewFixTracking = "GET /dashboard/apps/{slug}/deployments/{id}/preview-fix-track"

func (s *server) previewFixTrack(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	preview, err := s.store.AppBySlug(r.Context(), r.PathValue("preview"))
	if err != nil || !previewTrackParent(preview, parent) {
		previewEnvironmentNotFound(w)
		return
	}
	id, commit := r.PathValue("id"), r.PathValue("commit")
	if !api.ValidDeploymentResponseCheckID(id) || !api.ValidSourceConfigurationCommit(commit) {
		api.WriteProblem(w, api.ErrValidation("provide the failed deployment UUID and full fix commit SHA"))
		return
	}
	store, ok := s.store.(state.PRPreviewFixTrackingStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview fix tracking is unavailable"))
		return
	}
	ctx := r.Context()
	var options api.PreviewFixTrackingOptions
	if r.Method == http.MethodPut && r.Body != nil && r.Body != http.NoBody {
		if !httpkit.DecodeJSONLimit(w, r, &options, 1024) {
			return
		}
	}
	track, err := store.PRPreviewFixTrack(ctx, preview.ID, id, commit)
	start := errors.Is(err, state.ErrNotFound) ||
		err == nil && options.PublishComparison && track.PublicationStatus == ""
	if r.Method == http.MethodPut && start {
		before, beforeErr := s.store.DeploymentByID(ctx, id)
		if beforeErr != nil || before.AppID != preview.ID || before.Status != state.DeployFailed || before.CommitSHA == commit {
			api.WriteProblem(w, previewTrackUnavailable())
			return
		}
		reader, ok := s.store.(state.PRPreviewEnvironmentReader)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("preview fix tracking is unavailable"))
			return
		}
		env, envErr := state.PRPreviewWorkloadEnvironment(ctx, reader, preview.ID)
		if envErr != nil || env.Set.Closed || (len(env.Members) > 1 && env.Set.BranchFallback != "") ||
			env.Set.PRNumber != preview.PreviewPrNumber || env.Member(preview.ID) == nil {
			api.WriteProblem(w, previewTrackUnavailable())
			return
		}
		dep := s.deploymentResponseWithBuild(ctx, before, preview)
		plan, planErr := previewrepro.ForDeployment(s.appResponseWithContext(ctx, preview, acct.Plan), env.Set.RepoFullName, dep)
		if planErr != nil || plan.RecordedBuild == nil && (plan.RecordedCheck == nil || plan.RecordedCheck.Verified) {
			api.WriteProblem(w, previewTrackUnavailable())
			return
		}
		if len(env.Members) > 1 && plan.RecordedBuild == nil {
			api.WriteProblem(w, previewTrackUnavailable())
			return
		}
		request := state.PRPreviewFixTrack{AppID: preview.ID, FailedDeploymentID: before.ID, FixCommitSHA: commit}
		if options.PublishComparison {
			request.PublicationStatus = api.PreviewFixPublicationWaiting
		}
		track, err = store.TrackPRPreviewFix(ctx, request)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not start tracking the fix"))
			return
		}
		if options.PublishComparison {
			s.log.InfoContext(ctx, "automatic preview fix publication requested", "actor_account_id", actorAccount(r, acct).ID,
				"preview_app_id", preview.ID, "failed_deployment_id", id, "fix_commit_sha", commit)
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no tracked preview fix")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the tracked fix"))
		return
	}
	response := previewTrackResponse(preview, track)
	if track.PublicationStatus != "" && track.FixDeploymentID != "" {
		after, lookupErr := s.store.DeploymentByID(ctx, track.FixDeploymentID)
		if lookupErr != nil && !errors.Is(lookupErr, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("could not read GitHub publication status"))
			return
		}
		if after.AppID == preview.ID && after.CommitSHA == track.FixCommitSHA && after.PRNumber == track.PRNumber {
			if publication := apihostingreceipt.ReadPreviewFixPublication(after.StageState, track.FailedDeploymentID); publication != nil {
				response.PublicationStatus, response.GitHubCheckURL = publication.Status, publication.GitHubCheckURL
			}
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func previewTrackParent(preview, parent state.App) bool {
	slug, err := api.PRPreviewSlug(parent.Slug, preview.PreviewPrNumber)
	return err == nil && slug == preview.Slug && preview.PreviewOfSlug == parent.Slug && parent.PreviewOfSlug == "" &&
		preview.AccountID == parent.AccountID && preview.OrgID == parent.OrgID && preview.ProjectID == parent.ProjectID &&
		preview.Status != state.AppDeleted && parent.Status != state.AppDeleted
}

func previewTrackResponse(app state.App, track state.PRPreviewFixTrack) api.PreviewFixTrackingResponse {
	status := api.PreviewFixTrackWaiting
	if track.FixDeploymentID != "" {
		status = api.PreviewFixTrackSelected
	} else if app.PreviewPrState != state.PreviewPrStateOpen {
		status = api.PreviewFixTrackClosed
	}
	publicationStatus := track.PublicationStatus
	switch {
	case publicationStatus == state.PRPreviewFixPublicationRecorded:
		publicationStatus = apihostingreceipt.PreviewFixPublicationQueued
	case publicationStatus == api.PreviewFixPublicationWaiting && status == api.PreviewFixTrackClosed:
		publicationStatus = apihostingreceipt.PreviewFixPublicationSuperseded
	}
	return api.PreviewFixTrackingResponse{Preview: app.Slug, FailedDeploymentID: track.FailedDeploymentID,
		FixCommitSHA: track.FixCommitSHA, FixDeploymentID: track.FixDeploymentID, Status: status, PublicationStatus: publicationStatus}
}

func previewTrackUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_fix_tracking_unavailable", "Cannot track this preview fix",
		"choose a supported build failure from an open preview workload or a recorded HTTP check failure from a single-app preview, and supply a different fix commit")
}

func (s *server) dashboardTrackedPreviewFix(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	ctx := r.Context()
	id, commit := r.PathValue("id"), r.URL.Query().Get("commit")
	if !api.ValidDeploymentResponseCheckID(id) || !api.ValidSourceConfigurationCommit(commit) {
		http.NotFound(w, r)
		return
	}
	owner := actor
	app, err := s.store.AppBySlug(ctx, r.PathValue("slug"))
	if err != nil || !dashboardAppOwner(r, &owner, app) {
		http.NotFound(w, r)
		return
	}
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || !previewTrackParent(app, parent) {
		http.NotFound(w, r)
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, dashboardPreviewFixTracking); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := s.store.(state.PRPreviewFixTrackingStore)
	if !ok {
		http.NotFound(w, r)
		return
	}
	track, err := store.PRPreviewFixTrack(ctx, app.ID, id, commit)
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the tracked fix"))
		return
	}
	if track.FixDeploymentID != "" {
		link, err := url.Parse(apihostingreceipt.PreviewFixReviewURL(s.platformHost(), app.Slug, track.FailedDeploymentID, track.FixDeploymentID))
		if err != nil || link.Path == "" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, link.RequestURI(), http.StatusSeeOther)
		return
	}
	detail := "Waiting for a deployment of the selected fix commit."
	receipt := previewTrackResponse(app, track)
	if receipt.Status == api.PreviewFixTrackClosed {
		detail = "The preview closed before Gregale recorded a deployment for this commit."
	}
	data := dashboardPreviewFixData{PreviewFixComparison: apihostingreceipt.PreviewFixComparison{
		Preview: app.Slug, PRNumber: app.PreviewPrNumber, Detail: detail,
		Before: apihostingreceipt.PreviewFixRelease{DeploymentID: track.FailedDeploymentID},
		After:  apihostingreceipt.PreviewFixRelease{CommitSHA: track.FixCommitSHA},
	}, BeforeURL: api.PreviewDeploymentReviewURL(s.platformHost(), app.Slug, track.FailedDeploymentID), Tracking: true}
	if receipt.PublicationStatus != "" {
		data.Publication = &apihostingreceipt.PreviewFixPublication{Status: receipt.PublicationStatus}
	}
	nonce := httpsec.NonceFromContext(ctx)
	if err := dashboard.Render(w, s.log, nonce, dashboard.Page{Title: "Track preview fix", Nonce: nonce,
		Account: dashboardAccountView(owner, 0), Body: "preview_fix", Data: data}); err != nil {
		renderProblem(w, s.log, err)
	}
}
