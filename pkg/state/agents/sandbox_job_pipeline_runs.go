package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxJobPullRequestStagesSkipped is the reason of a successful pipeline
// whose change filters left nothing to run.
const SandboxJobPullRequestStagesSkipped = "stages_skipped"

// SandboxPipelineSource is the commit a pipeline tests when GitHub or a
// schedule started it. Stages of its repository use HeadSHA and not the branch
// their definitions name.
type SandboxPipelineSource struct {
	SandboxJobPullRequestLink
	Event          string `json:"event"`
	Repository     string `json:"repository"`
	InstallationID int64  `json:"installation_id"`
	HeadSHA        string `json:"head_sha"`
	// Definition and RepositoryID find the trigger. A locked plan leaves them out,
	// because the trigger may change while the pipeline runs.
	Definition   string `json:"-"`
	RepositoryID int64  `json:"-"`
}

// PullRequestRun returns the parts of the source that scope a concurrency
// group.
func (p SandboxPipelineSource) PullRequestRun() SandboxJobPullRequestRun {
	return SandboxJobPullRequestRun{SandboxJobPullRequestLink: p.SandboxJobPullRequestLink, Event: p.Event}
}

// ErrSandboxPipelineSourceGone means a pipeline was started for a commit whose
// run ended or started over. It must not test a branch instead.
var ErrSandboxPipelineSourceGone = errors.New("sandbox pipeline's GitHub run is gone")

// SandboxPipelineSource returns nil for a run that GitHub did not start.
func (s *Store) SandboxPipelineSource(ctx context.Context, account, runID string) (*SandboxPipelineSource, error) {
	row, err := s.q.SandboxPipelineSource(ctx, s.pool, sqlc.SandboxPipelineSourceParams{AccountID: account, RunID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrWorkflowStageInactive
	}
	if err != nil || !row.Linked {
		return nil, err
	}
	if row.ID == "" {
		return nil, ErrSandboxPipelineSourceGone
	}
	return &SandboxPipelineSource{
		SandboxJobPullRequestLink: SandboxJobPullRequestLink{RunID: row.ID, Number: row.PullNumber, Branch: row.Branch, Generation: int(row.Generation)},
		Event:                     row.Event, Repository: row.Repository, InstallationID: row.InstallationID, HeadSHA: row.HeadSha,
		Definition: row.Definition, RepositoryID: row.RepositoryID,
	}, nil
}

// StartSandboxJobPullRequestWorkflow records the run's started workflow run.
func (s *Store) StartSandboxJobPullRequestWorkflow(ctx context.Context, run SandboxJobPullRequestRun, workflowRunID string) error {
	return pullRequestRunWrite(s.q.StartSandboxJobPullRequestWorkflow(ctx, s.pool, sqlc.StartSandboxJobPullRequestWorkflowParams{
		ID: run.RunID, Claim: run.claim, WorkflowRunID: workflowRunID,
	}))
}

// FindSandboxJobPullRequestWorkflow returns a workflow run that was started and
// not recorded, or ErrNotFound.
func (s *Store) FindSandboxJobPullRequestWorkflow(ctx context.Context, run SandboxJobPullRequestRun) (string, error) {
	id, err := s.q.FindSandboxJobPullRequestWorkflow(ctx, s.pool, sqlc.FindSandboxJobPullRequestWorkflowParams{
		AccountID: run.AccountID, Workflow: run.Workflow, Key: run.Key(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// SandboxPipelineProgress is a pipeline's state and its stages in order.
type SandboxPipelineProgress struct {
	Status    string
	Cancelled bool
	// Open means a stage's sandbox may not be gone yet.
	Open   bool
	Stages []SandboxPipelineProgressStage
}

type SandboxPipelineProgressStage struct {
	Name, Status string
	// Result is nil until the stage has a recorded one.
	Result   *api.WorkflowSandboxResult
	Duration time.Duration
}

func (p SandboxPipelineProgress) Done() bool {
	return p.Status == "succeeded" || p.Status == "failed" || p.Status == "dead"
}

// Failed returns the first stage that did not succeed, or nil.
func (p SandboxPipelineProgress) Failed() *SandboxPipelineProgressStage {
	for i, stage := range p.Stages {
		if stage.Status == "failed" || stage.Status == "dead" {
			return &p.Stages[i]
		}
	}
	return nil
}

// Tested reports whether any stage ran.
func (p SandboxPipelineProgress) Tested() bool {
	for _, stage := range p.Stages {
		if stage.Result != nil && stage.Result.JobID != "" {
			return true
		}
	}
	return false
}

func (s *Store) SandboxPipelineProgress(ctx context.Context, account, runID string) (SandboxPipelineProgress, error) {
	var out SandboxPipelineProgress
	row, err := s.q.SandboxPipelineStages(ctx, s.pool, sqlc.SandboxPipelineStagesParams{AccountID: account, RunID: runID})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	var spec api.WorkflowSpec
	if err := json.Unmarshal(row.DefinitionSnapshot, &spec); err != nil {
		return out, fmt.Errorf("decode sandbox pipeline definition: %w", err)
	}
	var steps map[string]struct {
		Status  string          `json:"status"`
		Result  json.RawMessage `json:"result"`
		Seconds float64         `json:"seconds"`
	}
	if err := json.Unmarshal(row.Steps, &steps); err != nil {
		return out, fmt.Errorf("decode sandbox pipeline steps: %w", err)
	}
	out.Status, out.Cancelled, out.Open = row.Status, row.Cancelled, row.Open
	for _, step := range spec.Steps {
		got := steps[step.Name]
		stage := SandboxPipelineProgressStage{Name: step.Name, Status: got.Status, Duration: time.Duration(got.Seconds * float64(time.Second))}
		if stage.Status == "" {
			stage.Status = "pending"
		}
		// A step that failed outside a stage has no result of this shape.
		var result api.WorkflowSandboxResult
		if len(got.Result) > 0 && json.Unmarshal(got.Result, &result) == nil && result.State != "" {
			stage.Result = &result
		}
		out.Stages = append(out.Stages, stage)
	}
	return out, nil
}
