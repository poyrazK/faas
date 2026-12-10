package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

// getPreviewEnvironmentStatus is rooted in an account-owned preview app.
// Looking up the app first gives unknown and cross-account slugs the same 404
// surface; the state projection then validates every sibling against its scope.
func (s *server) getPreviewEnvironmentStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadPreviewForStatus(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 {
		previewEnvironmentNotFound(w)
		return
	}
	verificationPath := r.URL.Query().Get("verification_path")
	if verificationPath != "" && !api.ValidPreviewReviewPath(verificationPath) {
		api.WriteProblem(w, api.ErrValidation("verification_path must be an app-relative GET path without a query"))
		return
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview environment status is unavailable"))
		return
	}
	environment, err := reader.PRPreviewEnvironmentByRoot(r.Context(), app.ID)
	if errors.Is(err, state.ErrNotFound) && r.URL.Query().Get("workload") == "true" {
		environment, err = state.PRPreviewWorkloadEnvironment(r.Context(), reader, app.ID)
		if err == nil {
			member := environment.Member(app.ID)
			if member == nil || member.Slug != app.Slug || member.PreviewOfSlug != app.PreviewOfSlug ||
				environment.Set.PRNumber != app.PreviewPrNumber || environment.Set.BranchFallback != "" || len(environment.Members) < 2 {
				previewEnvironmentNotFound(w)
				return
			}
			result, checks, _, ok := s.previewEnvironmentReadiness(w, r.Context(), environment)
			if !ok {
				return
			}
			phase := result.Phase
			if environment.Set.Closed {
				phase = "closed"
			}
			w.Header().Set("Cache-Control", "no-store")
			response := api.PreviewEnvironmentStatusResponse{
				RepoFullName: environment.Set.RepoFullName, PRNumber: environment.Set.PRNumber, CommitSHA: environment.Set.CommitSHA,
				Phase: phase, Ready: phase == previewset.PhaseLive, LiveWorkloads: result.LiveCount, TotalWorkloads: result.TotalCount,
				Summary: fmt.Sprintf("PR #%d preview is %s (%d/%d workloads live).", environment.Set.PRNumber, phase, result.LiveCount, result.TotalCount),
				Members: []api.PreviewEnvironmentMemberResponse{{AppID: member.AppID, Slug: member.Slug, WorkloadName: member.WorkloadName,
					AppStatus: member.AppStatus, PreviewState: member.PreviewState, DeploymentID: member.DeploymentID, DeploymentStatus: member.DeploymentStatus}},
			}
			for _, check := range checks {
				if check.Preview == app.Slug && check.DeploymentID == member.DeploymentID {
					response.Diagnosis = s.previewWorkloadDiagnosis(response, []api.PreviewWorkloadVerification{check})
					s.authorizePreviewWorkloadDiagnostics(r, actorAccount(r, acct), response.Diagnosis)
					break
				}
			}
			writeJSON(w, http.StatusOK, response)
			return
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		previewEnvironmentNotFound(w)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read preview environment status"))
		return
	}
	result, checks, browser, ok := s.previewEnvironmentReadiness(w, r.Context(), environment)
	if !ok {
		return
	}
	response := api.PreviewEnvironmentStatusResponse{
		RootSlug: app.Slug, RepoFullName: environment.Set.RepoFullName,
		PRNumber: environment.Set.PRNumber, CommitSHA: environment.Set.CommitSHA,
		Phase: result.Phase, Ready: result.Phase == previewset.PhaseLive,
		Summary: result.Summary, BrowserCheckRequired: environment.Set.BrowserSpec != "" && !environment.Set.BrowserAdvisory && environment.Set.BranchFallback == "" && !environment.Set.Closed, LiveWorkloads: result.LiveCount, TotalWorkloads: result.TotalCount,
		Members: make([]api.PreviewEnvironmentMemberResponse, 0, len(environment.Members)),
	}
	if environment.Set.Closed {
		response.Phase = "closed"
		response.Ready = false
		response.Summary = fmt.Sprintf("Preview PR #%d is closed.", environment.Set.PRNumber)
	}
	if len(checks) > 0 {
		w.Header().Set("Cache-Control", "no-store")
		response.Diagnosis = s.previewWorkloadDiagnosis(response, checks)
		if proof := s.recordedPreviewResponse(r.Context(), app.ID, response, environment, verificationPath); proof != nil {
			s.applyPreviewResponseDiagnosis(response.Diagnosis, *environment.Member(app.ID), proof)
		}
		s.authorizePreviewWorkloadDiagnostics(r, actorAccount(r, acct), response.Diagnosis)
		if response.Diagnosis.Failure == nil && result.FailedMemberID != "" {
			response.Diagnosis.Failure = s.previewEnvironmentFailure(r.Context(), environment, result.FailedMemberID)
			response.Diagnosis.NextAction = "Open the exact deployment logs to diagnose the failing workload."
		}
	} else {
		response.Diagnosis = s.previewEnvironmentDiagnosis(r.Context(), app.ID, response, environment, result, verificationPath)
	}
	if proof := response.Diagnosis.Verification; proof != nil && proof.Diagnostics != nil {
		_, _, allowed := s.previewFailureDiagnosticsAccess(r, actorAccount(r, acct), app, proof.Diagnostics.Lookup)
		if !allowed || !authmw.HasScope(r, api.ScopesReadSurface...) {
			proof.Diagnostics = nil
		} else {
			response.Diagnosis.NextAction = "Open the failed request to diagnose the original application response."
			w.Header().Set("Cache-Control", "no-store")
		}
	}

	if response.BrowserCheckRequired && browser != nil && browser.Outcome == api.PreviewBrowserCheckFailed {
		response.Diagnosis.Failure = &api.PreviewEnvironmentFailure{Stage: "browser_check", CommitSHA: response.CommitSHA}
		response.Diagnosis.NextAction = "Open the GitHub Actions run for the first failing browser test."
	} else if response.BrowserCheckRequired && response.LiveWorkloads == response.TotalWorkloads && response.Phase == previewset.PhaseBuilding &&
		response.Diagnosis.Failure == nil {
		response.Diagnosis.NextAction = "Wait for the required browser check to finish."
	}

	for _, member := range environment.Members {
		projected, err := s.previewEnvironmentMemberResponse(r.Context(), acct, environment.Set.PRNumber,
			environment.Set.CommitSHA, member)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load preview environment resources"))
			return
		}
		response.Members = append(response.Members, projected)
	}
	response.Reproduction = previewReproduction(environment, response)
	// A build's preview-read bearer can observe readiness without reading
	// private review notes. The app read grant is required for that projection.
	if authmw.HasScope(r, api.ScopesReadSurface...) {
		response.Feedback, err = s.readPreviewFeedback(r, app, environment)
		if err != nil {
			s.log.WarnContext(r.Context(), "could not load preview feedback", "app_id", app.ID)
		}
		response.BrowserCheck = s.projectBrowserCheck(r, acct, app, browser)
		response.BrowserCheckSetup = s.previewBrowserSetup(r, acct, app, environment, result, browser)
		if setup := response.BrowserCheckSetup; setup != nil && response.BrowserCheckRequired && response.Diagnosis.Failure == nil {
			response.Diagnosis.NextAction = setup.NextAction
		}
		if checks, ok := s.store.(state.PreviewBrowserCheckStore); ok && environment.Set.BrowserSpec == "" && response.Ready && len(response.Members) == 1 {
			member := response.Members[0]
			if member.Slug == app.Slug && api.ValidDeploymentResponseCheckID(member.DeploymentID) {
				response.BrowserCheck, err = checks.PreviewBrowserCheck(r.Context(), member.DeploymentID)
				if err != nil {
					s.log.WarnContext(r.Context(), "could not load preview browser check", "app_id", app.ID)
				}
				if response.BrowserCheck != nil && response.BrowserCheck.CommitSHA != response.CommitSHA {
					response.BrowserCheck = nil
				}
			}
		}
		if response.Feedback != nil || response.BrowserCheck != nil || response.BrowserCheckSetup != nil {
			w.Header().Set("Cache-Control", "no-store")
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) previewEnvironmentReadiness(w http.ResponseWriter, ctx context.Context, environment state.PRPreviewEnvironment) (previewset.Result, []api.PreviewWorkloadVerification, *api.PreviewBrowserCheck, bool) {
	set := environment.Set
	result, checks, err := s.previewWorkloadReadiness(ctx, environment)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read workload response checks"))
		return result, nil, nil, false
	}
	browserStore, _ := s.store.(state.PreviewEnvironmentBrowserStore)
	result, browser, err := state.ReadPreviewEnvironmentBrowserCheck(ctx, browserStore, set, environment.Members, result)
	if err != nil && set.BrowserAdvisory {
		s.log.WarnContext(ctx, "could not read the advisory preview browser check", "error", err)
		return result, checks, nil, true
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the required preview browser check"))
		return result, nil, nil, false
	}
	return result, checks, browser, true
}

func (s *server) previewWorkloadReadiness(ctx context.Context, environment state.PRPreviewEnvironment) (previewset.Result, []api.PreviewWorkloadVerification, error) {
	set := environment.Set
	result := previewset.EvaluateSet(set.PRNumber, set.RootAppID, environment.Members, set.SetupError)
	required, err := state.GitHubNativePreviewRequirements(ctx, s.store, set, environment.Members)
	if err != nil {
		return result, nil, err
	}
	checks, err := state.ReadNativePRPreviewWorkloadVerifications(ctx, s.store, set, environment.Members, dashboardAPIHost(s.platformHost()), required)
	if err != nil {
		return result, nil, err
	}
	return state.ApplyPRPreviewWorkloadVerifications(result, set.PRNumber, checks), checks, nil
}

func previewEnvironmentNotFound(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "preview_environment_not_found",
		"Preview environment not found", "the slug does not identify the root of a recorded GitHub PR preview"))
}
