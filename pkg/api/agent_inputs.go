package api

// ADR-20261214104700. Human input is data, never an approval or a grant.
import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

type AgentInputField struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Choices  []string `json:"choices,omitempty"`
	Required bool     `json:"required,omitempty"`
}

type AgentQuestion struct {
	Question string            `json:"question"`
	Choices  []string          `json:"choices,omitempty"`
	Fields   []AgentInputField `json:"fields,omitempty"`
}

type AgentInput struct {
	ID        string    `json:"input_id"`
	App       string    `json:"app"`
	ThreadID  string    `json:"thread_id"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	ClosedAt  time.Time `json:"closed_at,omitzero"`
	AgentQuestion
	Answer    json.RawMessage `json:"answer,omitempty"`
	Untrusted bool            `json:"untrusted"`
}

type AgentInputList struct {
	Items []AgentInput `json:"items"`
}

type AnswerAgentInputRequest struct {
	Answer json.RawMessage `json:"answer"`
}

func (c *Client) ListAgentInputs(ctx context.Context) (AgentInputList, error) {
	var out AgentInputList
	return out, c.do(ctx, "GET", "/v1/agent-tools/inputs", nil, &out)
}

func (c *Client) AnswerAgentInput(ctx context.Context, id string, req AnswerAgentInputRequest) (AgentInput, error) {
	var out AgentInput
	return out, c.do(ctx, "POST", "/v1/agent-tools/inputs/"+url.PathEscape(id)+"/answer", req, &out)
}
