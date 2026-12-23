package agents_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentWorkContractCorrection(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	for _, name := range []string{"get_work_contract", "validate_work_output", "get_work_validation_errors"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+name) {
			t.Fatal(name)
		}
	}
	file := saveFile(t, f, src, "save", []byte("Q3"))
	names := []string{"report.pdf", "data.csv"}
	args := map[string]any{"queue": "jobs", "payload": "quarterly report", "result_schema": map[string]any{
		"type": "object", "required": []string{"sales"}, "properties": map[string]any{"sales": map[string]string{"type": "integer"}}}, "required_artifacts": names}
	parent := queueResult(t, f.call(t, "producer", "enqueue", "submit", args), "queued").MessageID
	child := dependentJob(t, f, "next", parent)
	c := publicationClaim(t, f, "worker", "claim")
	if !c.HasContract || c.MessageID != parent {
		t.Fatal(c)
	}
	ref := publicationArgs(c.ClaimID)
	contract := queueResult(t, f.call(t, "worker", "get_work_contract", "read", ref), "contract")
	if !slices.Equal(contract.RequiredArtifacts, names) || !strings.Contains(string(contract.ResultSchema), "sales") {
		t.Fatal(contract)
	}
	for _, op := range []string{"get_work_contract", "validate_work_output", "get_work_validation_errors"} {
		if got := f.call(t, "other", op, op, ref); !strings.Contains(got, "different thread") {
			t.Fatal(got)
		}
	}
	queueResult(t, f.call(t, "worker", "get_work_validation_errors", "initial", ref), "unchecked")
	candidate := map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "result": map[string]string{"sales": "five"}, "artifact_ids": []string{file}}
	preview := f.call(t, "worker", "validate_work_output", "check", candidate)
	if f.call(t, "worker", "validate_work_output", "check", candidate) != preview {
		t.Fatal("changed preview receipt")
	}
	report := queueResult(t, preview, "invalid")
	f.checkSealed(t, "SELECT result_schema,validation_errors FROM agent_work_contracts WHERE validation_errors IS NOT NULL", "result-schema", "validation-errors")
	f.checkSealed(t, "SELECT receipt FROM agent_queue_calls WHERE tool_call_id='check'", "queue-receipt")
	if v := report.ValidationErrors; v == nil || v.Result == "" || !slices.Equal(v.MissingArtifacts, names) || report.RetainUntilUnix != c.RetainUntilUnix {
		t.Fatal(report)
	}
	candidate["result"] = map[string]int{"sales": 5}
	expectToolCallConflict(t, f, "worker", "validate_work_output", "check", candidate)
	delete(candidate, "artifact_ids")
	publishFile(t, f, c.ClaimID, names[0], file)
	rejected := f.call(t, "worker", "complete_work", "finish", candidate)
	if f.call(t, "worker", "complete_work", "finish", candidate) != rejected {
		t.Fatal("changed rejection")
	}
	invalid := queueResult(t, rejected, "invalid")
	if invalid.ClaimID != c.ClaimID || invalid.RetainUntilUnix != c.RetainUntilUnix {
		t.Fatal(invalid)
	}
	last := queueResult(t, f.call(t, "worker", "get_work_validation_errors", "last", ref), "invalid")
	if v := last.ValidationErrors; v == nil || v.Result != "" || !slices.Equal(v.MissingArtifacts, names[1:]) {
		t.Fatal(last)
	}
	queueResult(t, f.call(t, "producer", "get_work_dependencies", "blocked", map[string]string{"queue": "jobs", "message_id": child}), "blocked")
	if files := publicationLineage(t, f, parent, "held", "dispatching"); len(files) != 0 {
		t.Fatal(files)
	}
	publishFile(t, f, c.ClaimID, names[1], saveFile(t, f, src, "data", []byte("sales\n5")))
	queueResult(t, f.call(t, "worker", "validate_work_output", "check2", candidate), "valid")
	queueResult(t, f.call(t, "worker", "get_work_validation_errors", "clear", ref), "valid")
	// A successful preview never authorizes a different output.
	queueResult(t, f.call(t, "worker", "complete_work", "forgot", ref), "invalid")
	success := f.call(t, "worker", "complete_work", "fixed", candidate)
	queueResult(t, success, "completed")
	f.checkSealed(t, "SELECT result_data FROM agent_work_items WHERE result_data IS NOT NULL", "work-result")
	if f.call(t, "worker", "complete_work", "fixed", candidate) != success {
		t.Fatal("changed completion receipt")
	}
	if got := f.call(t, "worker", "get_work_validation_errors", "stale", ref); !strings.Contains(got, "already settled") {
		t.Fatal(got)
	}
	if files := publicationLineage(t, f, parent, "released", "completed"); len(files) != 2 {
		t.Fatal(files)
	}
	next := publicationClaim(t, f, "worker", "nextjob")
	if next.HasContract || next.MessageID != child {
		t.Fatal(next)
	}
	queueResult(t, f.call(t, "worker", "get_work_contract", "plain", publicationArgs(next.ClaimID)), "none")
}

func TestAgentWorkContractBatchAndNative(t *testing.T) {
	f, s := newAgentQueueFixture(t)
	// Fill an entire native candidate page before the first eligible job.
	args := map[string]any{"queue": "jobs", "items": []int{1, 2, 3, 4}, "result_schema": map[string]string{"type": "null"}}
	batch := queueResult(t, f.call(t, "producer", "enqueue_batch", "batch", args), "queued")
	child := queueResult(t, f.call(t, "producer", "enqueue_after", "child", map[string]any{"queue": "jobs", "depends_on": batch.MessageIDs, "payload": "end", "result_schema": true}), "queued")
	plain := queueResult(t, f.call(t, "producer", "enqueue", "plain", map[string]any{"queue": "jobs", "payload": nil}), "queued")
	req := state.QueueLeaseRequest{AccountID: callbackAccount, AppID: eventApp, QueueName: "jobs", MaxMessages: 1, VisibilitySeconds: 120}
	leases, err := s.LeaseQueueMessages(t.Context(), req)
	if err != nil || len(leases) != 1 || leases[0].Invocation.ID != plain.MessageID {
		t.Fatal(leases, err)
	}
	ack, err := s.AckQueueLeases(t.Context(), callbackAccount, eventApp, "jobs", []string{leases[0].Receipt})
	if err != nil || len(ack.Succeeded) != 1 {
		t.Fatal(ack, err)
	}
	leases, err = s.LeaseQueueMessages(t.Context(), req)
	if err != nil || len(leases) != 0 {
		t.Fatal(leases, err)
	}
	for i := range len(batch.MessageIDs) + 1 {
		key := fmt.Sprint(i)
		job := publicationClaim(t, f, "worker", "claim"+key)
		if !job.HasContract || (i == len(batch.MessageIDs)) != (job.MessageID == child.MessageID) {
			t.Fatal(job)
		}
		_, err := f.pool.Exec(t.Context(), "UPDATE invocations SET state='completed' WHERE id=$1", job.MessageID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || !strings.Contains(pgErr.Message, "validated completion") {
			t.Fatal(err)
		}
		ref := publicationArgs(job.ClaimID)
		queueResult(t, f.call(t, "worker", "complete_work", "missing"+key, ref), "invalid")
		explicit := map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "result": nil}
		queueResult(t, f.call(t, "worker", "complete_work", "explicit"+key, explicit), "completed")
	}
}

func TestAgentWorkContractRetryReplay(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	id := queueResult(t, f.call(t, "producer", "enqueue", "post", map[string]any{"queue": "jobs", "payload": "count", "result_schema": map[string]string{"type": "integer"}}), "queued").MessageID
	for i, status := range []string{"pending", "dead_letter", "completed"} {
		k := fmt.Sprint(i)
		job := publicationClaim(t, f, "worker", "claim"+k)
		if job.MessageID != id || !job.HasContract {
			t.Fatal(job)
		}
		ref := publicationArgs(job.ClaimID)
		queueResult(t, f.call(t, "worker", "get_work_validation_errors", "new"+k, ref), "unchecked")
		queueResult(t, f.call(t, "worker", "validate_work_output", "check"+k, ref), "invalid")
		if i == 2 {
			queueResult(t, f.call(t, "worker", "complete_work", "done", map[string]any{"queue": "jobs", "claim_id": job.ClaimID, "result": 1}), status)
			break
		}
		queueResult(t, f.call(t, "worker", "retry_work", "retry"+k, ref), status)
		if i == 0 {
			f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, id)
		} else {
			queueResult(t, f.call(t, "producer", "replay_work", "replay", map[string]any{"queue": "jobs", "message_id": id, "replay_generation": 0}), "replayed")
		}
	}
}

func TestAgentWorkContractWithoutPublications(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	parent := queueResult(t, f.call(t, "producer", "enqueue", "parent", map[string]any{
		"queue": "jobs", "payload": 0, "result_schema": true,
	}), "queued")
	for op, args := range map[string]map[string]any{
		"enqueue":       {"payload": 1},
		"enqueue_batch": {"items": []int{1, 2}},
		"enqueue_after": {"payload": 2, "depends_on": []string{parent.MessageID}},
	} {
		args["queue"] = "jobs"
		args["required_artifacts"] = []string{"report.pdf"}
		if msg := f.call(t, "producer", op, op, args); !strings.Contains(msg, "required_artifacts") {
			t.Fatalf("%s accepted an unsupported contract or returned the wrong error: %s", op, msg)
		}
	}
	var count int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_work_items`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestAgentWorkContractSharedPreview(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "save", []byte("report"))
	queueResult(t, f.call(t, "producer", "enqueue", "submit", map[string]any{"queue": "jobs", "payload": 1}), "queued")
	claim := publicationClaim(t, f, "worker", "claim")
	args := map[string]any{"queue": "jobs", "claim_id": claim.ClaimID, "artifact_ids": []string{file}, "share_artifacts": true}
	queueResult(t, f.call(t, "worker", "validate_work_output", "check", args), "valid")
	queueFileRead(t, f, "producer", "preview", file, false)

	f.sql(t, `INSERT INTO agent_callback_revocations(endpoint_id,thread_id,account_id,revoked_at)
		VALUES ($1,'producer',$2,now()+interval '1 hour')`, eventEndpoint, callbackAccount)
	for _, op := range []string{"validate_work_output", "complete_work"} {
		if got := f.call(t, "worker", op, op, args); !strings.Contains(got, "work unavailable") {
			t.Fatal(op, got)
		}
	}
	queueResult(t, f.call(t, "worker", "complete_work", "plain", publicationArgs(claim.ClaimID)), "completed")
}

func TestAgentWorkContractNativeOutput(t *testing.T) {
	f, src := newArtifactFixture(t)
	s := bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "save", []byte("report"))
	bindings, err := s.ListQueueBindingsForApp(t.Context(), callbackAccount, eventApp)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("bindings %d: %v", len(bindings), err)
	}
	_, err = s.EnqueueInvocation(t.Context(), state.Invocation{AccountID: callbackAccount, AppID: eventApp,
		Source: state.InvocationQueue, QueueName: "jobs", QueueBindingID: bindings[0].ID,
		Payload: []byte(`"native"`), DueAt: time.Now().Add(-time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	claim := publicationClaim(t, f, "worker", "claim")
	for field, value := range map[string]any{"result": 42, "artifact_ids": []string{file}} {
		args := map[string]any{"queue": "jobs", "claim_id": claim.ClaimID, field: value}
		for _, op := range []string{"validate_work_output", "complete_work"} {
			if got := f.call(t, "worker", op, op+field, args); !strings.Contains(got, "work unavailable") {
				t.Errorf("%s accepted %s for a native job: %s", op, field, got)
			}
		}
	}
	ref := publicationArgs(claim.ClaimID)
	queueResult(t, f.call(t, "worker", "validate_work_output", "plain", ref), "valid")
	queueResult(t, f.call(t, "worker", "complete_work", "ack", ref), "completed")
}

func TestAgentWorkContractExpiredDeadLetter(t *testing.T) {
	f, _ := newArtifactFixture(t)
	s := bindAgentTestQueue(t, f)
	// A newer expired job must not keep an older, replayable failure
	// out of a one-entry replay page.
	queueResult(t, f.call(t, "producer", "enqueue", "plain", map[string]any{"queue": "jobs", "payload": 1}), "queued")
	older := failAgentJob(t, f, "older")
	f.sql(t, `UPDATE dead_letter_events SET last_failed_at=last_failed_at-interval '1 minute' WHERE source_id=$1`, older)
	job := queueResult(t, f.call(t, "producer", "enqueue", "post", map[string]any{
		"queue": "jobs", "payload": 0, "required_artifacts": []string{"report.pdf"},
	}), "queued")
	if id := failAgentJob(t, f, "expired"); id != job.MessageID {
		t.Fatal(id)
	}
	var eventID string
	if err := f.pool.QueryRow(t.Context(), `SELECT id FROM dead_letter_events WHERE source='invocation' AND source_id=$1`, job.MessageID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if err := s.SweepAgentQueueCalls(t.Context(), time.Now().Add(50*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplayDeadLetterEvent(t.Context(), callbackAccount, eventApp, eventID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("replay of expired work: %v", err)
	}
	var status string
	if err := f.pool.QueryRow(t.Context(), `SELECT state FROM invocations WHERE id=$1`, job.MessageID).Scan(&status); err != nil || status != "cancelled" {
		t.Fatal(status, err)
	}
	leases, err := s.LeaseQueueMessages(t.Context(), state.QueueLeaseRequest{
		AccountID: callbackAccount, AppID: eventApp, QueueName: "jobs", MaxMessages: 1, VisibilitySeconds: 120,
	})
	if err != nil || len(leases) != 0 {
		t.Fatal(leases, err)
	}
	if n, err := s.ReplayDeadLetterEvents(t.Context(), callbackAccount, eventApp, 1); err != nil || n != 1 {
		t.Fatalf("replay behind expired job: %d, %v", n, err)
	}
	if err := f.pool.QueryRow(t.Context(), `SELECT state FROM invocations WHERE id=$1`, older).Scan(&status); err != nil || status != "pending" {
		t.Fatal(status, err)
	}
}

func TestAgentWorkContractAdmissionAndCleanup(t *testing.T) {
	f, _ := newArtifactFixture(t)
	s := bindAgentTestQueue(t, f)
	for i, v := range []any{nil, map[string]string{"type": "wrong"}, map[string]string{"$ref": "https://example.com/invalid"}, map[string]string{"title": strings.Repeat("x", api.AgentWorkSchemaBytes)}} {
		args := map[string]any{"queue": "jobs", "payload": 0, "result_schema": v}
		if msg := f.call(t, "producer", "enqueue", fmt.Sprint("schema", i), args); !strings.Contains(msg, "invalid output contract") {
			t.Fatal(msg)
		}
	}
	for i, names := range [][]string{nil, {}, {"a", "a"}, {"a/b"}, {"a", "b", "c", "d", "e"}, {strings.Repeat("x", api.AgentWorkOutputNameBytes+1)}} {
		args := map[string]any{"queue": "jobs", "items": []int{1, 2}, "required_artifacts": names}
		if msg := f.call(t, "producer", "enqueue_batch", fmt.Sprint("names", i), args); !strings.Contains(msg, "invalid output contract") {
			t.Fatal(msg)
		}
	}
	args := map[string]any{"queue": "jobs", "payload": 0, "required_artifacts": []string{"a"}}
	job := queueResult(t, f.call(t, "producer", "enqueue", "post", args), "queued")
	args["required_artifacts"] = []string{"b"}
	expectToolCallConflict(t, f, "producer", "enqueue", "post", args)
	if err := s.SweepAgentQueueCalls(t.Context(), time.Now().Add(50*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := f.pool.QueryRow(t.Context(), `SELECT state FROM invocations WHERE id=$1`, job.MessageID).Scan(&status); err != nil || status != "cancelled" {
		t.Fatal(status, err)
	}
}

func TestAgentWorkContractDeletedFile(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "save", []byte("some report"))
	queueResult(t, f.call(t, "producer", "enqueue", "submit", map[string]any{"queue": "jobs", "payload": 0, "required_artifacts": []string{"report"}}), "queued")
	job := publicationClaim(t, f, "worker", "claim")
	ref := publicationArgs(job.ClaimID)
	publishFile(t, f, job.ClaimID, "report", file)
	queueResult(t, f.call(t, "worker", "validate_work_output", "check", ref), "valid")
	f.call(t, "worker", "delete_artifact", "remove", map[string]string{"artifact_id": file})
	out := queueResult(t, f.call(t, "worker", "complete_work", "done", ref), "invalid")
	if v := out.ValidationErrors; v == nil || !v.StagedFileUnavailable || !slices.Equal(v.MissingArtifacts, []string{"report"}) {
		t.Fatal(out)
	}
	queueResult(t, f.call(t, "worker", "retry_work", "again", ref), "pending")
}

func TestAgentWorkContractPool(t *testing.T) {
	f, _ := poolFixture(t)
	p := poolResult(t, f.call(t, "owner", "create_worker_pool", "start", poolArgs(1, 1)), "active")
	queueResult(t, f.call(t, "producer", "enqueue", "post", map[string]any{"queue": "jobs", "payload": "hi", "result_schema": true}), "queued")
	thread := tickPool(t, f, 1)[0]
	job := queueResult(t, poolWorkerCall(t, f, thread, "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	ref := publicationArgs(job.ClaimID)
	queueResult(t, poolWorkerCall(t, f, thread, "get_work_contract", "contract", ref), "contract")
	queueResult(t, poolWorkerCall(t, f, thread, "complete_work", "bad", ref), "invalid")
	ref["result"] = "ok"
	queueResult(t, poolWorkerCall(t, f, thread, "complete_work", "fixed", ref), "completed")
	tickPool(t, f, 0)
	got := poolResult(t, f.call(t, "owner", "get_worker_pool", "budget", map[string]string{"pool_id": p.PoolID}), "exhausted")
	if got.Started != 1 || got.Completed != 1 || got.Retried != 0 || got.ActiveWorkers != 0 {
		t.Fatal(got)
	}
}

func TestAgentWorkContractQuotaAndRevocation(t *testing.T) {
	f, _ := newAgentQueueFixture(t)
	queueResult(t, f.call(t, "producer", "enqueue", "post", map[string]any{"queue": "jobs", "payload": "count", "result_schema": true}), "queued")
	c := publicationClaim(t, f, "worker", "claim")
	ref := publicationArgs(c.ClaimID)
	f.sql(t, `INSERT INTO agent_result_calls(account_id,endpoint_id,thread_id,tool_call_id,operation,issued_at,request_hash,routing)
 SELECT $1,$2,'quota-test',n::text,'cancel_work',now(),sha256('hash'),'{}' FROM generate_series(1,$3::integer) n`,
		callbackAccount, eventEndpoint, api.AgentQueueCallsPerDay)
	for _, op := range []string{"validate_work_output", "complete_work"} {
		if got := f.call(t, "worker", op, "limited-"+op, ref); !strings.Contains(got, "limit reached") {
			t.Fatal(op, got)
		}
	}
	queueResult(t, f.call(t, "worker", "get_work_validation_errors", "no-report", ref), "unchecked")
	ref["result"] = "done"
	queueResult(t, f.call(t, "worker", "complete_work", "success", ref), "completed")
	f.sql(t, `DELETE FROM agent_result_calls WHERE thread_id='quota-test'`)
	queueResult(t, f.call(t, "producer", "enqueue", "post2", map[string]any{"queue": "jobs", "payload": "count", "result_schema": true}), "queued")
	c = publicationClaim(t, f, "worker", "claim2")
	f.sql(t, `INSERT INTO agent_callback_revocations(endpoint_id,thread_id,account_id,revoked_at) VALUES ($1,'producer',$2,now()+interval '1 hour')`, eventEndpoint, callbackAccount)
	ref = publicationArgs(c.ClaimID)
	for _, op := range []string{"get_work_contract", "validate_work_output", "complete_work"} {
		if got := f.call(t, "worker", op, "revoked-"+op, ref); !strings.Contains(got, "work unavailable") {
			t.Fatal(op, got)
		}
	}
}
