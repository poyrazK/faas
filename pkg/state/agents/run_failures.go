package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Failed runs grouped by rule (ADR-20261224201600 §1): how the run ended
// and the last tool call that went wrong. Groups are read from the runs and
// their timelines, so nothing is stored and no recorded content is needed.

// RunFailureGroup is the runs that failed the same way.
type RunFailureGroup struct {
	// ID is the same for the same agent and kind of failure at any time.
	ID           string
	State        string
	OutcomeCode  string
	Tool         string // empty: no tool call went wrong
	ToolStatus   string
	ExitCode     *int
	Runs         int64
	Tenants      int64
	FirstSeen    time.Time
	LastSeen     time.Time
	FirstVersion int
	LastVersion  int
	Message      string // the newest run's
	RunIDs       []string
	// Resolved: enough runs of newer versions have finished since the last
	// failure without another one.
	Resolved bool
}

// RunFailures are an agent's failed runs of a window.
type RunFailures struct {
	Finished, Failed int64
	Groups           []RunFailureGroup
}

// RunFailures groups the agent's failures of the last days.
func (s *Store) RunFailures(ctx context.Context, accountID, agent string, days int) (RunFailures, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return RunFailures{}, err
	}
	counts, err := s.q.AgentRunFailureCounts(ctx, s.pool, sqlc.AgentRunFailureCountsParams{AccountID: accountID, AgentID: a.ID, Days: int32(days)})
	if err != nil {
		return RunFailures{}, fmt.Errorf("count failed runs: %w", err)
	}
	out := RunFailures{Finished: counts.Finished, Failed: counts.Failed}
	if counts.Failed == 0 {
		return out, nil
	}
	rows, err := s.q.AgentRunFailureGroups(ctx, s.pool, sqlc.AgentRunFailureGroupsParams{AccountID: accountID, AgentID: a.ID, Days: int32(days),
		MaxRuns: api.AgentInsightRunsMax, MaxSamples: api.AgentInsightSamplesMax, MaxGroups: api.AgentInsightGroupsMax})
	if err != nil {
		return RunFailures{}, fmt.Errorf("group failed runs: %w", err)
	}
	for _, r := range rows {
		g := RunFailureGroup{State: r.State, OutcomeCode: r.OutcomeCode, Tool: r.Tool, ToolStatus: r.ToolStatus, Runs: r.Runs, Tenants: r.Tenants,
			FirstSeen: r.FirstSeen.Time, LastSeen: r.LastSeen.Time, FirstVersion: int(r.FirstVersion), LastVersion: int(r.LastVersion),
			Message: r.Message, RunIDs: r.RunIds, Resolved: r.RunsSince >= api.AgentInsightResolveRuns}
		exit := ""
		if r.ExitCode.Valid {
			code := int(r.ExitCode.Int32)
			g.ExitCode, exit = &code, strconv.Itoa(code)
		}
		sum := sha256.Sum256([]byte(strings.Join([]string{a.ID, g.State, g.OutcomeCode, g.Tool, g.ToolStatus, exit}, "\x00")))
		g.ID = hex.EncodeToString(sum[:8])
		out.Groups = append(out.Groups, g)
	}
	return out, nil
}
