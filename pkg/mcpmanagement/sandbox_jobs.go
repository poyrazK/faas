package mcpmanagement

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type startSandboxJobArgs struct {
	IdempotencyKey string `json:"idempotency_key" jsonschema:"Stable key to reuse when retrying the same submission"`
	api.CreateSandboxJobRequest
	// Override the checkout request's required repository in the tool schema.
	Repository string `json:"repository,omitempty" jsonschema:"Connected GitHub repository as owner/name. Omit when using snapshot_id"`
}

type checkSandboxJobArgs struct {
	api.CreateSandboxJobRequest
	// Keep the repository optional for a workspace snapshot.
	Repository string `json:"repository,omitempty" jsonschema:"Connected GitHub repository as owner/name. Omit when using snapshot_id"`
}

type sandboxJobArgs struct {
	JobID string `json:"job_id" jsonschema:"Sandbox job ID returned when the job started"`
}

type sandboxJobWaitArgs struct {
	sandboxJobArgs
	WaitSeconds int `json:"wait_seconds,omitempty" jsonschema:"Wait up to this many seconds (1 to 45); default 20"`
}

type sandboxJobWaitResult struct {
	api.SandboxJob
	Done bool `json:"done"`
}

type rerunSandboxJobArgs struct {
	JobID          string `json:"job_id" jsonschema:"ID of the job whose original source and template build to reuse"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"A new key for this rerun that stays stable across submission retries"`
}

type sandboxJobLogArgs struct {
	Step         string `json:"step,omitempty" jsonschema:"Optional step name. Offsets are relative to the selected step or attempt."`
	Attempt      *int   `json:"attempt,omitempty" jsonschema:"Optional one-based attempt number within the named step."`
	JobID        string `json:"job_id" jsonschema:"Sandbox job ID"`
	StdoutOffset int64  `json:"stdout_offset,omitempty" jsonschema:"Next stdout byte offset from the prior log page"`
	StderrOffset int64  `json:"stderr_offset,omitempty" jsonschema:"Next stderr byte offset from the prior log page"`
}

func (m *management) startSandboxJob(ctx context.Context, a startSandboxJobArgs) (any, error) {
	if !api.ValidSandboxJobKey(a.IdempotencyKey) {
		return nil, invalid("invalid_argument", "idempotency_key must contain 1 to 128 printable ASCII characters without spaces")
	}
	req := a.CreateSandboxJobRequest
	req.Repository = a.Repository
	if prob := req.Validate(); prob != nil {
		return nil, prob
	}
	return m.client.CreateSandboxJob(ctx, a.IdempotencyKey, req)
}

func (m *management) checkSandboxJob(ctx context.Context, a checkSandboxJobArgs) (any, error) {
	req := api.SandboxJobCheckRequest{CreateSandboxJobRequest: a.CreateSandboxJobRequest}
	req.Repository = a.Repository
	if prob := req.Validate(); prob != nil {
		return nil, prob
	}
	return m.client.CheckSandboxJob(ctx, req)
}

func (m *management) listSandboxJobs(ctx context.Context, p api.SandboxJobListParams) (any, error) {
	if prob := p.Validate(); prob != nil {
		return nil, prob
	}
	return m.client.ListSandboxJobs(ctx, p)
}

func (m *management) rerunSandboxJob(ctx context.Context, a rerunSandboxJobArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	if !api.ValidSandboxJobKey(a.IdempotencyKey) {
		return nil, invalid("invalid_argument", "idempotency_key must contain 1 to 128 printable ASCII characters without spaces")
	}
	return m.client.RerunSandboxJob(ctx, a.JobID, a.IdempotencyKey)
}

func (m *management) sandboxJobInsights(ctx context.Context, a sandboxJobArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	return m.client.GetSandboxJobInsights(ctx, a.JobID)
}

func (m *management) getSandboxJob(ctx context.Context, a sandboxJobArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	return m.client.GetSandboxJob(ctx, a.JobID)
}

func (m *management) waitSandboxJob(ctx context.Context, a sandboxJobWaitArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	seconds := a.WaitSeconds
	if seconds == 0 {
		seconds = sandboxDefaultWait
	}
	if seconds < 1 || seconds > sandboxMaxWait {
		return nil, invalid("invalid_argument", fmt.Sprintf("wait_seconds must be between 1 and %d", sandboxMaxWait))
	}

	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	job, err := m.client.GetSandboxJob(waitCtx, a.JobID)
	if err != nil {
		return nil, err
	}
	job, err = m.client.WaitSandboxJob(waitCtx, job)
	if err != nil && (!errors.Is(err, context.DeadlineExceeded) || waitCtx.Err() != context.DeadlineExceeded || ctx.Err() != nil) {
		return nil, err
	}
	return sandboxJobWaitResult{SandboxJob: job, Done: job.Done()}, nil
}

func (m *management) cancelSandboxJob(ctx context.Context, a sandboxJobArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	return m.client.CancelSandboxJob(ctx, a.JobID)
}

func (m *management) sandboxJobLogs(ctx context.Context, a sandboxJobLogArgs) (any, error) {
	if err := validateSegment(a.JobID, "job_id"); err != nil {
		return nil, err
	}
	if a.StdoutOffset < 0 || a.StderrOffset < 0 {
		return nil, invalid("invalid_argument", "log offsets must be nonnegative byte positions")
	}
	var logs api.SandboxJobLogs
	var err error
	if a.Attempt != nil {
		if !api.ValidSandboxJobFieldName(a.Step) || *a.Attempt < 1 || *a.Attempt > api.SandboxJobStepRetriesMax+1 {
			return nil, invalid("invalid_argument", "provide a step name and valid one-based attempt")
		}
		logs, err = m.client.ReadSandboxJobAttemptLogs(ctx, a.JobID, a.Step, *a.Attempt, a.StdoutOffset, a.StderrOffset)
	} else {
		logs, err = m.client.ReadSandboxJobStepLogs(ctx, a.JobID, a.Step, a.StdoutOffset, a.StderrOffset)
	}
	if err != nil {
		return nil, err
	}
	return struct {
		Stdout       string `json:"stdout"`
		Stderr       string `json:"stderr"`
		StdoutOffset int64  `json:"stdout_offset"`
		StderrOffset int64  `json:"stderr_offset"`
		Truncated    bool   `json:"truncated,omitempty"`
		Done         bool   `json:"done"`
	}{
		strings.ToValidUTF8(string(logs.Stdout), "\ufffd"), strings.ToValidUTF8(string(logs.Stderr), "\ufffd"),
		logs.StdoutOffset, logs.StderrOffset, logs.Truncated, logs.Done,
	}, nil
}

type sandboxJobArtifactArgs struct {
	JobID    string `json:"job_id" jsonschema:"Sandbox job ID"`
	Artifact string `json:"artifact,omitempty" jsonschema:"Saved directory from artifacts[].path. Defaults to the first archive."`
}

func (m *management) sandboxJobArtifact(ctx context.Context, a sandboxJobArtifactArgs) (any, error) {
	receipt, err := m.sandboxJobArchiveReceipt(ctx, a.JobID, a.Artifact)
	if err != nil {
		return nil, err
	}
	return m.sandboxArchiveDownloadURL(ctx, receipt)
}

func (m *management) sandboxJobArchiveReceipt(ctx context.Context, jobID, artifact string) (api.PersistSandboxWorkspaceResponse, error) {
	var empty api.PersistSandboxWorkspaceResponse
	if err := validateSegment(jobID, "job_id"); err != nil {
		return empty, err
	}
	job, err := m.client.GetSandboxJob(ctx, jobID)
	if err != nil {
		return empty, err
	}
	if artifact != "" {
		for _, result := range job.Artifacts {
			if result.Path == artifact {
				return result.Archive, nil
			}
		}
		return empty, invalid("sandbox_job_archive_unavailable", "the job has no saved artifact at this path")
	}
	if job.Archive == nil {
		return empty, invalid("sandbox_job_archive_unavailable", "the job has no saved result directory yet")
	}
	return *job.Archive, nil
}
