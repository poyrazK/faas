package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) retryPreviewConfiguration(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.PreviewConfigurationRetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 || req.ParentApp != "" && req.ParentApp != app.PreviewOfSlug {
		previewEnvironmentNotFound(w)
		return
	}
	reader, readable := s.store.(state.PRPreviewEnvironmentReader)
	queue, writable := optional.As[state.PRPreviewConfigurationRetryStore](s.store)
	provider, providerReady := s.githubd.(githubdgrpc.CIPullRequestService)
	if !readable || !writable || !providerReady {
		api.WriteProblem(w, api.ErrCapacity("preview configuration retry is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.CIGitHubRPCSeconds*time.Second)
	defer cancel()
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		previewEnvironmentNotFound(w)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the recorded preview head"))
		return
	}
	conf := env.Set.Configuration
	if app.PreviewPrState != state.PreviewPrStateOpen || env.Set.Closed || env.Set.CommitSHA != req.CommitSHA ||
		len(env.Members) != 1 || env.Members[0].AppID != app.ID || env.Members[0].DeploymentID != "" ||
		conf.Report.CommitSHA != req.CommitSHA || conf.Report.Status == api.SourceConfigurationReady || conf.DeliveryID == "" {
		api.WriteProblem(w, previewConfigurationRetryConflict())
		return
	}
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || parent.ID != conf.ParentAppID || parent.AccountID != app.AccountID || parent.ProjectID != app.ProjectID {
		api.WriteProblem(w, previewConfigurationRetryConflict())
		return
	}
	if problem := s.authorizeNamedApp(r, acct, parent); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, parent.ID, app.AccountID)
	if err != nil || binding.InstallID != env.Set.InstallationID || !strings.EqualFold(binding.RepoFullName, env.Set.RepoFullName) {
		api.WriteProblem(w, previewConfigurationRetryConflict())
		return
	}
	pr, err := provider.GetCIPullRequest(ctx, app.AccountID, binding.InstallID, binding.RepoFullName, int64(env.Set.PRNumber))
	if err != nil || !pr.Valid(int64(env.Set.PRNumber)) {
		api.WriteProblem(w, api.ErrCapacity("could not confirm the current GitHub pull request head"))
		return
	}
	if pr.State != "open" || pr.HeadSHA != req.CommitSHA || pr.HeadRepositoryID != pr.BaseRepositoryID ||
		!strings.EqualFold(pr.HeadRepository, env.Set.RepoFullName) || !strings.EqualFold(pr.BaseRepository, env.Set.RepoFullName) {
		api.WriteProblem(w, previewConfigurationRetryConflict())
		return
	}
	if err := queue.RequestPRPreviewConfigurationRetry(ctx, app.AccountID, parent.ID, env.Set); err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, previewConfigurationRetryConflict())
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not queue the preview configuration retry"))
		}
		return
	}
	writeJSON(w, http.StatusAccepted, api.PreviewConfigurationRetryResponse{RootSlug: app.Slug, CommitSHA: req.CommitSHA, Status: "retry_requested"})
}

func previewConfigurationRetryConflict() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_configuration_retry_conflict", "Preview configuration retry unavailable",
		"Inspect the current PR preview and retry only its recorded, blocked head.")
}
