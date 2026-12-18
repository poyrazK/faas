package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

const getGitHubPushReleaseTool = "gregale_get_github_push_release"
const verifyGitHubPushReleaseTool = "gregale_verify_github_push_release"

type githubPushReleaseArgs struct {
	App              string `json:"app" jsonschema:"GitHub-connected app slug"`
	CommitSHA        string `json:"commit_sha" jsonschema:"Full lowercase SHA"`
	Branch           string `json:"branch,omitempty" jsonschema:"Defaults to the production branch"`
	DeploymentID     string `json:"deployment_id,omitempty" jsonschema:"Reuse the exact ID from the first read"`
	RunID            string `json:"run_id,omitempty" jsonschema:"Upstream CI run ID, pair with run_attempt"`
	RunAttempt       string `json:"run_attempt,omitempty" jsonschema:"Attempt of run_id, reuse both"`
	DeployRunID      string `json:"deploy_run_id,omitempty" jsonschema:"actions_run ID with deploy_run_attempt and CI selectors"`
	DeployRunAttempt string `json:"deploy_run_attempt,omitempty" jsonschema:"Attempt of deploy_run_id, reuse both"`
}

type githubPushReleaseResult struct {
	api.GitHubPushRelease
	RebuildReview        *githubPushRebuildAction `json:"rebuild_review,omitempty"`
	VerifyProductionTool string                   `json:"verify_production_tool,omitempty"`
}

type githubPushRebuildAction struct {
	Arguments  *deploymentrebuild.FailedReleaseReview `json:"arguments"`
	CLICommand string                                 `json:"cli_command"`
	Tool       string                                 `json:"tool,omitempty"`
}

func registerGitHubPushRelease(server *mcp.Server, m *management) {
	register(server, m, getGitHubPushReleaseTool,
		"Find the exact build and production HTTP check for a GitHub push, with failed CI or deploy steps.",
		m.getGitHubPushRelease)
	if m.opts.AllowWrites {
		register(server, m, verifyGitHubPushReleaseTool,
			"With approval to send a GET that may wake the app, verify production for the exact GitHub push and deployment_id.",
			m.verifyGitHubPushRelease)
	}
	register(server, m, getReleaseBuildLogsTool,
		"Read up to 12 untrusted build log lines for an exact production deployment and build.", m.getReleaseBuildLogs)
	if m.toolNames[getGitHubPushReleaseTool] || m.toolNames[verifyGitHubPushReleaseTool] {
		registerGitHubPushWatchResource(server, m.publicAPIBase())
	}
}

func (m *management) getGitHubPushRelease(ctx context.Context, args githubPushReleaseArgs) (any, error) {
	return m.readGitHubPushRelease(ctx, args, false)
}

func (m *management) verifyGitHubPushRelease(ctx context.Context, args githubPushReleaseArgs) (any, error) {
	if args.DeploymentID == "" {
		return nil, invalid("invalid_argument", "select the exact deployment before verifying its production response")
	}
	return m.readGitHubPushRelease(ctx, args, true)
}

func (m *management) readGitHubPushRelease(ctx context.Context, args githubPushReleaseArgs, verify bool) (any, error) {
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
	read := m.client.GetGitHubPushReleaseSelection
	if verify {
		read = m.client.VerifyGitHubPushRelease
	}
	result, err := read(ctx, args.App, args.CommitSHA, args.Branch, args.DeploymentID, selection)
	if err != nil {
		return nil, err
	}
	if result.AppID != app.ID || !result.Matches(args.App, args.CommitSHA, args.Branch, args.DeploymentID) ||
		!selection.Matches(result) || verify && (result.ProductionProof == nil || !result.ProductionProof.MatchesExpectedDeployment(args.DeploymentID) ||
		result.ProductionProof.Status == api.PromotionServingVerified && !result.ProductionResponseVerified()) {
		return nil, invalid("invalid_response", "the response does not match the selected app and push")
	}
	out := githubPushReleaseResult{GitHubPushRelease: result}
	if result.ProductionCheckAvailable && m.toolNames[verifyGitHubPushReleaseTool] &&
		m.toolListedForContext(ctx, verifyGitHubPushReleaseTool) {
		out.VerifyProductionTool = verifyGitHubPushReleaseTool
	}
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
