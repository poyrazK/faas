package agents_test

// ADR-20261218143724 slice 5a, against migrated Postgres: a listed agent
// served as an A2A 1.0 server, each task a handoff to its inbox.
import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type a2aClient struct {
	t      *testing.T
	f      *eventFixture
	caller agentstore.A2ACaller
}

func (c a2aClient) do(method, rest string, body any, version bool) *httptest.ResponseRecorder {
	c.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, "/v1/a2a/agents/partner"+rest, &buf)
	if version {
		req.Header.Set("A2A-Version", "1.0")
	}
	w := httptest.NewRecorder()
	c.f.h.ServeA2A(w, req, "partner", rest, c.caller)
	return w
}

// rpc returns the JSON-RPC result, or the error code.
func (c a2aClient) rpc(method string, params any) (map[string]any, int) {
	c.t.Helper()
	w := c.do("POST", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, true)
	var out struct {
		Result map[string]any `json:"result"`
		Error  *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		c.t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
	}
	if out.Error != nil {
		return nil, out.Error.Code
	}
	return out.Result, 0
}

func a2aMessage(id, text string) map[string]any {
	return map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER", "parts": []map[string]any{{"text": text}}},
		"configuration": map[string]any{"returnImmediately": true}}
}

func taskOf(t *testing.T, res map[string]any) (id, state string) {
	t.Helper()
	task, ok := res["task"].(map[string]any)
	if !ok {
		task = res
	}
	status, _ := task["status"].(map[string]any)
	id, _ = task["id"].(string)
	state, _ = status["state"].(string)
	if id == "" || state == "" {
		t.Fatalf("not a task: %v", res)
	}
	return id, state
}

func TestA2AServer(t *testing.T) {
	f, _ := newCrossAccountFixture(t)
	f.h.Log = slog.New(slog.NewTextHandler(t.Output(), nil))
	ctx := t.Context()
	deliver := func() {
		t.Helper()
		if _, err := f.h.DeliverHandoffs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Accepts: []string{"handoffs", "a2a"},
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract.", PriceCents: 300}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	caller := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Account: callbackAccount}}
	if w := caller.do("GET", "/.well-known/agent-card.json", nil, false); w.Code != http.StatusNotFound {
		t.Fatalf("card without a listing: %d", w.Code)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 4}); err != nil {
		t.Fatal(err)
	}
	w := caller.do("GET", "/.well-known/agent-card.json", nil, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"protocolBinding":"JSONRPC"`) || !strings.Contains(w.Body.String(), `"streaming":true`) {
		t.Fatalf("card: %d %s", w.Code, w.Body.String())
	}
	anonymous := a2aClient{t: t, f: f}
	if w := anonymous.do("GET", "/.well-known/agent-card.json", nil, false); w.Code != http.StatusNotFound {
		t.Fatalf("a named listing's card without a credential: %d", w.Code)
	}
	if w := caller.do("POST", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "GetTask", "params": map[string]any{"id": "x"}}, false); !strings.Contains(w.Body.String(), "-32009") {
		t.Fatalf("no A2A-Version: %s", w.Body.String())
	}

	// A task is a handoff: the receiving agent accepts and completes it.
	res, code := caller.rpc("SendMessage", a2aMessage("m1", "Review the NDA"))
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, state := taskOf(t, res)
	if state != "TASK_STATE_SUBMITTED" {
		t.Fatal(state)
	}
	if again, _ := caller.rpc("SendMessage", a2aMessage("m1", "Review the NDA")); again == nil {
		t.Fatal("resend")
	} else if rid, _ := taskOf(t, again); rid != id {
		t.Fatalf("a resent message made a new task: %s", rid)
	}
	if _, code := caller.rpc("SendMessage", a2aMessage("m1", "Something else")); code != -32602 {
		t.Fatalf("a reused messageId: %d", code)
	}
	deliver()
	thread := "handoff-" + id
	if text := f.partnerCall(t, thread, "get_handoff", "read", map[string]string{"handoff_id": id}); !strings.Contains(text, "Review the NDA") || !strings.Contains(text, `"from":"a2a"`) {
		t.Fatalf("the receiver's view: %s", text)
	}
	handoffID(t, f.partnerCall(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": id}), "accepted")
	if res, _ := caller.rpc("GetTask", map[string]any{"id": id}); res == nil {
		t.Fatal("get")
	} else if _, s := taskOf(t, res); s != "TASK_STATE_WORKING" {
		t.Fatal(s)
	}

	// Input-required: the receiver asks, the caller answers on the task.
	answer := func(msg, text string) (map[string]any, int) {
		m := a2aMessage(msg, text)
		m["message"].(map[string]any)["taskId"] = id
		return caller.rpc("SendMessage", m)
	}
	if _, code := answer("a0", "Unasked"); code != -32004 {
		t.Fatalf("an answer before any question: %d", code)
	}
	if text := f.partnerCall(t, thread, "request_input", "ask", map[string]string{"handoff_id": id, "question": "Which jurisdiction?"}); !strings.Contains(text, `"waiting_for_answer":true`) {
		t.Fatalf("ask: %s", text)
	}
	if text := f.partnerCall(t, thread, "request_input", "ask2", map[string]string{"handoff_id": id, "question": "And the term?"}); !strings.Contains(text, "not answered") {
		t.Fatalf("a second open question: %s", text)
	}
	res, _ = caller.rpc("GetTask", map[string]any{"id": id})
	if body, _ := json.Marshal(res); !strings.Contains(string(body), `"TASK_STATE_INPUT_REQUIRED"`) || !strings.Contains(string(body), "Which jurisdiction?") {
		t.Fatalf("input-required task: %s", body)
	}
	if res, code := answer("a1", "Delaware"); code != 0 {
		t.Fatalf("answer: %d", code)
	} else if _, s := taskOf(t, res); s != "TASK_STATE_WORKING" {
		t.Fatal(s)
	}
	if res, code := answer("a1", "Delaware"); code != 0 || res == nil {
		t.Fatalf("a resent answer: %d", code)
	}
	if _, code := answer("a2", "Texas"); code != -32004 {
		t.Fatalf("a second answer: %d", code)
	}
	deliver()
	var delivered int
	if err := f.pool.QueryRow(ctx, `SELECT a2a_delivered FROM agent_handoffs WHERE id = $1`, id).Scan(&delivered); err != nil || delivered != 1 {
		t.Fatalf("answer delivery: %d %v", delivered, err)
	}
	if ev := f.inbox.messages[len(f.inbox.messages)-1]; !strings.Contains(string(ev.Data), `\"answer\":{\"task\":\"Delaware\"}`) || !strings.Contains(string(ev.Data), `"tool_call_id":"accept"`) {
		t.Fatalf("the answer event: %s", ev.Data)
	}
	if text := f.partnerCall(t, thread, "get_handoff", "read2", map[string]string{"handoff_id": id}); !strings.Contains(text, `"answer":{"task":"Delaware"}`) {
		t.Fatalf("the receiver's view of the answer: %s", text)
	}
	if text := f.partnerCall(t, "handoff-other", "request_input", "ask3", map[string]string{"handoff_id": id, "question": "?"}); strings.Contains(text, "waiting_for_answer") {
		t.Fatalf("another thread asked: %s", text)
	}
	handoffID(t, f.partnerCall(t, thread, "complete_handoff", "done", map[string]any{"handoff_id": id, "result": "Looks fine."}), "completed")
	deliver()
	res, _ = caller.rpc("GetTask", map[string]any{"id": id})
	if body, _ := json.Marshal(res); !strings.Contains(string(body), `"TASK_STATE_COMPLETED"`) || !strings.Contains(string(body), `"text":"Looks fine."`) {
		t.Fatalf("completed task: %s", body)
	}
	var charged int64
	if err := f.pool.QueryRow(ctx, `SELECT price_cents FROM agent_task_charges WHERE handoff_id = $1 AND caller_account_id = $2 AND allowance_id IS NULL`, id, callbackAccount).Scan(&charged); err != nil || charged != 300 {
		t.Fatalf("charge: %d %v", charged, err)
	}
	if _, code := caller.rpc("CancelTask", map[string]any{"id": id}); code != -32002 {
		t.Fatalf("cancel a completed task: %d", code)
	}

	// Cancel, list, and the HTTP+JSON binding.
	w = caller.do("POST", "/message:send", a2aMessage("m2", "Second contract"), true)
	if w.Code != 200 {
		t.Fatalf("REST send: %d %s", w.Code, w.Body.String())
	}
	var sent map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &sent)
	id2, _ := taskOf(t, sent)
	if w := caller.do("POST", "/tasks/"+id2+":cancel", map[string]any{}, true); w.Code != 200 || !strings.Contains(w.Body.String(), "TASK_STATE_CANCELED") {
		t.Fatalf("REST cancel: %d %s", w.Code, w.Body.String())
	}
	list, _ := caller.rpc("ListTasks", map[string]any{})
	if tasks, _ := list["tasks"].([]any); len(tasks) != 2 {
		t.Fatalf("list: %v", list)
	}

	// The app's own consumer key is a separate caller.
	var consumer string
	if err := f.pool.QueryRow(ctx, `INSERT INTO api_consumers (account_id, app_id, external_ref, name) VALUES ($1,$2,'acme','Acme') RETURNING id::text`,
		partnerAccount, partnerApp).Scan(&consumer); err != nil {
		t.Fatal(err)
	}
	other := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Consumer: consumer}}
	if _, code := other.rpc("GetTask", map[string]any{"id": id}); code != -32001 {
		t.Fatalf("another caller read a task: %d", code)
	}
	res, code = other.rpc("SendMessage", a2aMessage("m1", "Review the lease"))
	if code != 0 {
		t.Fatalf("consumer send: %d", code)
	}
	id3, _ := taskOf(t, res)

	// A stream starts with the task.
	sctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest("POST", "/v1/a2a/agents/partner", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"SubscribeToTask","params":{"id":"`+id3+`"}}`)).WithContext(sctx)
	req.Header.Set("A2A-Version", "1.0")
	sw := httptest.NewRecorder()
	f.h.ServeA2A(sw, req, "partner", "", other.caller)
	if !strings.HasPrefix(sw.Body.String(), `data: {"id":7,"jsonrpc":"2.0","result":{"task":`) || sw.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %q", sw.Body.String())
	}
}
