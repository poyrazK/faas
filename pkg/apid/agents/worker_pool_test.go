package agents_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const poolEndpoint = "88888888-8888-4888-8888-888888888888"

func poolFixture(t *testing.T) (*eventFixture, *state.PgStore) {
	t.Helper()
	f, s := newAgentQueueFixture(t)
	bindTestWorkerPool(t, f)
	return f, s
}

func bindTestWorkerPool(t *testing.T, f *eventFixture) {
	t.Helper()
	f.sql(t, `UPDATE queue_bindings SET max_concurrency=3 WHERE app_id=$1`, eventApp)
	f.inbox.endpoints[poolEndpoint] = state.ManagedRealtimeEndpoint{ID: poolEndpoint, AccountID: callbackAccount, AppID: eventApp}
	f.sql(t, `INSERT INTO managed_realtime_endpoints(id,account_id,app_id,slug,callback_url,callback_auth_token_sealed)
	 VALUES ($1,$2,$3,'worker-count','https://example.test/worker','test')`, poolEndpoint, callbackAccount, eventApp)
	f.sql(t, `INSERT INTO managed_realtime_consumer_groups(endpoint_id,channel,name,assigned_sequence,lease_seconds,max_attempts,ordering_metadata_key)
	 VALUES ($1,'agent-inbox','slices',0,120,5,'thread_id')`, poolEndpoint)
}

func poolArgs(n, budget int) map[string]any {
	return map[string]any{"queue": "jobs", "worker": "worker-count", "max_workers": n, "max_jobs": budget, "visibility_seconds": 300}
}

func poolResult(t *testing.T, body, status string) state.AgentPoolResult {
	t.Helper()
	var p state.AgentPoolResult
	if json.Unmarshal([]byte(body), &p) != nil || p.Status != status || p.PoolID == "" || p.Queue != "jobs" || p.Worker != "worker-count" {
		t.Fatalf("want %s, got %s", status, body)
	}
	return p
}

func poolWorkerCall(t *testing.T, f *eventFixture, thread, op, id string, args any) string {
	t.Helper()
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: poolEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("worker grant %d", code)
	}
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_" + op
	if code = f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatalf("worker %s %d", op, code)
	}
	return resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
}

func tickPool(t *testing.T, f *eventFixture, want int) []string {
	t.Helper()
	f.sql(t, `UPDATE agent_worker_pools SET next_check_at=clock_timestamp()-interval '1 second'`)
	n := len(f.inbox.messages)
	delivered, err := f.h.DeliverWorkerPools(t.Context())
	if err != nil || delivered != want {
		t.Fatalf("dispatch %d want %d: %v", delivered, want, err)
	}
	var threads []string
	for _, m := range f.inbox.messages[n:] {
		thread := m.Metadata["thread_id"]
		if m.EndpointID != poolEndpoint || m.Metadata["kind"] != "user" || !strings.HasPrefix(thread, "pool-worker-") ||
			!strings.Contains(string(m.Data), "claim-work jobs") || strings.Contains(string(m.Data), "secret") {
			t.Fatalf("unsafe wake %+v", m)
		}
		threads = append(threads, thread)
	}
	return threads
}

func TestAgentPoolLifecycle(t *testing.T) {
	f, _ := poolFixture(t)
	for _, name := range []string{"create", "get", "scale", "pause", "delete"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+name+"_worker_pool") {
			t.Fatal(name)
		}
	}
	f.parkQueue(t, "owner", "parked")
	expectToolCallConflict(t, f, "owner", "create_worker_pool", "parked", poolArgs(1, 1))
	args := poolArgs(2, 12)
	body := f.call(t, "owner", "create_worker_pool", "create", args)
	p := poolResult(t, body, "active")
	if f.call(t, "owner", "create_worker_pool", "create", args) != body || p.MaxWorkers != 2 || p.Started != 0 {
		t.Fatal(body)
	}
	ref := map[string]string{"pool_id": p.PoolID}
	tickPool(t, f, 0)
	b := submitBatch(t, f, "secret-a", "secret-b", "secret-c", "secret-d")
	threads := tickPool(t, f, 2)
	if len(threads) != 2 || threads[0] == threads[1] {
		t.Fatal(threads)
	}
	tickPool(t, f, 0)
	status := poolResult(t, f.call(t, "owner", "get_worker_pool", "live", ref), "active")
	if status.Pending != 2 || status.ActiveWorkers != 2 || status.Started != 2 || !slices.Contains(status.Threads, threads[0]) {
		t.Fatal(status)
	}
	f.sql(t, `UPDATE agent_pool_workers SET next_attempt_at=clock_timestamp()`)
	if wakes := tickPool(t, f, 2); len(wakes) != 0 {
		t.Fatal("lost ack duplicated wake", wakes)
	}
	q := map[string]string{"queue": "jobs"}
	one := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "claim", q), "claimed")
	again := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "again", q), "claimed")
	if again.ClaimID != one.ClaimID || !slices.Contains(b.MessageIDs, one.MessageID) {
		t.Fatal(again)
	}
	two := queueResult(t, poolWorkerCall(t, f, threads[1], "claim_work", "second", q), "claimed")
	if two.MessageID == one.MessageID {
		t.Fatal("duplicate job")
	}
	if got := poolWorkerCall(t, f, threads[0], "create_worker_pool", "nested", args); !strings.Contains(got, "cannot manage") {
		t.Fatal(got)
	}
	if got := f.call(t, "other", "pause_worker_pool", "foreign", ref); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	poolResult(t, f.call(t, "owner", "pause_worker_pool", "pause", ref), "paused")
	queueResult(t, poolWorkerCall(t, f, threads[0], "complete_work", "done", map[string]any{"queue": "jobs", "claim_id": one.ClaimID, "result": 42}), "completed")
	if got := poolWorkerCall(t, f, threads[0], "claim_work", "extra", q); !strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	tickPool(t, f, 0)
	resume := map[string]any{"pool_id": p.PoolID, "max_workers": 2}
	poolResult(t, f.call(t, "owner", "scale_worker_pool", "resume", resume), "active")
	next := tickPool(t, f, 1)
	if len(next) != 1 {
		t.Fatal(next)
	}
	drain := poolResult(t, f.call(t, "owner", "delete_worker_pool", "stop", ref), "draining")
	if drain.Completed != 1 || drain.ActiveWorkers != 2 || drain.Pending != 1 {
		t.Fatal(drain)
	}
	three := queueResult(t, poolWorkerCall(t, f, next[0], "claim_work", "third", q), "claimed")
	for i, job := range []state.AgentQueueResult{two, three} {
		queueResult(t, poolWorkerCall(t, f, []string{threads[1], next[0]}[i], "complete_work", fmt.Sprint("finish", i), map[string]string{"queue": "jobs", "claim_id": job.ClaimID}), "completed")
	}
	tickPool(t, f, 0)
	deleted := poolResult(t, f.call(t, "owner", "get_worker_pool", "drained", ref), "deleted")
	if deleted.ActiveWorkers != 0 || deleted.Completed != 3 || deleted.Pending != 1 {
		t.Fatal(deleted)
	}
	item := queueResult(t, f.call(t, "producer", "get_work_result", "read", map[string]string{"queue": "jobs", "message_id": one.MessageID}), "completed")
	if string(item.Items[0].Result) != "42" {
		t.Fatal(item)
	}
}

func TestAgentPoolBudgetAndRetry(t *testing.T) {
	f, _ := poolFixture(t)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(1, 2)), "active")
	ref := map[string]string{"pool_id": p.PoolID}
	queueResult(t, f.call(t, "producer", "enqueue", "job", map[string]any{"queue": "jobs", "payload": false}), "queued")
	for i := range 2 {
		threads := tickPool(t, f, 1)
		c := queueResult(t, poolWorkerCall(t, f, threads[0], "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
		if c.Attempt != i+1 {
			t.Fatal(c)
		}
		queueResult(t, poolWorkerCall(t, f, threads[0], "retry_work", "retry", map[string]string{"queue": "jobs", "claim_id": c.ClaimID}), []string{"pending", "dead_letter"}[i])
		if i == 0 {
			f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 second' WHERE id=$1`, c.MessageID)
		}
	}
	queueResult(t, f.call(t, "producer", "enqueue", "another", map[string]any{"queue": "jobs", "payload": true}), "queued")
	tickPool(t, f, 0)
	got := poolResult(t, f.call(t, "owner", "get_worker_pool", "budget", ref), "exhausted")
	if got.Retried != 1 || got.DeadLetter != 1 || got.Started != 2 || got.Pending != 1 || got.ActiveWorkers != 0 {
		t.Fatal(got)
	}
}

func TestAgentPoolBoundaries(t *testing.T) {
	f, s := poolFixture(t)
	for i, args := range []map[string]any{poolArgs(0, 5), poolArgs(4, 5), poolArgs(1, 0), poolArgs(1, api.AgentPoolMaxJobs+1),
		{"queue": "jobs", "worker": "worker-count", "max_workers": 1, "max_jobs": 4, "prompt": "run me"}} {
		got := f.call(t, "owner", "create_worker_pool", fmt.Sprint("invalid", i), args)
		if !strings.Contains(got, "Invalid") {
			t.Fatal(got)
		}
	}
	args := poolArgs(1, 4)
	args["worker"] = "worker-unknown"
	if got := f.call(t, "owner", "create_worker_pool", "missing", args); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	args = poolArgs(1, 4)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "valid", args), "active")
	ref := map[string]string{"pool_id": p.PoolID}
	submitBatch(t, f, "a", "b")
	f.sql(t, `UPDATE managed_realtime_consumer_groups SET paused_at=now() WHERE endpoint_id=$1`, poolEndpoint)
	tickPool(t, f, 0)
	poolResult(t, f.call(t, "owner", "get_worker_pool", "unavailable", ref), "unavailable")
	f.sql(t, `UPDATE managed_realtime_consumer_groups SET paused_at=NULL WHERE endpoint_id=$1`, poolEndpoint)
	f.sql(t, `UPDATE agent_worker_pools SET expires_at=clock_timestamp()-interval '1 second'`)
	tickPool(t, f, 0)
	poolResult(t, f.call(t, "owner", "get_worker_pool", "expiry", ref), "expired")
	if err := s.SweepAgentWorkerPools(t.Context(), time.Now().Add(49*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := f.call(t, "owner", "get_worker_pool", "gone", ref); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	poolResult(t, f.call(t, "owner", "create_worker_pool", "new", args), "active")
	if code := f.revokeAs(t, f.caller, eventEndpoint, "owner"); code >= 300 {
		t.Fatal(code)
	}
	tickPool(t, f, 0)
}

func TestAgentPoolSharesCapacityAndRecoversLostLease(t *testing.T) {
	f, s := poolFixture(t)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(3, 3)), "active")
	ref := map[string]string{"pool_id": p.PoolID}
	q := map[string]string{"queue": "jobs"}
	submitBatch(t, f, "a", "b", "c", "d")
	queueResult(t, f.call(t, "manual", "claim_work", "claim", q), "claimed")
	workers := tickPool(t, f, 2)
	curr := poolResult(t, f.call(t, "owner", "get_worker_pool", "full", ref), "active")
	if curr.ActiveWorkers != 2 || curr.Pending != 1 {
		t.Fatal(curr)
	}
	scale := map[string]any{"pool_id": p.PoolID, "max_workers": 1}
	scaled := poolResult(t, f.call(t, "owner", "scale_worker_pool", "down", scale), "active")
	if scaled.ActiveWorkers != 2 || scaled.MaxWorkers != 1 {
		t.Fatal(scaled)
	}
	job := queueResult(t, poolWorkerCall(t, f, workers[0], "claim_work", "claim", q), "claimed")
	f.sql(t, `UPDATE invocations SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, job.MessageID)
	if _, err := s.RequeueExpiredInvocations(t.Context(), time.Now().UTC(), 10); err != nil {
		t.Fatal(err)
	}
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 day' WHERE id=$1`, job.MessageID)
	tickPool(t, f, 0)
	scale["max_workers"] = 2
	poolResult(t, f.call(t, "owner", "scale_worker_pool", "up", scale), "active")
	thread := tickPool(t, f, 1)[0]
	retry := queueResult(t, poolWorkerCall(t, f, thread, "claim_work", "again", q), "claimed")
	if retry.MessageID != job.MessageID || retry.Attempt != 2 || retry.ClaimID == job.ClaimID || thread == workers[0] {
		t.Fatal(retry)
	}
	if got := poolWorkerCall(t, f, workers[0], "claim_work", "late", q); !strings.Contains(got, "expired") {
		t.Fatal(got)
	}
	final := poolResult(t, f.call(t, "owner", "get_worker_pool", "final", ref), "exhausted")
	if final.ActiveWorkers != 2 || final.Started != 3 || final.Expired != 1 || final.Pending != 1 {
		t.Fatal(final)
	}
}

func TestAgentPoolConcurrentDispatch(t *testing.T) {
	f, s := poolFixture(t)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(2, 3)), "active")
	b := submitBatch(t, f, 1, 2, 3)
	tickets, err := s.ClaimDueAgentPools(t.Context(), 4)
	if err != nil || len(tickets) != 1 {
		t.Fatal(tickets, err)
	}
	type admission struct {
		count int32
		err   error
	}
	results := make(chan admission, 2)
	for range 2 {
		go func() { n, err := s.FillAgentPool(t.Context(), tickets[0], 10); results <- admission{n, err} }()
	}
	a, c := <-results, <-results
	if a.err != nil || c.err != nil || a.count+c.count != 2 {
		t.Fatal(a, c)
	}
	queueResult(t, f.call(t, "producer", "cancel_batch", "cancel", map[string]string{"queue": "jobs", "batch_id": b.BatchID}), "cancelled")
	tickPool(t, f, 0)
	stats := poolResult(t, f.call(t, "owner", "get_worker_pool", "stats", map[string]string{"pool_id": p.PoolID}), "active")
	if stats.Started != 2 || stats.Cancelled != 2 || stats.ActiveWorkers != 0 {
		t.Fatal(stats)
	}
}
