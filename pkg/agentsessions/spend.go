package agentsessions

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// A failed, dead or cancelled turn has no receipt. Its model spend is still
// in the workflow journal: every settled agent turn step records its usage.
// Count it conservatively so a metered session can keep admitting turns.
// Any model step that did not settle may have spent an unknown amount, so
// the turn stays unaccounted and the session stops admitting paid work.
//
// Tool calls count every call a settled model turn asked for, which bounds
// the SDK's reservations. Sandbox jobs count every tool that started; each
// started tool came from one of those calls.
const journalSpendSQL = `SELECT
 count(*) FILTER (WHERE step_name ~ '^agent[.][A-Za-z0-9_-]+[.]turn[.][0-9]+$' AND status<>'succeeded'),
 coalesce(sum(CASE WHEN jsonb_typeof(output->'tool_calls')='array' THEN jsonb_array_length(output->'tool_calls') ELSE 0 END)
  FILTER (WHERE step_name ~ '^agent[.][A-Za-z0-9_-]+[.]turn[.][0-9]+$' AND status='succeeded'),0),
 count(*) FILTER (WHERE step_name ~ '^agent[.][A-Za-z0-9_-]+[.]tool[.][0-9]+[.][0-9]+([.]submit)?$'),
 coalesce(jsonb_agg(output->'usage') FILTER (WHERE step_name ~ '^agent[.][A-Za-z0-9_-]+[.]turn[.][0-9]+$'
  AND status='succeeded' AND jsonb_typeof(output)='object'),'[]'::jsonb),
 coalesce(jsonb_agg(output->'limits'->'pricing') FILTER (WHERE step_name ~ '^agent[.][A-Za-z0-9_-]+[.]budget[.]start$'),'[]'::jsonb)
 FROM workflow_steps WHERE run_id=$1`

type stepUsage struct {
	Input  *int64 `json:"input_tokens"`
	Output *int64 `json:"output_tokens"`
}

type pricing struct {
	Input  *float64 `json:"inputUSDPerMillionTokens"`
	Output *float64 `json:"outputUSDPerMillionTokens"`
}

type journalTally struct {
	unsettled, calls, started int64
	usage, prices             []byte
}

func journalSpend(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, run string) (journalTally, error) {
	var j journalTally
	err := q.QueryRow(ctx, journalSpendSQL, run).Scan(&j.unsettled, &j.calls, &j.started, &j.usage, &j.prices)
	if err != nil {
		return j, fmt.Errorf("read journal spend for run %s: %w", run, err)
	}
	return j, nil
}

// spent returns nil when the journal cannot account for the turn under
// this session's limits.
func (j journalTally) spent(b Limits) *Usage {
	if j.unsettled > 0 || j.calls < 0 || j.calls > 1e6 || j.started < 0 || j.started > j.calls {
		return nil
	}
	var usage []*stepUsage
	var prices []*pricing
	if json.Unmarshal(j.usage, &usage) != nil || json.Unmarshal(j.prices, &prices) != nil || len(prices) > 1 {
		return nil
	}
	var in, out int64
	for _, u := range usage {
		if u == nil || u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 || *u.Input > 1e12 || *u.Output > 1e12 {
			if b.MaxTokens > 0 || b.MaxCostUSD > 0 {
				return nil
			}
			continue
		}
		in += *u.Input
		out += *u.Output
	}
	spent := &Usage{Tokens: in + out, ToolCalls: j.calls, SandboxJobs: j.started}
	if in+out > 0 && b.MaxCostUSD > 0 {
		if len(prices) == 0 || prices[0] == nil || prices[0].Input == nil || prices[0].Output == nil {
			return nil
		}
		p := prices[0]
		cost := (float64(in)**p.Input + float64(out)**p.Output) / 1e6
		if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 || cost > 1e12 {
			return nil
		}
		spent.EstimatedCostUSD = cost
	}
	return spent
}
