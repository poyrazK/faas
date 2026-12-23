package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func dependentJob(t *testing.T, f *eventFixture, call string, parents ...string) string {
	t.Helper()
	args := map[string]any{"queue": "jobs", "depends_on": parents, "payload": call}
	body := f.call(t, "producer", "enqueue_after", call, args)
	out := queueResult(t, body, "queued")
	if out.MessageID == "" || out.RetainUntilUnix == 0 || f.call(t, "producer", "enqueue_after", call, args) != body {
		t.Fatal(body)
	}
	return out.MessageID
}

func TestAgentDependenciesFanInAndChain(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	for _, op := range []string{"enqueue_after", "get_work_dependencies", "get_dependency_results", "cancel_work"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+op) {
			t.Fatal(op)
		}
	}
	b := submitBatch(t, f, "a", "b", "c", "d")
	parents := slices.Clone(b.MessageIDs)
	slices.Reverse(parents)
	child := dependentJob(t, f, "analyze", parents...)
	last := dependentJob(t, f, "publish", child)
	ref := map[string]string{"queue": "jobs", "message_id": child}
	info := queueResult(t, f.call(t, "producer", "get_work_dependencies", "blocked", ref), "blocked")
	if len(info.Dependencies) != 4 || info.Dependencies[0].MessageID != parents[0] {
		t.Fatal(info)
	}
	wait := queueResult(t, f.call(t, "producer", "wait_for_results", "wait", map[string]any{"queue": "jobs", "message_ids": []string{child, last}}), "timeout")
	if wait.Summary.Blocked != 2 || wait.Summary.Pending != 2 || wait.Summary.Terminal != 0 {
		t.Fatal(wait)
	}
	q := map[string]string{"queue": "jobs"}
	for n := range parents {
		key := fmt.Sprint(n)
		job := queueResult(t, f.call(t, "worker", "claim_work", "claim"+key, q), "claimed")
		if !slices.Contains(parents, job.MessageID) {
			t.Fatal("leased dependent too soon", job)
		}
		done := map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "result": job.MessageID + strings.Repeat("x", 890)}
		queueResult(t, f.call(t, "worker", "complete_work", "done"+key, done), "completed")
		want := "blocked"
		if n == len(parents)-1 {
			want = "pending"
		}
		step := queueResult(t, f.call(t, "producer", "get_work_dependencies", "read"+key, ref), want)
		for _, p := range step.Dependencies {
			if p.Result != nil {
				t.Fatal("inspection exposed a result")
			}
		}
	}
	job := queueResult(t, f.call(t, "worker", "claim_work", "analyze", q), "claimed")
	if job.MessageID != child || job.Attempt != 1 || string(job.Payload) != `"analyze"` {
		t.Fatal(job)
	}
	args := map[string]any{"queue": "jobs", "claim_id": job.ClaimID}
	if text := f.call(t, "other", "get_dependency_results", "steal", args); !strings.Contains(text, "different thread") {
		t.Fatal(text)
	}
	var got []string
	for i := 0; i < len(parents); i++ {
		page := queueResult(t, f.call(t, "worker", "get_dependency_results", fmt.Sprint("fetch", i), args), "dispatching")
		if i == 0 && page.NextAfter == 0 {
			t.Fatal("expected pagination")
		}
		for _, p := range page.Dependencies {
			var value string
			if json.Unmarshal(p.Result, &value) != nil || value != p.MessageID+strings.Repeat("x", 890) || p.Position != len(got)+1 || len(p.ArtifactIDs) != 0 {
				t.Fatal(p)
			}
			got = append(got, p.MessageID)
		}
		if page.NextAfter == 0 {
			break
		}
		args["after"] = page.NextAfter
	}
	if !slices.Equal(got, parents) {
		t.Fatal(got, parents)
	}
	queueResult(t, f.call(t, "worker", "complete_work", "analyzed", map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "result": 42}), "completed")
	if text := f.call(t, "worker", "get_dependency_results", "late", args); !strings.Contains(text, "expired") {
		t.Fatal(text)
	}
	final := queueResult(t, f.call(t, "reporter", "claim_work", "claim", q), "claimed")
	if final.MessageID != last {
		t.Fatal(final)
	}
	page := queueResult(t, f.call(t, "reporter", "get_dependency_results", "get", map[string]string{"queue": "jobs", "claim_id": final.ClaimID}), "dispatching")
	if len(page.Dependencies) != 1 || string(page.Dependencies[0].Result) != "42" || page.Dependencies[0].MessageID != child {
		t.Fatal(page)
	}
	queueResult(t, f.call(t, "reporter", "complete_work", "finish", map[string]string{"queue": "jobs", "claim_id": final.ClaimID}), "completed")
	queueResult(t, f.call(t, "reporter", "claim_work", "no-duplicates", q), "empty")
}

func TestAgentDependenciesReplayAndPools(t *testing.T) {
	f, _ := poolFixture(t)
	b := submitBatch(t, f, "research")
	id := b.MessageIDs[0]
	child := dependentJob(t, f, "report", id)
	if failAgentJob(t, f, "upstream") != id {
		t.Fatal("wrong parent")
	}
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(1, 2)), "active")
	tickPool(t, f, 0)
	ref := map[string]string{"queue": "jobs", "message_id": child}
	info := queueResult(t, f.call(t, "producer", "get_work_dependencies", "blocked", ref), "blocked")
	if len(info.Dependencies) != 1 || info.Dependencies[0].Status != "dead_letter" {
		t.Fatal(info)
	}
	queueResult(t, f.call(t, "producer", "replay_work", "resume", map[string]any{"queue": "jobs", "message_id": id, "replay_generation": 0}), "replayed")
	q := map[string]string{"queue": "jobs"}
	for n, want := range []string{id, child} {
		thread := tickPool(t, f, 1)[0]
		job := queueResult(t, poolWorkerCall(t, f, thread, "claim_work", "claim", q), "claimed")
		if job.MessageID != want || job.Attempt != 1 {
			t.Fatal(job)
		}
		if n == 1 {
			got := queueResult(t, poolWorkerCall(t, f, thread, "get_dependency_results", "inputs", map[string]string{"queue": "jobs", "claim_id": job.ClaimID}), "dispatching")
			if len(got.Dependencies) != 1 || string(got.Dependencies[0].Result) != "0" {
				t.Fatal(got)
			}
		}
		queueResult(t, poolWorkerCall(t, f, thread, "complete_work", "finish", map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "result": n}), "completed")
	}
	stats := poolResult(t, f.call(t, "owner", "get_worker_pool", "stats", map[string]string{"pool_id": p.PoolID}), "exhausted")
	if stats.Started != 2 || stats.Completed != 2 {
		t.Fatal(stats)
	}
}

func TestAgentDependenciesNativeConcurrency(t *testing.T) {
	f, s := poolFixture(t)
	b := submitBatch(t, f, 1, 2)
	child := dependentJob(t, f, "join", b.MessageIDs...)
	// Even a changed due time must not allow a native lease to bypass the hold.
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 hour' WHERE id=$1`, child)
	req := state.QueueLeaseRequest{AccountID: callbackAccount, AppID: eventApp, QueueName: "jobs", MaxMessages: 3, VisibilitySeconds: 120}
	leases, err := s.LeaseQueueMessages(t.Context(), req)
	if err != nil || len(leases) != 2 {
		t.Fatal(len(leases), err)
	}
	results := make(chan error, 2)
	for _, l := range leases {
		if l.Invocation.ID == child {
			t.Fatal("premature lease")
		}
		go func() {
			result, e := s.AckQueueLeases(t.Context(), callbackAccount, eventApp, "jobs", []string{l.Receipt})
			if e == nil && len(result.Succeeded) != 1 {
				e = fmt.Errorf("ack failed: %v", result.Failed)
			}
			results <- e
		}()
	}
	for range leases {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	other := dependentJob(t, f, "post-completion", b.MessageIDs...)
	leases, err = s.LeaseQueueMessages(t.Context(), req)
	if err != nil || len(leases) != 2 || leases[0].Invocation.ID != child || leases[1].Invocation.ID != other {
		t.Fatal(leases, err)
	}
}

func TestAgentDependenciesCancelAndIsolation(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, 1, 2)
	child := dependentJob(t, f, "child", b.MessageIDs...)
	ref := map[string]string{"queue": "jobs", "message_id": child}
	for _, op := range []string{"get_work_dependencies", "cancel_work"} {
		if got := f.call(t, "other", op, op, ref); !strings.Contains(got, "submitting thread") {
			t.Fatal(got)
		}
	}
	if got := f.call(t, "other", "enqueue_after", "theft", map[string]any{"queue": "jobs", "payload": 1, "depends_on": b.MessageIDs}); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	cancelled := f.call(t, "producer", "cancel_work", "stop", ref)
	queueResult(t, cancelled, "cancelled")
	if got := f.call(t, "producer", "cancel_work", "stop", ref); got != cancelled {
		t.Fatal(got)
	}
	queueResult(t, f.call(t, "producer", "cancel_work", "again", ref), "unchanged")
	q := map[string]string{"queue": "jobs"}
	first := queueResult(t, f.call(t, "worker", "claim_work", "take", q), "claimed")
	queueResult(t, f.call(t, "producer", "cancel_work", "one", map[string]string{"queue": "jobs", "message_id": first.MessageID}), "cancelled")
	if text := f.call(t, "worker", "complete_work", "invalidated", map[string]string{"queue": "jobs", "claim_id": first.ClaimID}); !strings.Contains(text, "expired") {
		t.Fatal(text)
	}
	next := queueResult(t, f.call(t, "worker", "claim_work", "take2", q), "claimed")
	if next.MessageID == first.MessageID || next.MessageID == child {
		t.Fatal(next)
	}
	queueResult(t, f.call(t, "worker", "complete_work", "ok", map[string]string{"queue": "jobs", "claim_id": next.ClaimID}), "completed")
	queueResult(t, f.call(t, "producer", "cancel_work", "keep", map[string]string{"queue": "jobs", "message_id": next.MessageID}), "unchanged")
	batch := queueResult(t, f.call(t, "producer", "get_batch", "check", map[string]string{"queue": "jobs", "batch_id": b.BatchID}), "ready")
	if batch.Summary.Completed != 1 || batch.Summary.Cancelled != 1 {
		t.Fatal(batch)
	}
	queueResult(t, f.call(t, "worker", "claim_work", "end", q), "empty")
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", IssuedAt: f.now,
		Operation: state.AgentGetWorkDependencies, Queue: "jobs", CallID: "changed", MessageIDs: []string{child}, IssuerRevision: 1}
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrAgentWorkMissing) {
		t.Fatal(err)
	}
}

func TestAgentDependenciesBudgetsAndDuplicateCalls(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	b := submitBatch(t, f, "one", "two")
	in := state.AgentQueueRequest{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "producer", IssuedAt: f.now,
		Operation: state.AgentEnqueueAfter, Queue: "jobs", CallID: "dependent", MessageIDs: b.MessageIDs, Payload: json.RawMessage(`"join"`)}
	type response struct {
		out state.AgentQueueResult
		err error
	}
	results := make(chan response, 2)
	for range 2 {
		go func() {
			out, err := s.AgentQueue(t.Context(), in)
			results <- response{out, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.out.MessageID == "" || first.out.MessageID != second.out.MessageID {
		t.Fatal(first, second)
	}
	changed := in
	changed.MessageIDs = b.MessageIDs[:1]
	if _, err := s.AgentQueue(t.Context(), changed); !errors.Is(err, state.ErrAgentQueueCall) {
		t.Fatal("changed prerequisites reused a receipt", err)
	}
	f.sql(t, `INSERT INTO agent_result_calls(account_id,endpoint_id,thread_id,tool_call_id,operation,issued_at,request_hash,routing)
		SELECT $1,$2,'quota-test',n::text,'cancel_work',now(),sha256('hash'),'{}' FROM generate_series(1,$3::integer) n`,
		callbackAccount, eventEndpoint, api.AgentQueueCallsPerDay)
	if replay, err := s.AgentQueue(t.Context(), in); err != nil || replay.MessageID != first.out.MessageID {
		t.Fatal("lost receipt at quota", replay, err)
	}
	in.CallID = "over-limit"
	if _, err := s.AgentQueue(t.Context(), in); !errors.Is(err, state.ErrQuotaExceeded) {
		t.Fatal(err)
	}
	counts := queueResult(t, f.call(t, "producer", "queue_status", "counts", map[string]string{"queue": "jobs"}), "active").Counts
	if counts == nil || counts.Pending != 3 || counts.Delayed != 1 || counts.InFlight != 0 {
		t.Fatal(counts)
	}
}

func TestAgentDependenciesCancelledSlot(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	parent := submitBatch(t, f, "parent").MessageIDs[0]
	var child string
	for i := 0; i < api.AgentWorkMaxDependents; i++ {
		id := fmt.Sprintf("dependent-%d", i)
		job := queueResult(t, f.call(t, "producer", "enqueue_after", id, map[string]any{"queue": "jobs", "depends_on": []string{parent}, "payload": id}), "queued")
		child = job.MessageID
	}
	assertFull := func(id string) {
		t.Helper()
		got := f.call(t, "producer", "enqueue_after", id, map[string]any{"queue": "jobs", "depends_on": []string{parent}, "payload": id})
		if !strings.Contains(got, "limit reached") {
			t.Fatal(got)
		}
	}
	assertFull("overflow")
	grandchild := dependentJob(t, f, "grandchild", child)
	ref := map[string]string{"queue": "jobs", "message_id": child}
	queueResult(t, f.call(t, "producer", "cancel_work", "cancel", ref), "cancelled")
	info := queueResult(t, f.call(t, "producer", "get_work_dependencies", "history", ref), "cancelled")
	if len(info.Dependencies) != 1 || info.Dependencies[0].MessageID != parent {
		t.Fatal(info)
	}
	queueResult(t, f.call(t, "producer", "get_work_result", "read-grandchild", map[string]string{"queue": "jobs", "message_id": grandchild}), "blocked")
	var n int
	if err := f.pool.QueryRow(t.Context(), "SELECT count(*) FROM agent_work_dependencies WHERE remaining_ids @> ARRAY[$1::uuid]", parent).Scan(&n); err != nil || n != api.AgentWorkMaxDependents-1 {
		t.Fatalf("remaining children: %d, err %v", n, err)
	}
	// A cancelled child left by an older writer must also free its slot.
	f.sql(t, "UPDATE agent_work_dependencies SET remaining_ids=prerequisite_ids WHERE message_id=$1", child)
	dependentJob(t, f, "replacement", parent)
	assertFull("overflow-again")
}

func TestAgentDependenciesBoundsAndExpiry(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	parent := submitBatch(t, f, 1).MessageIDs[0]
	for i, ids := range [][]string{nil, {}, {"fake"}, {parent, parent}, make([]string, api.AgentWorkMaxDependencies+1)} {
		if msg := f.call(t, "producer", "enqueue_after", fmt.Sprint("bad", i), map[string]any{"queue": "jobs", "depends_on": ids, "payload": 1}); !strings.Contains(msg, "invalid") {
			t.Fatal(i, msg)
		}
	}
	// No forward reference or client-selected child identity.
	if got := f.call(t, "producer", "enqueue_after", "cycle", map[string]any{"queue": "jobs", "message_id": parent, "depends_on": []string{parent}, "payload": 1}); !strings.Contains(got, "invalid") {
		t.Fatal(got)
	}
	if got := f.call(t, "producer", "enqueue_after", "missing", map[string]any{"queue": "jobs", "depends_on": []string{eventApp}, "payload": 1}); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	child := dependentJob(t, f, "next", parent)
	f.sql(t, `UPDATE agent_work_dependencies SET expires_at=clock_timestamp()-interval '1 minute' WHERE message_id=$1`, child)
	if err := s.SweepAgentQueueCalls(t.Context(), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	queueResult(t, f.call(t, "producer", "get_work_result", "check", map[string]string{"queue": "jobs", "message_id": child}), "cancelled")
	assertInboxCount(t, f, "SELECT count(*) FROM agent_work_dependencies WHERE cardinality(remaining_ids)>0", 0)
	revoked := dependentJob(t, f, "revoked", parent)
	f.sql(t, `INSERT INTO agent_callback_revocations(endpoint_id,thread_id,account_id,revoked_at) VALUES ($1,'producer',$2,now()+interval '1 hour')`, eventEndpoint, callbackAccount)
	queueResult(t, f.call(t, "worker", "claim_work", "take", map[string]string{"queue": "jobs"}), "claimed")
	f.sql(t, `UPDATE invocations SET state='completed',completed_at=clock_timestamp() WHERE id=$1`, parent)
	var status string
	if err := f.pool.QueryRow(t.Context(), `SELECT state FROM invocations WHERE id=$1`, revoked).Scan(&status); err != nil || status != "cancelled" {
		t.Fatal(status, err)
	}
}
