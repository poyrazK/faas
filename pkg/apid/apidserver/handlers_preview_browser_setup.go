package apidserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
	"gopkg.in/yaml.v3"
)

func (s *server) requirePreviewEnvironmentBrowserCheck(w http.ResponseWriter, r *http.Request, acct state.Account,
	parent state.App, policy state.GitHubDeployPolicy, proof api.PreviewBrowserRequirement) {
	if !api.ValidPreviewAppSlug(proof.Preview) || !api.ValidDeploymentResponseCheckID(proof.CheckID) || parent.PreviewOfSlug != "" {
		api.WriteProblem(w, api.ErrValidation("provide the root preview slug and passing browser check ID on its parent app"))
		return
	}
	reader, canRead := s.store.(state.PRPreviewEnvironmentReader)
	store, canRequire := s.store.(state.PreviewBrowserRequirementStore)
	if !canRead || !canRequire {
		api.WriteProblem(w, api.ErrCapacity("preview browser requirements are unavailable"))
		return
	}
	ctx := r.Context()
	root, err := s.store.AppBySlug(ctx, proof.Preview)
	if errors.Is(err, state.ErrNotFound) || err == nil && (root.AccountID != acct.ID || root.ProjectID != parent.ProjectID ||
		root.PreviewOfSlug != parent.Slug || root.Status == state.AppDeleted) {
		previewEnvironmentNotFound(w)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the root preview"))
		return
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, root.ID)
	if errors.Is(err, state.ErrNotFound) {
		previewEnvironmentNotFound(w)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the preview environment"))
		return
	}
	result, _, browser, ok := s.previewEnvironmentReadiness(w, ctx, env)
	if !ok {
		return
	}
	stale := api.NewProblem(http.StatusConflict, "preview_browser_proof_changed", "A current passing browser check is required",
		"Run the configured browser workflow, then use the latest passing check for the current PR head and releases.")
	if result.Phase != previewset.PhaseLive || browser == nil || browser.ID != proof.CheckID || browser.Outcome != api.PreviewBrowserCheckPassed {
		api.WriteProblem(w, stale)
		return
	}
	if problem := s.authorizeBrowserFixWorkloads(r, actorAccount(r, acct), root, *browser); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	err = store.RequirePreviewBrowserCheck(ctx, policy, state.SelectPreviewBrowserWorkloads(env.Set, env.Members), proof.CheckID)
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, stale)
		return
	}
	if err != nil {
		s.log.ErrorContext(ctx, "could not require preview browser check", "error", err)
		api.WriteProblem(w, api.ErrCapacity("could not require the preview browser check"))
		return
	}
	s.audit.Emit(ctx, "github.preview_browser.required", &acct.ID, map[string]any{
		"app_id": parent.ID, "project_id": parent.ProjectID, "check_id": proof.CheckID, "commit_sha": env.Set.CommitSHA,
	})
	// Return the policy as it stands after the write, including any
	// concurrent edits to unrelated settings.
	stored, problem := s.githubDeployPolicyForApp(r, parent, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, githubDeployPolicyDTO(stored, parent))
}

func (s *server) previewBrowserSetup(r *http.Request, acct state.Account, root state.App,
	env state.PRPreviewEnvironment, result previewset.Result, browser *api.PreviewBrowserCheck) *api.PreviewBrowserSetup {
	set := env.Set
	if set.BrowserSpec == "" || set.Closed || set.BranchFallback != "" ||
		!set.BrowserAdvisory && (browser != nil || set.BrowserWorkflow == "") {
		return nil
	}
	setup := &api.PreviewBrowserSetup{Workflow: set.BrowserWorkflow}
	if browser != nil {
		switch browser.Outcome {
		case api.PreviewBrowserCheckPassed:
			setup.Status = api.PreviewBrowserSetupPassed
			setup.NextAction = "Review the passing run, then make the browser check required for this project."
			setup.RequireCommand = fmt.Sprintf("gregale preview require-browser-check %s --browser-check %s", root.Slug, browser.ID)
		case api.PreviewBrowserCheckFailed:
			setup.Status = api.PreviewBrowserSetupFailed
			setup.NextAction = "Open the GitHub Actions run, fix the first failing test, and rerun the browser check."
		default:
			setup.Status = api.PreviewBrowserSetupRunning
			setup.NextAction = "Wait for the advisory browser check to finish."
		}
		return setup
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	status, access := s.previewBrowserPrerequisite(ctx, acct.ID, root.PreviewOfSlug, set)
	setup.Status = status
	switch setup.Status {
	case api.PreviewBrowserSetupPermission:
		setup.NextAction = "Approve Deployments write access for the Gregale GitHub App installation."
	case api.PreviewBrowserSetupWorkflow:
		setup.NextAction = fmt.Sprintf("Commit and push %s with the Gregale browser job and its Playwright spec to this pull request.", set.BrowserWorkflow)
	case api.PreviewBrowserSetupUnknown:
		setup.NextAction = "Check the GitHub installation’s repository access and confirm the workflow is committed to this pull request."
	default:
		selection := state.SelectPreviewBrowserWorkloads(set, env.Members)
		if selection.SHA == "" || set.BrowserAdvisory && result.Phase != previewset.PhaseLive {
			setup.Status = api.PreviewBrowserSetupWorkloads
			setup.NextAction = "Wait for the selected workloads and their HTTP checks to be ready."
		} else {
			s.inspectPreviewBrowserJob(ctx, r, acct, root, selection, setup, access)
		}
	}
	return setup
}

type previewBrowserGitHubAccess struct {
	client       *http.Client
	token        string
	actionsRead  bool
	actionsWrite bool
	tracksJobs   bool
	workflow     []byte
}

func (s *server) inspectPreviewBrowserJob(ctx context.Context, r *http.Request, acct state.Account, root state.App,
	selection state.PreviewBrowserSelection, setup *api.PreviewBrowserSetup, access previewBrowserGitHubAccess) {
	setup.NextAction = "Open GitHub Actions to watch the first run."
	if !access.tracksJobs {
		setup.NextAction = "Open GitHub Actions to watch the first run. Update the generated workflow to show job status in Gregale."
		return
	}
	if !access.actionsRead {
		setup.Status = api.PreviewBrowserSetupActionsPermission
		setup.NextAction = "Approve Actions read access for the Gregale GitHub App to see the browser job here."
		return
	}

	reader, ok := s.store.(state.PreviewBrowserJobReader)
	if !ok || s.authorizeBrowserFixWorkloads(r, actorAccount(r, acct), root, api.PreviewBrowserCheck{Workloads: selection.Workloads}) != nil {
		return
	}
	triggers, err := reader.PreviewBrowserJobTriggers(ctx, selection)
	if err != nil {
		return
	}
	job, err := githubd.ReadPreviewBrowserJob(ctx, access.client, access.token, selection.Set.RepoFullName,
		selection.Set.BrowserWorkflow, selection.Set.CommitSHA, triggers)
	if err != nil {
		setup.Status = api.PreviewBrowserSetupUnknown
		setup.NextAction = "Open GitHub Actions to check the browser job while Gregale cannot read its status."
		return
	}
	if job == nil {
		return
	}
	setup.GitHubJob = job
	setup.Status = job.Status
	switch job.Status {
	case api.PreviewBrowserJobQueued:
		setup.NextAction = "GitHub Actions has queued the browser job."
	case api.PreviewBrowserJobRunning:
		setup.NextAction = "GitHub Actions is running the browser job."
	case api.PreviewBrowserJobCompleted:
		setup.NextAction = "GitHub Actions finished without a browser result. Open the job to check how it reported to Gregale."
	case api.PreviewBrowserJobSkipped:
		setup.NextAction = "GitHub Actions skipped the browser job. Open the run to inspect the job conditions."
	case api.PreviewBrowserJobCancelled:
		setup.NextAction = "GitHub Actions cancelled the browser job. Open the job to rerun it for this release."
	default:
		setup.NextAction = "The GitHub Actions job failed before Gregale received a browser result. Open the job to diagnose and rerun it for this release."
	}
}

func (s *server) previewBrowserPrerequisite(ctx context.Context, accountID, parent string, set state.PRPreviewSet) (string, previewBrowserGitHubAccess) {
	reader, ok := s.githubd.(interface {
		GetInstallationAccess(context.Context, string, int64) (githubdgrpc.InstallationAccess, error)
	})
	if !ok || !api.ValidAgentRepository(set.RepoFullName) || !api.ValidPreviewBrowserWorkflow(set.BrowserWorkflow) ||
		!ci.ValidCommitSHA(set.CommitSHA) {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	access, err := reader.GetInstallationAccess(ctx, accountID, set.InstallationID)
	if err != nil {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	if p := access.Permissions["deployments"]; p != "write" && p != "admin" {
		return api.PreviewBrowserSetupPermission, previewBrowserGitHubAccess{}
	}
	if access.Permissions["contents"] == "" {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	token, _, err := s.githubd.MintInstallationToken(ctx, accountID, set.InstallationID)
	if err != nil || token == "" {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	endpoint := "https://api.github.com/repos/" + set.RepoFullName + "/contents/" + set.BrowserWorkflow + "?ref=" + url.QueryEscape(set.CommitSHA)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		// GitHub also returns 404 for inaccessible private repositories.
		if lookup, ok := s.githubd.(githubdgrpc.InstallationRepositoryService); ok {
			if _, found, err := lookup.GetInstallationRepository(ctx, accountID, set.InstallationID, set.RepoFullName); err != nil || !found {
				return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
			}
		}
		return api.PreviewBrowserSetupWorkflow, previewBrowserGitHubAccess{}
	}
	if resp.StatusCode != http.StatusOK {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	const maxWorkflow = 256 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWorkflow+1))
	if err != nil || len(data) > maxWorkflow {
		return api.PreviewBrowserSetupUnknown, previewBrowserGitHubAccess{}
	}
	configured, tracksJobs := previewBrowserWorkflowConfigured(data, parent, set.BrowserSpec)
	if !configured {
		return api.PreviewBrowserSetupWorkflow, previewBrowserGitHubAccess{}
	}
	actions := access.Permissions["actions"]
	return api.PreviewBrowserSetupWaiting, previewBrowserGitHubAccess{
		client: client, token: token, actionsRead: actions == "read" || actions == "write" || actions == "admin",
		actionsWrite: actions == "write" || actions == "admin", tracksJobs: tracksJobs, workflow: data,
	}
}

func previewBrowserWorkflowConfigured(data []byte, parent, spec string) (configured, tracksJobs bool) {
	var workflow struct {
		RunName string    `yaml:"run-name"`
		On      yaml.Node `yaml:"on"`
		Jobs    map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if yaml.Unmarshal(data, &workflow) != nil || !runsOnPreviewDeployment(workflow.On) {
		return false, false
	}
	for _, job := range workflow.Jobs {
		for _, step := range job.Steps {
			if strings.Contains(step.Uses, "/.github/actions/preview-browser-check@") &&
				step.With["app"] == parent && step.With["spec"] == spec && step.With["whole-preview"] == "true" {
				return true, strings.Contains(workflow.RunName, api.PreviewBrowserRunNamePrefix) && strings.Contains(workflow.RunName, "github.event.deployment.id")
			}
		}
	}
	return false, false
}

func runsOnPreviewDeployment(on yaml.Node) bool {
	const event = "deployment_status"
	switch on.Kind {
	case yaml.ScalarNode:
		return on.Value == event
	case yaml.SequenceNode:
		for _, value := range on.Content {
			if value.Value == event {
				return true
			}
		}
	case yaml.MappingNode:
		for i := 0; i < len(on.Content); i += 2 {
			if on.Content[i].Value == event {
				return true
			}
		}
	}
	return false
}
