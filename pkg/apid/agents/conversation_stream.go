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
// runs; `draft` is what the agent is writing. A client that reconnects with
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
	// alive says whether the caller may go on; nil means always.
	alive   func(context.Context) error
	wake    <-chan struct{} // the conversation has a new message or reply
	checked time.Time
	after   int64
	status  *api.AgentConversationStatus
	callID  string
	draft   string
	sent    time.Time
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
				writeRunEvent(f.w, m.Seq, "message", chatMessageJSON(m))
			} else {
				writeRunEvent(f.w, m.Seq, "message", messageJSON(m))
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
	}
	if f.status == nil || *f.status != status {
		f.status, changed = &status, true
		f.event("state", status)
	}
	if d, ok := f.nextDraft(live); ok {
		changed = true
		f.event("draft", d)
	}
	if changed {
		f.flush()
	}
	return nil
}

// nextDraft is what the draft gained since the last event. A new model call
// starts over.
func (f *conversationFollower) nextDraft(live agentstore.LiveConversation) (api.AgentConversationDraft, bool) {
	if live.CallID == "" || live.CallID == f.callID && live.Draft == f.draft {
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
