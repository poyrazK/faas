// adr: 20261222121500
package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Statistics by day (amendment 9), of an agent's runs and of an outside
// agent's traces. Both read the latest api.AgentStatsDailyRunsMax.

// DailyStats sums an agent's finished runs by UTC day, from the day of since.
func (s *Store) DailyStats(ctx context.Context, accountID, name string, since time.Time) ([]api.AgentDayStats, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	from := pgTime(startOfDay(since))
	var rows []sqlc.AgentStatsByDayRow
	var scores []sqlc.AgentStatsScoresByDayRow
	err = s.searching(ctx, func(tx pgx.Tx) (err error) {
		rows, err = s.q.AgentStatsByDay(ctx, tx, sqlc.AgentStatsByDayParams{AccountID: accountID, AgentID: agent.ID, Since: from,
			MaxRuns: int32(api.AgentStatsDailyRunsMax), JudgingOutcomes: api.AgentRunJudgingOutcomes()})
		if err != nil {
			return fmt.Errorf("read agent stats by day: %w", err)
		}
		scores, err = s.q.AgentStatsScoresByDay(ctx, tx, sqlc.AgentStatsScoresByDayParams{AccountID: accountID, AgentID: agent.ID, Since: from, MaxRuns: int32(api.AgentStatsDailyRunsMax)})
		if err != nil {
			return fmt.Errorf("read agent scores by day: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	days := make([]api.AgentDayStats, 0, len(rows))
	for _, r := range rows {
		days = append(days, api.AgentDayStats{Day: dayText(r.Day), Runs: int(r.Runs), Succeeded: int(r.Succeeded), Failed: int(r.Failed), Looped: int(r.Looped),
			CostMillicents: r.SpentMillicents, ModelCalls: r.ModelCalls, P50MS: r.P50Ms, P95MS: r.P95Ms})
	}
	for _, r := range scores {
		addDayScore(days, dayText(r.Day), r.Name, int(r.Runs), r.Average)
	}
	return wholeDays(days), nil
}

// ExternalDailyStats is DailyStats for the traces of an outside agent, by the
// day they were first seen. Costs are estimates.
func (s *Store) ExternalDailyStats(ctx context.Context, accountID, agent string, since time.Time) ([]api.AgentDayStats, error) {
	from := pgTime(startOfDay(since))
	var rows []sqlc.AgentTraceStatsByDayRow
	var scores []sqlc.AgentTraceScoresByDayRow
	err := s.searching(ctx, func(tx pgx.Tx) (err error) {
		rows, err = s.q.AgentTraceStatsByDay(ctx, tx, sqlc.AgentTraceStatsByDayParams{AccountID: accountID, Agent: agent, Since: from, MaxTraces: int32(api.AgentStatsDailyRunsMax)})
		if err != nil {
			return fmt.Errorf("sum traces by day: %w", err)
		}
		scores, err = s.q.AgentTraceScoresByDay(ctx, tx, sqlc.AgentTraceScoresByDayParams{AccountID: accountID, Agent: agent, Since: from, MaxTraces: int32(api.AgentStatsDailyRunsMax)})
		if err != nil {
			return fmt.Errorf("average trace scores by day: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	days := make([]api.AgentDayStats, 0, len(rows))
	for _, r := range rows {
		days = append(days, api.AgentDayStats{Day: dayText(r.Day), Runs: int(r.Traces), Succeeded: int(r.Traces - r.Failed), Failed: int(r.Failed), Looped: int(r.Loops),
			CostMillicents: estimate.Millicents(r.CostMicros), ModelCalls: r.ModelCalls, P50MS: r.P50Ms, P95MS: r.P95Ms})
	}
	for _, r := range scores {
		addDayScore(days, dayText(r.Day), r.Name, int(r.Traces), r.Average)
	}
	return wholeDays(days), nil
}

func startOfDay(at time.Time) time.Time { return at.UTC().Truncate(24 * time.Hour) }

func dayText(d pgtype.Date) string { return d.Time.Format(time.DateOnly) }

func addDayScore(days []api.AgentDayStats, day, name string, runs int, average float64) {
	for i := range days {
		if days[i].Day == day && len(days[i].Scores) < api.AgentStatsDailyScoresMax {
			days[i].Scores = append(days[i].Scores, api.AgentDayScore{Name: name, Runs: runs, Average: average})
			return
		}
	}
}

// wholeDays drops the oldest day when the bound on runs may have cut it, so
// that a chart does not start with a false drop.
func wholeDays(days []api.AgentDayStats) []api.AgentDayStats {
	total := 0
	for _, d := range days {
		total += d.Runs
	}
	if total >= api.AgentStatsDailyRunsMax && len(days) > 1 {
		return days[1:]
	}
	return days
}

// GradingIntegration finds an enabled AI integration of the account by its ID
// or name. ErrNotFound: there is none.
func (s *Store) GradingIntegration(ctx context.Context, accountID, nameOrID string) (string, error) {
	ids, err := s.q.GetGradingIntegration(ctx, s.pool, sqlc.GetGradingIntegrationParams{AccountID: accountID, NameOrID: nameOrID})
	if err != nil {
		return "", fmt.Errorf("find grading integration: %w", err)
	}
	if len(ids) != 1 {
		return "", ErrNotFound
	}
	return ids[0], nil
}
