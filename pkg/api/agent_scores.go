package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

// Scores of an agent run (ADR-20261222121500 amendment 7).

// Who gave a score: a caller with a key, a web page's visitor with a token,
// the customer a sold agent ran for (ADR-20261228160000), or the model of the
// agent's own scoring (AgentScoring).
const (
	AgentRunScoreSourceAPI      = "api"
	AgentRunScoreSourceUser     = "user"
	AgentRunScoreSourceCustomer = "customer"
	AgentRunScoreSourceAuto     = "auto"
)

// AgentRunScoreNameDefault is the name of a score token that names none.
const AgentRunScoreNameDefault = "feedback"

var agentRunScoreName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidAgentRunScoreName reports whether name can name a score.
func ValidAgentRunScoreName(name string) bool { return agentRunScoreName.MatchString(name) }

// AgentRunScoreTokenPrefix starts every score token.
const AgentRunScoreTokenPrefix = "gsc_"

// PutAgentRunScoreRequest is PUT /v1/agent-runs/{id}/scores/{name}. Value is
// from 0, the worst, to 1. Rater is your own ID of who scored; each rater has
// one score of a name. A visitor's request has no rater.
type PutAgentRunScoreRequest struct {
	Value   *float64 `json:"value"`
	Comment string   `json:"comment,omitempty"`
	Rater   string   `json:"rater,omitempty"`
}

// AgentRunScore is one rater's score of a run.
type AgentRunScore struct {
	Name      string    `json:"name"`
	Value     float64   `json:"value"`
	Comment   string    `json:"comment,omitempty"`
	Source    string    `json:"source"`
	Rater     string    `json:"rater,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AgentRunScoreList is a run's scores, by name.
type AgentRunScoreList struct {
	Items []AgentRunScore `json:"items"`
}

// CreateAgentRunScoreTokenRequest is POST /v1/agent-runs/{id}/score-tokens.
type CreateAgentRunScoreTokenRequest struct {
	Name           string   `json:"name,omitempty"`
	Rater          string   `json:"rater,omitempty"`
	AllowedOrigins []string `json:"allowed_origins"`
	TTLSeconds     int      `json:"ttl_seconds,omitempty"`
}

// AgentRunScoreToken lets a web page set one score of one run. The token is
// shown once.
type AgentRunScoreToken struct {
	Token          string    `json:"token"`
	RunID          string    `json:"run_id"`
	Name           string    `json:"name"`
	Rater          string    `json:"rater"`
	AllowedOrigins []string  `json:"allowed_origins"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// AgentScore is what a token's holder sees: their own score, if they gave one.
type AgentScore struct {
	Name           string    `json:"name"`
	Value          *float64  `json:"value,omitempty"`
	Comment        string    `json:"comment,omitempty"`
	TokenExpiresAt time.Time `json:"token_expires_at"`
}

// PutAgentRunScore sets a score of a run.
func (c *Client) PutAgentRunScore(ctx context.Context, runID, name string, req PutAgentRunScoreRequest) (AgentRunScore, error) {
	var out AgentRunScore
	return out, c.do(ctx, http.MethodPut, agentRunScoresPath(runID)+"/"+url.PathEscape(name), req, &out)
}

// ListAgentRunScores reads a run's scores.
func (c *Client) ListAgentRunScores(ctx context.Context, runID string) (AgentRunScoreList, error) {
	var out AgentRunScoreList
	return out, c.do(ctx, http.MethodGet, agentRunScoresPath(runID), nil, &out)
}

// DeleteAgentRunScore deletes a rater's score of a name, or every rater's when
// rater is nil.
func (c *Client) DeleteAgentRunScore(ctx context.Context, runID, name string, rater *string) error {
	path := agentRunScoresPath(runID) + "/" + url.PathEscape(name)
	if rater != nil {
		path += "?rater=" + url.QueryEscape(*rater)
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func agentRunScoresPath(runID string) string {
	return "/v1/agent-runs/" + url.PathEscape(runID) + "/scores"
}
