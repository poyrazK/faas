package api

// ADR-20261218143724 §2 (slice 2): hosted agent cards and the agent
// directory. Dark behind the agent_directory flag, so the routes stay out of
// the public OpenAPI spec, like the other agent routes.
import (
	"context"
	"encoding/json"
	"net/url"
)

// AgentCard is what an agent app declares under agent.card in gregale.yaml.
type AgentCard struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Skills      []AgentCardSkill `json:"skills"`
	// Accepts names how the agent takes work: handoffs, a2a.
	Accepts []string `json:"accepts,omitempty"`
}

// AgentCardSkill is one thing the agent offers. InputSchema checks a
// handoff's context; Output is the work contract a handoff to the skill
// carries (ADR-20261215160800). PriceCents applies only to listings to
// other accounts (slice 3).
type AgentCardSkill struct {
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description"`
	Tags        []string          `json:"tags,omitempty"`
	InputSchema json.RawMessage   `json:"input_schema,omitempty"`
	Output      *AgentSkillOutput `json:"output,omitempty"`
	PriceCents  int64             `json:"price_cents,omitempty"`
}

// AgentSkillOutput requires a JSON result matching ResultSchema and the
// named files.
type AgentSkillOutput struct {
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	Publications []string        `json:"publications,omitempty"`
}

// AgentDirectoryEntry is one agent in the directory: the app that receives
// its handoffs, the deployment whose card is live, and the card.
type AgentDirectoryEntry struct {
	App          string    `json:"app"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	Card         AgentCard `json:"card"`
	// OtherAccount marks an agent of another account listed for this one
	// (ADR-20261218143724 §3.1). Only its listed skills are shown, and
	// its deployment is not.
	OtherAccount bool `json:"other_account,omitempty"`
	// A2ACard is the card in the A2A AgentCard data model, on a single
	// agent's read only.
	A2ACard json.RawMessage `json:"a2a_card,omitempty"`
}

// AgentDirectoryList is a page of the directory, by app slug; NextAfter
// continues it.
type AgentDirectoryList struct {
	Items     []AgentDirectoryEntry `json:"items"`
	NextAfter string                `json:"next_after,omitempty"`
}

func (c *Client) ListAgentDirectory(ctx context.Context, query, after string) (AgentDirectoryList, error) {
	q := url.Values{}
	if query != "" {
		q.Set("q", query)
	}
	if after != "" {
		q.Set("after", after)
	}
	path := "/v1/agent-directory"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentDirectoryList
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) GetAgentCard(ctx context.Context, app string) (AgentDirectoryEntry, error) {
	var out AgentDirectoryEntry
	return out, c.do(ctx, "GET", "/v1/agent-directory/"+url.PathEscape(app), nil, &out)
}
