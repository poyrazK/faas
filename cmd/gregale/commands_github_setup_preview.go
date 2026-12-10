package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewbrowserworkflow"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

const githubSetupPreviewCheckName = "Gregale preview verification"

type githubSetupFirstPreview struct {
	SourceRoot         string `json:"source_root,omitempty"`
	WorkloadSelection  string `json:"workload_selection,omitempty"`
	Protection         string `json:"protection"`
	ConfigurationScope string `json:"configuration_scope"`
	ConfigurationCheck string `json:"configuration_check"`
	CheckName          string `json:"check_name,omitempty"`
	CheckNamePrefix    string `json:"check_name_prefix,omitempty"`
	ContractPath       string `json:"contract_path,omitempty"`
	PullRequestsURL    string `json:"pull_requests_url"`
	InspectCommand     string `json:"inspect_command"`
}

func githubSetupPreviewHandoff(receipt githubSetupReceipt, nativeContractPath string) *githubSetupFirstPreview {
	if receipt.VerifyPreview == "" {
		return nil
	}
	next := &githubSetupFirstPreview{
		Protection:         "inherit_app_access",
		ConfigurationScope: api.PreviewEnvScope,
		ConfigurationCheck: configuredPreviewRepairCommand(fmt.Sprintf("gregale env check --app %s --scope %s", receipt.App, api.PreviewEnvScope)),
		CheckName:          githubSetupPreviewCheckName,
		PullRequestsURL:    "https://github.com/" + receipt.Repo + "/pulls",
		InspectCommand:     configuredPreviewRepairCommand(fmt.Sprintf(`gregale preview get "$PR_URL" --app %s`, receipt.App)),
	}
	if receipt.Policy != nil {
		next.SourceRoot = receipt.Policy.WorkloadRootDir
		if next.SourceRoot == "" {
			next.SourceRoot = receipt.Policy.RootDir
		}
		next.WorkloadSelection = "repository_preview_set"
		if receipt.Policy.ProjectID != "" {
			next.WorkloadSelection = "project_preview_set"
		}
	} else if receipt.PolicyPatch != nil && receipt.PolicyPatch.RootDir != nil {
		next.SourceRoot = *receipt.PolicyPatch.RootDir
	}
	if nativeContractPath != "" {
		next.CheckName = ""
		next.CheckNamePrefix = "gregale-preview"
		next.ContractPath = nativeContractPath
		next.SourceRoot = filepath.ToSlash(filepath.Dir(nativeContractPath))
	}
	if next.SourceRoot == "" && receipt.Policy != nil {
		next.SourceRoot = "."
	}
	return next
}

func (next githubSetupFirstPreview) write(receipt githubSetupReceipt) {
	_, _ = fmt.Fprintln(osStdout, "\nFirst verified pull request preview")
	if next.SourceRoot != "" {
		_, _ = fmt.Fprintf(osStdout, "  Source root: %s\n", next.SourceRoot)
	}
	switch next.WorkloadSelection {
	case "repository_preview_set":
		_, _ = fmt.Fprintf(osStdout, "  Root workload: %s. Other apps bound to this repository and branch can share the preview.\n", receipt.App)
	case "project_preview_set":
		_, _ = fmt.Fprintf(osStdout, "  Root workload: %s. The preview check lists the selected project workloads.\n", receipt.App)
	}
	_, _ = fmt.Fprintf(osStdout, "  The preview inherits app access controls and uses %s configuration.\n", next.ConfigurationScope)
	_, _ = fmt.Fprintf(osStdout, "  From the source root, check declared preview keys with %s\n", next.ConfigurationCheck)
	if receipt.DryRun {
		_, _ = fmt.Fprintln(osStdout, "  Apply setup first.")
	}
	if next.ContractPath != "" {
		files := next.ContractPath
		if receipt.WorkflowPath != "" {
			files += " and any changes to " + receipt.WorkflowPath
		}
		_, _ = fmt.Fprintf(osStdout, "  Commit and push %s, then open a ready-for-review PR.\n", files)
		_, _ = fmt.Fprintf(osStdout, "  The GitHub App check starting with %q runs GET %s on the current head and links to the exact review or logs.\n", next.CheckNamePrefix, receipt.VerifyPreview)
		_, _ = fmt.Fprintln(osStdout, "  This GET also gates deployments that use the same contract.")
		_, _ = fmt.Fprintln(osStdout, "  Confirm the required native check on a test PR before changing branch protection.")
	} else {
		_, _ = fmt.Fprintf(osStdout, "  Commit and push %s if needed, then open a ready-for-review PR.\n", receipt.WorkflowPath)
		_, _ = fmt.Fprintf(osStdout, "  Wait for %q to pass GET %s on the current head. Its summary links to the exact review or logs.\n", next.CheckName, receipt.VerifyPreview)
	}
	_, _ = fmt.Fprintf(osStdout, "  Pull requests: %s\n", next.PullRequestsURL)
	_, _ = fmt.Fprintf(osStdout, "  Set PR_URL to the pull request URL, then run %s\n", next.InspectCommand)
}

// Read the existing contract. Creating or changing one here could also change
// the checks that gate production, so setup only validates the selected GET.
func githubSetupReadNativePreviewContract(repoRoot, sourceRoot string) (path, contractPath string, err error) {
	relative := filepath.Join(sourceRoot, verifycontract.FileName)
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = root.Close() }()

	info, err := root.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("add %s with a required GET selected by preview_response_check; see the Verification contracts docs", relative)
	}
	if err != nil {
		return "", "", err
	}
	if !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("%s must be a regular file", relative)
	}
	file, err := root.Open(relative)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = file.Close() }()

	raw, err := io.ReadAll(io.LimitReader(file, verifycontract.MaxContractBytes+1))
	if err != nil {
		return "", "", err
	}
	contract, err := verifycontract.ParseYAML(raw)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", relative, err)
	}
	for _, check := range contract.Checks {
		if check.Name == contract.PreviewResponseCheck {
			// ParseYAML has checked that the selected check is a required GET.
			return check.HTTP.Path, filepath.ToSlash(relative), nil
		}
	}
	return "", "", fmt.Errorf("set preview_response_check in %s to select a required GET", relative)
}

func githubSetupRequireNativePreviewCapability(ctx context.Context, client *Client) error {
	capabilities, err := client.GetCapabilities(ctx)
	if err != nil {
		return fmt.Errorf("read account capabilities: %w", err)
	}
	for _, capability := range capabilities.Capabilities {
		if capability.Key == "verification-contracts" && capability.Enabled {
			return nil
		}
	}
	return errors.New("verification contracts are unavailable for this account; use --verify-preview with an app-relative GET path")
}

type githubSetupPreviewVerification struct {
	Path                      string
	BrowserSpec               string
	ActionSHA                 string
	RequireEnvironmentBrowser bool
}

func renderGithubSetupPreviewVerification(app string, verification githubSetupPreviewVerification) string {
	return fmt.Sprintf(`
  verify-preview:
    name: %s
    if: ${{ github.event_name == 'pull_request' && github.event.pull_request.head.repo.full_name == github.repository && !github.event.pull_request.draft && github.event.pull_request.user.login != 'dependabot[bot]' }}
    runs-on: ubuntu-22.04
    timeout-minutes: 20
    permissions:
      id-token: write
    concurrency:
      group: gregale-preview-${{ github.repository }}-%s-${{ github.event.pull_request.number }}
      cancel-in-progress: true
    steps:
      - uses: %s/.github/actions/preview-verify@%s
        with:
          api-base: %s
          app: %s
          path: %s
`, githubSetupPreviewCheckName, app, githubActionRepo, verification.ActionSHA, defaultAPIBase, app, strconv.Quote(verification.Path))
}

const githubSetupPreviewWorkflowMarker = "# Gregale preview checks generated by gregale github setup\n"

func renderGithubSetupPreviewOnlyWorkflow(app string, verification githubSetupPreviewVerification) string {
	triggers, jobs, runName := "", "", ""
	if verification.Path != "" {
		triggers += "  pull_request:\n    types: [opened, reopened, synchronize, ready_for_review]\n"
		jobs += renderGithubSetupPreviewVerification(app, verification)
	}
	if verification.BrowserSpec != "" {
		triggers += "  deployment_status:\n"
		jobs += renderGithubSetupBrowserCheck(app, verification.BrowserSpec, verification.ActionSHA, false, verification.RequireEnvironmentBrowser)
		if verification.RequireEnvironmentBrowser {
			runName = fmt.Sprintf("run-name: \"${{ format('%s{0}', github.event.deployment.id) }}\"\n", api.PreviewBrowserRunNamePrefix)
		}
	}
	return githubSetupPreviewWorkflowMarker + "name: Gregale preview checks\n" + runName + "on:\n" + triggers + "\njobs:" + jobs
}

func renderGithubSetupBrowserCheck(app, spec, actionSHA string, production, wholePreview bool) string {
	if wholePreview && !production {
		return previewbrowserworkflow.Job(app, spec, actionSHA)
	}
	job, environment, task, name := "browser-check", "preview", "gregale-deploy", api.PreviewBrowserJobName
	if production {
		job, environment, task, name = "production-browser-check", "production", "gregale-stage-browser", "Gregale production browser check"
	}
	scope := fmt.Sprintf("github.event.deployment.environment == '%s/%s'", environment, app)
	return fmt.Sprintf(`
  %s:
    name: %s
    if: ${{ github.event_name == 'deployment_status' && github.event.deployment_status.state == 'success' && github.event.deployment.task == '%s' && %s }}
    runs-on: ubuntu-22.04
    timeout-minutes: 20
    permissions:
      contents: read
      id-token: write
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        with:
          ref: ${{ github.event.deployment.sha }}
          persist-credentials: false
      - uses: actions/setup-node@949feb2413d6458794dcd2491c4babbbce0c15c1 # v7
        with:
          node-version: '24'
          package-manager-cache: false
      - uses: %s/.github/actions/preview-browser-check@%s
        with:
          api-base: %s
          app: %s
          spec: %s
`, job, name, task, scope, githubActionRepo, actionSHA, defaultAPIBase, app, strconv.Quote(spec))
}
