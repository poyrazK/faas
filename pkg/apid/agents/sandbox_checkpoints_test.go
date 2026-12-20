// adr: 20261214133500 — a checkpoint belongs to one agent thread. It
// survives the source session and can seed independent exec sessions.
package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func checkpointFixture(t *testing.T) *eventFixture {
	t.Helper()
	f := newEventFixture(t, "")
	sb := &sandboxes.Handler{Store: f.store}
	f.h.ExecOpen, f.h.BrowserSessions = sb.AdmitExecSession, f.store
	return f
}

func queueSandbox(t *testing.T, f *eventFixture, id string, args map[string]any) {
	t.Helper()
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	if code != 201 {
		t.Fatalf("callback: %d", code)
	}
	before := len(f.inbox.messages)
	if code := f.invokeAs(t, sandboxInvocation(token, "worker", id, args), &f.caller); code != 200 {
		t.Fatalf("%s returned %d", id, code)
	}
	if len(f.inbox.messages) != before {
		t.Fatalf("%s refused: %s", id, resultText(t, f.inbox.messages[before]))
	}
}

func claimExec(t *testing.T, f *eventFixture, lease string) agentstore.SandboxClaim {
	t.Helper()
	ctx := t.Context()
	claim, ok, err := f.store.ClaimSandbox(ctx, "agentd", lease, time.Minute, func(string) int { return 10 })
	if err != nil || !ok || !claim.Exec {
		t.Fatalf("claim exec session %s: %v, %v, exec %v", lease, ok, err, claim.Exec)
	}
	if err := f.store.MarkSandboxReady(ctx, claim.ID, lease, "node", "vm-"+claim.ID); err != nil {
		t.Fatal(err)
	}
	return claim
}

func nextExec(t *testing.T, f *eventFixture, sb agentstore.SandboxClaim, kind string) agentstore.SandboxAction {
	t.Helper()
	rows, err := f.store.NextSandboxActions(t.Context(), []string{sb.ID})
	if err != nil || len(rows) != 1 || rows[0].Kind != kind {
		t.Fatalf("next %s: %+v, %v", kind, rows, err)
	}
	if ok, err := f.store.StartSandboxAction(t.Context(), rows[0].ID, sb.LeaseToken); err != nil || !ok {
		t.Fatalf("start %s: %v, %v", kind, ok, err)
	}
	return rows[0]
}

func finishExec(t *testing.T, f *eventFixture, sb agentstore.SandboxClaim, a agentstore.SandboxAction, result any) map[string]any {
	t.Helper()
	out, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if err := f.store.FinishSandboxAction(t.Context(), a.ID, sb.LeaseToken, &zero, out, agentstore.SandboxActionKept{}); err != nil {
		t.Fatal(err)
	}
	n := len(f.inbox.messages)
	if got, err := f.h.DeliverSandboxActions(t.Context()); err != nil || got != 1 || len(f.inbox.messages) != n+1 {
		t.Fatalf("delivery: %d, %v, inbox %d", got, err, len(f.inbox.messages))
	}
	return runResult(t, f.inbox.messages[n])
}

func readyArchive(t *testing.T, f *eventFixture, session, id string) agentstore.SandboxSnapshot {
	t.Helper()
	snap, err := f.store.ReserveSandboxSnapshot(t.Context(), agentstore.SnapshotReservation{
		SnapshotID: id, AccountID: callbackAccount, SandboxID: session, MaxBytes: 1 << 20, QuotaBytes: 16 << 20, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.CompleteReservedSandboxSnapshot(t.Context(), id, snap.StorageKey, 42, strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestSandboxCheckpointRoundTrip(t *testing.T) {
	ctx := t.Context()
	f := checkpointFixture(t)
	queueSandbox(t, f, "open", map[string]any{"action": "open", "network": "none", "ram_mb": 1024})
	src := claimExec(t, f, "source")
	list := map[string]any{"entries": []any{map[string]any{"path": "repo"}}}
	finishExec(t, f, src, nextExec(t, f, src, api.SandboxExecActionFileList), list)
	queueSandbox(t, f, "write", map[string]any{"action": "write_file", "session_id": src.ID, "path": "repo", "content": "ok"})
	for range 2 {
		queueSandbox(t, f, "save", map[string]any{"action": "checkpoint", "session_id": src.ID})
	}
	write := nextExec(t, f, src, api.SandboxExecActionFileWrite)
	if rows, err := f.store.NextSandboxActions(ctx, []string{src.ID}); err != nil || len(rows) != 0 {
		t.Fatalf("checkpoint overtook write: %v, %v", rows, err)
	}
	finishExec(t, f, src, write, api.SandboxExecFileWritten{Path: "repo", Bytes: 2})
	a := nextExec(t, f, src, api.SandboxExecActionCheckpoint)
	id := sandboxproto.JobArchiveSnapshotID(src.ID, a.ID)
	if a.Args.CheckpointID != id || a.Args.Exec == nil {
		t.Fatalf("action binding: %+v", a)
	}
	snap := readyArchive(t, f, src.ID, id)
	other := readyArchive(t, f, src.ID, uuid.NewString())
	call := agentstore.SandboxTaskCall{ThreadID: "worker", EndpointID: eventEndpoint, ToolCallID: "direct", IssuedAt: f.now}
	if _, err := f.store.WorkspaceCheckpoints(ctx, callbackAccount, call, id, ""); !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
		t.Fatalf("unfinished action visible: %v", err)
	}
	saved := finishExec(t, f, src, a, api.PersistSandboxWorkspaceResponse{SnapshotID: id, Bytes: 42, Entries: 1, SHA256: strings.Repeat("a", 64), ExpiresAt: snap.ExpiresAt})
	if saved["action"] != "checkpoint" || saved["checkpoint_id"] != id || saved["entry_count"] != float64(1) || saved["bytes"] != float64(42) || saved["expires_at"] == nil {
		t.Fatalf("save receipt: %v", saved)
	}
	if rows, err := f.store.NextSandboxActions(ctx, []string{src.ID}); err != nil || len(rows) != 0 {
		t.Fatalf("duplicate save: %v, %v", rows, err)
	}
	if err := f.store.FinishSandbox(ctx, src.ID, src.LeaseToken, agentstore.SandboxClosed, "closed", ""); err != nil {
		t.Fatal(err)
	}
	text := f.call(t, "worker", "sandbox", "list", map[string]any{"action": "list_checkpoints"})
	if !strings.Contains(text, id) || strings.Contains(text, other.ID) || strings.Contains(text, snap.StorageKey) {
		t.Fatalf("wrong checkpoint list: %s", text)
	}
	if got := f.call(t, "sibling", "sandbox", "other-list", map[string]any{"action": "list_checkpoints"}); !strings.Contains(got, `"checkpoints":[]`) {
		t.Fatalf("sibling saw %s", got)
	}
	for _, op := range []string{"restore", "fork"} {
		if got := f.call(t, "sibling", "sandbox", "other-"+op, map[string]any{"action": op, "checkpoint_id": id}); !strings.Contains(got, "no such ready checkpoint") {
			t.Fatalf("sibling %s: %s", op, got)
		}
	}
	if _, _, err := f.store.CreateExecSession(ctx, agentstore.SandboxAdmission{AccountID: callbackAccount, WorkspaceSnapshotID: other.ID}, call); !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
		t.Fatalf("admission allowed ordinary snapshot: %v", err)
	}
	seen := map[string]bool{src.ID: true}
	for i, op := range []string{"restore", "fork", "fork"} {
		name := fmt.Sprintf("copy-%d", i)
		args := map[string]any{"action": op, "checkpoint_id": id}
		if op == "restore" {
			args["network"] = "registries"
		}
		for range 2 {
			queueSandbox(t, f, name, args)
		}
		child := claimExec(t, f, name)
		if seen[child.ID] || child.WorkspaceKey != snap.StorageKey || child.WorkspaceMissing || child.CredentialsSet != "" ||
			(op == "fork" && (child.Network != src.Network || child.RAMMB != src.RAMMB || child.Preset != src.Preset)) ||
			(op == "restore" && child.Network != "registries") {
			t.Fatalf("bad %s session %s, network %s, workspace missing %v", op, child.ID, child.Network, child.WorkspaceMissing)
		}
		seen[child.ID] = true
		result := finishExec(t, f, child, nextExec(t, f, child, api.SandboxExecActionFileList), list)
		if result["action"] != op || result["checkpoint_id"] != id || result["session_id"] != child.ID || result["entries"] == nil {
			t.Fatalf("%s: %v", op, result)
		}
	}
	if _, ok, err := f.store.ClaimSandbox(ctx, "agentd", "extra", time.Minute, func(string) int { return 10 }); err != nil || ok {
		t.Fatalf("retried call admitted extra session: %v, %v", ok, err)
	}
	revokedAt, err := f.store.RevokeCallbacks(ctx, callbackAccount, eventEndpoint, "worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.WorkspaceCheckpoints(ctx, callbackAccount, call, id, ""); !errors.Is(err, agentstore.ErrSnapshotUnavailable) {
		t.Fatalf("revoked caller can read checkpoint: %v", err)
	}
	call.IssuedAt = revokedAt.Add(time.Second)
	if rows, err := f.store.WorkspaceCheckpoints(ctx, callbackAccount, call, id, ""); err != nil || len(rows) != 1 {
		t.Fatalf("fresh callback for the same thread lost checkpoint: %v", err)
	}
}

func TestSandboxCheckpointPagesAndRetention(t *testing.T) {
	f := checkpointFixture(t)
	queueSandbox(t, f, "open", map[string]any{"action": "open"})
	src := claimExec(t, f, "pages")
	finishExec(t, f, src, nextExec(t, f, src, api.SandboxExecActionFileList), map[string]any{})
	var ids []string
	for i := 0; i < api.SandboxCheckpointPageSize+1; i++ {
		queueSandbox(t, f, fmt.Sprintf("save-%d", i), map[string]any{"action": "checkpoint", "session_id": src.ID})
		a := nextExec(t, f, src, api.SandboxExecActionCheckpoint)
		snap := readyArchive(t, f, src.ID, a.Args.CheckpointID)
		ids = append(ids, snap.ID)
		finishExec(t, f, src, a, api.PersistSandboxWorkspaceResponse{SnapshotID: snap.ID, Bytes: 42, ExpiresAt: snap.ExpiresAt})
	}
	first := f.call(t, "worker", "sandbox", "page-one", map[string]any{"action": "list_checkpoints"})
	var page struct {
		Rows   []agentstore.WorkspaceCheckpoint `json:"checkpoints"`
		Before string                           `json:"next_before"`
	}
	if json.Unmarshal([]byte(first), &page) != nil || len(page.Rows) != api.SandboxCheckpointPageSize || page.Rows[0].ID != ids[len(ids)-1] || page.Before != ids[1] || strings.Contains(first, "Boot") {
		t.Fatalf("first page: %s", first)
	}
	second := f.call(t, "worker", "sandbox", "page-two", map[string]any{"action": "list_checkpoints", "before": page.Before})
	if !strings.Contains(second, ids[0]) || strings.Contains(second, ids[1]) || strings.Contains(second, "next_before") {
		t.Fatalf("second page: %s", second)
	}
	if err := f.store.RequestSandboxSnapshotDelete(t.Context(), callbackAccount, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE sandbox_workspace_snapshots SET expires_at=now()-interval '1 second' WHERE id=$1::text::uuid`, ids[1]); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids[:2] {
		if got := f.call(t, "worker", "sandbox", "restore-"+id, map[string]any{"action": "restore", "checkpoint_id": id}); !strings.Contains(got, "no such ready checkpoint") {
			t.Fatalf("deleted or expired checkpoint restored: %s", got)
		}
	}
}
