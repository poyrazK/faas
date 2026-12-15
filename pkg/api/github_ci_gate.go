package api

// GitHubCIGate names the GitHub workflow files in an app's CI-gated deployment.
type GitHubCIGate struct {
	Workflow       string `json:"workflow"`
	DeployWorkflow string `json:"deploy_workflow"`
}

func (g GitHubCIGate) Valid() bool {
	return ValidPreviewBrowserWorkflow(g.Workflow) && ValidPreviewBrowserWorkflow(g.DeployWorkflow) && g.Workflow != g.DeployWorkflow
}

// GitHubCIRunInput is a selector from a GitHub workflow_run event. The
// server independently checks the selected run attempt before using it.
type GitHubCIRunInput struct {
	RunID     string `json:"run_id"`
	Attempt   string `json:"attempt"`
	CommitSHA string `json:"commit_sha"`
}
