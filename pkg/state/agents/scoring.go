// adr: 20261222121500
package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ScoringStatus is what the automatic scoring of an agent did (amendment 8).
type ScoringStatus struct {
	Agent           string
	Version         int
	Settings        *api.AgentScoring
	SpentMillicents int64
	GradedToday     int
	Runs            []api.AgentGradingCount
	Check           api.AgentGradeCheck
}

// Scoring reads an agent's scoring: the settings of its latest version, this
// month's spend, and the runs queued in the last AgentScoringStatusDays.
func (s *Store) Scoring(ctx context.Context, accountID, name string) (ScoringStatus, error) {
	agent, version, err := s.Agent(ctx, accountID, name)
	if err != nil {
		return ScoringStatus{}, err
	}
	out := ScoringStatus{Agent: agent.Name, Version: version.Version, Settings: version.Scoring, Runs: []api.AgentGradingCount{}}
	used, err := s.q.AgentScoringSpend(ctx, s.pool, sqlc.AgentScoringSpendParams{AgentID: agent.ID, AccountID: accountID})
	if err != nil {
		return ScoringStatus{}, fmt.Errorf("read scoring spend: %w", err)
	}
	out.SpentMillicents, out.GradedToday = used.SpentMillicents, int(used.AccountGradedToday)
	rows, err := s.q.AgentGradingOutcomes(ctx, s.pool, sqlc.AgentGradingOutcomesParams{AgentID: agent.ID,
		Since: pgtype.Timestamptz{Time: time.Now().AddDate(0, 0, -api.AgentScoringStatusDays), Valid: true}})
	if err != nil {
		return ScoringStatus{}, fmt.Errorf("count gradings: %w", err)
	}
	for _, row := range rows {
		out.Runs = append(out.Runs, api.AgentGradingCount{State: row.State, Reason: row.Reason, Runs: int(row.Runs), LastAt: row.LastAt.Time})
	}
	if version.Scoring == nil {
		return out, nil
	}
	if out.Check, err = s.gradeCheck(ctx, accountID, agent.ID, version.Version); err != nil {
		return ScoringStatus{}, err
	}
	return out, nil
}
