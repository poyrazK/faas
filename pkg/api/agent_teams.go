package api

// ADR-20261229103500: agent teams of an app's gregale.yaml. Starting a team
// creates a mission with its workers and tasks. In preview behind the
// agent_teams flag, so these routes stay out of the public OpenAPI spec, like
// the other mission routes.
import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// CodeAgentTeamNotReleased is a start of a team whose release has no version
// of one of its agents to run.
const CodeAgentTeamNotReleased = "agent_team_not_released"

// CodeAgentTeamRoleOpen is a start of a team with an outside role nobody can
// take its tasks for.
const CodeAgentTeamRoleOpen = "agent_team_role_open"

// AgentTeamDefinition is a team as a release stores it. Money and durations
// are already whole units, and briefs hold the files' text.
type AgentTeamDefinition struct {
	BudgetCents     int64             `json:"budget_cents"`
	DeadlineSeconds int               `json:"deadline_seconds,omitempty"`
	Members         []AgentTeamMember `json:"members"`
	Tasks           []AgentTeamTask   `json:"tasks"`
	// Result is the key of the task whose result is the team's.
	Result string `json:"result"`
	// Triggers start the released team.
	Triggers []AgentTrigger `json:"triggers,omitempty"`
	// Deliver is where the result goes when the team finishes.
	Deliver []AgentTeamDelivery `json:"deliver,omitempty"`
}

// AgentTeamDelivery is one destination of a team's result. A release stores
// a bucket by its ID, with the app that owns it.
type AgentTeamDelivery struct {
	Type   string `json:"type"`
	Field  string `json:"field,omitempty"`
	Bucket string `json:"bucket,omitempty"`
	App    string `json:"app,omitempty"`
	Prefix string `json:"prefix,omitempty"`
}

// AgentTeamMember is a hosted agent of a team. Shared is one the team's own
// gregale.yaml doesn't declare; its version is chosen when the team starts.
// Outside is a role of an agent that runs elsewhere, which Agent then names.
type AgentTeamMember struct {
	Agent   string `json:"agent"`
	Shared  bool   `json:"shared,omitempty"`
	Outside bool   `json:"outside,omitempty"`
	MaxRuns int    `json:"max_runs"`
}

// AgentTeamTask is one task a team starts with. Needs names other tasks by
// key, or every task a planner adds as "<key>.tasks".
type AgentTeamTask struct {
	Key          string          `json:"key"`
	Title        string          `json:"title"`
	Agent        string          `json:"agent"`
	Brief        string          `json:"brief"`
	Needs        []string        `json:"needs,omitempty"`
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	OutputFiles  []string        `json:"output_files,omitempty"`
	Plan         *AgentTaskPlan  `json:"plan,omitempty"`
	// Reviews is the key of the task this one checks. A result that doesn't
	// meet Approve sends that task back, at most Rounds times.
	Reviews string           `json:"reviews,omitempty"`
	Approve *AgentTestExpect `json:"approve,omitempty"`
	Rounds  int              `json:"rounds,omitempty"`
}

// AgentTaskPlan lets a task add others from its result: who may get them,
// and how many it may add.
type AgentTaskPlan struct {
	Agents   []string `json:"agents"`
	MaxTasks int      `json:"max_tasks"`
}

// AgentPlannedTask is one task of a planner's result, {"tasks": [...]}.
// Needs names other tasks of the same result by key.
type AgentPlannedTask struct {
	Key   string   `json:"key,omitempty"`
	Title string   `json:"title"`
	Brief string   `json:"brief,omitempty"`
	Agent string   `json:"agent"`
	Needs []string `json:"needs,omitempty"`
}

// AgentTeam is a team an app has released.
type AgentTeam struct {
	Name       string              `json:"name"`
	Version    int                 `json:"version"`
	Definition AgentTeamDefinition `json:"definition"`
}

type AgentTeamList struct {
	Items []AgentTeam `json:"items"`
}

// AgentTeamRole is an outside role of a team and who a person invited for it.
type AgentTeamRole struct {
	Role string `json:"role"`
	// Kind is key or profile; it and the other fields are empty while the
	// role is open. Name is the key's label, or the person whose login it is.
	Kind      string     `json:"kind,omitempty"`
	Name      string     `json:"name,omitempty"`
	InvitedAt *time.Time `json:"invited_at,omitempty"`
	// Usable is false when the key was revoked or its account lost access.
	Usable bool `json:"usable"`
	// Undeclared marks an invitation for a role the released team no longer
	// has.
	Undeclared bool `json:"undeclared,omitempty"`
}

type AgentTeamRoleList struct {
	Items []AgentTeamRole `json:"items"`
}

// FillAgentTeamRoleRequest names exactly one: an API key, or the caller's own
// login.
type FillAgentTeamRoleRequest struct {
	KeyID string `json:"key_id,omitempty"`
	Self  bool   `json:"self,omitempty"`
}

// StartAgentTeamRequest starts a team. BudgetCents can only lower the
// team's own budget; 0 keeps it.
type StartAgentTeamRequest struct {
	Inputs      json.RawMessage `json:"inputs,omitempty"`
	Title       string          `json:"title,omitempty"`
	BudgetCents int64           `json:"budget_cents,omitempty"`
}

// AgentMissionTeam is the team that started a mission. Result is set once
// its result task is done.
type AgentMissionTeam struct {
	App        string          `json:"app"`
	Name       string          `json:"name"`
	Version    int             `json:"version"`
	Inputs     json.RawMessage `json:"inputs,omitempty"`
	ResultTask int             `json:"result_task"`
	Result     json.RawMessage `json:"result,omitempty"`
	// Trigger is the kind of trigger that started the team, empty when a
	// person or program did. PullRequest is the one it is about, whose commit
	// Commit the team's runs get.
	Trigger     string                `json:"trigger,omitempty"`
	PullRequest *AgentTeamPullRequest `json:"pull_request,omitempty"`
	// Deliveries say what became of each of the team's deliveries once the
	// mission has finished.
	Deliveries []AgentRunDelivery `json:"deliveries,omitempty"`
}

// AgentTeamPullRequest is the pull request a team works on.
type AgentTeamPullRequest struct {
	Repository string `json:"repository"`
	Number     int64  `json:"number"`
	Commit     string `json:"commit"`
}

func agentTeamsPath(app string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/agent-teams"
}

// ListAgentTeams calls GET /v1/apps/{slug}/agent-teams.
func (c *Client) ListAgentTeams(ctx context.Context, app string) (AgentTeamList, error) {
	var out AgentTeamList
	return out, c.do(ctx, http.MethodGet, agentTeamsPath(app), nil, &out)
}

// StartAgentTeam calls POST /v1/apps/{slug}/agent-teams/{name}/missions. The
// same idempotency key returns the mission it started.
func (c *Client) StartAgentTeam(ctx context.Context, app, name, idempotencyKey string, req StartAgentTeamRequest) (AgentMission, error) {
	var out AgentMission
	return out, c.doWithClientAndHeadersAndIdempotencyKey(ctx, c.http, http.MethodPost, agentTeamsPath(app)+"/"+url.PathEscape(name)+"/missions", req, &out, idempotencyKey, nil)
}

func agentTeamRolesPath(app, team string) string {
	return agentTeamsPath(app) + "/" + url.PathEscape(team) + "/roles"
}

// ListAgentTeamRoles calls GET /v1/apps/{slug}/agent-teams/{name}/roles.
func (c *Client) ListAgentTeamRoles(ctx context.Context, app, team string) (AgentTeamRoleList, error) {
	var out AgentTeamRoleList
	return out, c.do(ctx, http.MethodGet, agentTeamRolesPath(app, team), nil, &out)
}

// FillAgentTeamRole calls PUT /v1/apps/{slug}/agent-teams/{name}/roles/{role}.
func (c *Client) FillAgentTeamRole(ctx context.Context, app, team, role string, req FillAgentTeamRoleRequest) (AgentTeamRole, error) {
	var out AgentTeamRole
	return out, c.do(ctx, http.MethodPut, agentTeamRolesPath(app, team)+"/"+url.PathEscape(role), req, &out)
}

// OpenAgentTeamRole calls DELETE /v1/apps/{slug}/agent-teams/{name}/roles/{role}.
func (c *Client) OpenAgentTeamRole(ctx context.Context, app, team, role string) error {
	return c.do(ctx, http.MethodDelete, agentTeamRolesPath(app, team)+"/"+url.PathEscape(role), nil, nil)
}
