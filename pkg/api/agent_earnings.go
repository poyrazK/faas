package api

import (
	"context"
	"net/url"
)

// What sold agents earn (ADR-20270102120000).

// AgentEarningsSums are runs that finished in the month and what they earned
// and cost, in USD millicents.
type AgentEarningsSums struct {
	Runs      int64 `json:"runs"`
	Succeeded int64 `json:"succeeded"`
	// ChargedRuns cost the customer something. TrialRuns and IncludedRuns
	// were free; what included runs earn is in the plan's price, not here.
	ChargedRuns  int64 `json:"charged_runs"`
	TrialRuns    int64 `json:"trial_runs"`
	IncludedRuns int64 `json:"included_runs"`
	// PendingRuns finished moments ago: their cost is in, their charge is not.
	PendingRuns int64 `json:"pending_runs"`
	// RevenueMillicents is what the runs charged, billed or not, without
	// WaivedMillicents.
	RevenueMillicents int64 `json:"revenue_millicents"`
	WaivedMillicents  int64 `json:"waived_millicents"`
	// AICostMillicents is the model spend on the seller's keys, failed runs
	// included. ComputeCostMillicents is an estimate: measured memory at the
	// overage rate.
	AICostMillicents      int64 `json:"ai_cost_millicents"`
	ComputeCostMillicents int64 `json:"compute_cost_millicents"`
	// MarginMillicents is the revenue less both costs.
	MarginMillicents int64 `json:"margin_millicents"`
}

// AgentEarnings is one agent over all its customers.
type AgentEarnings struct {
	Agent string `json:"agent"`
	// Deleted: the agent is gone, but it ran in the month.
	Deleted   bool  `json:"deleted,omitempty"`
	Customers int64 `json:"customers"`
	AgentEarningsSums
	// Rating is what charged customers thought over the last year, whatever
	// the month. It is absent while there is none.
	Rating *PublicAgentRating `json:"rating,omitempty"`
}

// AgentEarningsList is the body of GET /v1/agent-earnings: every agent offered
// now or with a sold run in the month, highest revenue first.
type AgentEarningsList struct {
	Currency string            `json:"currency"`
	Month    string            `json:"month"`
	Total    AgentEarningsSums `json:"total"`
	Items    []AgentEarnings   `json:"items"`
}

// AgentCustomerEarnings is one customer of an agent.
type AgentCustomerEarnings struct {
	TenantID string `json:"tenant_id"`
	Customer string `json:"customer"`
	AgentEarningsSums
}

// AgentEarningsReport is the body of GET /v1/agent-offers/{agent}/earnings.
type AgentEarningsReport struct {
	Currency string `json:"currency"`
	Month    string `json:"month"`
	AgentEarnings
	// Items are the customers with the lowest margin, at most
	// AgentEarningsCustomersMax. Customers counts them all.
	Items []AgentCustomerEarnings `json:"items"`
}

// ListAgentEarnings reads what every sold agent earned in a UTC month
// (YYYY-MM), this month when empty.
func (c *Client) ListAgentEarnings(ctx context.Context, month string) (AgentEarningsList, error) {
	var out AgentEarningsList
	return out, c.do(ctx, "GET", "/v1/agent-earnings"+monthQuery(month), nil, &out)
}

// GetAgentEarnings reads what one agent earned in a UTC month, by customer.
func (c *Client) GetAgentEarnings(ctx context.Context, agent, month string) (AgentEarningsReport, error) {
	var out AgentEarningsReport
	return out, c.do(ctx, "GET", "/v1/agent-offers/"+url.PathEscape(agent)+"/earnings"+monthQuery(month), nil, &out)
}

func monthQuery(month string) string {
	if month == "" {
		return ""
	}
	return "?" + url.Values{"month": {month}}.Encode()
}
