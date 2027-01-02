package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Traces of agents that run outside Gregale (ADR-20261228150000).

// ExternalTraceLimits are what an account's plan allows in a UTC month.
type ExternalTraceLimits struct{ Spans, ContentBytes int64 }

// ExternalTraceAccount is an account's setting, and what it sent this month.
type ExternalTraceAccount struct {
	RecordContent                     bool
	Spans, RefusedSpans, ContentBytes int64
}

// ExternalTraceResult says what became of an export's spans.
type ExternalTraceResult struct {
	Stored      int // new spans kept
	OverQuota   int // of traces refused by the month's quota
	OverTrace   int // past api.AgentTraceSpansMax of their trace
	MonthSpans  int64
	ContentFull bool // text was left out by the month's bound
}

// ExternalTrace is one trace with the sums of its spans.
type ExternalTrace struct {
	ID, Agent, Name, Conversation        string
	Failed                               bool
	StartedAt, EndedAt                   time.Time
	Spans, ModelCalls, ToolCalls, Errors int
	InputTokens, OutputTokens            int64
	// CostMicros is the model calls' list price (estimate.MicrosPerMillicent),
	// without the UnpricedCalls whose model or tokens are not known.
	CostMicros    int64
	UnpricedCalls int
	// Loop is the longest loop in the trace; its Repeats are 0 without one.
	Loop ExternalLoop
}

// ExternalLoop is Calls tool calls, the last one to Tool, that an outside
// agent made Repeats times in a row with the same results.
type ExternalLoop struct {
	Tool           string
	Repeats, Calls int
}

// ExternalSpan is one step of a stored trace.
type ExternalSpan struct {
	intake.Span
	HasContent bool
	CostMicros *int64 // nil when the call has no known price
}

// ExternalTraceFilter picks a page of traces, latest first.
type ExternalTraceFilter struct {
	Agent, Conversation string
	Failed              *bool
	api.AgentSearch
	Before string // a trace ID
	Limit  int
}

// ExternalTraceAccount reads an account's setting and use of the month.
func (s *Store) ExternalTraceAccount(ctx context.Context, accountID string) (ExternalTraceAccount, error) {
	row, err := s.q.GetAgentTraceAccount(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ExternalTraceAccount{}, nil
	}
	if err != nil {
		return ExternalTraceAccount{}, fmt.Errorf("read trace account: %w", err)
	}
	return ExternalTraceAccount(row), nil
}

// SetExternalTraceContent says whether later spans keep their text.
func (s *Store) SetExternalTraceContent(ctx context.Context, accountID string, record bool) error {
	if err := s.q.SetAgentTraceContent(ctx, s.pool, sqlc.SetAgentTraceContentParams{AccountID: accountID, RecordContent: record}); err != nil {
		return fmt.Errorf("set trace content: %w", err)
	}
	return nil
}

// AddExternalSpans stores an export. Exports of one account are stored in
// turn, so its quota is exact. Spans already stored count for nothing.
func (s *Store) AddExternalSpans(ctx context.Context, accountID string, spans []intake.Span, limits ExternalTraceLimits) (ExternalTraceResult, error) {
	var res ExternalTraceResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		res = ExternalTraceResult{}
		used, err := s.q.UseAgentTraceAccount(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("lock trace account: %w", err)
		}
		traces, err := s.admitTraces(ctx, tx, accountID, spans, limits.Spans-used.Spans, limits.Spans*api.AgentTraceFinishPercent/100, &res)
		if err != nil {
			return err
		}
		stored, err := s.insertSpans(ctx, tx, accountID, traces)
		if err != nil {
			return err
		}
		res.Stored, res.MonthSpans = len(stored), used.Spans+int64(len(stored))
		var text int64
		if used.RecordContent {
			if text, err = s.insertContents(ctx, tx, accountID, stored, limits.ContentBytes-used.ContentBytes, &res); err != nil {
				return err
			}
		}
		if err := s.addToTraces(ctx, tx, accountID, stored); err != nil {
			return err
		}
		return s.q.AddAgentTraceUsage(ctx, tx, sqlc.AddAgentTraceUsageParams{AccountID: accountID, Spans: int64(len(stored)),
			RefusedSpans: int64(res.OverQuota), ContentBytes: text})
	})
	if err != nil {
		return ExternalTraceResult{}, fmt.Errorf("store trace spans: %w", err)
	}
	return res, nil
}

// admitTraces returns the spans that may be stored. A trace that is not there
// yet needs room in the month's quota; one that is may be finished, with at
// most finish spans past the quota.
func (s *Store) admitTraces(ctx context.Context, tx pgx.Tx, accountID string, spans []intake.Span, room, finish int64, res *ExternalTraceResult) ([]intake.Span, error) {
	var ids []string
	for _, span := range spans {
		if id := intake.UUID(span.TraceID); !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	rows, err := s.q.AgentTraceSpanCounts(ctx, tx, sqlc.AgentTraceSpanCountsParams{AccountID: accountID, TraceIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read traces: %w", err)
	}
	held := map[string]int{} // spans by trace, of traces that are accepted
	for _, row := range rows {
		held[row.TraceID] = int(row.Spans)
	}
	var out []intake.Span
	for _, span := range spans {
		id := intake.UUID(span.TraceID)
		n, known := held[id]
		switch {
		case !known && room <= 0, room <= -finish:
			res.OverQuota++
			continue
		case n >= api.AgentTraceSpansMax:
			res.OverTrace++
			continue
		case !known:
			if err := s.q.InsertAgentTrace(ctx, tx, sqlc.InsertAgentTraceParams{AccountID: accountID, TraceID: id,
				StartedAt: pgTime(span.Start), EndedAt: pgTime(span.End)}); err != nil {
				return nil, fmt.Errorf("insert trace: %w", err)
			}
		}
		held[id] = n + 1
		room--
		out = append(out, span)
	}
	return out, nil
}

type spanRow struct {
	TraceID      string    `json:"trace_id"`
	SpanID       string    `json:"span_id"`
	ParentID     string    `json:"parent_id"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	Agent        string    `json:"agent"`
	Provider     string    `json:"provider"`
	Model        string    `json:"model"`
	Tool         string    `json:"tool"`
	Failed       bool      `json:"failed"`
	ErrorType    string    `json:"error_type"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
	CachedTokens int64     `json:"cached_tokens"`
	CostMicros   *int64    `json:"cost_micros"`
}

// spanCost prices a model call; nil when its price is not known.
func spanCost(v intake.Span) *int64 {
	if v.Kind != intake.KindModel {
		return nil
	}
	cost, ok := estimate.Cost(v.Provider, v.Model, v.InputTokens, v.OutputTokens, v.CachedTokens)
	if !ok {
		return nil
	}
	return &cost
}

// insertSpans returns the spans that were not there yet.
func (s *Store) insertSpans(ctx context.Context, tx pgx.Tx, accountID string, spans []intake.Span) ([]intake.Span, error) {
	if len(spans) == 0 {
		return nil, nil
	}
	byID := make(map[[2]string]intake.Span, len(spans))
	rows := make([]spanRow, 0, len(spans))
	for _, v := range spans {
		id := [2]string{intake.UUID(v.TraceID), v.ID}
		if _, twice := byID[id]; twice {
			continue
		}
		byID[id] = v
		rows = append(rows, spanRow{TraceID: id[0], SpanID: v.ID, ParentID: v.ParentID, Name: v.Name, Kind: v.Kind, Agent: v.Agent, Provider: v.Provider,
			Model: v.Model, Tool: v.Tool, Failed: v.Failed, ErrorType: v.ErrorType, StartedAt: v.Start, EndedAt: v.End,
			InputTokens: v.InputTokens, OutputTokens: v.OutputTokens, CachedTokens: v.CachedTokens, CostMicros: spanCost(v)})
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		return nil, fmt.Errorf("encode spans: %w", err)
	}
	inserted, err := s.q.InsertAgentTraceSpans(ctx, tx, sqlc.InsertAgentTraceSpansParams{AccountID: accountID, Spans: raw})
	if err != nil {
		return nil, fmt.Errorf("insert spans: %w", err)
	}
	out := make([]intake.Span, 0, len(inserted))
	for _, row := range inserted {
		out = append(out, byID[[2]string{row.TraceID, row.SpanID}])
	}
	return out, nil
}

// insertContents keeps the spans' text while the month has room for it.
func (s *Store) insertContents(ctx context.Context, tx pgx.Tx, accountID string, spans []intake.Span, room int64, res *ExternalTraceResult) (int64, error) {
	var total int64
	for _, v := range spans {
		size := int64(len(v.Input.Text) + len(v.Output.Text) + len(v.Error))
		if size == 0 {
			continue
		}
		if total+size > room {
			res.ContentFull = true
			continue
		}
		total += size
		if err := s.q.InsertAgentTraceSpanContent(ctx, tx, sqlc.InsertAgentTraceSpanContentParams{AccountID: accountID, TraceID: intake.UUID(v.TraceID), SpanID: v.ID,
			Input: v.Input.Text, InputTruncated: v.Input.Truncated, Output: v.Output.Text, OutputTruncated: v.Output.Truncated, Error: v.Error, LoopKey: loopKey(v)}); err != nil {
			return 0, fmt.Errorf("insert span content: %w", err)
		}
	}
	return total, nil
}

func (s *Store) addToTraces(ctx context.Context, tx pgx.Tx, accountID string, spans []intake.Span) error {
	byTrace := map[string]*sqlc.AddToAgentTraceParams{}
	var order []string
	for _, v := range spans {
		id := intake.UUID(v.TraceID)
		t := byTrace[id]
		if t == nil {
			t = &sqlc.AddToAgentTraceParams{AccountID: accountID, TraceID: id, QuietSeconds: api.AgentTraceQuietSec, StartedAt: pgTime(v.Start), EndedAt: pgTime(v.End)}
			byTrace[id] = t
			order = append(order, id)
		}
		addSpan(t, v)
	}
	slices.Sort(order)
	for _, id := range order {
		if err := s.q.AddToAgentTrace(ctx, tx, *byTrace[id]); err != nil {
			return fmt.Errorf("update trace: %w", err)
		}
	}
	return nil
}

// addSpan adds a span to its trace's sums. The trace is named after its root
// span, or else after the first agent in it, and fails when either does: a
// failed tool call that the agent recovered from is only an error.
func addSpan(t *sqlc.AddToAgentTraceParams, v intake.Span) {
	root := v.ParentID == ""
	if v.Agent != "" && (root || t.Agent == "") && !t.Root {
		t.Agent = v.Agent
	}
	if root && !t.Root || t.Name == "" && v.Kind == intake.KindAgent {
		t.Name = v.Name
	}
	t.Root = t.Root || root
	if t.Service == "" {
		t.Service = v.Service
	}
	if t.Conversation == "" {
		t.Conversation = v.Conversation
	}
	if v.Start.Before(t.StartedAt.Time) {
		t.StartedAt = pgTime(v.Start)
	}
	if v.End.After(t.EndedAt.Time) {
		t.EndedAt = pgTime(v.End)
	}
	t.Spans++
	t.InputTokens += v.InputTokens
	t.OutputTokens += v.OutputTokens
	switch v.Kind {
	case intake.KindModel:
		t.ModelCalls++
		if cost := spanCost(v); cost != nil {
			t.CostMicros += *cost
		} else {
			t.UnpricedCalls++
		}
	case intake.KindTool:
		t.ToolCalls++
	}
	if v.Failed {
		t.Errors++
		t.Failed = t.Failed || root || v.Kind == intake.KindAgent
	}
}

// ErrSearchTooSlow: the filters or days leave too much to read in
// api.AgentTraceSearchTimeout.
var ErrSearchTooSlow = errors.New("agents: the search took too long")

// searching runs a list or statistics query that may read much text within a time limit.
func (s *Store) searching(ctx context.Context, fn func(pgx.Tx) error) error {
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := s.q.SetSearchTimeout(ctx, tx, fmt.Sprintf("%dms", api.AgentTraceSearchTimeout.Milliseconds())); err != nil {
			return fmt.Errorf("bound the search: %w", err)
		}
		return fn(tx)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "57014" { // query_canceled
		return ErrSearchTooSlow
	}
	return err
}

// textPattern is a LIKE pattern for a text that contains q.
func textPattern(q string) string {
	if q == "" {
		return ""
	}
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

func optionalBool(v *bool) pgtype.Bool {
	if v == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *v, Valid: true}
}

func optionalTime(at time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: at, Valid: !at.IsZero()}
}

// ExternalTraces lists a page of traces.
func (s *Store) ExternalTraces(ctx context.Context, accountID string, f ExternalTraceFilter) ([]ExternalTrace, error) {
	params := sqlc.ListAgentTracesParams{AccountID: accountID, Agent: f.Agent, Conversation: f.Conversation, Tool: f.Tool, Model: f.Model,
		MinCostMicros: f.MinCostMillicents * estimate.MicrosPerMillicent, MinDurationMs: f.MinDuration.Milliseconds(), ScoreName: f.Score,
		TextPattern: textPattern(f.Text), RetentionDays: api.AgentRunContentRetentionDays, MaxRows: int32(f.Limit),
		Failed: optionalBool(f.Failed), Looped: optionalBool(f.Looped), Since: optionalTime(f.Since), Until: optionalTime(f.Until)}
	if f.Before != "" {
		params.Before = intake.UUID(f.Before)
	}
	if f.ScoreBelow != nil {
		params.ScoreBelow = pgtype.Float8{Float64: *f.ScoreBelow, Valid: true}
	}
	var rows []sqlc.ListAgentTracesRow
	err := s.searching(ctx, func(tx pgx.Tx) (err error) {
		rows, err = s.q.ListAgentTraces(ctx, tx, params)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("list traces: %w", err)
	}
	out := make([]ExternalTrace, 0, len(rows))
	for _, row := range rows {
		out = append(out, externalTrace(row))
	}
	return out, nil
}

func externalTrace(row sqlc.ListAgentTracesRow) ExternalTrace {
	return ExternalTrace{ID: strings.ReplaceAll(row.TraceID, "-", ""), Agent: row.Agent, Name: row.Name, Conversation: row.Conversation, Failed: row.Failed,
		StartedAt: row.StartedAt.Time, EndedAt: row.EndedAt.Time, Spans: int(row.Spans), ModelCalls: int(row.ModelCalls), ToolCalls: int(row.ToolCalls),
		Errors: int(row.Errors), InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CostMicros: row.CostMicros, UnpricedCalls: int(row.UnpricedCalls),
		Loop: ExternalLoop{Tool: row.LoopTool, Repeats: int(row.LoopRepeats), Calls: int(row.LoopCalls)}}
}

// ExternalTrace reads one trace and its spans, by start.
func (s *Store) ExternalTrace(ctx context.Context, accountID, traceID string) (ExternalTrace, []ExternalSpan, error) {
	row, err := s.q.GetAgentTrace(ctx, s.pool, sqlc.GetAgentTraceParams{AccountID: accountID, TraceID: intake.UUID(traceID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return ExternalTrace{}, nil, ErrNotFound
	}
	if err != nil {
		return ExternalTrace{}, nil, fmt.Errorf("read trace: %w", err)
	}
	rows, err := s.q.ListAgentTraceSpans(ctx, s.pool, sqlc.ListAgentTraceSpansParams{AccountID: accountID, TraceID: intake.UUID(traceID),
		RetentionDays: api.AgentRunContentRetentionDays})
	if err != nil {
		return ExternalTrace{}, nil, fmt.Errorf("read trace spans: %w", err)
	}
	spans := make([]ExternalSpan, 0, len(rows))
	for _, r := range rows {
		var cost *int64
		if r.CostMicros.Valid {
			cost = &r.CostMicros.Int64
		}
		spans = append(spans, ExternalSpan{HasContent: r.HasContent, CostMicros: cost, Span: intake.Span{TraceID: traceID, ID: r.SpanID, ParentID: r.ParentID, Name: r.Name, Kind: r.Kind,
			Agent: r.Agent, Provider: r.Provider, Model: r.Model, Tool: r.Tool, Failed: r.Failed, ErrorType: r.ErrorType, Start: r.StartedAt.Time, End: r.EndedAt.Time,
			InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CachedTokens: r.CachedTokens}})
	}
	return externalTrace(sqlc.ListAgentTracesRow(row)), spans, nil
}

// ExternalSpanContent is what a span read and wrote.
type ExternalSpanContent struct {
	Input, Output                   string
	InputTruncated, OutputTruncated bool
	Error                           string
	RecordedAt                      time.Time
}

// ExternalSpanContent reads a span's text while it is kept.
func (s *Store) ExternalSpanContent(ctx context.Context, accountID, traceID, spanID string) (ExternalSpanContent, error) {
	row, err := s.q.GetAgentTraceSpanContent(ctx, s.pool, sqlc.GetAgentTraceSpanContentParams{AccountID: accountID, TraceID: intake.UUID(traceID), SpanID: spanID,
		RetentionDays: api.AgentRunContentRetentionDays})
	if errors.Is(err, pgx.ErrNoRows) {
		return ExternalSpanContent{}, ErrNotFound
	}
	if err != nil {
		return ExternalSpanContent{}, fmt.Errorf("read span content: %w", err)
	}
	return ExternalSpanContent{Input: row.Input, InputTruncated: row.InputTruncated, Output: row.Output, OutputTruncated: row.OutputTruncated,
		Error: row.Error, RecordedAt: row.CreatedAt.Time}, nil
}

// DeleteExternalTrace deletes a trace with its spans and text.
func (s *Store) DeleteExternalTrace(ctx context.Context, accountID, traceID string) error {
	n, err := s.q.DeleteAgentTrace(ctx, s.pool, sqlc.DeleteAgentTraceParams{AccountID: accountID, TraceID: intake.UUID(traceID)})
	if err != nil {
		return fmt.Errorf("delete trace: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExternalTraceStats sums an account's latest api.AgentStatsRunsMax traces
// since a time, by agent; an agent that is given is the only one.
func (s *Store) ExternalTraceStats(ctx context.Context, accountID, agent string, since time.Time) ([]api.AgentTraceStats, error) {
	rows, err := s.q.AgentTraceStats(ctx, s.pool, sqlc.AgentTraceStatsParams{AccountID: accountID, Agent: agent, Since: pgTime(since),
		MaxTraces: int32(api.AgentStatsRunsMax), MaxRows: api.AgentListPageMax})
	if err != nil {
		return nil, fmt.Errorf("sum traces: %w", err)
	}
	scores, err := s.q.AgentTraceScoreStats(ctx, s.pool, sqlc.AgentTraceScoreStatsParams{AccountID: accountID, Agent: agent, Since: pgTime(since),
		MaxTraces: int32(api.AgentStatsRunsMax), MaxRows: api.AgentStatsScoresMax})
	if err != nil {
		return nil, fmt.Errorf("average trace scores: %w", err)
	}
	byAgent := map[string][]api.AgentTraceScoreStats{}
	for _, r := range scores {
		byAgent[r.Agent] = append(byAgent[r.Agent], api.AgentTraceScoreStats{Name: r.Name, Traces: int(r.Traces), Average: r.Average})
	}
	out := make([]api.AgentTraceStats, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.AgentTraceStats{Agent: r.Agent, Traces: int(r.Traces), Failed: int(r.Failed), ModelCalls: r.ModelCalls, ToolCalls: r.ToolCalls,
			Errors: r.Errors, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, P50MS: r.P50Ms, P95MS: r.P95Ms,
			EstimatedCostMillicents: estimate.Millicents(r.CostMicros), UnpricedModelCalls: r.UnpricedCalls, Loops: int(r.Loops), Scores: byAgent[r.Agent]})
	}
	return out, nil
}

// pruneExternalTraces deletes one batch of expired text and of traces.
func (s *Store) pruneExternalTraces(ctx context.Context, tx pgx.Tx, plans []string, days []int32) (int64, error) {
	texts, err := s.q.PruneAgentTraceSpanContents(ctx, tx, sqlc.PruneAgentTraceSpanContentsParams{
		RetentionDays: api.AgentRunContentRetentionDays, MaxRows: api.AgentRunContentPruneBatch})
	if err != nil {
		return 0, err
	}
	traces, err := s.q.PruneAgentTraces(ctx, tx, sqlc.PruneAgentTracesParams{RetentionDays: days, Plans: plans, MaxRows: api.AgentTracePruneBatch})
	return texts + traces, err
}
