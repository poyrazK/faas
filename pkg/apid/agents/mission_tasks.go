package agents

// ADR-20261225073835 slice 1: missions started from the API, their
// participants, tasks and feed. The server gates these routes on the
// agent_missions and agent_mission_tasks flags before calling them.
import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type missionTaskStore interface {
	missionOwnerStore
	MissionOrgForStart(ctx context.Context, accountID, slug string) (string, error)
	StartRootlessMission(ctx context.Context, in agentstore.RootlessMissionStart, now time.Time) (agentstore.MissionView, error)
	FinishRootlessMission(ctx context.Context, a agentstore.MissionActor, id string, now time.Time) (agentstore.MissionView, error)
	ReadableMission(ctx context.Context, a agentstore.MissionActor, id string) (string, error)
	ManagedMission(ctx context.Context, a agentstore.MissionActor, id string) (string, error)
	ReadableMissions(ctx context.Context, a agentstore.MissionActor, stateFilter, before string, limit int, now time.Time) ([]agentstore.MissionView, error)
	MissionParticipants(ctx context.Context, a agentstore.MissionActor, id string) ([]agentstore.MissionParticipant, error)
	InviteToMission(ctx context.Context, a agentstore.MissionActor, id string, in agentstore.MissionInvite, now time.Time) (agentstore.MissionParticipant, error)
	RemoveMissionParticipant(ctx context.Context, a agentstore.MissionActor, id, name string, now time.Time) error
	CreateMissionTasks(ctx context.Context, id string, a agentstore.MissionActor, in []agentstore.MissionTaskInput, now time.Time) ([]agentstore.MissionTask, error)
	MissionTasks(ctx context.Context, id string, a agentstore.MissionActor, f agentstore.TaskFilter) ([]agentstore.MissionTask, error)
	MissionTaskByNumber(ctx context.Context, id string, a agentstore.MissionActor, number int) (agentstore.MissionTaskDetail, error)
	MissionTaskMessages(ctx context.Context, id string, a agentstore.MissionActor, number int, after int64, limit int) ([]agentstore.MissionTaskMessage, error)
	ClaimMissionTask(ctx context.Context, id string, a agentstore.MissionActor, in agentstore.TaskClaimRequest, now time.Time) (*agentstore.MissionTaskHold, error)
	ChangeMissionTask(ctx context.Context, id string, a agentstore.MissionActor, in agentstore.TaskChangeRequest, now time.Time) (agentstore.MissionTask, error)
	RedactTaskMessage(ctx context.Context, id string, a agentstore.MissionActor, number int, seq int64, now time.Time) (agentstore.MissionTaskMessage, error)
	MissionFeed(ctx context.Context, id string, a agentstore.MissionActor, cursor string, limit int, now time.Time) ([]agentstore.MissionFeedItem, string, agentstore.Mission, error)
}

var _ missionTaskStore = (*agentstore.Store)(nil)

func (h *Handler) missionTasks(w http.ResponseWriter) (missionTaskStore, bool) {
	s, ok := h.Store.(missionTaskStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("mission tasks are unavailable on this control-plane host"))
	}
	return s, ok
}

// missionActor is who the request acts as. A sign-in (a browser session or
// the key `gregale login` made) is a person; every other credential is a
// key, and an agent's key sees only missions it was added to.
func missionActor(r *http.Request, acct state.Account, as string) (agentstore.MissionActor, *api.Problem) {
	a := agentstore.MissionActor{AccountID: acct.ID, Profile: as}
	p, ok := httpkit.PrincipalFrom(r)
	if !ok || p.Key == nil {
		a.Person = true
		return a, nil
	}
	k := p.Key
	if (k.Label == api.CLILoginKeyLabel || k.Label == api.SignInKeyLabel) && k.AppID == "" && !k.ProjectLimited {
		a.Person = true
		return a, nil
	}
	if as != "" {
		return a, api.ErrValidation("as names a profile of a person's own login; a key takes part under its own name")
	}
	a.KeyPrincipal, a.KeyName = k.RunsPrincipalID, k.Label
	a.AgentKey = k.RunsPrincipalID == "" || k.AppID != "" || k.ProjectLimited || k.Label == api.MCPLoginKeyLabel || slices.Contains(k.Scopes, api.ScopeAgent)
	return a, nil
}

// missionReader returns the account whose mission the request reads. With
// mission tasks released, people in the mission's organization read it too,
// and an agent's key only reads missions it was added to.
func (h *Handler) missionReader(r *http.Request, acct state.Account) (string, error) {
	store, a, on := h.missionAccess(r, acct)
	if !on {
		return acct.ID, nil
	}
	return store.ReadableMission(r.Context(), a, r.PathValue("id"))
}

// missionManager is missionReader for cancelling the mission and raising
// its budget.
func (h *Handler) missionManager(r *http.Request, acct state.Account, peopleOnly bool) (string, error) {
	store, a, on := h.missionAccess(r, acct)
	if !on {
		return acct.ID, nil
	}
	owner, err := store.ManagedMission(r.Context(), a, r.PathValue("id"))
	if err == nil && peopleOnly && a.AgentKey {
		return "", agentstore.ErrMissionPeopleOnly
	}
	return owner, err
}

func (h *Handler) missionAccess(r *http.Request, acct state.Account) (missionTaskStore, agentstore.MissionActor, bool) {
	store, ok := h.Store.(missionTaskStore)
	if !ok || h.MissionTasksReleased == nil || !h.MissionTasksReleased(r, acct) {
		return nil, agentstore.MissionActor{}, false
	}
	a, _ := missionActor(r, acct, "")
	return store, a, true
}

// missionProblem maps a mission store error to the API.
func (h *Handler) missionProblem(acct state.Account, operation string, err error) *api.Problem {
	var refusal *agentstore.MissionRefusal
	var result *agentstore.TaskResultError
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &refusal):
		code, title := api.CodeAgentMissionLimit, "Mission limit reached"
		if refusal.Code == agentstore.MissionBudgetReached {
			code, title = api.CodeAgentMissionBudgetReached, "Mission budget reached"
		}
		status := http.StatusConflict
		if refusal.Code == "mission_rate_limited" {
			status = http.StatusTooManyRequests
		}
		return api.NewProblem(status, code, title, err.Error())
	case errors.As(err, &result):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentMissionTaskResultInvalid, "Result does not match", err.Error())
	case errors.Is(err, errMissionFilesOff):
		return api.ErrCapacity("files are unavailable on this control-plane host")
	case errors.As(err, &limit):
		return api.NewProblem(http.StatusConflict, api.CodeAgentMissionLimit, "Mission limit reached", err.Error())
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Mission or task not found", "you can read no such mission, task, message, file or participant")
	case errors.Is(err, agentstore.ErrMissionClosed):
		return api.NewProblem(http.StatusConflict, api.CodeAgentMissionClosed, "Mission already ended", err.Error())
	case errors.Is(err, agentstore.ErrTaskClaimLost):
		return api.NewProblem(http.StatusConflict, api.CodeAgentMissionTaskClaimLost, "Claim lost", err.Error())
	case errors.Is(err, agentstore.ErrTaskState), errors.Is(err, agentstore.ErrParticipantTaken):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Conflict", err.Error())
	case errors.Is(err, agentstore.ErrMissionReadOnly), errors.Is(err, agentstore.ErrMissionManage), errors.Is(err, agentstore.ErrMissionPeopleOnly),
		errors.Is(err, agentstore.ErrTaskNotYours), errors.Is(err, agentstore.ErrFileNotYours):
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Not allowed", err.Error())
	case errors.Is(err, agentstore.ErrMissionInput), errors.Is(err, agentstore.ErrMissionProfile), errors.Is(err, agentstore.ErrMissionBudget), errors.Is(err, errMissionArgs):
		return api.ErrValidation(err.Error())
	}
	return h.problem(acct, operation, err)
}

// missionTask serves one task route: fn answers with a body or an error.
func (h *Handler) missionTask(w http.ResponseWriter, r *http.Request, acct state.Account, operation, as string, fn func(missionTaskStore, agentstore.MissionActor) (any, error)) {
	store, ok := h.missionTasks(w)
	if !ok {
		return
	}
	a, prob := missionActor(r, acct, as)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	body, err := fn(store, a)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, operation, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, body)
}

// StartMission handles POST /v1/agent-missions.
func (h *Handler) StartMission(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	var req api.StartAgentMissionRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a title and budget_cents"))
		return
	}
	h.missionTask(w, r, acct, "agent_mission.start", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		in, err := startRootless(req)
		if err != nil {
			return nil, err
		}
		in.Actor, in.OrgID = a, orgID
		if req.Org != "" {
			if !a.Person {
				return nil, agentstore.ErrMissionPeopleOnly
			}
			if in.OrgID, err = store.MissionOrgForStart(r.Context(), acct.ID, req.Org); err != nil {
				return nil, err
			}
		}
		v, err := store.StartRootlessMission(r.Context(), in, h.now().UTC().Truncate(time.Microsecond))
		if err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.started", acct, map[string]any{"mission_id": v.ID, "budget_cents": v.BudgetCents, "org_id": in.OrgID})
		out := missionAPI(v)
		if h.MissionPageBase != "" {
			out.PageURL = h.MissionPageBase + v.ID
		}
		return out, nil
	})
}

func startRootless(req api.StartAgentMissionRequest) (agentstore.RootlessMissionStart, error) {
	in := agentstore.RootlessMissionStart{BudgetCents: req.BudgetCents}
	title, err := missionTitle(req.Title)
	if err != nil {
		return in, err
	}
	if req.BudgetCents < 1 || req.BudgetCents > api.AgentMissionMaxBudgetCents {
		return in, missionInput("budget_cents is required, 1-%d", api.AgentMissionMaxBudgetCents)
	}
	in.Title, in.Limits.AllowRevisits = title, req.AllowRevisits
	l, seconds := &in.Limits, 0
	for _, f := range []struct {
		to            *int
		v, def, limit int
		name          string
	}{
		{&l.MaxDepth, req.MaxDepth, api.AgentMissionDefaultDepth, api.AgentMissionMaxDepth, "max_depth"},
		{&l.MaxThreads, req.MaxThreads, api.AgentMissionDefaultThreads, api.AgentMissionMaxThreads, "max_threads"},
		{&l.MaxHandoffs, req.MaxHandoffs, api.AgentMissionDefaultHandoffs, api.AgentMissionMaxHandoffs, "max_handoffs"},
		{&l.MaxJobs, req.MaxJobs, api.AgentMissionDefaultJobs, api.AgentMissionMaxJobs, "max_jobs"},
		{&seconds, req.DeadlineSeconds, api.AgentMissionDefaultSeconds, api.AgentMissionMaxSeconds, "deadline_seconds"},
	} {
		if f.v < 0 || f.v > f.limit {
			return in, missionInput("%s must be 1-%d", f.name, f.limit)
		}
		if *f.to = f.v; f.v == 0 {
			*f.to = f.def
		}
	}
	in.Lifetime = time.Duration(seconds) * time.Second
	return in, nil
}

func missionInput(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{agentstore.ErrMissionInput}, args...)...)
}

func (h *Handler) missionAudit(r *http.Request, action string, acct state.Account, fields map[string]any) {
	if h.Audit != nil {
		h.Audit(r.Context(), action, acct.ID, fields)
	}
}

// FinishMission handles POST /v1/agent-missions/{id}/finish.
func (h *Handler) FinishMission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.finish", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		v, err := store.FinishRootlessMission(r.Context(), a, r.PathValue("id"), h.now())
		if err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.finished", acct, map[string]any{"mission_id": v.ID})
		return missionAPI(v), nil
	})
}

// ListMissionParticipants handles GET /v1/agent-missions/{id}/participants.
func (h *Handler) ListMissionParticipants(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.participants", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		items, err := store.MissionParticipants(r.Context(), a, r.PathValue("id"))
		return api.AgentMissionParticipantList{Items: items}, err
	})
}

// AddMissionParticipant handles POST /v1/agent-missions/{id}/participants.
func (h *Handler) AddMissionParticipant(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.AddAgentMissionParticipantRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected one of as, key_id, app and agent"))
		return
	}
	h.missionTask(w, r, acct, "agent_mission.invite", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		var p agentstore.MissionParticipant
		var err error
		if req.Agent != "" {
			p, err = h.addMissionWorker(r.Context(), a, r.PathValue("id"), req)
		} else {
			p, err = store.InviteToMission(r.Context(), a, r.PathValue("id"), agentstore.MissionInvite{Profile: req.As, KeyID: req.KeyID, App: req.App, Name: req.Name}, h.now())
		}
		if err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.participant_added", acct, map[string]any{"mission_id": r.PathValue("id"), "name": p.Name, "kind": p.Kind})
		return p, nil
	})
}

// RemoveMissionParticipant handles DELETE
// /v1/agent-missions/{id}/participants/{name}.
func (h *Handler) RemoveMissionParticipant(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.remove", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		name := r.PathValue("name")
		if err := store.RemoveMissionParticipant(r.Context(), a, r.PathValue("id"), name, h.now()); err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.participant_removed", acct, map[string]any{"mission_id": r.PathValue("id"), "name": name})
		return struct{}{}, nil
	})
}

// CreateMissionTasks handles POST /v1/agent-missions/{id}/tasks.
func (h *Handler) CreateMissionTasks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateAgentMissionTasksRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected {\"tasks\": [{\"title\": …}]}"))
		return
	}
	in := make([]agentstore.MissionTaskInput, 0, len(req.Tasks))
	for _, t := range req.Tasks {
		in = append(in, agentstore.MissionTaskInput(t))
	}
	h.missionTask(w, r, acct, "agent_mission.task_create", req.As, func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		items, err := store.CreateMissionTasks(r.Context(), r.PathValue("id"), a, in, h.now())
		return api.AgentMissionTaskList{Items: items}, err
	})
}

// ListMissionTasks handles GET /v1/agent-missions/{id}/tasks.
func (h *Handler) ListMissionTasks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	q := r.URL.Query()
	f := agentstore.TaskFilter{State: q.Get("state"), Limit: api.AgentMissionTaskPageSize + 1}
	if raw := q.Get("labels"); raw != "" {
		f.Labels = strings.Split(raw, ",")
	}
	after, prob := queryInt(r, "after")
	if prob == nil && f.State != "" && !slices.Contains(api.AgentMissionTaskStates, f.State) {
		prob = api.ErrValidation("state is not a task state")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	f.After = int(min(after, math.MaxInt32))
	h.missionTask(w, r, acct, "agent_mission.tasks", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		rows, err := store.MissionTasks(r.Context(), r.PathValue("id"), a, f)
		out := api.AgentMissionTaskList{Items: rows}
		if len(rows) > api.AgentMissionTaskPageSize {
			out.Items = rows[:api.AgentMissionTaskPageSize]
			out.NextAfter = out.Items[len(out.Items)-1].Number
		}
		return out, err
	})
}

func queryInt(r *http.Request, name string) (int64, *api.Problem) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, api.ErrValidation(name + " must be a non-negative integer")
	}
	return n, nil
}

// taskNumber is the {number} of a task route; 0 matches no task.
func taskNumber(r *http.Request) int {
	n, err := strconv.ParseInt(r.PathValue("number"), 10, 32)
	if err != nil || n < 1 {
		return 0
	}
	return int(n)
}

// GetMissionTask handles GET /v1/agent-missions/{id}/tasks/{number}.
func (h *Handler) GetMissionTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.missionTask(w, r, acct, "agent_mission.task", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		return store.MissionTaskByNumber(r.Context(), r.PathValue("id"), a, taskNumber(r))
	})
}

// MissionTaskMessages handles GET
// /v1/agent-missions/{id}/tasks/{number}/messages.
func (h *Handler) MissionTaskMessages(w http.ResponseWriter, r *http.Request, acct state.Account) {
	after, prob := queryInt(r, "after")
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.missionTask(w, r, acct, "agent_mission.task_messages", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		rows, err := store.MissionTaskMessages(r.Context(), r.PathValue("id"), a, taskNumber(r), after, api.AgentMissionTaskPageSize+1)
		out := api.AgentMissionTaskMessageList{Messages: rows}
		if len(rows) > api.AgentMissionTaskPageSize {
			out.Messages = rows[:api.AgentMissionTaskPageSize]
			out.NextAfter = out.Messages[len(out.Messages)-1].Seq
		}
		return out, err
	})
}

// RedactMissionTaskMessage handles DELETE
// /v1/agent-missions/{id}/tasks/{number}/messages/{seq}.
func (h *Handler) RedactMissionTaskMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("seq must be a message's seq"))
		return
	}
	h.missionTask(w, r, acct, "agent_mission.task_redact", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		m, err := store.RedactTaskMessage(r.Context(), r.PathValue("id"), a, taskNumber(r), seq, h.now())
		if err != nil {
			return nil, err
		}
		h.missionAudit(r, "agent_mission.message_redacted", acct, map[string]any{"mission_id": r.PathValue("id"), "task": m.Task, "seq": m.Seq})
		return m, nil
	})
}

// ClaimMissionTask handles POST /v1/agent-missions/{id}/claims. The claim
// token is shown once, so a retry never replays it.
func (h *Handler) ClaimMissionTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ClaimAgentMissionTaskRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a task number, or labels to match"))
		return
	}
	httpkit.SkipIdempotentReplay(w)
	h.missionTask(w, r, acct, "agent_mission.task_claim", req.As, func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		if req.Number < 0 || req.Number > api.AgentMissionMaxJobs {
			return nil, agentstore.ErrNotFound
		}
		hold, err := store.ClaimMissionTask(r.Context(), r.PathValue("id"), a, agentstore.TaskClaimRequest{Number: req.Number, Labels: req.Labels, Lease: leaseSeconds(req.LeaseSeconds)}, h.now())
		return api.AgentMissionTaskClaimResponse{Claim: hold}, err
	})
}

// leaseSeconds bounds the conversion; the store checks the range.
func leaseSeconds(n int) time.Duration {
	return time.Duration(min(max(n, -1), api.AgentMissionTaskMaxLease+1)) * time.Second
}

// ChangeMissionTask handles POST
// /v1/agent-missions/{id}/tasks/{number}/{action}.
func (h *Handler) ChangeMissionTask(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.ChangeAgentMissionTaskRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected a JSON object with the action's fields"))
		return
	}
	action := r.PathValue("action")
	if !slices.Contains(agentstore.TaskActions, action) {
		api.WriteProblem(w, notFound("agent_mission.task_action"))
		return
	}
	h.missionTask(w, r, acct, "agent_mission.task_"+action, req.As, func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		cost, err := costMillicents(req.CostUSD)
		if err != nil {
			return nil, err
		}
		return store.ChangeMissionTask(r.Context(), r.PathValue("id"), a, agentstore.TaskChangeRequest{Number: taskNumber(r), Action: action, Token: req.Token,
			Text: req.Text, Result: req.Result, Lease: leaseSeconds(req.LeaseSeconds), CostMillicents: cost}, h.now())
	})
}

// costMillicents rounds a reported cost up, so a small cost still counts.
func costMillicents(usd *float64) (*int64, error) {
	if usd == nil {
		return nil, nil
	}
	if math.IsNaN(*usd) || *usd < 0 || *usd > api.AgentMissionReportedMaxCents/100 {
		return nil, missionInput("cost_usd must be between 0 and %d", api.AgentMissionReportedMaxCents/100)
	}
	// Round first: 0.07*100000 is a hair over 7000.
	n := int64(math.Ceil(math.Round(*usd*100*float64(api.MillicentsPerCent)*1000) / 1000))
	return &n, nil
}

// missionFeedPoll is how often a waiting feed request reads again.
const missionFeedPoll = time.Second

// MissionFeed handles GET /v1/agent-missions/{id}/feed?after=&wait=.
func (h *Handler) MissionFeed(w http.ResponseWriter, r *http.Request, acct state.Account) {
	wait, prob := queryInt(r, "wait")
	if prob == nil && wait > api.AgentMissionFeedMaxWaitSeconds {
		prob = api.ErrValidation("wait must be at most " + strconv.Itoa(api.AgentMissionFeedMaxWaitSeconds) + " seconds")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.missionTask(w, r, acct, "agent_mission.feed", "", func(store missionTaskStore, a agentstore.MissionActor) (any, error) {
		return h.waitForFeed(r.Context(), store, a, r.PathValue("id"), r.URL.Query().Get("after"), time.Duration(wait)*time.Second)
	})
}

// waitForFeed reads the feed until it has items, the mission has ended or
// the wait is over. Access is checked on every read.
func (h *Handler) waitForFeed(ctx context.Context, store missionTaskStore, a agentstore.MissionActor, id, after string, wait time.Duration) (api.AgentMissionFeed, error) {
	deadline := time.Now().Add(wait)
	for {
		items, next, m, err := store.MissionFeed(ctx, id, a, after, api.AgentMissionTaskPageSize, h.now())
		out := api.AgentMissionFeed{MissionState: m.State, Items: items, Next: next}
		if after == api.AgentMissionFeedLatest {
			after = next // what happens during the wait comes after it
		}
		settled := m.State != agentstore.MissionOpen && h.now().Sub(m.FinishedAt) > (api.AgentMissionFeedSettleSeconds+1)*time.Second
		if err != nil || len(items) > 0 || settled || !time.Now().Before(deadline) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, nil
		case <-time.After(missionFeedPoll):
		}
	}
}
