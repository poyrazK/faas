package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type scheduleArgs struct {
	Task    string     `json:"task"`
	Every   string     `json:"every"`
	StartAt *time.Time `json:"start_at"`
	Until   *time.Time `json:"until"`
	MaxRuns int64      `json:"max_runs"`
}

type scheduleEvent struct {
	Type string `json:"type"`
	ID   string `json:"schedule_id"`
	Task string `json:"task"`
}

func scheduleIssuer(g CallbackToken) string {
	return g.IssuerOrgID + "|" + g.IssuerAccountID + "|" + strconv.FormatInt(g.IssuerOrgVersion, 10)
}

func parseSchedule(inv rapInvocation) (scheduleArgs, time.Duration, string) {
	a := scheduleArgs{MaxRuns: api.AgentScheduleDefaultRuns}
	if !eventArgs(inv.Arguments, &a) {
		return a, 0, "Use task, every, optional max_runs and RFC 3339 start_at and until."
	}
	a.Task = strings.TrimSpace(a.Task)
	encoded, _ := json.Marshal(a.Task)
	// This string is nested inside the RAP event and inside history results.
	if a.Task == "" || len(a.Task) > api.AgentScheduleTaskBytes || len(encoded) > 1024 || strings.ContainsRune(a.Task, 0) {
		return a, 0, "Use a short task of up to 512 bytes without NUL."
	}
	d, err := time.ParseDuration(a.Every)
	if err != nil || d%time.Second != 0 || d < api.AgentScheduleMinSeconds*time.Second || d > api.AgentScheduleMaxSeconds*time.Second {
		return a, 0, "Use a whole-second interval from 1m to 720h, such as 15m or 24h."
	}
	if a.MaxRuns < 1 || a.MaxRuns > api.AgentScheduleMaxRuns {
		return a, 0, "Use max_runs between 1 and 1000."
	}
	return a, d, ""
}

func scheduleIdentity(g CallbackToken, inv rapInvocation, a scheduleArgs) (id, request string) {
	sum := sha256.Sum256([]byte(g.ThreadID + "\x00" + inv.ID))
	data, _ := json.Marshal([]any{a, inv.CallID})
	digest := sha256.Sum256(data)
	return api.AgentSchedulePrefix + hex.EncodeToString(sum[:16]), hex.EncodeToString(digest[:])
}

func (h *Handler) createSchedule(ctx context.Context, g CallbackToken, inv rapInvocation) *api.Problem {
	if !g.Allows(api.AgentCallbackKindEvent) {
		return h.answerTool(ctx, g, inv, "Recurring wake-ups require a callback with tool_result and event enabled.")
	}
	args, every, why := parseSchedule(inv)
	if why != "" {
		return h.answerTool(ctx, g, inv, why)
	}
	id, request := scheduleIdentity(g, inv, args)
	// A retried relative start must resolve to the original occurrence even
	// when the schedule has already fired, finished or been canceled.
	row, err := h.lookupSchedule(ctx, g, id)
	if errors.Is(err, state.ErrNotFound) {
		candidate, why := h.newSchedule(g, inv, args, every, id, request)
		if why != "" {
			return h.answerTool(ctx, g, inv, why)
		}
		ep, e := h.Inbox.ManagedRealtimeEndpointByID(ctx, g.EndpointID)
		if errors.Is(e, state.ErrNotFound) || e == nil && ep.AccountID != g.AccountID {
			return errCallbackGone
		}
		if e != nil {
			return api.ErrCapacity("could not check the schedule endpoint")
		}
		candidate.Metadata["agent_app"] = ep.AppID
		row, err = h.Sleeps.PutManagedRealtimeSchedule(ctx, candidate)
		if errors.Is(err, state.ErrConflict) {
			// Two deliveries can both observe the call before the insert.
			row, err = h.lookupSchedule(ctx, g, id)
		}
	}
	if err != nil {
		return h.scheduleError(ctx, g, inv, err)
	}
	if row.Metadata["agent_request"] != request {
		return h.scheduleError(ctx, g, inv, state.ErrConflict)
	}
	if p := h.recheckRevocation(ctx, g, row); p != nil {
		return p
	}
	return h.scheduleReceipt(ctx, g, inv, row)
}

func (h *Handler) newSchedule(g CallbackToken, inv rapInvocation, a scheduleArgs, every time.Duration, id, request string) (state.ManagedRealtimeSchedule, string) {
	var row state.ManagedRealtimeSchedule
	now := h.now().UTC().Truncate(time.Microsecond)
	first, limit := now.Add(every), now.Add(api.AgentScheduleMaxSeconds*time.Second)
	end := limit
	if a.StartAt != nil {
		first = a.StartAt.UTC().Truncate(time.Microsecond)
	}
	if a.Until != nil {
		end = a.Until.UTC().Truncate(time.Microsecond)
	}
	if !first.After(now) || end.After(limit) || !end.After(first) {
		return row, "Choose a future first wake and a later end time within 30 days."
	}
	text, _ := json.Marshal(scheduleEvent{Type: "schedule.tick", ID: id, Task: a.Task})
	data, _ := json.Marshal(rapSubscriptionEventMessage{Type: rapSubscriptionEvent, GroupID: g.ThreadID, ToolCallID: inv.ID, Text: string(text)})
	if len(data) > api.AgentCallbackPayloadMaxBytes {
		return row, "Choose a shorter task to fit the event."
	}
	return state.ManagedRealtimeSchedule{
		ID: id, EndpointID: g.EndpointID, Channel: api.AgentInboxChannel, Data: data,
		DeliverAt: first, EndAt: &end, MaxOccurrences: a.MaxRuns, IntervalSeconds: int(every / time.Second), MaxAttempts: sleepMaxAttempts,
		Metadata: map[string]string{"thread_id": g.ThreadID, "agent_request": request, "agent_account": g.AccountID,
			"agent_issuer": scheduleIssuer(g), "agent_issued": g.IssuedAt.UTC().Format(time.RFC3339Nano)},
	}, ""
}

// The receipt stays identical across retries. Mutable state is available
// through get_schedule with a fresh tool call ID.
func (h *Handler) scheduleReceipt(ctx context.Context, g CallbackToken, inv rapInvocation, row state.ManagedRealtimeSchedule) *api.Problem {
	b, err := json.Marshal(map[string]any{"schedule_id": row.ID, "first_at": row.InitialDeliverAt, "every_seconds": row.IntervalSeconds,
		"max_runs": row.MaxOccurrences, "until": row.EndAt})
	if err != nil {
		return api.ErrCapacity("cannot encode schedule receipt")
	}
	post, p := subscriptionResultPost(g, inv, string(b))
	if p == nil {
		_, p = h.publish(ctx, g, post)
	}
	return p
}

// CheckAgentSchedule is the realtime worker's pre-publication check. A
// subscription may outlive the original URL. It stores only identity fields,
// never the callback token. Permanent refusals stop all later occurrences.
func (h *Handler) CheckAgentSchedule(ctx context.Context, row state.ManagedRealtimeSchedule) (bool, error) {
	if !h.callbacksConfigured() || h.AgentsEnabled == nil {
		return false, errors.New("agent callbacks unavailable")
	}
	if !row.IsAgentSchedule() || !scheduleIDValid(row.ID) || row.EndAt == nil || !h.now().Before(*row.EndAt) ||
		row.IntervalSeconds < api.AgentScheduleMinSeconds || row.MaxOccurrences < 1 || row.MaxOccurrences > api.AgentScheduleMaxRuns {
		return false, nil
	}
	g, ok := agentScheduleToken(row)
	if !ok {
		return false, nil
	}
	revokedAt, revoked, err := h.Revocations.CallbacksRevokedAt(ctx, g.EndpointID, g.ThreadID)
	if err != nil || revoked && !g.IssuedAt.After(revokedAt) {
		return false, err
	}
	enabled, err := h.checkAgentsEnabled(ctx, g.AccountID)
	if err != nil || !enabled {
		return false, err
	}
	ep, err := h.Inbox.ManagedRealtimeEndpointByID(ctx, g.EndpointID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if ep.AccountID != g.AccountID || ep.AppID != row.Metadata["agent_app"] {
		return false, nil
	}
	if p := h.admitIssuer(ctx, g, ep); p != nil {
		if p == errCallbackGone {
			return false, nil
		}
		return false, errors.New(p.Title)
	}
	return true, nil
}

// Malformed identity metadata permanently invalidates a schedule.
func agentScheduleToken(row state.ManagedRealtimeSchedule) (CallbackToken, bool) {
	m := row.Metadata
	issuer := strings.Split(m["agent_issuer"], "|")
	if len(issuer) != 3 {
		return CallbackToken{}, false
	}
	rev, err := strconv.ParseInt(issuer[2], 10, 64)
	if err != nil {
		return CallbackToken{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, m["agent_issued"])
	if err != nil {
		return CallbackToken{}, false
	}
	return CallbackToken{AccountID: m["agent_account"], EndpointID: row.EndpointID, ThreadID: m["thread_id"], IssuedAt: at,
		IssuerOrgID: issuer[0], IssuerAccountID: issuer[1], IssuerOrgVersion: rev}, true
}
