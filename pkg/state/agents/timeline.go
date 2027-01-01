package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentcontent"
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
	// HasContent: RunEventContent holds what the event read or wrote.
	HasContent bool
}

// RunEventContent is an event's recorded content (amendment 1), already
// redacted. A nil side was not recorded.
type RunEventContent struct {
	Type                            string
	Input, Output                   *string
	InputTruncated, OutputTruncated bool
	RecordedAt                      time.Time
}

// RunEvents is one page of a run's timeline after a cursor.
type RunEvents struct {
	Items []RunEvent
	// Dropped counts the events the timeline refused once it was full.
	Dropped int64
	// ContentDropped counts the events kept without their content because
	// the run or its account reached a content limit.
	ContentDropped int64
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
		out.Items = append(out.Items, RunEvent{Seq: r.Seq, Type: r.Type, At: r.CreatedAt.Time, Data: r.Data, HasContent: r.HasContent})
	}
	dropped, err := s.q.GetAgentRunEventsDropped(ctx, s.pool, sqlc.GetAgentRunEventsDroppedParams{RunID: run.ID, AccountID: accountID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return RunEvents{}, fmt.Errorf("read run timeline: %w", err)
	}
	out.Dropped, out.ContentDropped = dropped.Dropped, dropped.ContentDropped
	return out, nil
}

// RunEventContent reads one event's content. It returns ErrNotFound for a run
// the account does not have, and ErrNoContent when the event has none or it
// is past api.AgentRunContentRetentionDays.
func (s *Store) RunEventContent(ctx context.Context, accountID, runID string, seq int64) (RunEventContent, error) {
	run, err := s.Run(ctx, accountID, runID)
	if err != nil {
		return RunEventContent{}, err
	}
	row, err := s.q.GetAgentRunEventContent(ctx, s.pool, sqlc.GetAgentRunEventContentParams{RunID: run.ID, AccountID: accountID,
		Seq: seq, RetentionDays: api.AgentRunContentRetentionDays})
	if errors.Is(err, pgx.ErrNoRows) {
		return RunEventContent{}, ErrNoContent
	}
	if err != nil {
		return RunEventContent{}, fmt.Errorf("read run event content: %w", err)
	}
	out := RunEventContent{Type: row.Type, InputTruncated: row.InputTruncated, OutputTruncated: row.OutputTruncated, RecordedAt: row.CreatedAt.Time}
	if row.Input.Valid {
		out.Input = &row.Input.String
	}
	if row.Output.Valid {
		out.Output = &row.Output.String
	}
	return out, nil
}

// RecordOutput notes that a run wrote n bytes of output since the last note,
// with their redacted text when its version records content. It returns ErrLeaseLost once token no longer holds the running run.
func (s *Store) RecordOutput(ctx context.Context, accountID, runID, token string, n int64, text agentcontent.Part) error {
	data, err := json.Marshal(map[string]int64{"bytes": n})
	if err != nil {
		return fmt.Errorf("encode output event: %w", err)
	}
	plans, days := agentcontent.DayLimits()
	held, err := s.q.AppendAgentRunOutputEvent(ctx, s.pool, sqlc.AppendAgentRunOutputEventParams{RunID: runID, AccountID: accountID,
		LeaseToken: token, Data: data, MaxEvents: api.AgentRunTimelineEventsMax, Output: optText(text.Text), OutputTruncated: text.Truncated,
		RunBytes: api.AgentRunContentRunMaxBytes, Plans: plans, DayBytes: days})
	if err != nil {
		return fmt.Errorf("record run output: %w", err)
	}
	if held == 0 {
		return ErrLeaseLost
	}
	return nil
}

// PruneTimelines deletes one batch of recorded content past
// api.AgentRunContentRetentionDays, and one of at most
// api.AgentRunTimelinePruneBatch events, and the emptied timelines, of runs that ended longer ago than their
// account's plan keeps run outputs (api.AgentOutputRetentionDays). It returns
// the rows deleted: 0 when nothing is due or another replica is pruning.
func (s *Store) PruneTimelines(ctx context.Context) (int64, error) {
	var plans []string
	var days []int32
	for _, plan := range api.Plans {
		plans = append(plans, string(plan))
		days = append(days, int32(api.AgentOutputRetentionDays[plan.PlanIndex()]))
	}
	var total int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockAgentRunTimelinePrune(ctx, tx)
		if err != nil || !locked {
			return err
		}
		contents, err := s.q.PruneAgentRunEventContents(ctx, tx, sqlc.PruneAgentRunEventContentsParams{
			RetentionDays: api.AgentRunContentRetentionDays, MaxRows: api.AgentRunContentPruneBatch})
		if err != nil {
			return err
		}
		events, err := s.q.PruneAgentRunEvents(ctx, tx, sqlc.PruneAgentRunEventsParams{RetentionDays: days, Plans: plans, MaxRows: api.AgentRunTimelinePruneBatch})
		if err != nil {
			return err
		}
		timelines, err := s.q.PruneAgentRunTimelines(ctx, tx, sqlc.PruneAgentRunTimelinesParams{RetentionDays: days, Plans: plans, MaxRows: api.AgentRunTimelinePruneBatch})
		if err != nil {
			return err
		}
		copies, err := s.q.ClearFailureExplanationInputs(ctx, tx, api.AgentRunContentPruneBatch)
		if err != nil {
			return err
		}
		comments, err := s.q.ClearAgentRunScoreComments(ctx, tx, sqlc.ClearAgentRunScoreCommentsParams{RetentionDays: days, Plans: plans, MaxRows: api.AgentRunTimelinePruneBatch})
		if err != nil {
			return err
		}
		tokens, err := s.q.PruneAgentRunScoreTokens(ctx, tx, api.AgentRunTimelinePruneBatch)
		if err != nil {
			return err
		}
		outside, err := s.pruneExternalTraces(ctx, tx, plans, days)
		total = contents + events + timelines + copies + comments + tokens + outside
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("prune run timelines: %w", err)
	}
	return total, nil
}

// RunTotals sums what a run has used so far.
type RunTotals struct {
	ModelSpendMillicents, ModelBudgetMillicents, ModelCalls int64
	// RefusedModelCalls are in the run's timeline, so they go with it.
	RefusedModelCalls           int64
	ToolCalls, RefusedToolCalls int
	BootMillis                  *int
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
	if out.RefusedModelCalls, err = s.q.CountAgentRunRefusedModelCalls(ctx, s.pool, sqlc.CountAgentRunRefusedModelCallsParams{RunID: runID, AccountID: accountID}); err != nil {
		return RunTotals{}, fmt.Errorf("count refused model calls: %w", err)
	}
	members, err := s.q.GetAgentRunFanoutTotals(ctx, s.pool, sqlc.GetAgentRunFanoutTotalsParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return RunTotals{}, fmt.Errorf("read fan-out totals: %w", err)
	}
	if members.Members > 0 {
		out.ModelSpendMillicents, out.ModelBudgetMillicents = members.SpentMillicents, members.BudgetMillicents
		out.ModelCalls, out.ToolCalls, out.RefusedToolCalls = members.ModelCalls, int(members.ToolCalls), int(members.RefusedCalls)
	}
	return out, nil
}
