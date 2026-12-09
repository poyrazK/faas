package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

const defaultGithubSetupWorkflow = api.DefaultPreviewBrowserWorkflow

const (
	githubSetupRolloutStandard            = "standard"
	githubSetupRolloutSafe                = "safe"
	githubSetupPreviewServicesDeny        = "deny"
	githubSetupPreviewServicesAllowMarked = "allow_marked"
)

type githubSetupReceipt struct {
	App                  string                           `json:"app"`
	Repo                 string                           `json:"repo"`
	ProductionBranch     string                           `json:"production_branch"`
	WorkflowPath         string                           `json:"workflow_path"`
	Rollout              string                           `json:"rollout"`
	WaitFor              string                           `json:"wait_for,omitempty"`
	VerifyPreview        string                           `json:"verify_preview,omitempty"`
	FirstPreview         *githubSetupFirstPreview         `json:"first_preview,omitempty"`
	RequireBrowserCheck  string                           `json:"require_browser_check,omitempty"`
	BrowserChecks        string                           `json:"browser_checks,omitempty"`
	VerifyProduction     string                           `json:"verify_production,omitempty"`
	WorkflowChanged      bool                             `json:"workflow_changed"`
	WorkflowWritten      bool                             `json:"workflow_written"`
	DryRun               bool                             `json:"dry_run,omitempty"`
	Binding              *api.InstallBindResponse         `json:"binding,omitempty"`
	Policy               *api.GitHubDeploymentPolicy      `json:"policy,omitempty"`
	PolicyPatch          *api.GitHubDeploymentPolicyPatch `json:"policy_patch,omitempty"`
	WorkflowContent      string                           `json:"workflow_content,omitempty"`
	ActionUpdatesPath    string                           `json:"action_updates_path,omitempty"`
	ActionUpdatesChanged bool                             `json:"action_updates_changed,omitempty"`
	ActionUpdatesWritten bool                             `json:"action_updates_written,omitempty"`
	ActionUpdatesContent string                           `json:"action_updates_content,omitempty"`
}

// cmdGithubSetup turns the existing GitHub bind, preview policy, and Actions
// primitives into one safe bootstrap flow. Local file conflicts are checked
// before any API mutation; a dry run performs no auth, network, or filesystem
// writes.
func cmdGithubSetup(args []string) int {
	fs := newFlagSet("github setup", flag.ContinueOnError)
	repo := fs.String("repo", "", "GitHub repository OWNER/NAME (required for a dry run; otherwise defaults to the current binding)")
	productionBranch := fs.String("production-branch", "", "production branch (defaults to the current binding or the repository's default branch)")
	installationID := fs.Int64("installation-id", 0, "GitHub App installation id (the app's, or the account's only one, when omitted)")
	deployBranches := fs.String("deploy-branches", "", "comma-separated branch=environment mappings (default or a registered project environment)")
	pinnedSHA := fs.String("pinned-sha", "", "pin the generated deploy Action to this full 40-character commit SHA (default: immutable SHA embedded in the CLI release)")
	pinAction := fs.Bool("pin-action", false, "resolve the current v0 deploy Action tag to its commit SHA")
	enableActionUpdates := fs.Bool("enable-action-updates", false, "add a weekly GitHub Actions Dependabot updater")
	workflow := fs.String("workflow", defaultGithubSetupWorkflow, "workflow path relative to the repository root")
	preview := fs.Bool("preview", false, "enable pull-request previews")
	noPreview := fs.Bool("no-preview", false, "disable pull-request previews")
	verifyPreview := fs.String("verify-preview", "", "enable PR previews and verify this app-relative GET path")
	nativePreview := fs.Bool("native-preview-verification", false, "verify PR previews with the existing gregale.verify.yaml contract")
	browserChecks := fs.String("browser-checks", "", "run this repository-relative Playwright spec against each private PR deployment")
	requirePreviewBrowser := fs.String("require-preview-browser-check", "", "prepare an advisory Playwright check for the private PR preview environment, or clear it with an empty value")
	verifyProduction := fs.String("verify-production", "", "stage production releases at 0% and require a passing GET to this path")
	afterVerified := fs.Bool("after-production-verified", false, "run a GitHub Actions smoke job after exact production verification")
	requireGitHubCheck := fs.String("require-github-check", "", "require an exact GitHub Actions workflow job before the staged release takes traffic")
	requireDeploymentCheck := fs.String("require-deployment-check", "", "require a GitHub Actions job run against the exact staged deployment")
	requireBrowserCheck := fs.String("require-browser-check", "", "require this Playwright spec to pass on the staged production release")
	previewActionSHA := fs.String("preview-action-sha", "", "override the preview Action's source commit pin")
	previewTTLHours := fs.Int("preview-ttl-hours", 0, "preview lease in hours (1-720)")
	previewBots := fs.Bool("preview-bots", false, "preview pull requests opened by bots such as Dependabot")
	noPreviewBots := fs.Bool("no-preview-bots", false, "skip previews for pull requests opened by bots (the default)")
	previewDrafts := fs.Bool("preview-drafts", false, "preview draft pull requests (the default)")
	noPreviewDrafts := fs.Bool("no-preview-drafts", false, "preview a draft pull request only once it is ready for review")
	previewServicePolicy := fs.String("preview-service-policy", "", "preview-to-production service calls: deny|allow_marked")
	previewMode := fs.String("preview-mode", "", "how pull requests are previewed: branch, an environment branch of production per pull request (new projects start here where environment branches are enabled), or app, preview apps; neither gets production's secrets, both get the apps' pr-preview values")
	rootDir := fs.String("root-dir", "", "repository-relative source root for the root workload")
	ignore := fs.String("ignore", "", "comma-separated ignored change paths")
	rollout := fs.String("rollout", githubSetupRolloutStandard, "production rollout mode: standard|safe")
	waitFor := fs.String("wait-for", "", "deploy a branch push only after this GitHub Actions workflow (its name: field) succeeds for the commit")
	dryRun := fs.Bool("dry-run", false, "show generated files without writing or changing remote state")
	force := fs.Bool("force", false, "overwrite an existing workflow file")

	flags, positional := splitArgsForFlags(args, "preview", "no-preview", "preview-bots", "no-preview-bots",
		"preview-drafts", "no-preview-drafts", "dry-run", "force", "pin-action", "enable-action-updates", "after-production-verified", "native-preview-verification")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	var verifyProductionSet, requireBrowserCheckSet, requireGitHubCheckSet, requireDeploymentCheckSet bool
	fs.Visit(func(f *flag.Flag) {
		verifyProductionSet = verifyProductionSet || f.Name == "verify-production"
		requireBrowserCheckSet = requireBrowserCheckSet || f.Name == "require-browser-check"
		requireGitHubCheckSet = requireGitHubCheckSet || f.Name == "require-github-check"
		requireDeploymentCheckSet = requireDeploymentCheckSet || f.Name == "require-deployment-check"
	})
	if verifyProductionSet && (!api.ValidStagedProductionVerificationPath(*verifyProduction) || *rollout != githubSetupRolloutStandard) {
		return printErr("Invalid --verify-production", errors.New("use a concrete app-relative GET path without a query or fragment, such as /healthz, with the standard rollout"))
	}
	if *afterVerified && !verifyProductionSet {
		return printErr("Invalid --after-production-verified", errors.New("pass --verify-production with an app-relative health path without a query or fragment"))
	}
	if requireBrowserCheckSet && (!verifyProductionSet || !api.ValidBrowserCheckSpec(*requireBrowserCheck)) {
		return printErr("Invalid --require-browser-check", errors.New("pass --verify-production and a repository-relative Playwright spec such as tests/production.spec.ts"))
	}
	if requireGitHubCheckSet {
		if _, _, valid := api.ParseGitHubReleaseCheck(*requireGitHubCheck); !valid || !verifyProductionSet {
			return printErr("Invalid --require-github-check", errors.New("pass --verify-production and an exact job such as .github/workflows/ci.yml:tests"))
		}
	}
	if requireDeploymentCheckSet {
		if _, _, valid := api.ParseGitHubReleaseCheck(*requireDeploymentCheck); !valid || !verifyProductionSet || requireGitHubCheckSet {
			return printErr("Invalid --require-deployment-check", errors.New("pass --verify-production and one .github/workflows/FILE.yml:JOB selector"))
		}
	}
	if len(positional) != 1 || !validCLISlug(positional[0]) {
		PrintUsage(os.Stderr, "usage: gregale github setup <slug> [flags]", "github")
		return 1
	}
	if *preview && *noPreview {
		return printErr("Invalid preview flags", errors.New("--preview and --no-preview cannot be used together"))
	}
	if *previewBots && *noPreviewBots {
		return printErr("Invalid preview flags", errors.New("--preview-bots and --no-preview-bots cannot be used together"))
	}
	if *previewDrafts && *noPreviewDrafts {
		return printErr("Invalid preview flags", errors.New("--preview-drafts and --no-preview-drafts cannot be used together"))
	}
	if *previewTTLHours != 0 && (*previewTTLHours < 1 || *previewTTLHours > 720) {
		return printErr("Invalid --preview-ttl-hours", errors.New("must be between 1 and 720 hours"))
	}
	if *previewServicePolicy != "" && !validGithubSetupPreviewServicePolicy(*previewServicePolicy) {
		return printErr("Invalid --preview-service-policy", errors.New("must be deny or allow_marked"))
	}
	if *previewMode != "" && *previewMode != "app" && *previewMode != "branch" {
		return printErr("Invalid --preview-mode", errors.New("must be app or branch"))
	}
	var verification githubSetupPreviewVerification
	var verifyPreviewSet, browserChecksSet, requirePreviewBrowserSet, workflowSet bool
	fs.Visit(func(f *flag.Flag) {
		verifyPreviewSet = verifyPreviewSet || f.Name == "verify-preview"
		browserChecksSet = browserChecksSet || f.Name == "browser-checks"
		requirePreviewBrowserSet = requirePreviewBrowserSet || f.Name == "require-preview-browser-check"
		workflowSet = workflowSet || f.Name == "workflow"
	})
	if *requirePreviewBrowser != "" && (!api.ValidBrowserCheckSpec(*requirePreviewBrowser) || browserChecksSet) {
		return printErr("Invalid --require-preview-browser-check", errors.New("choose one repository-relative Playwright spec"))
	}
	if *nativePreview {
		if verifyPreviewSet || *noPreview || *previewMode == "branch" {
			return printErr("Invalid --native-preview-verification", errors.New("use app-mode PR previews and choose one of --native-preview-verification and --verify-preview"))
		}
		*preview = true
	}
	if verifyPreviewSet || browserChecksSet || *requirePreviewBrowser != "" {
		if verifyPreviewSet && (!api.ValidDeploymentResponseCheckPath(*verifyPreview) || strings.Contains(*verifyPreview, "${{")) {
			return printErr("Invalid --verify-preview", errors.New("use an app-relative GET path such as /healthz"))
		}
		if browserChecksSet && !api.ValidBrowserCheckSpec(*browserChecks) {
			return printErr("Invalid --browser-checks", errors.New("use a repository-relative Playwright spec such as tests/preview.spec.ts"))
		}
		if *noPreview || *previewMode == "branch" {
			return printErr("Invalid preview checks", errors.New("preview checks require PR previews in app mode"))
		}
		pin := *previewActionSHA
		if pin == "" {
			pin = wire.GitSHA
		}
		sha, err := normalizeGithubActionSHA(pin)
		if err != nil {
			return printErr("Could not pin the preview Action", errors.New("use a released Gregale CLI or pass the full source commit containing the preview Action with --preview-action-sha"))
		}
		verification = githubSetupPreviewVerification{Path: *verifyPreview, BrowserSpec: *browserChecks, ActionSHA: sha}
		if *requirePreviewBrowser != "" {
			verification.BrowserSpec = *requirePreviewBrowser
			verification.RequireEnvironmentBrowser = true
		}
		*preview = true
	} else if *previewActionSHA != "" {
		return printErr("Invalid --preview-action-sha", errors.New("use it with --verify-preview, --browser-checks or --require-preview-browser-check"))
	}
	if !validGithubSetupRollout(*rollout) {
		return printErr("Invalid --rollout", errors.New("must be standard or safe"))
	}
	*waitFor = strings.TrimSpace(*waitFor)
	if *waitFor != "" && !validGithubSetupWorkflowName(*waitFor) {
		return printErr("Invalid --wait-for", errors.New("name a workflow by its name: field, up to 255 printable characters"))
	}
	if *pinnedSHA != "" {
		sha, err := normalizeGithubActionSHA(*pinnedSHA)
		if err != nil {
			return printErr("Invalid --pinned-sha", err)
		}
		*pinnedSHA = sha
	}
	if verifyProductionSet && *pinnedSHA == "" && !*pinAction {
		sha, err := normalizeGithubActionSHA(wire.GitSHA)
		if err != nil {
			return printErr("Could not pin the staged production Action", errors.New("use a released Gregale CLI or pass the full source commit containing the stage-production Action with --pinned-sha"))
		}
		*pinnedSHA = sha
	}
	if *pinAction && *pinnedSHA != "" {
		return printErr("Invalid Action pin flags", errors.New("--pin-action and --pinned-sha cannot be used together"))
	}
	if *pinAction && *dryRun {
		return printErr("Invalid --pin-action", errors.New("--pin-action resolves a remote tag and cannot be used with --dry-run; pass --pinned-sha for a network-free preview"))
	}

	workflowPath, err := githubSetupWorkflowPath(*workflow)
	if err != nil {
		return printErr("Invalid --workflow", err)
	}
	parsedBranches, err := parseGithubSetupDeployBranches(*deployBranches)
	if err != nil {
		return printErr("Invalid --deploy-branches", err)
	}
	ignoredPaths, err := parseGithubSetupIgnoredPaths(*ignore)
	if err != nil {
		return printErr("Invalid --ignore", err)
	}
	if *rootDir != "" {
		if _, err := githubSetupRepoPath(*rootDir, "--root-dir"); err != nil {
			return printErr("Invalid --root-dir", err)
		}
	}

	repoName := strings.TrimSpace(*repo)
	if repoName != "" && !validGithubSetupRepo(repoName) {
		return printErr("Invalid --repo", errors.New("expected a GitHub repository in OWNER/NAME form"))
	}
	branch := strings.TrimSpace(*productionBranch)
	if branch != "" && !validGithubSetupBranch(branch) {
		return printErr("Invalid --production-branch", errors.New("contains an unsupported Git branch character"))
	}

	root, err := gitRootFromCwd(".")
	if err != nil {
		if errors.Is(err, ErrNotInGitRepo) {
			return printErr("GitHub setup requires a Git repository", errors.New("run this command from inside the repository that should receive the workflow"))
		}
		return printErr("Could not locate the Git repository", err)
	}
	workflowFile := filepath.Join(root, workflowPath)
	var actionUpdates githubSetupFileChange
	if *enableActionUpdates {
		actionUpdates, err = prepareGithubActionsDependabot(filepath.Join(root, defaultGithubSetupDependabotPath))
		if err != nil {
			return printErr("Could not prepare GitHub Actions Dependabot updates", err)
		}
	}
	policyPatch := githubSetupPolicyPatch(*preview, *noPreview, *previewTTLHours, *rootDir, ignoredPaths, *previewServicePolicy)
	if requirePreviewBrowserSet {
		policyPatch.PreviewBrowserSpec = requirePreviewBrowser
		if *requirePreviewBrowser != "" {
			if !api.ValidPreviewBrowserWorkflow(workflowPath) {
				return printErr("Invalid --workflow", errors.New("use a YAML file in .github/workflows for a preview environment browser check"))
			}
			policyPatch.PreviewBrowserWorkflow = &workflowPath
		}
	}
	if *previewBots || *noPreviewBots {
		policyPatch.PreviewBotPRs = previewBots
	}
	if *previewDrafts || *noPreviewDrafts {
		policyPatch.PreviewDraftPRs = previewDrafts
	}
	if *previewMode != "" {
		policyPatch.PreviewMode = previewMode
	}
	// Native enrollment changes only preview policy unless the caller explicitly
	// asks setup to render a workflow. In particular, --force alone is not a
	// request to reset a production workflow or its saved CI gate.
	nativePreviewSet, configureProduction := false, false
	fs.Visit(func(flag *flag.Flag) {
		switch flag.Name {
		case "native-preview-verification":
			nativePreviewSet = true
		case "rollout", "wait-for", "verify-production", "require-browser-check", "require-github-check",
			"require-deployment-check", "after-production-verified", "pinned-sha", "pin-action":
			configureProduction = true
		}
	})
	renderProduction := !nativePreviewSet || configureProduction
	previewWorkflow := nativePreviewSet && !renderProduction &&
		(verification.Path != "" || browserChecksSet || *requirePreviewBrowser != "")
	renderWorkflow := renderProduction || previewWorkflow
	if !renderProduction {
		policyPatch.ProductionTrigger = nil
	}
	defaultPreviewPath := ".github/workflows/gregale-preview-" + positional[0] + ".yml"
	if previewWorkflow {
		if !workflowSet {
			workflowPath = defaultPreviewPath
			workflowFile = filepath.Join(root, workflowPath)
		}
		if verification.RequireEnvironmentBrowser {
			if !api.ValidPreviewBrowserWorkflow(workflowPath) {
				return printErr("Invalid --workflow", errors.New("use a YAML file in .github/workflows for a preview environment browser check"))
			}
			policyPatch.PreviewBrowserWorkflow = &workflowPath
		}
	}
	if nativePreviewSet {
		policyPatch.NativePreviewRequired = nativePreview
	}
	previewCheckPath := verification.Path
	var nativeContractPath string
	if *dryRun {
		if *nativePreview {
			previewCheckPath, nativeContractPath, err = githubSetupReadNativePreviewContract(root, *rootDir)
			if err != nil {
				return printErr("Could not prepare native preview verification", err)
			}
		}
		if repoName == "" {
			return printErr("Dry run needs --repo", errors.New("pass --repo OWNER/NAME so the workflow can be rendered without reading remote state"))
		}
		if branch == "" {
			branch = "main"
		}
		if *waitFor != "" {
			gate, err := githubSetupCIGate(root, workflowPath, *waitFor, githubSetupWorkflowBranches(branch, parsedBranches))
			if err != nil {
				return printErr("Invalid --wait-for", err)
			}
			policyPatch.CIGate = &gate
		}
		if err := validateGithubProductionStaging(*verifyProduction, parsedBranches); err != nil {
			return printErr("Invalid --verify-production", err)
		}
		desired := renderGithubSetupWorkflow(positional[0], repoName, branch, *rollout, parsedBranches, *pinnedSHA, false, *waitFor, verification, *verifyProduction, *requireBrowserCheck, *requireGitHubCheck, strconv.FormatBool(*afterVerified), *requireDeploymentCheck)
		if previewWorkflow {
			desired = renderGithubSetupPreviewOnlyWorkflow(positional[0], verification)
		}
		var existing []byte
		var exists bool
		if renderWorkflow {
			existing, exists, err = readGithubSetupWorkflow(workflowFile, previewWorkflow)
		}
		if err != nil {
			return printErr("Could not inspect the workflow file", err)
		}
		if !renderWorkflow {
			desired = ""
			workflowPath = ""
		}
		changed := renderWorkflow && (!exists || !bytes.Equal(existing, []byte(desired)))
		if exists && changed && !*force {
			return printErr("Workflow already exists", fmt.Errorf("%s differs from the generated workflow; review it or rerun with --force", workflowPath))
		}
		receipt := githubSetupReceipt{
			App:                 positional[0],
			Repo:                repoName,
			ProductionBranch:    branch,
			WorkflowPath:        workflowPath,
			Rollout:             *rollout,
			WaitFor:             *waitFor,
			VerifyPreview:       previewCheckPath,
			BrowserChecks:       verification.BrowserSpec,
			RequireBrowserCheck: *requireBrowserCheck,
			VerifyProduction:    *verifyProduction,
			WorkflowChanged:     changed,
			DryRun:              true,
			PolicyPatch:         policyPatch,
			WorkflowContent:     desired,
		}
		if *enableActionUpdates {
			receipt.ActionUpdatesPath = defaultGithubSetupDependabotPath
			receipt.ActionUpdatesChanged = actionUpdates.Changed
			receipt.ActionUpdatesContent = string(actionUpdates.Desired)
		}
		receipt.FirstPreview = githubSetupPreviewHandoff(receipt, nativeContractPath)
		return renderGithubSetupReceipt(receipt, existing, exists)
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	status, err := client.GetGitHubConnection(ctx, positional[0])
	if err != nil {
		return printErr("GitHub status failed", err)
	}

	if repoName == "" {
		repoName = strings.TrimSpace(status.RepoFullName)
		if repoName == "" {
			return printErr("GitHub setup needs a repository", errors.New("pass --repo OWNER/NAME or bind the app before running setup"))
		}
		if !validGithubSetupRepo(repoName) {
			return printErr("GitHub setup found an invalid repository binding", errors.New("rerun with --repo OWNER/NAME"))
		}
	}
	// An app without a project keeps only its production trigger and
	// whether it gets previews; every other setting belongs to a project
	// (ADR-20261101160300). Refuse those flags before anything changes.
	currentPolicy, err := githubSetupCurrentPolicy(ctx, client, positional[0])
	if err != nil {
		return printErr("GitHub deployment policy failed", err)
	}
	savedPreviewOnly := false
	if renderProduction && currentPolicy.PreviewBrowserWorkflow != "" {
		savedPath, err := githubSetupWorkflowPath(currentPolicy.PreviewBrowserWorkflow)
		if err != nil {
			return printErr("Invalid configured workflow", err)
		}
		savedFile := filepath.Join(root, savedPath)
		saved, _, err := readGithubSetupFile(savedFile)
		if err != nil {
			return printErr("Could not inspect the configured workflow", err)
		}
		savedPreviewOnly = savedPath == defaultPreviewPath || bytes.HasPrefix(saved, []byte(githubSetupPreviewWorkflowMarker))
		if !workflowSet && !savedPreviewOnly {
			workflowPath, workflowFile = savedPath, savedFile
		}
	}
	if renderProduction && !savedPreviewOnly && !requirePreviewBrowserSet && !*noPreview && currentPolicy.PreviewBrowserSpec != "" {
		pin := verification.ActionSHA
		if pin == "" {
			pin = wire.GitSHA
		}
		sha, err := normalizeGithubActionSHA(pin)
		if err != nil {
			return printErr("Could not pin the preview Action", err)
		}
		verification.BrowserSpec, verification.ActionSHA = currentPolicy.PreviewBrowserSpec, sha
		verification.RequireEnvironmentBrowser = true
		if currentPolicy.PreviewBrowserWorkflow != "" && workflowPath != currentPolicy.PreviewBrowserWorkflow {
			if !api.ValidPreviewBrowserWorkflow(workflowPath) {
				return printErr("Invalid --workflow", errors.New("use a YAML file in .github/workflows for a preview environment browser check"))
			}
			policyPatch.PreviewBrowserSpec = &currentPolicy.PreviewBrowserSpec
			policyPatch.PreviewBrowserWorkflow = &workflowPath
		}
	}
	if (*nativePreview || verification.Path != "" || verification.BrowserSpec != "") && currentPolicy.PreviewMode == "branch" && *previewMode != "app" {
		return printErr("Invalid preview checks", errors.New("the app uses branch previews; pass --preview-mode app to switch explicitly"))
	}
	if currentPolicy.ProjectID == "" {
		if requirePreviewBrowserSet {
			return printErr("--require-preview-browser-check needs a project-backed app", errors.New("configure the check on the project's root app"))
		}
		if flag := githubSetupProjectOnlyFlag(fs); flag != "" {
			return printErr("--"+flag+" needs a project-backed app", errors.New("an app without a project can bind a repository, hand production deploys to GitHub Actions and turn previews on or off; preview tuning, root directory, ignored paths and branch mappings are project settings"))
		}
		policyPatch = &api.GitHubDeploymentPolicyPatch{
			ProductionTrigger: policyPatch.ProductionTrigger, PreviewEnabled: policyPatch.PreviewEnabled,
			NativePreviewRequired: policyPatch.NativePreviewRequired,
		}
	}
	if nativePreviewSet && currentPolicy.NativePreviewRequired == nil {
		return printErr("Native preview policy unavailable", errors.New("this Gregale API cannot persist a required native preview check"))
	}
	if *nativePreview {
		sourceRoot := currentPolicy.WorkloadRootDir
		if sourceRoot == "" {
			sourceRoot = currentPolicy.RootDir
			if policyPatch.RootDir != nil {
				sourceRoot = *policyPatch.RootDir
			}
		}
		previewCheckPath, nativeContractPath, err = githubSetupReadNativePreviewContract(root, sourceRoot)
		if err != nil {
			return printErr("Could not prepare native preview verification", err)
		}
		if err := githubSetupRequireNativePreviewCapability(ctx, client); err != nil {
			return printErr("Native preview verification unavailable", err)
		}
	}
	bindInstallation := *installationID
	if bindInstallation == 0 {
		bindInstallation, err = githubBindInstallation(status)
	}
	if branch == "" && status.Connected && strings.EqualFold(strings.TrimSpace(status.RepoFullName), repoName) {
		branch = strings.TrimSpace(status.ProductionBranch)
	}
	if branch == "" {
		// The workflow names the branch before the bind happens, so read
		// the repository's default branch the bind would take.
		if err != nil {
			return printErr("GitHub setup needs an installation", err)
		}
		branch, err = githubRepositoryDefaultBranch(ctx, client, bindInstallation, repoName)
		if err != nil {
			return printErr("Could not read the repository's default branch", err)
		}
	}
	if !validGithubSetupBranch(branch) {
		return printErr("Invalid production branch", errors.New("the bound or requested branch contains an unsupported character"))
	}
	if verification.Path != "" && currentPolicy.ProjectID == "" && bindInstallation > 0 {
		if err := client.CheckGitHubPreviewRoot(ctx, positional[0], repoName, branch, bindInstallation); err != nil {
			return printErr("Could not prepare GitHub Actions preview verification", err)
		}
	}
	workflowBranches := parsedBranches
	if workflowBranches == nil {
		workflowBranches = status.DeployBranches
	}
	if err := validateGithubSetupDeployBranches(workflowBranches); err != nil {
		return printErr("Invalid saved deploy branch mappings", err)
	}
	if *waitFor != "" {
		gate, err := githubSetupCIGate(root, workflowPath, *waitFor, githubSetupWorkflowBranches(branch, workflowBranches))
		if err != nil {
			return printErr("Invalid --wait-for", err)
		}
		policyPatch.CIGate = &gate
	} else if currentPolicy.CIGate != nil {
		if nativePreviewSet {
			if renderProduction {
				return printErr("Production workflow uses a saved CI gate", errors.New("pass --wait-for with its CI workflow name when regenerating the production workflow"))
			}
		} else {
			policyPatch.CIGate = &api.GitHubCIGate{}
		}
	}
	actionSHA := *pinnedSHA
	if *pinAction {
		actionSHA, err = resolveGithubActionSHA(ctx)
		if err != nil {
			return printErr("Could not pin the deploy Action", err)
		}
	}
	if err := validateGithubProductionStaging(*verifyProduction, workflowBranches); err != nil {
		return printErr("Invalid --verify-production", err)
	}
	desired := renderGithubSetupWorkflow(positional[0], repoName, branch, *rollout, workflowBranches, actionSHA, *pinAction, *waitFor, verification, *verifyProduction, *requireBrowserCheck, *requireGitHubCheck, strconv.FormatBool(*afterVerified), *requireDeploymentCheck)
	if previewWorkflow {
		desired = renderGithubSetupPreviewOnlyWorkflow(positional[0], verification)
	}
	var existing []byte
	var exists bool
	if renderWorkflow {
		existing, exists, err = readGithubSetupWorkflow(workflowFile, previewWorkflow)
	}
	if err != nil {
		return printErr("Could not inspect the workflow file", err)
	}
	if !renderWorkflow {
		workflowPath = ""
	}
	changed := renderWorkflow && (!exists || !bytes.Equal(existing, []byte(desired)))
	if exists && changed && !*force {
		return printErr("Workflow already exists", fmt.Errorf("%s differs from the generated workflow; review it or rerun with --force", workflowPath))
	}
	receipt := githubSetupReceipt{
		App:                 positional[0],
		Repo:                repoName,
		ProductionBranch:    branch,
		WorkflowPath:        workflowPath,
		Rollout:             *rollout,
		WaitFor:             *waitFor,
		VerifyPreview:       previewCheckPath,
		BrowserChecks:       verification.BrowserSpec,
		RequireBrowserCheck: *requireBrowserCheck,
		VerifyProduction:    *verifyProduction,
		WorkflowChanged:     changed,
		PolicyPatch:         policyPatch,
	}
	if *enableActionUpdates {
		receipt.ActionUpdatesPath = defaultGithubSetupDependabotPath
		receipt.ActionUpdatesChanged = actionUpdates.Changed
	}

	bindingMutation := strings.TrimSpace(*repo) != "" || strings.TrimSpace(*productionBranch) != "" || strings.TrimSpace(*deployBranches) != ""
	if bindingMutation {
		if bindInstallation <= 0 {
			if _, err := githubBindInstallation(status); err != nil {
				return printErr("GitHub bind failed", err)
			}
		}
		bound, err := client.BindGitHubConnection(ctx, positional[0], api.InstallBindRequest{
			InstallationID:   bindInstallation,
			RepoFullName:     repoName,
			ProductionBranch: branch,
			DeployBranches:   parsedBranches,
		})
		if err != nil {
			return printErr("GitHub bind failed", err)
		}
		receipt.Binding = &bound
	}
	if changed {
		if err := writeGithubSetupWorkflow(workflowFile, []byte(desired)); err != nil {
			return printErr("Could not write the workflow file", err)
		}
		receipt.WorkflowWritten = true
	}
	if actionUpdates.Changed {
		if err := writeGithubSetupFile(actionUpdates.Path, actionUpdates.Desired); err != nil {
			if changed {
				if rollbackErr := restoreGithubSetupFile(workflowFile, existing, exists); rollbackErr != nil {
					err = errors.Join(err, fmt.Errorf("restore workflow after Dependabot config write failure: %w", rollbackErr))
				}
			}
			return printErr("Could not write GitHub Actions Dependabot config", err)
		}
		receipt.ActionUpdatesWritten = true
	}
	if policyPatch != nil {
		policy, err := client.PatchGitHubDeploymentPolicy(ctx, positional[0], *policyPatch)
		if err == nil && nativePreviewSet && (policy.NativePreviewRequired == nil || *policy.NativePreviewRequired != *nativePreview) {
			err = errors.New("Gregale did not confirm the native preview requirement")
		}
		if err != nil {
			if changed {
				if rollbackErr := restoreGithubSetupWorkflow(workflowFile, existing, exists); rollbackErr != nil {
					err = errors.Join(err, fmt.Errorf("restore workflow after policy failure: %w", rollbackErr))
				}
			}
			if receipt.ActionUpdatesWritten {
				if rollbackErr := restoreGithubSetupFile(actionUpdates.Path, actionUpdates.Existing, actionUpdates.Exists); rollbackErr != nil {
					err = errors.Join(err, fmt.Errorf("restore Dependabot config after policy failure: %w", rollbackErr))
				}
			}
			return printErr("GitHub deployment policy update failed", err)
		}
		receipt.Policy = &policy
	}

	receipt.FirstPreview = githubSetupPreviewHandoff(receipt, nativeContractPath)

	return renderGithubSetupReceipt(receipt, existing, exists)
}

// Older API versions report project_required for standalone apps.
func githubSetupCurrentPolicy(ctx context.Context, client *Client, slug string) (api.GitHubDeploymentPolicy, error) {
	policy, err := client.GetGitHubDeploymentPolicy(ctx, slug)
	if p := api.AsProblem(err); p != nil && p.Code == "project_required" {
		return api.GitHubDeploymentPolicy{}, nil
	}
	return policy, err
}

// githubSetupProjectOnlyFlag names the first flag set that only a
// project-backed app supports, or "".
func githubSetupProjectOnlyFlag(fs *flag.FlagSet) string {
	projectOnly := map[string]bool{"preview-ttl-hours": true, "preview-bots": true,
		"no-preview-bots": true, "preview-drafts": true, "no-preview-drafts": true, "preview-service-policy": true,
		"root-dir": true, "ignore": true, "deploy-branches": true, "preview-mode": true}
	found := ""
	fs.Visit(func(f *flag.Flag) {
		if found == "" && projectOnly[f.Name] {
			found = f.Name
		}
	})
	return found
}

// githubRepositoryDefaultBranch reads repo's default branch from the
// repositories installationID can see.
func githubRepositoryDefaultBranch(ctx context.Context, client *Client, installationID int64, repo string) (string, error) {
	repos, err := client.ListGitHubRepositoriesForInstallation(ctx, installationID)
	if err != nil {
		return "", err
	}
	for _, candidate := range repos {
		if strings.EqualFold(candidate.FullName, repo) {
			if candidate.DefaultBranch == "" {
				return "", fmt.Errorf("%s has no default branch; push an initial commit or pass --production-branch", repo)
			}
			if !validGithubSetupBranch(candidate.DefaultBranch) {
				return "", fmt.Errorf("the default branch of %s contains an unsupported character; pass --production-branch", repo)
			}
			return candidate.DefaultBranch, nil
		}
	}
	return "", fmt.Errorf("the GitHub installation cannot see %s; add this repository to that installation and retry setup", repo)
}

const githubActionPinResolveTimeout = 20 * time.Second

func resolveGithubActionSHA(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, githubActionPinResolveTimeout)
	defer cancel()

	tagRef := "refs/tags/" + githubActionVersion
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", "https://github.com/"+githubActionRepo+".git", tagRef, tagRef+"^{}")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat")
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("timed out resolving %s@%s: %w", githubActionRepo, githubActionVersion, ctx.Err())
		}
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("could not resolve %s@%s with git: %s", githubActionRepo, githubActionVersion, message)
	}
	sha, err := parseGithubActionTagResolution(string(output))
	if err != nil {
		return "", fmt.Errorf("could not resolve %s@%s: %w", githubActionRepo, githubActionVersion, err)
	}
	return sha, nil
}

func parseGithubActionTagResolution(output string) (string, error) {
	tagRef := "refs/tags/" + githubActionVersion
	peeledRef := tagRef + "^{}"
	refs := make(map[string]string, 2)
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return "", errors.New("git returned an invalid tag reference")
		}
		ref := fields[1]
		if ref != tagRef && ref != peeledRef {
			continue
		}
		if _, exists := refs[ref]; exists {
			return "", fmt.Errorf("git returned more than one %s reference", ref)
		}
		sha, err := normalizeGithubActionSHA(fields[0])
		if err != nil {
			return "", fmt.Errorf("git returned an invalid commit SHA for %s", ref)
		}
		refs[ref] = sha
	}
	if sha := refs[peeledRef]; sha != "" {
		return sha, nil
	}
	if sha := refs[tagRef]; sha != "" {
		return sha, nil
	}
	return "", fmt.Errorf("no %s tag was found", githubActionVersion)
}

func restoreGithubSetupWorkflow(path string, previous []byte, existed bool) error {
	return restoreGithubSetupFile(path, previous, existed)
}

func restoreGithubSetupFile(path string, previous []byte, existed bool) error {
	if existed {
		return writeGithubSetupFile(path, previous)
	}
	return os.Remove(path)
}

func parseGithubSetupDeployBranches(raw string) (map[string]string, error) {
	branches, err := parseGitHubDeployBranches(raw)
	if err != nil {
		return nil, err
	}
	if err := validateGithubSetupDeployBranches(branches); err != nil {
		return nil, err
	}
	return branches, nil
}

func validateGithubSetupDeployBranches(branches map[string]string) error {
	if len(branches) > 32 {
		return errors.New("at most 32 deploy branch mappings are supported")
	}
	for branch := range branches {
		if !validGithubSetupBranch(branch) {
			return fmt.Errorf("invalid branch %q", branch)
		}
		scope := branches[branch]
		if api.ValidateScope(scope) != nil {
			return fmt.Errorf("invalid deployment scope %q for branch %q", scope, branch)
		}
		if scope != state.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(scope) {
			return fmt.Errorf("scope %q must be default or a valid project environment slug", scope)
		}
	}
	return nil
}

func parseGithubSetupIgnoredPaths(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 64 {
		return nil, errors.New("at most 64 ignored paths are supported")
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		path := strings.TrimSpace(part)
		if path == "" {
			return nil, errors.New("paths must not be empty")
		}
		if len(path) > 255 || strings.IndexFunc(path, func(r rune) bool { return unicode.IsControl(r) }) >= 0 {
			return nil, fmt.Errorf("invalid ignored path %q", path)
		}
		out = append(out, path)
	}
	return out, nil
}

func githubSetupPolicyPatch(preview, noPreview bool, ttl int, rootDir string, ignored []string, previewServicePolicy string) *api.GitHubDeploymentPolicyPatch {
	// The generated push workflow owns production deployments. Keep the App
	// connected for PR previews and repository access, but disable its push
	// deploy path before the workflow is committed.
	trigger := string(state.ProductionTriggerActions)
	patch := &api.GitHubDeploymentPolicyPatch{ProductionTrigger: &trigger}
	if preview || noPreview {
		value := preview
		patch.PreviewEnabled = &value
	}
	if ttl != 0 {
		patch.PreviewTTLHours = &ttl
	}
	if rootDir != "" {
		patch.RootDir = &rootDir
	}
	if ignored != nil {
		patch.IgnoredPaths = &ignored
	}
	if previewServicePolicy == "" {
		previewServicePolicy = githubSetupPreviewServicesDeny
	}
	patch.PreviewServicePolicy = &previewServicePolicy
	return patch
}

func githubSetupCIGate(root, deploy, waitFor string, branches []string) (api.GitHubCIGate, error) {
	workflow, err := resolveGithubSetupCIWorkflow(root, deploy, waitFor, branches)
	if err != nil {
		return api.GitHubCIGate{}, err
	}
	gate := api.GitHubCIGate{Workflow: workflow, DeployWorkflow: filepath.ToSlash(deploy)}
	if !gate.Valid() {
		return api.GitHubCIGate{}, errors.New("CI tracking needs distinct YAML files in .github/workflows")
	}
	return gate, nil
}

func githubSetupWorkflowPath(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("path must not be empty")
	}
	if filepath.IsAbs(raw) {
		return "", errors.New("path must be relative to the repository root")
	}
	clean := filepath.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path must stay inside the repository")
	}
	return clean, nil
}

func githubSetupRepoPath(raw, flagName string) (string, error) {
	if filepath.IsAbs(raw) {
		return "", errors.New("must be relative to the repository root")
	}
	clean := filepath.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s must stay inside the repository", flagName)
	}
	return clean, nil
}

func validGithubSetupRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, part := range parts {
		if strings.IndexFunc(part, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return false
		}
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validGithubSetupBranch(branch string) bool {
	if branch == "" || len(branch) > 255 || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.Contains(branch, "..") {
		return false
	}
	// ContainsAny takes literal characters, not a regular-expression range.
	// Check controls explicitly so hyphenated branches remain valid.
	for _, r := range branch {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return !strings.ContainsAny(branch, "~^:?*[\\")
}

// validGithubSetupWorkflowName accepts a workflow's name: field as the
// generated workflow_run trigger quotes it.
func validGithubSetupWorkflowName(name string) bool {
	if len(name) > 255 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return name != ""
}

func validGithubSetupRollout(rollout string) bool {
	return rollout == githubSetupRolloutStandard || rollout == githubSetupRolloutSafe
}

func validGithubSetupPreviewServicePolicy(policy string) bool {
	return policy == githubSetupPreviewServicesDeny || policy == githubSetupPreviewServicesAllowMarked
}

func validateGithubProductionStaging(path string, branches map[string]string) error {
	if path != "" && len(branches) > 0 {
		return errors.New("verified production staging is available for a workflow that deploys only the production branch")
	}
	return nil
}

// renderGithubSetupWorkflow writes the deploy workflow. With waitFor naming a
// workflow of the repository, a push deploys once that workflow's run for
// the pushed commit succeeds (ADR-20261101160300, amendment 1).
func renderGithubSetupWorkflow(app, repo, branch, rollout string, deployBranches map[string]string, pinnedSHA string, actionVersionComment bool, waitFor string, verification githubSetupPreviewVerification, staging ...string) string {
	if branch == "" {
		branch = "main"
	}
	if rollout == "" {
		rollout = githubSetupRolloutStandard
	}
	actionRef := githubActionDefaultSHA
	if pinnedSHA == "" {
		actionVersionComment = true
	}
	if pinnedSHA != "" {
		actionRef = pinnedSHA
	}
	versionComment := ""
	if actionVersionComment {
		versionComment = " # " + githubActionVersion
	}
	rolloutInput := ""
	if rollout == githubSetupRolloutSafe {
		rolloutInput = "          # Balanced health-gated rollout; available on every plan.\n          rollout: \"safe\"\n"
	}
	branches := githubSetupWorkflowBranches(branch, deployBranches)
	var branchFilters strings.Builder
	var dispatchConditions []string
	for _, deployBranch := range branches {
		branchFilters.WriteString("      - ")
		branchFilters.WriteString(strconv.Quote(deployBranch))
		branchFilters.WriteByte('\n')
		dispatchConditions = append(dispatchConditions, "github.ref == "+githubSetupExpressionString("refs/heads/"+deployBranch))
	}
	actionPath, tagTrigger := githubActionPath, "  push:\n    tags:\n      - \"v*\"\n"
	if len(staging) > 0 && staging[0] != "" {
		actionPath = ".github/actions/stage-production"
		tagTrigger = ""
		rolloutInput = "          verify-path: " + strconv.Quote(staging[0]) + "\n"
	}
	stagedBrowserSpec := ""
	if len(staging) > 1 && staging[1] != "" {
		stagedBrowserSpec = staging[1]
		rolloutInput += "          require-browser-check: " + strconv.Quote(stagedBrowserSpec) + "\n"
	}
	if len(staging) > 2 && staging[2] != "" {
		rolloutInput += "          require-github-check: " + strconv.Quote(staging[2]) + "\n"
	}
	afterVerified := len(staging) > 3 && staging[3] == "true"
	if afterVerified {
		rolloutInput += "          publish-verification-status: \"true\"\n"
	}
	if len(staging) > 4 && staging[4] != "" {
		rolloutInput += "          require-deployment-check: " + strconv.Quote(staging[4]) + "\n"
	}
	triggers := "  push:\n    branches:\n" + branchFilters.String() + strings.TrimPrefix(tagTrigger, "  push:\n")
	jobCondition := "github.event_name != 'workflow_dispatch' || " + strings.Join(dispatchConditions, " || ")
	// A push deploys the pushed commit, the Action's default ref, so the
	// Action skips a superseded run or a rerun of an older commit.
	refExpr, refInput, waitNote, ciEnv := "github.ref", "", "", ""
	ciTriggerCondition := ""
	if waitFor != "" {
		ciEnv = fmt.Sprintf("        env:\n          GREGALE_TRACK_CI_GATE: ${{ github.event_name == 'workflow_run' && github.event.workflow_run.head_branch == %s }}\n", githubSetupExpressionString(branch))
		// A workflow_run event runs on the default branch's latest commit;
		// the commit and branch the CI run tested are in its payload. Only a
		// successful run for a push to this repository deploys, never one
		// for a pull request or a fork.
		triggers = "  workflow_run:\n    workflows:\n      - " + strconv.Quote(waitFor) + "\n    types:\n      - completed\n    branches:\n" +
			branchFilters.String() + tagTrigger
		ciTriggerCondition = "github.event_name == 'workflow_run' && github.event.workflow_run.conclusion == 'success' && github.event.workflow_run.event == 'push' && github.event.workflow_run.head_repository.full_name == github.repository"
		jobCondition = "(" + ciTriggerCondition + ") || github.event_name == 'push' || (github.event_name == 'workflow_dispatch' && (" + strings.Join(dispatchConditions, " || ") + "))"
		refExpr = "(github.event_name == 'workflow_run' && format('refs/heads/{0}', github.event.workflow_run.head_branch) || github.ref)"
		refInput = "          ref: ${{ github.event.workflow_run.head_sha || github.sha }}\n"
		waitNote = "# Branch pushes deploy once the " + strconv.Quote(waitFor) + " workflow succeeds for the pushed commit.\n"
	}
	githubEnvironment := githubSetupBranchEnvironmentExpression(deployBranches, "production", refExpr)
	deploymentEnvironment := githubSetupBranchEnvironmentExpression(deployBranches, "", refExpr)
	deploymentConcurrencyScope := githubSetupBranchEnvironmentExpression(deployBranches, state.DefaultEnvScope, refExpr)
	deploymentConcurrencyGroup := fmt.Sprintf("gregale-${{ github.repository }}-%s-%s", app, deploymentConcurrencyScope)
	workflowConcurrency := fmt.Sprintf("concurrency:\n  group: %s\n  cancel-in-progress: false\n\n", deploymentConcurrencyGroup)
	jobConcurrency, previewJob := "", ""
	if verification.Path != "" {
		triggers += "  pull_request:\n    types: [opened, reopened, synchronize, ready_for_review]\n"
		previewJob = renderGithubSetupPreviewVerification(app, verification)
	}
	hasBrowserJob := verification.BrowserSpec != "" || stagedBrowserSpec != ""
	if hasBrowserJob || afterVerified {
		triggers += "  deployment_status:\n"
	}
	var runNameCases []string
	if ciTriggerCondition != "" {
		runNameCases = append(runNameCases, ciTriggerCondition+fmt.Sprintf(" && github.event.workflow_run.head_branch == %s && format('%s{0}/{1}/{2}/{3}', %s, github.event.workflow_run.id, github.event.workflow_run.run_attempt, github.event.workflow_run.head_sha)",
			githubSetupExpressionString(branch), api.GitHubCIDeployRunNamePrefix, githubSetupExpressionString(app)))
	}
	if verification.RequireEnvironmentBrowser && verification.BrowserSpec != "" {
		runNameCases = append(runNameCases, fmt.Sprintf("github.event_name == 'deployment_status' && github.event.deployment_status.state == 'success' && github.event.deployment.task == 'gregale-deploy' && startsWith(github.event.deployment.environment, 'preview/') && format('%s{0}', github.event.deployment.id)", api.PreviewBrowserRunNamePrefix))
	}
	runName := ""
	if len(runNameCases) != 0 {
		runName = "run-name: \"${{ " + strings.Join(runNameCases, " || ") + " || '' }}\"\n"
	}
	if verification.BrowserSpec != "" {
		previewJob += renderGithubSetupBrowserCheck(app, verification.BrowserSpec, verification.ActionSHA, false, verification.RequireEnvironmentBrowser)
	}
	if stagedBrowserSpec != "" {
		previewJob += renderGithubSetupBrowserCheck(app, stagedBrowserSpec, actionRef, true, false)
	}
	if afterVerified {
		previewJob += renderGithubSetupVerifiedProduction(app)
	}
	if previewJob != "" {
		jobCondition = "(github.event_name != 'pull_request') && (" + jobCondition + ")"
		if hasBrowserJob || afterVerified {
			jobCondition = "(github.event_name != 'deployment_status') && (" + jobCondition + ")"
		}
		workflowConcurrency = ""
		jobConcurrency = fmt.Sprintf("    concurrency:\n      group: %s\n      cancel-in-progress: false\n", deploymentConcurrencyGroup)
	}
	return fmt.Sprintf(`# Gregale deploy · generated by `+"`gregale github setup`"+`
# App: %s · Repo: %s · Production branch: %s
# Action: %s/%s@%s
# PR previews are managed by the connected GitHub integration.
%sname: Gregale deploy
%son:
%s  workflow_dispatch:

%sjobs:
  deploy:
    if: ${{ %s }}
%s    runs-on: ubuntu-22.04
    environment:
      name: %s
    permissions:
      contents: read
      checks: write
      id-token: write
    steps:
      - uses: %s/%s@%s%s
%s        with:
          api-base: %s
          app: %s
          repo: ${{ github.repository }}
%s          environment: %s
          wait: "true"
          wait-timeout: "1200"
%s%s`, app, repo, branch, githubActionRepo, actionPath, actionRef, waitNote, runName, triggers, workflowConcurrency, jobCondition, jobConcurrency, githubEnvironment, githubActionRepo, actionPath, actionRef, versionComment, ciEnv, defaultAPIBase, app, refInput, deploymentEnvironment, rolloutInput, previewJob)
}

func githubSetupWorkflowBranches(productionBranch string, deployBranches map[string]string) []string {
	branches := []string{productionBranch}
	var mapped []string
	for branch := range deployBranches {
		if branch == productionBranch {
			continue
		}
		mapped = append(mapped, branch)
	}
	sort.Strings(mapped)
	return append(branches, mapped...)
}

// githubSetupBranchEnvironmentExpression maps the branch refExpr names to its
// environment, or fallback.
func githubSetupBranchEnvironmentExpression(deployBranches map[string]string, fallback, refExpr string) string {
	branches := make([]string, 0, len(deployBranches))
	for branch, scope := range deployBranches {
		if scope != state.DefaultEnvScope {
			branches = append(branches, branch)
		}
	}
	sort.Strings(branches)
	terms := make([]string, 0, len(branches)+1)
	for _, branch := range branches {
		terms = append(terms, refExpr+" == "+githubSetupExpressionString("refs/heads/"+branch)+" && "+githubSetupExpressionString(deployBranches[branch]))
	}
	terms = append(terms, githubSetupExpressionString(fallback))
	return "${{ " + strings.Join(terms, " || ") + " }}"
}

func githubSetupExpressionString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func readGithubSetupFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func readGithubSetupWorkflow(path string, previewOnly bool) ([]byte, bool, error) {
	data, exists, err := readGithubSetupFile(path)
	if err != nil || !exists {
		return data, exists, err
	}
	if previewOnly != bytes.HasPrefix(data, []byte(githubSetupPreviewWorkflowMarker)) {
		return nil, false, fmt.Errorf("choose a separate --workflow path from %s", path)
	}
	return data, exists, nil
}

func writeGithubSetupWorkflow(path string, data []byte) error {
	return writeGithubSetupFile(path, data)
}

func renderGithubSetupReceipt(receipt githubSetupReceipt, existing []byte, exists bool) int {
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	status := "completed"
	if receipt.DryRun {
		status = "preview"
	}
	_, _ = fmt.Fprintf(osStdout, "GitHub setup %s for %s.\n", status, receipt.App)
	_, _ = fmt.Fprintf(osStdout, "  repository:        %s\n  production_branch: %s\n  rollout:            %s\n  workflow:          %s\n", receipt.Repo, receipt.ProductionBranch, receipt.Rollout, receipt.WorkflowPath)
	if receipt.WaitFor != "" {
		_, _ = fmt.Fprintf(osStdout, "  wait_for:          %s\n", receipt.WaitFor)
	}
	if receipt.BrowserChecks != "" {
		_, _ = fmt.Fprintf(osStdout, "  browser_checks:    %s\n", receipt.BrowserChecks)
	}
	if receipt.Policy != nil && receipt.Policy.PreviewBrowserAdvisory {
		_, _ = fmt.Fprintf(osStdout, "  Commit and push %s with the Playwright spec and lockfile, then run gregale preview get <preview> to check setup progress.\n", receipt.Policy.PreviewBrowserWorkflow)
	}
	if receipt.RequireBrowserCheck != "" {
		_, _ = fmt.Fprintf(osStdout, "  require_browser_check: %s\n", receipt.RequireBrowserCheck)
	}
	if receipt.VerifyProduction != "" {
		_, _ = fmt.Fprintf(osStdout, "  verify_production: %s\n", receipt.VerifyProduction)
	}
	switch {
	case receipt.DryRun && receipt.WorkflowChanged:
		_, _ = fmt.Fprintln(osStdout, "  file:              would be written")
	case receipt.DryRun:
		_, _ = fmt.Fprintln(osStdout, "  file:              already matches")
	case receipt.WorkflowWritten:
		_, _ = fmt.Fprintln(osStdout, "  file:              written")
	case exists:
		_, _ = fmt.Fprintln(osStdout, "  file:              already matches")
	default:
		_, _ = fmt.Fprintln(osStdout, "  file:              unchanged")
	}
	if receipt.ActionUpdatesPath != "" {
		_, _ = fmt.Fprintf(osStdout, "  action_updates:    %s\n", receipt.ActionUpdatesPath)
		switch {
		case receipt.DryRun && receipt.ActionUpdatesChanged:
			_, _ = fmt.Fprintln(osStdout, "  dependabot:        would be updated")
		case receipt.DryRun:
			_, _ = fmt.Fprintln(osStdout, "  dependabot:        already configured")
		case receipt.ActionUpdatesWritten:
			_, _ = fmt.Fprintln(osStdout, "  dependabot:        updated")
		default:
			_, _ = fmt.Fprintln(osStdout, "  dependabot:        already configured")
		}
	}
	if receipt.Binding != nil {
		_, _ = fmt.Fprintf(osStdout, "  binding:           %s\n", receipt.Binding.RepoFullName)
	}
	if receipt.Policy != nil {
		_, _ = fmt.Fprintf(osStdout, "  production_trigger: %s\n", receipt.Policy.ProductionTrigger)
		_, _ = fmt.Fprintf(osStdout, "  previews:          %t (%dh TTL)\n", receipt.Policy.PreviewEnabled, receipt.Policy.PreviewTTLHours)
		_, _ = fmt.Fprintf(osStdout, "  preview_services:  %s\n", receipt.Policy.PreviewServicePolicy)
		if receipt.Policy.PreviewMode != "" {
			_, _ = fmt.Fprintf(osStdout, "  preview_mode:      %s\n", receipt.Policy.PreviewMode)
		}
		if receipt.Policy.PreviewMode == "branch" && receipt.Policy.PreviewEnabled {
			// A branch preview gets production's plain values and the apps'
			// pr-preview values and secrets, never production's secrets
			// (ADR-20261113121342 amendment 2026-12-03b).
			_, _ = fmt.Fprintln(osStdout, "  note:              where environment branches are enabled, each pull request runs as a branch of production with production's plain values; set its secrets with gregale env set --env pr-preview")
		}
		_, _ = fmt.Fprintf(osStdout, "  preview_bots:      %t\n  preview_drafts:    %t\n", receipt.Policy.PreviewBotPRs, receipt.Policy.PreviewDraftPRs)
	}
	if receipt.FirstPreview != nil {
		receipt.FirstPreview.write(receipt)
	}
	switch {
	case receipt.WorkflowWritten && receipt.ActionUpdatesWritten && receipt.FirstPreview == nil:
		_, _ = fmt.Fprintf(osStdout, "  next:              commit and push %s and %s to activate deploys and pin updates\n", receipt.WorkflowPath, receipt.ActionUpdatesPath)
	case receipt.WorkflowWritten && receipt.FirstPreview == nil:
		purpose := "production deploys"
		if receipt.PolicyPatch != nil && receipt.PolicyPatch.ProductionTrigger == nil {
			purpose = "preview checks"
		}
		_, _ = fmt.Fprintf(osStdout, "  next:              commit and push %s to activate %s\n", receipt.WorkflowPath, purpose)
	case receipt.ActionUpdatesWritten:
		_, _ = fmt.Fprintf(osStdout, "  next:              commit and push %s to enable automatic Action updates\n", receipt.ActionUpdatesPath)
	}
	if receipt.DryRun {
		_, _ = fmt.Fprintln(osStdout)
		_, _ = fmt.Fprintln(osStdout, "Generated workflow:")
		_, _ = fmt.Fprintln(osStdout)
		_, _ = fmt.Fprint(osStdout, receipt.WorkflowContent)
		if receipt.ActionUpdatesContent != "" {
			_, _ = fmt.Fprintln(osStdout)
			_, _ = fmt.Fprintf(osStdout, "\nDependabot config %s:\n\n", receipt.ActionUpdatesPath)
			_, _ = fmt.Fprint(osStdout, receipt.ActionUpdatesContent)
		}
	}
	return 0
}
