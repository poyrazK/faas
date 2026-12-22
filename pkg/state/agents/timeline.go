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

// RunEvent is one entry of a run's timeline (ADR-20261222121500). Seq starts
// at 1 and has no gaps; Data holds metadata only, never a prompt, a tool
// argument, a result or output text.
type RunEvent struct {
	Seq  int64
	Type string
	At   time.Time
	Data json.RawMessage
}

// RunEvents is one page of a run's timeline after a cursor.
type RunEvents struct {
	Items []RunEvent
	// Dropped counts the events the timeline refused once it was full.
	Dropped int64
	// Finished: the run had ended before the page was read, so an empty
	// page is the timeline's end.
	Finished bool
}

// RunEvents reads up to limit events after seq. The run's state is read
// first: a run that ends in between yields one more page, never a lost end.
func (s *Store) RunEvents(ctx context.Context, accountID, runID string, after int64, limit int) (RunEvents, error) {
	run, err := s.Run(ctx, accountID, runID)
	if err != nil {
		return RunEvents{}, err
	}
	out := RunEvents{Finished: run.Terminal()}
	rows, err := s.q.ListAgentRunEvents(ctx, s.pool, sqlc.ListAgentRunEventsParams{RunID: run.ID, AccountID: accountID,
		AfterSeq: after, MaxRows: int32(limit)})
	if err != nil {
		return RunEvents{}, fmt.Errorf("list run events: %w", err)
	}
	for _, r := range rows {
		out.Items = append(out.Items, RunEvent{Seq: r.Seq, Type: r.Type, At: r.CreatedAt.Time, Data: r.Data})
	}
	out.Dropped, err = s.q.GetAgentRunEventsDropped(ctx, s.pool, sqlc.GetAgentRunEventsDroppedParams{RunID: run.ID, AccountID: accountID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return RunEvents{}, fmt.Errorf("read run timeline: %w", err)
	}
	return out, nil
}

// RecordOutput notes that a run wrote n bytes of output since the last note.
func (s *Store) RecordOutput(ctx context.Context, accountID, runID string, n int64) error {
	data, err := json.Marshal(map[string]int64{"bytes": n})
	if err != nil {
		return fmt.Errorf("encode output event: %w", err)
	}
	if err := s.q.AppendAgentRunEvent(ctx, s.pool, sqlc.AppendAgentRunEventParams{RunID: runID, AccountID: accountID,
		Type: api.AgentRunEventOutput, Data: data, MaxEvents: api.AgentRunTimelineEventsMax}); err != nil {
		return fmt.Errorf("record run output: %w", err)
	}
	return nil
}

// PruneTimelines deletes the timelines of runs that ended longer ago than
// their account's plan keeps run outputs (api.AgentOutputRetentionDays), at
// most api.AgentRunTimelinePruneBatch at a time.
func (s *Store) PruneTimelines(ctx context.Context) (int64, error) {
	params := sqlc.PruneAgentRunTimelinesParams{MaxRows: api.AgentRunTimelinePruneBatch}
	for _, plan := range api.Plans {
		params.Plans = append(params.Plans, string(plan))
		params.RetentionDays = append(params.RetentionDays, int32(api.AgentOutputRetentionDays[plan.PlanIndex()]))
	}
	n, err := s.q.PruneAgentRunTimelines(ctx, s.pool, params)
	if err != nil {
		return 0, fmt.Errorf("prune run timelines: %w", err)
	}
	return n, nil
}

// RunTotals sums what a run has used so far.
type RunTotals struct {
	ModelSpendMillicents, ModelBudgetMillicents, ModelCalls int64
	ToolCalls, RefusedToolCalls                             int
	BootMillis                                              *int
	// PeakMemoryMB is known once the run's VM reported its usage.
	PeakMemoryMB *int64
}

// RunTotals reads a run's totals; a run that has used nothing has zeros.
func (s *Store) RunTotals(ctx context.Context, accountID, runID string) (RunTotals, error) {
	row, err := s.q.GetAgentRunTotals(ctx, s.pool, sqlc.GetAgentRunTotalsParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return RunTotals{}, ErrNotFound
	}
	if err != nil {
		return RunTotals{}, fmt.Errorf("read run totals: %w", err)
	}
	out := RunTotals{ModelSpendMillicents: row.SpentMillicents, ModelBudgetMillicents: row.BudgetMillicents, ModelCalls: row.ModelCalls,
		ToolCalls: int(row.ToolCalls), RefusedToolCalls: int(row.RefusedCalls)}
	if row.BootMs.Valid {
		ms := int(row.BootMs.Int32)
		out.BootMillis = &ms
	}
	if row.PeakPrivateMb.Valid {
		out.PeakMemoryMB = &row.PeakPrivateMb.Int64
	}
	return out, nil
}
