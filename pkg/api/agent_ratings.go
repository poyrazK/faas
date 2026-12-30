package api

import (
	"context"
	"net/url"
	"time"
)

// Customers rate the runs of the agents they buy (ADR-20261228160000).

// AgentRatingScoreName is the score a customer's rating is stored as. Only
// customers write it, so a seller's own scores never mix with it.
const AgentRatingScoreName = "customer_rating"

// CustomerAgentRatingRequest is the body of
// PUT /v1/platform-tenant-self/agent-runs/{id}/rating.
type CustomerAgentRatingRequest struct {
	Positive *bool  `json:"positive"`
	Comment  string `json:"comment,omitempty"`
}

// CustomerAgentRating is the customer's own rating of a run.
type CustomerAgentRating struct {
	Positive bool      `json:"positive"`
	Comment  string    `json:"comment,omitempty"`
	RatedAt  time.Time `json:"rated_at"`
}

// PublicAgentRating is what strangers see of an agent's ratings: how many
// charged customers rated it, and how many percent of them were happy.
type PublicAgentRating struct {
	Customers       int `json:"customers"`
	PositivePercent int `json:"positive_percent"`
}

// AgentRatingList is the body of GET /v1/agent-offers/{agent}/ratings.
type AgentRatingList struct {
	// Summary counts one rating, the newest, of each customer that was charged
	// for the agent. It is absent while there is none.
	Summary *PublicAgentRating `json:"summary,omitempty"`
	// Public reports whether the public page shows the summary now.
	Public bool `json:"public"`
	// Items are the newest ratings of every customer.
	Items []AgentRating `json:"items"`
}

// AgentRating is one customer's rating of one run.
type AgentRating struct {
	RunID        string    `json:"run_id"`
	AgentVersion int       `json:"agent_version"`
	TenantID     string    `json:"tenant_id"`
	Customer     string    `json:"customer"`
	Positive     bool      `json:"positive"`
	Comment      string    `json:"comment,omitempty"`
	RatedAt      time.Time `json:"rated_at"`
}

// ListAgentRatings reads what customers think of an offered agent.
func (c *Client) ListAgentRatings(ctx context.Context, agent string) (AgentRatingList, error) {
	var out AgentRatingList
	return out, c.do(ctx, "GET", "/v1/agent-offers/"+url.PathEscape(agent)+"/ratings", nil, &out)
}
