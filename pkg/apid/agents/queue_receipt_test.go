package agents_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// A positive timeout can finish synchronously. If the separate inbox append
// fails, retrying the original call must find its receipt in either ledger.
func TestAgentQueueLostReplyAfterRename(t *testing.T) {
	for _, op := range []string{"cancel_work", "cancel_batch", "replay_work", "replay_failed_batch", "claim_work", "wait_for_results"} {
		t.Run(op, func(t *testing.T) {
			f, pg := newAgentQueueFixture(t)
			batch := submitBatch(t, f, "job")
			thread, ledger := "producer", "agent_result_calls"
			args := map[string]any{}
			want := "cancelled"
			switch op {
			case "cancel_work":
				args["message_id"] = batch.MessageIDs[0]
			case "cancel_batch":
				args["batch_id"] = batch.BatchID
			case "replay_work", "replay_failed_batch":
				id := failAgentJob(t, f, "failed")
				want = "pending"
				if op == "replay_work" {
					args["message_id"], args["replay_generation"] = id, 0
				} else {
					args["batch_id"] = batch.BatchID
				}
			case "claim_work":
				thread, ledger, want = "worker", "agent_queue_calls", "dispatching"
				args["visibility_seconds"], args["wait_seconds"] = 120, 60
			case "wait_for_results":
				queueResult(t, f.call(t, "producer", "cancel_batch", "stop", map[string]string{
					"queue": "jobs", "batch_id": batch.BatchID,
				}), "cancelled")
				args["batch_id"], args["wait_seconds"] = batch.BatchID, 60
			}
			f.h.Inbox = pg
			token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
			if code != 201 {
				t.Fatal(code)
			}
			invoke := func(queue string) int {
				args["queue"] = queue
				inv := invocation(token, thread, "lost-reply", args)
				inv["operation"] = "gregale_" + op
				return f.invokeAs(t, inv, &f.caller)
			}
			f.sql(t, "ALTER TABLE managed_realtime_channel_messages ADD CONSTRAINT fail_append CHECK (false) NOT VALID")
			if n := invoke("jobs"); n != 500 {
				t.Fatalf("failed append: %d", n)
			}
			f.sql(t, "ALTER TABLE managed_realtime_channel_messages DROP CONSTRAINT fail_append")
			assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE state='"+want+"'", 1)
			receipt := "SELECT count(*) FROM " + ledger + " WHERE tool_call_id='lost-reply' AND receipt IS NOT NULL AND next_attempt_at IS NULL"
			assertInboxCount(t, f, receipt+" AND answered_at IS NULL", 1)
			renameAgentTestQueue(t, pg)
			if code := invoke("renamed"); code != 409 {
				t.Fatalf("changed arguments reused a receipt: %d", code)
			}
			if code := invoke("jobs"); code != 200 {
				t.Fatalf("retry after name reuse: %d", code)
			}
			f.sql(t, "UPDATE queue_bindings SET queue_name='unused' WHERE queue_name='jobs'")
			if code := invoke("jobs"); code != 200 {
				t.Fatalf("retry with old name absent: %d", code)
			}
			assertInboxCount(t, f, receipt+" AND answered_at IS NOT NULL", 1)
			assertInboxCount(t, f, "SELECT count(*) FROM managed_realtime_channel_messages", 1)
			if op == "replay_work" || op == "replay_failed_batch" {
				assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE replay_generation=1", 1)
			}
			if op == "claim_work" {
				assertInboxCount(t, f, "SELECT count(*) FROM invocations WHERE attempts=1 AND state='dispatching'", 1)
			}
		})
	}
}

func TestAgentQueueReadyAtWaiterLimit(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	f.parkQueue(t, "first-worker", "parked")
	batch := submitBatch(t, f, "ready now")
	for i := 1; i < api.AgentQueueMaxWaitersPerAccount; i++ {
		parkResults(t, f, batch.BatchID, fmt.Sprintf("watch-%d", i), "all")
	}
	const waiting = `SELECT (SELECT count(*) FROM agent_queue_calls WHERE next_attempt_at IS NOT NULL)
	    + (SELECT count(*) FROM agent_result_calls WHERE next_attempt_at IS NOT NULL)`
	assertInboxCount(t, f, waiting, api.AgentQueueMaxWaitersPerAccount)
	claimArgs := map[string]any{"queue": "jobs", "wait_seconds": 60}
	claim := queueResult(t, f.call(t, "worker", "claim_work", "take", claimArgs), "claimed")
	if claim.MessageID != batch.MessageIDs[0] {
		t.Fatal(claim)
	}
	// These calls really would park. Reject them without leaving provisional
	// calls behind, while allowing the first worker to keep its existing slot.
	resultArgs := map[string]any{"queue": "jobs", "batch_id": batch.BatchID, "wait_seconds": 60}
	if got := f.call(t, "other", "claim_work", "full-claim", claimArgs); !strings.Contains(got, "limit reached") {
		t.Fatal(got)
	}
	if got := f.call(t, "producer", "wait_for_results", "full-result", resultArgs); !strings.Contains(got, "limit reached") {
		t.Fatal(got)
	}
	assertInboxCount(t, f, "SELECT count(*) FROM agent_queue_calls WHERE tool_call_id='full-claim'", 0)
	assertInboxCount(t, f, "SELECT count(*) FROM agent_result_calls WHERE tool_call_id='full-result'", 0)
	f.wakeQueue(t, 0)
	queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]string{
		"queue": "jobs", "claim_id": claim.ClaimID,
	}), "completed")
	ready := queueResult(t, f.call(t, "producer", "wait_for_results", "ready", resultArgs), "ready")
	if len(ready.MessageIDs) != 1 || ready.MessageIDs[0] != claim.MessageID {
		t.Fatal(ready)
	}
	assertInboxCount(t, f, waiting, api.AgentQueueMaxWaitersPerAccount)
}
