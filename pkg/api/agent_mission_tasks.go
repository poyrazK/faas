package api

// ADR-20261225073835 slice 1: missions anyone in an organization can start,
// and tasks that people and invited agents claim. In preview behind the
// agent_mission_tasks flag, so these routes stay out of the public OpenAPI
// spec, like the other mission routes.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AgentMissionTaskStates are the values of AgentMissionTask.State.
var AgentMissionTaskStates = []string{"waiting", "ready", "claimed", "blocked", "done", "failed", "cancelled"}

// StartAgentMissionRequest starts a mission. Limits left at 0 take their
// defaults.
type StartAgentMissionRequest struct {
	Title       string `json:"title"`
	BudgetCents int64  `json:"budget_cents"`
	// Org is the slug of the organization whose people may read the mission.
	// Empty means the organization of the request, or only you.
	Org             string `json:"org,omitempty"`
	DeadlineSeconds int    `json:"deadline_seconds,omitempty"`
	MaxDepth        int    `json:"max_depth,omitempty"`
	MaxThreads      int    `json:"max_threads,omitempty"`
	MaxHandoffs     int    `json:"max_handoffs,omitempty"`
	MaxJobs         int    `json:"max_jobs,omitempty"`
	AllowRevisits   bool   `json:"allow_revisits,omitempty"`
}

// AgentMissionParticipant is someone who works on a mission: a person, a
// profile (a named agent on the login of the person in Via), an API key, or
// a hosted app, or a hosted agent whose runs take tasks.
type AgentMissionParticipant struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Via      string    `json:"via,omitempty"`
	AddedBy  string    `json:"added_by,omitempty"`
	JoinedAt time.Time `json:"joined_at"`
	// Agent, Labels and MaxRuns are a hosted agent's: which tasks it takes
	// and how many at once. Stopped says why it takes no more.
	Agent   string   `json:"agent,omitempty"`
	Labels  []string `json:"labels,omitempty"`
	MaxRuns int      `json:"max_runs,omitempty"`
	Stopped string   `json:"stopped,omitempty"`
}

// AddAgentMissionParticipantRequest names exactly one of As, KeyID, App and
// Agent.
type AddAgentMissionParticipantRequest struct {
	// As joins under a name on the caller's own login.
	As    string `json:"as,omitempty"`
	KeyID string `json:"key_id,omitempty"`
	App   string `json:"app,omitempty"`
	// Agent is a hosted agent whose runs take tasks with every one of
	// Labels, up to MaxRuns at once (default 1).
	Agent   string   `json:"agent,omitempty"`
	Labels  []string `json:"labels,omitempty"`
	MaxRuns int      `json:"max_runs,omitempty"`
	// Name overrides the key's label, the app's slug or the agent's name.
	Name string `json:"name,omitempty"`
}

type AgentMissionParticipantList struct {
	Items []AgentMissionParticipant `json:"items"`
}

// AgentMissionTaskInput is one task to create. Needs names other tasks by
// number, or by Key within the same request.
type AgentMissionTaskInput struct {
	Key          string          `json:"key,omitempty" yaml:"key"`
	Title        string          `json:"title" yaml:"title"`
	Brief        string          `json:"brief,omitempty" yaml:"brief"`
	Labels       []string        `json:"labels,omitempty" yaml:"labels"`
	Needs        []string        `json:"needs,omitempty" yaml:"needs"`
	Assignee     string          `json:"assignee,omitempty" yaml:"assignee"`
	ResultSchema json.RawMessage `json:"result_schema,omitempty" yaml:"-"`
	// OutputFiles names files that must be on the task before it can be
	// completed.
	OutputFiles []string `json:"output_files,omitempty" yaml:"output_files"`
}

// CreateAgentMissionTasksRequest creates every task or none.
type CreateAgentMissionTasksRequest struct {
	As    string                  `json:"as,omitempty"`
	Tasks []AgentMissionTaskInput `json:"tasks"`
}

// AgentMissionTaskList is a page of tasks by number; NextAfter continues it.
type AgentMissionTaskList struct {
	Items     []AgentMissionTask `json:"items"`
	NextAfter int                `json:"next_after,omitempty"`
}

// ClaimAgentMissionTaskRequest asks for a task by number, or for the oldest
// ready one with every label.
type ClaimAgentMissionTaskRequest struct {
	As           string   `json:"as,omitempty"`
	Number       int      `json:"number,omitempty"`
	Labels       []string `json:"labels,omitempty"`
	LeaseSeconds int      `json:"lease_seconds,omitempty"`
}

// AgentMissionTaskClaimResponse has no claim when no task matches now.
type AgentMissionTaskClaimResponse struct {
	Claim *AgentMissionTaskHold `json:"claim"`
}

// ChangeAgentMissionTaskRequest is the body of every task action. Token is
// the claim's; renew, complete, fail, block and release need it.
type ChangeAgentMissionTaskRequest struct {
	As           string          `json:"as,omitempty"`
	Token        string          `json:"token,omitempty"`
	Text         string          `json:"text,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	LeaseSeconds int             `json:"lease_seconds,omitempty"`
	// CostUSD is what the claim has cost so far outside Gregale. It counts
	// toward the mission's budget and is never billed.
	CostUSD *float64 `json:"cost_usd,omitempty"`
}

// AgentMissionTaskMessageList is a page of a task's thread; NextAfter
// continues it.
type AgentMissionTaskMessageList struct {
	Messages  []AgentMissionTaskMessage `json:"messages"`
	NextAfter int64                     `json:"next_after,omitempty"`
}

// AgentMissionFeedItem is a timeline event or a task message.
type AgentMissionFeedItem struct {
	Event   *AgentMissionEvent       `json:"event,omitempty"`
	Message *AgentMissionTaskMessage `json:"message,omitempty"`
}

// AgentMissionFeed is what happened after a cursor. Next continues it, also
// when there are no items yet.
type AgentMissionFeed struct {
	MissionState string                 `json:"mission_state"`
	Items        []AgentMissionFeedItem `json:"items"`
	Next         string                 `json:"next"`
}

// AgentMissionTask is a task as its mission's readers see it.
type AgentMissionTask struct {
	Number       int             `json:"number"`
	Title        string          `json:"title"`
	Brief        string          `json:"brief,omitempty"`
	Labels       []string        `json:"labels"`
	Needs        []int           `json:"needs"`
	Assignee     string          `json:"assignee,omitempty"`
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	OutputFiles  []string        `json:"output_files,omitempty"`
	State        string          `json:"state"`
	CreatedBy    string          `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	Attempts     int             `json:"attempts"`
	ClaimNumber  int             `json:"claim_number"`
	ClaimedBy    string          `json:"claimed_by,omitempty"`
	LeaseUntil   time.Time       `json:"lease_until,omitzero"`
	Result       json.RawMessage `json:"result,omitempty"`
	FinishedAt   time.Time       `json:"finished_at,omitzero"`
	// Tasks of a team (ADR-20261229103500). AddedBy is the planner that added
	// the task, NeedsPlans the planners whose every task it waits for, and
	// Plan what it may add itself. Reviews is the task it checks: a result
	// that doesn't meet Approve sends that task back. Round counts how often
	// it did; above MaxRounds a person decides.
	AddedBy    int              `json:"added_by,omitempty"`
	NeedsPlans []int            `json:"needs_plans,omitempty"`
	Plan       *AgentTaskPlan   `json:"plan,omitempty"`
	Reviews    int              `json:"reviews,omitempty"`
	Approve    *AgentTestExpect `json:"approve,omitempty"`
	MaxRounds  int              `json:"max_rounds,omitempty"`
	Round      int              `json:"round,omitempty"`
}

// AgentMissionTaskMessage is one entry of a task's thread. Its body is text a
// person or an agent wrote; it grants nothing.
type AgentMissionTaskMessage struct {
	Seq        int64     `json:"seq"`
	Task       int       `json:"task"`
	Kind       string    `json:"kind"`
	State      string    `json:"state,omitempty"`
	Author     string    `json:"author"`
	AuthorKind string    `json:"author_kind"`
	Body       string    `json:"body,omitempty"`
	At         time.Time `json:"at"`
	Redacted   bool      `json:"redacted,omitempty"`
}

// AgentMissionTaskClaim is one time someone held a task.
type AgentMissionTaskClaim struct {
	Number      int       `json:"number"`
	Participant string    `json:"participant"`
	ClaimedAt   time.Time `json:"claimed_at"`
	EndedAt     time.Time `json:"ended_at,omitzero"`
	Outcome     string    `json:"outcome,omitempty"`
	// RunID is the hosted agent run that worked on the claim.
	RunID string `json:"run_id,omitempty"`
	// ReportedMillicents is nil when the holder reported no cost.
	ReportedMillicents *int64 `json:"reported_millicents,omitempty"`
}

// AgentMissionFile is a file on a task. A person or an agent wrote its name
// and contents.
type AgentMissionFile struct {
	Task       int       `json:"task"`
	Name       string    `json:"name"`
	Bytes      int64     `json:"bytes"`
	SHA256     string    `json:"sha256"`
	Author     string    `json:"author"`
	AuthorKind string    `json:"author_kind"`
	CreatedAt  time.Time `json:"created_at"`
}

// AgentMissionTaskDetail is a task with its claims and the results of the tasks
// it needed. Files are its own and those of the tasks it needed.
type AgentMissionTaskDetail struct {
	AgentMissionTask
	Claims      []AgentMissionTaskClaim `json:"claims"`
	NeedResults []AgentMissionTask      `json:"need_results"`
	Files       []AgentMissionFile      `json:"files"`
}

// AgentMissionTaskHold is a new claim. Token is shown once.
type AgentMissionTaskHold struct {
	Task  AgentMissionTaskDetail `json:"task"`
	Token string                 `json:"token"`
}

// FileSizeText writes a file's size for people.
func FileSizeText(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func missionPath(id string, parts ...string) string {
	path := "/v1/agent-missions/" + url.PathEscape(id)
	for _, p := range parts {
		path += "/" + url.PathEscape(p)
	}
	return path
}

// StartAgentMission starts a mission. A retry with the same key returns the
// same mission.
func (c *Client) StartAgentMission(ctx context.Context, idempotencyKey string, in StartAgentMissionRequest) (AgentMission, error) {
	var out AgentMission
	return out, c.doWithClientAndHeadersAndIdempotencyKey(ctx, c.http, http.MethodPost, "/v1/agent-missions", in, &out, idempotencyKey, nil)
}

func (c *Client) FinishAgentMission(ctx context.Context, id string) (AgentMission, error) {
	var out AgentMission
	return out, c.do(ctx, http.MethodPost, missionPath(id, "finish"), nil, &out)
}

func (c *Client) ListAgentMissionParticipants(ctx context.Context, id string) (AgentMissionParticipantList, error) {
	var out AgentMissionParticipantList
	return out, c.do(ctx, http.MethodGet, missionPath(id, "participants"), nil, &out)
}

func (c *Client) AddAgentMissionParticipant(ctx context.Context, id string, in AddAgentMissionParticipantRequest) (AgentMissionParticipant, error) {
	var out AgentMissionParticipant
	return out, c.do(ctx, http.MethodPost, missionPath(id, "participants"), in, &out)
}

func (c *Client) RemoveAgentMissionParticipant(ctx context.Context, id, name string) error {
	return c.do(ctx, http.MethodDelete, missionPath(id, "participants", name), nil, nil)
}

func (c *Client) CreateAgentMissionTasks(ctx context.Context, id string, in CreateAgentMissionTasksRequest) (AgentMissionTaskList, error) {
	var out AgentMissionTaskList
	return out, c.do(ctx, http.MethodPost, missionPath(id, "tasks"), in, &out)
}

func (c *Client) ListAgentMissionTasks(ctx context.Context, id, state string, labels []string, after int) (AgentMissionTaskList, error) {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	if len(labels) > 0 {
		q.Set("labels", strings.Join(labels, ","))
	}
	if after > 0 {
		q.Set("after", strconv.Itoa(after))
	}
	path := missionPath(id, "tasks")
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentMissionTaskList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) GetAgentMissionTask(ctx context.Context, id string, number int) (AgentMissionTaskDetail, error) {
	var out AgentMissionTaskDetail
	return out, c.do(ctx, http.MethodGet, missionPath(id, "tasks", strconv.Itoa(number)), nil, &out)
}

func (c *Client) ListAgentMissionTaskMessages(ctx context.Context, id string, number int, after int64) (AgentMissionTaskMessageList, error) {
	path := missionPath(id, "tasks", strconv.Itoa(number), "messages")
	if after > 0 {
		path += "?after=" + strconv.FormatInt(after, 10)
	}
	var out AgentMissionTaskMessageList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// ClaimAgentMissionTask holds a task, or returns nil when none matches now.
func (c *Client) ClaimAgentMissionTask(ctx context.Context, id string, in ClaimAgentMissionTaskRequest) (*AgentMissionTaskHold, error) {
	var out AgentMissionTaskClaimResponse
	err := c.do(ctx, http.MethodPost, missionPath(id, "claims"), in, &out)
	return out.Claim, err
}

// ChangeAgentMissionTask runs one task action: renew, complete, fail,
// block, release, comment, progress, answer, accept, reopen or cancel.
func (c *Client) ChangeAgentMissionTask(ctx context.Context, id string, number int, action string, in ChangeAgentMissionTaskRequest) (AgentMissionTask, error) {
	var out AgentMissionTask
	return out, c.do(ctx, http.MethodPost, missionPath(id, "tasks", strconv.Itoa(number), action), in, &out)
}

func (c *Client) RedactAgentMissionTaskMessage(ctx context.Context, id string, number int, seq int64) (AgentMissionTaskMessage, error) {
	var out AgentMissionTaskMessage
	return out, c.do(ctx, http.MethodDelete, missionPath(id, "tasks", strconv.Itoa(number), "messages", strconv.FormatInt(seq, 10)), nil, &out)
}

func missionFilePath(id string, number int, name string) string {
	return missionPath(id, "tasks", strconv.Itoa(number), "files", name)
}

// AttachAgentMissionFile puts a file on a task. The same name replaces the
// file that is there.
func (c *Client) AttachAgentMissionFile(ctx context.Context, id string, number int, name, as string, content []byte) (AgentMissionFile, error) {
	var out AgentMissionFile
	path := missionFilePath(id, number, name)
	if as != "" {
		path += "?as=" + url.QueryEscape(as)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+path, bytes.NewReader(content))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := *c.uploadHTTP()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return out, c.doReq(&client, req, &out)
}

// DownloadAgentMissionFile reads a task's file.
func (c *Client) DownloadAgentMissionFile(ctx context.Context, id string, number int, name string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+missionFilePath(id, number, name), nil)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.uploadHTTP().Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBoundedResponse(resp, AgentArtifactMaxBytes)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = apiErrorFromResponse(resp, data)
	}
	return data, err
}

func (c *Client) RemoveAgentMissionFile(ctx context.Context, id string, number int, name, as string) error {
	path := missionFilePath(id, number, name)
	if as != "" {
		path += "?as=" + url.QueryEscape(as)
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// AgentMissionFeedLatest is the cursor of the feed's end: only what happens
// next follows it.
const AgentMissionFeedLatest = "latest"

// GetAgentMissionFeed reads what happened after a cursor, waiting up to
// waitSeconds for something new.
func (c *Client) GetAgentMissionFeed(ctx context.Context, id, after string, waitSeconds int) (AgentMissionFeed, error) {
	q := url.Values{}
	if after != "" {
		q.Set("after", after)
	}
	if waitSeconds > 0 {
		q.Set("wait", strconv.Itoa(waitSeconds))
	}
	path := missionPath(id, "feed")
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentMissionFeed
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// Problem codes of mission routes (ADR-20261225073835).
const (
	// CodeAgentMissionBudgetReached: the mission's spend reached its budget;
	// new tasks and claims wait until a person raises it.
	CodeAgentMissionBudgetReached = "mission_budget_reached"
	// CodeAgentMissionLimit: a limit the mission was started with, or its
	// work rate, refused the request.
	CodeAgentMissionLimit = "mission_limit_reached"
	// CodeAgentMissionClosed: the mission finished, was cancelled or expired.
	CodeAgentMissionClosed = "mission_closed"
	// CodeAgentMissionTaskClaimLost: the caller no longer holds the task.
	// A worker stops its work on it.
	CodeAgentMissionTaskClaimLost = "mission_task_claim_lost"
	// CodeAgentMissionTaskResultInvalid: the result does not match the
	// task's schema. The claim is kept.
	CodeAgentMissionTaskResultInvalid = "mission_task_result_invalid"
)
