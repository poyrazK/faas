package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// TraceRun is an agent run that belongs to a trace (ADR-20261222121500
// amendment 6).
type TraceRun struct {
	ID, Agent, State string
	Version          int
	// Started: a request of the trace started the run. Otherwise the trace is
	// the run's own.
	Started    bool
	QueuedAt   time.Time
	FinishedAt *time.Time
}

// RunsOfTrace returns the account's runs that belong to a trace, oldest first.
func (s *Store) RunsOfTrace(ctx context.Context, accountID, traceID string, limit int) ([]TraceRun, error) {
	rows, err := s.q.ListAgentRunsOfTrace(ctx, s.pool, sqlc.ListAgentRunsOfTraceParams{AccountID: accountID, TraceID: traceID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list agent runs of a trace: %w", err)
	}
	out := make([]TraceRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, TraceRun{ID: r.ID, Agent: r.AgentName, State: r.State, Version: int(r.AgentVersion), Started: r.Started,
			QueuedAt: r.QueuedAt.Time, FinishedAt: optTime(r.FinishedAt)})
	}
	return out, nil
}
