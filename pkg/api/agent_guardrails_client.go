package api

import (
	"context"
	"net/url"
)

// AgentConnectionLimits reads an agent connection's runaway guardrails
// (ADR-20261213183141 §5); id "self" is the calling agent's own.
func (c *Client) AgentConnectionLimits(ctx context.Context, id string) (AgentConnectionLimitsResponse, error) {
	var out AgentConnectionLimitsResponse
	err := c.do(ctx, "GET", "/v1/agent-connections/"+url.PathEscape(id)+"/limits", nil, &out)
	return out, err
}

// AgentConnectionSelfLimits reads the calling agent's own limits.
func (c *Client) AgentConnectionSelfLimits(ctx context.Context) (AgentConnectionLimitsResponse, error) {
	return c.AgentConnectionLimits(ctx, "self")
}

// SetAgentConnectionLimits changes an agent connection's limits; a person's
// admin credential only. The body holds AgentConnectionLimitsRequest's
// fields: a field left out keeps its setting and a nil value returns it to
// the plan default.
func (c *Client) SetAgentConnectionLimits(ctx context.Context, id string, body map[string]any) (AgentConnectionLimitsResponse, error) {
	var out AgentConnectionLimitsResponse
	err := c.do(ctx, "PUT", "/v1/agent-connections/"+url.PathEscape(id)+"/limits", body, &out)
	return out, err
}
