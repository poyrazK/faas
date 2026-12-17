package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

const getGitHubPushReleaseTool = "gregale_get_github_push_release"

type githubPushReleaseArgs struct {
	App              string `json:"app" jsonschema:"Connected app slug"`
	CommitSHA        string `json:"commit_sha" jsonschema:"Full lowercase SHA"`
	Branch           string `json:"branch,omitempty" jsonschema:"Defaults to production branch"`
	DeploymentID     string `json:"deployment_id,omitempty" jsonschema:"Reuse first result's ID"`
	RunID            string `json:"run_id,omitempty" jsonschema:"Upstream CI, needs run_attempt"`
	RunAttempt       string `json:"run_attempt,omitempty"`
	DeployRunID      string `json:"deploy_run_id,omitempty" jsonschema:"actions_run needs deploy_run_attempt and both CI fields"`
	DeployRunAttempt string `json:"deploy_run_attempt,omitempty"`
}

type githubPushReleaseResult struct {
	api.GitHubPushRelease
	RebuildReview *githubPushRebuildAction `json:"rebuild_review,omitempty"`
}

type githubPushRebuildAction struct {
	Arguments  *deploymentrebuild.FailedReleaseReview `json:"arguments"`
	CLICommand string                                 `json:"cli_command"`
	Tool       string                                 `json:"tool,omitempty"`
}

func registerGitHubPushRelease(server *mcp.Server, m *management) {
	register(server, m, getGitHubPushReleaseTool,
		"Find a GitHub push's build, production HTTP check and failed CI or deploy steps. Reuse each run ID with its attempt.",
		m.getGitHubPushRelease)
	register(server, m, getReleaseBuildLogsTool,
		"Read up to 12 untrusted build log lines. Use the production app slug and both IDs from one release snapshot.", m.getReleaseBuildLogs)
	if m.toolListed(getGitHubPushReleaseTool) {
		registerGitHubPushWatchResource(server, m.publicAPIBase())
	}
}

func (m *management) getGitHubPushRelease(ctx context.Context, args githubPushReleaseArgs) (any, error) {
	selection := api.GitHubPushRunSelection{RunID: args.RunID, RunAttempt: args.RunAttempt, DeployRunID: args.DeployRunID, DeployRunAttempt: args.DeployRunAttempt}
	if !api.ValidSourceConfigurationCommit(args.CommitSHA) || args.Branch != "" && !api.ValidGitHubPushBranch(args.Branch) ||
		args.DeploymentID != "" && !api.ValidDeploymentResponseCheckID(args.DeploymentID) ||
		!selection.Valid() {
		return nil, invalid("invalid_argument", "supply a full commit SHA and optional branch, deployment ID, or GitHub run ID and attempt")
	}
	app, _, err := m.appEnvironment(ctx, args.App, "", "", false)
	if err != nil {
		return nil, err
	}
	if app.ID == "" || app.Slug != args.App || !m.appIDAllowed(app.ID) {
		return nil, invalid("app_access_denied", "app identity is outside consent")
	}
	result, err := m.client.GetGitHubPushReleaseSelection(ctx, args.App, args.CommitSHA, args.Branch, args.DeploymentID, selection)
	if err != nil {
		return nil, err
	}
	if result.AppID != app.ID || !result.Matches(args.App, args.CommitSHA, args.Branch, args.DeploymentID) ||
		!selection.Matches(result) {
		return nil, invalid("invalid_response", "the response does not match the selected app and push")
	}
	out := githubPushReleaseResult{GitHubPushRelease: result}
	if review := deploymentrebuild.ReviewFailedRelease(result); review != nil {
		out.RebuildReview = &githubPushRebuildAction{Arguments: review, CLICommand: review.Command()}
		if m.opts.AllowWrites && m.defaultAccess(true) == nil && m.toolListedForContext(ctx, planDeploymentRebuildTool) &&
			m.toolListedForContext(ctx, applyDeploymentRebuildTool) && m.toolListedForContext(ctx, getDeploymentRebuildTool) {
			out.RebuildReview.Tool = planDeploymentRebuildTool
		}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, _, err := m.appEnvironment(ctx, args.App, "", "", false)
		if err == nil && (current.ID != app.ID || current.Slug != args.App || !m.appIDAllowed(current.ID)) {
			return invalid("app_access_denied", "the app changed during the GitHub push read")
		}
		return err
	}}, nil
}
