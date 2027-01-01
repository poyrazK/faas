package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// StreamConversation handles GET /v1/agent-conversations/{id}/stream: server
// sent events for a chat (ADR-20261224213000 §11). `message` is a message or
// a saved reply, with its seq as the event ID; `state` says whether a turn
// runs; `draft` is what the agent is writing, `activity` the tool it uses and
// `approvals` the calls that wait for a decision (amendment 5). A client that reconnects with
// Last-Event-ID misses no message, and gets the current draft again.
func (h *Handler) StreamConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.stream(w, r, acct, conversationFollower{id: r.PathValue("id")}, api.AgentRunEventStreamMaxSec*time.Second)
}

// stream follows a conversation for at most life.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request, acct state.Account, f conversationFollower, life time.Duration) {
	after, prob := eventCursor(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.StartStream == nil {
		api.WriteProblem(w, api.ErrCapacity("streams are not available on this host"))
		return
	}
	if allowed := api.AgentConversationStreamsPerAccount[acct.Plan.PlanIndex()]; !h.conversationStreams.acquire(acct.ID, allowed) {
		w.Header().Set("Retry-After", "5")
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "AgentConversationStreamsPerAccount", allowed, allowed+1))
		return
	}
	defer h.conversationStreams.release(acct.ID)
	// Watched before the first read, so no change falls between the two.
	wake, unwatch := h.conversationWakes.watch(f.id)
	defer unwatch()
	f.wake = wake
	live, err := h.conversationStore().FollowConversation(r.Context(), acct.ID, f.id)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.stream", err))
		return
	}
	w, ctx, cancel := h.StartStream(w, r)
	defer cancel()
	ctx, stop := context.WithTimeout(ctx, min(life, api.AgentRunEventStreamMaxSec*time.Second))
	defer stop()
	f.h, f.w, f.account, f.after, f.sent = h, w, acct.ID, after, time.Now()
	//nolint:contextcheck // StartStream derives the stream's context from r.
	if err := f.follow(ctx, live); err != nil && ctx.Err() == nil {
		h.Log.Warn("agents: follow conversation", "conversation_id", f.id, "err", err)
	}
}

// accessCheckEvery is how soon an open stream notices that its token was
// revoked.
const accessCheckEvery = 5 * time.Second

// conversationFollower is one open stream and what it has sent.
type conversationFollower struct {
	h           *Handler
	w           http.ResponseWriter
	account, id string
	browser     bool // show what a browser token may see
	files       bool // and the names of files
	// alive says whether the caller may go on; nil means always.
	alive   func(context.Context) error
	wake    <-chan struct{} // the conversation has a new message or reply
	checked time.Time
	after   int64
	status  *api.AgentConversationStatus
	callID  string
	draft   string
	// activity and approvals are what the last events of these kinds said;
	// nil before the first. Every stream says both once, as its client may
	// still show what ended between two streams.
	activity  *api.AgentConversationActivity
	approvals *string
	sent      time.Time
}

// follow sends live and every later change until ctx ends or the
// conversation is gone.
func (f *conversationFollower) follow(ctx context.Context, live agentstore.LiveConversation) error {
	for {
		if err := f.send(ctx, live); err != nil {
			return err
		}
		if f.alive != nil && time.Since(f.checked) >= accessCheckEvery {
			if err := f.alive(ctx); errors.Is(err, agentstore.ErrTokenInvalid) {
				return nil
			} else if err != nil {
				return err
			}
			f.checked = time.Now()
		}
		if time.Since(f.sent) >= eventHeartbeat {
			_, _ = fmt.Fprint(f.w, ": heartbeat\n\n")
			f.flush()
		}
		wait := api.AgentConversationStreamIdlePollMillis * time.Millisecond
		if live.Working() {
			wait = api.AgentConversationStreamPollMillis * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil
		case <-f.wake:
		case <-time.After(wait):
		}
		var err error
		if live, err = f.h.conversationStore().FollowConversation(ctx, f.account, f.id); err != nil {
			return err
		}
	}
}

// send writes what changed: messages first, so a client has the reply when
// it reads that the turn is over.
func (f *conversationFollower) send(ctx context.Context, live agentstore.LiveConversation) error {
	changed := false
	for f.after < live.LastSeq {
		found, err := f.h.conversationStore().ConversationMessages(ctx, f.account, f.id, f.after, api.AgentListPageMax)
		if err != nil {
			return err
		}
		if len(found) == 0 || found[0].Seq > live.LastSeq {
			break
		}
		for _, m := range found {
			if m.Seq > live.LastSeq {
				// Saved after live was read: sent with the next state, or
				// the draft it replaces would come after it.
				break
			}
			if f.browser {
				writeRunEvent(f.w, m.Seq, "message", chatMessageJSON(m, f.files))
			} else {
				writeRunEvent(f.w, m.Seq, "message", m.API())
			}
			f.after, changed = m.Seq, true
		}
	}
	status := api.AgentConversationStatus{State: api.AgentConversationIdle, QueuedMessages: live.Queued}
	if live.Working() {
		status.State = api.AgentConversationWorking
		if !f.browser && live.RunID != "" && !(agentstore.Run{State: live.RunState}).Terminal() {
			status.RunID = live.RunID
		}
		if live.PendingApprovals != "" {
			status.WaitingFor = api.AgentConversationWaitsApproval
		}
	}
	if f.status == nil || *f.status != status {
		f.status, changed = &status, true
		f.event("state", status)
	}
	if d, ok := f.nextDraft(live); ok {
		changed = true
		f.event("draft", d)
	}
	if a, ok := f.nextActivity(live); ok {
		changed = true
		f.event("activity", a)
	}
	if !f.browser && (f.approvals == nil || live.PendingApprovals != *f.approvals) {
		pending, err := f.pendingApprovals(ctx, live)
		if err != nil {
			return err
		}
		f.approvals, changed = &live.PendingApprovals, true
		f.event("approvals", pending)
	}
	if changed {
		f.flush()
	}
	return nil
}

// nextActivity is what the turn does now, when that changed.
func (f *conversationFollower) nextActivity(live agentstore.LiveConversation) (api.AgentConversationActivity, bool) {
	var a api.AgentConversationActivity
	if kind := activityKind(live.Activity); kind != "" {
		a.Kind = kind
		if !f.browser {
			a.RunID, a.Tool = live.RunID, live.Activity
		}
	}
	if f.activity != nil && a == *f.activity {
		return a, false
	}
	f.activity = &a
	return a, true
}

// activityKinds names what the harnesses' own tools and the gateway's do.
var activityKinds = map[string]string{
	"read": api.AgentActivityReadingFiles, "grep": api.AgentActivityReadingFiles, "glob": api.AgentActivityReadingFiles,
	"ls": api.AgentActivityReadingFiles, "list": api.AgentActivityReadingFiles,
	"gregale_read_result": api.AgentActivityReadingFiles, api.AgentCapabilitySearchMemory: api.AgentActivityReadingFiles,
	"edit": api.AgentActivityEditingFiles, "multiedit": api.AgentActivityEditingFiles, "write": api.AgentActivityEditingFiles,
	"notebookedit": api.AgentActivityEditingFiles, "patch": api.AgentActivityEditingFiles, "apply_patch": api.AgentActivityEditingFiles,
	"bash": api.AgentActivityRunningCommands, "bashoutput": api.AgentActivityRunningCommands, "shell": api.AgentActivityRunningCommands,
	"local_shell": api.AgentActivityRunningCommands, "exec_command": api.AgentActivityRunningCommands,
	"write_stdin": api.AgentActivityRunningCommands, "gregale_sandbox": api.AgentActivityRunningCommands,
	"webfetch": api.AgentActivityBrowsing, "websearch": api.AgentActivityBrowsing, "web_fetch": api.AgentActivityBrowsing,
	"web_search": api.AgentActivityBrowsing, "gregale_browse": api.AgentActivityBrowsing, "gregale_browser": api.AgentActivityBrowsing,
	"todowrite": api.AgentActivityPlanning, "update_plan": api.AgentActivityPlanning,
	api.AgentCapabilityAskUser:   "", // its question comes with the reply
	api.AgentCapabilityAskPerson: "", // the chat shows that somebody was asked
	"":                           "",
}

// activityKind is what a tool does, as a page may show it. Harnesses put the
// gateway's name before its tools.
func activityKind(tool string) string {
	name := strings.ToLower(strings.TrimPrefix(tool, "mcp__gregale__"))
	for _, n := range []string{name, strings.TrimPrefix(name, "gregale_")} {
		if kind, ok := activityKinds[n]; ok {
			return kind
		}
	}
	return api.AgentActivityUsingTool
}

// pendingApprovals are the calls that wait for a decision.
func (f *conversationFollower) pendingApprovals(ctx context.Context, live agentstore.LiveConversation) (api.AgentConversationApprovals, error) {
	out := api.AgentConversationApprovals{Items: []api.AgentRunApproval{}}
	if live.PendingApprovals == "" {
		return out, nil
	}
	all, err := f.h.Store.RunApprovals(ctx, f.account, live.RunID)
	if err != nil {
		return out, fmt.Errorf("read the turn's approvals: %w", err)
	}
	now := f.h.now()
	for _, a := range all {
		if a.State(now) == api.AgentRunApprovalPending {
			out.Items = append(out.Items, approvalJSON(a, now))
		}
	}
	return out, nil
}

// nextDraft is what the draft gained since the last event. A new model call
// starts over, once it says something.
func (f *conversationFollower) nextDraft(live agentstore.LiveConversation) (api.AgentConversationDraft, bool) {
	if live.CallID == "" || live.Draft == "" || live.CallID == f.callID && live.Draft == f.draft {
		return api.AgentConversationDraft{}, false
	}
	d := api.AgentConversationDraft{RunID: live.RunID, Text: live.Draft, Reset: true}
	if more, ok := strings.CutPrefix(live.Draft, f.draft); ok && live.CallID == f.callID {
		d.Text, d.Reset = more, false
	}
	if f.browser {
		d.RunID = ""
	}
	f.callID, f.draft = live.CallID, live.Draft
	return d, true
}

// event writes an event without an ID: only messages can be resumed from.
func (f *conversationFollower) event(kind string, v any) {
	if raw, err := json.Marshal(v); err == nil {
		_, _ = fmt.Fprintf(f.w, "event: %s\ndata: %s\n\n", kind, raw)
	}
}

func (f *conversationFollower) flush() {
	f.sent = time.Now()
	flush(f.w)
}
