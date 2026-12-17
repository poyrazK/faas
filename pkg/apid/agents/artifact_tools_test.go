// adr: 20261214153100. Exercise real RAP admission, grants, storage and
// dispatch authorization. Only guest execution and inbox delivery are fakes.
package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func newArtifactFixture(t *testing.T) (*eventFixture, agentstore.SandboxClaim) {
	t.Helper()
	f := newHandoffFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sb := &sandboxes.Handler{Store: f.store}
	f.h.ExecOpen, f.h.BrowserSessions, f.h.Files = sb.AdmitExecSession, f.store, files
	queueSandbox(t, f, "open", map[string]any{"action": "open"})
	src := claimExec(t, f, "source")
	finishExec(t, f, src, nextExec(t, f, src, api.SandboxExecActionFileList), map[string]any{})
	return f, src
}

func queueFileCall(t *testing.T, f *eventFixture, thread, op, call string, args any) {
	t.Helper()
	ep := eventEndpoint
	caller := f.caller
	if thread != "worker" {
		ep = receivingEndpoint
		caller.AppID = otherEventApp
	}
	token, code := f.issueAs(t, caller, api.CreateAgentCallbackRequest{EndpointID: ep, ThreadID: thread})
	if code != 201 {
		t.Fatalf("callback %d", code)
	}
	inv := invocation(token, thread, call, args)
	inv["operation"] = "gregale_" + op
	n := len(f.inbox.messages)
	if code := f.invokeAs(t, inv, &caller); code != 200 {
		t.Fatalf("%s: %d", op, code)
	}
	if len(f.inbox.messages) != n {
		t.Fatalf("%s refused: %s", op, resultText(t, f.inbox.messages[n]))
	}
}

func TestArtifactConflictsPreservePendingTransfers(t *testing.T) {
	f, sb := newArtifactFixture(t)
	data := []byte("report")
	args := map[string]string{"session_id": sb.ID, "path": "out/report.bin"}
	queueFileCall(t, f, "worker", "save_artifact", "save", args)
	expectToolCallConflict(t, f, "worker", "save_artifact", "save", map[string]string{"session_id": sb.ID, "path": "other.bin"})
	id := saveFile(t, f, sb, "save", data)
	args["artifact_id"], args["path"] = id, "copy.bin"
	queueFileCall(t, f, "worker", "get_artifact", "copy", args)
	args["path"] = "different.bin"
	expectToolCallConflict(t, f, "worker", "get_artifact", "copy", args)
	expectToolCallConflict(t, f, "worker", "get_artifact", "copy", map[string]string{"artifact_id": id})
	a := nextExec(t, f, sb, api.SandboxExecActionArtifactImport)
	got := finishExec(t, f, sb, a, api.AgentArtifactReceipt{Bytes: int64(len(data)), SHA256: agentartifacts.Digest(data)})
	if got["artifact_id"] != id || got["path"] != "copy.bin" {
		t.Fatal(got)
	}
}

func saveFile(t *testing.T, f *eventFixture, sb agentstore.SandboxClaim, call string, b []byte) string {
	t.Helper()
	ctx := t.Context()
	args := map[string]string{"session_id": sb.ID, "path": "/workspace/out/report.bin"}
	for range 2 {
		queueFileCall(t, f, "worker", "save_artifact", call, args)
	}
	a := nextExec(t, f, sb, api.SandboxExecActionArtifactSave)
	if ok, err := f.store.CanTransferAgentArtifact(ctx, a.ID); err != nil || !ok || a.Args.Exec.Path != "out/report.bin" {
		t.Fatalf("dispatch: %v %v %+v", ok, err, a.Args)
	}
	if err := f.h.Files.Put(ctx, agentartifacts.Key(callbackAccount, a.ID), bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	r := finishExec(t, f, sb, a, api.AgentArtifactReceipt{Bytes: int64(len(b)), SHA256: agentartifacts.Digest(b)})
	if r["artifact_id"] != a.ID || r["name"] != "report.bin" || r["expires_at"] == nil || r["action"] != "save_artifact" || r["sha256"] != agentartifacts.Digest(b) {
		t.Fatalf("save: %v", r)
	}
	if rows, err := f.store.NextSandboxActions(ctx, []string{sb.ID}); err != nil || len(rows) != 0 {
		t.Fatal("duplicate save")
	}
	return a.ID
}

func TestAgentArtifactHandoff(t *testing.T) {
	ctx := t.Context()
	f, src := newArtifactFixture(t)
	for _, op := range []string{"save_artifact", "get_artifact", "list_artifacts", "share_artifact", "delete_artifact"} {
		if !hasTool(t, f.callbackFixture, "gregale_"+op) {
			t.Fatal(op)
		}
	}
	b := []byte{0xff, 0, 0, 10, 42}
	id := saveFile(t, f, src, "save", b)
	ref := map[string]string{"artifact_id": id}
	download := func(app string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("id", id)
		f.h.DownloadAgentArtifact(w, r, callbackAccount, app)
		return w
	}
	if err := f.store.FinishSandbox(ctx, src.ID, src.LeaseToken, agentstore.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	get := f.call(t, "worker", "get_artifact", "get", ref)
	if !strings.Contains(get, "/v1/apps/my-api/agent-artifacts/"+id) || strings.Contains(get, agentartifacts.Key(callbackAccount, id)) {
		t.Fatal(get)
	}
	if w := download(eventApp); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), b) || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download %d", w.Code)
	}
	if download(otherEventApp).Code != 404 {
		t.Fatal("other app read owner download")
	}
	if got := f.call(t, "sibling", "get_artifact", "cross", ref); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	offer := f.call(t, "worker", "handoff", "send", map[string]string{"agent": "other-app", "task": "Inspect file"})
	hid := handoffID(t, offer, "pending")
	thread := "handoff-" + hid
	share := map[string]string{"artifact_id": id, "handoff_id": hid, "expires_in": "30m"}
	if got := f.call(t, "worker", "share_artifact", "early", share); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	f.deliverHandoff(t, 1)
	handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": hid}), "accepted")
	first := f.call(t, "worker", "share_artifact", "share", share)
	if !strings.Contains(first, "expires_at") || f.call(t, "worker", "share_artifact", "share", share) != first {
		t.Fatal(first)
	}
	if got := f.receiveHandoff(t, thread, "list_artifacts", "list", map[string]any{}); !strings.Contains(got, id) || !strings.Contains(got, `"owned":false`) {
		t.Fatal(got)
	}
	for _, op := range []string{"share_artifact", "delete_artifact"} {
		args := ref
		if op == "share_artifact" {
			args = share
		}
		if got := f.receiveHandoff(t, thread, op, "deny-"+op, args); !strings.Contains(got, "No available") {
			t.Fatal(got)
		}
	}
	if got := f.receiveHandoff(t, "sibling", "get_artifact", "foreign", ref); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	queueFileCall(t, f, thread, "sandbox", "open-peer", map[string]string{"action": "open"})
	dst := claimExec(t, f, "dest")
	finishExec(t, f, dst, nextExec(t, f, dst, api.SandboxExecActionFileList), map[string]any{})
	importArgs := map[string]string{"artifact_id": id, "session_id": dst.ID, "path": "in/data.bin"}
	if got := f.call(t, "worker", "get_artifact", "wrong-session", importArgs); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	queueFileCall(t, f, thread, "get_artifact", "import", importArgs)
	a := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(ctx, a.ID); !ok || err != nil || a.Args.Key != id || a.Args.Text != agentartifacts.Digest(b) {
		t.Fatalf("import: %v %v %+v", ok, err, a.Args)
	}
	out := finishExec(t, f, dst, a, api.AgentArtifactReceipt{Bytes: int64(len(b)), SHA256: a.Args.Text})
	if out["path"] != "in/data.bin" || out["artifact_id"] != id {
		t.Fatal(out)
	}
	queueFileCall(t, f, thread, "get_artifact", "waiting", importArgs)
	f.sql(t, `UPDATE agent_artifact_grants SET expires_at=now()-interval '1 second' WHERE artifact_id=$1`, id)
	pending := nextExec(t, f, dst, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(ctx, pending.ID); ok || err != nil {
		t.Fatalf("expired grant on queued import: %v %v", ok, err)
	}
	if got := f.receiveHandoff(t, thread, "get_artifact", "expired", ref); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
	if got := f.call(t, "worker", "delete_artifact", "delete", ref); !strings.Contains(got, `"deleted":true`) {
		t.Fatal(got)
	}
	if download(eventApp).Code != 404 {
		t.Fatal("deleted artifact still downloadable")
	}
	if err := f.h.SweepAgentArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.Files.Get(ctx, agentartifacts.Key(callbackAccount, id)); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("object retained: %v", err)
	}
}

func TestAgentArtifactReturnAndCancellation(t *testing.T) {
	f, _ := newArtifactFixture(t)
	for _, end := range []string{"complete", "cancel"} {
		hid := handoffID(t, f.call(t, "worker", "handoff", "send-"+end, map[string]string{"agent": "other-app", "task": "Build report"}), "pending")
		thread := "handoff-" + hid
		f.deliverHandoff(t, 1)
		link := map[string]string{"handoff_id": hid}
		handoffID(t, f.receiveHandoff(t, thread, "accept_handoff", "accept", link), "accepted")
		f.deliverHandoff(t, 1)
		queueFileCall(t, f, thread, "sandbox", "open", map[string]string{"action": "open"})
		sb := claimExec(t, f, "return-"+end)
		finishExec(t, f, sb, nextExec(t, f, sb, api.SandboxExecActionFileList), map[string]any{})
		queueFileCall(t, f, thread, "save_artifact", "save", map[string]string{"session_id": sb.ID, "path": "report"})
		a := nextExec(t, f, sb, api.SandboxExecActionArtifactSave)
		finishExec(t, f, sb, a, api.AgentArtifactReceipt{SHA256: agentartifacts.Digest(nil)})
		share := map[string]string{"handoff_id": hid, "artifact_id": a.ID, "expires_in": "24h"}
		grant := f.receiveHandoff(t, thread, "share_artifact", "share", share)
		var receipt agentstore.ArtifactGrant
		if json.Unmarshal([]byte(grant), &receipt) != nil || receipt.ID != a.ID || receipt.ExpiresAt.After(f.now.Add(api.AgentHandoffDefaultSeconds*time.Second)) {
			t.Fatalf("grant did not honor handoff deadline: %s", grant)
		}
		if end == "complete" {
			done := map[string]any{"handoff_id": hid, "result": "done", "artifacts": []string{a.ID}}
			handoffID(t, f.receiveHandoff(t, thread, "complete_handoff", "done", done), "completed")
		} else {
			handoffID(t, f.call(t, "worker", "cancel_handoff", "cancel", link), "cancelled")
		}
		got := f.call(t, "worker", "get_artifact", "check-"+end, map[string]string{"artifact_id": a.ID})
		if strings.Contains(got, a.ID) != (end == "complete") || strings.Contains(got, "download_path") {
			t.Fatalf("read after %s: %s", end, got)
		}
		f.deliverHandoff(t, 1)
	}
}

func TestAgentArtifactFailureCleanup(t *testing.T) {
	ctx := t.Context()
	f, sb := newArtifactFixture(t)
	queueFileCall(t, f, "worker", "save_artifact", "badfile", map[string]string{"session_id": sb.ID, "path": "missing"})
	a := nextExec(t, f, sb, api.SandboxExecActionArtifactSave)
	negative := -1
	if err := f.store.FinishSandboxAction(ctx, a.ID, sb.LeaseToken, &negative, []byte("missing file"), agentstore.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	if got := f.call(t, "worker", "list_artifacts", "list", map[string]any{}); !strings.Contains(got, `"artifacts":[]`) {
		t.Fatal(got)
	}
	f.sql(t, `UPDATE sandbox_actions SET finished_at=now()-interval '10 minutes' WHERE id=$1`, a.ID)
	fail := errors.New("temporary storage error")
	err := f.store.SweepAgentArtifacts(ctx, func(_ context.Context, account, id string) error {
		if id != a.ID || account != callbackAccount {
			t.Fatalf("wrong cleanup target %s/%s", account, id)
		}
		return fail
	})
	if !errors.Is(err, fail) {
		t.Fatalf("cleanup: %v", err)
	}
	f.sql(t, `UPDATE agent_artifacts SET sweep_after=now() WHERE id=$1`, a.ID)
	if err := f.h.SweepAgentArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_artifacts WHERE id=$1`, a.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("cleanup retry: %v, rows %d", err, rows)
	}
}

func TestAgentArtifactPagesAndValidation(t *testing.T) {
	f, src := newArtifactFixture(t)
	for i, p := range []string{"../secret", "a/../b", "/tmp/report", ".", "/workspace/."} {
		got := f.call(t, "worker", "save_artifact", fmt.Sprintf("bad-%d", i), map[string]string{"session_id": src.ID, "path": p, "name": "out"})
		if !strings.Contains(got, "under /workspace") {
			t.Fatal(got)
		}
	}
	var ids []string
	for i := 0; i <= api.AgentArtifactPageSize; i++ {
		ids = append(ids, saveFile(t, f, src, fmt.Sprintf("save-%d", i), []byte{byte(i)}))
	}
	first := f.call(t, "worker", "list_artifacts", "page1", map[string]any{})
	var page struct {
		Files  []agentstore.Artifact `json:"artifacts"`
		Before string                `json:"next_before"`
	}
	if json.Unmarshal([]byte(first), &page) != nil || len(page.Files) != api.AgentArtifactPageSize || page.Before != ids[1] {
		t.Fatal(first)
	}
	if second := f.call(t, "worker", "list_artifacts", "page2", map[string]string{"before": page.Before}); !strings.Contains(second, ids[0]) || strings.Contains(second, "next_before") {
		t.Fatal(second)
	}
	f.sql(t, `UPDATE agent_artifacts SET expires_at=now()-interval '1 second',sweep_after=now() WHERE id=$1`, ids[0])
	if got := f.call(t, "worker", "get_artifact", "expired", map[string]string{"artifact_id": ids[0]}); !strings.Contains(got, "No available") {
		t.Fatal(got)
	}
}
