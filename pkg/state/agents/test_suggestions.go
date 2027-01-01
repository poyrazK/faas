// adr: 20261223120000
package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// TestSuggestions finds the runs of an agent that finished since a time, went
// badly and could each be a test case.
func (s *Store) TestSuggestions(ctx context.Context, accountID, name string, since time.Time, scoreBelow float64) (api.AgentTestSuggestions, error) {
	agent, err := s.activeAgent(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentTestSuggestions{}, err
	}
	// One row more, for those that cannot be a test case.
	rows, err := s.q.AgentTestSuggestions(ctx, s.pool, sqlc.AgentTestSuggestionsParams{AccountID: accountID, AgentID: agent.ID, Since: pgTime(since), ScoreBelow: scoreBelow,
		MaxRuns: int32(api.AgentStatsRunsMax), JudgingOutcomes: api.AgentRunJudgingOutcomes(), PreviewChars: api.AgentTestSuggestionPreviewChars, MaxRows: api.AgentTestSuggestionsMax + 1})
	if err != nil {
		return api.AgentTestSuggestions{}, fmt.Errorf("find runs for tests: %w", err)
	}
	out := api.AgentTestSuggestions{Agent: name, Since: since, Items: []api.AgentTestSuggestion{}}
	for _, r := range rows {
		if !r.Testable {
			out.NotTestable = int(r.SimilarRuns)
			continue
		}
		if len(out.Items) < api.AgentTestSuggestionsMax {
			out.Items = append(out.Items, testSuggestion(r))
		}
	}
	return out, nil
}

func testSuggestion(r sqlc.AgentTestSuggestionsRow) api.AgentTestSuggestion {
	out := api.AgentTestSuggestion{RunID: r.ID, Version: int(r.AgentVersion), State: r.State, Outcome: r.OutcomeCode, FinishedAt: r.FinishedAt.Time,
		LoopTool: r.LoopTool, Runs: int(r.SimilarRuns), Inputs: r.InputsPreview}
	if r.Failed {
		out.Reasons = append(out.Reasons, api.AgentTestSuggestionFailed)
	}
	if r.LoopTool != "" {
		out.Reasons = append(out.Reasons, api.AgentTestSuggestionLooped)
	}
	if r.ScoreName != "" {
		out.Reasons = append(out.Reasons, api.AgentTestSuggestionLowScore)
		out.Score = &api.AgentTestSuggestionScore{Name: r.ScoreName, Value: r.ScoreValue}
	}
	return out
}
