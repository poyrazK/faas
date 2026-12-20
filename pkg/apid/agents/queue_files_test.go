package agents_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func queueFileRead(t *testing.T, f *eventFixture, thread, call, file string, allowed bool) {
	t.Helper()
	got := f.call(t, thread, "get_artifact", call, map[string]string{"artifact_id": file})
	if !allowed {
		if !strings.Contains(got, "No available") {
			t.Fatalf("%s: unexpected access: %s", call, got)
		}
		return
	}
	var a agentstore.Artifact
	if json.Unmarshal([]byte(got), &a) != nil || a.ID != file || a.Owned || strings.Contains(got, "download_path") || strings.Contains(got, "access_id") {
		t.Fatalf("%s: expected a read-only file, got %s", call, got)
	}
}

func queueFileAction(t *testing.T, f *eventFixture, thread, op, call string, args any) {
	t.Helper()
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatal(code)
	}
	inv := invocation(token, thread, call, args)
	inv["operation"] = "gregale_" + op
	n := len(f.inbox.messages)
	if code := f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatal(code)
	}
	if len(f.inbox.messages) != n {
		t.Fatal(resultText(t, f.inbox.messages[n]))
	}
}

func queueFileDestination(t *testing.T, f *eventFixture, src agentstore.SandboxClaim, thread string) agentstore.SandboxClaim {
	t.Helper()
	if err := f.store.FinishSandbox(t.Context(), src.ID, src.LeaseToken, agentstore.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	queueFileAction(t, f, thread, "sandbox", "open-destination", map[string]string{"action": "open"})
	dst := claimExec(t, f, "destination")
	finishExec(t, f, dst, nextExec(t, f, dst, api.SandboxExecActionFileList), map[string]any{})
	return dst
}

func TestAgentQueueFileInputs(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	first := saveFile(t, f, src, "first-file", []byte("a"))
	second := saveFile(t, f, src, "second-file", []byte("b"))
	files := [][]string{{first, second}, {second}}
	args := map[string]any{"queue": "jobs", "items": []int{1, 2}, "input_artifact_ids": files}
	post := f.call(t, "worker", "enqueue_batch", "send-files", args)
	batch := queueResult(t, post, "queued")
	if f.call(t, "worker", "enqueue_batch", "send-files", args) != post {
		t.Fatal("batch replay")
	}
	queueFileRead(t, f, "reader", "before", first, false)
	q := map[string]string{"queue": "jobs"}
	claim := queueResult(t, f.call(t, "reader", "claim_work", "take", q), "claimed")
	i := slices.Index(batch.MessageIDs, claim.MessageID)
	if i < 0 || !slices.Equal(claim.InputArtifactIDs, files[i]) {
		t.Fatal(claim)
	}
	file := files[i][0]
	queueFileRead(t, f, "reader", "during", file, true)
	queueFileRead(t, f, "other", "sibling", file, false)
	if i == 1 {
		queueFileRead(t, f, "reader", "other-job", first, false)
	}
	for _, op := range []string{"delete_artifact", "enqueue"} {
		a := map[string]any{"artifact_id": file}
		if op == "enqueue" {
			a = map[string]any{"queue": "jobs", "payload": "copy", "input_artifact_ids": []string{file}}
		}
		if got := f.call(t, "reader", op, "deny-"+op, a); !strings.Contains(got, "No available") && !strings.Contains(got, "owned") {
			t.Fatal(got)
		}
	}
	renew := map[string]any{"queue": "jobs", "claim_id": claim.ClaimID, "visibility_seconds": 120}
	extended := queueResult(t, f.call(t, "reader", "extend_work", "extend", renew), "extended")
	var meta agentstore.Artifact
	got := f.call(t, "reader", "get_artifact", "renewed", map[string]string{"artifact_id": file})
	if json.Unmarshal([]byte(got), &meta) != nil || !meta.ExpiresAt.Equal(*extended.ExpiresAt) {
		t.Fatal(got, extended.ExpiresAt)
	}
	dst := queueFileDestination(t, f, src, "reader")
	queueFileAction(t, f, "reader", "get_artifact", "pending", map[string]string{"artifact_id": file, "session_id": dst.ID, "path": "in/a"})
	queueResult(t, f.call(t, "worker", "cancel_batch", "cancel", map[string]string{"queue": "jobs", "batch_id": batch.BatchID}), "cancelled")
	queueFileRead(t, f, "reader", "after-cancel", file, false)
	action := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), action.ID); ok || err != nil {
		t.Fatal("cancelled import", ok, err)
	}
}

func TestAgentQueueFileRetry(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "file", []byte("data"))
	args := map[string]any{"queue": "jobs", "payload": "process", "input_artifact_ids": []string{file}}
	queueResult(t, f.call(t, "worker", "enqueue", "one", args), "queued")
	q := map[string]string{"queue": "jobs"}
	text := f.call(t, "reader", "claim_work", "take", q)
	one := queueResult(t, text, "claimed")
	if !slices.Equal(one.InputArtifactIDs, []string{file}) || f.call(t, "reader", "claim_work", "take", q) != text {
		t.Fatal(text)
	}
	dst := queueFileDestination(t, f, src, "reader")
	queueFileAction(t, f, "reader", "get_artifact", "import", map[string]string{"artifact_id": file, "session_id": dst.ID, "path": "in/a"})
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	queueResult(t, f.call(t, "reader", "retry_work", "retry", map[string]string{"queue": "jobs", "claim_id": one.ClaimID}), "pending")
	queueFileRead(t, f, "reader", "between", file, false)
	f.sql(t, `UPDATE invocations SET due_at=clock_timestamp()-interval '1 second' WHERE id=$1`, one.MessageID)
	two := queueResult(t, f.call(t, "reader", "claim_work", "again", q), "claimed")
	if two.ClaimID == one.ClaimID || !slices.Equal(two.InputArtifactIDs, one.InputArtifactIDs) {
		t.Fatal(two)
	}
	queueFileRead(t, f, "reader", "again-read", file, true)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); ok || err != nil {
		t.Fatal("old import revived", ok, err)
	}
	f.sql(t, `UPDATE invocations SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, one.MessageID)
	queueFileRead(t, f, "reader", "expired", file, false)
}

func TestAgentQueueFileOutputs(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "file", []byte("report"))
	b := submitBatch(t, f, 1, 2, 3)
	ref := map[string]string{"queue": "jobs", "batch_id": b.BatchID}
	for i := range 2 {
		c := queueResult(t, f.call(t, "worker", "claim_work", fmt.Sprint("take", i), map[string]string{"queue": "jobs"}), "claimed")
		complete := map[string]any{"queue": "jobs", "claim_id": c.ClaimID, "artifact_ids": []string{file}, "share_artifacts": true}
		key := fmt.Sprint("complete", i)
		done := f.call(t, "worker", "complete_work", key, complete)
		queueResult(t, done, "completed")
		if f.call(t, "worker", "complete_work", key, complete) != done {
			t.Fatal("completion replay")
		}
	}
	queueResult(t, f.call(t, "producer", "cancel_batch", "cancel", ref), "cancelled")
	batch := queueResult(t, f.call(t, "producer", "get_batch", "read", ref), "ready")
	shared := 0
	for _, job := range batch.Items {
		if job.Status == "completed" {
			shared++
			if !slices.Equal(job.SharedArtifactIDs, []string{file}) {
				t.Fatal(job)
			}
		}
	}
	if shared != 2 {
		t.Fatal(batch)
	}
	list := f.call(t, "producer", "list_artifacts", "list", map[string]any{})
	if strings.Count(list, file) != 1 {
		t.Fatal(list)
	}
	queueFileRead(t, f, "producer", "access", file, true)
	queueFileRead(t, f, "other", "deny", file, false)
	dst := queueFileDestination(t, f, src, "producer")
	queueFileAction(t, f, "producer", "get_artifact", "import", map[string]string{"artifact_id": file, "session_id": dst.ID, "path": "out/report"})
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); !ok || err != nil || a.Args.Key != file {
		t.Fatal(ok, err, a.Args)
	}
	finishExec(t, f, dst, a, api.AgentArtifactReceipt{Bytes: 6, SHA256: a.Args.Text})
	if msg := f.call(t, "worker", "delete_artifact", "delete", map[string]string{"artifact_id": file}); !strings.Contains(msg, "deleted") {
		t.Fatal(msg)
	}
	queueFileRead(t, f, "producer", "deleted", file, false)
	after := queueResult(t, f.call(t, "producer", "get_batch", "check-deletion", ref), "ready")
	for _, job := range after.Items {
		if len(job.SharedArtifactIDs) != 0 || job.Status == "completed" && !slices.Equal(job.ArtifactIDs, []string{file}) {
			t.Fatal(job)
		}
	}
}

func TestAgentQueueFileValidation(t *testing.T) {
	f, src := newArtifactFixture(t)
	bindAgentTestQueue(t, f)
	file := saveFile(t, f, src, "file", []byte("data"))
	for i, refs := range []any{[][]string{{file}}, [][]string{{file}, {eventApp}}, [][]string{{file, file}, {}}, [][]string{{}, nil}} {
		args := map[string]any{"queue": "jobs", "items": []int{1, 2}, "input_artifact_ids": refs}
		if msg := f.call(t, "worker", "enqueue_batch", fmt.Sprint("bad", i), args); !strings.Contains(msg, "invalid") && !strings.Contains(msg, "owned") {
			t.Fatal(msg)
		}
	}
	queueResult(t, f.call(t, "reader", "claim_work", "empty", map[string]string{"queue": "jobs"}), "empty")
	if msg := f.call(t, "worker", "complete_work", "empty-share", map[string]any{"queue": "jobs", "claim_id": eventApp, "share_artifacts": true}); !strings.Contains(msg, "invalid") {
		t.Fatal(msg)
	}
}
