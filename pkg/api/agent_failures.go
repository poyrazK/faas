package api

import (
	"context"
	"net/url"
	"strconv"
)

// ListAgentFailures reads an agent's failed runs of the last days, grouped by
// how they failed (ADR-20261224201600); 0 days is the server's default.
func (c *Client) ListAgentFailures(ctx context.Context, agent string, days int) (AgentRunFailures, error) {
	path := "/v1/agents/" + url.PathEscape(agent) + "/failures"
	if days != 0 {
		path += "?days=" + strconv.Itoa(days)
	}
	var out AgentRunFailures
	return out, c.do(ctx, "GET", path, nil, &out)
}
