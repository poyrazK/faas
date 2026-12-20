package agents_test

// ADR-20261218143724 slice 5b-3: A2A push notifications, against migrated
// Postgres.
import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type pushHit struct {
	token, auth, body string
}

func TestA2APush(t *testing.T) {
	f, _ := newCrossAccountFixture(t)
	ctx := t.Context()
	var mu sync.Mutex
	var hits []pushHit
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		hits = append(hits, pushHit{r.Header.Get("X-A2A-Notification-Token"), r.Header.Get("Authorization"), string(b)})
		w.WriteHeader(status)
	}))
	defer srv.Close()
	f.h.A2APushClient = srv.Client()
	got := func() []pushHit {
		mu.Lock()
		defer mu.Unlock()
		return append([]pushHit(nil), hits...)
	}
	deliver := func() {
		t.Helper()
		if _, err := f.h.DeliverHandoffs(ctx); err != nil && !strings.Contains(err.Error(), "a2a push") {
			t.Fatal(err)
		}
	}
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Accepts: []string{"handoffs", "a2a"},
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract."}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 4}); err != nil {
		t.Fatal(err)
	}
	caller := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Account: callbackAccount}}
	if w := caller.do("GET", "/.well-known/agent-card.json", nil, false); !strings.Contains(w.Body.String(), `"pushNotifications":true`) {
		t.Fatalf("card: %s", w.Body.String())
	}
	send := func(id string, push map[string]any) (map[string]any, int) {
		return caller.rpc("SendMessage", map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER", "parts": []map[string]any{{"text": "Review the NDA"}}},
			"configuration": map[string]any{"returnImmediately": true, "taskPushNotificationConfig": push}})
	}
	if _, code := send("bad", map[string]any{"url": "http://example.com/hook"}); code != -32602 {
		t.Fatalf("a plain-http webhook: %d", code)
	}
	if _, code := send("bad2", map[string]any{"url": srv.URL, "authentication": map[string]any{"scheme": "Digest", "credentials": "x"}}); code != -32602 {
		t.Fatalf("an unsupported scheme: %d", code)
	}
	res, code := send("m1", map[string]any{"url": srv.URL + "/hook", "token": "tok-1", "authentication": map[string]any{"scheme": "bearer", "credentials": "sekret"}})
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)

	// The current state goes out once, with the token and credentials.
	deliver()
	deliver()
	if h := got(); len(h) != 1 || h[0].token != "tok-1" || h[0].auth != "Bearer sekret" || !strings.Contains(h[0].body, `"TASK_STATE_SUBMITTED"`) || !strings.Contains(h[0].body, id) {
		t.Fatalf("first push: %+v", h)
	}
	cfg, _ := caller.rpc("GetTaskPushNotificationConfig", map[string]any{"taskId": id, "id": "default"})
	if cfg == nil || cfg["url"] != srv.URL+"/hook" || strings.Contains(stringOf(cfg), "sekret") {
		t.Fatalf("get config: %v", cfg)
	}

	// Each change is pushed after the poll interval; a failure is retried.
	thread := "handoff-" + id
	handoffID(t, f.partnerCall(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": id}), "accepted")
	f.now = f.now.Add(3 * time.Second)
	mu.Lock()
	status = http.StatusServiceUnavailable
	mu.Unlock()
	deliver()
	if h := got(); len(h) != 2 || !strings.Contains(h[1].body, `"TASK_STATE_WORKING"`) {
		t.Fatalf("failed push: %+v", h)
	}
	mu.Lock()
	status = http.StatusOK
	mu.Unlock()
	f.now = f.now.Add(3 * time.Second)
	deliver()
	if h := got(); len(h) != 3 || !strings.Contains(h[2].body, `"TASK_STATE_WORKING"`) {
		t.Fatalf("retried push: %+v", h)
	}
	f.partnerCall(t, thread, "request_input", "ask", map[string]string{"handoff_id": id, "question": "Which jurisdiction?"})
	f.now = f.now.Add(3 * time.Second)
	deliver()
	if h := got(); len(h) != 4 || !strings.Contains(h[3].body, `"TASK_STATE_INPUT_REQUIRED"`) {
		t.Fatalf("input-required push: %+v", h)
	}

	// REST: a second webhook, list, delete; the limit; another caller.
	w := caller.do("POST", "/tasks/"+id+"/pushNotificationConfigs", map[string]any{"id": "second", "url": srv.URL + "/two"}, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"second"`) {
		t.Fatalf("REST create: %d %s", w.Code, w.Body.String())
	}
	if w := caller.do("GET", "/tasks/"+id+"/pushNotificationConfigs", nil, true); !strings.Contains(w.Body.String(), `"second"`) || !strings.Contains(w.Body.String(), `"default"`) {
		t.Fatalf("REST list: %s", w.Body.String())
	}
	for _, n := range []string{"c3", "c4"} {
		if w := caller.do("POST", "/tasks/"+id+"/pushNotificationConfigs", map[string]any{"id": n, "url": srv.URL}, true); w.Code != 200 {
			t.Fatalf("create %s: %d", n, w.Code)
		}
	}
	if w := caller.do("POST", "/tasks/"+id+"/pushNotificationConfigs", map[string]any{"id": "c5", "url": srv.URL}, true); w.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d %s", w.Code, w.Body.String())
	}
	if w := caller.do("DELETE", "/tasks/"+id+"/pushNotificationConfigs/second", nil, true); w.Code != 200 {
		t.Fatalf("REST delete: %d", w.Code)
	}
	if w := caller.do("DELETE", "/tasks/"+id+"/pushNotificationConfigs/second", nil, true); w.Code != http.StatusNotFound {
		t.Fatalf("delete again: %d", w.Code)
	}
	other := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Consumer: "00000000-0000-4000-8000-000000000001"}}
	if res, _ := other.rpc("ListTaskPushNotificationConfigs", map[string]any{"taskId": id}); res != nil {
		t.Fatalf("another caller listed configs: %v", res)
	}

	// The final state is pushed once; then deliveries stop.
	f.partnerCall(t, thread, "decline_handoff", "no", map[string]string{"handoff_id": id, "reason": "Out of scope."})
	f.now = f.now.Add(3 * time.Second)
	deliver()
	before := len(got())
	final := 0
	for _, h := range got() {
		if strings.Contains(h.body, `"TASK_STATE_REJECTED"`) {
			final++
		}
	}
	if final != 3 {
		t.Fatalf("final pushes (default, c3, c4): %d of %+v", final, got())
	}
	f.now = f.now.Add(time.Minute)
	deliver()
	if len(got()) != before {
		t.Fatalf("pushes after the end: %d", len(got())-before)
	}
	var pending int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_a2a_push_configs WHERE handoff_id = $1 AND next_attempt_at IS NOT NULL`, id).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("configs still scheduled: %d %v", pending, err)
	}
}

func stringOf(v any) string {
	var b strings.Builder
	for k, x := range v.(map[string]any) {
		b.WriteString(k)
		if s, ok := x.(string); ok {
			b.WriteString(s)
		}
	}
	return b.String()
}
