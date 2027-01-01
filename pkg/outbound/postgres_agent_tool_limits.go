package outbound

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// ToolLimitReached reads what the run has used of the tool
// (ADR-20261228090000).
func (a *PostgresAgentRuns) ToolLimitReached(ctx context.Context, run AgentRunIdentity, use ToolUse) (bool, error) {
	calls, amount := 0, "0"
	err := a.pool.QueryRow(ctx, `
		SELECT calls, amount::text FROM agent_run_tool_usage
		 WHERE run_id = $1::uuid AND account_id = $2::uuid AND tool = $3`, run.RunID, run.AccountID, use.Tool).Scan(&calls, &amount)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read agent run tool usage: %w", err)
	}
	return agenttools.OverLimit(use.Limit, calls, amount, use.Amount), nil
}

var errCallNotCounted = errors.New("the call was not counted")

// ReserveLimitedToolCall adds the call to the tool's usage and the run's
// budget in one transaction. The usage row serializes the run's calls of the
// tool; every caller locks it before the run's summary row.
func (a *PostgresAgentRuns) ReserveLimitedToolCall(ctx context.Context, run AgentRunIdentity, budget int, readsOnly bool, use ToolUse) (ReservedCall, error) {
	out := CallReserved
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		var calls int
		var amount string
		// The counts before this call: the row is locked until the end.
		err := tx.QueryRow(ctx, `
			INSERT INTO agent_run_tool_usage AS u (run_id, account_id, tool, calls, amount)
			SELECT live.id, live.account_id, $4, 1, $5::numeric FROM (`+lockLiveRun+`) live
			ON CONFLICT (run_id, tool) DO UPDATE SET calls = u.calls + 1, amount = u.amount + excluded.amount
			RETURNING calls - 1, (amount - $5::numeric)::text`,
			run.RunID, run.AccountID, run.LeaseToken, use.Tool, use.Amount).Scan(&calls, &amount)
		if errors.Is(err, pgx.ErrNoRows) {
			return errAgentRunNotRunning
		}
		if err != nil {
			return err
		}
		if agenttools.OverLimit(use.Limit, calls, amount, use.Amount) &&
			(!use.Approved || use.Limit.EffectiveOver() != api.AgentCapabilityApprove) {
			out = CallOverLimit
			return errCallNotCounted
		}
		counted, err := reserveToolCall(ctx, tx, run, budget, readsOnly)
		if err != nil {
			return err
		}
		if !counted {
			out = CallOverBudget
			return errCallNotCounted
		}
		return nil
	})
	if err != nil && !errors.Is(err, errCallNotCounted) {
		return CallReserved, fmt.Errorf("reserve limited agent run tool call: %w", err)
	}
	return out, nil
}

var _ AgentToolLimitStore = (*PostgresAgentRuns)(nil)
