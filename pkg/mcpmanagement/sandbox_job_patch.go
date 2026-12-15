package mcpmanagement

import "context"

const readSandboxJobPatchTool = "gregale_get_sandbox_job_patch"

func (m *management) readSandboxJobPatch(ctx context.Context, args sandboxJobArgs) (any, error) {
	if err := validateSegment(args.JobID, "job_id"); err != nil {
		return nil, err
	}
	return m.client.GetSandboxJobPatch(ctx, args.JobID, true)
}
