package api

// ADR-20261218143724 slice 1b: the account owner's view of hosted agent
// missions. Missions are in preview behind the agent_missions flag, so these
// routes stay out of the public OpenAPI spec, like the other agent routes.
import (
	"context"
	"encoding/json"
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
	// Budget (slice 1c). SpentMillicents is the spend last recorded, at
	// SpendCheckedAt; BudgetReached means new work waits until the budget
	// is raised. AITag is the X-Gregale-AI-Tags tag whose model calls count.
	BudgetCents     int64     `json:"budget_cents"`
	SpentMillicents int64     `json:"spent_millicents"`
	SpendCheckedAt  time.Time `json:"spend_checked_at,omitzero"`
	BudgetReached   bool      `json:"budget_reached"`
	AITag           string    `json:"ai_tag"`
	// WaitingCalls are member calls waiting for a person to raise the
	// budget or cancel the mission (slice 1d); they run once it is raised.
	WaitingCalls int `json:"waiting_calls"`
	// StartedBy names who started a mission that no hosted thread is the
	// root of (ADR-20261225073835). ReportedMillicents is the part of the
	// spend agents reported for work outside Gregale; UnreportedClaims is
	// how many claims ended without a report.
	StartedBy          string `json:"started_by,omitempty"`
	ReportedMillicents int64  `json:"reported_millicents,omitempty"`
	UnreportedClaims   int    `json:"unreported_claims,omitempty"`
	// PageURL is where a signed-in person follows the mission in a browser.
	PageURL string `json:"page_url,omitempty"`
	// Team is the team that started the mission (ADR-20261229103500), set
	// when the mission is started or read on its own.
	Team *AgentMissionTeam `json:"team,omitempty"`
	// Cost is worked out when the mission is read on its own, not in lists.
	Cost *AgentMissionCost `json:"cost,omitempty"`
}

// AgentMissionCost is a mission's cost per agent app and source, worked out
// at read time. Compute is priced at the overage rate.
type AgentMissionCost struct {
	TotalMillicents int64                  `json:"total_millicents"`
	Items           []AgentMissionCostItem `json:"items"`
}

// AgentMissionCostItem is one app's cost from one source: run_model,
// run_compute, sandbox, task, pipeline, model_tagged (AI gateway calls
// tagged with the mission, with no app), other_account (paid skills of
// agents in other accounts, under the receiving agent's name), or reported
// (what a task's holder says it cost outside Gregale, under its name).
type AgentMissionCostItem struct {
	App        string `json:"app,omitempty"`
	Source     string `json:"source"`
	Millicents int64  `json:"millicents"`
}

// RaiseAgentMissionBudgetRequest raises an open mission's budget.
type RaiseAgentMissionBudgetRequest struct {
	BudgetCents int64 `json:"budget_cents"`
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

// AgentMissionPost is one post on a mission's channel
// (ADR-20261218143724 §4). Its body is untrusted agent output.
type AgentMissionPost struct {
	Seq       int64           `json:"seq"`
	Topic     string          `json:"topic"`
	App       string          `json:"app"`
	Thread    string          `json:"thread_id"`
	Body      json.RawMessage `json:"body"`
	Artifacts []string        `json:"artifacts,omitempty"`
	At        time.Time       `json:"at"`
}

// AgentMissionPostList is a page of a mission's posts; NextAfter
// continues it.
type AgentMissionPostList struct {
	Posts     []AgentMissionPost `json:"posts"`
	NextAfter int64              `json:"next_after,omitempty"`
}

func (c *Client) ListAgentMissionPosts(ctx context.Context, id, topic string, after int64) (AgentMissionPostList, error) {
	q := url.Values{}
	if topic != "" {
		q.Set("topic", topic)
	}
	if after > 0 {
		q.Set("after", strconv.FormatInt(after, 10))
	}
	path := "/v1/agent-missions/" + url.PathEscape(id) + "/posts"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentMissionPostList
	return out, c.do(ctx, "GET", path, nil, &out)
}

func (c *Client) CancelAgentMission(ctx context.Context, id string) (AgentMission, error) {
	var out AgentMission
	return out, c.do(ctx, "POST", "/v1/agent-missions/"+url.PathEscape(id)+"/cancel", nil, &out)
}

func (c *Client) RaiseAgentMissionBudget(ctx context.Context, id string, cents int64) (AgentMission, error) {
	var out AgentMission
	return out, c.do(ctx, "POST", "/v1/agent-missions/"+url.PathEscape(id)+"/budget", RaiseAgentMissionBudgetRequest{BudgetCents: cents}, &out)
}
