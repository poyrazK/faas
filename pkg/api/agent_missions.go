package api

// ADR-20261218143724 slice 1b: the account owner's view of hosted agent
// missions. Missions are in preview behind the agent_missions flag, so these
// routes stay out of the public OpenAPI spec, like the other agent routes.
import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// AgentMissionStates are the values of AgentMission.State.
var AgentMissionStates = []string{"open", "finished", "cancelled", "expired"}

type AgentMissionLimits struct {
	MaxDepth      int  `json:"max_depth"`
	MaxThreads    int  `json:"max_threads"`
	MaxHandoffs   int  `json:"max_handoffs"`
	MaxJobs       int  `json:"max_jobs"`
	AllowRevisits bool `json:"allow_revisits"`
}

type AgentMission struct {
	ID          string             `json:"mission_id"`
	Title       string             `json:"title"`
	State       string             `json:"state"`
	RootApp     string             `json:"root_app"`
	RootThread  string             `json:"root_thread"`
	Limits      AgentMissionLimits `json:"limits"`
	LiveThreads int                `json:"live_threads"`
	Handoffs    int                `json:"handoffs"`
	Jobs        int                `json:"jobs"`
	CreatedAt   time.Time          `json:"created_at"`
	DeadlineAt  time.Time          `json:"deadline_at"`
	FinishedAt  time.Time          `json:"finished_at,omitzero"`
}

// AgentMissionList is a page of missions, newest first; NextBefore
// continues it.
type AgentMissionList struct {
	Items      []AgentMission `json:"items"`
	NextBefore string         `json:"next_before,omitempty"`
}

type AgentMissionEvent struct {
	Seq       int64     `json:"seq"`
	At        time.Time `json:"at"`
	Kind      string    `json:"kind"`
	App       string    `json:"app,omitempty"`
	Thread    string    `json:"thread,omitempty"`
	Depth     int       `json:"depth"`
	HandoffID string    `json:"handoff_id,omitempty"`
	PeerApp   string    `json:"peer_app,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Ref       string    `json:"ref,omitempty"`
}

// AgentMissionEventList is a page of a mission's timeline; NextAfter
// continues it.
type AgentMissionEventList struct {
	Events    []AgentMissionEvent `json:"events"`
	NextAfter int64               `json:"next_after,omitempty"`
}

func (c *Client) ListAgentMissions(ctx context.Context, state, before string) (AgentMissionList, error) {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	if before != "" {
		q.Set("before", before)
	}
	path := "/v1/agent-missions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentMissionList
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) GetAgentMission(ctx context.Context, id string) (AgentMission, error) {
	var out AgentMission
	return out, c.do(ctx, "GET", "/v1/agent-missions/"+url.PathEscape(id), nil, &out)
}

func (c *Client) ListAgentMissionEvents(ctx context.Context, id string, after int64) (AgentMissionEventList, error) {
	path := "/v1/agent-missions/" + url.PathEscape(id) + "/events"
	if after > 0 {
		path += "?after=" + strconv.FormatInt(after, 10)
	}
	var out AgentMissionEventList
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) CancelAgentMission(ctx context.Context, id string) (AgentMission, error) {
	var out AgentMission
	return out, c.do(ctx, "POST", "/v1/agent-missions/"+url.PathEscape(id)+"/cancel", nil, &out)
}
