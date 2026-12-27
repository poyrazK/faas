package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// explainBudgetStop names the spend cap as the reason a run did not succeed,
// when the gateway refused its latest model call (ADR-20261224190100). A
// harness reports that only as a failed request, a missing result or a
// timeout. The state does not change, and neither does an outcome the
// platform caused.
func (s *Store) explainBudgetStop(ctx context.Context, tx pgx.Tx, runID string, f *Finish) error {
	switch {
	case f.State != StateFailed && f.State != StateTimedOut:
		return nil
	case f.OutcomeCode != "" && f.OutcomeCode != api.AgentOutcomeResultSchema && f.OutcomeCode != agentrunproto.FailureInvalidResult:
		return nil
	}
	stop, err := s.q.AgentRunBudgetStop(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's budget: %w", err)
	}
	f.OutcomeCode = api.AgentOutcomeBudgetExhausted
	missionStopped, err := s.q.AgentRunMissionStopped(ctx, tx, sqlc.AgentRunMissionStoppedParams{RunID: runID, AccountID: stop.AccountID})
	if err != nil {
		return fmt.Errorf("read the run's mission: %w", err)
	}
	if missionStopped {
		f.OutcomeMessage = fmt.Sprintf("the mission this run works for reached its budget, so the run's last model call was refused ($%s spent by this run). "+
			"Raise the mission's budget to go on.", agentharness.FormatUSD(stop.SpentMillicents))
		return nil
	}
	f.OutcomeMessage = fmt.Sprintf("the run's last model call did not fit its $%s spend cap ($%s spent). ",
		agentharness.FormatUSD(stop.BudgetMillicents), agentharness.FormatUSD(stop.SpentMillicents))
	if f.Workspace != nil && f.Workspace.SHA256 != "" {
		f.OutcomeMessage += "Its workspace is kept: start a run with continue_from and a larger ai_budget_millicents to go on from there."
	} else {
		f.OutcomeMessage += "Run it again with a larger ai_budget_millicents, or raise the agent's budget."
	}
	return nil
}
