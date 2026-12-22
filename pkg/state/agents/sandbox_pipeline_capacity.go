package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrSandboxPipelineWaiting = errors.New("sandbox pipeline waiting for account capacity")

// Keep the admission decision on the same account lock and plan limits
// used by agentd. Held group tickets count against queue space, but cannot
// compete for a VM yet.
func (s *Store) pipelineCapacity(ctx context.Context, db sqlc.DBTX, account string) (api.SandboxPipelineCapacity, error) {
	var c api.SandboxPipelineCapacity
	load, err := s.q.AccountAgentLoad(ctx, db, account)
	if err != nil {
		return c, err
	}
	plan := api.Plan(load.Plan)
	if !plan.Valid() {
		return c, ErrWorkflowStageInactive
	}
	q, err := s.q.SandboxPipelineQueueLoad(ctx, db, account)
	if err != nil {
		return c, err
	}
	c.Live, c.Queued = int(load.Live), int(q.Queued)
	c.ConcurrentLimit = api.AgentRunConcurrentPerAccount[plan.PlanIndex()]
	c.QueueLimit = api.AgentRunQueuedPerAccount[plan.PlanIndex()]
	switch {
	case c.Queued >= c.QueueLimit:
		c.Pressure = "queue_full"
	case c.Live >= c.ConcurrentLimit:
		c.Pressure = "concurrency_limit"
	case c.Live+max(0, c.Queued-int(q.Held)) >= c.ConcurrentLimit:
		c.Pressure = "backlog"
	default:
		c.Pressure = "available"
	}
	return c, nil
}

// SandboxConcurrencyFull reports whether the account's live runs and
// sessions are at its plan's concurrency, so agentd leaves its queued
// sessions waiting.
func (s *Store) SandboxConcurrencyFull(ctx context.Context, account string) (bool, error) {
	load, err := s.q.AccountAgentLoad(ctx, s.pool, account)
	if err != nil {
		return false, fmt.Errorf("read account load: %w", err)
	}
	plan := api.Plan(load.Plan)
	return plan.Valid() && int(load.Live) >= api.AgentRunConcurrentPerAccount[plan.PlanIndex()], nil
}

// SandboxPipelineCapacity reads a bounded recent sample only when a caller
// requests a preview or insights. Estimate one typical session per wave of
// outstanding work. The queue can also contain jobs with different runtimes.
func (s *Store) SandboxPipelineCapacity(ctx context.Context, account string) (api.SandboxPipelineCapacity, error) {
	c, err := s.pipelineCapacity(ctx, s.pool, account)
	if err != nil {
		return c, err
	}
	history, err := s.q.SandboxPipelineQueueHistory(ctx, s.pool, sqlc.SandboxPipelineQueueHistoryParams{
		AccountID: account, SampleSize: api.SandboxPipelineCapacitySampleSize,
	})
	if err != nil {
		return c, err
	}
	c.WaitingStages = int(history.Waiting)
	if history.Samples >= api.SandboxPipelineCapacityMinSamples && c.Pressure != "available" && c.ConcurrentLimit > 0 {
		waves := max(1, (c.Live+c.Queued+c.WaitingStages)/c.ConcurrentLimit)
		seconds := int64(waves) * history.MedianSeconds
		c.EstimatedWaitSeconds = &seconds
	}
	return c, nil
}

func (s *Store) setPipelineWait(ctx context.Context, tx pgx.Tx, account string, stage *SandboxJobStageLink, reason string) error {
	n, err := s.q.SetSandboxPipelineCapacityWait(ctx, tx, sqlc.SetSandboxPipelineCapacityWaitParams{
		AccountID: account, EventName: stage.EventName(), Reason: reason,
		BaseSeconds: api.SandboxPipelineCapacityBaseSeconds, MaxSeconds: api.SandboxPipelineCapacityMaxSeconds,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrWorkflowStageInactive
	}
	return nil
}
