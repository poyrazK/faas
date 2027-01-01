// adr: 20261223120000
package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Why a run is suggested as a test case.
const (
	AgentTestSuggestionFailed   = "failed"
	AgentTestSuggestionLooped   = "looped"
	AgentTestSuggestionLowScore = "low_score"
)

// AgentTestSuggestions is GET /v1/agents/{agent}/test-suggestions: finished
// runs that went badly and could each become a test case (ADR-20261223120000
// amendment). Nothing is saved: gregale agent capture saves one.
type AgentTestSuggestions struct {
	Agent string                `json:"agent"`
	Since time.Time             `json:"since"`
	Items []AgentTestSuggestion `json:"items"`
	// NotTestable counts the runs that went badly but started from more than
	// inputs and a checkout, such as an own prompt or a conversation, which a
	// test case cannot repeat.
	NotTestable int `json:"not_testable"`
}

// AgentTestSuggestion is the latest of the runs that started from the same
// inputs and went badly.
type AgentTestSuggestion struct {
	RunID      string    `json:"run_id"`
	Version    int       `json:"version"`
	State      string    `json:"state"`
	Outcome    string    `json:"outcome,omitempty"`
	FinishedAt time.Time `json:"finished_at"`
	// Reasons are AgentTestSuggestion values, with what they are about below.
	Reasons  []string `json:"reasons"`
	LoopTool string   `json:"loop_tool,omitempty"`
	// Score is the run's lowest score.
	Score *AgentTestSuggestionScore `json:"score,omitempty"`
	// Runs counts the runs with these inputs that went badly.
	Runs int `json:"runs"`
	// Inputs is the start of the run's inputs.
	Inputs string `json:"inputs"`
}

// AgentTestSuggestionScore is a low score of a run, averaged over its raters.
type AgentTestSuggestionScore struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

// SuggestAgentTests reads the runs of the last days that could become test
// cases. Zero days and a nil scoreBelow are the server's defaults.
func (c *Client) SuggestAgentTests(ctx context.Context, agent string, days int, scoreBelow *float64) (AgentTestSuggestions, error) {
	q := url.Values{}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	if scoreBelow != nil {
		q.Set("score_below", strconv.FormatFloat(*scoreBelow, 'g', -1, 64))
	}
	path := "/v1/agents/" + url.PathEscape(agent) + "/test-suggestions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentTestSuggestions
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
