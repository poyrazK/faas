package agents_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func failAgentJob(t *testing.T, f *eventFixture, key string) string {
	t.Helper()
	q := map[string]string{"queue": "jobs"}
	var id string
	for n, status := range []string{"pending", "dead_letter"} {
		tag := fmt.Sprintf("%s-%d", key, n)
		c := queueResult(t, f.call(t, "worker", "claim_work", "take-"+tag, q), "claimed")
		if n > 0 && c.MessageID != id || c.RetainUntilUnix == 0 {
			t.Fatal(c)
		}
		id = c.MessageID
		args := map[string]string{"queue": "jobs", "claim_id": c.ClaimID, "reason": []string{"upstream timeout", "upstream unavailable token=do-not-copy"}[n]}
		got := queueResult(t, f.call(t, "worker", "retry_work", "fail-"+tag, args), status)
		if got.RetainUntilUnix != 0 {
			t.Fatal(got)
		}
		if n == 0 {
			f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 day' WHERE id=$1`, id)
		}
	}
	return id
}

func checkRecoveryReceipt(t *testing.T, f *eventFixture, op, call string, args any, want string) {
	t.Helper()
	before := f.inbox.messages
	f.call(t, "producer", op, call, args)
	if len(f.inbox.messages) != len(before) {
		t.Fatal("retry appended a duplicate inbox result")
	}
	// Simulate a lost inbox delivery after the database commit.
	f.inbox.messages = nil
	if got := f.call(t, "producer", op, call, args); got != want {
		t.Fatalf("replayed receipt %s, want %s", got, want)
	}
	f.inbox.messages = before
}

func TestAgentRecoveryLifecycle(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	for _, name := range []string{"list_failed_work", "get_work_failure", "replay_work", "replay_failed_batch"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+name) {
			t.Fatal(name)
		}
	}
	post := queueResult(t, f.call(t, "producer", "enqueue", "send", map[string]any{"queue": "jobs", "payload": "private input"}), "queued")
	id := failAgentJob(t, f, "job")
	if post.MessageID != id || post.RetainUntilUnix <= time.Now().Unix() {
		t.Fatal(post)
	}
	q := map[string]string{"queue": "jobs"}
	list := queueResult(t, f.call(t, "producer", "list_failed_work", "list", q), "listed")
	if len(list.Failures) != 1 || !list.Failures[0].Replayable || list.Failures[0].MessageID != id || list.Failures[0].Attempts != 2 {
		t.Fatal(list)
	}
	ref := map[string]any{"queue": "jobs", "message_id": id}
	body := f.call(t, "producer", "get_work_failure", "show", ref)
	got := queueResult(t, body, "dead_letter")
	if len(got.History) != 2 || got.History[0].Reason != "upstream_unavailable" || got.History[1].Reason != "timeout" ||
		got.History[0].Attempt != 2 || got.History[1].Outcome != "retry" || strings.Contains(body, "do-not-copy") || strings.Contains(body, "private input") {
		t.Fatal(body)
	}
	for _, thread := range []string{"worker", "foreign"} {
		if other := queueResult(t, f.call(t, thread, "list_failed_work", "empty", q), "listed"); len(other.Failures) > 0 {
			t.Fatal(other)
		}
		if text := f.call(t, thread, "get_work_failure", "hidden", ref); !strings.Contains(text, "submitting thread") {
			t.Fatal(text)
		}
	}
	replay := map[string]any{"queue": "jobs", "message_id": id, "replay_generation": 0}
	if got := f.call(t, "foreign", "replay_work", "no", replay); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	first := f.call(t, "producer", "replay_work", "replay", replay)
	out := queueResult(t, first, "replayed")
	if out.MessageID != id || !slices.Equal(out.MessageIDs, []string{id}) {
		t.Fatal(out)
	}
	if got := queueResult(t, f.call(t, "producer", "list_failed_work", "clear", q), "listed"); len(got.Failures) > 0 {
		t.Fatal(got)
	}
	c := queueResult(t, f.call(t, "worker", "claim_work", "redeliver", q), "claimed")
	if c.MessageID != id || c.Attempt != 1 || string(c.Payload) != `"private input"` {
		t.Fatal(c)
	}
	queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "result": 42}), "completed")
	checkRecoveryReceipt(t, f, "replay_work", "replay", replay, first)
	if got := queueResult(t, f.call(t, "producer", "get_work_result", "read", ref), "completed"); string(got.Items[0].Result) != "42" {
		t.Fatal(got)
	}
	if got := f.call(t, "producer", "replay_work", "again", replay); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
}

func TestAgentRecoveryMixedBatch(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	b := submitBatch(t, f, 1, 2, 3, 4, 5, 6)
	q := map[string]string{"queue": "jobs"}
	done := queueResult(t, f.call(t, "w", "claim_work", "first", q), "claimed")
	queueResult(t, f.call(t, "w", "complete_work", "finish", map[string]any{"queue": "jobs", "claim_id": done.ClaimID, "result": "ok"}), "completed")
	dead := failAgentJob(t, f, "failure")
	live := queueResult(t, f.call(t, "w", "claim_work", "live", q), "claimed")
	remaining := slices.DeleteFunc(slices.Clone(b.MessageIDs), func(id string) bool { return id == done.MessageID || id == dead || id == live.MessageID })
	f.sql(t, `UPDATE invocations SET state='cancelled',completed_at=now() WHERE id=$1`, remaining[0])
	f.sql(t, `UPDATE invocations SET state='failed',last_error='invalid data',completed_at=now() WHERE id=$1`, remaining[1])
	ref := map[string]string{"queue": "jobs", "batch_id": b.BatchID}
	if other := f.call(t, "other", "replay_failed_batch", "theft", ref); !strings.Contains(other, "submitting thread") {
		t.Fatal(other)
	}
	list := queueResult(t, f.call(t, "producer", "list_failed_work", "batch-list", ref), "listed")
	if len(list.Failures) != 2 || list.Failures[0].BatchID != b.BatchID {
		t.Fatal(list)
	}
	body := f.call(t, "producer", "replay_failed_batch", "recover", ref)
	res := queueResult(t, body, "replayed")
	if len(res.MessageIDs) != 2 || !slices.Contains(res.MessageIDs, dead) || !slices.Contains(res.MessageIDs, remaining[1]) {
		t.Fatal(res)
	}
	got := queueResult(t, f.call(t, "producer", "get_batch", "progress", ref), "pending")
	if got.Summary.Completed != 1 || got.Summary.Cancelled != 1 || got.Summary.Pending != 3 || got.Summary.InFlight != 1 {
		t.Fatal(got)
	}
	f.sql(t, `UPDATE invocations SET state='dead_letter',completed_at=now() WHERE id=$1`, remaining[2])
	checkRecoveryReceipt(t, f, "replay_failed_batch", "recover", ref, body)
	next := queueResult(t, f.call(t, "producer", "replay_failed_batch", "recover-next", ref), "replayed")
	if !slices.Equal(next.MessageIDs, remaining[2:]) {
		t.Fatal(next)
	}
	queueResult(t, f.call(t, "producer", "replay_failed_batch", "empty", ref), "nothing_to_replay")
	queueResult(t, f.call(t, "w", "complete_work", "settle-live", map[string]string{"queue": "jobs", "claim_id": live.ClaimID}), "completed")
}

func TestAgentRecoveryLimitsAndHistory(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, "first")
	id := b.MessageIDs[0]
	var receipt string
	for generation := 0; generation <= api.AgentWorkMaxReplays; generation++ {
		if failAgentJob(t, f, fmt.Sprint(generation)) != id {
			t.Fatal("identity changed")
		}
		args := map[string]any{"queue": "jobs", "message_id": id, "replay_generation": generation}
		if generation == 1 {
			old := map[string]any{"queue": "jobs", "message_id": id, "replay_generation": 0}
			checkRecoveryReceipt(t, f, "replay_work", "replay0", old, receipt)
			if text := f.call(t, "producer", "replay_work", "stale", old); !strings.Contains(text, "replay unavailable") {
				t.Fatal(text)
			}
		}
		if generation == api.AgentWorkMaxReplays {
			if text := f.call(t, "producer", "replay_work", "over", args); !strings.Contains(text, "replay unavailable") {
				t.Fatal(text)
			}
			break
		}
		receipt = f.call(t, "producer", "replay_work", fmt.Sprint("replay", generation), args)
		queueResult(t, receipt, "replayed")
	}
	ref := map[string]any{"queue": "jobs", "message_id": id}
	info := queueResult(t, f.call(t, "producer", "get_work_failure", "history", ref), "dead_letter")
	if len(info.History) != api.AgentWorkFailurePageSize || info.NextBeforeAttemptID == 0 || info.Failures[0].Replayable || info.Failures[0].Blocked != "replay_limit" {
		t.Fatal(info)
	}
	ref["before_attempt_id"] = info.NextBeforeAttemptID
	old := queueResult(t, f.call(t, "producer", "get_work_failure", "earlier", ref), "dead_letter")
	if len(old.History) != 2 || old.History[0].ReplayGeneration != 0 || old.NextBeforeAttemptID != 0 {
		t.Fatal(old)
	}
	skipped := queueResult(t, f.call(t, "producer", "replay_failed_batch", "blocked", map[string]string{"queue": "jobs", "batch_id": b.BatchID}), "nothing_to_replay")
	if skipped.Skipped != 1 {
		t.Fatal(skipped)
	}
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", IssuedAt: f.now,
		Operation: state.AgentReplayFailedBatch, Queue: "jobs", CallID: "replay0", BatchID: b.BatchID}
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatal("reused call", err)
	}
	in.CallID = "changed"
	in.IssuerRevision = 12
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentWorkMissing) {
		t.Fatal("changed issuer", err)
	}
}

func TestAgentRecoveryConcurrentReplay(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, "retry")
	id := failAgentJob(t, f, "dispatch")
	generation := int64(0)
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", IssuedAt: f.now,
		Operation: state.AgentReplayWork, Queue: "jobs", CallID: "one", MessageIDs: []string{id}, ReplayGeneration: &generation}
	// An operator may already hold the ledger lock. Never replay from
	// the source row alone, or retain a receipt for a rejected request.
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err = tx.Exec(t.Context(), `SELECT id FROM dead_letter_events WHERE source='invocation' AND source_id=$1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	if _, err = s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentReplayUnavailable) {
		t.Fatal(err)
	}
	if err = tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	for _, call := range []string{"one", "two"} {
		req := in
		req.CallID = call
		go func() { _, err := s.AgentQueue(t.Context(), req); errs <- err }()
	}
	first, second := <-errs, <-errs
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, state.ErrAgentWorkMissing) {
		t.Fatal(first, second)
	}
	if got := queueResult(t, f.call(t, "producer", "get_batch", "status", map[string]string{"queue": "jobs", "batch_id": b.BatchID}), "pending"); got.Summary.Pending != 1 {
		t.Fatal(got)
	}
}

func TestAgentRecoveryMissingInputAndRevocation(t *testing.T) {
	f, src := newArtifactFixture(t)
	s := bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "replay-input", []byte("source"))
	job := queueResult(t, f.call(t, "worker", "enqueue", "enqueue", map[string]any{"queue": "jobs", "payload": true, "input_artifact_ids": []string{file}}), "queued")
	f.sql(t, `UPDATE invocations SET state='dead_letter',completed_at=now() WHERE id=$1`, job.MessageID)
	if msg := f.call(t, "worker", "delete_artifact", "remove", map[string]string{"artifact_id": file}); !strings.Contains(msg, "deleted") {
		t.Fatal(msg)
	}
	detail := queueResult(t, f.call(t, "worker", "get_work_failure", "check", map[string]string{"queue": "jobs", "message_id": job.MessageID}), "dead_letter")
	if len(detail.Failures) != 1 || detail.Failures[0].Blocked != "input_unavailable" || detail.Failures[0].Replayable {
		t.Fatal(detail)
	}
	generation := int64(0)
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "worker", IssuedAt: f.now, Operation: state.AgentReplayWork,
		Queue: "jobs", CallID: "replay", MessageIDs: []string{job.MessageID}, ReplayGeneration: &generation}
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentReplayUnavailable) {
		t.Fatal(err)
	}
	// Hard deletion cascades to the grant row. Missing inputs must still
	// block recovery after the file sweeper has run.
	f.sql(t, `DELETE FROM agent_artifacts WHERE id=$1`, file)
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentReplayUnavailable) {
		t.Fatal(err)
	}
	in.RevokedBefore = f.now.Add(time.Second)
	in.IssuedAt = f.now.Add(2 * time.Second)
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentWorkMissing) {
		t.Fatal(err)
	}
}

func TestAgentRecoveryPoolAndQueueBudgets(t *testing.T) {
	f, _ := poolFixture(t)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(1, 2)), "active")
	b := submitBatch(t, f, "retry")
	for i, status := range []string{"pending", "dead_letter"} {
		thread := tickPool(t, f, 1)[0]
		job := queueResult(t, poolWorkerCall(t, f, thread, "claim_work", "take", map[string]string{"queue": "jobs"}), "claimed")
		queueResult(t, poolWorkerCall(t, f, thread, "retry_work", "retry", map[string]string{"queue": "jobs", "claim_id": job.ClaimID}), status)
		if i == 0 {
			f.sql(t, `UPDATE invocations SET due_at=now()-interval '1 second' WHERE id=$1`, job.MessageID)
		}
	}
	ref := map[string]string{"queue": "jobs", "batch_id": b.BatchID}
	f.sql(t, `INSERT INTO agent_result_calls(account_id,endpoint_id,thread_id,tool_call_id,operation,issued_at,request_hash,routing)
		SELECT $1,$2,'quota-test',n::text,'cancel_batch',now(),sha256('hash'),'{}' FROM generate_series(1,$3::integer) n`,
		callbackAccount, eventEndpoint, api.AgentQueueCallsPerDay)
	if got := f.call(t, "producer", "replay_failed_batch", "limited", ref); !strings.Contains(got, "daily operation limit") {
		t.Fatal(got)
	}
	if got := queueResult(t, f.call(t, "producer", "list_failed_work", "check", ref), "listed"); len(got.Failures) != 1 {
		t.Fatal(got)
	}
	f.sql(t, `DELETE FROM agent_result_calls WHERE thread_id='quota-test'`)
	queueResult(t, f.call(t, "producer", "replay_failed_batch", "resume", ref), "replayed")
	tickPool(t, f, 0)
	stats := poolResult(t, f.call(t, "owner", "get_worker_pool", "pool", map[string]string{"pool_id": p.PoolID}), "exhausted")
	if stats.Started != 2 || stats.ActiveWorkers != 0 || stats.Pending != 1 {
		t.Fatal(stats)
	}
	queueResult(t, f.call(t, "producer", "get_batch", "read", ref), "pending")
}

func TestAgentRecoveryPagesAndValidation(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	items := make([]any, api.AgentWorkBatchSize)
	for i := range items {
		items[i] = i
	}
	b := submitBatch(t, f, items...)
	f.sql(t, `UPDATE invocations SET state='dead_letter',completed_at=now(),last_error='sensitive' WHERE app_id=$1 AND source='queue'`, eventApp)
	q := map[string]any{"queue": "jobs"}
	found := map[string]bool{}
	for n := 0; n < api.AgentWorkBatchSize; n++ {
		body := f.call(t, "producer", "list_failed_work", fmt.Sprint("list", n), q)
		page := queueResult(t, body, "listed")
		if len(page.Failures) == 0 || strings.Contains(body, "sensitive") {
			t.Fatal(body)
		}
		for _, item := range page.Failures {
			if !slices.Contains(b.MessageIDs, item.MessageID) || found[item.MessageID] {
				t.Fatal(item)
			}
			found[item.MessageID] = true
		}
		if page.NextBeforeMessageID == "" {
			break
		}
		q["before_message_id"] = page.NextBeforeMessageID
	}
	if len(found) != len(items) {
		t.Fatal(found)
	}
	for i, bad := range []struct {
		op   string
		args map[string]any
	}{
		{"list_failed_work", map[string]any{"before_message_id": "bad"}},
		{"get_work_failure", map[string]any{"message_id": b.MessageIDs[0], "before_attempt_id": 0}},
		{"replay_work", map[string]any{"message_id": b.MessageIDs[0]}},
		{"replay_work", map[string]any{"message_id": b.MessageIDs[0], "replay_generation": -1}},
		{"replay_failed_batch", map[string]any{"batch_id": b.BatchID, "message_id": b.MessageIDs[0]}},
	} {
		bad.args["queue"] = "jobs"
		if got := f.call(t, "producer", bad.op, fmt.Sprint("bad", i), bad.args); !strings.Contains(got, "invalid") {
			t.Fatal(got)
		}
	}
}
