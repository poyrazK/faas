package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// explainBudgetStop names the spend cap or the mission as the reason a run did not succeed,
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
	if stop.MissionRefusal != "" {
		f.OutcomeCode, f.OutcomeMessage = missionStopOutcome(stop.MissionRefusal, stop.SpentMillicents)
		return nil
	}
	if stop.SharedBudgetMillicents > 0 &&
		stop.SharedBudgetMillicents-stop.SharedSpentMillicents < stop.BudgetMillicents-stop.SpentMillicents {
		// The fan-out's budget left less than the run's own cap.
		f.OutcomeMessage = fmt.Sprintf("the run's last model call did not fit the $%s that the fan-out's runs share ($%s spent). "+
			"Start the fan-out again with a larger fanout.ai_budget_millicents.",
			agentharness.FormatUSD(stop.SharedBudgetMillicents), agentharness.FormatUSD(stop.SharedSpentMillicents))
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

// missionStopOutcome explains a run whose latest model call a mission refused.
func missionStopOutcome(refusal string, spentMillicents int64) (code, message string) {
	refusal, byTag := strings.CutPrefix(refusal, api.AgentRunTaggedRefusalPrefix)
	mission := "the mission this run works for"
	if byTag {
		mission = "the mission named in the call's tag"
	}
	spent := "$" + agentharness.FormatUSD(spentMillicents) + " spent by this run"
	if refusal == api.CodeAgentMissionClosed {
		return api.AgentOutcomeMissionClosed, fmt.Sprintf("%s has ended, so the run's last model call was refused (%s).", mission, spent)
	}
	return api.AgentOutcomeBudgetExhausted, fmt.Sprintf("%s reached its budget, so the run's last model call was refused (%s). Raise the mission's budget to go on.", mission, spent)
}
