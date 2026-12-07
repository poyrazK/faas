package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const rerunSandboxJobFromWorkspaceTool = "gregale_rerun_sandbox_job_from_workspace"

type rerunSandboxJobFromWorkspaceArgs struct {
	JobID          string `json:"job_id" jsonschema:"ID of the job whose command, build and report settings to reuse"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"New key for this edited run. Reuse it to retry the same capture and submission"`
	api.SandboxJobWorkspaceRerunRequest
}

func (m *management) rerunSandboxJobFromWorkspace(ctx context.Context, a rerunSandboxJobFromWorkspaceArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	if !api.ValidSandboxJobKey(a.IdempotencyKey) {
		return nil, invalid("invalid_argument", "idempotency_key must contain 1 to 128 printable ASCII characters without spaces")
	}
	if prob := a.SandboxJobWorkspaceRerunRequest.Normalize(); prob != nil {
		return nil, invalid("invalid_argument", prob.Detail)
	}
	job, pending, err := m.client.TryRerunSandboxJobFromWorkspace(ctx, a.JobID, a.IdempotencyKey, a.SandboxJobWorkspaceRerunRequest)
	if pending {
		return map[string]any{"capture_pending": true, "idempotency_key": a.IdempotencyKey}, nil
	}
	return job, err
}
