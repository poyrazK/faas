package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Calls of caller tools (ADR-20261227160000 §2). outboundd writes the calls;
// apid lists them and writes the answer, once.

// ErrCallerCallClosed refuses an answer to a call that has one, expired, or
// whose run no longer waits.
var ErrCallerCallClosed = errors.New("agents: tool call already answered or closed")

const (
	// staleCallerCallGraceSec outlasts the time outboundd still reads an
	// answer after a call expired.
	staleCallerCallGraceSec = 60
	staleCallerCallsBatch   = 500
)

// closeStaleCallerCalls ends calls nobody waits for any more, so neither
// their arguments nor an unread answer stays.
func (s *Store) closeStaleCallerCalls(ctx context.Context) error {
	if err := s.q.CloseStaleAgentRunCallerCalls(ctx, s.pool, sqlc.CloseStaleAgentRunCallerCallsParams{
		GraceSeconds: staleCallerCallGraceSec, MaxRows: staleCallerCallsBatch}); err != nil {
		return fmt.Errorf("close stale agent run tool calls: %w", err)
	}
	return nil
}

// callerCallsMax bounds one listing of a run or an account.
const callerCallsMax = 500

// CallerCall is one call of a caller tool.
type CallerCall struct {
	ID, RunID, AgentID, TenantID, Tool, Arguments string
	Tainted, Answered, Closed                     bool
	CreatedAt, ExpiresAt                          time.Time
}

// State is the call's state at now.
func (c CallerCall) State(now time.Time) string {
	switch {
	case c.Answered:
		return api.AgentRunToolCallAnswered
	case !now.Before(c.ExpiresAt):
		return api.AgentRunToolCallExpired
	case c.Closed:
		return api.AgentRunToolCallClosed
	}
	return api.AgentRunToolCallPending
}

// RunCallerCalls lists the run's calls, oldest first.
func (s *Store) RunCallerCalls(ctx context.Context, accountID, runID string) ([]CallerCall, error) {
	if !isUUID(runID) {
		return nil, ErrNotFound
	}
	if _, err := s.Run(ctx, accountID, runID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListAgentRunCallerCalls(ctx, s.pool, sqlc.ListAgentRunCallerCallsParams{RunID: runID, AccountID: accountID, MaxRows: callerCallsMax})
	if err != nil {
		return nil, fmt.Errorf("list agent run tool calls: %w", err)
	}
	out := make([]CallerCall, 0, len(rows))
	for _, r := range rows {
		out = append(out, callerCallFrom(sqlc.GetAgentRunCallerCallRow(r)))
	}
	return out, nil
}

// WaitingCallerCalls lists the calls of the account's runs that wait for an
// answer, oldest first.
func (s *Store) WaitingCallerCalls(ctx context.Context, accountID string) ([]CallerCall, error) {
	rows, err := s.q.ListWaitingAgentCallerCalls(ctx, s.pool, sqlc.ListWaitingAgentCallerCallsParams{AccountID: accountID, MaxRows: callerCallsMax})
	if err != nil {
		return nil, fmt.Errorf("list waiting agent tool calls: %w", err)
	}
	out := make([]CallerCall, 0, len(rows))
	for _, r := range rows {
		out = append(out, callerCallFrom(sqlc.GetAgentRunCallerCallRow(r)))
	}
	return out, nil
}

// AnswerCallerCall stores the answer to a waiting call. It returns the call,
// ErrNotFound for one the run does not have, or ErrCallerCallClosed when
// nothing waits for an answer any more.
func (s *Store) AnswerCallerCall(ctx context.Context, accountID, runID, callID, content string, isError bool) (CallerCall, error) {
	if !isUUID(runID) || !isUUID(callID) {
		return CallerCall{}, ErrNotFound
	}
	n, err := s.q.InsertAgentRunCallerAnswer(ctx, s.pool, sqlc.InsertAgentRunCallerAnswerParams{Content: content, IsError: isError,
		CallID: callID, RunID: runID, AccountID: accountID})
	if err != nil {
		return CallerCall{}, fmt.Errorf("answer agent run tool call: %w", err)
	}
	row, err := s.q.GetAgentRunCallerCall(ctx, s.pool, sqlc.GetAgentRunCallerCallParams{CallID: callID, RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return CallerCall{}, ErrNotFound
	}
	if err != nil {
		return CallerCall{}, fmt.Errorf("read agent run tool call: %w", err)
	}
	call := callerCallFrom(row)
	if n == 0 {
		return call, ErrCallerCallClosed
	}
	// outboundd may already have taken the answer; it was given either way.
	call.Answered = true
	return call, nil
}

func callerCallFrom(r sqlc.GetAgentRunCallerCallRow) CallerCall {
	return CallerCall{ID: r.ID, RunID: r.RunID, AgentID: r.AgentID, TenantID: r.TenantID, Tool: r.Tool, Arguments: r.Arguments,
		Tainted: r.Tainted, Answered: r.Answered, Closed: r.Closed, CreatedAt: r.CreatedAt.Time, ExpiresAt: r.ExpiresAt.Time}
}
