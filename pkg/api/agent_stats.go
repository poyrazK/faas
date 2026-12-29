package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Where a tool of an agent ran: inside the run's own machine, or through
// Gregale's gateway.
const (
	AgentToolHarness = "harness"
	AgentToolGregale = "gregale"
)

// AgentStats is GET /v1/agents/{agent}/stats: how an agent's finished runs
// went since a time (ADR-20261222121500 amendment 3). It covers the latest
// AgentStatsRunsMax of them, and Tools the latest ToolRuns, whose timelines
// may be gone when they are older than the plan keeps.
type AgentStats struct {
	Agent    string              `json:"agent"`
	Since    time.Time           `json:"since"`
	Runs     int                 `json:"runs"`
	Versions []AgentVersionStats `json:"versions"`
	ToolRuns int                 `json:"tool_runs"`
	Tools    []AgentToolStats    `json:"tools"`
	Scores   []AgentScoreStats   `json:"scores,omitempty"`
}

// AgentScoreStats is the average score of a name over a version's scored runs.
type AgentScoreStats struct {
	Version int     `json:"version"`
	Name    string  `json:"name"`
	Runs    int     `json:"runs"`
	Average float64 `json:"average"`
}

// AgentVersionStats is one version's part. Failed counts the runs the agent
// failed; one that a person cancelled or Gregale ended is in Runs alone.
type AgentVersionStats struct {
	Version              int   `json:"version"`
	Runs                 int   `json:"runs"`
	Succeeded            int   `json:"succeeded"`
	Failed               int   `json:"failed"`
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
	ModelCalls           int64 `json:"model_calls"`
	P50MS                int64 `json:"p50_ms"`
	P95MS                int64 `json:"p95_ms"`
	// Looped is how many runs kept repeating the same tool calls.
	Looped int `json:"looped,omitempty"`
}

// SuccessPercent is the share of the version's judged runs that succeeded,
// and false when there is none.
func (v AgentVersionStats) SuccessPercent() (int, bool) {
	judged := v.Succeeded + v.Failed
	if judged == 0 {
		return 0, false
	}
	return v.Succeeded * 100 / judged, true
}

// SpendPerSuccess is what a successful run cost, with the spend of the runs
// that did not succeed on top, and false when none succeeded.
func (v AgentVersionStats) SpendPerSuccess() (int64, bool) {
	if v.Succeeded == 0 {
		return 0, false
	}
	return v.ModelSpendMillicents / int64(v.Succeeded), true
}

// AgentToolStats is one tool. A harness's own name for a Gregale tool is
// listed beside the tool itself.
type AgentToolStats struct {
	Name   string `json:"name"`
	Where  string `json:"where"`
	Calls  int    `json:"calls"`
	Failed int    `json:"failed"`
}

// GetAgentStats reads how an agent's runs of the last days went; 0 days is
// the server's default.
func (c *Client) GetAgentStats(ctx context.Context, agent string, days int) (AgentStats, error) {
	path := "/v1/agents/" + url.PathEscape(agent) + "/stats"
	if days > 0 {
		path += "?days=" + strconv.Itoa(days)
	}
	var out AgentStats
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
