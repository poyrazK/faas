package mcpmanagement

import (
	"context"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const getReleaseBuildLogsTool = "gregale_get_release_build_logs"

type releaseBuildLogsArgs struct {
	App          string `json:"app" jsonschema:"Production app slug"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact production deployment ID from the release snapshot"`
	BuildID      string `json:"build_id" jsonschema:"Exact build ID from the same release snapshot"`
}

type releaseBuildLogs struct {
	releaseBuildLogsArgs
	AppID     string     `json:"app_id"`
	CommitSHA string     `json:"commit_sha,omitempty"`
	Source    string     `json:"source"`
	Items     []logEntry `json:"items"`
	Truncated bool       `json:"truncated"`
}

func (m *management) getReleaseBuildLogs(ctx context.Context, args releaseBuildLogsArgs) (any, error) {
	if !api.ValidDeploymentResponseCheckID(args.DeploymentID) || !api.ValidDeploymentResponseCheckID(args.BuildID) {
		return nil, invalid("invalid_argument", "exact deployment and build IDs are required")
	}
	args.DeploymentID = uuid.MustParse(args.DeploymentID).String()
	args.BuildID = uuid.MustParse(args.BuildID).String()
	deployment, err := m.exactDefaultDeployment(ctx, args.App, args.DeploymentID, false)
	if err != nil {
		return nil, err
	}
	if deployment.BuildID != args.BuildID {
		return nil, invalid("invalid_target", "the build does not match the selected deployment")
	}
	stream, err := m.client.StreamDeploymentBuildLogs(ctx, args.DeploymentID, args.BuildID, buildExcerptLines+1)
	if err != nil {
		return nil, err
	}
	items, truncated, err := m.readBuildExcerpt(ctx, stream)
	if err != nil {
		return nil, err
	}
	out := releaseBuildLogs{releaseBuildLogsArgs: args, AppID: deployment.AppID, CommitSHA: deployment.CommitSHA,
		Source: "build", Items: items, Truncated: truncated}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		current, err := m.exactDefaultDeployment(ctx, args.App, args.DeploymentID, false)
		if err == nil && (current.AppID != out.AppID || current.BuildID != args.BuildID || current.CommitSHA != out.CommitSHA) {
			return invalid("invalid_target", "the deployment or build changed during the log read")
		}
		return err
	}}, nil
}
