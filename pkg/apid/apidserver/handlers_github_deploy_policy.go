package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type githubDeployPolicyResponse struct {
	CIGate                 *api.GitHubCIGate          `json:"ci_gate,omitempty"`
	ProjectID              string                     `json:"project_id"`
	RootDir                string                     `json:"root_dir"`
	WorkloadRootDir        string                     `json:"workload_root_dir,omitempty"`
	IgnoredPaths           []string                   `json:"ignored_paths"`
	PreviewEnabled         bool                       `json:"preview_enabled"`
	PreviewTTLHours        int                        `json:"preview_ttl_hours"`
	PreviewBotPRs          bool                       `json:"preview_bot_prs"`
	PreviewDraftPRs        bool                       `json:"preview_draft_prs"`
	PreviewServicePolicy   state.PreviewServicePolicy `json:"preview_service_policy"`
	ProductionTrigger      state.ProductionTrigger    `json:"production_trigger"`
	PreviewBrowserSpec     string                     `json:"preview_browser_spec,omitempty"`
	PreviewBrowserAdvisory bool                       `json:"preview_browser_advisory,omitempty"`
	PreviewBrowserWorkflow string                     `json:"preview_browser_workflow,omitempty"`
	PreviewMode            state.PreviewMode          `json:"preview_mode"`
	NativePreviewRequired  *bool                      `json:"native_preview_required,omitempty"`
}

type githubDeployPolicyPatch struct {
	CIGate                 *api.GitHubCIGate              `json:"ci_gate,omitempty"`
	RootDir                *string                        `json:"root_dir,omitempty"`
	IgnoredPaths           *[]string                      `json:"ignored_paths,omitempty"`
	PreviewEnabled         *bool                          `json:"preview_enabled,omitempty"`
	PreviewTTLHours        *int                           `json:"preview_ttl_hours,omitempty"`
	PreviewBotPRs          *bool                          `json:"preview_bot_prs,omitempty"`
	PreviewDraftPRs        *bool                          `json:"preview_draft_prs,omitempty"`
	PreviewServicePolicy   *state.PreviewServicePolicy    `json:"preview_service_policy,omitempty"`
	ProductionTrigger      *state.ProductionTrigger       `json:"production_trigger,omitempty"`
	PreviewBrowserSpec     *string                        `json:"preview_browser_spec,omitempty"`
	PreviewBrowserWorkflow *string                        `json:"preview_browser_workflow,omitempty"`
	RequirePreviewBrowser  *api.PreviewBrowserRequirement `json:"require_preview_browser,omitempty"`
	PreviewMode            *state.PreviewMode             `json:"preview_mode,omitempty"`
	NativePreviewRequired  *bool                          `json:"native_preview_required,omitempty"`
}

func githubDeployPolicyDTO(policy state.GitHubDeployPolicy, app state.App) githubDeployPolicyResponse {
	var gate *api.GitHubCIGate
	if policy.CIGate.Valid() {
		gate = &policy.CIGate
	}
	return githubDeployPolicyResponse{
		CIGate:                 gate,
		ProjectID:              policy.ProjectID,
		RootDir:                policy.RootDir,
		WorkloadRootDir:        app.RootDir,
		IgnoredPaths:           append([]string(nil), policy.IgnoredPaths...),
		PreviewEnabled:         policy.PreviewEnabled,
		PreviewTTLHours:        policy.PreviewTTLHours,
		PreviewBotPRs:          policy.PreviewBotPRs,
		PreviewDraftPRs:        policy.PreviewDraftPRs,
		PreviewServicePolicy:   policy.PreviewServicePolicy,
		ProductionTrigger:      policy.ProductionTrigger,
		PreviewMode:            githubPreviewMode(policy.PreviewMode),
		PreviewBrowserSpec:     policy.PreviewBrowserSpec,
		PreviewBrowserAdvisory: policy.PreviewBrowserAdvisory,
		PreviewBrowserWorkflow: policy.PreviewBrowserWorkflow,
	}
}

// githubPreviewMode reports a policy's preview mode, app when unset.
func githubPreviewMode(mode state.PreviewMode) state.PreviewMode {
	if mode == "" {
		return state.PreviewModeApp
	}
	return mode
}

// environmentBranchPRPreviewsEnabled reports whether projects may choose
// branch-backed PR previews (ADR-20261113121342): both the feature's flag and
// environment branches must be on.
func (s *server) environmentBranchPRPreviewsEnabled() bool {
	return s.environmentBranchesEnabled() && s.runtimeBool(runtimeConfigEnvironmentBranchPRPreviews, false)
}

func (s *server) githubDeployPolicyForApp(r *http.Request, app state.App, acct state.Account) (state.GitHubDeployPolicy, *api.Problem) {
	if app.ProjectID == "" {
		return state.GitHubDeployPolicy{}, api.NewProblem(http.StatusConflict, "project_required",
			"Project required", "GitHub deployment policy is available for project-backed apps only")
	}
	store, ok := s.store.(state.GitHubDeployPolicyStore)
	if !ok {
		return state.GitHubDeployPolicy{}, api.ErrCapacity("GitHub deployment policy storage is unavailable")
	}
	policy, err := store.GetGitHubDeployPolicy(r.Context(), app.ProjectID, acct.ID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.GitHubDeployPolicy{}, api.NewProblem(http.StatusNotFound, "not_found", "Project not found", "the app project no longer exists")
		}
		return state.GitHubDeployPolicy{}, api.ErrCapacity("could not read GitHub deployment policy")
	}
	return policy, nil
}

// appGitHubDeployPolicy is the policy of an app bound without a project
// (ADR-20261101160300): the defaults, with the production trigger and preview
// switch stored on the app's binding. An unbound app reports the defaults.
func (s *server) appGitHubDeployPolicy(ctx context.Context, app state.App, acct state.Account) (state.GitHubDeployPolicy, *api.Problem) {
	policy := state.DefaultGitHubDeployPolicy("", acct.ID)
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return state.GitHubDeployPolicy{}, api.ErrCapacity("could not read the GitHub binding")
	}
	if err == nil {
		if binding.ProductionTrigger != "" {
			policy.ProductionTrigger = binding.ProductionTrigger
		}
		policy.PreviewEnabled = !binding.PreviewsOff
		policy.CIGate = binding.CIGate
	}
	return policy, nil
}

func (s *server) writeGitHubDeployPolicy(w http.ResponseWriter, r *http.Request, app state.App, policy state.GitHubDeployPolicy) {
	response := githubDeployPolicyDTO(policy, app)
	binding, err := s.store.GetGithubInstallBindingForApp(r.Context(), app.ID, app.AccountID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the GitHub binding"))
		return
	}
	response.NativePreviewRequired = &binding.NativePreviewRequired
	writeJSON(w, http.StatusOK, response)
}

func (s *server) getGitHubDeployPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if app.ProjectID == "" {
		if problem := s.checkStandalonePreviewRoot(r, app); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		policy, problem := s.appGitHubDeployPolicy(r.Context(), app, acct)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		s.writeGitHubDeployPolicy(w, r, app, policy)
		return
	}
	policy, problem := s.githubDeployPolicyForApp(r, app, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.writeGitHubDeployPolicy(w, r, app, policy)
}

// The proposed app will have previews enabled. githubd makes the eligible
// app with the lowest ID on the same installation, repository and branch
// the root, and the response-check endpoint currently accepts only that root.
func (s *server) checkStandalonePreviewRoot(r *http.Request, app state.App) *api.Problem {
	query := r.URL.Query()
	repo := query.Get("preview_repository")
	if repo == "" {
		return nil
	}
	branch := query.Get("preview_branch")
	installation, err := strconv.ParseInt(query.Get("preview_installation"), 10, 64)
	if err != nil || installation <= 0 || branch == "" {
		return api.ErrValidation("preview root preflight needs a repository, branch and installation")
	}
	bindings, err := s.store.ListGithubInstallBindingsForAccount(r.Context(), app.AccountID)
	if err != nil {
		return api.ErrCapacity("could not resolve the repository preview root")
	}
	for id, candidate := range bindings {
		candidateBranch := candidate.ProductionBranch
		if candidateBranch == "" {
			candidateBranch = "main"
		}
		if id >= app.ID || candidate.PreviewsOff || candidate.InstallID != installation ||
			candidateBranch != branch || !strings.EqualFold(candidate.RepoFullName, repo) {
			continue
		}
		sibling, err := s.store.AppByID(r.Context(), id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return api.ErrCapacity("could not resolve the repository preview root")
		}
		if sibling.ProjectID == "" && sibling.PreviewOfSlug == "" &&
			(sibling.Status == state.AppActive || sibling.Status == state.AppEvictedCold) {
			return api.NewProblem(http.StatusConflict, "preview_verification_requires_root",
				"GitHub Actions verification requires the preview root",
				"Run setup for the root app of this repository and branch, or use native verification for this workload.")
		}
	}
	return nil
}

func (s *server) patchGitHubDeployPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if app.ProjectID == "" {
		s.patchAppGitHubPolicy(w, r, app, acct)
		return
	}
	current, problem := s.githubDeployPolicyForApp(r, app, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var req githubDeployPolicyPatch
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid GitHub deployment policy", err.Error()))
		return
	}
	if req.RequirePreviewBrowser != nil {
		if req != (githubDeployPolicyPatch{RequirePreviewBrowser: req.RequirePreviewBrowser}) {
			api.WriteProblem(w, api.ErrValidation("submit the browser check proof separately from other policy changes"))
			return
		}
		s.requirePreviewEnvironmentBrowserCheck(w, r, acct, app, current, *req.RequirePreviewBrowser)
		return
	}
	if problem := applyGitHubDeployPolicyPatch(&current, req, s.environmentBranchPRPreviewsEnabled()); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := s.store.(state.GitHubDeployPolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("GitHub deployment policy storage is unavailable"))
		return
	}
	var stored state.GitHubDeployPolicy
	var err error
	if updater, ok := store.(state.GitHubNativeProjectPolicyUpdater); ok {
		stored, err = updater.UpdateGitHubDeployPolicyWithNativePreview(r.Context(), current, app.ID, req.NativePreviewRequired)
	} else if req.NativePreviewRequired != nil {
		api.WriteProblem(w, api.ErrCapacity("native preview policy storage is unavailable"))
		return
	} else if updater, ok := store.(state.GitHubDeployPolicyUpdater); ok {
		stored, err = updater.UpdateGitHubDeployPolicy(r.Context(), current)
	} else {
		stored, err = store.UpsertGitHubDeployPolicy(r.Context(), current)
	}
	if err != nil {
		if errors.Is(err, state.ErrNativePreviewRequiresAppMode) {
			api.WriteProblem(w, api.ErrValidation("native preview verification requires app mode. Select app mode or clear the requirement on the enrolled apps."))
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, "github_deploy_policy_changed",
				"GitHub deployment policy changed", "Read the current policy and retry your edit."))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			if req.NativePreviewRequired != nil {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, "github_not_bound",
					"GitHub is not connected to this app", "bind a repository before changing its GitHub deployment policy"))
			} else {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "not_found", "Project not found", "the app project no longer exists"))
			}
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not save GitHub deployment policy"))
		return
	}
	acctID := acct.ID
	fields := map[string]any{
		"app_id":                 app.ID,
		"project_id":             app.ProjectID,
		"root_dir":               stored.RootDir,
		"ignored_paths":          len(stored.IgnoredPaths),
		"preview_enabled":        stored.PreviewEnabled,
		"preview_ttl_hours":      stored.PreviewTTLHours,
		"preview_bot_prs":        stored.PreviewBotPRs,
		"preview_draft_prs":      stored.PreviewDraftPRs,
		"preview_service_policy": stored.PreviewServicePolicy,
		"production_trigger":     stored.ProductionTrigger,
		"preview_mode":           githubPreviewMode(stored.PreviewMode),
	}
	if req.NativePreviewRequired != nil {
		fields["native_preview_required"] = *req.NativePreviewRequired
	}
	s.audit.Emit(r.Context(), "github.deploy_policy.updated", &acctID, fields)
	if problem := s.retireProjectPreviewsWhenOff(r.Context(), acct.ID, app.ProjectID, stored); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.NativePreviewRequired != nil {
		response := githubDeployPolicyDTO(stored, app)
		response.NativePreviewRequired = req.NativePreviewRequired
		writeJSON(w, http.StatusOK, response)
		return
	}
	s.writeGitHubDeployPolicy(w, r, app, stored)
}

// patchAppGitHubPolicy sets the production trigger and preview switch of an
// app bound without a project (ADR-20261101160300); the other settings need a
// project.
func (s *server) patchAppGitHubPolicy(w http.ResponseWriter, r *http.Request, app state.App, acct state.Account) {
	var req githubDeployPolicyPatch
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid GitHub deployment policy", err.Error()))
		return
	}
	if req.RootDir != nil || req.IgnoredPaths != nil || req.PreviewTTLHours != nil ||
		req.PreviewBotPRs != nil || req.PreviewDraftPRs != nil || req.PreviewServicePolicy != nil || req.PreviewMode != nil || req.PreviewBrowserSpec != nil || req.PreviewBrowserWorkflow != nil || req.RequirePreviewBrowser != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "project_required", "Project required",
			"an app without a project can set only production_trigger and preview_enabled; the other GitHub deployment settings are available for project-backed apps"))
		return
	}
	if req.ProductionTrigger != nil && !req.ProductionTrigger.Valid() {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid GitHub deployment policy",
			"production_trigger must be webhook or actions"))
		return
	}
	if req.ProductionTrigger != nil || req.PreviewEnabled != nil || req.CIGate != nil || req.NativePreviewRequired != nil {
		if problem := s.updateAppGitHubPolicy(r, app, acct, state.GitHubAppPolicyPatch{
			ProductionTrigger: req.ProductionTrigger, PreviewEnabled: req.PreviewEnabled, CIGate: req.CIGate, NativePreviewRequired: req.NativePreviewRequired,
		}); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	policy, problem := s.appGitHubDeployPolicy(r.Context(), app, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.writeGitHubDeployPolicy(w, r, app, policy)
}

// updateAppGitHubPolicy stores patch on app's binding and audits it.
func (s *server) updateAppGitHubPolicy(r *http.Request, app state.App, acct state.Account, patch state.GitHubAppPolicyPatch) *api.Problem {
	if err := patch.Validate(); err != nil {
		return api.ErrValidation(err.Error())
	}
	store, ok := s.store.(state.GitHubAppPolicyStore)
	if !ok {
		return api.ErrCapacity("GitHub deployment policy storage is unavailable")
	}
	if err := store.UpdateGitHubAppPolicy(r.Context(), app.ID, acct.ID, patch); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return api.NewProblem(http.StatusConflict, "github_not_bound",
				"GitHub is not connected to this app", "bind a repository before changing its GitHub deployment policy")
		}
		return api.ErrCapacity("could not save GitHub deployment policy")
	}
	fields := map[string]any{"app_id": app.ID}
	if patch.ProductionTrigger != nil {
		fields["production_trigger"] = *patch.ProductionTrigger
	}
	if patch.PreviewEnabled != nil {
		fields["preview_enabled"] = *patch.PreviewEnabled
	}
	acctID := acct.ID
	if patch.NativePreviewRequired != nil {
		fields["native_preview_required"] = *patch.NativePreviewRequired
	}
	s.audit.Emit(r.Context(), "github.deploy_policy.updated", &acctID, fields)
	return nil
}

// retireProjectPreviewsWhenOff tears down the project's open PR previews once
// its policy turns previews off: githubd then ignores the PRs' pushes, so the
// previews would serve their last commit to the end of their lease.
// Idempotent, so a retried PATCH retires whatever is still open.
func (s *server) retireProjectPreviewsWhenOff(ctx context.Context, accountID, projectID string, policy state.GitHubDeployPolicy) *api.Problem {
	retirer, ok := s.store.(state.ProjectPRPreviewRetirer)
	if policy.PreviewEnabled || !ok {
		return nil
	}
	if _, err := retirer.RetireProjectPRPreviews(ctx, accountID, projectID); err != nil {
		return api.ErrCapacity("previews were turned off, but the open previews could not be torn down; retry")
	}
	return nil
}

// applyGitHubDeployPolicyPatch merges a partial update into current and
// validates the result. Choosing branch-backed previews needs
// branchPreviews; a policy already on them may keep them.
func applyGitHubDeployPolicyPatch(current *state.GitHubDeployPolicy, req githubDeployPolicyPatch, branchPreviews bool) *api.Problem {
	if req.CIGate != nil {
		if *req.CIGate != (api.GitHubCIGate{}) && !req.CIGate.Valid() {
			return api.ErrValidation("CI gate requires distinct YAML files in .github/workflows")
		}
		current.CIGate = *req.CIGate
	}
	if req.RootDir != nil {
		current.RootDir = *req.RootDir
	}
	if req.IgnoredPaths != nil {
		current.IgnoredPaths = append([]string(nil), (*req.IgnoredPaths)...)
	}
	if req.PreviewEnabled != nil {
		current.PreviewEnabled = *req.PreviewEnabled
	}
	if req.PreviewTTLHours != nil {
		current.PreviewTTLHours = *req.PreviewTTLHours
	}
	if req.PreviewBotPRs != nil {
		current.PreviewBotPRs = *req.PreviewBotPRs
	}
	if req.PreviewDraftPRs != nil {
		current.PreviewDraftPRs = *req.PreviewDraftPRs
	}
	if req.PreviewServicePolicy != nil {
		current.PreviewServicePolicy = *req.PreviewServicePolicy
	}
	if req.ProductionTrigger != nil {
		if !req.ProductionTrigger.Valid() {
			return api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid GitHub deployment policy", "production_trigger must be webhook or actions")
		}
		current.ProductionTrigger = *req.ProductionTrigger
	}
	if req.PreviewBrowserWorkflow != nil && (req.PreviewBrowserSpec == nil || *req.PreviewBrowserSpec == "" ||
		!api.ValidPreviewBrowserWorkflow(*req.PreviewBrowserWorkflow)) {
		return api.ErrValidation("provide a preview browser spec alongside a YAML file in .github/workflows")
	}
	if req.PreviewBrowserSpec != nil {
		spec := *req.PreviewBrowserSpec
		workflow := current.PreviewBrowserWorkflow
		if req.PreviewBrowserWorkflow != nil {
			workflow = *req.PreviewBrowserWorkflow
		}
		if spec == "" {
			current.PreviewBrowserAdvisory = false
			current.PreviewBrowserWorkflow, current.PreviewBrowserGeneration = "", ""
		} else if spec != current.PreviewBrowserSpec || (current.PreviewBrowserWorkflow != "" && workflow != current.PreviewBrowserWorkflow) {
			if workflow == "" {
				workflow = api.DefaultPreviewBrowserWorkflow
			}
			current.PreviewBrowserAdvisory = true
			current.PreviewBrowserWorkflow, current.PreviewBrowserGeneration = workflow, uuid.NewString()
		}
		current.PreviewBrowserSpec = spec
	}
	if req.PreviewMode != nil {
		if !req.PreviewMode.Valid() {
			return api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid GitHub deployment policy", "preview_mode must be app or branch")
		}
		if *req.PreviewMode == state.PreviewModeBranch && current.PreviewMode != state.PreviewModeBranch && !branchPreviews {
			return api.NewProblem(http.StatusConflict, api.CodeEnvironmentBranchUnavailable,
				"Branch previews are unavailable", "branch-backed PR previews are not enabled on this platform")
		}
		current.PreviewMode = *req.PreviewMode
	}
	if err := current.Validate(); err != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid GitHub deployment policy", err.Error())
	}
	return nil
}
