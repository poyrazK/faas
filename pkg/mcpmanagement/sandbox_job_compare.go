package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/sandboxreport"
)

const compareSandboxJobsTool = "gregale_compare_sandbox_jobs"

type compareSandboxJobsArgs struct {
	BeforeJobID string `json:"before_job_id" jsonschema:"Baseline sandbox job ID"`
	AfterJobID  string `json:"after_job_id" jsonschema:"Sandbox job ID to compare against the baseline"`
	Path        string `json:"path,omitempty" jsonschema:"Optional JUnit XML path relative to each saved artifact directory"`
}

func (m *management) compareSandboxJobs(ctx context.Context, args compareSandboxJobsArgs) (any, error) {
	if err := validateSegment(args.BeforeJobID, "before_job_id"); err != nil {
		return nil, err
	}
	if err := validateSegment(args.AfterJobID, "after_job_id"); err != nil {
		return nil, err
	}
	return sandboxreport.CompareJobs(ctx, args.BeforeJobID, args.AfterJobID, args.Path, m.client.GetSandboxJob, m.readVerifiedSandboxArtifact)
}
