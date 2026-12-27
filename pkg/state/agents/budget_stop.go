package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// explainGatewayStop names what had the gateway refuse the run's model calls
// as the reason it did not succeed: a loop (ADR-20261222121500 amendment 5),
// or the spend cap, when it refused the latest call (ADR-20261224190100). A
// harness reports that only as a failed request, a missing result or a
// timeout. The state does not change, and neither does an outcome the
// platform caused.
func (s *Store) explainGatewayStop(ctx context.Context, tx pgx.Tx, runID string, f *Finish) error {
	switch {
	case f.State != StateFailed && f.State != StateTimedOut:
		return nil
	case f.OutcomeCode != "" && f.OutcomeCode != api.AgentOutcomeResultSchema && f.OutcomeCode != agentrunproto.FailureInvalidResult:
		return nil
	}
	loop, err := s.q.AgentRunLoopStop(ctx, tx, runID)
	if err == nil {
		f.OutcomeCode = api.AgentOutcomeLoopStopped
		f.OutcomeMessage = fmt.Sprintf("the run made the same tool calls %d times in a row with the same results, the last one to %s, and its version's loop_limit stopped it.",
			loop.Repeats, loop.Tool)
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read the run's loops: %w", err)
	}
	return s.explainBudgetStop(ctx, tx, runID, f)
}

func (s *Store) explainBudgetStop(ctx context.Context, tx pgx.Tx, runID string, f *Finish) error {
	stop, err := s.q.AgentRunBudgetStop(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's budget: %w", err)
	}
	f.OutcomeCode = api.AgentOutcomeBudgetExhausted
	f.OutcomeMessage = fmt.Sprintf("the run's last model call did not fit its $%s spend cap ($%s spent). ",
		agentharness.FormatUSD(stop.BudgetMillicents), agentharness.FormatUSD(stop.SpentMillicents))
	if f.Workspace != nil && f.Workspace.SHA256 != "" {
		f.OutcomeMessage += "Its workspace is kept: start a run with continue_from and a larger ai_budget_millicents to go on from there."
	} else {
		f.OutcomeMessage += "Run it again with a larger ai_budget_millicents, or raise the agent's budget."
	}
	return nil
}
