package mcpmanagement

import (
	"context"

	"github.com/google/uuid"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	planDeploymentCheckRetryTool  = "gregale_plan_deployment_check_retry"
	applyDeploymentCheckRetryTool = "gregale_apply_deployment_check_retry"
	getDeploymentCheckRetryTool   = "gregale_get_deployment_check_retry"
)

type deploymentCheckRetryReviewArgs struct {
	App          string `json:"app" jsonschema:"Production app slug"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact staged deployment ID"`
	Selector     string `json:"selector" jsonschema:"Configured .github/workflows/FILE.yml:JOB selector"`
}

type deploymentCheckRetryReceiptArgs struct {
	App          string `json:"app" jsonschema:"Production app slug"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact staged deployment ID"`
	RetryID      string `json:"retry_id" jsonschema:"Reviewed retry or receipt ID"`
}

func registerDeploymentCheckRetries(s *mcp.Server, m *management) {
	register(s, m, getDeploymentCheckRetryTool, "Resume a deployment check retry by receipt ID and observe the exact GitHub attempt. May read GitHub status.", m.getDeploymentCheckRetry)
	if m.opts.AllowWrites {
		register(s, m, planDeploymentCheckRetryTool, "Review one failed job on the current staged deployment. Returns the deployment, policy revision, job, attempt, and retry ID for consent. GitHub also reruns dependent jobs.", m.planDeploymentCheckRetry)
		registerTool(s, m, applyDeploymentCheckRetryTool, "Apply a reviewed deployment check retry with user consent. Reusing the same receipt observes its status. GitHub may rerun dependent jobs.", false, m.applyDeploymentCheckRetry)
	}
}

func (m *management) planDeploymentCheckRetry(ctx context.Context, args deploymentCheckRetryReviewArgs) (any, error) {
	if _, _, valid := api.ParseGitHubReleaseCheck(args.Selector); !valid {
		return nil, invalid("invalid_argument", "use the configured .github/workflows/FILE.yml:JOB selector")
	}
	if _, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, true); err != nil {
		return nil, err
	}
	return m.client.PlanDeploymentCheckRetry(ctx, args.DeploymentID, args.Selector)
}

func (m *management) getDeploymentCheckRetry(ctx context.Context, args deploymentCheckRetryReceiptArgs) (any, error) {
	if !api.ValidDeploymentResponseCheckID(args.RetryID) {
		return nil, invalid("invalid_argument", "an exact deployment check retry ID is required")
	}
	if _, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, false); err != nil {
		return nil, err
	}
	return m.client.GetDeploymentCheckRetry(ctx, args.DeploymentID, args.RetryID)
}

func (m *management) applyDeploymentCheckRetry(ctx context.Context, args deploymentCheckRetryReceiptArgs) (any, error) {
	if !api.ValidDeploymentResponseCheckID(args.RetryID) {
		return nil, invalid("invalid_argument", "an exact deployment check retry ID is required")
	}
	if _, err := m.authorizeExactDefaultDeployment(ctx, args.App, args.DeploymentID, true); err != nil {
		return nil, err
	}
	return m.client.ApplyDeploymentCheckRetry(ctx, args.DeploymentID, args.RetryID)
}

func (m *management) authorizeExactDefaultDeployment(ctx context.Context, app, deployment string, write bool) (string, error) {
	d, err := m.exactDefaultDeployment(ctx, app, deployment, write)
	return d.AppID, err
}

func (m *management) exactDefaultDeployment(ctx context.Context, app, deployment string, write bool) (api.DeploymentResponse, error) {
	if !api.ValidDeploymentResponseCheckID(deployment) {
		return api.DeploymentResponse{}, invalid("invalid_argument", "an exact production deployment ID is required")
	}
	a, _, err := m.appEnvironment(ctx, app, "", "", write)
	if err != nil {
		return api.DeploymentResponse{}, err
	}
	if len(deployment) == 32 {
		deployment = uuid.MustParse(deployment).String()
	}
	d, err := m.client.GetDeployment(ctx, deployment)
	if err != nil {
		return api.DeploymentResponse{}, err
	}
	if a.ID == "" || a.ID != d.AppID || !promotionServingMatches(d.ID, deployment) || !m.appIDAllowed(d.AppID) || normalizedScope(d.Scope) != api.DefaultEnvScope {
		return api.DeploymentResponse{}, invalid("app_access_denied", "the deployment is outside the selected production app")
	}
	return d, nil
}
