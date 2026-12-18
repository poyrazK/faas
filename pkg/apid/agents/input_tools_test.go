package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func newInputFixture(t *testing.T) *eventFixture {
	t.Helper()
	f := newEventFixture(t, "")
	f.now = f.now.Truncate(time.Microsecond)
	f.h.Store = f.store
	return f
}

func (f *eventFixture) human(c agents.CallbackCaller, key *state.APIKey, id string, answer any) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]any{"answer": answer})
	req := httptest.NewRequest(http.MethodPost, "/v1/agent-tools/inputs/"+id+"/answer", bytes.NewReader(body))
	req = req.WithContext(middleware.WithPrincipal(req.Context(), c.Account, key, nil))
	if id == "" {
		req.Method, req.URL.Path = http.MethodGet, "/v1/agent-tools/inputs"
		f.h.ListInputs(w, req, c)
	} else {
		req.SetPathValue("id", id)
		f.h.AnswerInput(w, req, c)
	}
	return w
}

func inputReply(t *testing.T, body, want string) api.AgentInput {
	t.Helper()
	var q api.AgentInput
	if err := json.Unmarshal([]byte(body), &q); err != nil || q.ID == "" || q.State != want {
		t.Fatalf("want %s: %s", want, body)
	}
	return q
}

func (f *eventFixture) inputPass(t *testing.T, want int) {
	t.Helper()
	if n, err := f.h.DeliverInputs(t.Context()); err != nil || n != want {
		t.Fatalf("input delivery: %d, %v, want %d", n, err, want)
	}
}

func TestHumanInputLifecycle(t *testing.T) {
	f := newInputFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, op := range []string{"ask_human", "get_input", "cancel_input"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_`+op+`"`) {
			t.Fatal(op)
		}
	}
	args := map[string]any{"question": "Which target?", "choices": []string{"staging", "production"}, "expires_in": "2h"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "triage"})
	inv := invocation(token, "triage", "ask", args)
	inv["operation"] = "gregale_ask_human"
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone: %d", code)
	}
	first := f.call(t, "triage", "ask_human", "ask", args)
	q := inputReply(t, first, "pending")
	if !q.ExpiresAt.Equal(f.now.Add(2*time.Hour)) || !bytes.Contains(f.inbox.messages[0].Data, []byte(`"subscription":true`)) {
		t.Fatal(first)
	}
	if first != f.call(t, "triage", "ask_human", "ask", args) || len(f.inbox.messages) != 1 {
		t.Fatal("duplicate ask")
	}
	ref := map[string]string{"input_id": q.ID}
	if answer := f.call(t, "other", "get_input", "try", ref); !strings.Contains(answer, "No such") {
		t.Fatal(answer)
	}
	if answer := f.call(t, "other", "cancel_input", "wrong", ref); !strings.Contains(answer, "No such") {
		t.Fatal(answer)
	}
	c := keyCaller(callbackAccount)
	list := f.human(c, nil, "", nil)
	var page api.AgentInputList
	if list.Code != 200 || list.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(list.Body.Bytes(), &page) != nil || len(page.Items) != 1 ||
		page.Items[0].Question != "Which target?" || page.Items[0].App != "my-api" || page.Items[0].ThreadID != "triage" || len(page.Items[0].Choices) != 2 {
		t.Fatalf("list: %d %s", list.Code, list.Body)
	}
	for _, key := range []*state.APIKey{{Scopes: []string{api.ScopeAgent}}, {Label: api.MCPLoginKeyLabel}, {AppID: eventApp}, {AgentRunTokenID: "run"}} {
		if f.human(c, key, "", nil).Code != 403 || f.human(c, key, q.ID, "staging").Code != 403 {
			t.Fatal("agent credential accepted")
		}
	}
	if f.human(f.caller, nil, q.ID, "staging").Code != 403 || f.human(keyCaller(otherAccount), nil, q.ID, "staging").Code != 404 {
		t.Fatal("wrong actor accepted")
	}
	denied := c
	denied.Authorize = func(state.ManagedRealtimeEndpoint) *api.Problem {
		return api.NewProblem(403, api.CodeForbidden, "Forbidden", "")
	}
	if f.human(denied, nil, q.ID, "staging").Code != 403 || strings.Contains(f.human(denied, nil, "", nil).Body.String(), "target") {
		t.Fatal("app scope ignored")
	}
	if f.human(c, nil, q.ID, "elsewhere").Code != 422 {
		t.Fatal("undeclared choice")
	}
	f.inputPass(t, 0)
	audit := ""
	f.h.Audit = func(_ context.Context, action, account string, data map[string]any) {
		b, _ := json.Marshal(data)
		audit = action + account + string(b)
	}
	res := f.human(c, &state.APIKey{ID: "operator"}, q.ID, "staging")
	if res.Code != 200 || !strings.Contains(audit, "api_key:operator") || strings.Contains(audit, "staging") {
		t.Fatalf("answer %d %s audit %s", res.Code, res.Body, audit)
	}
	if f.human(c, nil, q.ID, "production").Code != 409 || strings.Contains(f.human(c, nil, "", nil).Body.String(), q.ID) {
		t.Fatal("question still open")
	}
	f.inputPass(t, 1)
	n := len(f.inbox.messages)
	message := f.inbox.messages[n-1]
	var event struct {
		Type, Text string
		Call       string `json:"tool_call_id"`
	}
	if json.Unmarshal(message.Data, &event) != nil || event.Type != "subscription_event" || event.Call != "ask" || message.Metadata["thread_id"] != "triage" || message.EndpointID != eventEndpoint {
		t.Fatal(string(message.Data))
	}
	f.checkSealed(t, "SELECT definition,answer FROM agent_human_inputs WHERE answer IS NOT NULL", "input-definition", "input-answer")
	answer := inputReply(t, event.Text, "answered")
	if string(answer.Answer) != `"staging"` || !answer.Untrusted {
		t.Fatal(event.Text)
	}
	f.sql(t, "UPDATE agent_human_inputs SET next_attempt_at=closed_at WHERE id=$1", q.ID)
	f.inputPass(t, 1)
	if f.invokeAs(t, inv, &f.caller) != 200 || len(f.inbox.messages) != n {
		t.Fatal("late ask or delivery duplicated")
	}
	get := inputReply(t, f.call(t, "triage", "get_input", "status", ref), "answered")
	if !bytes.Equal(get.Answer, answer.Answer) {
		t.Fatal(get)
	}
}

type failedInputRegistration struct{ *agentstore.Store }

func (failedInputRegistration) RegisterInput(context.Context, string) error {
	return context.DeadlineExceeded
}

func TestHumanInputExpiryDuringReceiptRetry(t *testing.T) {
	f := newInputFixture(t)
	f.h.Store = failedInputRegistration{f.store}
	args := map[string]string{"question": "Where?", "expires_in": "1s"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "slow"})
	inv := invocation(token, "slow", "ask", args)
	inv["operation"] = "gregale_ask_human"
	if code := f.invokeAs(t, inv, &f.caller); code != http.StatusServiceUnavailable {
		t.Fatalf("receipt registration failure: %d", code)
	}
	first := inputReply(t, resultText(t, f.inbox.messages[0]), "pending")
	if w := f.human(keyCaller(callbackAccount), nil, "", nil); w.Code != 200 || strings.Contains(w.Body.String(), first.ID) {
		t.Fatalf("unregistered question visible: %d %s", w.Code, w.Body)
	}
	f.h.Store = f.store
	f.now = first.ExpiresAt
	f.inputPass(t, 0)
	if code := f.invokeAs(t, inv, &f.caller); code != 200 || len(f.inbox.messages) != 1 {
		t.Fatalf("retried receipt: %d, %d messages", code, len(f.inbox.messages))
	}
	f.inputPass(t, 1)
	event := f.inbox.messages[1]
	var payload struct{ Text string }
	if json.Unmarshal(event.Data, &payload) != nil || inputReply(t, payload.Text, "expired").ID != first.ID {
		t.Fatalf("wrong expiry: %s", event.Data)
	}
	f.inputPass(t, 0)
}

func TestHumanInputLimitsAndOwnership(t *testing.T) {
	f := newInputFixture(t)
	c := keyCaller(callbackAccount)
	thread := strings.Repeat("t", api.AgentCallbackThreadIDMaxBytes)
	args := map[string]string{"question": strings.Repeat("Q", api.AgentInputDefinitionMaxBytes-24)}
	id := strings.Repeat("a", 500)
	first := inputReply(t, f.call(t, thread, "ask_human", id, args), "pending")
	answer := strings.Repeat("x", api.AgentInputAnswerMaxBytes-6)
	if w := f.human(c, nil, first.ID, answer); w.Code != 200 {
		t.Fatalf("large answer %d %s", w.Code, w.Body)
	}
	f.inputPass(t, 1)
	if len(f.inbox.messages[1].Data) > api.AgentCallbackPayloadMaxBytes || !bytes.Contains(f.inbox.messages[1].Data, []byte(answer)) {
		t.Fatal("large answer cannot be delivered intact")
	}
	var pending api.AgentInput
	for i := range api.AgentInputsPendingPerAccount {
		pending = inputReply(t, f.call(t, "busy", "ask_human", fmt.Sprintf("ask-%d", i), args), "pending")
	}
	if v := f.call(t, "busy", "ask_human", "extra", args); !strings.Contains(v, "AgentInputsPendingPerAccount") {
		t.Fatalf("missing limit: %s", v)
	}
	f.sql(t, "UPDATE managed_realtime_endpoints SET app_id=$1 WHERE id=$2", otherEventApp, eventEndpoint)
	if w := f.human(c, nil, pending.ID, answer); w.Code != 404 {
		t.Fatal("answered a question after routing changed", w.Code)
	}
	if w := f.human(c, nil, "", nil); w.Code != 200 || strings.Contains(w.Body.String(), pending.ID) {
		t.Fatal("stale question in list", w.Code)
	}
}

func TestHumanInputFormAndRace(t *testing.T) {
	f := newInputFixture(t)
	args := map[string]any{"question": "Where?", "fields": []api.AgentInputField{
		{Name: "target", Label: "Target", Type: "choice", Required: true, Choices: []string{"a", "b"}},
		{Name: "reason", Label: "Why", Type: "text"},
	}}
	q := inputReply(t, f.call(t, "thread", "ask_human", "form", args), "pending")
	c := keyCaller(callbackAccount)
	for _, bad := range []any{"a", nil, map[string]string{}, map[string]string{"reason": "x"}, map[string]string{"target": "c"}, map[string]string{"target": "a", "extra": "ignored"}, map[string]string{"target": "a", "reason": strings.Repeat("x", 1150)}} {
		if w := f.human(c, nil, q.ID, bad); w.Code != 422 {
			t.Fatalf("invalid input accepted: %d %s", w.Code, w.Body)
		}
	}
	codes := make(chan int, 8)
	for i := range 8 {
		go func() { codes <- f.human(c, nil, q.ID, map[string]string{"target": []string{"a", "b"}[i%2]}).Code }()
	}
	winners := 0
	for range 8 {
		switch code := <-codes; code {
		case 200:
			winners++
		case 409:
		default:
			t.Fatalf("concurrent answer: %d", code)
		}
	}
	if winners != 1 {
		t.Fatalf("accepted %d responses", winners)
	}
	f.inputPass(t, 1)
	f.inputPass(t, 0)
}

func TestHumanInputDeadlinesAndRevocation(t *testing.T) {
	f := newInputFixture(t)
	c := keyCaller(callbackAccount)
	for i, bad := range []map[string]any{
		{"question": " "}, {"question": "test", "expires_in": "25h"}, {"question": "test", "choices": []string{"x", "x"}},
		{"question": "test", "fields": []any{}}, {"question": "test", "fields": []map[string]string{{"name": "x", "type": "password", "label": "Secret"}}},
		{"question": "test", "choices": []string{"a", "b"}, "fields": []any{}}, {"question": strings.Repeat("\"", 700)},
	} {
		if v := f.call(t, "t", "ask_human", fmt.Sprintf("bad-%d", i), bad); !strings.Contains(v, "invalid input") {
			t.Fatal(v)
		}
	}
	for _, op := range []string{"cancelled", "expired", "answered", "revoked"} {
		args := map[string]string{"question": "Summarize the issue", "expires_in": "5s"}
		q := inputReply(t, f.call(t, op, "ask_human", "ask", args), "pending")
		ref := map[string]string{"input_id": q.ID}
		switch op {
		case "cancelled":
			inputReply(t, f.call(t, op, "cancel_input", "stop", ref), op)
		case "expired":
			f.now = f.now.Add(5 * time.Second)
		case "answered", "revoked":
			if w := f.human(c, nil, q.ID, "Started yesterday"); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
		}
		if op == "revoked" {
			if _, err := f.h.Revocations.RevokeCallbacks(t.Context(), callbackAccount, eventEndpoint, op); err != nil {
				t.Fatal(err)
			}
			f.now = f.now.Add(time.Second)
			f.inputPass(t, 0)
			if v := f.call(t, op, "get_input", "after", ref); !strings.Contains(v, "No such") {
				t.Fatal(v)
			}
			continue
		}
		if w := f.human(c, nil, q.ID, "late"); w.Code != 409 {
			t.Fatal(w.Code, w.Body)
		}
		inputReply(t, f.call(t, op, "get_input", "status", ref), op)
		f.inputPass(t, 1)
	}
	f.now = f.now.Add(25 * time.Hour)
	f.inputPass(t, 0)
	var n int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM agent_human_inputs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("retained %d: %v", n, err)
	}
}
