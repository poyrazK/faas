package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

const previewBrowserCheckTTL = previewaccess.BrowserCheckGrantTTL

func (s *server) exchangePreviewBrowserCheck(ctx context.Context, account state.Account, parentID string, claims oidc.Claims, request api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
	var response api.PreviewBrowserCheckGrant
	if !api.ValidSourceConfigurationCommit(claims.SHA) || !api.ValidDeploymentResponseCheckID(request.DeploymentID) ||
		request.GitHubDeploymentID <= 0 || request.PRNumber < 0 {
		return response, api.ErrValidation("use the deployment identifiers from a GitHub deployment status")
	}
	if request.Environment {
		return s.exchangePreviewEnvironmentBrowserCheck(ctx, account, parentID, claims, request)
	}
	if request.CheckID != "" || len(request.ObservedWorkloads) != 0 {
		return response, api.ErrValidation("workload observations require an environment browser check")
	}
	if problem := validatePreviewBrowserOutcome(request); problem != nil {
		return response, problem
	}
	if request.PRNumber == 0 {
		return s.exchangeStagedBrowserCheck(ctx, account, parentID, claims, request)
	}
	if request.Spec != "" {
		return response, api.ErrValidation("spec is only used for a staged production check")
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	recorder, canRecord := s.store.(state.PreviewBrowserCheckStore)
	if !ok || !canRecord {
		return response, api.ErrCapacity("preview browser checks are unavailable")
	}
	target, app, problem := s.previewBrowserCheckTarget(ctx, reader, account.ID, parentID, claims, request)
	if problem != nil {
		return response, problem
	}
	check := api.PreviewBrowserCheck{
		CommitSHA: claims.SHA, DeploymentID: request.DeploymentID, Outcome: request.Outcome,
		ObservedDeployment: request.ObservedDeployment, WorkflowRunID: claims.RunID, FirstFailure: request.FirstFailure, UpdatedAt: time.Now().UTC(),
	}
	if request.Outcome == "" {
		check.Outcome = api.PreviewBrowserCheckRunning
		return s.beginPreviewBrowserCheck(ctx, recorder, target, app, check)
	}
	if err := recorder.FinishPreviewBrowserCheck(ctx, target, check); err != nil {
		return response, previewBrowserCheckStoreProblem(err)
	}
	return api.PreviewBrowserCheckGrant{Check: check}, nil
}

func validatePreviewBrowserOutcome(request api.PreviewBrowserCheckRequest) *api.Problem {
	switch request.Outcome {
	case "":
		if request.ObservedDeployment != "" || request.FirstFailure != "" {
			return api.ErrValidation("send results only when completing a browser check")
		}
	case api.PreviewBrowserCheckPassed:
		if request.ObservedDeployment != request.DeploymentID || request.FirstFailure != "" {
			return api.ErrValidation("a passing browser check must identify the deployment observed by Playwright")
		}
	case api.PreviewBrowserCheckFailed:
		if !api.ValidPreviewBrowserCheckTitle(request.FirstFailure) || request.ObservedDeployment != "" &&
			request.ObservedDeployment != request.DeploymentID {
			return api.ErrValidation("a failed browser check requires the first failing test or setup step")
		}
	default:
		return api.ErrValidation("browser outcome must be passed or failed")
	}
	return nil
}

func (s *server) previewBrowserCheckTarget(ctx context.Context, reader state.PRPreviewEnvironmentReader, accountID, parentID string, claims oidc.Claims, request api.PreviewBrowserCheckRequest) (state.PreviewBrowserCheckTarget, state.App, *api.Problem) {
	var target state.PreviewBrowserCheckTarget
	parent, err := s.store.AppByID(ctx, parentID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return target, state.App{}, problem
	}
	if parent.AccountID != accountID || parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted {
		return target, state.App{}, previewVerificationChanged()
	}
	app, err := s.store.AppBySlug(ctx, fmt.Sprintf("pr-%d-%s", request.PRNumber, parent.Slug))
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return target, app, problem
	}
	if app.AccountID != accountID || app.PreviewOfSlug != parent.Slug || app.PreviewPrNumber != request.PRNumber ||
		app.ProjectID != parent.ProjectID || app.PreviewPrState != state.PreviewPrStateOpen || !previewBrowserAppEligible(app) {
		return target, app, previewVerificationChanged()
	}
	env, deployment, problem := selectPreviewVerification(ctx, reader, app, claims.SHA)
	if problem != nil {
		return target, app, problem
	}
	if !strings.EqualFold(claims.Repository, env.Set.RepoFullName) || deployment != request.DeploymentID ||
		len(env.Members) != 1 || env.Set.BranchFallback != "" {
		return target, app, previewVerificationChanged()
	}
	attempt, err := strconv.ParseInt(claims.RunAttempt, 10, 64)
	if err != nil || attempt <= 0 {
		return target, app, api.ErrValidation("invalid GitHub workflow run attempt")
	}
	return state.PreviewBrowserCheckTarget{PRPreviewSet: env.Set, GitHubDeploymentID: request.GitHubDeploymentID, RunAttempt: attempt}, app, nil
}

func (s *server) beginPreviewBrowserCheck(ctx context.Context, store state.PreviewBrowserCheckStore, target state.PreviewBrowserCheckTarget, app state.App, check api.PreviewBrowserCheck) (api.PreviewBrowserCheckGrant, *api.Problem) {
	response := api.PreviewBrowserCheckGrant{Check: check}
	dep, err := s.store.DeploymentByID(ctx, check.DeploymentID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	address, err := s.mcpReadinessPreview(ctx, app, dep)
	if err != nil {
		return response, api.ErrCapacity("could not resolve the exact deployment hostname")
	}
	link, err := url.Parse(address)
	if err != nil {
		return response, api.ErrCapacity("the deployment hostname is unavailable")
	}
	expires := check.UpdatedAt.Add(previewBrowserCheckTTL)
	if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.Before(expires) {
		expires = *app.PreviewExpiresAt
	}
	response.ProbePath, err = s.previewBrowserProbePath(ctx, app, dep, &target.ResponseVerification)
	if err != nil {
		return response, api.ErrCapacity("could not resolve the preview browser probe path")
	}
	token := previewaccess.NewToken()
	err = store.BeginPreviewBrowserCheck(ctx, target, check, state.PreviewBrowserGrant{
		AppID: app.ID, DeploymentID: dep.ID, TokenDigest: previewaccess.TokenDigest(token), ExpiresAt: expires,
	})
	if err != nil {
		return response, previewBrowserCheckStoreProblem(err)
	}
	link.Path, link.Fragment = previewaccess.AccessPath, token
	response.AccessURL = link.String()
	return response, nil
}

// previewBrowserProbePath prefers a response check for this deployment. A
// workload without a response check can use a concrete GET route from its policy.
func (s *server) previewBrowserProbePath(ctx context.Context, app state.App, dep state.Deployment, recorded *api.PreviewVerificationResponse) (string, error) {
	native := state.NativePRPreviewDeploymentVerification(dep, app.Slug, s.platformHost())
	for _, check := range []*api.PreviewVerificationResponse{native, recorded} {
		if check != nil && check.Verified && check.Matches(app.Slug, dep.CommitSHA, dep.ID) &&
			api.ValidDeploymentResponseCheckPath(check.CheckedPath) {
			return check.CheckedPath, nil
		}
	}
	if dep.Scope != "" {
		policy, err := s.store.GetProjectEnvironmentRoutePolicy(ctx, app.AccountID, app.ID, dep.Scope)
		if err == nil {
			app.OnlyAllowDeclaredRoutes, app.DeclaredRoutes = policy.OnlyAllowDeclaredRoutes, policy.DeclaredRoutes
		} else if !errors.Is(err, state.ErrNotFound) {
			return "", err
		}
	}
	if !app.OnlyAllowDeclaredRoutes {
		return "/", nil
	}
	for _, route := range app.DeclaredRoutes {
		if slices.Contains(route.Methods, http.MethodGet) && api.ValidStagedProductionVerificationPath(route.Path) {
			return route.Path, nil
		}
	}
	if len(app.DeclaredRoutes) == 0 {
		return s.importedPreviewBrowserProbePath(ctx, app)
	}
	return "/", nil
}

func (s *server) importedPreviewBrowserProbePath(ctx context.Context, app state.App) (string, error) {
	reader, ok := s.store.(state.RouteContractDocStore)
	if !ok {
		return "/", nil
	}
	doc, _, err := reader.GetRouteContractOpenAPIDoc(ctx, app.ID, app.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return "/", nil
	}
	if err != nil {
		return "", err
	}
	spec, err := openapidiff.LoadBytes(doc)
	if err != nil {
		return "", err
	}
	first := ""
	for path, item := range spec.Paths {
		if item != nil && item.Methods["get"] != nil && api.ValidStagedProductionVerificationPath(path) &&
			(first == "" || path < first) {
			first = path
		}
	}
	if first == "" {
		return "/", nil
	}
	return first, nil
}

func previewBrowserCheckLookupProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return previewVerificationChanged()
	}
	if err != nil {
		return api.ErrCapacity("could not load the preview browser check target")
	}
	return nil
}

func previewBrowserCheckStoreProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrConflict) {
		return api.NewProblem(http.StatusConflict, "preview_browser_check_superseded",
			"Preview browser check superseded", "the requested deployment or workflow attempt is no longer current")
	}
	return api.ErrCapacity("could not store the preview browser check")
}
