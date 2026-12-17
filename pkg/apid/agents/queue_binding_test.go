package agents_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// The loose SQL bound admits all of these native messages. None fits the
// hosted wire format. Both kinds of claimant must get past a full page.
func TestAgentQueueOversizedPages(t *testing.T) {
	f, pg := poolFixture(t)
	f.sql(t, `INSERT INTO invocations(app_id,account_id,source,queue_binding_id,queue_name,payload,due_at)
		SELECT app_id,account_id,'queue',CASE WHEN n%2=0 THEN id END,queue_name,
		    to_jsonb(CASE WHEN n%2=0 THEN repeat('x',1200) ELSE repeat('<',200) END),
		    now()-interval '1 minute'
		FROM queue_bindings CROSS JOIN generate_series(1,65) n WHERE app_id=$1`, eventApp)
	enqueue := func(id string) string {
		t.Helper()
		return queueResult(t, f.call(t, "producer", "enqueue", id, map[string]string{"queue": "jobs", "payload": id}), "queued").MessageID
	}
	firstID, secondID := enqueue("first"), enqueue("second")
	q := map[string]string{"queue": "jobs"}
	first := queueResult(t, f.call(t, "manual", "claim_work", "manual", q), "claimed")
	if first.MessageID != firstID {
		t.Fatal(first)
	}
	poolResult(t, f.call(t, "owner", "create_worker_pool", "pool", poolArgs(1, 1)), "active")
	threads := tickPool(t, f, 1)
	second := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "worker", q), "claimed")
	if second.MessageID != secondID {
		t.Fatal(second)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE source='queue' AND state='pending' AND attempts=0", 65)
	leases, err := pg.LeaseQueueMessages(t.Context(), state.QueueLeaseRequest{QueueName: "jobs", AppID: eventApp, AccountID: callbackAccount, MaxMessages: 1})
	if err != nil || len(leases) != 1 || leases[0].Invocation.Attempts != 1 {
		t.Fatalf("native lease %d %v", len(leases), err)
	}
}

func renameAgentTestQueue(t *testing.T, pg *state.PgStore) {
	t.Helper()
	rows, err := pg.ListQueueBindingsForApp(t.Context(), callbackAccount, eventApp)
	if err != nil || len(rows) != 1 {
		t.Fatalf("bindings %d: %v", len(rows), err)
	}
	name := "renamed"
	if _, err := pg.UpdateQueueBinding(t.Context(), callbackAccount, eventApp, rows[0].ID, state.UpdateQueueBindingParams{QueueName: &name}); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.CreateQueueBinding(t.Context(), state.QueueBinding{
		AccountID: callbackAccount, AppID: eventApp, Name: "replacement", QueueName: "jobs", Mode: "pull",
		WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentQueueBindingRename(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	batch := submitBatch(t, f, "parent")
	child := dependentJob(t, f, "child", batch.MessageIDs[0])
	claim := queueResult(t, f.call(t, "worker", "claim_work", "lease", map[string]string{"queue": "jobs"}), "claimed")
	renameAgentTestQueue(t, pg)
	if got := f.call(t, "worker", "complete_work", "wrong", map[string]string{"queue": "jobs", "claim_id": claim.ClaimID}); !strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	if got := f.call(t, "producer", "get_batch", "wrong", map[string]string{"queue": "jobs", "batch_id": batch.BatchID}); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	call := func(thread, op, status string, args map[string]any) state.AgentQueueResult {
		t.Helper()
		args["queue"] = "renamed"
		body := f.call(t, thread, op, op, args)
		var got state.AgentQueueResult
		if json.Unmarshal([]byte(body), &got) != nil || got.Status != status || got.Queue != "renamed" {
			t.Fatalf("%s: %s", op, body)
		}
		return got
	}
	call("worker", "extend_work", "extended", map[string]any{"claim_id": claim.ClaimID, "visibility_seconds": 90})
	call("worker", "complete_work", "completed", map[string]any{"claim_id": claim.ClaimID, "result": "done"})
	got := call("producer", "get_batch", "ready", map[string]any{"batch_id": batch.BatchID})
	if len(got.Items) != 1 || string(got.Items[0].Result) != `"done"` {
		t.Fatal(got)
	}
	next := call("worker", "claim_work", "claimed", map[string]any{})
	if next.MessageID != child {
		t.Fatal(next)
	}
	deps := call("worker", "get_dependency_results", "dispatching", map[string]any{"claim_id": next.ClaimID})
	if len(deps.Dependencies) != 1 || string(deps.Dependencies[0].Result) != `"done"` {
		t.Fatal(deps)
	}
}

func TestAgentQueueReplacedWaiters(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.parkQueue(t, "worker", "claim")
	batch := submitBatch(t, f, "original")
	parkResults(t, f, batch.BatchID, "results", "all")
	renameAgentTestQueue(t, pg)
	queueResult(t, f.call(t, "other", "enqueue", "replacement", map[string]any{"queue": "jobs", "payload": "other"}), "queued")
	f.h.Inbox = pg
	wakeResults(t, f, 2)
	wakeResults(t, f, 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='claim' AND answered_at IS NOT NULL AND next_attempt_at IS NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_result_calls WHERE tool_call_id='results' AND answered_at IS NOT NULL AND next_attempt_at IS NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE source='queue' AND state='pending' AND attempts=0", 2)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 2)
	for _, thread := range []string{"worker", "producer"} {
		var id, message string
		err := f.pool.QueryRow(t.Context(), `SELECT convert_from(data,'UTF8')::jsonb->>'gregale_inbox_payload',metadata->>'message_id'
			FROM managed_realtime_channel_messages WHERE metadata->>'thread_id'=$1`, thread).Scan(&id, &message)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := pg.AgentInboxPayload(t.Context(), state.AgentInboxAddress{AccountID: callbackAccount, AppID: eventApp,
			EndpointID: eventEndpoint, ThreadID: thread, MessageID: message, Kind: "tool_result"}, id)
		if err != nil || !strings.Contains(string(reply.Data), "original queue") {
			t.Fatalf("missing terminal reply for %s: %s %v", thread, reply.Data, err)
		}
	}
}
