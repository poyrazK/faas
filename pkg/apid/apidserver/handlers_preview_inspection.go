package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

const previewInspectionRoute = "POST /v1/apps/{slug}/preview-request"

type previewInspectionTarget struct {
	root         state.App
	preview      state.App
	production   state.App
	deployment   state.Deployment
	workload     string
	prHead       string
	requiredHead string
}

func (s *server) inspectPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if problem := previewInspectionScope(r, parent); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var input api.PreviewInspection
	if !httpkit.DecodeJSONLimit(w, r, &input, api.DeploymentResponseCheckMaxWireBytes) {
		return
	}
	if err := input.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	target, problem := s.selectPreviewInspection(r.Context(), parent, input, "")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	result, problem := s.inspectPreviewTarget(r, acct, parent, input, target)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func previewInspectionScope(r *http.Request, parent state.App) *api.Problem {
	if middleware.HasScope(r, api.ScopeAdmin, api.ScopeDeployWrite) {
		return nil
	}
	_, key, _, _ := middleware.PrincipalFrom(r)
	if key != nil && key.AppID == parent.ID &&
		middleware.HasScope(r, api.ScopeAgent) && middleware.HasScope(r, api.ScopePreviewsRequest) {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "App-bound preview grant required",
		"this credential must carry previews:request for the parent app")
}

func (s *server) inspectPreviewTarget(r *http.Request, acct state.Account, parent state.App, input api.PreviewInspection, target previewInspectionTarget) (api.PreviewInspectionResult, *api.Problem) {
	ctx := r.Context()
	actor := actorAccount(r, acct)
	if target.production.ID != parent.ID {
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, target.production, previewInspectionRoute); problem != nil {
			return api.PreviewInspectionResult{}, problem
		}
	}
	// Omit GET for compatibility with older gateway versions.
	method := ""
	if input.Method == http.MethodHead {
		method = http.MethodHead
	}
	result, problem := s.probePreviewDeployment(ctx, target.preview, target.deployment, input.Path, method, input.Trace)
	if problem != nil {
		return api.PreviewInspectionResult{}, problem
	}

	// Resolve the same exact deployment again to recheck access and membership
	// before releasing the buffered response. Keep the original PR snapshot.
	current, err := s.store.AppByID(ctx, parent.ID)
	if err != nil || !sameInspectionApp(parent, current) {
		return api.PreviewInspectionResult{}, previewInspectionUnavailable()
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, current, previewInspectionRoute); problem != nil {
		return api.PreviewInspectionResult{}, problem
	}
	input.DeploymentID = target.deployment.ID
	input.PRNumber = target.preview.PreviewPrNumber
	checked, problem := s.selectPreviewInspection(ctx, current, input, target.requiredHead)
	if problem != nil {
		return api.PreviewInspectionResult{}, problem
	}
	if !sameInspectionApp(target.root, checked.root) || !sameInspectionApp(target.preview, checked.preview) ||
		!sameInspectionApp(target.production, checked.production) || target.workload != checked.workload ||
		target.deployment.CommitSHA != checked.deployment.CommitSHA {
		return api.PreviewInspectionResult{}, previewInspectionUnavailable()
	}
	if checked.production.ID != current.ID {
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, checked.production, previewInspectionRoute); problem != nil {
			return api.PreviewInspectionResult{}, problem
		}
	}
	response := previewGuestResponse(target.root, target.deployment, input.Path, result)
	return api.PreviewInspectionResult{
		PreviewRequestResult: response, Trace: s.capturePreviewRequest(ctx, acct, current, target, input.HTTPMethod(), input.Path, result), PRNumber: input.PRNumber, Method: input.HTTPMethod(),
		PRHeadSHA: target.prHead, Workload: target.workload, WorkloadApp: target.production.Slug, WorkloadAppID: target.production.ID,
	}, nil
}

func (s *server) selectPreviewInspection(ctx context.Context, parent state.App, input api.PreviewInspection, requiredHead string) (previewInspectionTarget, *api.Problem) {
	var target previewInspectionTarget
	if parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted {
		return target, previewInspectionUnavailable()
	}
	pr := input.PRNumber
	if input.DeploymentID != "" {
		dep, err := s.store.DeploymentByID(ctx, input.DeploymentID)
		if err != nil {
			return target, previewInspectionLookupProblem(err)
		}
		if dep.PRNumber <= 0 || pr != 0 && pr != dep.PRNumber {
			return target, previewInspectionUnavailable()
		}
		target.deployment, pr = dep, dep.PRNumber
	}
	rootSlug, err := api.PRPreviewSlug(parent.Slug, pr)
	if err != nil {
		return target, api.ErrValidation(err.Error())
	}
	root, err := s.store.AppBySlug(ctx, rootSlug)
	if err != nil {
		return target, previewInspectionLookupProblem(err)
	}
	if !previewInspectionChild(parent, root, pr) {
		return target, previewInspectionUnavailable()
	}
	env, problem := s.previewInspectionEnvironment(ctx, parent, root, pr)
	if problem != nil {
		return target, problem
	}
	member, ok := inspectionMember(env, input.Workload)
	if !ok {
		return target, previewInspectionUnavailable()
	}
	if input.DeploymentID == "" {
		// Take the deployment ID and member commit from the same recorded
		// snapshot, including any pin for a workload that skipped a build.
		if previewset.EvaluateSet(pr, root.ID, env.Members, env.Set.SetupError).Phase != previewset.PhaseLive ||
			!api.ValidDeploymentResponseCheckID(member.DeploymentID) {
			return target, previewInspectionUnavailable()
		}
		dep, err := s.store.DeploymentByID(ctx, member.DeploymentID)
		if err != nil {
			return target, previewInspectionLookupProblem(err)
		}
		if dep.CommitSHA != env.Set.MemberCommit(member.AppID) {
			return target, previewInspectionUnavailable()
		}
		target.deployment = dep
	}
	if target.deployment.AppID != member.AppID {
		return target, previewInspectionUnavailable()
	}
	if requiredHead != "" && (env.Set.CommitSHA != requiredHead || member.DeploymentID != target.deployment.ID ||
		env.Set.MemberCommit(member.AppID) != target.deployment.CommitSHA) {
		return target, api.NewProblem(http.StatusConflict, "deployment_check_target_changed", "Preview target changed",
			"the linked deployment no longer serves the selected pull request head")
	}
	preview := root
	production := parent
	if member.AppID != root.ID {
		preview, err = s.store.AppByID(ctx, member.AppID)
		if err != nil {
			return target, previewInspectionLookupProblem(err)
		}
		production, err = s.store.AppBySlug(ctx, preview.PreviewOfSlug)
		if err != nil {
			return target, previewInspectionLookupProblem(err)
		}
	}
	if !previewInspectionChild(production, preview, pr) || preview.Slug != member.Slug || preview.PreviewOfSlug != member.PreviewOfSlug ||
		preview.AccountID != root.AccountID || preview.OrgID != root.OrgID || preview.ProjectID != root.ProjectID ||
		!inspectionDeploymentLive(preview, target.deployment) || target.deployment.CreatedAt.Before(parent.CreatedAt) ||
		target.deployment.CreatedAt.Before(production.CreatedAt) {
		return target, previewInspectionUnavailable()
	}
	if len(input.AllowedWorkloadAppIDs) > 0 &&
		(!slices.Contains(input.AllowedWorkloadAppIDs, parent.ID) || !slices.Contains(input.AllowedWorkloadAppIDs, production.ID)) {
		return target, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Workload access required", "the preview root and selected workload must be within this connection's app consent")
	}
	target.root, target.preview, target.production = root, preview, production
	target.workload, target.prHead, target.requiredHead = member.WorkloadName, env.Set.CommitSHA, requiredHead
	return target, nil
}

func (s *server) previewInspectionEnvironment(ctx context.Context, parent, root state.App, pr int) (state.PRPreviewEnvironment, *api.Problem) {
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return state.PRPreviewEnvironment{}, api.ErrCapacity("preview environment status is unavailable")
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, root.ID)
	if err != nil {
		return env, previewInspectionLookupProblem(err)
	}
	if env.Set.Closed || env.Set.BranchFallback != "" || env.Set.RootAppID != root.ID || env.Set.PRNumber != pr ||
		!api.ValidSourceConfigurationCommit(env.Set.CommitSHA) {
		return env, previewInspectionUnavailable()
	}
	binding, err := s.store.GitHubBindingForApp(ctx, parent.ID)
	if err != nil {
		return env, previewInspectionLookupProblem(err)
	}
	if binding.AppID != parent.ID || binding.InstallID != env.Set.InstallationID || !strings.EqualFold(binding.RepoFullName, env.Set.RepoFullName) {
		return env, previewInspectionUnavailable()
	}
	return env, nil
}

func inspectionMember(env state.PRPreviewEnvironment, workload string) (previewset.Member, bool) {
	var selected previewset.Member
	for _, member := range env.Members {
		if workload == "" && member.AppID == env.Set.RootAppID || workload != "" && member.WorkloadName == workload {
			if selected.AppID != "" {
				return previewset.Member{}, false
			}
			selected = member
		}
	}
	return selected, selected.AppID != "" && selected.WorkloadName != ""
}

func previewInspectionChild(parent, app state.App, pr int) bool {
	slug, err := api.PRPreviewSlug(parent.Slug, pr)
	return err == nil && parent.Status != state.AppDeleted && parent.PreviewOfSlug == "" && app.Slug == slug &&
		app.PreviewOfSlug == parent.Slug && app.PreviewPrNumber == pr && app.PreviewPrState == state.PreviewPrStateOpen &&
		app.Status != state.AppDeleted && app.AccountID == parent.AccountID && app.OrgID == parent.OrgID &&
		app.ProjectID == parent.ProjectID && (app.PreviewExpiresAt == nil || app.PreviewExpiresAt.After(time.Now()))
}

func inspectionDeploymentLive(app state.App, dep state.Deployment) bool {
	return app.AcceptsRequestInvocations() && dep.AppID == app.ID && dep.Kind == state.DeploymentKindPreview &&
		dep.Status == state.DeployLive && dep.DeletedAt == nil && dep.PRNumber == app.PreviewPrNumber && api.ValidSourceConfigurationCommit(dep.CommitSHA)
}

func sameInspectionApp(before, after state.App) bool {
	return before.ID == after.ID && before.Slug == after.Slug && before.AccountID == after.AccountID &&
		before.OrgID == after.OrgID && before.ProjectID == after.ProjectID && after.Status != state.AppDeleted
}

func previewInspectionUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "preview_request_unavailable", "Preview deployment unavailable", "select a serving workload of an open GitHub pull request preview")
}

func previewInspectionLookupProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		return previewInspectionUnavailable()
	}
	return api.ErrCapacity("could not resolve the selected preview deployment")
}
