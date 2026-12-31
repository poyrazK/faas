package agents_test

// adr: 20261224213000

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const conversationID = "77777777-7777-7777-7777-777777777777"

type fakeConversations struct {
	agents.ConversationStore
	started  agentstore.NewConversation
	sent     agentstore.NewMessage
	existing bool
	messages []agentstore.Message
	err      error
}

func (f *fakeConversations) conversation() agentstore.Conversation {
	return agentstore.Conversation{ID: conversationID, AgentName: "triage", AgentVersion: 2, RunID: runID, Messages: 1, CreatedAt: time.Unix(1, 0)}
}

func (f *fakeConversations) StartConversation(_ context.Context, n agentstore.NewConversation) (agentstore.Conversation, bool, error) {
	f.started = n
	return f.conversation(), f.existing, f.err
}

func (f *fakeConversations) SendMessage(_ context.Context, _, _ string, m agentstore.NewMessage, _ agentstore.ConversationLimits) (agentstore.Message, bool, error) {
	f.sent = m
	return agentstore.Message{Seq: 1, Role: "user", Content: m.Content}, f.existing, f.err
}

func (f *fakeConversations) Conversation(context.Context, string, string) (agentstore.Conversation, error) {
	return f.conversation(), f.err
}

func (f *fakeConversations) StopConversation(context.Context, string, string) (agentstore.Conversation, error) {
	return f.conversation(), f.err
}

func (f *fakeConversations) ConversationMessages(_ context.Context, _, _ string, _ int64, limit int) ([]agentstore.Message, error) {
	return f.messages[:min(limit, len(f.messages))], f.err
}

func conversationHandler(f *fakeConversations, on bool) *agents.Handler {
	h := newHandler(&fakeStore{})
	h.Conversations, h.ConversationsEnabled = f, func(state.Account) bool { return on }
	return h
}

func TestCreateConversationRequests(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	post := func(f *fakeConversations, on bool, body string) (int, string) {
		rec := serve(conversationHandler(f, on).CreateConversation, api.PlanPro, http.MethodPost, "/v1/agents/triage/conversations", body, path)
		if rec.Code < 400 {
			return rec.Code, rec.Body.String()
		}
		return rec.Code, problemCode(t, rec)
	}
	f := &fakeConversations{}
	code, body := post(f, true, `{"message":{"content":"hi"},"inputs":{"a":1},"dedupe_key":"k"}`)
	if code != http.StatusCreated || !strings.Contains(body, `"state":"working"`) || f.started.Message.Content != "hi" || f.started.DedupeKey != "k" ||
		f.started.Limits.Open != api.AgentConversationsPerAccount[api.PlanPro.PlanIndex()] {
		t.Fatalf("created %d %s %+v", code, body, f.started)
	}
	f.existing = true
	if code, _ := post(f, true, `{}`); code != http.StatusOK {
		t.Errorf("the same key again: %d", code)
	}
	if code, problem := post(&fakeConversations{}, false, `{}`); code != http.StatusUnprocessableEntity || problem != api.CodeAgentConversationsUnavailable {
		t.Errorf("switched off: %d %s", code, problem)
	}
	for name, body := range map[string]string{
		"no content":       `{"message":{"content":" "}}`,
		"too long":         `{"message":{"content":"` + strings.Repeat("a", api.AgentConversationMessageMaxBytes+1) + `"}}`,
		"a bad tenant":     `{"tenant":"x"}`,
		"a bad dedupe key": `{"message":{"content":"a","dedupe_key":"a b"}}`,
	} {
		if code, _ := post(&fakeConversations{}, true, body); code < 400 || code >= 500 {
			t.Errorf("%s: %d", name, code)
		}
	}
	for err, want := range map[error]string{
		agentstore.ErrConversationNotFound: api.CodeAgentConversationNotFound,
		agentstore.ErrConversationFull:     api.CodeAgentConversationFull,
		&agentstore.LimitError{Limit: "AgentConversationsPerAccount", Max: 1, Observed: 1}: api.CodeAgentLimit,
	} {
		if _, problem := post(&fakeConversations{err: err}, true, `{}`); problem != want {
			t.Errorf("%v: %s", err, problem)
		}
	}
}

func TestConversationMessages(t *testing.T) {
	path := map[string]string{"id": conversationID}
	f := &fakeConversations{messages: []agentstore.Message{
		{Seq: 1, Role: "user", RunID: runID, RunState: agentstore.StateSucceeded},
		{Seq: 2, Role: "user", ErrorCode: "agent_not_found"},
		{Seq: 3, Role: "user", ErrorCode: "cancelled"},
		{Seq: 4, Role: "user"},
		{Seq: 5, Role: "assistant", RunID: runID, RunState: agentstore.StateTimedOut, ReplyTo: 1, Question: &api.AgentConversationQuestion{Text: "Go on?"}},
		{Seq: 6, Role: "user", RunID: runID, RunState: agentstore.StateRunning},
	}}
	rec := serve(conversationHandler(f, false).ListConversationMessages, api.PlanPro, http.MethodGet, "/v1/agent-conversations/x/messages?limit=5", "", path)
	var page api.AgentConversationMessageList
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || len(page.Items) != 5 || page.NextAfter != 5 {
		t.Fatalf("page %d %s", rec.Code, rec.Body)
	}
	for i, want := range []string{"done", "failed", "cancelled", "queued", "failed"} {
		if got := page.Items[i]; got.State != want || (got.Error != nil) != (want == "failed") {
			t.Errorf("message %d: %+v", i+1, got)
		}
	}
	if q := page.Items[4].Question; q == nil || q.Text != "Go on?" {
		t.Errorf("question %+v", q)
	}
	if page.Items[4].Error.Code != agentstore.StateTimedOut || page.Items[1].Error.Message == "" {
		t.Errorf("errors %+v %+v", page.Items[4].Error, page.Items[1].Error)
	}
	if rec := serve(conversationHandler(f, false).ListConversationMessages, api.PlanPro, http.MethodGet, "/v1/agent-conversations/x/messages?after=-1", "", path); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a bad cursor: %d", rec.Code)
	}
	if rec := serve(conversationHandler(f, true).SendConversationMessage, api.PlanPro, http.MethodPost, "/x", `{"content":"hi"}`, path); rec.Code != http.StatusAccepted || f.sent.Content != "hi" {
		t.Errorf("sent %d %+v", rec.Code, f.sent)
	}
	send := func(body string) *httptest.ResponseRecorder {
		return serve(conversationHandler(f, true).SendConversationMessage, api.PlanPro, http.MethodPost, "/x", body, path)
	}
	if rec := send(`{"replaces":6}`); rec.Code != http.StatusAccepted || f.sent.Replaces != 6 || f.sent.Content != "" || f.sent.Files != nil {
		t.Errorf("the same again: %d %+v", rec.Code, f.sent)
	}
	if rec := send(`{"replaces":6,"content":"x","files":[]}`); rec.Code != http.StatusAccepted || f.sent.Files == nil {
		t.Errorf("without the files: %d %+v", rec.Code, f.sent)
	}
	for _, body := range []string{`{}`, `{"replaces":-1}`, `{"replaces":6,"content":" "}`} {
		if rec := send(body); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	for err, code := range map[error]string{agentstore.ErrConversationBusy: api.CodeAgentConversationBusy, agentstore.ErrMessageNotLast: api.CodeAgentMessageNotLast} {
		h := conversationHandler(&fakeConversations{err: err}, true)
		if rec := serve(h.SendConversationMessage, api.PlanPro, http.MethodPost, "/x", `{"replaces":1}`, path); rec.Code != http.StatusConflict || problemCode(t, rec) != code {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
	// Stopping works while conversations are switched off.
	if rec := serve(conversationHandler(f, false).StopConversation, api.PlanPro, http.MethodPost, "/x", "", path); rec.Code != http.StatusOK {
		t.Errorf("stop: %d", rec.Code)
	}
	if rec := serve(newHandler(&fakeStore{}).DeleteConversation, api.PlanPro, http.MethodDelete, "/x", "", path); problemCode(t, rec) != api.CodeAgentConversationNotFound {
		t.Errorf("no store: %d", rec.Code)
	}
}

// followed answers each poll with the next state, then ends the stream.
type followed struct {
	fakeConversations
	states []agentstore.LiveConversation
	end    context.CancelFunc
}

func (f *followed) FollowConversation(context.Context, string, string) (agentstore.LiveConversation, error) {
	next := f.states[0]
	if f.states = f.states[1:]; len(f.states) == 0 {
		f.end()
	}
	return next, nil
}

func (f *followed) ConversationMessages(_ context.Context, _, _ string, after int64, _ int) ([]agentstore.Message, error) {
	return f.messages[after:], nil
}

func TestStreamConversation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	working := agentstore.LiveConversation{LastSeq: 2, RunID: runID, RunState: agentstore.StateRunning, CallID: "a", Draft: "Looking "}
	more, other, done := working, working, working
	more.Draft = "Looking at it "
	other.CallID, other.Draft = "b", "Fixed "
	done.LastSeq, done.RunState, done.CallID, done.Draft = 3, agentstore.StateSucceeded, "", ""
	f := &followed{states: []agentstore.LiveConversation{working, more, more, other, done}, end: cancel}
	f.messages = []agentstore.Message{{Seq: 1, Role: "user", Content: "old"}, {Seq: 2, Role: "user", Content: "new", RunID: runID, RunState: agentstore.StateRunning},
		{Seq: 3, Role: "assistant", Content: "Fixed it.", RunID: runID, RunState: agentstore.StateSucceeded, ReplyTo: 2}}
	h := newHandler(&fakeStore{})
	h.Conversations = f
	h.StartStream = func(w http.ResponseWriter, _ *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc) {
		return w, ctx, func() {}
	}
	rec := serve(h.StreamConversation, api.PlanPro, http.MethodGet, "/v1/agent-conversations/x/stream?after=1", "", map[string]string{"id": conversationID})
	var kinds []string
	for line := range strings.Lines(rec.Body.String()) {
		if kind, ok := strings.CutPrefix(line, "event: "); ok {
			kinds = append(kinds, strings.TrimSpace(kind))
		}
	}
	if got := strings.Join(kinds, " "); got != "message state draft activity approvals draft draft message state" {
		t.Fatalf("events %s\n%s", got, rec.Body)
	}
	last := -1
	for _, want := range []string{`"content":"new"`, `"state":"working"`, `"text":"Looking ","reset":true`, `"text":"at it "}`, `"text":"Fixed ","reset":true`,
		"id: 3\n", `"state":"idle"`} {
		i := strings.Index(rec.Body.String()[last+1:], want)
		if i < 0 {
			t.Fatalf("no %s in order in\n%s", want, rec.Body)
		}
		last += i + 1
	}
}

// adr: 20261224213000 amendment 5 — the owner's stream names the tool and
// the calls that wait for approval; a page's says only what kind of work goes on.
func TestStreamShowsWork(t *testing.T) {
	working := agentstore.LiveConversation{RunID: runID, RunState: agentstore.StateRunning, CallID: "a", Activity: "mcp__gregale__gregale_browse"}
	waiting, asking := working, working
	waiting.PendingApprovals = "p1"
	asking.CallID, asking.Activity = "b", "gregale_"+api.AgentCapabilityAskUser
	stream := func(browser bool) string {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f := &followed{states: []agentstore.LiveConversation{working, waiting, waiting, asking, asking}, end: cancel}
		h := chatHandler(&f.fakeConversations, &fakeTokens{})
		h.Store = &fakeStore{approvals: []agentstore.Approval{
			{ID: "p0", RunID: runID, Tool: "web_fetch", Decision: "approve", ExpiresAt: time.Now().Add(time.Hour)},
			{ID: "p1", RunID: runID, Tool: "web_fetch", ExpiresAt: time.Now().Add(time.Hour)}}}
		h.Conversations = f
		h.StartStream = func(w http.ResponseWriter, _ *http.Request) (http.ResponseWriter, context.Context, context.CancelFunc) {
			return w, ctx, func() {}
		}
		if browser {
			return chat(h, (*agents.Handler).ChatStream, "gcv_live", "", "").Body.String()
		}
		return serve(h.StreamConversation, api.PlanPro, http.MethodGet, "/v1/agent-conversations/x/stream", "", map[string]string{"id": conversationID}).Body.String()
	}
	owner := stream(false)
	for want, n := range map[string]int{`"tool":"mcp__gregale__gregale_browse","kind":"browsing"`: 1, `{"kind":""}`: 1, "event: approvals": 3, `"id":"p1"`: 1,
		`"id":"p0"`: 0, `"items":[]`: 2, `"waiting_for":"approval"`: 1, "event: draft": 0} {
		if got := strings.Count(owner, want); got != n {
			t.Errorf("owner: %d of %s, want %d in\n%s", got, want, n, owner)
		}
	}
	page := stream(true)
	if strings.Contains(page, "approvals") || strings.Contains(page, "browse\"") || strings.Contains(page, runID) ||
		!strings.Contains(page, `{"kind":"browsing"}`) || !strings.Contains(page, `"waiting_for":"approval"`) {
		t.Errorf("page:\n%s", page)
	}
}
