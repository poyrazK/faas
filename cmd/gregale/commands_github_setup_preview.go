package main

import (
	"fmt"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewbrowserworkflow"
)

type githubSetupPreviewVerification struct {
	Path                      string
	BrowserSpec               string
	ActionSHA                 string
	RequireEnvironmentBrowser bool
}

func renderGithubSetupPreviewVerification(app string, verification githubSetupPreviewVerification) string {
	return fmt.Sprintf(`
  verify-preview:
    name: Gregale preview verification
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
`, app, githubActionRepo, verification.ActionSHA, defaultAPIBase, app, strconv.Quote(verification.Path))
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
