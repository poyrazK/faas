package agents_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// A legacy message has no binding at enqueue time. Once a hosted worker
// claims it, only that binding should count it, even after name reuse.
func TestAgentQueueLegacyLeaseRename(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.sql(t, `UPDATE queue_bindings SET queue_name='other' WHERE app_id=$1`, eventApp)
	f.sql(t, `INSERT INTO invocations(app_id,account_id,source,queue_name,payload,due_at)
		SELECT app_id,account_id,'queue','jobs','{}'::jsonb,now()-interval '1 minute'
		FROM queue_bindings WHERE app_id=$1`, eventApp)
	f.sql(t, `UPDATE queue_bindings SET queue_name='jobs' WHERE app_id=$1`, eventApp)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE source='queue' AND queue_binding_id IS NULL", 1)
	first := queueResult(t, f.call(t, "first", "claim_work", "lease", map[string]string{"queue": "jobs"}), "claimed")
	second := queueResult(t, f.call(t, "producer", "enqueue", "submit", map[string]string{"queue": "jobs", "payload": "second"}), "queued")
	renameAgentTestQueue(t, pg)
	call := func(thread, op, id, status string, args map[string]any) state.AgentQueueResult {
		t.Helper()
		args["queue"] = "renamed"
		body := f.call(t, thread, op, id, args)
		var out state.AgentQueueResult
		if json.Unmarshal([]byte(body), &out) != nil || out.Status != status || out.Queue != "renamed" {
			t.Fatalf("%s: %s", op, body)
		}
		return out
	}
	call("first", "extend_work", "extend", "extended", map[string]any{"claim_id": first.ClaimID, "visibility_seconds": 90})
	status := call("second", "queue_status", "status", "active", map[string]any{})
	if status.Counts == nil || status.Counts.MaxConcurrency != 1 || status.Counts.InFlight != 1 {
		t.Fatalf("renamed queue: %+v", status.Counts)
	}
	replacement := queueResult(t, f.call(t, "second", "queue_status", "replacement", map[string]string{"queue": "jobs"}), "active")
	if replacement.Counts == nil || replacement.Counts.InFlight != 0 {
		t.Fatalf("replacement: %+v", replacement.Counts)
	}
	call("second", "claim_work", "busy", "empty", map[string]any{})
	leases, err := pg.LeaseQueueMessages(t.Context(), state.QueueLeaseRequest{AccountID: callbackAccount, AppID: eventApp, QueueName: "renamed", MaxMessages: 1})
	if err != nil || len(leases) != 0 {
		t.Fatalf("native claim at capacity: %d, %v", len(leases), err)
	}
	call("first", "complete_work", "complete", "completed", map[string]any{"claim_id": first.ClaimID})
	if got := call("second", "claim_work", "free", "claimed", map[string]any{}); got.MessageID != second.MessageID {
		t.Fatal(got)
	}
}

func TestAgentQueueCompletionReceiptAfterRename(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	submitBatch(t, f, "data")
	claim := queueResult(t, f.call(t, "worker", "claim_work", "lease", map[string]string{"queue": "jobs"}), "claimed")
	f.h.Inbox = pg
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	if code != 201 {
		t.Fatal(code)
	}
	invoke := func(q, result string) int {
		req := invocation(token, "worker", "ack", map[string]any{"queue": q, "claim_id": claim.ClaimID, "result": result})
		req["operation"] = "gregale_complete_work"
		return f.invokeAs(t, req, &f.caller)
	}
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages ADD CONSTRAINT fail_append CHECK (false) NOT VALID")
	if n := invoke("jobs", "done"); n != 500 {
		t.Fatalf("failed append: %d", n)
	}
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages DROP CONSTRAINT fail_append")
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE state='completed'", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='ack' AND receipt IS NOT NULL AND answered_at IS NULL AND next_attempt_at IS NULL", 1)
	renameAgentTestQueue(t, pg)
	if invoke("renamed", "done") != 409 || invoke("jobs", "changed") != 409 {
		t.Fatal("changed completion reused the receipt")
	}
	for range 2 {
		if n := invoke("jobs", "done"); n != 200 {
			t.Fatalf("retry after name reuse: %d", n)
		}
	}
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='ack' AND answered_at IS NOT NULL", 1)
}

func TestAgentQueueReplayAfterRename(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "producer"})
	if code != 201 {
		t.Fatal(code)
	}
	invoke := func(q, payload string) int {
		req := invocation(token, "producer", "send", map[string]string{"queue": q, "payload": payload})
		req["operation"] = "gregale_enqueue"
		return f.invokeAs(t, req, &f.caller)
	}
	// Commit the submission but fail the separate inbox append.
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages ADD CONSTRAINT fail_append CHECK (false) NOT VALID")
	if n := invoke("jobs", "task"); n < 500 {
		t.Fatalf("failed append: %d", n)
	}
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages DROP CONSTRAINT fail_append")
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='send' AND receipt IS NOT NULL AND answered_at IS NULL", 1)
	renameAgentTestQueue(t, pg)
	if invoke("renamed", "task") != 409 || invoke("jobs", "changed") != 409 {
		t.Fatal("changed retry accepted")
	}
	if n := invoke("jobs", "task"); n != 200 {
		t.Fatalf("retry after name reuse: %d", n)
	}
	f.sql(t, "UPDATE queue_bindings SET queue_name='unused' WHERE queue_name='jobs'")
	if n := invoke("jobs", "task"); n != 200 {
		t.Fatalf("retry with old name absent: %d", n)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE source='queue'", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='send' AND answered_at IS NOT NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
	f.sql(t, "UPDATE queue_bindings SET enabled=false WHERE queue_name='renamed'")
	if n := invoke("jobs", "task"); n != 409 {
		t.Fatalf("disabled binding: %d", n)
	}
}

func TestAgentQueuePoolExhaustedPage(t *testing.T) {
	f, _ := poolFixture(t)
	f.sql(t, `INSERT INTO invocations(app_id,account_id,source,queue_binding_id,queue_name,payload,attempts,retry_policy,due_at)
		SELECT app_id,account_id,'queue',id,queue_name,'{}'::jsonb,3,'{"max_attempts":3}'::jsonb,now()-interval '1 minute'
		FROM queue_bindings CROSS JOIN generate_series(1,32) n WHERE app_id=$1`, eventApp)
	good := queueResult(t, f.call(t, "producer", "enqueue", "okay", map[string]string{"queue": "jobs", "payload": "okay"}), "queued")
	poolResult(t, f.call(t, "owner", "create_worker_pool", "create", poolArgs(1, 1)), "active")
	tickPool(t, f, 0)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE state='dead_letter' AND attempts=3", 32)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE operation='claim_work'", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_pool_workers", 0)
	threads := tickPool(t, f, 1)
	got := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "lease", map[string]string{"queue": "jobs"}), "claimed")
	if got.MessageID != good.MessageID || got.Attempt != 1 {
		t.Fatal(got)
	}
}

// The broker and pull messages share one ordered lane per key, with no fairness cap.
func TestAgentQueueBrokerLanePrefix(t *testing.T) {
	f, pg := poolFixture(t)
	ctx := t.Context()
	rows, err := pg.ListQueueBindingsForApp(ctx, callbackAccount, eventApp)
	if err != nil || len(rows) != 1 {
		t.Fatalf("bindings: %d %v", len(rows), err)
	}
	p, err := pg.UpsertAppWorkPolicy(ctx, callbackAccount, eventApp, workpolicy.Policy{Name: "shared", MaxRunningPerKey: 1})
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := pg.CreateTriggerIfUnderQuota(ctx, eventApp, "kafka", "earlier", true, []byte(`{}`), "", 10, 1000, 3, 1<<20, "commit", api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatal(err)
	}
	var first string
	for i := range 32 {
		id := fmt.Sprintf("key-%d", i)
		if _, err := pg.InsertKeyedTriggerRecord(ctx, trigger.ID.String(), id, []byte(`{}`), nil, nil, p, "s:"+id, ""); err != nil {
			t.Fatal(err)
		}
		inv := state.Invocation{AccountID: callbackAccount, AppID: eventApp, Source: state.InvocationQueue, QueueName: "jobs",
			QueueBindingID: rows[0].ID, DueAt: time.Now().Add(-time.Minute), Payload: json.RawMessage(`{}`), WorkPolicyRevision: p.Revision}
		job, err := pg.EnqueueKeyedInvocation(ctx, inv, p.Policy, "s:"+id)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = job.ID
		}
	}
	ready := func(id string) string {
		t.Helper()
		return queueResult(t, f.call(t, "producer", "enqueue", id, map[string]string{"queue": "jobs", "payload": id}), "queued").MessageID
	}
	q := map[string]string{"queue": "jobs"}
	manualID := ready("manual")
	manual := queueResult(t, f.call(t, "worker", "claim_work", "one", q), "claimed")
	if manual.MessageID != manualID {
		t.Fatal(manual)
	}
	pooled := ready("pooled")
	poolResult(t, f.call(t, "owner", "create_worker_pool", "create", poolArgs(1, 1)), "active")
	threads := tickPool(t, f, 1)
	if got := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "worker", q), "claimed"); got.MessageID != pooled {
		t.Fatal(got)
	}
	native := ready("native")
	leases, err := pg.LeaseQueueMessages(ctx, state.QueueLeaseRequest{AccountID: callbackAccount, AppID: eventApp, QueueName: "jobs", MaxMessages: 1})
	if err != nil || len(leases) != 1 || leases[0].Invocation.ID != native {
		t.Fatalf("native leases: %v, err %v", leases, err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE work_policy_name='shared' AND state='pending' AND attempts=0", 32)

	// A never-started broker record past its deadline can be expired
	// under the lane lock by the next job on that key.
	queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": manual.ClaimID}), "completed")
	f.sql(t, "UPDATE trigger_records SET work_expires_at=now()-interval '1 minute' WHERE trigger_id=$1 AND item_identifier='key-0'", trigger.ID.String())
	if got := queueResult(t, f.call(t, "worker", "claim_work", "two", q), "claimed"); got.MessageID != first {
		t.Fatal(got)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM trigger_records WHERE state='expired'", 1)
}

func TestAgentQueueFairnessPage(t *testing.T) {
	f, pg := poolFixture(t)
	ctx := t.Context()
	rows, err := pg.ListQueueBindingsForApp(ctx, callbackAccount, eventApp)
	if err != nil || len(rows) != 1 {
		t.Fatalf("bindings %d: %v", len(rows), err)
	}
	p, err := pg.UpsertAppWorkPolicy(ctx, callbackAccount, eventApp, workpolicy.Policy{Name: "ordered", MaxRunningPerKey: 1, MaxRunningPerFairnessKey: 1})
	if err != nil {
		t.Fatal(err)
	}
	fair, err := workpolicy.CanonicalScalar(json.RawMessage(`"group"`))
	if err != nil {
		t.Fatal(err)
	}
	// One running job saturates the group. The remaining 32 jobs all
	// head distinct lanes, so lane ordering alone cannot skip them.
	for i := range 33 {
		key, err := workpolicy.CanonicalScalar(json.RawMessage(fmt.Sprintf("%d", i+1)))
		if err != nil {
			t.Fatal(err)
		}
		inv := state.Invocation{AccountID: callbackAccount, AppID: eventApp, Source: state.InvocationQueue, QueueName: "jobs",
			QueueBindingID: rows[0].ID, DueAt: time.Now().Add(-time.Minute), Payload: json.RawMessage(`{}`), WorkPolicyRevision: p.Revision}
		if _, err := pg.EnqueueKeyedInvocation(ctx, inv, p.Policy, key, fair); err != nil {
			t.Fatal(err)
		}
	}
	q := map[string]string{"queue": "jobs"}
	first := queueResult(t, f.call(t, "first", "claim_work", "one", q), "claimed")
	ready := func(id string) string {
		t.Helper()
		return queueResult(t, f.call(t, "producer", "enqueue", id, map[string]string{"queue": "jobs", "payload": id}), "queued").MessageID
	}
	manual := ready("manual")
	if got := queueResult(t, f.call(t, "second", "claim_work", "two", q), "claimed"); got.MessageID != manual {
		t.Fatal(got)
	}
	pooled := ready("pooled")
	poolResult(t, f.call(t, "owner", "create_worker_pool", "create", poolArgs(1, 1)), "active")
	threads := tickPool(t, f, 1)
	if got := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "worker", q), "claimed"); got.MessageID != pooled {
		t.Fatal(got)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE work_policy_name='ordered' AND state='pending' AND attempts=0", 32)
	queueResult(t, f.call(t, "first", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": first.ClaimID}), "completed")
	queueResult(t, f.call(t, "third", "claim_work", "free", q), "claimed")
}
