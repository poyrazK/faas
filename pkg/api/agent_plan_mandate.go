package api

import (
	"context"
	"net/url"
)

// AgentMandatePlans are the plans a mandate may name as its ceiling, lowest
// first (ADR-20261225143614 §2).
var AgentMandatePlans = []Plan{PlanHobby, PlanPro, PlanScale}

// AgentPlanMandateRequest lets an agent connection move the account to a
// higher plan, up to MaxPlan, without asking.
type AgentPlanMandateRequest struct {
	MaxPlan Plan `json:"max_plan"`
	// ExpiresInDays defaults to AgentPlanMandateDefaultDays.
	ExpiresInDays *int `json:"expires_in_days,omitempty"`
}

// AgentPlanMandateResponse is an agent connection's plan mandate. Active is
// false when it has none or it expired: every upgrade then asks a person.
type AgentPlanMandateResponse struct {
	Active bool `json:"active"`
	// MaxPlan is the highest plan the agent may move to without asking, and
	// MaxMonthlyPriceCents that plan's list price before tax.
	MaxPlan              Plan   `json:"max_plan,omitempty"`
	MaxMonthlyPriceCents int64  `json:"max_monthly_price_cents,omitempty"`
	ExpiresAt            string `json:"expires_at,omitempty"`
	CreatedAt            string `json:"created_at,omitempty"`
}

// AgentPlanUpgradeRequest names the plan an agent moves its account to.
type AgentPlanUpgradeRequest struct {
	Plan Plan `json:"plan"`
}

const agentPlanUpgradePath = "/v1/agent-connections/self/plan-upgrade"

func agentPlanMandatePath(id string) string {
	return "/v1/agent-connections/" + url.PathEscape(id) + "/plan-mandate"
}

// AgentConnectionPlanMandate reads an agent connection's plan mandate; id
// "self" reads the calling agent's own.
func (c *Client) AgentConnectionPlanMandate(ctx context.Context, id string) (AgentPlanMandateResponse, error) {
	var out AgentPlanMandateResponse
	err := c.do(ctx, "GET", agentPlanMandatePath(id), nil, &out)
	return out, err
}

// SetAgentConnectionPlanMandate sets an agent connection's plan mandate; a
// person's admin credential only.
func (c *Client) SetAgentConnectionPlanMandate(ctx context.Context, id string, req AgentPlanMandateRequest) (AgentPlanMandateResponse, error) {
	var out AgentPlanMandateResponse
	err := c.do(ctx, "PUT", agentPlanMandatePath(id), req, &out)
	return out, err
}

// ClearAgentConnectionPlanMandate removes an agent connection's plan
// mandate; a person's admin credential only.
func (c *Client) ClearAgentConnectionPlanMandate(ctx context.Context, id string) error {
	return c.do(ctx, "DELETE", agentPlanMandatePath(id), nil, nil)
}

// AgentUpgradePlan moves the calling agent's account to a higher plan: at
// once under a plan mandate, otherwise after a person approves it.
func (c *Client) AgentUpgradePlan(ctx context.Context, plan Plan) (AccountResponse, error) {
	var out AccountResponse
	err := c.do(ctx, "POST", agentPlanUpgradePath, AgentPlanUpgradeRequest{Plan: plan}, &out)
	return out, err
}
