package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func newAgentQueueFixture(t *testing.T) (*eventFixture, *state.PgStore) {
	t.Helper()
	f := newHandoffFixture(t)
	return f, bindAgentTestQueue(t, f)
}

func bindAgentTestQueue(t *testing.T, f *eventFixture) *state.PgStore {
	t.Helper()
	// The shared callback fixture predates the required queue owner.
	f.sql(t, `INSERT INTO orgs(slug,name,personal_org,personal_owner_account_id)
	 VALUES ('queue-owner','Queue Owner',true,$1) ON CONFLICT DO NOTHING`, callbackAccount)
	f.sql(t, `UPDATE apps SET org_id=(SELECT id FROM orgs WHERE personal_owner_account_id=$1 AND personal_org)
	 WHERE account_id=$1`, callbackAccount)
	s := state.NewPgStore(f.pool).WithAgentPayloadKeys(f.keys)
	f.h.WorkQueues = s
	_, err := s.CreateQueueBinding(context.Background(), state.QueueBinding{
		AccountID: callbackAccount, AppID: eventApp, Name: "jobs", QueueName: "jobs", Mode: "pull",
		WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1, RetryPolicyJSON: json.RawMessage(`{"max_attempts":2}`)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func queueResult(t *testing.T, text, want string) state.AgentQueueResult {
	t.Helper()
	var result state.AgentQueueResult
	if json.Unmarshal([]byte(text), &result) != nil || result.Status != want || result.Queue != "jobs" {
		t.Fatalf("want %s, got %s", want, text)
	}
	return result
}

func TestAgentQueueTools(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, op := range []string{"enqueue", "claim_work", "extend_work", "complete_work", "retry_work", "queue_status", "enqueue_batch", "get_work_result", "get_batch", "wait_for_results", "cancel_batch"} {
		if strings.Count(w.Body.String(), `"name":"gregale_`+op+`"`) != 1 {
			t.Fatal(op)
		}
	}
	args := map[string]any{"queue": "jobs", "payload": map[string]any{"batch": json.Number("9007199254740993")}}
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "a"})
	inv := invocation(token, "a", "send", args)
	inv["operation"] = "gregale_enqueue"
	if code := f.invoke(t, inv); code != 401 {
		t.Fatalf("callback alone %d", code)
	}
	wrong := f.caller
	wrong.AppID = otherEventApp
	if code := f.invokeAs(t, inv, &wrong); code == 200 {
		t.Fatal("wrong app authorized")
	}
	first := f.call(t, "a", "enqueue", "send", args)
	queued := queueResult(t, first, "queued")
	f.now = f.now.Add(time.Second)
	if f.call(t, "a", "enqueue", "send", args) != first || len(f.inbox.messages) != 1 {
		t.Fatal("enqueue replay")
	}
	q := map[string]string{"queue": "jobs"}
	status := queueResult(t, f.call(t, "a", "queue_status", "status", q), "active")
	if status.Counts == nil || status.Counts.Pending != 1 || status.Counts.MaxConcurrency != 1 {
		t.Fatalf("status %+v", status.Counts)
	}
	if msg := f.receiveHandoff(t, "peer", "claim_work", "other", q); !strings.Contains(msg, "No enabled") {
		t.Fatal(msg)
	}
	text := f.call(t, "b", "claim_work", "claim", q)
	claim := queueResult(t, text, "claimed")
	if claim.MessageID != queued.MessageID || claim.ClaimID == "" || claim.Attempt != 1 || claim.ExpiresAt == nil ||
		string(claim.Payload) != `{"batch":9007199254740993}` || strings.Contains(text, "receipt") {
		t.Fatal(text)
	}
	if f.call(t, "b", "claim_work", "claim", q) != text {
		t.Fatal("claim replay")
	}
	queueResult(t, f.call(t, "a", "enqueue", "more", args), "queued")
	queueResult(t, f.call(t, "c", "claim_work", "busy", q), "empty")
	req := state.QueueLeaseRequest{QueueName: "jobs", AccountID: callbackAccount, AppID: eventApp, MaxMessages: 1}
	if leases, err := s.LeaseQueueMessages(context.Background(), req); err != nil || len(leases) != 0 {
		t.Fatal("native consumer exceeded concurrency", err)
	}
	ref := map[string]string{"queue": "jobs", "claim_id": claim.ClaimID}
	if msg := f.call(t, "a", "complete_work", "steal", ref); !strings.Contains(msg, "different thread") {
		t.Fatal(msg)
	}
	renewed := queueResult(t, f.call(t, "b", "extend_work", "renew", map[string]any{"queue": "jobs", "claim_id": claim.ClaimID, "visibility_seconds": 120}), "extended")
	if renewed.ExpiresAt == nil || !renewed.ExpiresAt.After(*claim.ExpiresAt) {
		t.Fatal("did not extend")
	}
	done := f.call(t, "b", "complete_work", "ack", ref)
	queueResult(t, done, "completed")
	if f.call(t, "b", "complete_work", "ack", ref) != done {
		t.Fatal("ack replay")
	}
	if msg := f.call(t, "b", "retry_work", "late", ref); !strings.Contains(msg, "settled") {
		t.Fatal(msg)
	}
	leases, err := s.LeaseQueueMessages(context.Background(), req)
	if err != nil || len(leases) != 1 || leases[0].Invocation.ID == claim.MessageID {
		t.Fatalf("native lease after completion %d %v", len(leases), err)
	}
}

func TestAgentQueueRetryAndDeadLetter(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	q := map[string]string{"queue": "jobs"}
	queueResult(t, f.call(t, "sender", "enqueue", "add", map[string]any{"queue": "jobs", "payload": false}), "queued")
	first := queueResult(t, f.call(t, "a", "claim_work", "first", q), "claimed")
	retry := map[string]any{"queue": "jobs", "claim_id": first.ClaimID, "reason": "try later", "delay_seconds": 180}
	text := f.call(t, "a", "retry_work", "retry", retry)
	next := queueResult(t, text, "pending")
	if next.RetryAt == nil || time.Until(*next.RetryAt) < time.Minute {
		t.Fatal(text)
	}
	if f.call(t, "a", "retry_work", "retry", retry) != text {
		t.Fatal("retry replay")
	}
	queueResult(t, f.call(t, "b", "claim_work", "delayed", q), "empty")
	waiting := queueResult(t, f.call(t, "b", "queue_status", "backoff", q), "active")
	if waiting.Counts.Pending != 1 || waiting.Counts.Delayed != 1 {
		t.Fatal(waiting.Counts)
	}
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 second' WHERE id=$1`, first.MessageID)
	again := queueResult(t, f.call(t, "a", "claim_work", "second", q), "claimed")
	if again.ClaimID == first.ClaimID || again.MessageID != first.MessageID || again.Attempt != 2 {
		t.Fatalf("redelivery %+v", again)
	}
	if msg := f.call(t, "a", "complete_work", "stale", map[string]string{"queue": "jobs", "claim_id": first.ClaimID}); !strings.Contains(msg, "expired") {
		t.Fatal("old claim accepted", msg)
	}
	retry["claim_id"] = again.ClaimID
	queueResult(t, f.call(t, "a", "retry_work", "final", retry), "dead_letter")
	status := queueResult(t, f.call(t, "a", "queue_status", "status", q), "active")
	if status.Counts.DeadLetter != 1 || status.Counts.InFlight != 0 {
		t.Fatal(status.Counts)
	}
	dead := queueResult(t, f.call(t, "sender", "wait_for_results", "dead-check", map[string]any{"queue": "jobs", "message_ids": []string{again.MessageID}}), "ready")
	if dead.Summary.DeadLetter != 1 || len(dead.MessageIDs) != 1 {
		t.Fatal(dead)
	}
	row, err := s.InvocationByID(context.Background(), again.MessageID)
	if err != nil || row.State != state.InvocationDeadLetter {
		t.Fatal(row.State, err)
	}
}

func (f *eventFixture) parkQueue(t *testing.T, thread, id string) {
	t.Helper()
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	inv := invocation(token, thread, id, map[string]any{"queue": "jobs", "wait_seconds": 240})
	inv["operation"] = "gregale_claim_work"
	before := len(f.inbox.messages)
	for i := 0; i < 2; i++ {
		if code := f.invokeAs(t, inv, &f.caller); code != 200 || len(f.inbox.messages) != before {
			t.Fatalf("park %d %d", code, len(f.inbox.messages))
		}
	}
}

func (f *eventFixture) wakeQueue(t *testing.T, want int) {
	t.Helper()
	f.sql(t, `UPDATE agent_queue_calls SET next_attempt_at=clock_timestamp()-interval '1 second' WHERE next_attempt_at IS NOT NULL`)
	if n, err := f.h.DeliverQueueWork(context.Background()); err != nil || n != want {
		t.Fatalf("wake got %d want %d: %v", n, want, err)
	}
}

func TestParkedQueueCallOwnsInboxUntilDelivery(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	f.parkQueue(t, "worker", "wait")
	expectToolCallConflict(t, f, "worker", "queue_status", "wait", map[string]any{"queue": "jobs"})
	expectToolCallConflict(t, f, "worker", "claim_work", "wait", map[string]any{"queue": "jobs", "wait_seconds": -1})
	expectToolCallConflict(t, f, "worker", "claim_work", "wait", map[string]any{"queue": "missing"})
	expectToolCallConflict(t, f, "worker", "unknown", "wait", map[string]any{})
	queueResult(t, f.call(t, "sender", "enqueue", "put", map[string]any{"queue": "jobs", "payload": "job"}), "queued")
	f.wakeQueue(t, 1)
	queueResult(t, resultText(t, f.inbox.messages[1]), "claimed")
	f.wakeQueue(t, 0)
}

func TestAgentQueueWakeRetriesCapabilityLookup(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	f.parkQueue(t, "worker", "wait")
	expectToolCallConflict(t, f, "worker", "claim_work", "wait", map[string]any{"queue": "jobs", "wait_seconds": 30})
	queueResult(t, f.call(t, "sender", "enqueue", "put", map[string]any{"queue": "jobs", "payload": "job"}), "queued")
	enabled := f.h.AgentsEnabled
	outage := errors.New("account lookup unavailable")
	f.h.AgentsEnabled = func(context.Context, string) (bool, error) { return false, outage }
	f.sql(t, "UPDATE agent_queue_calls SET next_attempt_at=clock_timestamp() WHERE tool_call_id='wait'")
	if n, err := f.h.DeliverQueueWork(t.Context()); n != 0 || !errors.Is(err, outage) || len(f.inbox.messages) != 1 {
		t.Fatalf("outage delivered %d, messages %d, err %v", n, len(f.inbox.messages), err)
	}
	f.h.AgentsEnabled = enabled
	f.wakeQueue(t, 1)
	queueResult(t, resultText(t, f.inbox.messages[1]), "claimed")
	f.wakeQueue(t, 0)
}

func TestAgentQueueWakeAndRevocation(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	f.parkQueue(t, "worker", "wait")
	f.wakeQueue(t, 0)
	queueResult(t, f.call(t, "sender", "enqueue", "put", map[string]any{"queue": "jobs", "payload": "job"}), "queued")
	f.wakeQueue(t, 1)
	got := queueResult(t, resultText(t, f.inbox.messages[1]), "claimed")
	if f.inbox.messages[1].Metadata["thread_id"] != "worker" || string(got.Payload) != `"job"` {
		t.Fatal("wrong waiter")
	}
	// A lost acknowledgement reuses the original inbox message and claim.
	f.sql(t, `UPDATE agent_queue_calls SET next_attempt_at=clock_timestamp() WHERE tool_call_id='wait'`)
	f.wakeQueue(t, 1)
	f.wakeQueue(t, 0)
	if len(f.inbox.messages) != 2 {
		t.Fatal("duplicate wake")
	}
	queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": got.ClaimID}), "completed")
	f.parkQueue(t, "slow", "deadline")
	f.sql(t, `UPDATE agent_queue_calls SET wait_until=clock_timestamp()-interval '1 second' WHERE tool_call_id='deadline'`)
	f.wakeQueue(t, 1)
	queueResult(t, resultText(t, f.inbox.messages[len(f.inbox.messages)-1]), "timeout")
	f.parkQueue(t, "revoked", "stop")
	if code := f.revokeAs(t, f.caller, eventEndpoint, "revoked"); code >= 300 {
		t.Fatalf("revoke %d", code)
	}
	queueResult(t, f.call(t, "sender", "enqueue", "another", map[string]any{"queue": "jobs", "payload": true}), "queued")
	f.wakeQueue(t, 0)
	queueResult(t, f.call(t, "worker", "claim_work", "after", map[string]string{"queue": "jobs"}), "claimed")
}

func TestAgentQueueWakeAfterSettlement(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	f.parkQueue(t, "worker", "wait")
	queueResult(t, f.call(t, "sender", "enqueue", "put", map[string]any{"queue": "jobs", "payload": "job"}), "queued")
	// An inbox outage, unlike a conflicting reply, must leave the waiter live.
	f.sql(t, `UPDATE agent_queue_calls SET next_attempt_at=clock_timestamp() WHERE tool_call_id='wait'`)
	f.h.Inbox = failingInbox{f.inbox}
	if n, err := f.h.DeliverQueueWork(t.Context()); err == nil || n != 0 {
		t.Fatalf("expected retryable delivery failure, got %d, %v", n, err)
	}
	f.h.Inbox = f.inbox
	f.wakeQueue(t, 1)
	claim := queueResult(t, resultText(t, f.inbox.messages[1]), "claimed")
	// The worker saw the reply and finished before the dispatcher recovered
	// from a lost acknowledgement. Its next reply would say the claim is stale.
	queueResult(t, f.call(t, "worker", "complete_work", "done", publicationArgs(claim.ClaimID)), "completed")
	f.sql(t, `UPDATE agent_queue_calls SET next_attempt_at=clock_timestamp() WHERE tool_call_id='wait'`)
	f.wakeQueue(t, 0)
	var waiting bool
	if err := f.pool.QueryRow(t.Context(), `SELECT next_attempt_at IS NOT NULL FROM agent_queue_calls WHERE tool_call_id='wait'`).Scan(&waiting); err != nil || waiting {
		t.Fatal("answered claim still queued for delivery", waiting, err)
	}
	if len(f.inbox.messages) != 3 {
		t.Fatal("unexpected extra reply")
	}
}

func TestAgentQueueConcurrentClaims(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		queueResult(t, f.call(t, "sender", "enqueue", fmt.Sprintf("put-%d", i), map[string]any{"queue": "jobs", "payload": i}), "queued")
	}
	start := make(chan struct{})
	type result struct {
		request state.AgentQueueRequest
		reply   state.AgentQueueResult
		err     error
	}
	results := make(chan result, 2)
	for _, thread := range []string{"a", "b"} {
		req := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: thread, IssuedAt: f.now,
			Operation: state.AgentClaimWork, Queue: "jobs", CallID: "race"}
		go func() {
			<-start
			reply, err := s.AgentQueue(ctx, req)
			results <- result{req, reply, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.reply.Status == "empty" {
		first, second = second, first
	}
	if first.err != nil || second.err != nil || first.reply.Status != "claimed" || second.reply.Status != "empty" {
		t.Fatalf("concurrency limit: %+v %+v", first, second)
	}
	replayed, err := s.AgentQueue(ctx, first.request)
	if err != nil || replayed.ClaimID != first.reply.ClaimID {
		t.Fatalf("replay %+v %v", replayed, err)
	}
	req := first.request
	req.CallID, req.Operation, req.ClaimID = "complete", state.AgentCompleteWork, first.reply.ClaimID
	req.IssuerAccount = otherAccount
	if _, err := s.AgentQueue(ctx, req); !errors.Is(err, state.ErrAgentQueueStale) {
		t.Fatal("issuer change", err)
	}
	req.IssuerAccount = ""
	if _, err := s.AgentQueue(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got, err := s.AgentQueue(ctx, second.request); err != nil || got.Status != "empty" {
		t.Fatal("old empty claim picked up work", got, err)
	}
	second.request.CallID = "next"
	if got, err := s.AgentQueue(ctx, second.request); err != nil || got.Status != "claimed" || got.MessageID == first.reply.MessageID {
		t.Fatal("next job", got, err)
	}
}

func TestAgentQueueNativePayloadLimit(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	ctx := context.Background()
	bindings, err := s.ListQueueBindingsForApp(ctx, callbackAccount, eventApp)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings %d %v", len(bindings), err)
	}
	payload, _ := json.Marshal(strings.Repeat("x", 4096))
	_, err = s.EnqueueInvocation(ctx, state.Invocation{AccountID: callbackAccount, AppID: eventApp,
		Source: state.InvocationQueue, QueueName: "jobs", QueueBindingID: bindings[0].ID,
		Payload: payload, DueAt: time.Now().Add(-time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	q := map[string]string{"queue": "jobs"}
	queueResult(t, f.call(t, "a", "claim_work", "too-large", q), "empty")
	// The oversized head must not hold back the messages behind it.
	small := queueResult(t, f.call(t, "sender", "enqueue", "small", map[string]any{"queue": "jobs", "payload": 1}), "queued")
	if got := queueResult(t, f.call(t, "a", "claim_work", "behind", q), "claimed"); got.MessageID != small.MessageID {
		t.Fatalf("claimed %s want %s", got.MessageID, small.MessageID)
	}
	f.sql(t, `UPDATE queue_bindings SET max_concurrency=2 WHERE app_id=$1 AND queue_name='jobs'`, eventApp)
	leases, err := s.LeaseQueueMessages(ctx, state.QueueLeaseRequest{QueueName: "jobs", AccountID: callbackAccount, AppID: eventApp, MaxMessages: 1})
	if err != nil || len(leases) != 1 || leases[0].Invocation.Attempts != 1 || leases[0].Invocation.ID == small.MessageID {
		t.Fatalf("agent consumed the native message %d %v", len(leases), err)
	}
}

func TestAgentQueueValidationAndExpiry(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	for i, tc := range []struct {
		op   string
		args map[string]any
	}{
		{"enqueue", map[string]any{"queue": "jobs"}},
		{"enqueue", map[string]any{"queue": "jobs", "payload": strings.Repeat("a", api.AgentQueuePayloadBytes)}},
		{"enqueue", map[string]any{"queue": "jobs", "payload": json.Number("1e1500")}},
		{"claim_work", map[string]any{"queue": "jobs", "app_id": otherEventApp}},
		{"claim_work", map[string]any{"queue": "jobs", "wait_seconds": api.AgentQueueWaitMaxSeconds + 1}},
		{"claim_work", map[string]any{"queue": "jobs", "visibility_seconds": -1}},
		{"queue_status", map[string]any{"queue": "bad name"}},
		{"complete_work", map[string]any{"queue": "jobs", "receipt": "invalid"}},
		{"extend_work", map[string]any{"queue": "jobs", "claim_id": eventApp}},
		{"retry_work", map[string]any{"queue": "jobs", "claim_id": eventApp, "delay_seconds": -1}},
	} {
		if msg := f.call(t, "source", tc.op, fmt.Sprintf("invalid-%d", i), tc.args); !strings.Contains(msg, "invalid") && !strings.Contains(msg, "exceeds") {
			t.Fatal(i, msg)
		}
	}
	ctx := context.Background()
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "worker", IssuedAt: f.now,
		Operation: state.AgentEnqueue, Queue: "jobs", CallID: "first", Payload: json.RawMessage(`"one"`)}
	if _, err := s.AgentQueue(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Payload = json.RawMessage(`"other"`)
	if _, err := s.AgentQueue(ctx, in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatal("changed replay", err)
	}
	q := map[string]string{"queue": "jobs"}
	m := queueResult(t, f.call(t, "a", "claim_work", "first-lease", q), "claimed")
	f.sql(t, `UPDATE invocations SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, m.MessageID)
	if msg := f.call(t, "a", "complete_work", "late", map[string]string{"queue": "jobs", "claim_id": m.ClaimID}); !strings.Contains(msg, "expired") {
		t.Fatal(msg)
	}
	if _, err := s.RequeueExpiredInvocations(ctx, time.Now().UTC(), 10); err != nil {
		t.Fatal(err)
	}
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 second' WHERE id=$1`, m.MessageID)
	next := queueResult(t, f.call(t, "b", "claim_work", "next", q), "claimed")
	if next.MessageID != m.MessageID || next.ClaimID == m.ClaimID || next.Attempt != 2 {
		t.Fatal("expired work lost")
	}
	f.sql(t, `UPDATE queue_bindings SET enabled=false WHERE app_id=$1`, eventApp)
	if msg := f.call(t, "a", "queue_status", "disabled", q); !strings.Contains(msg, "No enabled") {
		t.Fatal(msg)
	}
}

func TestAgentQueueWaitBlocksDirectCallbacks(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	call := strings.Repeat("long-id:", 12)
	f.parkQueue(t, "worker:one", call)
	b := submitBatch(t, f, "one", "two")
	parkResults(t, f, b.BatchID, "results", "any")
	f.h.Inbox = pg
	for thread, id := range map[string]string{"worker:one": call, "producer": "results"} {
		token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
		if code != 201 {
			t.Fatal(code)
		}
		body, _ := json.Marshal(map[string]string{"type": "tool_result", "id": id, "group_id": thread, "text": "different reply"})
		if code, _ := f.postRaw(t, token, string(body)); code != 409 {
			t.Fatalf("direct RAP callback got %d", code)
		}
		md := agentinbox.MessageID("rap-tool-result-", id)
		if code, _ := f.post(t, token, toolResult(md, `{"text":"other"}`)); code != 409 {
			t.Fatalf("direct callback got %d", code)
		}
	}
	// A literal call ID can spell the same wire key as a hashed one.
	alias := strings.TrimPrefix(agentinbox.MessageID("rap-tool-result-", call), "rap-tool-result-")
	expectToolCallConflict(t, f, "worker:one", "claim_work", alias, map[string]any{"queue": "jobs", "wait_seconds": 120})
	f.wakeQueue(t, 1)
	var count int
	if err := f.pool.QueryRow(t.Context(), "select count(*) from agent_inbox_payloads").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected only the original claim reply: %d %v", count, err)
	}
}

func TestAgentQueueWaitAdmissionAndAppendSerialize(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	ctx := t.Context()
	for i := range 15 {
		thread := fmt.Sprintf("test:%d", i)
		req := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: thread,
			CallID: "same", Operation: state.AgentClaimWork, Queue: "jobs", Wait: 120, IssuedAt: f.now}
		park := func() error { _, err := pg.AgentQueue(ctx, req); return err }
		key := agentinbox.ReplyKey(thread, "same")
		if i%6 >= 2 {
			key = ""
		}
		appendReply := func() error {
			if i%6 >= 4 {
				_, err := pg.AppendManagedRealtimeChannelBatch(ctx, eventEndpoint, api.AgentInboxChannel, thread, []state.ManagedRealtimeBatchItem{
					{Data: []byte("unrelated")},
					{Data: []byte("batch"), Metadata: map[string]string{"thread_id": thread, "message_id": "rap-tool-result-same", "kind": "tool_result"}},
				})
				return err
			}
			_, err := pg.AppendManagedRealtimeChannelMetadata(ctx, eventEndpoint, api.AgentInboxChannel, []byte(`{"text":"direct"}`), false,
				key, map[string]string{"thread_id": thread, "message_id": "rap-tool-result-same", "kind": "tool_result"})
			return err
		}
		var a, b error
		switch i {
		case 0, 2, 4:
			b = appendReply()
			a = park()
		case 1, 3, 5:
			a = park()
			b = appendReply()
		default:
			start := make(chan struct{})
			done := make(chan error, 1)
			go func() { <-start; done <- park() }()
			close(start)
			b = appendReply()
			a = <-done
		}
		waitWon := a == nil && errors.Is(b, state.ErrConflict)
		postWon := b == nil && errors.Is(a, state.ErrAgentQueueCall)
		if !waitWon && !postWon || i < 6 && (i%2 == 0 && !postWon || i%2 == 1 && !waitWon) {
			t.Fatalf("round %d: wait=%v callback=%v", i, a, b)
		}
		if i%6 >= 4 && waitWon {
			var count int
			if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM managed_realtime_channel_batches WHERE batch_id=$1", thread).Scan(&count); err != nil || count != 0 {
				t.Fatalf("partial batch commit: %d %v", count, err)
			}
		}
	}
}
