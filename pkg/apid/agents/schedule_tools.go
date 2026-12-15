package agents

// ADR-20261214175700. A recurring wake-up is a RAP subscription delivered
// by the existing realtime scheduler. No function stays alive between ticks.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	toolCreateSchedule = "gregale_create_schedule"
	toolListSchedules  = "gregale_list_schedules"
	toolGetSchedule    = "gregale_get_schedule"
	toolCancelSchedule = "gregale_cancel_schedule"
)

func (h *Handler) scheduleHistory() state.ManagedRealtimeScheduleHistoryStore {
	if h.SchedulesEnabled == nil || !h.SchedulesEnabled() {
		return nil
	}
	history, _ := h.Sleeps.(state.ManagedRealtimeScheduleHistoryStore)
	return history
}

func scheduleTools() []rapTool {
	id := map[string]any{"type": "string", "description": "Schedule ID returned by gregale_create_schedule"}
	return []rapTool{
		objectTool(toolCreateSchedule, "Wake this thread repeatedly with a subscription event containing your task. Fixed interval after each delivery. Stops at max_runs or until, whichever comes first.", map[string]any{
			"task":     map[string]any{"type": "string", "description": "Work to do on each wake, up to 512 bytes. Keep secrets out.", "maxLength": api.AgentScheduleTaskBytes},
			"every":    map[string]any{"type": "string", "description": "Whole-second interval from 1m to 720h, e.g. 15m or 24h."},
			"start_at": map[string]any{"type": "string", "format": "date-time", "description": "First wake in RFC 3339. Defaults to one interval from now."},
			"until":    map[string]any{"type": "string", "format": "date-time", "description": "Stop time in RFC 3339, at most 30 days ahead. Defaults to 30 days."},
			"max_runs": map[string]any{"type": "integer", "minimum": 1, "maximum": api.AgentScheduleMaxRuns, "default": api.AgentScheduleDefaultRuns},
		}, "task", "every"),
		objectTool(toolListSchedules, "List this thread's active schedules. Pass next_after as after to continue.", map[string]any{"after": id}),
		objectTool(toolGetSchedule, "Inspect the task, next wake and recent inbox delivery history. Start at after_version 0 to page from the oldest retained event.", map[string]any{
			"schedule_id": id, "after_version": map[string]any{"type": "integer", "minimum": 0},
		}, "schedule_id"),
		objectTool(toolCancelSchedule, "Stop future wake-ups for this thread's schedule. Already delivered messages remain.", map[string]any{"schedule_id": id}, "schedule_id"),
	}
}

func (h *Handler) scheduleTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "App credential required", "Schedule tools require the owning app credential")
	}
	history := h.scheduleHistory()
	if history == nil {
		return h.answerTool(ctx, g, inv, "Agent schedules are unavailable here.")
	}
	ids, _ := json.Marshal([]any{inv.ID, inv.CallID})
	if len(ids) > 512 || strings.ContainsRune(inv.ID, 0) {
		return api.ErrValidation("invalid schedule tool call IDs")
	}
	switch inv.Operation {
	case toolCreateSchedule:
		return h.createSchedule(ctx, g, inv)
	case toolListSchedules:
		return h.listSchedules(ctx, g, inv)
	case toolCancelSchedule:
		return h.cancelSchedule(ctx, g, inv)
	case toolGetSchedule:
		return h.getSchedule(ctx, g, inv, history)
	}
	return api.ErrValidation("unknown schedule operation")
}

func scheduleIDValid(id string) bool {
	suffix, ok := strings.CutPrefix(id, api.AgentSchedulePrefix)
	if !ok || len(suffix) != 32 {
		return false
	}
	_, err := hex.DecodeString(suffix)
	return err == nil
}

func (h *Handler) scheduleRows(ctx context.Context, g CallbackToken) ([]state.ManagedRealtimeSchedule, error) {
	rows, err := h.Sleeps.ListManagedRealtimeSchedules(ctx, g.EndpointID, api.AgentInboxChannel)
	if err != nil {
		return nil, err
	}
	owned := make([]state.ManagedRealtimeSchedule, 0, len(rows))
	for _, row := range rows {
		if row.IsAgentSchedule() && row.EndpointID == g.EndpointID && row.Metadata["thread_id"] == g.ThreadID &&
			row.Metadata["agent_account"] == g.AccountID && row.Metadata["agent_issuer"] == scheduleIssuer(g) {
			owned = append(owned, row)
		}
	}
	return owned, nil
}

func (h *Handler) lookupSchedule(ctx context.Context, g CallbackToken, id string) (state.ManagedRealtimeSchedule, error) {
	rows, err := h.scheduleRows(ctx, g)
	if err != nil {
		return state.ManagedRealtimeSchedule{}, err
	}
	for _, row := range rows {
		if row.ID == id {
			return row, nil
		}
	}
	return state.ManagedRealtimeSchedule{}, state.ErrNotFound
}

func (h *Handler) scheduleError(ctx context.Context, g CallbackToken, inv rapInvocation, err error) *api.Problem {
	var message string
	switch {
	case errors.Is(err, state.ErrNotFound):
		message = "No such schedule for this thread."
	case errors.Is(err, state.ErrManagedRealtimeScheduleLimit):
		message = "This endpoint has reached its realtime schedule limit."
	case errors.Is(err, state.ErrConflict):
		message = "Schedule changed or this call ID already has different arguments. Check the schedule before retrying."
	case errors.Is(err, state.ErrManagedRealtimeHistoryInvalid):
		message = "Check the schedule fields and choose a future start time."
	default:
		return h.problem(state.Account{ID: g.AccountID}, inv.Operation, err)
	}
	return h.answerTool(ctx, g, inv, message)
}

type scheduleSummary struct {
	ID           string     `json:"schedule_id"`
	Status       string     `json:"status"`
	Task         string     `json:"task,omitempty"`
	EverySeconds int        `json:"every_seconds"`
	Delivered    int64      `json:"delivered"`
	MaxRuns      int64      `json:"max_runs"`
	NextAt       *time.Time `json:"next_at,omitempty"`
	Until        *time.Time `json:"until,omitempty"`
}

func summarizeSchedule(row state.ManagedRealtimeSchedule) scheduleSummary {
	s := scheduleSummary{ID: row.ID, Status: row.Status, EverySeconds: row.IntervalSeconds, Delivered: row.CompletedOccurrences, MaxRuns: row.MaxOccurrences, Until: row.EndAt}
	if row.Status == "pending" {
		s.NextAt = &row.DeliverAt
		if row.NextAttemptAt != nil {
			s.NextAt = row.NextAttemptAt
		}
	}
	var msg rapSubscriptionEventMessage
	var tick scheduleEvent
	if json.Unmarshal(row.Data, &msg) == nil && json.Unmarshal([]byte(msg.Text), &tick) == nil {
		s.Task = tick.Task
	}
	return s
}

func (h *Handler) listSchedules(ctx context.Context, g CallbackToken, inv rapInvocation) *api.Problem {
	var a struct {
		After string `json:"after"`
	}
	if !eventArgs(inv.Arguments, &a) || (a.After != "" && !scheduleIDValid(a.After)) {
		return h.answerTool(ctx, g, inv, "Use the next_after cursor from list_schedules.")
	}
	rows, err := h.scheduleRows(ctx, g)
	if err != nil {
		return h.scheduleError(ctx, g, inv, err)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	items := make([]scheduleSummary, 0, api.AgentSchedulePageSize)
	for _, row := range rows {
		if row.ID <= a.After || (row.Status != "pending" && row.Status != "paused") {
			continue
		}
		items = append(items, summarizeSchedule(row))
		if len(items) > api.AgentSchedulePageSize {
			break
		}
	}
	// Page by encoded size too. Long tasks can fill a RAP result before
	// reaching the row limit, especially when the JSON is escaped twice.
	for n := min(len(items), api.AgentSchedulePageSize); n >= 0; n-- {
		page := map[string]any{"schedules": items[:n]}
		if n < len(items) {
			if n == 0 {
				break
			}
			page["next_after"] = items[n-1].ID
		}
		b, err := json.Marshal(page)
		if err != nil {
			return api.ErrCapacity("cannot encode schedule list")
		}
		if post, p := toolResultPost(g, inv, string(b)); p == nil {
			_, p = h.publish(ctx, g, post)
			return p
		}
	}
	return api.ErrCapacity("cannot fit a schedule in the inbox")
}

func (h *Handler) getSchedule(ctx context.Context, g CallbackToken, inv rapInvocation, store state.ManagedRealtimeScheduleHistoryStore) *api.Problem {
	var a struct {
		ID    string `json:"schedule_id"`
		After *int64 `json:"after_version"`
	}
	if !eventArgs(inv.Arguments, &a) || !scheduleIDValid(a.ID) || (a.After != nil && *a.After < 0) {
		return h.answerTool(ctx, g, inv, "Use a valid schedule_id and optional nonnegative after_version.")
	}
	row, err := h.lookupSchedule(ctx, g, a.ID)
	if err != nil {
		return h.scheduleError(ctx, g, inv, err)
	}
	after := max(int64(0), row.Version-api.AgentSchedulePageSize)
	if a.After != nil {
		after = *a.After
	}
	hist, err := store.ReadManagedRealtimeScheduleHistory(ctx, g.EndpointID, api.AgentInboxChannel, row.ID, after, api.AgentSchedulePageSize)
	if err != nil {
		return h.scheduleError(ctx, g, inv, err)
	}
	return h.scheduleDetails(ctx, g, inv, row, hist)
}

func (h *Handler) scheduleDetails(ctx context.Context, g CallbackToken, inv rapInvocation, row state.ManagedRealtimeSchedule, hist state.ManagedRealtimeScheduleHistory) *api.Problem {
	type delivery struct {
		Version    int64     `json:"version"`
		Occurrence int64     `json:"occurrence"`
		Event      string    `json:"event"`
		At         time.Time `json:"at"`
		Failure    string    `json:"failure,omitempty"`
	}
	page := struct {
		scheduleSummary
		History   []delivery `json:"history"`
		Truncated bool       `json:"history_truncated,omitempty"`
		Next      int64      `json:"next_after_version,omitempty"`
	}{scheduleSummary: summarizeSchedule(row), History: []delivery{}, Truncated: hist.HistoryTruncated}
	for _, e := range hist.Events {
		page.History = append(page.History, delivery{Version: e.Version, Occurrence: e.Occurrence, Event: e.Event, At: e.OccurredAt, Failure: e.FailureCode})
	}
	if hist.HasMore && len(page.History) > 0 {
		page.Next = page.History[len(page.History)-1].Version
	}
	body, err := json.Marshal(page)
	if err != nil {
		return api.ErrCapacity("cannot encode schedule history")
	}
	return h.answerTool(ctx, g, inv, string(body))
}

func (h *Handler) cancelSchedule(ctx context.Context, g CallbackToken, inv rapInvocation) *api.Problem {
	var a struct {
		ID string `json:"schedule_id"`
	}
	if !eventArgs(inv.Arguments, &a) || !scheduleIDValid(a.ID) {
		return h.answerTool(ctx, g, inv, "Use a valid schedule_id.")
	}
	// A publish or retry can advance the version while cancellation is in flight.
	for range 3 {
		row, err := h.lookupSchedule(ctx, g, a.ID)
		if err != nil {
			return h.scheduleError(ctx, g, inv, err)
		}
		if row.Status == "pending" || row.Status == "paused" {
			row, err = h.Sleeps.UpdateManagedRealtimeSchedule(ctx, g.EndpointID, api.AgentInboxChannel, row.ID, row.Version, nil)
			if errors.Is(err, state.ErrConflict) {
				continue
			}
			if err != nil {
				return h.scheduleError(ctx, g, inv, err)
			}
		}
		body, _ := json.Marshal(map[string]string{"schedule_id": row.ID, "status": row.Status})
		return h.answerTool(ctx, g, inv, string(body))
	}
	return h.scheduleError(ctx, g, inv, state.ErrConflict)
}
