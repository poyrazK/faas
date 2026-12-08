package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/sandboxreport"
)

const summarizeSandboxJobReportTool = "gregale_summarize_sandbox_job_report"

type summarizeSandboxJobReportArgs struct {
	JobID string `json:"job_id" jsonschema:"Sandbox job ID"`
	Path  string `json:"path" jsonschema:"JUnit XML file path relative to the saved artifact directory, such as junit.xml"`
}

func (m *management) summarizeSandboxJobReport(ctx context.Context, args summarizeSandboxJobReportArgs) (any, error) {
	if err := validateSegment(args.JobID, "job_id"); err != nil {
		return nil, err
	}
	if err := sandboxreport.ValidatePath(args.Path); err != nil {
		return nil, err
	}
	job, err := m.client.GetSandboxJob(ctx, args.JobID)
	if err != nil {
		return nil, err
	}
	return sandboxreport.SummarizeJUnit(ctx, job, args.Path, m.readVerifiedSandboxArtifact)
}
