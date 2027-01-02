package mcpmanagement

// openWorldTools names the tools that reach outside the account's bounded
// Gregale workspace: public DNS and TLS for any domain, delivery to an
// external notification destination, or customer tools and jobs that may
// have external side effects. OpenAI's plugin review requires an explicit
// openWorldHint on every tool; everything else works inside the account.
var openWorldTools = map[string]bool{
	applyPreviewBrowserRetryTool:        true,
	applyDeploymentCheckRetryTool:       true,
	getDeploymentCheckRetryTool:         true,
	planDeploymentRebuildTool:           true,
	applyDeploymentRebuildTool:          true,
	planDeploymentCheckRetryTool:        true,
	startPreviewTestTool:                true,
	updatePreviewCommentsTool:           true,
	previewInspectionTool:               true,
	verifyGitHubPushReleaseTool:         true,
	checkStagedPreviewRouteTool:         true,
	verifyPreviewRouteTool:              true,
	"gregale_check_domain":              true,
	"gregale_diagnose_domain":           true,
	"gregale_invoke_tool":               true,
	"gregale_start_job":                 true,
	"gregale_test_notification_channel": true,
	"gregale_test_tool":                 true,
	// Sandbox commands and code can reach the web (network web), and a
	// port serves the session to anyone it is shared with.
	"gregale_rerun_sandbox_job":          true,
	"gregale_start_sandbox_job":          true,
	"gregale_run_sandbox_job_definition": true,
	"gregale_run_sandbox_command":        true,
	compareSandboxForksTool:              true,
	sandboxSyncTool:                      true,
	startSandboxServiceTool:              true,
	restartSandboxServiceTool:            true,
	"gregale_probe_sandbox_provider":     true,
	"gregale_run_sandbox_code":           true,
	"gregale_expose_sandbox_port":        true,
	// A desktop opens URLs and runs browsers on the web.
	"gregale_act_sandbox_desktop": true,
	// A run calls models and its agent's tools, and delivers its result.
	startAgentRunTool:        true,
	chooseAgentRunWinnerTool: true,
}

// toolOpenWorld is the explicit openWorldHint for a tool.
func toolOpenWorld(name string) *bool {
	open := openWorldTools[name]
	return &open
}
