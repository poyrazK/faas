package api

import (
	"context"
	"net/url"
	"strconv"
)

// What a hosted agent remembers between runs (ADR-20261224201500).

// AgentMemoryQuery selects an agent's facts. Tenant is a platform tenant's
// ID, or AgentMemoryOwnRuns for the account's own runs; empty is all.
type AgentMemoryQuery struct {
	Tenant, State, After string
	Limit                int
}

func agentMemoriesPath(agent string) string {
	return "/v1/agents/" + url.PathEscape(agent) + "/memories"
}

// ListAgentMemories lists an agent's facts, newest first.
func (c *Client) ListAgentMemories(ctx context.Context, agent string, q AgentMemoryQuery) (AgentRunMemoryList, error) {
	var out AgentRunMemoryList
	v := url.Values{}
	for name, value := range map[string]string{"tenant": q.Tenant, "state": q.State, "after": q.After} {
		if value != "" {
			v.Set(name, value)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	path := agentMemoriesPath(agent)
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ChangeAgentMemory edits a fact, accepts a pending one, or both.
func (c *Client) ChangeAgentMemory(ctx context.Context, agent, id string, req ChangeAgentRunMemoryRequest) (AgentRunMemory, error) {
	var out AgentRunMemory
	return out, c.do(ctx, "PATCH", agentMemoriesPath(agent)+"/"+url.PathEscape(id), req, &out)
}

// DeleteAgentMemory forgets one fact, or rejects a pending one.
func (c *Client) DeleteAgentMemory(ctx context.Context, agent, id string) error {
	return c.do(ctx, "DELETE", agentMemoriesPath(agent)+"/"+url.PathEscape(id), nil, nil)
}

// DeleteAgentMemories forgets every fact of one tenant, or of the account's
// own runs (AgentMemoryOwnRuns).
func (c *Client) DeleteAgentMemories(ctx context.Context, agent, tenant string) (DeletedAgentRunMemories, error) {
	var out DeletedAgentRunMemories
	return out, c.do(ctx, "DELETE", agentMemoriesPath(agent)+"?tenant="+url.QueryEscape(tenant), nil, &out)
}
