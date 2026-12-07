package api

import (
	"context"
	"net/url"
)

// AccountAgentApprovals reads which kinds of action the account's agent
// connections ask a person to approve when they chose none themselves.
func (c *Client) AccountAgentApprovals(ctx context.Context) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "GET", "/v1/account/agent-approvals", nil, &out)
	return out, err
}

// SetAccountAgentApprovals sets that account default; a person only.
func (c *Client) SetAccountAgentApprovals(ctx context.Context, categories []string) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "PUT", "/v1/account/agent-approvals", AgentApprovalSettingsRequest{ApprovalCategories: categories}, &out)
	return out, err
}

// ResetAccountAgentApprovals returns the account to the platform default.
func (c *Client) ResetAccountAgentApprovals(ctx context.Context) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "DELETE", "/v1/account/agent-approvals", nil, &out)
	return out, err
}

// AgentConnectionApprovals reads what one connection asks a person to
// approve.
func (c *Client) AgentConnectionApprovals(ctx context.Context, id string) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "GET", "/v1/agent-connections/"+url.PathEscape(id)+"/approvals", nil, &out)
	return out, err
}

// SetAgentConnectionApprovals sets one connection's own categories; a
// person only.
func (c *Client) SetAgentConnectionApprovals(ctx context.Context, id string, categories []string) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "PUT", "/v1/agent-connections/"+url.PathEscape(id)+"/approvals", AgentApprovalSettingsRequest{ApprovalCategories: categories}, &out)
	return out, err
}

// ResetAgentConnectionApprovals makes the connection follow its account's
// default again.
func (c *Client) ResetAgentConnectionApprovals(ctx context.Context, id string) (AgentApprovalSettingsResponse, error) {
	var out AgentApprovalSettingsResponse
	err := c.do(ctx, "DELETE", "/v1/agent-connections/"+url.PathEscape(id)+"/approvals", nil, &out)
	return out, err
}
