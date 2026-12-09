package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
)

// getAppOpenAPIContractDiff is the read-only half of ADR-121. It uses the
// same authoritative-document projection and differ as the imaged promotion
// gate, so CI can inspect the exact result that would block a production
// deployment.
func (s *server) getAppOpenAPIContractDiff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		scope = "prod"
	}
	if problem := api.ValidateScope(scope); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !api.ApiContractDiffEnabled() {
		api.WriteProblem(w, api.ErrAPIContractDiffDisabled())
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}

	check, err := openapidiff.CheckPromotion(r.Context(), s.store, app.ID, "contract-preview", scope)
	if err != nil && !errors.Is(err, openapidiff.ErrSnapshotBaselineMissing) {
		logCustomerFailure(s.log, "API contract diff unavailable", err)
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, api.CodeInternal,
			"API contract diff unavailable", api.DetailServerFailure))
		return
	}
	resp := api.OpenAPIContractDiffResponse{
		AppID: app.ID, Scope: scope, Source: check.ProposedSource, ProposedSHA256: check.Diff.ProposedSHA256,
		Blocking: check.Diff.Blocking(),
		Breaks:   contractBreaks(check.Diff), Unknowns: contractUnknowns(check.Diff), Additions: contractAdditions(check.Diff),
	}
	if check.HasBaseline {
		resp.BaselineDeploymentID = check.Baseline.DeploymentID
		resp.BaselineSHA256 = check.Diff.BaselineSHA256
		captured := check.Baseline.CapturedAt
		if !captured.IsZero() {
			resp.BaselineCapturedAt = &captured
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func contractUnknowns(diff openapidiff.SnapshotDiff) []api.OpenAPIContractUnknown {
	out := make([]api.OpenAPIContractUnknown, 0, len(diff.Unknowns))
	for _, unknown := range diff.Unknowns {
		out = append(out, api.OpenAPIContractUnknown{
			Path: unknown.Path, Method: unknown.Method, Status: unknown.Status,
			PathInSchema: unknown.PathInSchema, Code: string(unknown.Code),
		})
	}
	return out
}

func contractGateProblem(diff openapidiff.SnapshotDiff) *api.Problem {
	detail := (&openapidiff.GateError{Diff: diff}).Error()
	if len(diff.Breaks) == 0 && len(diff.Unknowns) > 0 {
		return api.ErrAPIContractComparisonIncomplete(detail)
	}
	return api.ErrAPIContractBreakingChange(detail)
}

func contractBreaks(diff openapidiff.SnapshotDiff) []api.OpenAPIContractBreak {
	out := make([]api.OpenAPIContractBreak, 0, len(diff.Breaks))
	for _, b := range diff.Breaks {
		out = append(out, api.OpenAPIContractBreak{
			Path: b.Path, Method: b.Method, Status: b.Status, Kind: string(b.Kind),
			PathInSchema: b.PathInSchema, Before: b.Before, After: b.After,
		})
	}
	return out
}

func contractAdditions(diff openapidiff.SnapshotDiff) []api.OpenAPIContractAddition {
	out := make([]api.OpenAPIContractAddition, 0, len(diff.Additions))
	for _, a := range diff.Additions {
		out = append(out, api.OpenAPIContractAddition{
			Kind: string(a.Kind), Path: a.Path, Method: a.Method, Status: a.Status,
			PathInSchema: a.PathInSchema, Field: a.Field,
		})
	}
	return out
}

func (s *server) contractTrafficContext(ctx context.Context, app state.App, d state.Deployment) (context.Context, *api.Problem) {
	if d.StagedResponsePath() != "" {
		evidence := apihostingreceipt.StagedDeploymentResponse(api.DeploymentResponse{
			ID: d.ID, AppID: d.AppID, CommitSHA: d.CommitSHA, SourceURL: d.SourceURL, Status: string(d.Status), StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt,
		})
		if evidence == nil || evidence.Status != "verified" {
			return ctx, api.NewProblem(http.StatusConflict, "staged_response_not_verified", "Staged release has no passing response",
				"The exact staged deployment must pass its application response check before it can receive traffic.")
		}
		if evidence.BrowserCheckRequired && !evidence.BrowserCheck.PassedFor(d.CommitSHA, d.ID) {
			return ctx, stagedBrowserGateProblem(evidence.BrowserCheckDetail())
		}
	}
	githubCheck := d.StagedGitHubRequirement()
	if policy := s.deploymentCheckEvidence(ctx, app, d, githubCheck); policy != nil {
		if policy.Status == api.DeploymentCheckPolicyChanged {
			return ctx, deploymentCheckPolicyChangedProblem()
		}
		if policy.Status != api.GitHubReleaseCheckPassed || githubCheck == nil {
			blocker := deploymentCheckBlocker(policy)
			problem := stagedGitHubCheckProblem(blocker.Message)
			if blocker.URL != "" {
				_ = problem.WithHint("Open the matching GitHub Actions attempt at " + blocker.URL)
			}
			return ctx, problem
		}
		ctx = state.WithPassingStagedGitHubCheck(ctx, d, *githubCheck)
	} else if githubCheck != nil {
		evidence := s.stagedGitHubCheck(ctx, app, d, *githubCheck, githubCheck.JobSelector())
		if evidence.Status != api.GitHubReleaseCheckPassed {
			problem := stagedGitHubCheckProblem(evidence.Detail())
			if evidence.RunURL != "" {
				_ = problem.WithHint("Open the matching GitHub Actions attempt at " + evidence.RunURL)
			}
			return ctx, problem
		}
		ctx = state.WithPassingStagedGitHubCheck(ctx, d, *githubCheck)
	}
	if problem := s.durable.ValidatorReleaseProblem(ctx, app, d); problem != nil {
		return ctx, problem
	}
	if !api.ApiContractDiffEnabled() || !openapidiff.IsProductionScope(d.Scope) {
		return ctx, nil
	}
	check, err := openapidiff.CheckLiveContract(ctx, s.store, app.ID, d.ID, d.Scope, true)
	if errors.Is(err, openapidiff.ErrSnapshotBaselineMissing) {
		return ctx, nil
	}
	if err != nil {
		return ctx, api.ErrCapacity("could not evaluate serving API contract")
	}
	check, fence, err := openapidiff.ApplyRemovalException(ctx, s.store, check, false)
	if err != nil {
		return ctx, api.ErrCapacity("could not evaluate route removal approval")
	}
	if check.Diff.Blocking() {
		return ctx, contractGateProblem(check.Diff)
	}
	if fence != nil {
		ctx = state.WithRouteRemovalFence(ctx, *fence)
	}
	return ctx, nil
}

func stagedBrowserGateProblem(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "staged_browser_check_required", "Staged release needs a passing browser check", detail)
}
