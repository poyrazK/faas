package agents_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type unavailableReceiptRegistration struct{ failedInputRegistration }

func (unavailableReceiptRegistration) RegisterLock(context.Context, string) error {
	return context.DeadlineExceeded
}

func TestAgentInboxReceiptRegistration(t *testing.T) {
	for _, tc := range []struct {
		op, table, status string
		args              map[string]string
	}{
		{"gregale_ask_human", "agent_human_inputs", "pending", map[string]string{"question": "Which target?"}},
		{"gregale_acquire_lock", "agent_resource_locks", "waiting", map[string]string{"resource": "staging"}},
	} {
		t.Run(tc.op, func(t *testing.T) {
			f, pg := newAgentQueueFixture(t)
			if tc.op == "gregale_acquire_lock" {
				lockResult(t, f.call(t, "owner", "acquire_lock", "hold", tc.args), "held")
			}
			f.h.Inbox = pg
			// Publishing must not rely on a second registration write.
			f.h.Store = unavailableReceiptRegistration{failedInputRegistration{f.store}}
			token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "waiting"})
			if code != 201 {
				t.Fatal(code)
			}
			req := invocation(token, "waiting", "subscribe", tc.args)
			req["operation"] = tc.op
			// Reject the history insert after the transaction attempted to
			// activate the subscription. Neither change may survive on its own.
			f.sql(t, "ALTER TABLE managed_realtime_channel_messages ADD CONSTRAINT fail_append CHECK (false) NOT VALID")
			if code := f.invokeAs(t, req, &f.caller); code < 500 {
				t.Fatalf("failed append: %d", code)
			}
			assertInboxCount(t, f, "SELECT count(*) FROM "+tc.table+" WHERE thread_id='waiting' AND NOT registered", 1)
			assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE tool_call_id='subscribe' AND answered_at IS NULL", 1)
			f.sql(t, "ALTER TABLE managed_realtime_channel_messages DROP CONSTRAINT fail_append")
			invoke := func() {
				t.Helper()
				if code := f.invokeAs(t, req, &f.caller); code != 200 {
					t.Fatalf("receipt: %d", code)
				}
				assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_calls WHERE tool_call_id='subscribe' AND answered_at IS NOT NULL", 1)
				assertInboxCount(t, f, "SELECT count(*) FROM "+tc.table+" WHERE thread_id='waiting' AND registered AND state='"+tc.status+"'", 1)
			}
			invoke()
			assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)

			// Simulate an interrupted host that committed only the receipt.
			// A matching retry must repair it even after history eviction.
			f.sql(t, "UPDATE "+tc.table+" SET registered=false WHERE thread_id='waiting'")
			f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
			invoke()
			assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
		})
	}
}

func TestAgentQueueCanonicalRetry(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "producer"})
	invoke := func(payload string, want int) {
		t.Helper()
		req := invocation(token, "producer", "send", map[string]any{"queue": "jobs", "payload": json.RawMessage(payload)})
		req["operation"] = "gregale_enqueue"
		if code := f.invokeAs(t, req, &f.caller); code != want {
			t.Fatalf("%s: got %d want %d", payload, code, want)
		}
	}
	const original = `{"z":[1,2],"a":{"n":9007199254740993,"b":true}}`
	invoke(original, 200)
	invoke(`{"a":{"b":true,"n":9007199254740993},"z":[1,2]}`, 200)
	invoke(`{"a":{"b":true,"n":9007199254740992},"z":[1,2]}`, 409)
	invoke(`{"a":{"b":true,"n":9007199254740993},"z":[2,1]}`, 409)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)

	// Older receipts use the exact original wire encoding of nested values.
	raw, err := json.Marshal(state.AgentQueueRequest{
		AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", CallID: "send",
		Queue: "jobs", Operation: state.AgentEnqueue, Payload: json.RawMessage(original),
	})
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(raw)
	f.sql(t, "UPDATE agent_queue_calls SET request_hash=$1 WHERE tool_call_id='send'", hash[:])
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	invoke(original, 200)
	invoke(`{"changed":true}`, 409)
	assertInboxCount(t, f, "SELECT count(*) FROM invocations", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
}

func TestAgentQueueDeliveryAfterLostAck(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	f.h.Inbox = pg
	f.parkQueue(t, "worker", "wait")
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "producer"})
	req := invocation(token, "producer", "send", map[string]any{"queue": "jobs", "payload": "job"})
	req["operation"] = "gregale_enqueue"
	if code := f.invokeAs(t, req, &f.caller); code != 200 {
		t.Fatal(code)
	}
	// A failed inbox append must leave the worker eligible to retry.
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages ADD CONSTRAINT fail_append CHECK (false) NOT VALID")
	f.sql(t, "UPDATE agent_queue_calls SET next_attempt_at=now()-interval '1 second' WHERE tool_call_id='wait'")
	if n, err := f.h.DeliverQueueWork(t.Context()); err == nil || n != 0 {
		t.Fatalf("failed delivery: %d %v", n, err)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='wait' AND answered_at IS NULL AND next_attempt_at IS NOT NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 0)
	f.sql(t, "ALTER TABLE managed_realtime_channel_messages DROP CONSTRAINT fail_append")
	f.wakeQueue(t, 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='wait' AND answered_at IS NOT NULL AND next_attempt_at IS NULL", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 1)
	// Force an already-leased delivery to race a lost acknowledgement.
	f.sql(t, "UPDATE agent_queue_calls SET next_attempt_at=now()-interval '1 second' WHERE tool_call_id='wait'")
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	f.wakeQueue(t, 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE next_attempt_at IS NOT NULL", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
}

func TestAgentResultDeliveryAfterLostAck(t *testing.T) {
	f, pg := newAgentQueueFixture(t)
	batch := submitBatch(t, f, "job")
	f.h.Inbox = pg
	parkResults(t, f, batch.BatchID, "wait", "all")
	f.sql(t, "UPDATE agent_result_calls SET wait_until=now()-interval '1 second'")
	wakeResults(t, f, 1)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_result_calls WHERE answered_at IS NOT NULL AND next_attempt_at IS NULL", 1)
	f.sql(t, "UPDATE agent_result_calls SET next_attempt_at=now()-interval '1 second'")
	f.sql(t, "DELETE FROM managed_realtime_channel_messages WHERE endpoint_id=$1", eventEndpoint)
	wakeResults(t, f, 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_result_calls WHERE next_attempt_at IS NOT NULL", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_inbox_payloads", 1)
	assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 0)
}

func TestAgentWorkContractExactNumbers(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	req := map[string]any{"queue": "jobs", "payload": "work", "result_schema": json.RawMessage(`{"type":"integer","maximum":9007199254740992}`)}
	job := queueResult(t, f.call(t, "sender", "enqueue", "create", req), "queued")
	c := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	if !c.HasContract {
		t.Fatal("no contract")
	}
	args := map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "result": json.Number("9007199254740993")}
	queueResult(t, f.call(t, "worker", "validate_work_output", "check", args), "invalid")
	queueResult(t, f.call(t, "worker", "complete_work", "finish", args), "invalid")
	args["result"] = json.Number("9007199254740992")
	queueResult(t, f.call(t, "worker", "complete_work", "corrected", args), "completed")
	out := queueResult(t, f.call(t, "sender", "get_work_result", "read", map[string]string{"queue": "jobs", "message_id": job.MessageID}), "completed")
	if len(out.Items) != 1 || string(out.Items[0].Result) != "9007199254740992" {
		t.Fatalf("wrong stored result: %+v", out.Items)
	}
}
