// ADR-20261213215500: test actual RAP and webhook handlers against the
// migration-backed PostgreSQL store. The inbox is the callback protocol fake.
package agents_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentpayload"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const eventEndpoint = "44444444-4444-4444-4444-444444444444"
const eventApp = "55555555-5555-4555-8555-555555555555"
const otherEventApp = "66666666-6666-4666-8666-666666666666"
const watchID = "11111111-aaaa-4bbb-9ccc-111111111111"
const changeID = "22222222-aaaa-4bbb-9ccc-222222222222"

type eventFixture struct {
	keys agentpayload.Keys
	*callbackFixture
	pool              *pgxpool.Pool
	store             *agentstore.Store
	caller            agents.CallbackCaller
	hook, key, source string
}

// Inspect the stored bytes independently of the store's read path.
func (f *eventFixture) checkSealed(t *testing.T, query string, fields ...string) {
	t.Helper()
	data := make([][]byte, len(fields))
	dst := make([]any, len(fields))
	for i := range data {
		dst[i] = &data[i]
	}
	if err := f.pool.QueryRow(t.Context(), query).Scan(dst...); err != nil {
		t.Fatal(err)
	}
	for i, field := range fields {
		ns, raw, err := secretbox.OpenBytesMulti(f.keys.Identities(t.Context()), data[i])
		if err != nil || !strings.HasPrefix(ns, "agent-"+field+"-") || !json.Valid(raw) {
			t.Fatalf("expected sealed %s: %v", field, err)
		}
	}
}

func eventDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	// Include both the native capture trigger and the bus's drop-on-no-match
	// trigger. A reduced schema would miss ordering and rollback regressions.
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(context.Background(), `INSERT INTO accounts(id, email, plan) VALUES ('11111111-1111-1111-1111-111111111111','platform-test@example.test','pro');
INSERT INTO apps(id, account_id, slug, ram_mb, max_concurrency, idle_timeout_s) VALUES
 ('55555555-5555-4555-8555-555555555555','11111111-1111-1111-1111-111111111111','my-api',512,1,60),
 ('66666666-6666-4666-8666-666666666666','11111111-1111-1111-1111-111111111111','other-app',512,1,60);
INSERT INTO managed_realtime_endpoints(id, account_id, app_id, callback_url, callback_auth_token_sealed)
 VALUES ('44444444-4444-4444-4444-444444444444','11111111-1111-1111-1111-111111111111','55555555-5555-4555-8555-555555555555','https://example.test/inbox','test');`)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func (f *eventFixture) call(t *testing.T, thread, name, id string, args any) string {
	t.Helper()
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("issue %d", code)
	}
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_" + name
	if code := f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatalf("invoke %s: %d", name, code)
	}
	return resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
}

func (f *eventFixture) signingKey(caller agents.CallbackCaller) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/", nil)
	req.SetPathValue("id", f.hook)
	w := httptest.NewRecorder()
	f.h.WebhookKey(w, req, caller)
	return w
}

func TestEventCallIDsCheckedBeforeRegistration(t *testing.T) {
	f := newEventFixture(t, "")
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	if code != http.StatusCreated {
		t.Fatal(code)
	}
	for _, tc := range []struct{ id, provider string }{
		{"hook", strings.Repeat("p", api.AgentCallbackPayloadMaxBytes)},
		{strings.Repeat("&", 100), "provider"},
		{"nul\x00id", "ok"},
	} {
		inv := invocation(token, "worker", tc.id, map[string]string{"source": "external"})
		inv["operation"], inv["call_id"] = "gregale_create_webhook", tc.provider
		if code := f.invokeAs(t, inv, &f.caller); code != http.StatusBadRequest {
			t.Fatalf("invalid IDs returned %d", code)
		}
	}
	var count int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM agent_event_webhooks").Scan(&count); err != nil || count != 0 || len(f.inbox.messages) != 0 {
		t.Fatalf("webhooks %d, replies %d, err %v", count, len(f.inbox.messages), err)
	}
}

func newEventFixture(t *testing.T, source string) *eventFixture {
	t.Helper()
	base, _ := newToolFixture(t)
	f := &eventFixture{callbackFixture: base, caller: keyCaller(callbackAccount), source: source, pool: eventDB(t)}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	f.keys = agentpayload.Keys{
		Recipients: func() ([]*agekey.Recipient, error) { return []*agekey.Recipient{identity.Recipient()}, nil },
		Identities: func(context.Context) []*agekey.Identity { return []*agekey.Identity{identity} },
	}
	f.store = agentstore.New(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.EventSubscriptions = f.store
	f.inbox.endpoints[eventEndpoint] = state.ManagedRealtimeEndpoint{ID: eventEndpoint, AccountID: callbackAccount, AppID: eventApp}
	if source == "" {
		f.now = time.Now().UTC()
		f.caller.AppID = eventApp
		return f
	}
	args := map[string]any{"source": source}
	text := f.call(t, "worker", "create_webhook", "hook", args)
	var hook struct {
		ID  string `json:"webhook_id"`
		URL string `json:"url"`
	}
	if json.Unmarshal([]byte(text), &hook) != nil || hook.ID == "" || !strings.HasSuffix(hook.URL, "/v1/agent-tools/webhooks/"+hook.ID) {
		t.Fatalf("webhook: %s", text)
	}
	f.hook = hook.ID
	if !bytes.Contains(f.inbox.messages[0].Data, []byte(`"subscription":true`)) {
		t.Fatal("missing registration marker would revoke the webhook between setup steps")
	}
	if f.call(t, "worker", "create_webhook", "hook", args) != text || len(f.inbox.messages) != 1 {
		t.Fatal("create retry not stable")
	}
	if w := f.signingKey(keyCaller(otherAccount)); w.Code != 404 {
		t.Fatalf("other owner: %d", w.Code)
	}
	w := f.signingKey(f.caller)
	var key struct {
		Key string `json:"signing_key"`
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &key) != nil || len(key.Key) < 32 || strings.Contains(text, key.Key) {
		t.Fatal("signing key setup or isolation failed")
	}
	f.key = key.Key
	return f
}

func (f *eventFixture) subscribe(t *testing.T, event, watch string) string {
	t.Helper()
	args := map[string]string{"webhook_id": f.hook, "event": event, "watch_id": watch}
	text := f.call(t, "worker", "subscribe_event", "listen", args)
	var sub agentstore.EventSubscription
	if json.Unmarshal([]byte(text), &sub) != nil || sub.ID == "" || sub.Event != event || sub.WatchID != watch {
		t.Fatalf("subscription: %s", text)
	}
	if !bytes.Contains(f.inbox.messages[1].Data, []byte(`"subscription":true`)) {
		t.Fatal("RAP subscription marker missing")
	}
	if f.call(t, "worker", "subscribe_event", "listen", args) != text || len(f.inbox.messages) != 2 {
		t.Fatal("subscription retry not stable")
	}
	return sub.ID
}

func (f *eventFixture) send(body []byte, key string) int {
	req := httptest.NewRequest("POST", "/", bytes.NewReader(body))
	req.SetPathValue("id", f.hook)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(body)
	header := "X-Webhook-Signature"
	if f.source == "web-watch" {
		header = "X-Watch-Signature"
	}
	req.Header.Set(header, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	f.h.ReceiveWebhook(w, req)
	return w.Code
}

func TestEventSubscriptionWebWatch(t *testing.T) {
	f := newEventFixture(t, "web-watch")
	sub := f.subscribe(t, "watch.changed", watchID)
	body := func(id, watch string) []byte {
		raw, _ := json.Marshal(map[string]any{"id": id, "type": "watch.changed", "watch_id": watch, "occurred_at": f.now})
		return raw
	}
	raw := body(changeID, watchID)
	if f.send(raw, "wrong") != 404 || f.send(body(changeID, eventEndpoint), f.key) != 202 || len(f.inbox.messages) != 2 {
		t.Fatal("bad signature or unrelated watch woke thread")
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := f.send(raw, f.key); code != 202 {
				t.Errorf("retry %d", code)
			}
		}()
	}
	wg.Wait()
	f.checkSealed(t, "SELECT event_body FROM agent_webhook_receipts", "webhook")
	if len(f.inbox.messages) != 3 {
		t.Fatalf("want one wake, messages=%d", len(f.inbox.messages))
	}
	var wake struct {
		Type, Text string
		Thread     string `json:"group_id"`
		Call       string `json:"tool_call_id"`
	}
	if json.Unmarshal(f.inbox.messages[2].Data, &wake) != nil || wake.Type != "subscription_event" || wake.Thread != "worker" || wake.Call != "listen" || !strings.Contains(wake.Text, changeID) {
		t.Fatalf("wake %+v", wake)
	}
	if f.send(body(changeID, eventEndpoint), f.key) != 409 {
		t.Fatal("same ID, different body")
	}
	args := map[string]string{"subscription_id": sub}
	if !strings.Contains(f.call(t, "worker", "list_subscriptions", "list", map[string]string{}), sub) {
		t.Fatal("subscription missing")
	}
	if !strings.Contains(f.call(t, "worker", "get_events", "read", args), changeID) {
		t.Fatal("history missing")
	}
	if strings.Contains(f.call(t, "other", "get_events", "read", args), changeID) {
		t.Fatal("history crossed threads")
	}
	if !strings.Contains(f.call(t, "other", "cancel_subscription", "stop", args), "No such") {
		t.Fatal("cancel crossed threads")
	}
	if !strings.Contains(f.call(t, "worker", "cancel_subscription", "stop", args), sub) {
		t.Fatal("cancellation missing")
	}
	n := len(f.inbox.messages)
	if f.send(body(eventEndpoint, watchID), f.key) != 202 || len(f.inbox.messages) != n {
		t.Fatal("cancelled subscription woke")
	}
	if strings.Contains(f.call(t, "worker", "list_subscriptions", "after", map[string]string{}), sub) {
		t.Fatal("cancelled row listed")
	}
}

// Simulate a crash after the inbox committed but before the receipt did.
type uncertainReceipt struct{ *agentstore.Store }

func (u uncertainReceipt) MarkWebhookDelivered(context.Context, string, string, time.Time) error {
	return errors.New("interrupted")
}

func TestEventSubscriptionExternalRetryAndRevocation(t *testing.T) {
	f := newEventFixture(t, "external")
	sub := f.subscribe(t, "build.done", "")
	event := agentstore.WebhookEvent{ID: "ci.1", Type: "build.done", OccurredAt: f.now, Data: json.RawMessage(`{"status":"passed"}`)}
	body, _ := json.Marshal(event)
	f.h.EventSubscriptions = uncertainReceipt{f.store}
	if f.send(body, f.key) < 500 {
		t.Fatal("expected retry")
	}
	f.h.EventSubscriptions = f.store
	if f.send(body, f.key) != 202 || len(f.inbox.messages) != 3 {
		t.Fatal("ambiguous commit duplicated wake")
	}
	if f.send([]byte(`{"id":"bad"}`), f.key) != 400 || f.send(bytes.Repeat([]byte("x"), api.AgentEventBodyMaxBytes+1), f.key) != 413 {
		t.Fatal("unchecked input")
	}
	f.now = f.now.Add(time.Hour)
	if _, err := f.h.Revocations.RevokeCallbacks(context.Background(), callbackAccount, eventEndpoint, "worker"); err != nil {
		t.Fatal(err)
	}
	if f.send(body, f.key) != 404 || f.signingKey(f.caller).Code != 404 {
		t.Fatal("revoked thread still live")
	}
	f.now = f.now.Add(time.Second)
	if strings.Contains(f.call(t, "worker", "list_subscriptions", "again", map[string]string{}), sub) {
		t.Fatal("reopened thread inherited subscription")
	}
	f.now = f.now.Add(32 * 24 * time.Hour)
	if err := f.store.SweepAgentEvents(context.Background(), f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.EventWebhook(context.Background(), f.hook); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatal("expired hook not collected")
	}
}

func TestEventSubscriptionManifestAndCredentials(t *testing.T) {
	f, _ := newToolFixture(t)
	f.h.EventSubscriptions = &agentstore.Store{}
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, op := range []string{"create_webhook", "subscribe_event", "list_subscriptions", "get_events", "cancel_subscription"} {
		name := "gregale_" + op
		if !strings.Contains(w.Body.String(), name) {
			t.Fatalf("missing %s", name)
		}
		token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: "ep-1", ThreadID: "t"})
		inv := invocation(token, "t", "id", map[string]string{})
		inv["operation"] = name
		if code := f.invoke(t, inv); code != 401 {
			t.Fatalf("%s without app credential: %d", name, code)
		}
	}
}

func TestEventSubscriptionExpiryAndFilters(t *testing.T) {
	f := newEventFixture(t, "external")
	args := map[string]any{"webhook_id": f.hook, "event": "build.done", "until": f.now.Add(time.Hour)}
	result := f.call(t, "worker", "subscribe_event", "short", args)
	var sub agentstore.EventSubscription
	if json.Unmarshal([]byte(result), &sub) != nil || sub.ID == "" || !sub.ExpiresAt.Equal(f.now.Add(time.Hour)) {
		t.Fatalf("short subscription: %s", result)
	}
	if text := f.call(t, "worker", "subscribe_event", "duplicate", args); !strings.Contains(text, "Already registered") {
		t.Fatalf("duplicate filter: %s", text)
	}
	if text := f.call(t, "other", "subscribe_event", "foreign", args); !strings.Contains(text, "No such") {
		t.Fatalf("another thread subscribed: %s", text)
	}
	args["event"] = "watch.changed"
	if text := f.call(t, "worker", "subscribe_event", "reserved", args); !strings.Contains(text, "Check the event type") {
		t.Fatalf("reserved event on external webhook: %s", text)
	}
	send := func(typ string, when time.Time) int {
		body, _ := json.Marshal(agentstore.WebhookEvent{ID: "build.1", Type: typ, OccurredAt: when})
		return f.send(body, f.key)
	}
	n := len(f.inbox.messages)
	if send("build.started", f.now) != 202 || send("build.done", f.now.Add(-time.Second)) != 202 ||
		send("build.done", f.now.Add(-25*time.Hour)) != 400 || send("build.done", f.now.Add(2*time.Minute)) != 400 {
		t.Fatal("event filter or timestamp check failed")
	}
	f.enabled[callbackAccount] = false
	if send("build.done", f.now) != 404 || f.signingKey(f.caller).Code != 404 {
		t.Fatal("disabled account still active")
	}
	f.enabled[callbackAccount] = true
	f.now = sub.ExpiresAt
	if send("build.done", f.now) != 202 || len(f.inbox.messages) != n {
		t.Fatal("expired or nonmatching event woke the thread")
	}
	if strings.Contains(f.call(t, "worker", "list_subscriptions", "after", map[string]string{}), sub.ID) {
		t.Fatal("expired subscription listed")
	}
	f.now = f.now.Add(30 * 24 * time.Hour)
	if send("build.done", f.now) != 404 || f.signingKey(f.caller).Code != 404 {
		t.Fatal("expired webhook accepted")
	}
}

func TestEventSubscriptionRetryStaysWithOriginalFilter(t *testing.T) {
	f := newEventFixture(t, "external")
	sub := f.subscribe(t, "build.done", "")
	body, _ := json.Marshal(agentstore.WebhookEvent{ID: "ci.1", Type: "build.done", OccurredAt: f.now})
	f.h.EventSubscriptions = uncertainReceipt{f.store}
	if f.send(body, f.key) < 500 {
		t.Fatal("expected interrupted receipt")
	}
	f.h.EventSubscriptions = f.store
	f.call(t, "worker", "cancel_subscription", "stop", map[string]string{"subscription_id": sub})
	// Leave the clock unchanged so the old event's time also matches the new filter.
	text := f.call(t, "worker", "subscribe_event", "again", map[string]string{"webhook_id": f.hook, "event": "build.done"})
	var next agentstore.EventSubscription
	if json.Unmarshal([]byte(text), &next) != nil || next.ID == "" || next.ID == sub {
		t.Fatalf("replacement: %s", text)
	}
	n := len(f.inbox.messages)
	if f.send(body, f.key) != 202 || len(f.inbox.messages) != n {
		t.Fatal("old receipt woke a replacement subscription")
	}
	if text := f.call(t, "worker", "get_events", "check", map[string]string{"subscription_id": next.ID}); !strings.Contains(text, `"events":[]`) {
		t.Fatalf("replacement inherited history: %s", text)
	}
}

func TestEventSubscriptionPaginationAndLimit(t *testing.T) {
	f := newEventFixture(t, "external")
	want := make(map[string]bool)
	for i := 0; i <= api.AgentEventSubscriptionsPerWebhook; i++ {
		event := fmt.Sprintf("job.%d", i)
		result := f.call(t, "worker", "subscribe_event", event, map[string]string{"webhook_id": f.hook, "event": event})
		if i == api.AgentEventSubscriptionsPerWebhook {
			if !strings.Contains(result, "AgentEventSubscriptionsPerWebhook") {
				t.Fatalf("missing registration limit: %s", result)
			}
			break
		}
		var row agentstore.EventSubscription
		if json.Unmarshal([]byte(result), &row) != nil || row.ID == "" || want[row.ID] {
			t.Fatalf("registration: %s", result)
		}
		want[row.ID] = true
	}
	args := map[string]string{}
	for i := 0; ; i++ {
		text := f.call(t, "worker", "list_subscriptions", fmt.Sprintf("list.%d", i), args)
		var page struct {
			Rows []agentstore.EventSubscription `json:"subscriptions"`
			Next string                         `json:"next_after"`
		}
		if json.Unmarshal([]byte(text), &page) != nil || len(page.Rows) == 0 || len(page.Rows) > api.AgentEventListPageSize {
			t.Fatalf("page %d: %s", i, text)
		}
		for _, row := range page.Rows {
			if !want[row.ID] {
				t.Fatalf("unexpected or repeated ID %s", row.ID)
			}
			delete(want, row.ID)
		}
		if page.Next == "" {
			break
		}
		args["after"] = page.Next
	}
	if len(want) != 0 {
		t.Fatalf("missed %d registrations", len(want))
	}
}
