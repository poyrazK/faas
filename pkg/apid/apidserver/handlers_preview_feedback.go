package apidserver

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardPreviewFeedbackRoute  = "POST /dashboard/apps/{slug}/deployments/{id}/preview-feedback"
	dashboardPreviewFeedbackCookie = "faas_csrf_preview_feedback"
)

func previewFeedbackMember(app state.App, env state.PRPreviewEnvironment) bool {
	return env.Set.RootAppID == app.ID && env.Set.PRNumber == app.PreviewPrNumber &&
		env.Set.BranchFallback == "" && len(env.Members) == 1 && env.Members[0].AppID == app.ID
}

func (s *server) readPreviewFeedback(r *http.Request, app state.App, env state.PRPreviewEnvironment) (*api.PreviewFeedback, error) {
	store, ok := s.store.(state.PRPreviewFeedbackStore)
	if !ok || !previewFeedbackMember(app, env) {
		return nil, nil
	}
	feedback, err := store.ListPRPreviewFeedback(r.Context(), app.ID)
	if err != nil {
		return nil, err
	}
	feedback.ReviewURL = api.PreviewFeedbackReviewURL(s.platformHost(), app.Slug, env.Members[0].DeploymentID)
	return &feedback, nil
}

func (s *server) dashboardPreviewFeedback(w http.ResponseWriter, r *http.Request, actor state.Account, app state.App, dep state.Deployment, view *dashboard.PreviewResponseView) bool {
	post := r.Pattern == dashboardPreviewFeedbackRoute
	reader, readable := s.store.(state.PRPreviewEnvironmentReader)
	store, writable := s.store.(state.PRPreviewFeedbackStore)
	if !readable || !writable {
		if post {
			api.WriteProblem(w, api.ErrCapacity("preview feedback is unavailable"))
		}
		return !post
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, app, dashboardPreviewFeedbackRoute); problem != nil {
		if post {
			api.WriteProblem(w, problem)
		}
		return !post
	}
	env, err := reader.PRPreviewEnvironmentByRoot(r.Context(), app.ID)
	if err != nil || !previewFeedbackMember(app, env) {
		if post {
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				api.WriteProblem(w, api.ErrCapacity("could not load the preview"))
			} else {
				previewEnvironmentNotFound(w)
			}
		}
		return !post
	}
	exactReview := "/dashboard/apps/" + app.Slug + "/deployments/" + dep.ID
	action := "preview_feedback_" + dep.ID
	if post {
		r.Body = http.MaxBytesReader(w, r.Body, 12<<10)
		if !s.verifyDashboardConfigCSRF(w, r, action, dashboardPreviewFeedbackCookie, actor.ID) {
			return false
		}
		if problem := mutatePreviewFeedback(r, store, actor.ID, app.ID, dep.ID); problem != nil {
			api.WriteProblem(w, problem)
		} else {
			http.Redirect(w, r, exactReview+"#preview-feedback", http.StatusSeeOther)
		}
		return false
	}
	feedback, err := s.readPreviewFeedback(r, app, env)
	if err != nil {
		view.FeedbackUnavailable = true
		return true
	}
	view.Feedback = feedback
	if env.Set.Closed || dep.Status != state.DeployLive || app.PreviewPrState != state.PreviewPrStateOpen {
		return true
	}
	if token, err := middleware.IssueForAuthenticatedNamed(s.sessions, action, actor.ID, dashboardPreviewFeedbackCookie); err == nil {
		view.FeedbackAction = exactReview + "/preview-feedback"
		view.FeedbackCSRF = token
		view.NewFeedbackID = uuid.NewString()
		view.CanResolveFeedback = env.Set.CommitSHA == dep.CommitSHA && env.Members[0].DeploymentID == dep.ID
		http.SetCookie(w, &http.Cookie{Name: dashboardPreviewFeedbackCookie, Value: token, Path: view.FeedbackAction, HttpOnly: true, Secure: true,
			SameSite: http.SameSiteLaxMode, MaxAge: int(middleware.DefaultCSRFTTL.Seconds())})
	}
	return true
}

func mutatePreviewFeedback(r *http.Request, store state.PRPreviewFeedbackStore, actor, appID, deploymentID string) *api.Problem {
	id, err := uuid.Parse(r.PostFormValue("thread_id"))
	if err != nil {
		return api.ErrValidation("a valid feedback thread ID is required")
	}
	switch r.PostFormValue("operation") {
	case "create":
		path := strings.TrimSpace(r.PostFormValue("path"))
		raw := r.PostFormValue("note")
		note := strings.TrimSpace(safetext.Clean(raw))
		if !api.ValidPreviewReviewPath(path) || !utf8.ValidString(path) || !utf8.ValidString(raw) || note == "" || len(note) > api.PreviewFeedbackNoteMaxBytes {
			return api.ErrValidation("use an app-relative path without a query and a note up to 1024 bytes")
		}
		err = store.CreatePRPreviewFeedback(r.Context(), appID, actor, api.PreviewFeedbackThread{ID: id.String(), Path: path, Note: note, DeploymentID: deploymentID})
	case "resolve":
		err = store.ResolvePRPreviewFeedback(r.Context(), appID, actor, id.String(), deploymentID)
	default:
		return api.ErrValidation("choose create or resolve")
	}
	if errors.Is(err, state.ErrConflict) {
		return api.NewProblem(http.StatusConflict, "preview_feedback_target_changed", "Feedback target changed",
			"open the current deployment to review this thread and try again")
	}
	if err != nil {
		return api.ErrCapacity("could not save preview feedback")
	}
	return nil
}
