// adr: 20261228150000
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/agenttrace/loops"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Loops, scores and grading of outside traces (ADR-20261228150000
// amendment 1).

// loopKey is a digest of a tool call with its result, times apart: two calls
// with the same one are repeats. It is empty when the input or the result is
// missing, cut or redacted, because two different calls could look the same.
func loopKey(v intake.Span) string {
	result := v.Output.Text
	if result == "" {
		result = v.Error
	}
	if v.Kind != intake.KindTool || v.Input.Text == "" || result == "" || v.Input.Truncated || v.Output.Truncated || strings.Contains(v.Input.Text, "[REDACTED") {
		return ""
	}
	sum := sha256.New()
	for _, part := range []string{v.Tool, v.Input.Text, loops.WithoutTimes(result)} {
		_, _ = fmt.Fprintf(sum, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// SettleExternalTraces looks at up to api.AgentTraceSettleBatch traces that
// are due: it marks their longest loop, and queues a sample of those that are
// over for grading. It returns how many it took. Each has its own transaction,
// so one that fails holds up no other: it is put off and reported at the end.
func (s *Store) SettleExternalTraces(ctx context.Context) (int, error) {
	var failed []error
	for n := range api.AgentTraceSettleBatch {
		t, err := s.settleNextTrace(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return n, errors.Join(failed...)
		}
		if err == nil {
			continue
		}
		failed = append(failed, fmt.Errorf("settle trace %s: %w", t.TraceID, err))
		if t.TraceID == "" || ctx.Err() != nil {
			return n, errors.Join(failed...)
		}
		if err := s.q.DeferAgentTrace(ctx, s.pool, sqlc.DeferAgentTraceParams{AccountID: t.AccountID, TraceID: t.TraceID, RetrySeconds: api.AgentTraceSettleRetrySec}); err != nil {
			return n, errors.Join(append(failed, fmt.Errorf("put off trace: %w", err))...)
		}
	}
	return api.AgentTraceSettleBatch, errors.Join(failed...)
}

// settleNextTrace settles the trace that is due for the longest. The error is
// pgx.ErrNoRows when none is.
func (s *Store) settleNextTrace(ctx context.Context) (t sqlc.NextAgentTraceToSettleRow, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.SetSearchTimeout(ctx, tx, fmt.Sprintf("%dms", api.AgentTraceSettleTimeout.Milliseconds())); err != nil {
			return fmt.Errorf("bound the look: %w", err)
		}
		if t, err = s.q.NextAgentTraceToSettle(ctx, tx, sqlc.NextAgentTraceToSettleParams{QuietSeconds: api.AgentTraceQuietSec, IdleSeconds: api.AgentTraceIdleSec}); err != nil {
			return fmt.Errorf("find a due trace: %w", err)
		}
		return s.settleExternalTrace(ctx, tx, t)
	})
	return t, err
}

func (s *Store) settleExternalTrace(ctx context.Context, tx pgx.Tx, t sqlc.NextAgentTraceToSettleRow) error {
	calls, err := s.q.AgentTraceToolCalls(ctx, tx, sqlc.AgentTraceToolCallsParams{AccountID: t.AccountID, TraceID: t.TraceID})
	if err != nil {
		return fmt.Errorf("read tool calls: %w", err)
	}
	params := sqlc.SettleAgentTraceParams{AccountID: t.AccountID, TraceID: t.TraceID, Over: t.Over, QuietSeconds: api.AgentTraceQuietSec, IdleSeconds: api.AgentTraceIdleSec}
	same := func(a, b sqlc.AgentTraceToolCallsRow) bool { return a == b }
	if loop, found := loops.Longest(calls, api.AgentRunLoopCallsMax, api.AgentRunLoopRepeatsMin, same); found {
		params.LoopTool = pgtype.Text{String: calls[loop.Last].Tool, Valid: true}
		params.LoopRepeats = pgtype.Int4{Int32: int32(loop.Repeats), Valid: true}
		params.LoopCalls = pgtype.Int4{Int32: int32(loop.Calls), Valid: true}
	}
	if err := s.q.SettleAgentTrace(ctx, tx, params); err != nil {
		return fmt.Errorf("mark trace: %w", err)
	}
	if !t.Over {
		return nil
	}
	if err := s.q.InsertAgentTraceGrading(ctx, tx, sqlc.InsertAgentTraceGradingParams{AccountID: t.AccountID, TraceID: t.TraceID}); err != nil {
		return fmt.Errorf("queue trace for grading: %w", err)
	}
	return nil
}

// PutExternalScore sets a score of a trace, in place of the same rater's
// earlier one.
func (s *Store) PutExternalScore(ctx context.Context, accountID, traceID string, in Score) (Score, error) {
	var out Score
	trace := intake.UUID(traceID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.q.LockAgentTrace(ctx, tx, sqlc.LockAgentTraceParams{AccountID: accountID, TraceID: trace}); errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return fmt.Errorf("lock scored trace: %w", err)
		}
		n, err := s.q.CountOtherAgentTraceScores(ctx, tx, sqlc.CountOtherAgentTraceScoresParams{AccountID: accountID, TraceID: trace, Name: in.Name, Source: in.Source, Rater: in.Rater})
		if err != nil {
			return fmt.Errorf("count trace scores: %w", err)
		}
		if n >= api.AgentRunScoresMax {
			return &LimitError{Limit: "AgentRunScoresMax", Max: api.AgentRunScoresMax, Observed: int(n)}
		}
		row, err := s.q.PutAgentTraceScore(ctx, tx, sqlc.PutAgentTraceScoreParams{AccountID: accountID, TraceID: trace, Name: in.Name, Source: in.Source,
			Rater: in.Rater, Value: in.Value, Comment: in.Comment})
		if err != nil {
			return fmt.Errorf("write trace score: %w", err)
		}
		out = scoreFrom(sqlc.ListAgentRunScoresRow(row))
		return nil
	})
	return out, err
}

// ExternalScores lists a trace's scores by name.
func (s *Store) ExternalScores(ctx context.Context, accountID, traceID string) ([]Score, error) {
	trace := intake.UUID(traceID)
	if _, err := s.q.GetAgentTrace(ctx, s.pool, sqlc.GetAgentTraceParams{AccountID: accountID, TraceID: trace}); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("read scored trace: %w", err)
	}
	rows, err := s.q.ListAgentTraceScores(ctx, s.pool, sqlc.ListAgentTraceScoresParams{AccountID: accountID, TraceID: trace})
	if err != nil {
		return nil, fmt.Errorf("list trace scores: %w", err)
	}
	out := make([]Score, 0, len(rows))
	for _, row := range rows {
		out = append(out, scoreFrom(sqlc.ListAgentRunScoresRow(row)))
	}
	return out, nil
}

// DeleteExternalScore deletes one rater's score of a name, or every rater's
// when rater is nil. ErrNotFound: there was none.
func (s *Store) DeleteExternalScore(ctx context.Context, accountID, traceID, name string, rater *string) error {
	params := sqlc.DeleteAgentTraceScoreParams{AccountID: accountID, TraceID: intake.UUID(traceID), Name: name}
	if rater != nil {
		params.Rater = pgtype.Text{String: *rater, Valid: true}
	}
	n, err := s.q.DeleteAgentTraceScore(ctx, s.pool, params)
	if err != nil {
		return fmt.Errorf("delete trace score: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExternalScoring is how an outside agent's traces are graded.
type ExternalScoring struct {
	Agent, IntegrationID, Integration string
	Settings                          api.AgentScoring
	UpdatedAt                         time.Time
	SpentMillicents                   int64
	Traces                            []api.AgentGradingCount
	Check                             api.AgentGradeCheck
}

// PutExternalScoring sets how an outside agent's traces are graded.
func (s *Store) PutExternalScoring(ctx context.Context, accountID string, in ExternalScoring) error {
	raw, err := json.Marshal(in.Settings)
	if err != nil {
		return fmt.Errorf("encode trace scoring: %w", err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentTraceScoring(ctx, tx, accountID); err != nil {
			return fmt.Errorf("lock trace scoring: %w", err)
		}
		n, err := s.q.CountOtherAgentTraceScoring(ctx, tx, sqlc.CountOtherAgentTraceScoringParams{AccountID: accountID, Agent: in.Agent})
		if err != nil {
			return fmt.Errorf("count trace scoring: %w", err)
		}
		if n >= api.AgentTraceScoringAgentsMax {
			return &LimitError{Limit: "AgentTraceScoringAgentsMax", Max: api.AgentTraceScoringAgentsMax, Observed: int(n)}
		}
		if err := s.q.PutAgentTraceScoring(ctx, tx, sqlc.PutAgentTraceScoringParams{AccountID: accountID, Agent: in.Agent, IntegrationID: in.IntegrationID, Scoring: raw}); err != nil {
			return fmt.Errorf("write trace scoring: %w", err)
		}
		return nil
	})
}

// DeleteExternalScoring stops grading an agent's traces. Those that wait are
// not graded any more.
func (s *Store) DeleteExternalScoring(ctx context.Context, accountID, agent string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.DeleteAgentTraceScoring(ctx, tx, sqlc.DeleteAgentTraceScoringParams{AccountID: accountID, Agent: agent})
		if err != nil {
			return fmt.Errorf("delete trace scoring: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := s.q.DropAgentTraceGradings(ctx, tx, sqlc.DropAgentTraceGradingsParams{AccountID: accountID, Agent: agent}); err != nil {
			return fmt.Errorf("drop waiting trace gradings: %w", err)
		}
		return nil
	})
}

// ExternalScorings lists the outside agents whose traces are graded, with
// this month's spend and what became of the traces queued in the last
// api.AgentScoringStatusDays. gradedToday counts the account's runs and traces.
func (s *Store) ExternalScorings(ctx context.Context, accountID string) (list []ExternalScoring, gradedToday int, err error) {
	rows, err := s.q.ListAgentTraceScoring(ctx, s.pool, accountID)
	if err != nil {
		return nil, 0, fmt.Errorf("list trace scoring: %w", err)
	}
	outcomes, err := s.q.AgentTraceGradingOutcomes(ctx, s.pool, sqlc.AgentTraceGradingOutcomesParams{AccountID: accountID,
		Since: pgTime(time.Now().AddDate(0, 0, -api.AgentScoringStatusDays))})
	if err != nil {
		return nil, 0, fmt.Errorf("count trace gradings: %w", err)
	}
	byAgent := map[string][]api.AgentGradingCount{}
	for _, o := range outcomes {
		byAgent[o.Agent] = append(byAgent[o.Agent], api.AgentGradingCount{State: o.State, Reason: o.Reason, Runs: int(o.Traces), LastAt: o.LastAt.Time})
	}
	for _, r := range rows {
		v := ExternalScoring{Agent: r.Agent, IntegrationID: r.IntegrationID, Integration: r.Integration, UpdatedAt: r.UpdatedAt.Time,
			SpentMillicents: r.SpentMillicents, Traces: byAgent[r.Agent]}
		if err := json.Unmarshal(r.Scoring, &v.Settings); err != nil {
			return nil, 0, fmt.Errorf("decode trace scoring: %w", err)
		}
		if v.Check, err = s.externalGradeCheck(ctx, accountID, r.Agent, r.RubricAt.Time); err != nil {
			return nil, 0, err
		}
		list = append(list, v)
	}
	graded, err := s.q.AgentGradedToday(ctx, s.pool, accountID)
	if err != nil {
		return nil, 0, fmt.Errorf("count graded today: %w", err)
	}
	return list, int(graded), nil
}
