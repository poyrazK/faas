package apidserver

import (
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func sourceRefCIGateProblem(r *http.Request, req api.SourceRefDeployRequest) *api.Problem {
	_, key, _ := authmw.AccountFromContext(r)
	if key != nil && key.GitHubPush.IsCIGated() &&
		(req.Ref != key.GitHubPush.Commit || req.SourceBranch != key.GitHubPush.Branch || !state.IsProductionScope(req.Environment)) {
		return githubCIDeployForbidden()
	}
	return nil
}

// The operation identity is derived from the authenticated bearer and the
// source resolved by APID. Source-ref request fields are never run evidence.
func (s *server) githubPushRunOperation(r *http.Request, acct state.Account, app state.App, req api.SourceRefDeployRequest, scope string, installID int64, branch, commit string) (string, *api.Problem) {
	_, key, ok := authmw.AccountFromContext(r)
	if !ok || key == nil || !key.GitHubPush.Valid() {
		return "", nil
	}
	run := key.GitHubPush
	onMismatch := func() (string, *api.Problem) {
		if run.IsCIGated() {
			return "", githubCIDeployForbidden()
		}
		return "", nil
	}
	if key.AppID != app.ID || key.AccountID != app.AccountID || app.Type != state.AppTypeApp || app.PreviewOfSlug != "" || !state.IsProductionScope(scope) {
		return onMismatch()
	}
	if run.Commit != commit || run.Commit != req.Ref || run.Branch != branch {
		return onMismatch()
	}
	ctx := r.Context()
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.log.Warn("could not read GitHub binding for Actions push", "app_id", app.ID, "err", err)
		}
		return onMismatch()
	}
	boundBranch := binding.ProductionBranch
	if boundBranch == "" {
		boundBranch = "main"
	}
	if binding.RepoID != run.RepositoryID || binding.InstallID != installID || boundBranch != branch ||
		!strings.EqualFold(binding.RepoFullName, req.Repo) {
		return onMismatch()
	}
	if binding.ProductionTrigger != state.ProductionTriggerActions {
		policy, problem := s.githubDeployPolicyForApp(r, app, acct)
		if problem != nil || policy.ProductionTrigger != state.ProductionTriggerActions {
			return onMismatch()
		}
	}
	if run.IsCIGated() {
		gate, err := state.EffectiveGitHubCIGate(ctx, s.store, app, binding)
		if err != nil {
			return "", api.ErrCapacity("could not read GitHub CI policy")
		}
		if gate.Workflow != run.CIWorkflow || gate.DeployWorkflow != run.DeployWorkflow {
			return onMismatch()
		}
		store, ok := s.store.(state.GitHubCIReleaseStore)
		if !ok {
			return "", api.ErrCapacity("GitHub CI release tracking is unavailable")
		}
		if err := store.RecordGitHubCIReleaseHandoff(ctx, app.ID, app.AccountID, run); err != nil {
			return "", api.ErrCapacity("could not record the verified GitHub CI handoff")
		}
	}
	return run.OperationID(), nil
}
