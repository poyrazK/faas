package mcpmanagement

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const openSandboxJobDebugTool = "gregale_open_sandbox_job_debug_session"

type openSandboxJobDebugArgs struct {
	JobID          string `json:"job_id" jsonschema:"ID of the job whose pinned source and template build to use"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"A new key for this debug session that stays stable across retries"`
	WaitSeconds    *int   `json:"wait_seconds,omitempty" jsonschema:"Boot wait from 0 to 45 seconds, default 20. Use the same key to finish preparing a pending workspace"`
}

func (m *management) openSandboxJobDebug(ctx context.Context, a openSandboxJobDebugArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	if !api.ValidSandboxJobKey(a.IdempotencyKey) {
		return nil, invalid("invalid_argument", "idempotency_key must contain 1 to 128 printable ASCII characters without spaces")
	}
	wait := sandboxDefaultWait
	if a.WaitSeconds != nil {
		wait = *a.WaitSeconds
	}
	if wait < 0 || wait > sandboxMaxWait {
		return nil, invalid("invalid_argument", "wait_seconds must be from 0 to 45")
	}
	debug, err := m.client.CreateSandboxJobDebugSession(ctx, a.JobID, a.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	debug, err = m.client.PrepareSandboxJobDebugSession(ctx, debug, time.Duration(wait)*time.Second)
	debug.Problem = api.SandboxDebugPreparationProblem(err)
	return debug, nil
}
