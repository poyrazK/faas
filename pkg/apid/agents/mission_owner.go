package agents

// ADR-20261218143724 slice 1b: the account owner's mission routes. The
// server gates them on the agent_missions flag before calling these.
import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type missionOwnerStore interface {
	AccountMissions(ctx context.Context, accountID, stateFilter, before string, limit int, now time.Time) ([]agentstore.MissionView, error)
	AccountMission(ctx context.Context, accountID, id string, now time.Time) (agentstore.MissionView, error)
	AccountMissionTimeline(ctx context.Context, accountID, id string, after int64, limit int) ([]agentstore.MissionEvent, error)
	CancelAccountMission(ctx context.Context, accountID, id string, now time.Time) (agentstore.MissionView, error)
	AccountMissionCosts(ctx context.Context, accountID, id string, now time.Time) (agentstore.MissionView, []agentstore.MissionCost, int64, error)
	RaiseAccountMissionBudget(ctx context.Context, accountID, id string, cents int64, now time.Time) (agentstore.MissionView, error)
	AccountMissionPosts(ctx context.Context, accountID, id, topic string, after int64, limit int) ([]agentstore.MissionPost, error)
}

var _ missionOwnerStore = (*agentstore.Store)(nil)

func (h *Handler) missionOwner(w http.ResponseWriter) (missionOwnerStore, bool) {
	s, ok := h.Store.(missionOwnerStore)
	if !ok || h.MissionsReleased == nil {
		api.WriteProblem(w, api.ErrCapacity("agent missions are unavailable on this control-plane host"))
		return nil, false
	}
	return s, true
}

func missionAPI(v agentstore.MissionView) api.AgentMission {
	l := v.Limits
	return api.AgentMission{ID: v.ID, Title: v.Title, State: v.State, RootApp: v.RootApp, RootThread: v.RootThread,
		Limits: api.AgentMissionLimits{MaxDepth: l.MaxDepth, MaxThreads: l.MaxThreads, MaxHandoffs: l.MaxHandoffs, MaxJobs: l.MaxJobs,
			AllowRevisits: l.AllowRevisits},
		LiveThreads: v.LiveThreads, Handoffs: v.Handoffs, Jobs: v.Jobs, CreatedAt: v.CreatedAt, DeadlineAt: v.DeadlineAt, FinishedAt: v.FinishedAt,
		BudgetCents: v.BudgetCents, SpentMillicents: v.SpentMillicents, SpendCheckedAt: v.SpendCheckedAt, BudgetReached: v.BudgetReached,
		AITag: agentstore.MissionAITag(v.ID), WaitingCalls: v.WaitingCalls,
		StartedBy: v.StartedBy, ReportedMillicents: v.ReportedMillicents, UnreportedClaims: v.UnreportedClaims}
}

// ListMissions handles GET /v1/agent-missions.
func (h *Handler) ListMissions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	limit, prob := pageSize(r)
	if prob == nil && r.URL.Query().Get("state") != "" && !slices.Contains(api.AgentMissionStates, r.URL.Query().Get("state")) {
		prob = api.ErrValidation("state is not a mission state")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var rows []agentstore.MissionView
	var err error
	if tasks, a, on := h.missionAccess(r, acct); on {
		rows, err = tasks.ReadableMissions(r.Context(), a, r.URL.Query().Get("state"), r.URL.Query().Get("before"), limit+1, h.now())
	} else {
		rows, err = store.AccountMissions(r.Context(), acct.ID, r.URL.Query().Get("state"), r.URL.Query().Get("before"), limit+1, h.now())
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.list", err))
		return
	}
	out := api.AgentMissionList{Items: make([]api.AgentMission, 0, min(len(rows), limit))}
	for i, v := range rows {
		if i == limit {
			out.NextBefore = rows[i-1].ID
			break
		}
		out.Items = append(out.Items, missionAPI(v))
	}
	if err := h.nameTeams(r.Context(), out.Items); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.list", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetMission handles GET /v1/agent-missions/{id}.
func (h *Handler) GetMission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	owner, err := h.missionReader(r, acct)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.get", err))
		return
	}
	v, costs, total, err := store.AccountMissionCosts(r.Context(), owner, r.PathValue("id"), h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.get", err))
		return
	}
	out := missionAPI(v)
	if _, _, on := h.missionAccess(r, acct); on && h.MissionPageBase != "" {
		out.PageURL = h.MissionPageBase + v.ID
	}
	if teams, ok := h.Store.(teamStore); ok {
		if out.Team, err = teams.MissionTeam(r.Context(), v.ID); err != nil {
			api.WriteProblem(w, h.problem(acct, "agent_mission.get", err))
			return
		}
	}
	out.Cost = &api.AgentMissionCost{TotalMillicents: total, Items: make([]api.AgentMissionCostItem, 0, len(costs))}
	for _, c := range costs {
		out.Cost.Items = append(out.Cost.Items, api.AgentMissionCostItem(c))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RaiseMissionBudget handles POST /v1/agent-missions/{id}/budget: a person
// raises the budget of a mission, so new work resumes if the recorded spend
// is below it (ADR-20261218143724 §1.1).
func (h *Handler) RaiseMissionBudget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	var req api.RaiseAgentMissionBudgetRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("expected {\"budget_cents\": <integer>}"))
		return
	}
	owner, err := h.missionManager(r, acct, true)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.budget", err))
		return
	}
	v, err := store.RaiseAccountMissionBudget(r.Context(), owner, r.PathValue("id"), req.BudgetCents, h.now())
	switch {
	case errors.Is(err, agentstore.ErrMissionClosed):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Mission already ended", err.Error()))
		return
	case errors.Is(err, agentstore.ErrMissionBudget):
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "agent_mission.budget", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "agent_mission.budget_raised", acct.ID, map[string]any{"mission_id": v.ID, "budget_cents": v.BudgetCents})
	}
	httpkit.WriteJSON(w, http.StatusOK, missionAPI(v))
}

// MissionEvents handles GET /v1/agent-missions/{id}/events.
func (h *Handler) MissionEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	var after int64
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			api.WriteProblem(w, api.ErrValidation("after must be a non-negative event seq"))
			return
		}
		after = n
	}
	limit := api.AgentMissionOwnerEventsPage
	owner, err := h.missionReader(r, acct)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.events", err))
		return
	}
	rows, err := store.AccountMissionTimeline(r.Context(), owner, r.PathValue("id"), after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.events", err))
		return
	}
	out := api.AgentMissionEventList{Events: make([]api.AgentMissionEvent, 0, min(len(rows), limit))}
	for i, e := range rows {
		if i == limit {
			out.NextAfter = rows[i-1].Seq
			break
		}
		out.Events = append(out.Events, api.AgentMissionEvent(e))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CancelMission handles POST /v1/agent-missions/{id}/cancel: the owner
// cancels a mission as its root thread could.
func (h *Handler) CancelMission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	owner, err := h.missionManager(r, acct, false)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.cancel", err))
		return
	}
	v, err := store.CancelAccountMission(r.Context(), owner, r.PathValue("id"), h.now())
	if errors.Is(err, agentstore.ErrMissionClosed) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Mission already ended", err.Error()))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.cancel", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "agent_mission.cancelled", acct.ID, map[string]any{"mission_id": v.ID})
	}
	httpkit.WriteJSON(w, http.StatusOK, missionAPI(v))
}

// MissionPosts handles GET /v1/agent-missions/{id}/posts: the owner reads
// a mission's channel (ADR-20261218143724 §4), optionally one topic.
func (h *Handler) MissionPosts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.missionOwner(w)
	if !ok {
		return
	}
	q := r.URL.Query()
	topic := q.Get("topic")
	if topic != "" && !agentstore.ValidTopic(topic) {
		api.WriteProblem(w, api.ErrValidation("topic must be 1-48 lowercase letters, digits or hyphens"))
		return
	}
	var after int64
	if raw := q.Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			api.WriteProblem(w, api.ErrValidation("after must be a non-negative post seq"))
			return
		}
		after = n
	}
	limit := api.AgentMissionOwnerEventsPage
	owner, err := h.missionReader(r, acct)
	if err != nil {
		api.WriteProblem(w, h.missionProblem(acct, "agent_mission.posts", err))
		return
	}
	rows, err := store.AccountMissionPosts(r.Context(), owner, r.PathValue("id"), topic, after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_mission.posts", err))
		return
	}
	out := api.AgentMissionPostList{Posts: make([]api.AgentMissionPost, 0, min(len(rows), limit))}
	for i, p := range rows {
		if i == limit {
			out.NextAfter = rows[i-1].Seq
			break
		}
		out.Posts = append(out.Posts, api.AgentMissionPost(p))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
