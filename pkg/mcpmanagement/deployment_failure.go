package mcpmanagement

import (
	"context"
	"io"

	"github.com/onebox-faas/faas/pkg/api"
)

// DeploymentBuildLogsRecovery is the bounded read available in the core toolset.
func DeploymentBuildLogsRecovery(id string) Recovery {
	return Recovery{Action: "inspect", Tool: "gregale_get_deployment", Arguments: map[string]any{
		"deployment_id": id, "include_build_logs": true,
	}}
}

func (m *management) deploymentDiagnosis(ctx context.Context, d api.DeploymentResponse, includeBuildLogs bool) deploymentView {
	out := projectDeployment(d)
	out.FailureEvidence = d.FailureEvidence
	if d.Status == "failed" && out.FailureEvidence == nil {
		if stage := api.FailedDeploymentStage(d); stage != "" {
			out.FailureEvidence = &api.DeploymentFailureEvidence{Stage: stage}
		}
	}
	if includeBuildLogs {
		out.BuildLogs, out.BuildLogsStatus = m.deploymentBuildLogs(ctx, d.ID)
	} else if d.Status == "failed" {
		next := DeploymentBuildLogsRecovery(d.ID)
		out.Next = &next
	}
	return out
}

func (m *management) deploymentBuildLogs(ctx context.Context, id string) (*logSnapshot, string) {
	const entries, maxBytes = 20, 256 << 10
	body, err := m.client.StreamDeploymentLogs(ctx, id, nil, entries, false)
	if err != nil {
		return nil, "unavailable"
	}
	defer func() { _ = body.Close() }()
	source := &countingReader{r: io.LimitReader(body, maxBytes)}
	result, err := decodeLogStream(ctx, source, entries, m.clean, nil)
	if err != nil {
		return nil, "unavailable"
	}
	result.Source = "build"
	result.Truncated = result.Truncated || source.n >= maxBytes || !result.ended
	if len(result.Items) == 0 && !result.ended {
		return nil, "unavailable"
	}
	if len(result.Items) == 0 {
		return &result, "empty"
	}
	return &result, "available"
}
