package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// Conversations with hosted agents (ADR-20261224213000).

// CreateAgentConversation starts a conversation, and its first turn when the
// request has a message.
func (c *Client) CreateAgentConversation(ctx context.Context, agent string, req CreateAgentConversationRequest) (AgentConversation, error) {
	var out AgentConversation
	return out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agent)+"/conversations", req, &out)
}

// ListAgentConversations reads a page of conversations, newest first, from
// before the given one. An empty agent lists every agent's.
func (c *Client) ListAgentConversations(ctx context.Context, agent, tenant, before string) (AgentConversationList, error) {
	q := url.Values{}
	for name, value := range map[string]string{"agent": agent, "tenant": tenant, "before": before} {
		if value != "" {
			q.Set(name, value)
		}
	}
	path := "/v1/agent-conversations"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentConversationList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetAgentConversation reads one conversation.
func (c *Client) GetAgentConversation(ctx context.Context, id string) (AgentConversation, error) {
	var out AgentConversation
	return out, c.do(ctx, http.MethodGet, agentConversationPath(id, ""), nil, &out)
}

// ListAgentConversationMessages reads up to limit messages and replies after
// a seq, oldest first; a limit of 0 is the server's page size.
func (c *Client) ListAgentConversationMessages(ctx context.Context, id string, after int64, limit int) (AgentConversationMessageList, error) {
	q := url.Values{"after": {strconv.FormatInt(after, 10)}}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out AgentConversationMessageList
	return out, c.do(ctx, http.MethodGet, agentConversationPath(id, "/messages?"+q.Encode()), nil, &out)
}

// SendAgentConversationMessage sends the next message.
func (c *Client) SendAgentConversationMessage(ctx context.Context, id string, req SendAgentMessageRequest) (AgentConversationMessage, error) {
	var out AgentConversationMessage
	return out, c.do(ctx, http.MethodPost, agentConversationPath(id, "/messages"), req, &out)
}

// StreamAgentConversation follows a conversation from after a message's seq.
// The caller closes the stream, and continues from the last message it got.
func (c *Client) StreamAgentConversation(ctx context.Context, id string, after int64) (io.ReadCloser, error) {
	return c.stream(ctx, agentConversationPath(id, "/stream?after="+strconv.FormatInt(after, 10)))
}

// StopAgentConversation cancels the running turn and the messages waiting.
func (c *Client) StopAgentConversation(ctx context.Context, id string) (AgentConversation, error) {
	var out AgentConversation
	return out, c.do(ctx, http.MethodPost, agentConversationPath(id, "/stop"), nil, &out)
}

// DeleteAgentConversation deletes a conversation and its content.
func (c *Client) DeleteAgentConversation(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, agentConversationPath(id, ""), nil, nil)
}

// CreateAgentConversationToken makes a browser token for one conversation.
func (c *Client) CreateAgentConversationToken(ctx context.Context, id string, req CreateAgentConversationTokenRequest) (AgentConversationToken, error) {
	var out AgentConversationToken
	return out, c.do(ctx, http.MethodPost, agentConversationPath(id, "/tokens"), req, &out)
}

// RevokeAgentConversationTokens ends every browser token of a conversation.
func (c *Client) RevokeAgentConversationTokens(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, agentConversationPath(id, "/tokens"), nil, nil)
}

func agentConversationPath(id, rest string) string {
	return "/v1/agent-conversations/" + url.PathEscape(id) + rest
}
