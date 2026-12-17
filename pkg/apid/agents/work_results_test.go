package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func submitBatch(t *testing.T, f *eventFixture, items ...any) state.AgentQueueResult {
	t.Helper()
	args := map[string]any{"queue": "jobs", "items": items}
	first := f.call(t, "producer", "enqueue_batch", "post", args)
	b := queueResult(t, first, "queued")
	if b.BatchID == "" || len(b.MessageIDs) != len(items) || f.call(t, "producer", "enqueue_batch", "post", args) != first {
		t.Fatal(first)
	}
	return b
}

func TestAgentWorkBatch(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, "a", "b", "c")
	ref := map[string]string{"queue": "jobs", "batch_id": b.BatchID}
	for _, op := range []string{"get_batch", "cancel_batch", "wait_for_results"} {
		if msg := f.call(t, "other", op, op, ref); !strings.Contains(msg, "submitting thread") {
			t.Fatal(msg)
		}
	}
	q := map[string]string{"queue": "jobs"}
	first := queueResult(t, f.call(t, "worker", "claim_work", "first", q), "claimed")
	result := map[string]any{"queue": "jobs", "claim_id": first.ClaimID, "result": map[string]any{"count": json.Number("9007199254740993")}}
	done := f.call(t, "worker", "complete_work", "finish", result)
	queueResult(t, done, "completed")
	if strings.Contains(done, "900719925") || f.call(t, "worker", "complete_work", "finish", result) != done {
		t.Fatal(done)
	}
	second := queueResult(t, f.call(t, "worker", "claim_work", "second", q), "claimed")
	progress := queueResult(t, f.call(t, "producer", "get_batch", "progress", ref), "pending")
	if progress.Summary.Completed != 1 || progress.Summary.Pending != 1 || progress.Summary.InFlight != 1 || len(progress.Items) != 3 {
		t.Fatal(progress)
	}
	for i, item := range progress.Items {
		if item.MessageID != b.MessageIDs[i] || item.Position != i+1 {
			t.Fatal(item)
		}
	}
	cancel := f.call(t, "producer", "cancel_batch", "cancel", ref)
	out := queueResult(t, cancel, "cancelled")
	if out.Summary.Cancelled != 2 || out.Summary.Completed != 1 || f.call(t, "producer", "cancel_batch", "cancel", ref) != cancel {
		t.Fatal(cancel)
	}
	if msg := f.call(t, "worker", "complete_work", "late", map[string]string{"queue": "jobs", "claim_id": second.ClaimID}); !strings.Contains(msg, "expired") {
		t.Fatal(msg)
	}
	queueResult(t, f.call(t, "worker", "claim_work", "gone", q), "empty")
	final := queueResult(t, f.call(t, "producer", "get_batch", "final", ref), "ready")
	if final.Summary.Terminal != 3 || final.Summary.Cancelled != 2 {
		t.Fatal(final)
	}
	lookup := map[string]string{"queue": "jobs", "message_id": first.MessageID}
	if msg := f.call(t, "worker", "get_work_result", "private", lookup); !strings.Contains(msg, "submitting thread") {
		t.Fatal(msg)
	}
	item := queueResult(t, f.call(t, "producer", "get_work_result", "single", lookup), "completed")
	if len(item.Items) != 1 || string(item.Items[0].Result) != `{"count":9007199254740993}` || item.Items[0].FinishedAt == nil {
		t.Fatal(item)
	}
	if err := s.SweepAgentQueueCalls(t.Context(), time.Now().Add(49*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if msg := f.call(t, "producer", "get_work_result", "expired", lookup); !strings.Contains(msg, "submitting thread") {
		t.Fatal(msg)
	}
}

func TestAgentWorkArtifacts(t *testing.T) {
	f, sb := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	id := saveFile(t, f, sb, "file", []byte("report"))
	job := queueResult(t, f.call(t, "producer", "enqueue", "add", map[string]any{"queue": "jobs", "payload": true}), "queued")
	c := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	args := map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "artifact_ids": []string{eventApp}, "result": nil}
	if msg := f.call(t, "worker", "complete_work", "missing", args); !strings.Contains(msg, "live artifact") {
		t.Fatal(msg)
	}
	args["artifact_ids"] = []string{id}
	queueResult(t, f.call(t, "worker", "complete_work", "ok", args), "completed")
	lookup := map[string]string{"queue": "jobs", "message_id": job.MessageID}
	got := queueResult(t, f.call(t, "producer", "get_work_result", "read", lookup), "completed")
	queueFileRead(t, f, "producer", "no-grant", id, false)
	if len(got.Items) != 1 || len(got.Items[0].SharedArtifactIDs) != 0 || len(got.Items[0].ArtifactIDs) != 1 || got.Items[0].ArtifactIDs[0] != id || string(got.Items[0].Result) != "null" {
		t.Fatal(got)
	}
}

func parkResults(t *testing.T, f *eventFixture, batch, id, mode string) {
	t.Helper()
	token, _ := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "producer"})
	inv := invocation(token, "producer", id, map[string]any{"queue": "jobs", "batch_id": batch, "mode": mode, "wait_seconds": 120})
	inv["operation"] = "gregale_wait_for_results"
	before := len(f.inbox.messages)
	for range 2 {
		if code := f.invokeAs(t, inv, &f.caller); code != 200 || len(f.inbox.messages) != before {
			t.Fatalf("park %d %d", code, len(f.inbox.messages))
		}
	}
}

func wakeResults(t *testing.T, f *eventFixture, want int) {
	t.Helper()
	f.sql(t, `UPDATE agent_result_calls SET next_attempt_at=clock_timestamp()-interval '1 second' WHERE next_attempt_at IS NOT NULL`)
	f.wakeQueue(t, want)
}

func TestAgentWorkWait(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	b := submitBatch(t, f, "one", "two")
	parkResults(t, f, b.BatchID, "first-ready", "any")
	expectToolCallConflict(t, f, "producer", "queue_status", "first-ready", map[string]any{"queue": "jobs"})
	expectToolCallConflict(t, f, "producer", "wait_for_results", "first-ready", map[string]any{"queue": "jobs"})
	expectToolCallConflict(t, f, "producer", "wait_for_results", "first-ready", map[string]any{
		"queue": "jobs", "batch_id": b.BatchID, "mode": "all", "wait_seconds": 120,
	})
	parkResults(t, f, b.BatchID, "all-ready", "all")
	wakeResults(t, f, 0)
	q := map[string]string{"queue": "jobs"}
	first := queueResult(t, f.call(t, "worker", "claim_work", "first", q), "claimed")
	queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]any{"queue": "jobs", "claim_id": first.ClaimID, "result": "private"}), "completed")
	wakeResults(t, f, 1)
	msg := f.inbox.messages[len(f.inbox.messages)-1]
	ready := queueResult(t, resultText(t, msg), "ready")
	if msg.Metadata["thread_id"] != "producer" || len(ready.MessageIDs) != 1 || ready.MessageIDs[0] != first.MessageID || len(ready.Items) != 0 {
		t.Fatal(ready)
	}
	n := len(f.inbox.messages)
	f.sql(t, `UPDATE agent_result_calls SET next_attempt_at=clock_timestamp() WHERE tool_call_id='first-ready'`)
	wakeResults(t, f, 1)
	if len(f.inbox.messages) != n {
		t.Fatal("duplicate wake")
	}
	ids := map[string]any{"queue": "jobs", "message_ids": b.MessageIDs}
	queueResult(t, f.call(t, "producer", "wait_for_results", "check", ids), "timeout")
	ids["mode"] = "any"
	queueResult(t, f.call(t, "producer", "wait_for_results", "check-any", ids), "ready")
	queueResult(t, f.call(t, "producer", "cancel_batch", "cancel", map[string]string{"queue": "jobs", "batch_id": b.BatchID}), "cancelled")
	wakeResults(t, f, 1)
	all := queueResult(t, resultText(t, f.inbox.messages[len(f.inbox.messages)-1]), "ready")
	if all.Summary.Cancelled != 1 || all.Summary.Completed != 1 || len(all.MessageIDs) != 2 {
		t.Fatal(all)
	}
	wakeResults(t, f, 0)
}

func TestAgentWorkTimeout(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	b := submitBatch(t, f, 1)
	parkResults(t, f, b.BatchID, "deadline", "all")
	f.sql(t, `UPDATE agent_result_calls SET wait_until=clock_timestamp()-interval '1 second' WHERE tool_call_id='deadline'`)
	wakeResults(t, f, 1)
	queueResult(t, resultText(t, f.inbox.messages[len(f.inbox.messages)-1]), "timeout")
	parkResults(t, f, b.BatchID, "revoked", "any")
	if code := f.revokeAs(t, f.caller, eventEndpoint, "producer"); code >= 300 {
		t.Fatal(code)
	}
	wakeResults(t, f, 0)
}

func TestAgentWorkPages(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	b := submitBatch(t, f, 1, 2, 3, 4)
	for i := range b.MessageIDs {
		c := queueResult(t, f.call(t, "worker", "claim_work", fmt.Sprint("claim", i), map[string]string{"queue": "jobs"}), "claimed")
		args := map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "result": strings.Repeat("x", 1000)}
		queueResult(t, f.call(t, "worker", "complete_work", fmt.Sprint("done", i), args), "completed")
	}
	seen := 0
	for {
		args := map[string]any{"queue": "jobs", "batch_id": b.BatchID, "after": seen}
		page := queueResult(t, f.call(t, "producer", "get_batch", fmt.Sprint("page", seen), args), "ready")
		if len(page.Items) == 0 || len(page.Items) >= 4 || page.Summary.Completed != 4 {
			t.Fatal("page", page.Summary)
		}
		for _, item := range page.Items {
			if item.MessageID != b.MessageIDs[seen] || len(item.Result) != 1002 {
				t.Fatal(item)
			}
			seen++
		}
		if page.NextAfter == 0 {
			break
		}
		if page.NextAfter != seen {
			t.Fatal(page.NextAfter)
		}
	}
	if seen != 4 {
		t.Fatal(seen)
	}
}

func TestAgentWorkAtomic(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	bad := map[string]any{"queue": "jobs", "items": []any{1, json.Number("1e1500")}}
	if msg := f.call(t, "producer", "enqueue_batch", "bad", bad); !strings.Contains(msg, "exceeds") {
		t.Fatal(msg)
	}
	queueResult(t, f.call(t, "worker", "claim_work", "empty", map[string]string{"queue": "jobs"}), "empty")
	b := submitBatch(t, f, make([]any, api.AgentWorkBatchSize)...)
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", IssuedAt: f.now,
		Operation: state.AgentWaitForResults, Queue: "jobs", CallID: "collide", BatchID: b.BatchID}
	ctx := context.Background()
	in.Payload = json.RawMessage(`{"private":"must not be stored"}`)
	if _, err := s.AgentQueue(ctx, in); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("wait routing with private content: %v", err)
	}
	in.Payload = nil
	if _, err := s.AgentQueue(ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Payload = json.RawMessage("null")
	if _, err := s.AgentQueue(ctx, in); err != nil {
		t.Fatalf("replay of serialized wait: %v", err)
	}
	in.Payload = nil
	in.Operation = state.AgentCancelBatch
	if _, err := s.AgentQueue(ctx, in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatal(err)
	}
	in.Operation, in.BatchID, in.Payload = state.AgentEnqueue, "", json.RawMessage("1")
	if _, err := s.AgentQueue(ctx, in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatal(err)
	}
	ids := map[string]any{"queue": "jobs", "message_ids": []string{b.MessageIDs[0], eventApp}}
	if msg := f.call(t, "producer", "wait_for_results", "partial", ids); !strings.Contains(msg, "submitting thread") {
		t.Fatal(msg)
	}
	for i, args := range []map[string]any{
		{"queue": "jobs", "message_ids": b.MessageIDs, "batch_id": b.BatchID},
		{"queue": "jobs", "message_ids": []string{eventApp, eventApp}},
		{"queue": "jobs", "batch_id": b.BatchID, "mode": "some"},
		{"queue": "jobs", "batch_id": b.BatchID, "wait_seconds": 3601},
	} {
		if msg := f.call(t, "producer", "wait_for_results", fmt.Sprint("bad", i), args); !strings.Contains(msg, "invalid") {
			t.Fatal(msg)
		}
	}
}
