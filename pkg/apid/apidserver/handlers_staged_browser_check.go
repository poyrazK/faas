package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/oidc"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) exchangeStagedBrowserCheck(ctx context.Context, account state.Account, appID string, claims oidc.Claims, request api.PreviewBrowserCheckRequest) (api.PreviewBrowserCheckGrant, *api.Problem) {
	var response api.PreviewBrowserCheckGrant
	if !api.ValidBrowserCheckSpec(request.Spec) || !api.ValidAgentRepository(claims.Repository) {
		return response, api.ErrValidation("use the Playwright spec required by the staged release")
	}
	app, err := s.store.AppByID(ctx, appID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	dep, err := s.store.DeploymentByID(ctx, request.DeploymentID)
	if problem := previewBrowserCheckLookupProblem(err); problem != nil {
		return response, problem
	}
	spec, prior := dep.StagedBrowserVerification()
	if app.AccountID != account.ID || app.PreviewOfSlug != "" || app.Status == state.AppDeleted ||
		api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic || app.AppProtocol == api.AppProtocolGRPC ||
		dep.AppID != app.ID || dep.Kind != state.DeploymentKindGitHub || dep.Scope != api.DefaultEnvScope ||
		dep.CommitSHA != claims.SHA || spec != request.Spec ||
		!strings.EqualFold(dep.SourceURL, "github://"+claims.Repository+"@"+claims.SHA) {
		return response, stagedBrowserCheckChanged()
	}
	attempt, err := strconv.ParseInt(claims.RunAttempt, 10, 64)
	if err != nil || attempt <= 0 {
		return response, api.ErrValidation("invalid GitHub workflow run attempt")
	}
	recorder, ok := s.store.(state.StagedBrowserCheckStore)
	if !ok {
		return response, api.ErrCapacity("staged browser checks are unavailable")
	}
	target := state.StagedBrowserCheckTarget{AppID: app.ID, Repository: claims.Repository, Spec: spec,
		GitHubDeploymentID: request.GitHubDeploymentID, RunAttempt: attempt}
	check := api.PreviewBrowserCheck{CommitSHA: dep.CommitSHA, DeploymentID: dep.ID, Outcome: request.Outcome,
		WorkflowRunID: claims.RunID, FirstFailure: request.FirstFailure, ObservedDeployment: request.ObservedDeployment, UpdatedAt: time.Now().UTC()}
	if request.Outcome == "" && prior.PassedFor(dep.CommitSHA, dep.ID) && prior.WorkflowRunID == claims.RunID {
		recorded, err := recorder.ReadPassedStagedBrowserCheck(ctx, target, check)
		if err == nil {
			return api.PreviewBrowserCheckGrant{Check: recorded}, nil
		}
		if !errors.Is(err, state.ErrNotFound) {
			return response, previewBrowserCheckStoreProblem(err)
		}
	}
	if dep.Status != state.DeployLive || dep.TrafficPercent != 0 {
		return response, stagedBrowserCheckChanged()
	}
	httpCheck := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{
		ID: dep.ID, AppID: dep.AppID, CommitSHA: dep.CommitSHA, Status: string(dep.Status), StageState: dep.StageState, APIHostingReceipt: dep.APIHostingReceipt,
	})
	if httpCheck == nil || httpCheck.Status != "verified" {
		return response, stagedBrowserCheckChanged()
	}
	if request.Outcome != "" {
		recorded, err := recorder.RecordStagedBrowserCheck(ctx, target, check, state.PreviewBrowserGrant{})
		if err != nil {
			return response, previewBrowserCheckStoreProblem(err)
		}
		return api.PreviewBrowserCheckGrant{Check: recorded}, nil
	}
	check.Outcome = api.PreviewBrowserCheckRunning
	address, err := s.mcpReadinessPreview(ctx, app, dep)
	if err != nil {
		return response, api.ErrCapacity("could not resolve the staged deployment hostname")
	}
	link, err := url.Parse(address)
	if err != nil {
		return response, api.ErrCapacity("invalid staged deployment hostname")
	}
	token := previewaccess.NewToken()
	grant := state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: dep.ID, TokenDigest: previewaccess.TokenDigest(token),
		ExpiresAt: check.UpdatedAt.Add(previewBrowserCheckTTL)}
	recorded, err := recorder.RecordStagedBrowserCheck(ctx, target, check, grant)
	if err != nil {
		return response, previewBrowserCheckStoreProblem(err)
	}
	response.Check = recorded
	if recorded.Outcome != api.PreviewBrowserCheckPassed {
		link.Path, link.Fragment = previewaccess.AccessPath, token
		response.AccessURL = link.String()
		response.ProbePath = httpCheck.Path
	}
	return response, nil
}

func stagedBrowserCheckChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, "staged_browser_check_target_changed",
		"Staged browser check target changed", "use the exact zero-traffic candidate and its required Playwright spec")
}
