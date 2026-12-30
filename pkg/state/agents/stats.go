package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Stats summarizes an active agent's runs that finished since a time
// (ADR-20261222121500 amendment 3).
func (s *Store) Stats(ctx context.Context, accountID, name string, since time.Time) (api.AgentStats, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentStats{}, err
	}
	from := pgtype.Timestamptz{Time: since, Valid: true}
	versions, err := s.q.AgentStatsByVersion(ctx, s.pool, sqlc.AgentStatsByVersionParams{AccountID: accountID, AgentID: agent.ID, Since: from,
		MaxRuns: int32(api.AgentStatsRunsMax), JudgingOutcomes: api.AgentRunJudgingOutcomes()})
	if err != nil {
		return api.AgentStats{}, fmt.Errorf("read agent stats: %w", err)
	}
	tools, err := s.q.AgentStatsTools(ctx, s.pool, sqlc.AgentStatsToolsParams{AccountID: accountID, AgentID: agent.ID, Since: from,
		MaxRuns: int32(api.AgentStatsToolRunsMax), MaxEvents: int32(api.AgentStatsToolRunEventsMax), MaxRows: int32(api.AgentStatsToolsMax)})
	if err != nil {
		return api.AgentStats{}, fmt.Errorf("read agent tool stats: %w", err)
	}
	scores, err := s.q.AgentStatsScores(ctx, s.pool, sqlc.AgentStatsScoresParams{AccountID: accountID, AgentID: agent.ID, Since: from,
		MaxRuns: int32(api.AgentStatsRunsMax), MaxRows: int32(api.AgentStatsScoresMax)})
	if err != nil {
		return api.AgentStats{}, fmt.Errorf("read agent score stats: %w", err)
	}
	presets, err := s.q.AgentStatsPresets(ctx, s.pool, sqlc.AgentStatsPresetsParams{AccountID: accountID, AgentID: agent.ID, Since: from,
		MaxRuns: int32(api.AgentStatsRunsMax), JudgingOutcomes: api.AgentRunJudgingOutcomes()})
	if err != nil {
		return api.AgentStats{}, fmt.Errorf("read agent preset stats: %w", err)
	}
	out := api.AgentStats{Agent: name, Since: since, Versions: make([]api.AgentVersionStats, 0, len(versions)), Tools: make([]api.AgentToolStats, 0, len(tools))}
	for _, v := range versions {
		out.Versions = append(out.Versions, api.AgentVersionStats{Version: int(v.AgentVersion), Runs: int(v.Runs), Succeeded: int(v.Succeeded), Failed: int(v.Failed),
			ModelSpendMillicents: v.SpentMillicents, ModelCalls: v.ModelCalls, P50MS: v.P50Ms, P95MS: v.P95Ms, Looped: int(v.Looped)})
		out.Runs += int(v.Runs)
	}
	for _, p := range presets {
		out.Presets = append(out.Presets, api.AgentPresetStats{Preset: p.Preset, Runs: int(p.Runs), Tries: int(p.Tries), Passed: int(p.Passed),
			Failed: int(p.Failed), Won: int(p.Won), ModelSpendMillicents: p.SpentMillicents, P50MS: p.P50Ms})
	}
	for _, score := range scores {
		out.Scores = append(out.Scores, api.AgentScoreStats{Version: int(score.AgentVersion), Name: score.Name, Runs: int(score.Runs), Average: score.Average})
	}
	out.ToolRuns = min(out.Runs, api.AgentStatsToolRunsMax)
	for _, t := range tools {
		where := api.AgentToolGregale
		if t.Harness {
			where = api.AgentToolHarness
		}
		out.Tools = append(out.Tools, api.AgentToolStats{Name: t.Name, Where: where, Calls: int(t.Calls), Failed: int(t.Failed)})
	}
	return out, nil
}
