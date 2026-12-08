package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) deploymentCheckPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		policy, err := s.readDeploymentCheckPolicy(r.Context(), app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read deployment checks"))
			return
		}
		writeJSON(w, http.StatusOK, policy)
		return
	}
	store, ok := s.store.(state.DeploymentCheckPolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("deployment check settings are unavailable"))
		return
	}
	var req api.SetDeploymentCheckPolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, 8192) {
		return
	}
	checks, valid := api.NormalizeDeploymentPolicyChecks(req.RequiredChecks)
	if !valid || req.ExpectedRevision == nil || *req.ExpectedRevision < 0 {
		api.WriteProblem(w, api.ErrValidation("set expected_revision and up to four distinct .github/workflows/FILE.yml:JOB checks"))
		return
	}
	if len(checks) != 0 {
		if !supportsReleaseAutomation(app) || !acct.Plan.TrafficSplitAllowed() {
			api.WriteProblem(w, api.ErrValidation("deployment checks require a public HTTP app with production traffic splitting"))
			return
		}
		binding, err := s.store.GetGithubInstallBindingForApp(r.Context(), app.ID, acct.ID)
		if err != nil || binding.ProductionBranch == "" || binding.InstallID <= 0 {
			api.WriteProblem(w, api.ErrValidation("bind the app to a GitHub production branch before setting deployment checks"))
			return
		}
	}
	policy, err := store.SetDeploymentCheckPolicy(r.Context(), app.ID, *req.ExpectedRevision, checks)
	switch {
	case errors.Is(err, state.ErrDeploymentCheckPolicyChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeDeploymentCheckPolicyChanged, "Deployment check settings changed", "Read the current policy before making another edit."))
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not update deployment check settings"))
	default:
		if s.audit != nil && policy.Revision != *req.ExpectedRevision {
			actor := actorAccount(r, acct)
			s.audit.Emit(r.Context(), "release.deployment_check_policy_changed", &actor.ID, map[string]any{"app_id": app.ID, "revision": policy.Revision, "check_count": len(policy.RequiredChecks)})
		}
		writeJSON(w, http.StatusOK, policy)
	}
}

func (s *server) readDeploymentCheckPolicy(ctx context.Context, appID string) (api.DeploymentCheckPolicy, error) {
	if store, ok := s.store.(state.DeploymentCheckPolicyStore); ok {
		return store.ReadDeploymentCheckPolicy(ctx, appID)
	}
	return api.DeploymentCheckPolicy{RequiredChecks: []string{}}, nil
}

func (s *server) sourceDeploymentCheckPolicy(ctx context.Context, app state.App, req api.SourceRefDeployRequest) (api.DeploymentCheckPolicy, *api.Problem) {
	if req.Environment != "" || app.PreviewOfSlug != "" {
		return api.DeploymentCheckPolicy{}, nil
	}
	policy, err := s.readDeploymentCheckPolicy(ctx, app.ID)
	if err != nil {
		return policy, api.ErrCapacity("could not read the app's deployment checks")
	}
	if len(policy.RequiredChecks) == 0 {
		return policy, nil
	}
	if req.StageVerificationPath == "" {
		return policy, api.NewProblem(http.StatusConflict, "deployment_check_staging_required", "Production requires a staged deployment",
			"Use the app's reviewed GitHub production staging workflow to run its required checks.")
	}
	if req.StageGitHubCheck != "" || req.StageDeploymentCheck != "" && !slices.Contains(policy.RequiredChecks, req.StageDeploymentCheck) {
		return policy, api.ErrValidation("the staging workflow's required check must match the app deployment check policy")
	}
	return policy, nil
}

func (s *server) deploymentCheckEvidence(ctx context.Context, app state.App, d state.Deployment, check *state.StagedGitHubCheck) *api.DeploymentCheckPolicyEvidence {
	if d.Kind != state.DeploymentKindGitHub || d.Scope != api.DefaultEnvScope || app.PreviewOfSlug != "" {
		return nil
	}
	out := &api.DeploymentCheckPolicyEvidence{Status: api.GitHubReleaseCheckUnavailable, Checks: []api.GitHubReleaseCheckEvidence{}}
	out.Revision = d.StagedCheckPolicyRevision(check)
	current, err := s.readDeploymentCheckPolicy(ctx, app.ID)
	if err != nil {
		return out
	}
	out.CurrentRevision = current.Revision
	if d.TrafficPercent == 0 && d.ServingEndedAt == nil && !d.StagedDeploymentCheckPolicyMatches(check, current) {
		out.Status = api.DeploymentCheckPolicyChanged
		return out
	}
	if check == nil || check.Policy == nil {
		return nil
	}
	out.Checks = make([]api.GitHubReleaseCheckEvidence, len(check.Policy.RequiredChecks))
	var pending sync.WaitGroup
	for i, selector := range check.Policy.RequiredChecks {
		pending.Go(func() { out.Checks[i] = s.stagedGitHubCheck(ctx, app, d, *check, selector) })
	}
	pending.Wait()
	if blocker := out.Blocker(); blocker != nil {
		out.Status = blocker.Status
	} else if len(out.Checks) != 0 {
		out.Status = api.GitHubReleaseCheckPassed
	}
	return out
}

func deploymentCheckBlocker(policy *api.DeploymentCheckPolicyEvidence) api.ReleaseNextAction {
	if policy.Status == api.DeploymentCheckPolicyChanged {
		return api.ReleaseNextAction{Message: deploymentCheckPolicyChangedProblem().Detail}
	}
	if check := policy.Blocker(); check != nil {
		return api.ReleaseNextAction{Message: check.Job + " is " + check.Status + ". " + check.Detail(), URL: check.RunURL}
	}
	return api.ReleaseNextAction{Message: "Gregale could not verify the required deployment checks."}
}

func deploymentCheckPolicyChangedProblem() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeDeploymentCheckPolicyChanged, "Deployment check policy changed",
		"Stage the release again to review it under the current deployment check policy.")
}
