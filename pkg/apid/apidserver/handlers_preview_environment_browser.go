package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) exchangePreviewEnvironmentBrowserCheck(ctx context.Context, acct state.Account, parentID string,
	claims oidc.Claims, request api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
	var response api.PreviewBrowserCheckGrant
	store, canRecord := s.store.(state.PreviewEnvironmentBrowserStore)
	reader, canRead := s.store.(state.PRPreviewEnvironmentReader)
	if !canRecord || !canRead {
		return response, api.ErrCapacity("preview browser checks are unavailable")
	}
	attempt, err := strconv.ParseInt(claims.RunAttempt, 10, 64)
	if err != nil || attempt <= 0 || request.PRNumber <= 0 || !api.ValidBrowserCheckSpec(request.Spec) {
		return response, api.ErrValidation("use a repository-relative spec and a preview deployment status")
	}
	if request.SpecSHA256 != "" && !api.ValidBrowserSpecDigest(request.SpecSHA256) {
		return response, api.ErrValidation("provide a lowercase SHA-256 digest for the browser spec")
	}
	parent, err := s.store.AppByID(ctx, parentID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	slug, err := api.PRPreviewSlug(parent.Slug, request.PRNumber)
	if err != nil || parent.AccountID != acct.ID || parent.ProjectID == "" || parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted {
		return response, previewVerificationChanged()
	}
	root, err := s.store.AppBySlug(ctx, slug)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	if root.AccountID != acct.ID || root.ProjectID != parent.ProjectID || root.PreviewOfSlug != parent.Slug ||
		root.PreviewPrNumber != request.PRNumber {
		return response, previewVerificationChanged()
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, root.ID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	set := env.Set
	if set.BrowserWorkflow != "" {
		workflow, ref, ok := strings.Cut(claims.WorkflowRef, "@")
		repo, path, hasPath := strings.Cut(workflow, "/.github/workflows/")
		if !ok || ref == "" || !hasPath || !strings.EqualFold(repo, set.RepoFullName) || ".github/workflows/"+path != set.BrowserWorkflow ||
			!api.ValidBrowserSpecDigest(request.SpecSHA256) {
			return response, previewVerificationChanged()
		}
	}
	selection := state.SelectPreviewBrowserWorkloads(set, env.Members)
	if selection.SHA == "" || set.PRNumber != request.PRNumber || set.CommitSHA != claims.SHA ||
		!strings.EqualFold(set.RepoFullName, claims.Repository) || set.BrowserSpec != request.Spec ||
		!slices.ContainsFunc(selection.Workloads, func(w api.PreviewBrowserWorkload) bool {
			return w.DeploymentID == request.DeploymentID && w.CommitSHA == claims.SHA
		}) {
		return response, previewVerificationChanged()
	}
	checks, err := state.ReadNativePRPreviewWorkloadVerifications(ctx, s.store, set, env.Members, dashboardAPIHost(s.platformHost()))
	if err != nil {
		return response, api.ErrCapacity("could not read the workload response checks")
	}
	ready := previewset.EvaluateSet(set.PRNumber, set.RootAppID, env.Members, set.SetupError)
	if state.ApplyPRPreviewWorkloadVerifications(ready, set.PRNumber, checks).Phase != previewset.PhaseLive {
		return response, previewVerificationChanged()
	}
	check := api.PreviewBrowserCheck{ID: request.CheckID, CommitSHA: set.CommitSHA, Repository: set.RepoFullName,
		DeploymentID: request.DeploymentID, WorkflowRunID: claims.RunID, RunAttempt: attempt,
		Spec: set.BrowserSpec, SpecSHA256: request.SpecSHA256, Workloads: selection.Workloads, UpdatedAt: time.Now().UTC()}
	var grants []state.PreviewBrowserGrant
	if request.Outcome == "" {
		if request.CheckID != "" || request.ObservedDeployment != "" || len(request.ObservedWorkloads) != 0 || request.FirstFailure != "" {
			return response, api.ErrValidation("send observations only when completing a browser check")
		}
		check.Outcome = api.PreviewBrowserCheckRunning
		var problem *api.Problem
		response.WorkloadAccess, grants, problem = s.previewEnvironmentBrowserAccess(ctx, acct, root, env, selection, check.UpdatedAt)
		if problem != nil {
			return api.PreviewBrowserCheckGrant{}, problem
		}
	} else {
		if problem := validatePreviewEnvironmentBrowserResult(request, selection); problem != nil {
			return response, problem
		}
		check.Outcome, check.FirstFailure = request.Outcome, request.FirstFailure
		check.ObservedWorkloads = slices.Clone(request.ObservedWorkloads)
		slices.Sort(check.ObservedWorkloads)
	}
	response.Check, err = store.RecordPreviewEnvironmentBrowserCheck(ctx, selection, request.GitHubDeploymentID, check, grants)
	if err != nil {
		return api.PreviewBrowserCheckGrant{}, previewBrowserCheckStoreProblem(err)
	}
	// The CI grant reports the result. Reading captured diagnostics requires
	// the preview request log permissions on the signed-in surfaces.
	response.Check.FailedRequest = nil
	return response, nil
}

func validatePreviewEnvironmentBrowserResult(request api.PreviewBrowserCheckRequest, selection state.PreviewBrowserSelection) *api.Problem {
	if _, err := uuid.Parse(request.CheckID); err != nil || request.ObservedDeployment != "" ||
		len(request.ObservedWorkloads) > len(selection.Workloads) {
		return api.ErrValidation("provide the browser check ID and the observed workload deployment IDs")
	}
	seen := make(map[string]bool, len(request.ObservedWorkloads))
	for _, id := range request.ObservedWorkloads {
		if seen[id] || !slices.ContainsFunc(selection.Workloads, func(w api.PreviewBrowserWorkload) bool { return w.DeploymentID == id }) {
			return api.ErrValidation("browser observations must match the selected workload releases")
		}
		seen[id] = true
	}
	switch request.Outcome {
	case api.PreviewBrowserCheckPassed:
		if len(seen) == len(selection.Workloads) && request.FirstFailure == "" {
			return nil
		}
	case api.PreviewBrowserCheckFailed:
		if api.ValidPreviewBrowserCheckTitle(request.FirstFailure) {
			return nil
		}
	}
	return api.ErrValidation("a passing check must observe every workload and a failed check must name the first failure")
}

func (s *server) previewEnvironmentBrowserAccess(ctx context.Context, acct state.Account, root state.App,
	env state.PRPreviewEnvironment, selection state.PreviewBrowserSelection, now time.Time) ([]api.PreviewBrowserAccess, []state.PreviewBrowserGrant, *api.Problem) {
	var access []api.PreviewBrowserAccess
	var grants []state.PreviewBrowserGrant
	for i, workload := range selection.Workloads {
		app, err := s.store.AppByID(ctx, env.Members[i].AppID)
		if problem := previewBrowserCheckLookupProblem(err); problem != nil {
			return nil, nil, problem
		}
		if app.AccountID != acct.ID || app.ProjectID != root.ProjectID || app.Slug != workload.Preview ||
			app.PreviewOfSlug != workload.ParentApp || !previewBrowserAppEligible(app) {
			return nil, nil, api.NewProblem(http.StatusConflict, "preview_browser_unavailable",
				"Preview browser access unavailable", "all selected workloads must be protected HTTP previews with public ingress")
		}
		deployment, err := s.store.DeploymentByID(ctx, workload.DeploymentID)
		if problem := previewBrowserCheckLookupProblem(err); problem != nil {
			return nil, nil, problem
		}
		if deployment.AppID != app.ID || deployment.CommitSHA != workload.CommitSHA ||
			deployment.Status != state.DeployLive || deployment.DeletedAt != nil {
			return nil, nil, previewVerificationChanged()
		}
		address, err := s.mcpReadinessPreview(ctx, app, deployment)
		if err != nil {
			return nil, nil, api.ErrCapacity("could not resolve an exact workload hostname")
		}
		link, err := url.Parse(address)
		if err != nil || link.Host == "" || link.Scheme != "https" {
			return nil, nil, api.ErrCapacity("the exact workload hostname is unavailable")
		}
		expires := now.Add(previewBrowserCheckTTL)
		if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.Before(expires) {
			expires = *app.PreviewExpiresAt
		}
		probePath, err := s.previewBrowserProbePath(ctx, app, deployment, nil)
		if err != nil {
			return nil, nil, api.ErrCapacity("could not resolve a workload browser probe path")
		}
		token := previewaccess.NewToken()
		link.Path, link.Fragment = previewaccess.AccessPath, token
		access = append(access, api.PreviewBrowserAccess{PreviewBrowserWorkload: workload, AccessURL: link.String(), ProbePath: probePath})
		grants = append(grants, state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: deployment.ID,
			TokenDigest: previewaccess.TokenDigest(token), ExpiresAt: expires})
	}
	return access, grants, nil
}

func (s *server) getPreviewEnvironmentBrowserCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadPreviewForStatus(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("provide an exact browser check ID"))
		return
	}
	store, ok := s.store.(state.PreviewEnvironmentBrowserStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview browser evidence is unavailable"))
		return
	}
	check, err := store.PreviewEnvironmentBrowserCheck(r.Context(), app.ID, id.String())
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the browser check"))
		return
	}
	if check == nil || app.PreviewOfSlug == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "preview_browser_check_not_found", "Browser check not found", "choose a recorded check for this preview"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.projectBrowserCheck(r, acct, app, check))
}
