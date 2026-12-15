package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/previewbrowserworkflow"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) planPreviewBrowserRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	root, ok := s.loadPreviewForStatus(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.PreviewBrowserRetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	if problem := s.authorizePreviewBrowserRetryParent(r, acct, root, req.ParentApp, r.Pattern); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := s.store.(state.PreviewBrowserRetryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview browser retry storage is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	p, _, _, problem := s.previewBrowserRetryTarget(ctx, r, acct, root)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	p, err := store.PlanPreviewBrowserRetry(ctx, p)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not save the browser retry review"))
		return
	}
	writePreviewBrowserRetry(w, p)
}

func (s *server) applyPreviewBrowserRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.PreviewBrowserRetryRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	root, p, store, ok := s.loadPreviewBrowserRetry(w, r, acct, req.ParentApp)
	if !ok {
		return
	}
	if p.Status != api.PreviewBrowserRetryPlanned {
		writePreviewBrowserRetry(w, s.observePreviewBrowserRetry(r.Context(), store, p))
		return
	}
	if !p.ExpiresAt.After(time.Now()) {
		api.WriteProblem(w, stalePreviewBrowserRetry())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	current, selection, access, problem := s.previewBrowserRetryTarget(ctx, r, acct, root)
	if problem != nil {
		if latest, err := store.GetPreviewBrowserRetry(ctx, p.AccountID, p.RootAppID, p.ID); err == nil &&
			latest.Status != api.PreviewBrowserRetryPlanned {
			writePreviewBrowserRetry(w, s.observePreviewBrowserRetry(r.Context(), store, latest))
			return
		}
		api.WriteProblem(w, problem)
		return
	}
	if current.SelectionSHA != p.SelectionSHA || current.Job != p.Job || current.InstallationID != p.InstallationID ||
		current.Workflow != p.Workflow || current.CommitSHA != p.CommitSHA || current.Repository != p.Repository {
		api.WriteProblem(w, stalePreviewBrowserRetry())
		return
	}
	provider, ok := s.githubd.(githubdgrpc.CIPullRequestService)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("GitHub pull request lookup is unavailable"))
		return
	}
	pr, err := provider.GetCIPullRequest(ctx, root.AccountID, p.InstallationID, p.Repository, int64(selection.Set.PRNumber))
	if err != nil || !pr.Valid(int64(selection.Set.PRNumber)) {
		api.WriteProblem(w, api.ErrCapacity("could not confirm the current GitHub pull request head"))
		return
	}
	if pr.State != "open" || pr.HeadSHA != p.CommitSHA || pr.HeadRepositoryID != pr.BaseRepositoryID ||
		!strings.EqualFold(pr.HeadRepository, p.Repository) || !strings.EqualFold(pr.BaseRepository, p.Repository) {
		api.WriteProblem(w, stalePreviewBrowserRetry())
		return
	}
	id, err := strconv.ParseInt(p.Job.GitHubDeploymentID, 10, 64)
	if err != nil {
		api.WriteProblem(w, stalePreviewBrowserRetry())
		return
	}
	claimed, err := store.ClaimPreviewBrowserRetry(ctx, p, selection, id)
	if !claimed || err != nil {
		if latest, readErr := store.GetPreviewBrowserRetry(ctx, p.AccountID, p.RootAppID, p.ID); readErr == nil &&
			latest.Status != api.PreviewBrowserRetryPlanned {
			writePreviewBrowserRetry(w, s.observePreviewBrowserRetry(r.Context(), store, latest))
			return
		}
		if err != nil && !errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrCapacity("could not reserve the reviewed browser retry"))
		} else {
			api.WriteProblem(w, stalePreviewBrowserRetry())
		}
		return
	}

	// The claim has committed. Finish this one bounded provider request
	// and persist its acknowledgement even if the caller disconnects.
	send, stop := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
	defer stop()
	status, sendErr := githubd.RequestActionsJobRerun(send, access.client, access.token, p.Repository, p.Job.JobID)
	p.Status = api.PreviewBrowserRetryUnknown
	if sendErr == nil {
		switch status {
		case http.StatusCreated:
			p.Status = api.PreviewBrowserRetryAccepted
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
			p.Status = api.PreviewBrowserRetryRejected
		}
	}
	settle, finish := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer finish()
	if p.Status != api.PreviewBrowserRetryUnknown {
		if err := store.SetPreviewBrowserRetryStatus(settle, p, p.Status); err != nil {
			p.Status = api.PreviewBrowserRetryUnknown
		}
	}
	if stored, err := store.GetPreviewBrowserRetry(settle, p.AccountID, p.RootAppID, p.ID); err == nil {
		p = stored
	}
	s.audit.Emit(settle, "github.preview_browser.retry", &p.AccountID, map[string]any{
		"preview_id": p.RootAppID, "retry_id": p.ID, "deployment_id": p.Job.DeploymentID,
		"run_id": p.Job.RunID, "job_id": p.Job.JobID, "status": p.Status,
	})
	writePreviewBrowserRetry(w, p)
}

func (s *server) getPreviewBrowserRetry(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, p, store, ok := s.loadPreviewBrowserRetry(w, r, acct, "")
	if ok {
		writePreviewBrowserRetry(w, s.observePreviewBrowserRetry(r.Context(), store, p))
	}
}

func (s *server) loadPreviewBrowserRetry(w http.ResponseWriter, r *http.Request, acct state.Account,
	parent string) (state.App, state.PreviewBrowserRetry, state.PreviewBrowserRetryStore, bool) {
	var p state.PreviewBrowserRetry
	root, ok := s.loadPreviewForStatus(w, r, acct, r.PathValue("slug"))
	if !ok {
		return root, p, nil, false
	}
	if problem := s.authorizePreviewBrowserRetryParent(r, acct, root, parent, r.Pattern); problem != nil {
		api.WriteProblem(w, problem)
		return root, p, nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("provide a browser retry review ID"))
		return root, p, nil, false
	}
	store, ok := s.store.(state.PreviewBrowserRetryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview browser retry storage is unavailable"))
		return root, p, nil, false
	}
	p, err = store.GetPreviewBrowserRetry(r.Context(), root.AccountID, root.ID, id.String())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Preview browser retry not found", "Use the review or receipt for this preview."))
		return root, p, nil, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the browser retry receipt"))
		return root, p, nil, false
	}
	if problem := s.authorizeBrowserFixWorkloads(r, actorAccount(r, acct), root, api.PreviewBrowserCheck{Workloads: p.Workloads}); problem != nil {
		api.WriteProblem(w, problem)
		return root, p, nil, false
	}
	return root, p, store, true
}

func (s *server) authorizePreviewBrowserRetryParent(r *http.Request, acct state.Account, root state.App, expected, route string) *api.Problem {
	if root.PreviewOfSlug == "" || root.PreviewPrNumber <= 0 || expected != "" && expected != root.PreviewOfSlug {
		return stalePreviewBrowserRetry()
	}
	parent, err := s.store.AppBySlug(r.Context(), root.PreviewOfSlug)
	if err != nil || parent.AccountID != root.AccountID || parent.ProjectID != root.ProjectID ||
		parent.OrgID != root.OrgID || parent.Status == state.AppDeleted || parent.PreviewOfSlug != "" {
		return stalePreviewBrowserRetry()
	}
	_, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, acct), parent, route)
	return problem
}

func (s *server) previewBrowserRetryTarget(ctx context.Context, r *http.Request, acct state.Account, root state.App) (
	p state.PreviewBrowserRetry, selection state.PreviewBrowserSelection, access previewBrowserGitHubAccess, problem *api.Problem) {
	reader, canRead := s.store.(state.PRPreviewEnvironmentReader)
	triggers, canResolve := s.store.(state.PreviewBrowserJobReader)
	checks, canReadChecks := s.store.(state.PreviewEnvironmentBrowserStore)
	if !canRead || !canResolve || !canReadChecks {
		return p, selection, access, api.ErrCapacity("preview browser retry is unavailable")
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, root.ID)
	if errors.Is(err, state.ErrNotFound) {
		return p, selection, access, stalePreviewBrowserRetry()
	}
	if err != nil {
		return p, selection, access, api.ErrCapacity("could not read the current preview")
	}
	selection = state.SelectPreviewBrowserWorkloads(env.Set, env.Members)
	if selection.SHA == "" || env.Set.BrowserWorkflow == "" || root.PreviewPrState != state.PreviewPrStateOpen {
		return p, selection, access, stalePreviewBrowserRetry()
	}
	if problem := s.authorizeBrowserFixWorkloads(r, actorAccount(r, acct), root, api.PreviewBrowserCheck{Workloads: selection.Workloads}); problem != nil {
		return p, selection, access, problem
	}
	status, access := s.previewBrowserPrerequisite(ctx, root.AccountID, root.PreviewOfSlug, env.Set)
	if status == api.PreviewBrowserSetupUnknown {
		return p, selection, access, api.ErrCapacity("could not verify the current browser workflow in GitHub")
	}
	if status != api.PreviewBrowserSetupWaiting || !access.tracksJobs ||
		!previewbrowserworkflow.CanRerun(access.workflow, root.PreviewOfSlug, env.Set.BrowserSpec) {
		return p, selection, access, api.NewProblem(http.StatusConflict, "preview_browser_retry_workflow",
			"Browser workflow is ineligible for retry", "Review and commit the Gregale-generated browser job with no downstream jobs.")
	}
	if !access.actionsWrite {
		return p, selection, access, api.NewProblem(http.StatusForbidden, "github_actions_write_required",
			"GitHub Actions write access required", "Grant Actions write to the GitHub App installation, or rerun the job from GitHub.")
	}
	current, err := checks.CurrentPreviewEnvironmentBrowserCheck(ctx, selection)
	if err != nil {
		return p, selection, access, api.ErrCapacity("could not read the current browser result")
	}
	deployments, err := triggers.PreviewBrowserJobTriggers(ctx, selection)
	if err != nil {
		return p, selection, access, api.ErrCapacity("could not resolve the GitHub deployment for the browser retry")
	}
	job, err := githubd.ReadPreviewBrowserJob(ctx, access.client, access.token, env.Set.RepoFullName,
		env.Set.BrowserWorkflow, env.Set.CommitSHA, deployments)
	if err != nil {
		return p, selection, access, api.ErrCapacity("could not verify the current GitHub browser job")
	}
	if job == nil || job.JobID == "" || (job.Status != api.PreviewBrowserJobFailed && job.Status != api.PreviewBrowserJobCancelled) {
		return p, selection, access, stalePreviewBrowserRetry()
	}
	if current != nil {
		if current.WorkflowRunID != job.RunID || current.RunAttempt > job.Attempt || current.Outcome != api.PreviewBrowserCheckFailed {
			return p, selection, access, stalePreviewBrowserRetry()
		}
		if current.RunAttempt == job.Attempt && job.Status == api.PreviewBrowserJobFailed {
			job.Status = api.PreviewBrowserCheckFailed
		}
	}
	p = state.PreviewBrowserRetry{
		AccountID: root.AccountID, RootAppID: root.ID, SelectionSHA: selection.SHA, InstallationID: env.Set.InstallationID,
		PreviewBrowserRetry: api.PreviewBrowserRetry{
			Preview: root.Slug, ParentApp: root.PreviewOfSlug, Repository: env.Set.RepoFullName, Workflow: env.Set.BrowserWorkflow,
			CommitSHA: env.Set.CommitSHA, Job: *job, Workloads: selection.Workloads, NextAttempt: job.Attempt + 1,
		},
	}
	return p, selection, access, nil
}

func (s *server) observePreviewBrowserRetry(ctx context.Context, store state.PreviewBrowserRetryStore, p state.PreviewBrowserRetry) state.PreviewBrowserRetry {
	if s.githubd == nil || p.Status != api.PreviewBrowserRetryUnknown && p.Status != api.PreviewBrowserRetryAccepted {
		return p
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	token, _, err := s.githubd.MintInstallationToken(ctx, p.AccountID, p.InstallationID)
	if err != nil || token == "" {
		return p
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	observed, err := githubd.ObservePreviewBrowserRetry(ctx, client, token, p.PreviewBrowserRetry)
	if err == nil && observed {
		p.Status = api.PreviewBrowserRetryObserved
		_ = store.SetPreviewBrowserRetryStatus(ctx, p, p.Status)
	}
	return p
}

func stalePreviewBrowserRetry() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_browser_retry_stale", "The reviewed browser retry is unavailable",
		"Inspect the current preview and review its exact failed browser job again.")
}

func writePreviewBrowserRetry(w http.ResponseWriter, p state.PreviewBrowserRetry) {
	w.Header().Set("Cache-Control", "no-store")
	if p.Status == api.PreviewBrowserRetryObserved {
		p.AttemptURL = fmt.Sprintf("https://github.com/%s/actions/runs/%s/attempts/%d", p.Repository, p.Job.RunID, p.NextAttempt)
	}
	writeJSON(w, http.StatusOK, p.PreviewBrowserRetry)
}
