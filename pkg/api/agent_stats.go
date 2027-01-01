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
	// Presets compares the harness presets that runs trying their task several
	// times ran (ADR-20261224162000 amendment 2).
	Presets []AgentPresetStats `json:"presets,omitempty"`
	// Daily is the same by day, oldest first, when the request asks for it.
	Daily []AgentDayStats `json:"daily,omitempty"`
}

// AgentDayStats sums the runs that finished on a UTC day, or the traces of an
// outside agent first seen on it, whose cost is an estimate. Days without any
// are left out.
type AgentDayStats struct {
	Day            string          `json:"day"`
	Runs           int             `json:"runs"`
	Succeeded      int             `json:"succeeded"`
	Failed         int             `json:"failed"`
	Looped         int             `json:"looped"`
	CostMillicents int64           `json:"cost_millicents"`
	ModelCalls     int64           `json:"model_calls"`
	P50MS          int64           `json:"p50_ms"`
	P95MS          int64           `json:"p95_ms"`
	Scores         []AgentDayScore `json:"scores,omitempty"`
}

// AgentDayScore is the average score of a name on a day.
type AgentDayScore struct {
	Name    string  `json:"name"`
	Runs    int     `json:"runs"`
	Average float64 `json:"average"`
}

// AgentPresetStats is how the tries of one harness preset went. Passed and
// Failed leave out the tries that say nothing about it: those stopped,
// cancelled or ended by Gregale. ModelSpendMillicents and P50MS cover the
// tries in Passed and Failed.
type AgentPresetStats struct {
	// Preset is empty for a harness image of the agent's own.
	Preset string `json:"preset"`
	// Runs is how many runs tried it, and Won how many of them it won.
	Runs                 int   `json:"runs"`
	Tries                int   `json:"tries"`
	Passed               int   `json:"passed"`
	Failed               int   `json:"failed"`
	Won                  int   `json:"won"`
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
	P50MS                int64 `json:"p50_ms"`
}

// PassPercent is the share of the judged tries that passed, and false when
// there is none.
func (p AgentPresetStats) PassPercent() (int, bool) {
	return AgentVersionStats{Succeeded: p.Passed, Failed: p.Failed}.SuccessPercent()
}

// SpendPerPass is what a try that passed cost, with the spend of those that
// failed on top, and false when none passed.
func (p AgentPresetStats) SpendPerPass() (int64, bool) {
	return AgentVersionStats{Succeeded: p.Passed, ModelSpendMillicents: p.ModelSpendMillicents}.SpendPerSuccess()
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

// GetAgentDailyStats is GetAgentStats with Daily.
func (c *Client) GetAgentDailyStats(ctx context.Context, agent string, days int) (AgentStats, error) {
	q := url.Values{"daily": {"true"}}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	var out AgentStats
	return out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agent)+"/stats?"+q.Encode(), nil, &out)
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
