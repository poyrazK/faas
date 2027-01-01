// adr: 20261228150000
package state

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentTraceWindow picks the outside traces an alert rule reads (amendment 1).
// AgentName and ScoreName are optional. At most Limit traces are named.
type AgentTraceWindow struct {
	AccountID, AppID     string
	AgentName, ScoreName string
	Since, Until         time.Time
	Limit                int
}

// AgentTraceObservation is what an agent_trace_* metric found: its value, how
// many traces it is of, and some of those.
type AgentTraceObservation struct {
	Value  float64
	Traces int
	Named  []ObservedAgentTrace
}

// ObservedAgentTrace is one trace of an AgentTraceObservation. Only what the
// metric is about is set: Errors, the loop, CostMicros or Value.
type ObservedAgentTrace struct {
	TraceID, AgentName string
	At                 time.Time
	Errors             int
	Tool               string
	Repeats, Calls     int
	CostMicros         int64
	Value              float64
}

// AgentTraceAlertStore reads the traces of agents that run outside Gregale
// for their alert metrics. It is optional, as AgentAlertStore.
type AgentTraceAlertStore interface {
	// AgentTraceAlertAllowed reports whether an app's rules may watch them.
	AgentTraceAlertAllowed(ctx context.Context, appID string) (bool, error)
	// ObserveAgentTraces reads one metric. The value of a cost is in millionths
	// of a millicent.
	ObserveAgentTraces(ctx context.Context, metric AlertMetric, w AgentTraceWindow) (AgentTraceObservation, error)
}

var _ AgentTraceAlertStore = (*PgStore)(nil)

// AgentTraceAlertAllowed runs the sqlc AgentTraceAlertAllowed query.
func (s *PgStore) AgentTraceAlertAllowed(ctx context.Context, appID string) (bool, error) {
	allowed, err := sqlc.New().AgentTraceAlertAllowed(ctx, s.pool, mustPgUUID(appID))
	if err != nil {
		return false, fmt.Errorf("state: check trace alert app: %w", err)
	}
	return allowed, nil
}

// ObserveAgentTraces runs the metric's sqlc query.
func (s *PgStore) ObserveAgentTraces(ctx context.Context, metric AlertMetric, w AgentTraceWindow) (AgentTraceObservation, error) {
	var out AgentTraceObservation
	var err error
	switch metric {
	case AlertMetricAgentTraceFailures:
		err = s.agentTraceFailures(ctx, w, &out)
	case AlertMetricAgentTraceLoops:
		err = s.agentTraceLoops(ctx, w, &out)
	case AlertMetricAgentTraceCost:
		err = s.agentTraceCosts(ctx, w, &out)
	case AlertMetricAgentTraceScore:
		err = s.agentTraceScores(ctx, w, &out)
	default:
		err = fmt.Errorf("unknown metric %q", metric)
	}
	if err != nil {
		return AgentTraceObservation{}, fmt.Errorf("state: observe agent traces: %w", err)
	}
	return out, nil
}

func (s *PgStore) agentTraceFailures(ctx context.Context, w AgentTraceWindow, out *AgentTraceObservation) error {
	rows, err := sqlc.New().AgentTraceFailures(ctx, s.pool, sqlc.AgentTraceFailuresParams{AccountID: mustPgUUID(w.AccountID), AgentName: optionalAgentName(w.AgentName),
		Since: pgTimestamptzUTC(w.Since), Until: pgTimestamptzUTC(w.Until), RowLimit: int32(w.Limit)})
	for _, r := range rows {
		out.Value, out.Traces = float64(r.Total), int(r.Total)
		out.Named = append(out.Named, ObservedAgentTrace{TraceID: otelTraceID(r.TraceID), AgentName: r.AgentName, At: r.FailedAt.Time, Errors: int(r.Errors)})
	}
	return err
}

func (s *PgStore) agentTraceLoops(ctx context.Context, w AgentTraceWindow, out *AgentTraceObservation) error {
	rows, err := sqlc.New().AgentTraceLoops(ctx, s.pool, sqlc.AgentTraceLoopsParams{AccountID: mustPgUUID(w.AccountID), AgentName: optionalAgentName(w.AgentName),
		Since: pgTimestamptzUTC(w.Since), Until: pgTimestamptzUTC(w.Until), RowLimit: int32(w.Limit)})
	for _, r := range rows {
		out.Value, out.Traces = float64(r.Total), int(r.Total)
		out.Named = append(out.Named, ObservedAgentTrace{TraceID: otelTraceID(r.TraceID), AgentName: r.AgentName, At: r.LoopAt.Time, Tool: r.Tool,
			Repeats: int(r.Repeats), Calls: int(r.Calls)})
	}
	return err
}

func (s *PgStore) agentTraceCosts(ctx context.Context, w AgentTraceWindow, out *AgentTraceObservation) error {
	rows, err := sqlc.New().AgentTraceCosts(ctx, s.pool, sqlc.AgentTraceCostsParams{AccountID: mustPgUUID(w.AccountID), AgentName: optionalAgentName(w.AgentName),
		Since: pgTimestamptzUTC(w.Since), Until: pgTimestamptzUTC(w.Until), RowLimit: int32(w.Limit)})
	for _, r := range rows {
		out.Value = float64(r.TotalMicros)
		out.Named = append(out.Named, ObservedAgentTrace{TraceID: otelTraceID(r.TraceID), AgentName: r.AgentName, CostMicros: r.CostMicros})
	}
	return err
}

func (s *PgStore) agentTraceScores(ctx context.Context, w AgentTraceWindow, out *AgentTraceObservation) error {
	rows, err := sqlc.New().AgentTraceScoreAverage(ctx, s.pool, sqlc.AgentTraceScoreAverageParams{AccountID: mustPgUUID(w.AccountID), AgentName: optionalAgentName(w.AgentName),
		ScoreName: optionalAgentName(w.ScoreName), Since: pgTimestamptzUTC(w.Since), Until: pgTimestamptzUTC(w.Until), RowLimit: int32(w.Limit)})
	for _, r := range rows {
		out.Value, out.Traces = r.Average, int(r.Traces)
		out.Named = append(out.Named, ObservedAgentTrace{TraceID: otelTraceID(r.TraceID), AgentName: r.AgentName, Value: r.Value})
	}
	return err
}

// otelTraceID writes a stored trace ID as OpenTelemetry does.
func otelTraceID(id pgtype.UUID) string { return strings.ReplaceAll(pgUUIDString(id), "-", "") }
