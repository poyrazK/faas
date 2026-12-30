package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

// UpdateAgentConversation sets the conversation's model budget; 0 removes it.
func (c *Client) UpdateAgentConversation(ctx context.Context, id string, budgetMillicents int64) (AgentConversation, error) {
	var out AgentConversation
	return out, c.do(ctx, http.MethodPatch, agentConversationPath(id, ""), UpdateAgentConversationRequest{AIBudgetMillicents: &budgetMillicents}, &out)
}

// UploadAgentConversationFile uploads size bytes of body as a file to send
// with a message.
func (c *Client) UploadAgentConversationFile(ctx context.Context, id, name string, body io.Reader, size int64) (AgentConversationUpload, error) {
	var out AgentConversationUpload
	path := agentConversationPath(id, "/files?"+url.Values{"name": {name}}.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, body)
	if err != nil {
		return out, fmt.Errorf("upload a conversation file: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return out, c.doReq(c.uploadHTTP(), req, &out)
}

// OpenAgentConversationFile reads a file of a message. The caller closes it.
func (c *Client) OpenAgentConversationFile(ctx context.Context, id string, seq int64, name string) (io.ReadCloser, error) {
	parts := strings.Split(name, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return c.stream(ctx, agentConversationPath(id, "/messages/"+strconv.FormatInt(seq, 10)+"/files/"+strings.Join(parts, "/")))
}

func agentConversationPath(id, rest string) string {
	return "/v1/agent-conversations/" + url.PathEscape(id) + rest
}
