package agents_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func publicationClaim(t *testing.T, f *eventFixture, thread, key string) state.AgentQueueResult {
	t.Helper()
	return queueResult(t, f.call(t, thread, "claim_work", key, map[string]any{"queue": "jobs", "visibility_seconds": 120}), "claimed")
}

func expectToolCallConflict(t *testing.T, f *eventFixture, thread, op, key string, args any) {
	t.Helper()
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != http.StatusCreated {
		t.Fatal(code)
	}
	inv := invocation(token, thread, key, args)
	inv["operation"] = "gregale_" + op
	before := len(f.inbox.messages)
	if code := f.invokeAs(t, inv, &f.caller); code != http.StatusConflict || len(f.inbox.messages) != before {
		t.Fatalf("changed call got HTTP %d, inbox %d -> %d", code, before, len(f.inbox.messages))
	}
}

func publicationArgs(claim string) map[string]string {
	return map[string]string{"queue": "jobs", "claim_id": claim}
}

func publishFile(t *testing.T, f *eventFixture, claim, name, file string) string {
	t.Helper()
	args := publicationArgs(claim)
	args["artifact_id"], args["name"] = file, name
	key := "stage-" + claim + "-" + name
	receipt := f.call(t, "worker", "publish_work_artifact", key, args)
	out := queueResult(t, receipt, "staged")
	if out.PublicationID == "" || f.call(t, "worker", "publish_work_artifact", key, args) != receipt {
		t.Fatal(receipt)
	}
	return out.PublicationID
}

func publicationLineage(t *testing.T, f *eventFixture, id, call, status string) []state.AgentWorkPublication {
	t.Helper()
	return queueResult(t, f.call(t, "producer", "get_artifact_lineage", call, map[string]string{"queue": "jobs", "message_id": id}), status).Artifacts
}

func TestAgentPublicationsPipeline(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	for _, name := range []string{"publish_work_artifact", "list_dependency_artifacts", "import_dependency_artifact", "get_artifact_lineage"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+name) {
			t.Fatal(name)
		}
	}
	data := []byte("id,total\n1,300")
	file := saveFile(t, f, src, "save", data)
	private := saveFile(t, f, src, "private", []byte("producer only"))
	parent := submitBatch(t, f, 1).MessageIDs[0]
	child := dependentJob(t, f, "analyze", parent)
	last := dependentJob(t, f, "report", child)
	first := publicationClaim(t, f, "worker", "first")
	pub := publishFile(t, f, first.ClaimID, "dataset.csv", file)
	if got := publicationLineage(t, f, parent, "early", "dispatching"); len(got) != 0 {
		t.Fatal("premature publication", got)
	}
	done := map[string]any{"queue": "jobs", "claim_id": first.ClaimID, "artifact_ids": []string{private}, "share_artifacts": true}
	queueResult(t, f.call(t, "worker", "complete_work", "done", done), "completed")
	queueFileRead(t, f, "producer", "explicit-share", private, true)
	queueFileRead(t, f, "producer", "publication-is-separate", file, false)
	reader := publicationClaim(t, f, "reader", "take")
	if reader.MessageID != child {
		t.Fatal(reader)
	}
	args := publicationArgs(reader.ClaimID)
	files := queueResult(t, f.call(t, "reader", "list_dependency_artifacts", "list", args), "ready").Artifacts
	if len(files) != 1 || files[0].PublicationID != pub || files[0].ProducerID != parent || files[0].ArtifactID != file ||
		files[0].Name != "dataset.csv" || files[0].Receipt == nil || files[0].Receipt.SHA256 != agentartifacts.Digest(data) ||
		files[0].ExpiresAt == nil || !files[0].ExpiresAt.Equal(*reader.ExpiresAt) {
		t.Fatal(files)
	}
	queueFileRead(t, f, "reader", "no-direct-grant", file, false)
	if got := f.call(t, "sibling", "list_dependency_artifacts", "other", args); !strings.Contains(got, "different thread") {
		t.Fatal(got)
	}
	if got := f.call(t, "reader", "get_artifact_lineage", "leak", map[string]string{"queue": "jobs", "message_id": parent}); !strings.Contains(got, "submitting thread") {
		t.Fatal(got)
	}
	dst := queueFileDestination(t, f, src, "reader")
	transfer := publicationArgs(reader.ClaimID)
	transfer["session_id"], transfer["path"], transfer["publication_id"] = dst.ID, "in/input.csv", pub
	for range 2 {
		queueFileAction(t, f, "reader", "import_dependency_artifact", "import", transfer)
	}
	transfer["path"] = "other.csv"
	expectToolCallConflict(t, f, "reader", "import_dependency_artifact", "import", transfer)
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); err != nil || !ok || a.Args.Key != file || a.Args.Text != agentartifacts.Digest(data) || a.Args.Exec.Path != "in/input.csv" {
		t.Fatal(ok, err, a)
	}
	if got := publicationLineage(t, f, parent, "queued", "completed"); len(got) != 1 || got[0].ConsumerID != "" {
		t.Fatal("counted pending import", got)
	}
	result := finishExec(t, f, dst, a, *files[0].Receipt)
	if result["action"] != "import_dependency_artifact" || result["publication_id"] != pub || result["artifact_id"] != file ||
		result["path"] != "in/input.csv" || result["sha256"] != agentartifacts.Digest(data) {
		t.Fatal(result)
	}
	if rows, err := f.store.NextSandboxActions(t.Context(), []string{dst.ID}); err != nil || len(rows) != 0 {
		t.Fatal("duplicate import", rows, err)
	}
	queueFileAction(t, f, "reader", "import_dependency_artifact", "again", transfer)
	a = nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	finishExec(t, f, dst, a, *files[0].Receipt)
	if got := publicationLineage(t, f, parent, "consumed", "completed"); len(got) != 1 || got[0].ConsumerID != child || got[0].ImportedAt == nil || got[0].PublicationID != pub {
		t.Fatal(got)
	}
	if msg := f.call(t, "reader", "publish_work_artifact", "forward", map[string]string{"queue": "jobs", "claim_id": reader.ClaimID, "name": "copy", "artifact_id": file}); !strings.Contains(msg, "owned") {
		t.Fatal(msg)
	}
	queueResult(t, f.call(t, "reader", "complete_work", "end", args), "completed")
	next := publicationClaim(t, f, "reader", "next")
	if next.MessageID != last {
		t.Fatal(next)
	}
	if got := queueResult(t, f.call(t, "reader", "list_dependency_artifacts", "grandchild", publicationArgs(next.ClaimID)), "ready"); len(got.Artifacts) != 0 {
		t.Fatal("transitive grant", got)
	}
	transfer["claim_id"] = next.ClaimID
	if got := f.call(t, "reader", "import_dependency_artifact", "indirect", transfer); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	filter := map[string]string{"queue": "jobs", "message_id": parent, "artifact_id": private}
	if got := queueResult(t, f.call(t, "producer", "get_artifact_lineage", "filter", filter), "completed"); len(got.Artifacts) > 0 {
		t.Fatal(got)
	}
	f.call(t, "worker", "delete_artifact", "delete", map[string]string{"artifact_id": file})
	if got := publicationLineage(t, f, parent, "history", "completed"); len(got) != 1 || got[0].ConsumerID != child {
		t.Fatal(got)
	}
}

func TestAgentPublicationsReplay(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "first", []byte("old"))
	newFile := saveFile(t, f, src, "new", []byte("new"))
	parent := submitBatch(t, f, 1).MessageIDs[0]
	dependentJob(t, f, "child", parent)
	var old string
	for n, status := range []string{"pending", "dead_letter"} {
		key := fmt.Sprint(n)
		job := publicationClaim(t, f, "worker", "claim"+key)
		if n == 0 {
			old = publishFile(t, f, job.ClaimID, "report", file)
		}
		queueResult(t, f.call(t, "worker", "retry_work", "retry"+key, publicationArgs(job.ClaimID)), status)
		if entries := publicationLineage(t, f, parent, "empty"+key, status); len(entries) > 0 {
			t.Fatal(entries)
		}
		if n == 0 {
			f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, parent)
		}
	}
	queueResult(t, f.call(t, "producer", "replay_work", "replay", map[string]any{"queue": "jobs", "message_id": parent, "replay_generation": 0}), "replayed")
	job := publicationClaim(t, f, "worker", "last-claim")
	pub := publishFile(t, f, job.ClaimID, "report", newFile)
	if pub == old {
		t.Fatal("reused failed publication")
	}
	queueResult(t, f.call(t, "worker", "complete_work", "complete", publicationArgs(job.ClaimID)), "completed")
	reader := publicationClaim(t, f, "reader", "claim")
	args := publicationArgs(reader.ClaimID)
	got := queueResult(t, f.call(t, "reader", "list_dependency_artifacts", "list", args), "ready")
	if len(got.Artifacts) != 1 || got.Artifacts[0].PublicationID != pub || got.Artifacts[0].ArtifactID != newFile {
		t.Fatal(got)
	}
	dst := queueFileDestination(t, f, src, "reader")
	transfer := publicationArgs(reader.ClaimID)
	transfer["session_id"], transfer["path"], transfer["publication_id"] = dst.ID, "input", old
	if m := f.call(t, "reader", "import_dependency_artifact", "old", transfer); !strings.Contains(m, "No available") {
		t.Fatal(m)
	}
	transfer["publication_id"] = pub
	queueFileAction(t, f, "reader", "import_dependency_artifact", "transfer", transfer)
	queueResult(t, f.call(t, "reader", "retry_work", "retry", args), "pending")
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, reader.MessageID)
	fresh := publicationClaim(t, f, "reader", "another")
	if fresh.ClaimID == reader.ClaimID {
		t.Fatal(fresh)
	}
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, e := f.store.CanTransferAgentArtifact(t.Context(), a.ID); e != nil || ok {
		t.Fatal("stale import revived", ok, e)
	}
	if m := f.call(t, "reader", "list_dependency_artifacts", "stale", args); !strings.Contains(m, "expired") {
		t.Fatal(m)
	}
	transfer["claim_id"] = fresh.ClaimID
	expectToolCallConflict(t, f, "reader", "import_dependency_artifact", "transfer", transfer)
	if got := queueResult(t, f.call(t, "reader", "list_dependency_artifacts", "new-list", publicationArgs(fresh.ClaimID)), "ready"); len(got.Artifacts) != 1 {
		t.Fatal(got)
	}
}

func TestAgentPublicationsLimitsAndPages(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "out", []byte("data"))
	alt := saveFile(t, f, src, "alt", []byte("different"))
	batch := submitBatch(t, f, "a", "b")
	child := dependentJob(t, f, "child", batch.MessageIDs[1], batch.MessageIDs[0])
	for i := range 2 {
		c := publicationClaim(t, f, "worker", fmt.Sprint("take", i))
		args := publicationArgs(c.ClaimID)
		args["artifact_id"] = file
		for j, name := range []string{"", "../input", " bad", strings.Repeat("x", api.AgentWorkOutputNameBytes+1)} {
			args["name"] = name
			if m := f.call(t, "worker", "publish_work_artifact", fmt.Sprintf("invalid-%d-%d", i, j), args); !strings.Contains(m, "invalid") {
				t.Fatal(m)
			}
		}
		for j := range api.AgentWorkMaxPublications {
			publishFile(t, f, c.ClaimID, fmt.Sprint("data", j), file)
		}
		args["name"] = "data0"
		dupe := queueResult(t, f.call(t, "worker", "publish_work_artifact", fmt.Sprint("same", i), args), "staged")
		if dupe.PublicationID == "" {
			t.Fatal(dupe)
		}
		args["name"] = "extra"
		if got := f.call(t, "worker", "publish_work_artifact", fmt.Sprint("overflow", i), args); !strings.Contains(got, "limit") {
			t.Fatal(got)
		}
		args["name"], args["artifact_id"] = "data0", alt
		if got := f.call(t, "worker", "publish_work_artifact", fmt.Sprint("conflict", i), args); !strings.Contains(got, "another artifact") {
			t.Fatal(got)
		}
		expectToolCallConflict(t, f, "worker", "publish_work_artifact", fmt.Sprint("same", i), args)
		queueResult(t, f.call(t, "worker", "complete_work", fmt.Sprint("done", i), publicationArgs(c.ClaimID)), "completed")
	}
	c := publicationClaim(t, f, "worker", "consume")
	if c.MessageID != child {
		t.Fatal(c)
	}
	after := 0
	for page := range 3 {
		list := queueResult(t, f.call(t, "worker", "list_dependency_artifacts", fmt.Sprint("page", page), map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "after": after}), "ready")
		for _, a := range list.Artifacts {
			if a.Position != after+1 || a.ProducerID != batch.MessageIDs[1-after/api.AgentWorkMaxPublications] || a.Name != fmt.Sprint("data", after%api.AgentWorkMaxPublications) {
				t.Fatal(a)
			}
			after = a.Position
		}
		if list.NextAfter == 0 {
			break
		}
		if list.NextAfter != after {
			t.Fatal(list)
		}
	}
	if after != 2*api.AgentWorkMaxPublications {
		t.Fatal(after)
	}
}

func TestAgentPublicationsCancellationAndExpiry(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "save", []byte("a"))
	parent := submitBatch(t, f, 1).MessageIDs[0]
	child := dependentJob(t, f, "child", parent)
	job := publicationClaim(t, f, "worker", "take")
	pub := publishFile(t, f, job.ClaimID, "result", file)
	queueResult(t, f.call(t, "worker", "complete_work", "done", publicationArgs(job.ClaimID)), "completed")
	dst := queueFileDestination(t, f, src, "reader")
	c := publicationClaim(t, f, "reader", "take")
	tx := publicationArgs(c.ClaimID)
	tx["publication_id"], tx["session_id"], tx["path"] = pub, dst.ID, "../bad"
	if got := f.call(t, "reader", "import_dependency_artifact", "path", tx); !strings.Contains(got, "workspace") {
		t.Fatal(got)
	}
	tx["path"] = "result"
	if got := f.call(t, "other", "import_dependency_artifact", "steal", tx); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	queueFileAction(t, f, "reader", "import_dependency_artifact", "queued", tx)
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	check := func(want bool) {
		t.Helper()
		if ok, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	check(true)
	f.sql(t, `UPDATE agent_work_dependencies SET expires_at=clock_timestamp()-interval '1 minute' WHERE message_id=$1`, child)
	check(false)
	f.sql(t, `UPDATE agent_work_dependencies SET expires_at=clock_timestamp()+interval '1 hour' WHERE message_id=$1`, child)
	check(true)
	f.sql(t, `INSERT INTO agent_callback_revocations(endpoint_id,thread_id,account_id,revoked_at) VALUES ($1,'producer',$2,now()+interval '1 hour')`, eventEndpoint, callbackAccount)
	check(false)
	f.sql(t, `DELETE FROM agent_callback_revocations WHERE endpoint_id=$1 AND thread_id='producer'`, eventEndpoint)
	check(true)
	queueResult(t, f.call(t, "producer", "cancel_work", "cancel", map[string]string{"queue": "jobs", "message_id": child}), "cancelled")
	check(false)
	code := 1
	if err := f.store.FinishSandboxAction(t.Context(), a.ID, dst.LeaseToken, &code, nil, agentstore.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	if got := publicationLineage(t, f, parent, "failed-import", "completed"); len(got) != 1 || got[0].ConsumerID != "" {
		t.Fatal(got)
	}
}

func TestAgentPublicationsDeletedBeforeCompletion(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "file", []byte("a"))
	parent := submitBatch(t, f, 1).MessageIDs[0]
	child := dependentJob(t, f, "child", parent)
	job := publicationClaim(t, f, "worker", "claim")
	publishFile(t, f, job.ClaimID, "output", file)
	f.call(t, "worker", "delete_artifact", "drop", map[string]string{"artifact_id": file})
	if msg := f.call(t, "worker", "complete_work", "bad", publicationArgs(job.ClaimID)); !strings.Contains(msg, "staged file") {
		t.Fatal(msg)
	}
	if got := publicationLineage(t, f, parent, "uncommitted", "dispatching"); len(got) != 0 {
		t.Fatal(got)
	}
	queueResult(t, f.call(t, "producer", "get_work_dependencies", "check", map[string]string{"queue": "jobs", "message_id": child}), "blocked")
	queueResult(t, f.call(t, "worker", "retry_work", "retry", publicationArgs(job.ClaimID)), "pending")
}

func TestAgentPublicationsPoolAndDeletion(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	bindTestWorkerPool(t, f)
	file := saveFile(t, f, src, "save", []byte("pool data"))
	parent := submitBatch(t, f, 1).MessageIDs[0]
	source := publicationClaim(t, f, "worker", "take")
	pub := publishFile(t, f, source.ClaimID, "pool.csv", file)
	queueResult(t, f.call(t, "worker", "complete_work", "done", publicationArgs(source.ClaimID)), "completed")
	// Later submissions can consume an output after the producing worker has gone.
	child := dependentJob(t, f, "late", parent)
	poolResult(t, f.call(t, "controller", "create_worker_pool", "start", poolArgs(1, 1)), "active")
	worker := tickPool(t, f, 1)[0]
	job := queueResult(t, poolWorkerCall(t, f, worker, "claim_work", "take", map[string]string{"queue": "jobs"}), "claimed")
	if job.MessageID != child {
		t.Fatal(job)
	}
	list := func(key string) []state.AgentWorkPublication {
		t.Helper()
		return queueResult(t, poolWorkerCall(t, f, worker, "list_dependency_artifacts", key, publicationArgs(job.ClaimID)), "ready").Artifacts
	}
	if got := list("before"); len(got) != 1 || got[0].PublicationID != pub {
		t.Fatal(got)
	}
	f.call(t, "worker", "delete_artifact", "remove", map[string]string{"artifact_id": file})
	if got := list("after"); len(got) != 0 {
		t.Fatal("deleted file remained visible", got)
	}
	queueResult(t, poolWorkerCall(t, f, worker, "complete_work", "finish", publicationArgs(job.ClaimID)), "completed")
}
