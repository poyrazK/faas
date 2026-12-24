package agents_test

// ADR-20261218143724 slice 5c: hosted agents sending tasks to an outside
// A2A agent their organization allows, against migrated Postgres and a fake
// outside agent.
import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// outsideAgent is a fake A2A 1.0 agent: a card with an API key scheme and
// a JSON-RPC endpoint whose task state the test sets.
type outsideAgent struct {
	mu      sync.Mutex
	srv     *httptest.Server
	skills  []string
	state   string
	calls   []string
	keys    []string
	sent    []json.RawMessage
	cancels []string
	// question is the status message while the task is input-required;
	// answers are the messages sent into an existing task, after which
	// the task moves to afterAnswer.
	question, questionID, afterAnswer string
	answers                           []json.RawMessage
	// streaming offers SubscribeToTask; returnFile adds a file part to
	// the completed task.
	streaming, returnFile bool
	subscribed            int
	// onSend runs while a new task is being sent; tokenStatus is the token
	// endpoint's answer.
	onSend      func()
	tokenStatus int
	// token is what the token endpoint issues and the agent takes; pollCode
	// and pollStatus are a JSON-RPC error and an HTTP status for GetTask.
	token                string
	pollCode, pollStatus int
}

func newOutsideAgent(t *testing.T) *outsideAgent {
	a := &outsideAgent{skills: []string{"research"}, state: "TASK_STATE_WORKING", token: "tok-1"}
	a.srv = httptest.NewTLSServer(http.HandlerFunc(a.serve))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *outsideAgent) card(path string) map[string]any {
	skills := []map[string]any{}
	for _, s := range a.skills {
		skills = append(skills, map[string]any{"id": s, "name": s, "description": "d", "tags": []string{}})
	}
	card := map[string]any{"name": "Research agent", "description": "Finds papers.", "version": "1",
		"supportedInterfaces": []map[string]any{{"url": a.srv.URL + "/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}},
		"capabilities":        map[string]any{"streaming": a.streaming}, "defaultInputModes": []string{"text/plain"}, "defaultOutputModes": []string{"text/plain"}, "skills": skills,
		"securitySchemes":      map[string]any{"key": map[string]any{"apiKeySecurityScheme": map[string]any{"location": "header", "name": "X-Api-Key"}}},
		"securityRequirements": []map[string]any{{"schemes": map[string]any{"key": map[string]any{"list": []string{}}}}}}
	// A card served as if from Gregale's own A2A URL (slice 5d).
	if path == "/gregale-card.json" {
		card["supportedInterfaces"] = []map[string]any{{"url": "https://api.example.test/v1/a2a/agents/research", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}}
	}
	if path == "/oauth-card.json" {
		card["securitySchemes"] = map[string]any{"cc": map[string]any{"oauth2SecurityScheme": map[string]any{"flows": map[string]any{
			"clientCredentials": map[string]any{"tokenUrl": a.srv.URL + "/token", "scopes": map[string]any{}}}}}}
		card["securityRequirements"] = []map[string]any{{"schemes": map[string]any{"cc": map[string]any{"list": []string{}}}}}
	}
	if path == "/oidc-card.json" {
		card["securitySchemes"] = map[string]any{"oidc": map[string]any{"openIdConnectSecurityScheme": map[string]any{"openIdConnectUrl": a.srv.URL}}}
		card["securityRequirements"] = []map[string]any{{"schemes": map[string]any{"oidc": map[string]any{"list": []string{}}}}}
	}
	return card
}

func (a *outsideAgent) serve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if r.Method != http.MethodGet {
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "SubscribeToTask" && r.Header.Get("X-Api-Key") == "k-1" {
			a.stream(w, r, req.Params)
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.URL.Path == "/token" {
		if a.tokenStatus != http.StatusOK {
			w.WriteHeader(a.tokenStatus)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": a.token, "token_type": "Bearer", "expires_in": 3600})
		return
	}
	if r.Header.Get("Authorization") == "Bearer "+a.token {
		r.Header.Set("X-Api-Key", "k-1")
	}
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(a.card(r.URL.Path))
		return
	}
	a.calls = append(a.calls, req.Method)
	a.keys = append(a.keys, r.Header.Get("X-Api-Key")+"|"+r.Header.Get("A2A-Version"))
	if r.Header.Get("X-Api-Key") != "k-1" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if req.Method == "GetTask" && a.pollStatus != 0 {
		w.WriteHeader(a.pollStatus)
		return
	}
	if req.Method == "GetTask" && a.pollCode != 0 {
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": a.pollCode, "message": "no"}})
		return
	}
	status := func() map[string]any {
		st := map[string]any{"state": a.state}
		if a.state == "TASK_STATE_INPUT_REQUIRED" {
			st["message"] = map[string]any{"messageId": a.questionID, "role": "ROLE_AGENT", "parts": []map[string]any{{"text": a.question}}}
		}
		return st
	}
	task := map[string]any{"id": "t-" + strconv.Itoa(len(a.sent)), "contextId": "c", "status": status()}
	switch req.Method {
	case "SendMessage":
		var p struct {
			Message struct {
				TaskID string `json:"taskId"`
			} `json:"message"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Message.TaskID != "" {
			a.answers = append(a.answers, req.Params)
			a.state = a.afterAnswer
			task["id"], task["status"] = p.Message.TaskID, status()
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": task}})
			return
		}
		if a.onSend != nil {
			a.onSend()
		}
		a.sent = append(a.sent, req.Params)
		task["id"] = "t-" + strconv.Itoa(len(a.sent))
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": task}})
	case "GetTask", "CancelTask":
		var p struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(req.Params, &p)
		task["id"] = p.ID
		if req.Method == "CancelTask" {
			a.cancels = append(a.cancels, p.ID)
			task["status"] = map[string]any{"state": "TASK_STATE_CANCELED"}
		}
		if a.state == "TASK_STATE_COMPLETED" {
			parts := []map[string]any{{"text": "Found 3 papers"}, {"data": map[string]any{"n": 3}}}
			if a.returnFile {
				parts = append(parts, map[string]any{"raw": []byte("three papers"), "filename": "report.txt", "mediaType": "text/plain"},
					map[string]any{"url": "https://example.com/more.pdf"})
			}
			task["artifacts"] = []map[string]any{{"artifactId": "a", "parts": parts}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": task})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "no"}})
	}
}

// stream answers SubscribeToTask: a status update each time the task's
// state changes, until the client goes away.
func (a *outsideAgent) stream(w http.ResponseWriter, r *http.Request, params json.RawMessage) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(params, &p)
	a.set(func() { a.subscribed++ })
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	last := ""
	for {
		var state string
		a.set(func() { state = a.state })
		if state != last {
			last = state
			ev, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"statusUpdate": map[string]any{
				"taskId": p.ID, "contextId": "c", "status": map[string]any{"state": state}}}})
			_, _ = w.Write([]byte("data: " + string(ev) + "\n\n"))
			w.(http.Flusher).Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (a *outsideAgent) seen() (calls, keys, cancels []string, sent []json.RawMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.calls...), append([]string(nil), a.keys...), append([]string(nil), a.cancels...), append([]json.RawMessage(nil), a.sent...)
}

func (a *outsideAgent) set(fn func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn()
}

func ownerCall(t *testing.T, serve func(http.ResponseWriter, *http.Request), id string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", "/", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if id != "" {
		req.SetPathValue("id", id)
	}
	w := httptest.NewRecorder()
	serve(w, req)
	return w
}

func TestA2AOutbound(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	agent := newOutsideAgent(t)
	f.h.A2AClient = agent.srv.Client()
	owner := state.Account{ID: callbackAccount}
	deliver := func() {
		t.Helper()
		if _, err := deliverAll(ctx, f.h); err != nil {
			t.Fatal(err)
		}
	}
	task := map[string]any{"agent": "a2a:research", "task": "Find papers on snapshot restore", "context": map[string]any{"year": 2026}}

	// Off by flag, and without an allowance, there is no such agent.
	if text := f.call(t, "worker", "handoff", "off", task); !strings.Contains(text, "No such handoff or available agent") {
		t.Fatalf("flag off: %s", text)
	}
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	if text := f.call(t, "worker", "handoff", "none", task); !strings.Contains(text, "No such handoff or available agent") {
		t.Fatalf("no allowance: %s", text)
	}

	// Allowing it: the card's scheme needs a credential; a card asking for a
	// scheme Gregale cannot send is refused; the estimate is required.
	create := func(body map[string]any) *httptest.ResponseRecorder {
		return ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.CreateA2ARemote(w, r, owner, org) }, "", body)
	}
	base := func() map[string]any {
		return map[string]any{"name": "research", "card_url": agent.srv.URL, "estimate_cents": 25}
	}
	if w := create(base()); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "credential") {
		t.Fatalf("without a credential: %d %s", w.Code, w.Body.String())
	}
	oidc := base()
	oidc["card_url"], oidc["credential"] = agent.srv.URL+"/oidc-card.json", "k-1"
	if w := create(oidc); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cannot send") {
		t.Fatalf("unsupported scheme: %d %s", w.Code, w.Body.String())
	}
	noEstimate := base()
	delete(noEstimate, "estimate_cents")
	noEstimate["credential"] = "k-1"
	if w := create(noEstimate); w.Code != http.StatusBadRequest {
		t.Fatalf("without an estimate: %d", w.Code)
	}
	ok := base()
	ok["credential"] = "k-1"
	w := create(ok)
	if w.Code != http.StatusCreated || strings.Contains(w.Body.String(), "k-1") || !strings.Contains(w.Body.String(), `"auth_header":"X-Api-Key"`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var remote struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &remote)

	// The first task waits for the organization's approval, then goes out
	// with the key, and the outside task is followed to its result.
	if text := f.call(t, "worker", "handoff", "contract", map[string]any{"agent": "a2a:research", "task": "x", "result_schema": map[string]any{"type": "object"}}); !strings.Contains(text, "result_schema") {
		t.Fatalf("contract on an outbound task: %s", text)
	}
	first := handoffID(t, f.call(t, "worker", "handoff", "first", task), "pending")
	deliver()
	if calls, _, _, _ := agent.seen(); len(calls) != 0 {
		t.Fatalf("sent before approval: %v", calls)
	}
	if code := decide(t, func(w http.ResponseWriter, r *http.Request) { f.h.ApproveHandoff(w, r, owner, org) }, first); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	deliver()
	calls, keys, _, sent := agent.seen()
	if len(calls) != 1 || calls[0] != "SendMessage" || keys[0] != "k-1|1.0" || !strings.Contains(string(sent[0]), "snapshot restore") ||
		!strings.Contains(string(sent[0]), `"year":2026`) || !strings.Contains(string(sent[0]), first) {
		t.Fatalf("send: %v %v %s", calls, keys, sent)
	}
	deliver()
	got := f.call(t, "worker", "get_handoff", "get1", map[string]string{"handoff_id": first})
	if !strings.Contains(got, `"state":"accepted"`) || !strings.Contains(got, `"agent":"a2a:research"`) {
		t.Fatalf("accepted: %s", got)
	}
	agent.set(func() { agent.state = "TASK_STATE_COMPLETED" })
	f.now = f.now.Add(6 * time.Second)
	deliver()
	got = f.call(t, "worker", "get_handoff", "get2", map[string]string{"handoff_id": first})
	if !strings.Contains(got, `"state":"completed"`) || !strings.Contains(got, "Found 3 papers") || !strings.Contains(got, `"data":{"n":3}`) {
		t.Fatalf("completed: %s", got)
	}

	// Approved once, the next task goes straight out; cancelling it cancels
	// the outside task.
	agent.set(func() { agent.state = "TASK_STATE_WORKING" })
	second := handoffID(t, f.call(t, "worker", "handoff", "second", task), "pending")
	deliver()
	f.call(t, "worker", "cancel_handoff", "cancel", map[string]string{"handoff_id": second})
	deliver()
	if _, _, cancels, _ := agent.seen(); len(cancels) != 1 || cancels[0] != "t-2" {
		t.Fatalf("cancel: %v", cancels)
	}

	// A changed card ends the task it was about to send and refuses new
	// ones until the organization accepts the card again.
	agent.set(func() { agent.skills = []string{"research", "summarize"} })
	third := handoffID(t, f.call(t, "worker", "handoff", "third", task), "pending")
	deliver()
	got = f.call(t, "worker", "get_handoff", "get3", map[string]string{"handoff_id": third})
	if !strings.Contains(got, `"state":"declined"`) || !strings.Contains(got, "card changed") {
		t.Fatalf("changed card: %s", got)
	}
	if text := f.call(t, "worker", "handoff", "refused", task); !strings.Contains(text, "card changed") {
		t.Fatalf("after a change: %s", text)
	}
	update := func(body map[string]any) *httptest.ResponseRecorder {
		return ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.UpdateA2ARemote(w, r, owner, org) }, remote.ID, body)
	}
	if w := update(map[string]any{"accept_card": true}); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "changed_digest") {
		t.Fatalf("accept card: %d %s", w.Code, w.Body.String())
	}
	handoffID(t, f.call(t, "worker", "handoff", "fourth", task), "pending")

	// A wrong credential is the outside agent's refusal: declined.
	if w := update(map[string]any{"auth": map[string]any{"credential": "wrong"}}); w.Code != http.StatusOK {
		t.Fatalf("new credential: %d %s", w.Code, w.Body.String())
	}
	fifth := handoffID(t, f.call(t, "worker", "handoff", "fifth", task), "pending")
	deliver()
	got = f.call(t, "worker", "get_handoff", "get5", map[string]string{"handoff_id": fifth})
	if !strings.Contains(got, `"state":"declined"`) || !strings.Contains(got, "HTTP 401") {
		t.Fatalf("refused credential: %s", got)
	}

	// Revoking the allowance cancels open tasks on their next read.
	if code := decide(t, func(w http.ResponseWriter, r *http.Request) { f.h.RevokeA2ARemote(w, r, owner, org) }, remote.ID); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	if text := f.call(t, "worker", "handoff", "revoked", task); !strings.Contains(text, "No such handoff or available agent") {
		t.Fatalf("after revoke: %s", text)
	}

	// In a mission, the estimate is reserved against the budget at offer.
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	priced := map[string]any{"name": "pricey", "card_url": agent.srv.URL, "estimate_cents": 60, "approval": "never", "credential": "k-1"}
	if w := create(priced); w.Code != http.StatusCreated {
		t.Fatalf("second remote: %d %s", w.Code, w.Body.String())
	}
	mission(t, f.call(t, "lead", "start_mission", "m", map[string]any{"budget_cents": 100, "title": "Outside research"}), "open")
	outside := map[string]any{"agent": "a2a:pricey", "task": "Find papers"}
	handoffID(t, f.call(t, "lead", "handoff", "m1", outside), "pending")
	// Over the budget the call waits for a person (slice 1d).
	f.call(t, "lead", "handoff", "m2", outside)
	if text := f.resultFor(t, "m2"); text != "" {
		t.Fatalf("second estimate over the budget was answered, want it parked: %s", text)
	}
}

// adr: 20261218143724 amendment 14 — an organization's outside agent may be
// sent a secret group value instead of a stored credential. Naming one
// needs the right to manage the organization's secret groups; secretd opens
// it for each call; a value secretd refuses declines the task.
func TestA2AOutboundSecretCredential(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	agent := newOutsideAgent(t)
	f.h.A2AClient = agent.srv.Client()
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	owner := state.Account{ID: callbackAccount}
	create := func(body map[string]any) *httptest.ResponseRecorder {
		return ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.CreateA2ARemote(w, r, owner, org) }, "", body)
	}
	body := func() map[string]any {
		return map[string]any{"name": "research", "card_url": agent.srv.URL, "estimate_cents": 0, "approval": "never",
			"credential_secret": map[string]any{"group": "partners", "key": "ACME_KEY"}}
	}
	if w := create(body()); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not on") {
		t.Fatalf("without secretd: %d %s", w.Code, w.Body.String())
	}
	allowed := false
	f.h.A2ASecretOwner = func(w http.ResponseWriter, _ *http.Request, orgID string) (string, bool) {
		if !allowed || orgID != org {
			w.WriteHeader(http.StatusForbidden)
			return "", false
		}
		return callbackAccount, true
	}
	if w := create(body()); w.Code != http.StatusForbidden {
		t.Fatalf("without the secret group right: %d %s", w.Code, w.Body.String())
	}
	allowed = true
	both := body()
	both["credential"] = "k-1"
	if w := create(both); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not both") {
		t.Fatalf("credential and credential_secret: %d %s", w.Code, w.Body.String())
	}
	w := create(body())
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"secret_group":"partners"`) || !strings.Contains(w.Body.String(), `"secret_key":"ACME_KEY"`) {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var remote struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &remote)

	var mu sync.Mutex
	var opened []string
	value, refuse := "k-1", ""
	f.h.OpenA2ACredential = func(_ context.Context, account, group, key, remoteID string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, account+"/"+group+"/"+key+"/"+remoteID)
		if refuse != "" {
			return nil, &agents.A2ACredentialRefused{Reason: refuse}
		}
		return []byte(value), nil
	}
	task := map[string]any{"agent": "a2a:research", "task": "Find papers"}
	first := handoffID(t, f.call(t, "worker", "handoff", "first", task), "pending")
	if _, err := deliverAll(ctx, f.h); err != nil {
		t.Fatal(err)
	}
	if _, keys, _, _ := agent.seen(); len(keys) != 1 || keys[0] != "k-1|1.0" {
		t.Fatalf("sent with %v", keys)
	}
	if len(opened) != 1 || opened[0] != callbackAccount+"/partners/ACME_KEY/"+remote.ID {
		t.Fatalf("opened %v", opened)
	}
	if got := f.call(t, "worker", "get_handoff", "g1", map[string]string{"handoff_id": first}); !strings.Contains(got, `"state":"accepted"`) {
		t.Fatalf("accepted: %s", got)
	}

	// A value secretd will not give ends the next task.
	mu.Lock()
	refuse = "the account has no such secret group value"
	mu.Unlock()
	second := handoffID(t, f.call(t, "worker", "handoff", "second", task), "pending")
	if _, err := deliverAll(ctx, f.h); err != nil {
		t.Fatal(err)
	}
	got := f.call(t, "worker", "get_handoff", "g2", map[string]string{"handoff_id": second})
	if !strings.Contains(got, `"state":"declined"`) || !strings.Contains(got, "partners/ACME_KEY cannot be sent") {
		t.Fatalf("refused value: %s", got)
	}

	// Pinning a new card may move where the value goes: it needs the same
	// right.
	agent.set(func() { agent.skills = []string{"research", "summarize"} })
	allowed = false
	upd := ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.UpdateA2ARemote(w, r, owner, org) }, remote.ID, map[string]any{"accept_card": true})
	if upd.Code != http.StatusForbidden {
		t.Fatalf("accept card without the right: %d %s", upd.Code, upd.Body.String())
	}
}

// adr: 20261218143724 amendment 14 — an outside agent's input-required
// question reaches the sending thread; its gregale_answer_handoff goes
// into the same outside task, and a question already answered is not asked
// again while the outside agent catches up.
func TestA2AOutboundInputRequired(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	agent := newOutsideAgent(t)
	f.h.A2AClient = agent.srv.Client()
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	owner := state.Account{ID: callbackAccount}
	deliver := func() {
		t.Helper()
		if _, err := deliverAll(ctx, f.h); err != nil {
			t.Fatal(err)
		}
	}
	w := ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.CreateA2ARemote(w, r, owner, org) }, "",
		map[string]any{"name": "research", "card_url": agent.srv.URL, "estimate_cents": 0, "approval": "never", "credential": "k-1"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	agent.set(func() {
		agent.state, agent.question, agent.questionID, agent.afterAnswer = "TASK_STATE_INPUT_REQUIRED", "Which year?", "q-1", "TASK_STATE_INPUT_REQUIRED"
	})
	id := handoffID(t, f.call(t, "worker", "handoff", "send", map[string]any{"agent": "a2a:research", "task": "Find papers"}), "pending")
	if text := f.call(t, "worker", "answer_handoff", "early", map[string]any{"handoff_id": id, "answer": "2026"}); !strings.Contains(text, "not waiting for input") {
		t.Fatalf("answer before a question: %s", text)
	}
	deliver() // sends; the outside agent asks
	deliver() // tells the sending thread
	got := f.call(t, "worker", "get_handoff", "g1", map[string]string{"handoff_id": id})
	if !strings.Contains(got, `"state":"accepted"`) || !strings.Contains(got, "Which year?") || !strings.Contains(got, `"waiting_for_answer":true`) {
		t.Fatalf("question: %s", got)
	}
	told := false
	for _, m := range f.inbox.messages {
		if strings.Contains(string(m.Data), "Which year?") && strings.Contains(string(m.Data), `"tool_call_id":"send"`) {
			told = true
		}
	}
	if !told {
		t.Fatal("the sending thread was not told of the question")
	}
	if text := f.call(t, "lead", "answer_handoff", "other", map[string]any{"handoff_id": id, "answer": "2026"}); !strings.Contains(text, "No such handoff") && !strings.Contains(text, "only the sender") {
		t.Fatalf("another thread answering: %s", text)
	}
	if text := f.call(t, "worker", "answer_handoff", "a1", map[string]any{"handoff_id": id, "answer": "2026", "context": map[string]any{"venue": "OSDI"}}); !strings.Contains(text, id) {
		t.Fatalf("answer: %s", text)
	}
	// The outside agent still shows the answered question for a while: not
	// asked again.
	deliver()
	agent.mu.Lock()
	answers := append([]json.RawMessage(nil), agent.answers...)
	agent.mu.Unlock()
	if len(answers) != 1 || !strings.Contains(string(answers[0]), `"taskId":"t-1"`) || !strings.Contains(string(answers[0]), "2026") ||
		!strings.Contains(string(answers[0]), `"venue":"OSDI"`) || !strings.Contains(string(answers[0]), id+"-answer-1") {
		t.Fatalf("answers sent: %s", answers)
	}
	f.now = f.now.Add(6 * time.Second)
	deliver()
	got = f.call(t, "worker", "get_handoff", "g2", map[string]string{"handoff_id": id})
	if strings.Contains(got, `"waiting_for_answer":true`) || !strings.Contains(got, "2026") {
		t.Fatalf("after the answer: %s", got)
	}
	// A new question is a second turn; then the task completes.
	agent.set(func() {
		agent.question, agent.questionID, agent.afterAnswer = "Which venue?", "q-2", "TASK_STATE_WORKING"
	})
	f.now = f.now.Add(6 * time.Second)
	deliver()
	got = f.call(t, "worker", "get_handoff", "g3", map[string]string{"handoff_id": id})
	if !strings.Contains(got, "Which venue?") || !strings.Contains(got, `"waiting_for_answer":true`) {
		t.Fatalf("second question: %s", got)
	}
	f.call(t, "worker", "answer_handoff", "a2", map[string]any{"handoff_id": id, "answer": "OSDI"})
	deliver()
	agent.set(func() { agent.state = "TASK_STATE_COMPLETED" })
	f.now = f.now.Add(6 * time.Second)
	deliver()
	got = f.call(t, "worker", "get_handoff", "g4", map[string]string{"handoff_id": id})
	if !strings.Contains(got, `"state":"completed"`) || !strings.Contains(got, "Found 3 papers") {
		t.Fatalf("completed: %s", got)
	}
}

// adr: 20261218143724 amendment 14 — a task to an outside agent carries the
// thread's artifacts as file parts; raw file parts it returns become
// artifacts the sending thread reads; an agent that streams is followed,
// so its result arrives without waiting for the next poll.
func TestA2AOutboundFilesAndStreaming(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sb := &sandboxes.Handler{Store: f.store}
	f.h.ExecOpen, f.h.BrowserSessions, f.h.Files = sb.AdmitExecSession, f.store, files
	queueSandbox(t, f, "open", map[string]any{"action": "open"})
	src := claimExec(t, f, "source")
	finishExec(t, f, src, nextExec(t, f, src, api.SandboxExecActionFileList), map[string]any{})
	agent := newOutsideAgent(t)
	agent.streaming, agent.returnFile = true, true
	f.h.A2AClient = agent.srv.Client()
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	t.Cleanup(f.h.WaitA2AStreams)
	owner := state.Account{ID: callbackAccount}
	w := ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.CreateA2ARemote(w, r, owner, org) }, "",
		map[string]any{"name": "research", "card_url": agent.srv.URL, "estimate_cents": 0, "approval": "never", "credential": "k-1"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	task := func(extra map[string]any) map[string]any {
		out := map[string]any{"agent": "a2a:research", "task": "Summarize the attached notes"}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	probe := handoffID(t, f.call(t, "worker", "handoff", "probe", task(nil)), "pending")
	var org2, acct string
	var rev int64
	if err := f.pool.QueryRow(ctx, `SELECT sender_org, sender_account, sender_revision FROM agent_handoffs WHERE id = $1`, probe).Scan(&org2, &acct, &rev); err != nil {
		t.Fatal(err)
	}
	notes := []byte("notes on snapshot restore")
	id := uuid.NewString()
	receipt, _ := json.Marshal(api.AgentArtifactReceipt{Bytes: int64(len(notes)), SHA256: agentartifacts.Digest(notes)})
	f.sql(t, `INSERT INTO agent_artifacts (id,account_id,org_id,app_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,name,expires_at,sweep_after)
	 VALUES ($1,$2,$8,$3,$4,'worker',$5,$6,$7,'notes.md',now()+interval '1 day',now()+interval '1 day')`, id, callbackAccount, eventApp, eventEndpoint, org2, acct, rev, org)
	f.sql(t, `INSERT INTO sandbox_actions (id,session_id,account_id,seq,kind,endpoint_id,thread_id,tool_call_id,issued_at,state,exit_code,output,finished_at)
	 VALUES ($1,$2,$3,1000+(SELECT count(*) FROM sandbox_actions),'artifact_save',$4,'worker','save-notes',now(),'done',0,$5,now())`, id, src.ID, callbackAccount, eventEndpoint, receipt)
	if err := files.Put(ctx, agentartifacts.Key(callbackAccount, id), bytes.NewReader(notes)); err != nil {
		t.Fatal(err)
	}

	// Files go only to outside agents, and only ones the thread can read.
	if text := f.call(t, "worker", "handoff", "inside", map[string]any{"agent": "partner", "task": "x", "files": []string{id}}); !strings.Contains(text, "only to outside agents") {
		t.Fatalf("files inside Gregale: %s", text)
	}
	if text := f.call(t, "worker", "handoff", "unknown", task(map[string]any{"files": []string{uuid.NewString()}})); !strings.Contains(text, "no artifact") {
		t.Fatalf("unknown file: %s", text)
	}
	withFile := handoffID(t, f.call(t, "worker", "handoff", "file", task(map[string]any{"files": []string{id}})), "pending")
	if _, err := deliverAll(ctx, f.h); err != nil {
		t.Fatal(err)
	}
	_, _, _, sent := agent.seen()
	var withPart bool
	for _, p := range sent {
		withPart = withPart || strings.Contains(string(p), base64.StdEncoding.EncodeToString(notes)) && strings.Contains(string(p), `"filename":"notes.md"`)
	}
	if len(sent) != 2 || !withPart {
		t.Fatalf("sent: %s", sent)
	}

	// The outside agent streams: completing the task reaches the handoff
	// without another delivery pass.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		agent.set(func() { n = agent.subscribed })
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("streams opened: %d", n)
		}
		time.Sleep(20 * time.Millisecond)
	}
	agent.set(func() { agent.state = "TASK_STATE_COMPLETED" })
	var got string
	for i := 0; ; i++ {
		got = f.call(t, "worker", "get_handoff", "g"+strconv.Itoa(i), map[string]string{"handoff_id": withFile})
		if strings.Contains(got, `"state":"completed"`) || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	var status struct {
		State  string            `json:"state"`
		Files  map[string]string `json:"files"`
		Result json.RawMessage   `json:"result"`
	}
	if err := json.Unmarshal([]byte(got), &status); err != nil || status.State != "completed" || status.Files["report.txt"] == "" ||
		!strings.Contains(string(status.Result), `"files_not_fetched":1`) {
		t.Fatalf("completed with files: %s", got)
	}
	stored := readObject(t, f, callbackAccount, status.Files["report.txt"])
	if string(stored) != "three papers" {
		t.Fatalf("stored file: %q", stored)
	}
	if listed := f.call(t, "worker", "list_artifacts", "list", map[string]any{}); !strings.Contains(listed, "report.txt") {
		t.Fatalf("the sending thread cannot see the returned file: %s", listed)
	}
}

// newOutboundFixture allows one outside agent, "research", for the worker's
// organization.
func newOutboundFixture(t *testing.T, card string, body map[string]any) (*eventFixture, *outsideAgent) {
	t.Helper()
	f, org := newCrossAccountFixture(t)
	agent := newOutsideAgent(t)
	f.h.A2AClient = agent.srv.Client()
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	body["name"], body["card_url"], body["approval"] = "research", agent.srv.URL+card, "never"
	w := ownerCall(t, func(w http.ResponseWriter, r *http.Request) {
		f.h.CreateA2ARemote(w, r, state.Account{ID: callbackAccount}, org)
	}, "", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("allow: %d %s", w.Code, w.Body.String())
	}
	return f, agent
}

var findPapers = map[string]any{"agent": "a2a:research", "task": "Find papers"}

// adr: 20261218143724 slice 5c-2 — a question that arrives while an earlier
// notice is being delivered is still delivered.
func TestA2AOutboundQuestionDuringDelivery(t *testing.T) {
	f, _ := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	ctx := t.Context()
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	if err := f.h.DeliverA2AOutside(ctx); err != nil { // sends it
		t.Fatal(err)
	}
	lease := f.now.Add(time.Minute)
	claimed, err := f.store.ClaimA2AOutbound(ctx, f.now, lease, 8) // the news that it was accepted
	if err != nil || len(claimed) != 1 || claimed[0].ID != id {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	if _, err := f.store.AskA2AOutbound(ctx, claimed[0], "t-1", "TASK_STATE_INPUT_REQUIRED", "q-1", []byte("Which year?"), lease, f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkHandoffDelivered(ctx, claimed[0]); err != nil {
		t.Fatal(err)
	}
	due, err := f.store.ClaimA2AOutbound(ctx, f.now, lease, 8)
	if err != nil || len(due) != 1 || due[0].InputTurns != 1 {
		t.Fatalf("the question is not due: %+v %v", due, err)
	}
	// Outside tasks are never the shared worker's.
	if err := f.store.RetryHandoffDelivery(ctx, due[0], f.now); err != nil {
		t.Fatal(err)
	}
	if shared, err := f.store.ClaimHandoffs(ctx, f.now, 8); err != nil || len(shared) != 0 {
		t.Fatalf("the shared worker claimed %+v %v", shared, err)
	}
}

// adr: 20261218143724 slice 5c — a handoff cancelled while its task is being
// sent cancels the outside task its answer names.
func TestA2AOutboundCancelDuringSend(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	var cancelErr error
	agent.set(func() {
		agent.onSend = func() {
			_, cancelErr = f.pool.Exec(context.Background(), `UPDATE agent_handoffs SET state = 'cancelled', finished_at = $2, next_attempt_at = $2 WHERE id = $1`, id, f.now)
		}
	})
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil || cancelErr != nil {
		t.Fatal(err, cancelErr)
	}
	if _, _, cancels, _ := agent.seen(); len(cancels) != 1 || cancels[0] != "t-1" {
		t.Fatalf("outside cancels: %v", cancels)
	}
}

// adr: 20261218143724 slice 5c — an overloaded token endpoint delays the
// task; only a refusal of the credentials ends it.
func TestA2AOutboundTokenRetry(t *testing.T) {
	f, agent := newOutboundFixture(t, "/oauth-card.json", map[string]any{"estimate_cents": 0, "client_id": "app", "credential": "s3cret"})
	state := func(id string) string {
		t.Helper()
		var s string
		if err := f.pool.QueryRow(t.Context(), `SELECT state FROM agent_handoffs WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		agent.set(func() { agent.tokenStatus = status })
		if err := f.h.DeliverA2AOutside(t.Context()); err == nil || state(id) != "pending" {
			t.Fatalf("HTTP %d: %v, state %s", status, err, state(id))
		}
		f.now = f.now.Add((api.AgentA2AOutsideRetrySeconds + 1) * time.Second)
	}
	agent.set(func() { agent.tokenStatus = http.StatusUnauthorized })
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil || state(id) != "declined" {
		t.Fatalf("refused credentials: %v, state %s", err, state(id))
	}
	agent.set(func() { agent.tokenStatus = http.StatusOK })
	again := handoffID(t, f.call(t, "worker", "handoff", "again", findPapers), "pending")
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil || state(again) != "accepted" {
		t.Fatalf("with a token: %v, state %s", err, state(again))
	}
}

// adr: 20261218143724 slice 5c — the estimate of a task an outside agent took
// counts against the mission after the handoff itself is gone.
func TestA2AOutboundEstimateOutlivesHandoff(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 60, "credential": "k-1"})
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	f.store.WithA2AChainHash(f.h.Callbacks.A2AChainHash)
	m := mission(t, f.call(t, "worker", "start_mission", "start", map[string]any{"budget_cents": 100, "title": "Papers"}), "open")
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	cost := func() int64 {
		t.Helper()
		var read api.AgentMission
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", m.ID)
		w := httptest.NewRecorder()
		f.h.GetMission(w, r, state.Account{ID: callbackAccount})
		if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil || read.Cost == nil {
			t.Fatalf("read: %d %s", w.Code, w.Body)
		}
		return read.Cost.TotalMillicents
	}
	const want = 60 * api.MillicentsPerCent
	if got := cost(); got != want {
		t.Fatalf("reserved %d", got)
	}
	agent.set(func() { agent.state = "TASK_STATE_COMPLETED" })
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := cost(); got != want {
		t.Fatalf("taken: %d", got)
	}
	f.sql(t, `DELETE FROM agent_handoffs WHERE id = $1`, id)
	if got := cost(); got != want {
		t.Fatalf("after the handoff is gone: %d", got)
	}
}
