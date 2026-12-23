package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func checkpointArgs(claim string, version int64) map[string]any {
	return map[string]any{"queue": "jobs", "claim_id": claim, "if_version": version,
		"completed": 847, "total": 1000, "checkpoint": map[string]any{"cursor": "private-848"}}
}

func checkJobCheckpointCount(t *testing.T, f *eventFixture, id string, want int) {
	t.Helper()
	var got int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_work_checkpoints WHERE message_id=$1`, id).Scan(&got); err != nil || got != want {
		t.Fatalf("checkpoint rows %d, want %d, err %v", got, want, err)
	}
}

func TestAgentCheckpointLifecycle(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	for _, op := range []string{"checkpoint_work", "get_work_checkpoint", "get_work_progress", "clear_work_checkpoint"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+op) {
			t.Fatal(op)
		}
	}
	b := submitBatch(t, f, "private-input")
	job := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	claim := map[string]string{"queue": "jobs", "claim_id": job.ClaimID}
	ref := map[string]string{"queue": "jobs", "message_id": b.MessageIDs[0]}
	empty := queueResult(t, f.call(t, "worker", "get_work_checkpoint", "empty", claim), "empty")
	if empty.Progress == nil || empty.Progress.Version != 0 || empty.Checkpoint != nil {
		t.Fatal(empty)
	}
	args := checkpointArgs(job.ClaimID, 0)
	body := f.call(t, "worker", "checkpoint_work", "save", args)
	saved := queueResult(t, body, "checkpointed")
	if saved.Progress == nil || saved.Progress.Version != 1 || saved.Progress.UpdatedAt == nil || saved.MessageID != job.MessageID || strings.Contains(body, "private") {
		t.Fatal(body)
	}
	if f.call(t, "worker", "checkpoint_work", "save", args) != body {
		t.Fatal("lost save receipt")
	}
	producer := f.call(t, "producer", "get_work_progress", "progress", ref)
	report := queueResult(t, producer, "dispatching")
	if report.Progress == nil || report.Progress.Completed != 847 || report.Progress.Total != 1000 || report.Attempt != 1 ||
		report.Progress.UpdatedAt == nil || !report.Progress.UpdatedAt.Equal(*saved.Progress.UpdatedAt) ||
		strings.Contains(producer, "private") || strings.Contains(producer, job.ClaimID) {
		t.Fatal(producer)
	}
	for _, thread := range []string{"worker", "other"} {
		if got := f.call(t, thread, "get_work_progress", "foreign", ref); !strings.Contains(got, "submitting thread") {
			t.Fatal(got)
		}
	}
	if got := f.call(t, "producer", "get_work_checkpoint", "steal", claim); !strings.Contains(got, "different thread") {
		t.Fatal(got)
	}
	if got := f.call(t, "other", "checkpoint_work", "overwrite", args); !strings.Contains(got, "different thread") {
		t.Fatal(got)
	}
	if got := f.call(t, "worker", "checkpoint_work", "stale", args); !strings.Contains(got, "checkpoint changed") {
		t.Fatal(got)
	}
	restored := queueResult(t, f.call(t, "worker", "get_work_checkpoint", "read", claim), "restored")
	if restored.Progress.Version != 1 || string(restored.Checkpoint) != `{"cursor":"private-848"}` {
		t.Fatal(restored)
	}
	f.checkSealed(t, "SELECT state_data FROM agent_work_checkpoints WHERE state_data IS NOT NULL", "checkpoint")
	var leaked bool
	if err := f.pool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM agent_queue_calls WHERE operation='checkpoint_work'
		AND (position('private-848'::bytea IN routing)>0 OR position('private-848'::bytea IN receipt)>0))`).Scan(&leaked); err != nil || leaked {
		t.Fatal("checkpoint in call ledger", err)
	}
	clear := map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "if_version": 0}
	if got := f.call(t, "worker", "clear_work_checkpoint", "bad-clear", clear); !strings.Contains(got, "checkpoint changed") {
		t.Fatal(got)
	}
	clear["if_version"] = 1
	cleared := queueResult(t, f.call(t, "worker", "clear_work_checkpoint", "clear", clear), "cleared")
	if cleared.Progress.Version != 2 || cleared.Progress.Total != 0 {
		t.Fatal(cleared)
	}
	// Recover a lost save acknowledgement after a later clear. The original
	// receipt must not bring back an obsolete checkpoint.
	f.inbox.messages = nil
	if got := f.call(t, "worker", "checkpoint_work", "save", args); got != body {
		t.Fatal(got)
	}
	if got := f.call(t, "worker", "checkpoint_work", "delayed", args); !strings.Contains(got, "checkpoint changed") {
		t.Fatal(got)
	}
	after := queueResult(t, f.call(t, "worker", "get_work_checkpoint", "after", claim), "empty")
	if after.Progress.Version != 2 || after.Checkpoint != nil {
		t.Fatal(after)
	}
	expectToolCallConflict(t, f, "worker", "checkpoint_work", "save", checkpointArgs(job.ClaimID, 2))
	queueResult(t, f.call(t, "worker", "checkpoint_work", "new", checkpointArgs(job.ClaimID, 2)), "checkpointed")
	queueResult(t, f.call(t, "worker", "complete_work", "finish", claim), "completed")
	checkJobCheckpointCount(t, f, job.MessageID, 0)
	if got := f.call(t, "worker", "get_work_checkpoint", "late", claim); !strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	queueResult(t, f.call(t, "producer", "get_work_progress", "done", ref), "completed")
}

func TestAgentCheckpointPoolLeaseLossAndReplay(t *testing.T) {
	f, s := poolFixture(t)
	poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(1, 3)), "active")
	b := submitBatch(t, f, "data")
	id := b.MessageIDs[0]
	next := func() (string, string) {
		t.Helper()
		worker := tickPool(t, f, 1)[0]
		body := poolWorkerCall(t, f, worker, "claim_work", "claim", map[string]string{"queue": "jobs"})
		job := queueResult(t, body, "claimed")
		if strings.Contains(body, "private-848") || job.MessageID != id {
			t.Fatal(body)
		}
		return worker, job.ClaimID
	}
	first, claim := next()
	queueResult(t, poolWorkerCall(t, f, first, "checkpoint_work", "save", checkpointArgs(claim, 0)), "checkpointed")
	f.sql(t, `UPDATE invocations SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, id)
	if got := poolWorkerCall(t, f, first, "get_work_checkpoint", "stale", map[string]string{"queue": "jobs", "claim_id": claim}); !strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	if _, err := s.RequeueExpiredInvocations(t.Context(), time.Now().UTC(), 10); err != nil {
		t.Fatal(err)
	}
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 hour' WHERE id=$1`, id)
	for attempt := 2; attempt <= 3; attempt++ {
		worker, current := next()
		if worker == first || current == claim {
			t.Fatal("worker reused")
		}
		ref := map[string]string{"queue": "jobs", "claim_id": current}
		got := queueResult(t, poolWorkerCall(t, f, worker, "get_work_checkpoint", "load", ref), "restored")
		if got.Progress.Version != 1 || got.Progress.Completed != 847 || string(got.Checkpoint) != `{"cursor":"private-848"}` {
			t.Fatal(got)
		}
		if attempt == 2 {
			if text := poolWorkerCall(t, f, first, "checkpoint_work", "late", checkpointArgs(claim, 1)); !strings.Contains(text, "expired") {
				t.Fatal(text)
			}
			queueResult(t, poolWorkerCall(t, f, worker, "retry_work", "fail", ref), "dead_letter")
			queueResult(t, f.call(t, "producer", "replay_work", "replay", map[string]any{"queue": "jobs", "message_id": id, "replay_generation": 0}), "replayed")
		} else {
			queueResult(t, poolWorkerCall(t, f, worker, "complete_work", "done", ref), "completed")
		}
	}
	checkJobCheckpointCount(t, f, id, 0)
}

func TestAgentCheckpointRaceAndCancellation(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, "one")
	job := queueResult(t, f.call(t, "worker", "claim_work", "take", map[string]string{"queue": "jobs"}), "claimed")
	version := int64(0)
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "worker", IssuedAt: f.now,
		Operation: state.AgentCheckpointWork, Queue: "jobs", ClaimID: job.ClaimID, IfVersion: &version, Completed: 1, Total: 5, Checkpoint: json.RawMessage(`{"next":2}`)}
	errs := make(chan error, 2)
	for _, call := range []string{"one", "two"} {
		req := in
		req.CallID = call
		go func() { _, err := s.AgentQueue(t.Context(), req); errs <- err }()
	}
	a, c := <-errs, <-errs
	if a != nil {
		a, c = c, a
	}
	if a != nil || !errors.Is(c, state.ErrAgentCheckpointConflict) {
		t.Fatal(a, c)
	}
	checkJobCheckpointCount(t, f, job.MessageID, 1)
	in.CallID = "revoked"
	in.IssuedAt = f.now.Add(2 * time.Second)
	in.RevokedBefore = f.now.Add(time.Second)
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentQueueStale) {
		t.Fatal(err)
	}
	in.RevokedBefore = time.Time{}
	in.IssuerRevision = 7
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentQueueStale) {
		t.Fatal(err)
	}
	f.call(t, "producer", "cancel_batch", "cancel", map[string]string{"queue": "jobs", "batch_id": b.BatchID})
	checkJobCheckpointCount(t, f, job.MessageID, 0)
}

func TestAgentCheckpointValidationAndExpiry(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	submitBatch(t, f, "test")
	job := queueResult(t, f.call(t, "worker", "claim_work", "take", map[string]string{"queue": "jobs"}), "claimed")
	for n, bad := range []struct {
		key   string
		value any
	}{
		{"if_version", nil}, {"if_version", -1}, {"completed", -1}, {"total", 846}, {"completed", 1.5}, {"total", 0}, {"checkpoint", false},
		{"checkpoint", []string{"not an object"}}, {"checkpoint", map[string]string{"x": strings.Repeat("a", api.AgentWorkCheckpointBytes)}},
		{"message_id", job.MessageID}, {"claim_id", "invalid"},
	} {
		args := checkpointArgs(job.ClaimID, 0)
		if bad.value == nil {
			delete(args, bad.key)
		} else {
			args[bad.key] = bad.value
		}
		if got := f.call(t, "worker", "checkpoint_work", fmt.Sprint("bad", n), args); !strings.Contains(got, "invalid") {
			t.Fatal(n, got)
		}
	}
	args := checkpointArgs(job.ClaimID, 0)
	args["checkpoint"] = map[string]string{"x": strings.Repeat("a", api.AgentWorkCheckpointBytes-len(`{"x":""}`))}
	queueResult(t, f.call(t, "worker", "checkpoint_work", "max", args), "checkpointed")
	q := map[string]string{"queue": "jobs", "claim_id": job.ClaimID}
	point := queueResult(t, f.call(t, "worker", "get_work_checkpoint", "size", q), "restored")
	if len(point.Checkpoint) != api.AgentWorkCheckpointBytes {
		t.Fatal(len(point.Checkpoint))
	}
	f.sql(t, `UPDATE agent_queue_calls SET created_at=clock_timestamp()-interval '49 hours' WHERE operation='enqueue'`)
	if got := f.call(t, "worker", "get_work_checkpoint", "expired", q); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	if got := f.call(t, "producer", "get_work_progress", "old", map[string]string{"queue": "jobs", "message_id": job.MessageID}); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	if err := s.SweepAgentQueueCalls(t.Context(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	checkJobCheckpointCount(t, f, job.MessageID, 0)
}
