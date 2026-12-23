package agents_test

// Exercise the RAP handlers and leased delivery against migrated Postgres.
// Only the final realtime append uses the callback protocol fake.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const receivingEndpoint = "77777777-7777-4777-8777-777777777777"

func newHandoffFixture(t *testing.T) *eventFixture {
	t.Helper()
	f := newEventFixture(t, "")
	f.h.Store = f.store
	f.now = f.now.Truncate(time.Microsecond)
	f.inbox.endpoints[receivingEndpoint] = state.ManagedRealtimeEndpoint{ID: receivingEndpoint, AccountID: callbackAccount, AppID: otherEventApp}
	f.sql(t, `INSERT INTO managed_realtime_endpoints(id,account_id,app_id,slug,callback_url,callback_auth_token_sealed)
	 VALUES ($1,$2,$3,'handoffs','https://example.test/receiver','test')`, receivingEndpoint, callbackAccount, otherEventApp)
	f.sql(t, `INSERT INTO managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key)
	 VALUES ($1,'agent-inbox','slices',0,120,5,'thread_id')`, receivingEndpoint)
	return f
}

func (f *eventFixture) receiveHandoff(t *testing.T, thread, op, call string, args any) string {
	t.Helper()
	caller := f.caller
	caller.AppID = otherEventApp
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: receivingEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("receiver grant: %d", code)
	}
	inv := invocation(token, thread, call, args)
	inv["operation"] = "gregale_" + op
	if code = f.invokeAs(t, inv, &caller); code != 200 {
		t.Fatalf("%s: %d", op, code)
	}
	return resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
}

func (f *eventFixture) deliverHandoff(t *testing.T, want int) {
	t.Helper()
	if n, err := f.h.DeliverHandoffs(t.Context()); err != nil || n != want {
		t.Fatalf("deliveries %d, want %d: %v", n, want, err)
	}
}

// deliverAll makes one pass of the shared deliveries and of the calls to
// servers outside Gregale, which run in their own workers.
func deliverAll(ctx context.Context, h *agents.Handler) (int, error) {
	n, err := h.DeliverHandoffs(ctx)
	return n, errors.Join(err, h.DeliverA2AOutside(ctx))
}

func handoffID(t *testing.T, body, want string) string {
	t.Helper()
	var v struct {
		ID        string `json:"handoff_id"`
		State     string
		Untrusted bool
	}
	if json.Unmarshal([]byte(body), &v) != nil || v.ID == "" || v.State != want || !v.Untrusted {
		t.Fatalf("want %s: %s", want, body)
	}
	return v.ID
}

func handoffEvent(t *testing.T, m state.ManagedRealtimeChannelMessage, ep, thread, call, want string) string {
	t.Helper()
	var v struct {
		Type, Text string
		Group      string `json:"group_id"`
		Call       string `json:"tool_call_id"`
	}
	if m.EndpointID != ep || m.Metadata["thread_id"] != thread || m.Metadata["kind"] != "event" ||
		json.Unmarshal(m.Data, &v) != nil || v.Type != "subscription_event" || v.Call != call || v.Group != thread {
		t.Fatalf("event %s: %s", ep, m.Data)
	}
	handoffID(t, v.Text, want)
	return v.Text
}

func TestHandoffRAPLifecycle(t *testing.T) {
	f := newHandoffFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"handoff", "accept_handoff", "get_handoff", "complete_handoff", "cancel_handoff"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_`+name+`"`) {
			t.Fatal(name)
		}
	}
	args := map[string]any{"agent": "other-app", "task": "Investigate deployment", "context": map[string]string{"deployment_id": "dep_123"}, "expires_in": "2h"}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "source"})
	inv := invocation(token, "source", "send", args)
	inv["operation"] = "gregale_handoff"
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone: %d", code)
	}
	first := f.call(t, "source", "handoff", "send", args)
	id := handoffID(t, first, "pending")
	thread := "handoff-" + id
	ref := map[string]string{"handoff_id": id}
	if f.call(t, "source", "handoff", "send", args) != first || len(f.inbox.messages) != 1 || !bytes.Contains(f.inbox.messages[0].Data, []byte(`"subscription":true`)) {
		t.Fatal("create replay")
	}
	f.deliverHandoff(t, 1)
	f.deliverHandoff(t, 0)
	offer := f.inbox.messages[1]
	if offer.EndpointID != receivingEndpoint || offer.Metadata["thread_id"] != thread || offer.Metadata["kind"] != "user" ||
		!strings.Contains(string(offer.Data), "gregale_get_handoff "+id) || strings.Contains(string(offer.Data), "dep_123") ||
		strings.Contains(string(offer.Data), "Investigate") || strings.Contains(string(offer.Data), "callback") {
		t.Fatalf("offer %+v", offer)
	}
	// Simulate losing the acknowledgement after the inbox committed.
	f.sql(t, "UPDATE agent_handoffs SET next_attempt_at = created_at WHERE id=$1", id)
	f.deliverHandoff(t, 1)
	if len(f.inbox.messages) != 2 {
		t.Fatal("offer redelivered")
	}
	for _, text := range []string{
		f.call(t, "wrong", "get_handoff", "bad1", ref),
		f.call(t, "source", "accept_handoff", "bad2", ref),
		f.receiveHandoff(t, "wrong", "get_handoff", "bad3", ref),
		f.receiveHandoff(t, thread, "cancel_handoff", "bad4", ref),
	} {
		if !strings.Contains(text, "No such") {
			t.Fatal(text)
		}
	}
	get := f.receiveHandoff(t, thread, "get_handoff", "inspect", ref)
	handoffID(t, get, "pending")
	if !strings.Contains(get, "dep_123") || !strings.Contains(get, "my-api") {
		t.Fatal(get)
	}
	done := map[string]any{"handoff_id": id, "result": "fixed", "artifacts": []string{"store/report.txt"}}
	if text := f.receiveHandoff(t, thread, "complete_handoff", "early", done); !strings.Contains(text, "conflict") {
		t.Fatal(text)
	}
	accepted := f.receiveHandoff(t, thread, "accept_handoff", "take", ref)
	handoffID(t, accepted, "accepted")
	if f.receiveHandoff(t, thread, "accept_handoff", "take", ref) != accepted {
		t.Fatal("accept replay")
	}
	f.deliverHandoff(t, 1)
	handoffEvent(t, f.inbox.messages[len(f.inbox.messages)-1], eventEndpoint, "source", "send", "accepted")
	if text := f.call(t, "source", "complete_handoff", "wrong-role", done); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	result := f.receiveHandoff(t, thread, "complete_handoff", "finish", done)
	handoffID(t, result, "completed")
	f.checkSealed(t, "SELECT request_body,result_body FROM agent_handoffs WHERE result_body IS NOT NULL", "handoff-request", "handoff-result")
	if f.receiveHandoff(t, thread, "complete_handoff", "finish", done) != result {
		t.Fatal("complete replay")
	}
	f.deliverHandoff(t, 1)
	text := handoffEvent(t, f.inbox.messages[len(f.inbox.messages)-1], eventEndpoint, "source", "send", "completed")
	if !strings.Contains(text, "store/report.txt") || !strings.Contains(text, "fixed") {
		t.Fatal(text)
	}
	if got := f.call(t, "source", "get_handoff", "status", ref); !strings.Contains(got, "fixed") || !strings.Contains(got, "dep_123") {
		t.Fatal(got)
	}
	if got := f.call(t, "source", "cancel_handoff", "late", ref); !strings.Contains(got, "conflict") {
		t.Fatal(got)
	}
	done["result"] = "replacement"
	if got := f.receiveHandoff(t, thread, "complete_handoff", "replace", done); !strings.Contains(got, "conflict") {
		t.Fatal(got)
	}
	if code := f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatalf("late create replay: %d", code)
	}
	f.deliverHandoff(t, 0)
}

func TestHandoffDeadlineCancellationAndRevocation(t *testing.T) {
	f := newHandoffFixture(t)
	args := map[string]string{"agent": "other-app", "task": "check", "expires_in": "5s"}
	pending := handoffID(t, f.call(t, "source", "handoff", "withdraw", args), "pending")
	pendingRef := map[string]string{"handoff_id": pending}
	handoffID(t, f.call(t, "source", "cancel_handoff", "withdraw-before-delivery", pendingRef), "cancelled")
	f.deliverHandoff(t, 1)
	if len(f.inbox.messages) != 3 {
		t.Fatal("a withdrawn offer reached the recipient")
	}
	handoffEvent(t, f.inbox.messages[2], eventEndpoint, "source", "withdraw", "cancelled")
	if text := f.receiveHandoff(t, "handoff-"+pending, "accept_handoff", "too-late", pendingRef); !strings.Contains(text, "conflict") {
		t.Fatal(text)
	}
	for i, want := range []string{"cancelled", "expired"} {
		send := fmt.Sprintf("offer-%d", i)
		id := handoffID(t, f.call(t, "source", "handoff", send, args), "pending")
		thread := "handoff-" + id
		ref := map[string]string{"handoff_id": id}
		f.deliverHandoff(t, 1)
		handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "take", ref), "accepted")
		if i == 0 {
			handoffID(t, f.call(t, "source", "cancel_handoff", "stop", ref), want)
		} else {
			f.now = f.now.Add(5 * time.Second)
			handoffID(t, f.call(t, "source", "get_handoff", "deadline", ref), want)
		}
		if text := f.receiveHandoff(t, thread, "complete_handoff", "late", map[string]string{"handoff_id": id, "result": "late"}); !strings.Contains(text, "conflict") {
			t.Fatal(text)
		}
		f.deliverHandoff(t, 1)
		n := len(f.inbox.messages)
		handoffEvent(t, f.inbox.messages[n-2], eventEndpoint, "source", send, want)
		handoffEvent(t, f.inbox.messages[n-1], receivingEndpoint, thread, "take", want)
	}
	id := handoffID(t, f.call(t, "source", "handoff", "revoke", args), "pending")
	if _, err := f.h.Revocations.RevokeCallbacks(t.Context(), callbackAccount, eventEndpoint, "source"); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Second)
	f.deliverHandoff(t, 0)
	ref := map[string]string{"handoff_id": id}
	if text := f.receiveHandoff(t, "handoff-"+id, "get_handoff", "after", ref); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	if text := f.call(t, "source", "get_handoff", "reopened", ref); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	f.now = f.now.Add(25 * time.Hour)
	f.deliverHandoff(t, 0)
	var n int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM agent_handoffs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("retained %d: %v", n, err)
	}
}

func TestHandoffBoundariesAndClaimRace(t *testing.T) {
	f := newHandoffFixture(t)
	for i, bad := range []map[string]any{
		{"agent": "other-app", "task": " ", "expires_in": "1m"},
		{"agent": "other-app", "task": "test", "expires_in": "25h"},
		{"agent": "other-app", "task": "test", "context": []string{"data"}},
		{"agent": "other-app", "task": "test", "callback_url": "https://example.test"},
		{"agent": "other-app", "task": strings.Repeat("\"", 700)},
	} {
		if text := f.call(t, "sender", "handoff", fmt.Sprintf("bad-%d", i), bad); !strings.Contains(text, "invalid handoff") {
			t.Fatal(text)
		}
	}
	args := map[string]string{"agent": "other-app", "task": "test"}
	f.sql(t, "UPDATE managed_realtime_endpoints SET slug='agent' WHERE id=$1", receivingEndpoint)
	if text := f.call(t, "sender", "handoff", "disabled", args); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	f.sql(t, "UPDATE managed_realtime_endpoints SET slug='handoffs' WHERE id=$1", receivingEndpoint)
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=now() WHERE endpoint_id=$1", receivingEndpoint)
	if text := f.call(t, "sender", "handoff", "paused", args); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=NULL WHERE endpoint_id=$1", receivingEndpoint)
	id := handoffID(t, f.call(t, "sender", "handoff", "offer", args), "pending")
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=now() WHERE endpoint_id=$1", receivingEndpoint)
	f.deliverHandoff(t, 0)
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=NULL WHERE endpoint_id=$1", receivingEndpoint)
	f.now = f.now.Add(30 * time.Second)
	f.deliverHandoff(t, 1)
	owner := agentstore.EventOwner{AccountID: callbackAccount, EndpointID: receivingEndpoint, ThreadID: "handoff-" + id}
	ctx := context.Background()
	f.sql(t, "UPDATE agent_handoffs SET next_attempt_at=$2 WHERE id=$1", id, f.now)
	claimed, err := f.store.ClaimHandoffs(ctx, f.now, 1)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim: %d %v", len(claimed), err)
	}
	start := make(chan struct{})
	results := make(chan error, 8)
	for i := range 8 {
		go func() {
			<-start
			actor := agentstore.HandoffParty{EventOwner: owner, CallID: fmt.Sprintf("claim-%d", i), IssuedAt: f.now}
			_, err := f.store.ApplyHandoff(ctx, agentstore.HandoffAction{ID: id, Actor: actor, State: agentstore.HandoffAccepted}, f.now)
			results <- err
		}()
	}
	close(start)
	winners := 0
	for range 8 {
		if err := <-results; err == nil {
			winners++
		} else if !errors.Is(err, agentstore.ErrHandoffConflict) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d owners", winners)
	}
	if err := f.store.MarkHandoffDelivered(ctx, claimed[0]); err != nil {
		t.Fatal(err)
	}
	f.deliverHandoff(t, 1)
	handoffEvent(t, f.inbox.messages[len(f.inbox.messages)-1], eventEndpoint, "sender", "offer", "accepted")
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=now() WHERE endpoint_id=$1", receivingEndpoint)
	handoffID(t, f.call(t, "sender", "cancel_handoff", "stop", map[string]string{"handoff_id": id}), "cancelled")
	f.sql(t, "UPDATE managed_realtime_consumer_groups SET paused_at=NULL WHERE endpoint_id=$1", receivingEndpoint)
	f.sql(t, "UPDATE managed_realtime_endpoints SET enabled=false WHERE id=$1", receivingEndpoint)
	if _, err := f.store.Handoff(ctx, owner, id, f.now); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatal(err)
	}
	f.sql(t, "UPDATE managed_realtime_endpoints SET enabled=true WHERE id=$1", receivingEndpoint)
	f.sql(t, "INSERT INTO orgs (slug,name) VALUES ('peer-org','Peer')")
	f.sql(t, "UPDATE apps SET org_id=(SELECT id FROM orgs WHERE slug='peer-org') WHERE id=$1", otherEventApp)
	if text := f.call(t, "sender", "handoff", "wrong-org", args); !strings.Contains(text, "No such") {
		t.Fatal(text)
	}
	if _, err := f.store.Handoff(ctx, owner, id, f.now); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatalf("cross-organization read: %v", err)
	}
}
