package agents_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func assertInboxCount(t *testing.T, f *eventFixture, query string, want int) {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(t.Context(), query).Scan(&n); err != nil || n != want {
		t.Fatalf("%s: got %d, want %d, err %v", query, n, want, err)
	}
}

func createInboxAgent(t *testing.T, f *eventFixture) {
	t.Helper()
	_, _, err := f.store.CreateAgent(t.Context(), callbackAccount, "reviewer", "", agentstore.VersionSpec{
		Harness: agentstore.Harness{Preset: "codex"}, PromptTemplate: "Review", TimeoutSec: 300}, 10)
	if err != nil {
		t.Fatal(err)
	}
}

func inboxRunRequest(t *testing.T, f *eventFixture, thread string) map[string]any {
	t.Helper()
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("issue: %d", code)
	}
	return runInvocation(token, thread, "call", map[string]string{"agent": "reviewer"})
}

func TestAgentInboxQueueWriteAlias(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	call := strings.Repeat("long:", 20)
	f.parkQueue(t, "worker", call)
	alias := strings.TrimPrefix(agentinbox.MessageID(agentinbox.ResultPrefix, call), agentinbox.ResultPrefix)
	f.h.Inbox = pg
	expectToolCallConflict(t, f, "worker", "enqueue", alias, map[string]any{"queue": "jobs", "payload": "test"})
	// Skip the HTTP preflight, as when a waiter commits just after that read.
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "worker",
		CallID: alias, Operation: state.AgentEnqueue, Queue: "jobs", Payload: json.RawMessage(`"test"`), IssuedAt: f.now}
	if _, err := pg.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatalf("write with reserved alias: %v", err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM invocations", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE operation='enqueue'", 0)

	// Reverse the order. A committed write still owns its result before its
	// caller has appended anything to realtime history.
	in.ThreadID = "another"
	if _, err := pg.AgentQueue(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	in.Operation, in.CallID, in.Payload, in.Wait = state.AgentClaimWork, call, nil, 120
	if _, err := pg.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatalf("wait took committed enqueue receipt: %v", err)
	}
}

func TestAgentInboxQueueAndPoolReceipts(t *testing.T) {
	f, pg := poolFixture(t)
	f.h.Inbox = pg
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "producer"})
	if code != 201 {
		t.Fatal(code)
	}
	// Batch operations and pool writes both normalize the stored operation.
	// Only their own receipt can land, once, including a transport retry.
	for op, args := range map[string]any{
		"gregale_enqueue_batch":      map[string]any{"queue": "jobs", "items": []string{"a", "b"}},
		"gregale_create_worker_pool": poolArgs(1, 2),
	} {
		req := invocation(token, "producer", op, args)
		req["operation"] = op
		for range 2 {
			if code := f.invokeAs(t, req, &f.caller); code != 200 {
				t.Fatalf("%s receipt: %d", op, code)
			}
		}
		expectToolCallConflict(t, f, "producer", "remember", op, map[string]string{"key": "result", "value": "no"})
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_memories", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations", 2)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_worker_pools", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 2)
}

func TestAgentInboxRetryAfterRefusal(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	req := inboxRunRequest(t, f, "refused")
	if code := f.invokeAs(t, req, &f.caller); code != 200 {
		t.Fatal(code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE answered_at IS NOT NULL", 1)
	// The original refusal must remain terminal even after history expires
	// and the previously missing agent becomes available.
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	createInboxAgent(t, f)
	if code := f.invokeAs(t, req, &f.caller); code != 200 {
		t.Fatalf("retry: %d", code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_runs", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
}

func TestAgentInboxRunRetryAcrossUpgrade(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	createInboxAgent(t, f)
	f.h.RunCallbacks = f.store
	// The old host could persist a run link but had no reservation store.
	f.h.WorkQueues = nil
	if code := f.invokeAs(t, inboxRunRequest(t, f, "legacy"), &f.caller); code != 200 {
		t.Fatal(code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_run_callbacks", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", 0)
	f.h.Inbox, f.h.WorkQueues = pg, pg
	f.now = f.now.Add(30 * time.Second)
	if code := f.invokeAs(t, inboxRunRequest(t, f, "legacy"), &f.caller); code != 200 {
		t.Fatalf("fresh token retry: %d", code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_runs", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", 0)
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "legacy"})
	if code != 201 {
		t.Fatal(code)
	}
	if code, _ := f.post(t, token, toolResult("rap-tool-result-call", "{}")); code != 409 {
		t.Fatalf("legacy run direct callback: %d", code)
	}
	_, err := pg.AppendManagedRealtimeChannelBatch(t.Context(), eventEndpoint, api.AgentInboxChannel, "legacy", []state.ManagedRealtimeBatchItem{
		{Data: []byte("{}"), Metadata: map[string]string{"thread_id": "legacy", "message_id": "rap-tool-result-call", "kind": "tool_result"}},
	})
	if !errors.Is(err, state.ErrConflict) {
		t.Fatalf("legacy run batch: %v", err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
	f.sql(t, "UPDATE agent_runs SET state='succeeded', finished_at=now()")
	if n, err := f.h.DeliverRunCallbacks(t.Context()); n != 1 || err != nil {
		t.Fatalf("delivery: %d %v", n, err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_run_callbacks WHERE delivered_at IS NOT NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 1)
}

func TestAgentInboxSleepAcrossUpgrade(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.WorkQueues, f.h.Sleeps = nil, pg
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "legacy"})
	if code != 201 {
		t.Fatal(code)
	}
	call := strings.Repeat("wake:", 20)
	req := invocation(token, "legacy", call, map[string]any{"seconds": 180})
	if code := f.invoke(t, req); code != 200 {
		t.Fatal(code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", 0)
	f.h.WorkQueues, f.h.Inbox = pg, pg
	if code := f.invoke(t, req); code != 200 {
		t.Fatalf("sleep retry: %d", code)
	}
	alias := strings.TrimPrefix(agentinbox.MessageID(agentinbox.ResultPrefix, call), agentinbox.ResultPrefix)
	if code, _ := f.post(t, token, toolResult(agentinbox.ResultPrefix+alias, "{}")); code != 409 {
		t.Fatalf("legacy sleep direct callback: %d", code)
	}
	for _, id := range []string{call, alias} {
		expectToolCallConflict(t, f, "legacy", "claim_work", id, map[string]any{"queue": "jobs", "wait_seconds": 240})
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls", 0)
	f.sql(t, "UPDATE managed_realtime_schedules SET deliver_at=now()-interval '1 second' WHERE endpoint_id=$1", eventEndpoint)
	rows, err := pg.ListDueManagedRealtimeSchedules(t.Context(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due schedules: %d %v", len(rows), err)
	}
	proof, err := f.h.AuthorizeAgentSleep(t.Context(), rows[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.PublishManagedRealtimeSchedule(state.WithAgentDeferredReply(t.Context(), proof), rows[0]); err != nil {
		t.Fatalf("legacy wake: %v", err)
	}
}

func TestAgentInboxRetainsPendingIssuer(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox, f.h.RunCallbacks = pg, f.store
	createInboxAgent(t, f)
	access := &fakeCallbackAccess{member: true, revision: 4, status: state.AccountActive}
	f.h.Access = access
	f.caller.Issuer = func(state.ManagedRealtimeEndpoint) (agents.CallbackIssuer, *api.Problem) {
		return agents.CallbackIssuer{OrgID: "org", AccountID: "issuer", Revision: access.revision}, nil
	}
	f.now = f.now.Add(-33 * 24 * time.Hour)
	if code := f.invokeAs(t, inboxRunRequest(t, f, "delayed:worker"), &f.caller); code != 200 {
		t.Fatal(code)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_run_callbacks", 1)
	f.sql(t, "UPDATE agent_runs SET queued_at=now()-interval '33 days 10 seconds', state='succeeded', finished_at=now()-interval '33 days'")
	f.sql(t, "UPDATE agent_inbox_calls SET created_at=now()-interval '33 days'")
	f.now = f.now.Add(33 * 24 * time.Hour)
	access.member = false
	sweep := func(want int) {
		t.Helper()
		if err := pg.SweepAgentQueueCalls(t.Context(), f.now); err != nil {
			t.Fatal(err)
		}
		assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls", want)
	}
	sweep(1)
	if n, err := f.h.DeliverRunCallbacks(t.Context()); n != 1 || err != nil {
		t.Fatalf("settle revoked callback: %d %v", n, err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
	sweep(0)
}
