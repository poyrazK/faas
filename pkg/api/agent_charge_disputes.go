package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// Customers dispute what a run of an agent they buy cost them
// (ADR-20261230092924).

const (
	// CodeAgentChargeDisputed: the charge was disputed before, or its dispute
	// was decided the other way.
	CodeAgentChargeDisputed = "agent_charge_disputed"
	// CodeAgentChargeNotDisputed: nobody disputed the charge.
	CodeAgentChargeNotDisputed = "agent_charge_not_disputed"
	// CodeAgentChargeDisputeLate: the run finished too long ago to dispute.
	CodeAgentChargeDisputeLate = "agent_charge_dispute_late"
)

// OpenAgentChargeDisputeRequest is the body of
// POST /v1/platform-tenant-self/agent-runs/{id}/dispute.
type OpenAgentChargeDisputeRequest struct {
	Reason string `json:"reason"`
}

// DecideAgentChargeDisputeRequest is the body of
// POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/dispute.
// The customer reads Reply, which rejecting needs.
type DecideAgentChargeDisputeRequest struct {
	Accept *bool  `json:"accept"`
	Reply  string `json:"reply,omitempty"`
}

// AgentRunChargeDispute is a customer's dispute of a charge: open, accepted,
// which waived the charge, or rejected.
type AgentRunChargeDispute struct {
	State      string     `json:"state"`
	Reason     string     `json:"reason"`
	Reply      string     `json:"reply,omitempty"`
	DisputedAt time.Time  `json:"disputed_at"`
	DecidedAt  *time.Time `json:"decided_at,omitempty"`
}

// AgentChargeDispute is one dispute in the seller's list.
type AgentChargeDispute struct {
	RunID            string    `json:"run_id"`
	TenantID         string    `json:"tenant_id"`
	Customer         string    `json:"customer"`
	Agent            string    `json:"agent"`
	AmountMillicents int64     `json:"amount_millicents"`
	ChargeReason     string    `json:"charge_reason"`
	FinishedAt       time.Time `json:"finished_at"`
	AgentRunChargeDispute
}

// AgentChargeDisputeList is the body of GET /v1/account/agent-charge-disputes.
type AgentChargeDisputeList struct {
	Currency   string               `json:"currency"`
	Items      []AgentChargeDispute `json:"items"`
	NextBefore string               `json:"next_before,omitempty"`
}

// AgentChargeDisputedPayload is the agent_charge.disputed body.
type AgentChargeDisputedPayload struct {
	Tenant           string `json:"tenant"`
	RunID            string `json:"run_id"`
	Agent            string `json:"agent"`
	AmountMillicents int64  `json:"amount_millicents"`
	Reason           string `json:"reason"`
}

// CustomerAgentChargeDisputeDecidedPayload is the
// platform_tenant.agent_charge.dispute_decided body.
type CustomerAgentChargeDisputeDecidedPayload struct {
	RunID            string `json:"run_id"`
	Agent            string `json:"agent"`
	AmountMillicents int64  `json:"amount_millicents"`
	Accepted         bool   `json:"accepted"`
	Reply            string `json:"reply,omitempty"`
}

// ListAgentChargeDisputes reads a page of the disputes in one state, newest
// first. Empty is open. limit 0 is the server's default.
func (c *Client) ListAgentChargeDisputes(ctx context.Context, disputeState, before string, limit int) (AgentChargeDisputeList, error) {
	q := url.Values{}
	if disputeState != "" {
		q.Set("state", disputeState)
	}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/account/agent-charge-disputes"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentChargeDisputeList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DecideAgentChargeDispute answers a customer's dispute. Accepting waives the
// charge.
func (c *Client) DecideAgentChargeDispute(ctx context.Context, tenantID, runID string, accept bool, reply string) (AgentRunCharge, error) {
	var out AgentRunCharge
	return out, c.do(ctx, "POST", tenantAgentPath(tenantID, "/agent-charges/"+url.PathEscape(runID)+"/dispute"),
		DecideAgentChargeDisputeRequest{Accept: &accept, Reply: reply}, &out)
}
