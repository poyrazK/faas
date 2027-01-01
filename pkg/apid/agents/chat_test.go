package agents_test

// adr: 20261224213000 §10

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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

type fakeTokens struct {
	created agentstore.NewConversationToken
	revoked bool
	files   bool
	err     error
}

func (f *fakeTokens) CreateConversationToken(_ context.Context, _, _ string, n agentstore.NewConversationToken) (time.Time, error) {
	f.created = n
	return time.Now().Add(n.TTL), f.err
}

func (f *fakeTokens) ConversationTokenByHash(_ context.Context, hash []byte) (agentstore.ConversationToken, error) {
	if f.err != nil {
		return agentstore.ConversationToken{}, f.err
	}
	if want := sha256.Sum256([]byte("gcv_live")); string(hash) != string(want[:]) || f.revoked {
		return agentstore.ConversationToken{}, agentstore.ErrTokenInvalid
	}
	return agentstore.ConversationToken{ID: "t", AccountID: "a", ConversationID: conversationID, Origins: []string{"https://app.example.com"},
		MessagesLeft: 3, Files: f.files, ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func (f *fakeTokens) RevokeConversationTokens(context.Context, string, string) error {
	f.revoked = true
	return f.err
}

func chatHandler(f *fakeConversations, tokens *fakeTokens) *agents.Handler {
	h := conversationHandler(f, true)
	h.ConversationTokens = tokens
	h.ChatAccount = func(context.Context, string) (state.Account, error) {
		return state.Account{ID: "a", Plan: api.PlanPro, Status: state.AccountActive}, nil
	}
	return h
}

type chatServe = func(*agents.Handler, http.ResponseWriter, *http.Request, state.Account, agentstore.ConversationToken)

func chat(h *agents.Handler, serve chatServe, token, origin, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/agent-chat/messages", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.Chat(serve)(rec, r)
	return rec
}

func TestCreateConversationToken(t *testing.T) {
	path := map[string]string{"id": conversationID}
	post := func(f *fakeTokens, body string) *httptest.ResponseRecorder {
		return serve(chatHandler(&fakeConversations{}, f).CreateConversationToken, api.PlanPro, http.MethodPost, "/x", body, path)
	}
	f := &fakeTokens{}
	rec := post(f, `{"allowed_origins":["https://App.Example.com/","https://app.example.com","http://localhost:3000"]}`)
	var got api.AgentConversationToken
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	sum := sha256.Sum256([]byte(got.Token))
	if !strings.HasPrefix(got.Token, api.AgentConversationTokenPrefix) || string(f.created.Hash) != string(sum[:]) ||
		strings.Join(got.AllowedOrigins, " ") != "https://app.example.com http://localhost:3000" ||
		got.MaxMessages != api.AgentConversationTokenMessages || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("token %+v stored %+v", got, f.created)
	}
	for name, body := range map[string]string{
		"no origin":     `{}`,
		"any origin":    `{"allowed_origins":["*"]}`,
		"a wildcard":    `{"allowed_origins":["https://*.example.com"]}`,
		"plain http":    `{"allowed_origins":["http://example.com"]}`,
		"a path":        `{"allowed_origins":["https://example.com/chat"]}`,
		"too long":      `{"allowed_origins":["https://a.com"],"ttl_seconds":86401}`,
		"many messages": `{"allowed_origins":["https://a.com"],"max_messages":501}`,
		"no messages":   `{"allowed_origins":["https://a.com"],"max_messages":-1}`,
	} {
		if rec := post(&fakeTokens{}, body); rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
}

func TestChatAccess(t *testing.T) {
	const page = "https://app.example.com"
	h := chatHandler(&fakeConversations{}, &fakeTokens{})
	for name, tc := range map[string]struct {
		token, origin string
		want          int
	}{
		"its page":       {"gcv_live", page, http.StatusOK},
		"no browser":     {"gcv_live", "", http.StatusOK},
		"another page":   {"gcv_live", "https://evil.example.com", http.StatusForbidden},
		"a hidden page":  {"gcv_live", "null", http.StatusForbidden},
		"no token":       {"", page, http.StatusUnauthorized},
		"unknown token":  {"gcv_other", page, http.StatusUnauthorized},
		"an account key": {"fp_live", page, http.StatusUnauthorized},
	} {
		rec := chat(h, (*agents.Handler).ChatStatus, tc.token, tc.origin, "")
		if allowed := rec.Header().Get("Access-Control-Allow-Origin"); rec.Code != tc.want || (allowed != "") != (tc.want == http.StatusOK && tc.origin != "") {
			t.Errorf("%s: %d allowed %q", name, rec.Code, allowed)
		}
	}
	// A database failure must not look like a bad token.
	if rec := chat(chatHandler(&fakeConversations{}, &fakeTokens{err: errors.New("down")}), (*agents.Handler).ChatStatus, "gcv_live", page, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("lookup failed: %d", rec.Code)
	}
	for name, tc := range map[string]struct {
		status state.AccountStatus
		err    error
		want   int
	}{
		"suspended":    {"suspended", nil, http.StatusUnauthorized},
		"not released": {"", state.ErrNotFound, http.StatusUnauthorized},
		"not readable": {"", errors.New("down"), http.StatusServiceUnavailable},
	} {
		h.ChatAccount = func(context.Context, string) (state.Account, error) { return state.Account{Status: tc.status}, tc.err }
		if rec := chat(h, (*agents.Handler).ChatStatus, "gcv_live", page, ""); rec.Code != tc.want {
			t.Errorf("account %s: %d", name, rec.Code)
		}
	}
	h, last := chatHandler(&fakeConversations{}, &fakeTokens{}), 0
	for range api.AgentConversationTokenRequestBurst + 5 {
		last = chat(h, (*agents.Handler).ChatStatus, "gcv_live", page, "").Code
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("no pace: %d", last)
	}
}

// A visitor sees the chat and nothing about the runs or the account.
func TestChatHidesTheOwner(t *testing.T) {
	f := &fakeConversations{messages: []agentstore.Message{
		{Seq: 1, Role: "user", Content: "hi", RunID: runID, RunState: agentstore.StateFailed},
		{Seq: 2, Role: "assistant", RunID: runID, RunState: agentstore.StateFailed, ReplyTo: 1},
	}}
	h := chatHandler(f, &fakeTokens{})
	for name, call := range map[string]chatServe{"status": (*agents.Handler).ChatStatus, "messages": (*agents.Handler).ChatMessages, "stop": (*agents.Handler).ChatStop} {
		rec := chat(h, call, "gcv_live", "", "")
		if body := rec.Body.String(); rec.Code != http.StatusOK || strings.Contains(body, runID) || strings.Contains(body, conversationID) || strings.Contains(body, "triage") {
			t.Errorf("%s: %d %s", name, rec.Code, body)
		}
	}
	if rec := chat(h, (*agents.Handler).ChatMessages, "gcv_live", "", ""); !strings.Contains(rec.Body.String(), `"error_code":"failed"`) {
		t.Errorf("no error: %s", rec.Body)
	}
	if rec := chat(h, (*agents.Handler).ChatSend, "gcv_live", "", `{"content":"hello"}`); rec.Code != http.StatusAccepted || f.sent.TokenID != "t" {
		t.Errorf("sent %d %+v", rec.Code, f.sent)
	}
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"spent":         {agentstore.ErrTokenSpent, http.StatusForbidden, api.CodeAgentConversationTokenSpent},
		"too fast":      {&agentstore.LimitError{Limit: "AgentConversationBrowserPerMinute", Max: 10, Observed: 10}, http.StatusTooManyRequests, api.CodeAPIRateLimited},
		"many waiting":  {&agentstore.LimitError{Limit: "AgentConversationQueuedMax", Max: 10, Observed: 10}, http.StatusTooManyRequests, api.CodeAgentLimit},
		"owner's limit": {&agentstore.LimitError{Limit: "AgentRunsPerDay", Max: 100, Observed: 100}, http.StatusServiceUnavailable, ""},
	} {
		rec := chat(chatHandler(&fakeConversations{err: tc.err}, &fakeTokens{}), (*agents.Handler).ChatSend, "gcv_live", "", `{"content":"x"}`)
		if rec.Code != tc.status || tc.code != "" && problemCode(t, rec) != tc.code || strings.Contains(rec.Body.String(), "AgentRunsPerDay") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}
