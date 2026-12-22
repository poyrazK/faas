package agents

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrWorkflowStageInactive = errors.New("sandbox workflow stage is no longer active")

// A resume generation is part of both keys. The space in Key reserves it
// outside the public sandbox idempotency-key grammar.
type SandboxJobStageLink struct {
	RunID               string `json:"run_id"`
	StepName            string `json:"step_name"`
	Generation          int    `json:"generation"`
	InfrastructureRetry int    `json:"infrastructure_retry,omitempty"`
}

func (l SandboxJobStageLink) EventName() string {
	return api.WorkflowSandboxEventName(l.RunID, l.StepName, l.Generation)
}
func (l SandboxJobStageLink) Key() string {
	key := "workflow sandbox " + l.EventName()
	if l.InfrastructureRetry > 0 {
		key += " retry " + strconv.Itoa(l.InfrastructureRetry)
	}
	return key
}

type SandboxWorkflowStage struct {
	SandboxJobStageLink
	EvaluateGate     bool
	AppID, AccountID string
	Target           api.WorkflowSandboxStep
	PreviousJobID    string
	JobID            string
	Stopped          bool
	Receipt          *api.SandboxPipelineReceipt
	Decision         *api.SandboxPipelineDecision
}

func (s *Store) EnqueueSandboxWorkflowStage(ctx context.Context, stage SandboxWorkflowStage) error {
	_, err := s.q.EnqueueSandboxWorkflowStage(ctx, s.pool, sqlc.EnqueueSandboxWorkflowStageParams{
		EventName: stage.EventName(), RunID: stage.RunID, AppID: stage.AppID, StepName: stage.StepName, Generation: int32(stage.Generation),
		Definition: stage.Target.Definition, Revision: int32(stage.Target.Revision), PreviousJobID: stage.PreviousJobID,
	})
	return err
}

func (s *Store) ClaimSandboxWorkflowStage(ctx context.Context) (SandboxWorkflowStage, error) {
	row, err := s.q.ClaimSandboxWorkflowStage(ctx, s.pool, api.SandboxJobPipelineClaimSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxWorkflowStage{}, ErrNotFound
	}
	if err != nil {
		return SandboxWorkflowStage{}, err
	}
	out := SandboxWorkflowStage{
		SandboxJobStageLink: SandboxJobStageLink{RunID: row.RunID.String(), StepName: row.StepName, Generation: int(row.Generation)},
		AppID:               row.AppID.String(), AccountID: row.AccountID.String(), JobID: row.JobID, Stopped: row.Stopped,
		Target: api.WorkflowSandboxStep{Definition: row.Definition, Revision: int(row.Revision)},
	}
	out.InfrastructureRetry = int(row.InfrastructureRetry)
	out.EvaluateGate = row.EvaluateGate
	if row.ReceiptID != "" {
		out.Receipt = &api.SandboxPipelineReceipt{ID: row.ReceiptID, Mode: row.ReceiptMode, SourceJobID: row.JobID}
		if err := json.Unmarshal(row.Decision, &out.Decision); err != nil {
			return SandboxWorkflowStage{}, err
		}
	}
	if row.PreviousJobID.Valid {
		out.PreviousJobID = row.PreviousJobID.String()
	}
	return out, nil
}

func (s *Store) FinishSandboxWorkflowStage(ctx context.Context, stage SandboxWorkflowStage) error {
	return s.q.FinishSandboxWorkflowStage(ctx, s.pool, sqlc.FinishSandboxWorkflowStageParams{AccountID: stage.AccountID, EventName: stage.EventName()})
}

// RetrySandboxWorkflowStage keeps the same workflow wait open. A retry uses
// the pinned plan and goes through ordinary budget and concurrency admission.
// A true result also suppresses terminal delivery by a stale worker.
func (s *Store) RetrySandboxWorkflowStage(ctx context.Context, stage SandboxWorkflowStage, job SandboxJob) (bool, error) {
	if stage.Stopped || stage.InfrastructureRetry >= api.SandboxPipelineInfrastructureRetriesMax || job.State != api.SandboxJobFailed {
		return false, nil
	}
	d := job.View().Diagnostic
	if d == nil || !d.RetryEligible {
		return false, nil
	}
	_, plan, err := s.SandboxPipelineContext(ctx, stage)
	if errors.Is(err, ErrWorkflowStageInactive) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if plan == nil {
		return false, nil
	}
	var limit int
	for _, step := range plan.Check.Stages {
		if step.Name == stage.StepName {
			limit = step.InfrastructureRetries
			break
		}
	}
	if stage.InfrastructureRetry >= limit {
		return false, nil
	}
	err = s.locked(ctx, stage.AccountID, func(tx pgx.Tx) error {
		_, err := s.q.CheckSandboxWorkflowStage(ctx, tx, sqlc.CheckSandboxWorkflowStageParams{
			AccountID: stage.AccountID, EventName: stage.EventName(), InfrastructureRetry: int32(stage.InfrastructureRetry),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		n, err := s.q.ScheduleSandboxInfrastructureRetry(ctx, tx, sqlc.ScheduleSandboxInfrastructureRetryParams{
			EventName: stage.EventName(), AccountID: stage.AccountID, JobID: job.ID, Reason: d.Evidence.Code,
			Attempt: int32(stage.InfrastructureRetry + 1), DelaySeconds: int32(api.SandboxPipelineRetryBaseSeconds << stage.InfrastructureRetry),
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrWorkflowStageInactive
		}
		return nil
	})
	return err == nil, err
}
