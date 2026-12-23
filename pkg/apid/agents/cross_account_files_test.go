package agents_test

// ADR-20261218143724 slice 3d, against migrated Postgres: files cross
// accounts as read-only copies in the reader's storage prefix.
import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func readObject(t *testing.T, f *eventFixture, account, id string) []byte {
	t.Helper()
	r, err := f.h.Files.Get(t.Context(), agentartifacts.Key(account, id))
	if err != nil {
		t.Fatalf("object %s/%s: %v", account, id, err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// partnerFile records a file the receiving thread saved in the partner
// account, as a finished save would.
func partnerFile(t *testing.T, f *eventFixture, session, hid string, b []byte) string {
	t.Helper()
	ctx := t.Context()
	id, thread := uuid.NewString(), "handoff-"+hid
	var org, acct string
	var rev int64
	if err := f.pool.QueryRow(ctx, `SELECT recipient_org, recipient_account, recipient_revision FROM agent_handoffs WHERE id = $1`, hid).
		Scan(&org, &acct, &rev); err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(api.AgentArtifactReceipt{Bytes: int64(len(b)), SHA256: agentartifacts.Digest(b)})
	f.sql(t, `INSERT INTO agent_artifacts (id,account_id,app_id,endpoint_id,thread_id,issuer_org,issuer_account,issuer_revision,name,expires_at,sweep_after)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'review.md',now()+interval '1 day',now()+interval '1 day')`, id, partnerAccount, partnerApp, partnerEndpoint, thread, org, acct, rev)
	f.sql(t, `INSERT INTO sandbox_actions (id,session_id,account_id,seq,kind,endpoint_id,thread_id,tool_call_id,issued_at,state,exit_code,output,finished_at)
	 VALUES ($1,$2,$3,1000+(SELECT count(*) FROM sandbox_actions),'artifact_save',$4,$5,'save',now(),'done',0,$6,now())`, id, session, partnerAccount, partnerEndpoint, thread, receipt)
	if err := f.h.Files.Put(ctx, agentartifacts.Key(partnerAccount, id), bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCrossAccountFiles(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sb := &sandboxes.Handler{Store: f.store}
	f.h.ExecOpen, f.h.BrowserSessions, f.h.Files = sb.AdmitExecSession, f.store, files
	queueSandbox(t, f, "open", map[string]any{"action": "open"})
	src := claimExec(t, f, "source")
	finishExec(t, f, src, nextExec(t, f, src, api.SandboxExecActionFileList), map[string]any{})
	f.h.CrossAccountReleased = func(context.Context, state.Account, string) bool { return true }
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Skills: []api.AgentCardSkill{
		{ID: "review", Description: "Review a contract.", Output: &api.AgentSkillOutput{Publications: []string{"review"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0); err != nil {
		t.Fatal(err)
	}
	deliver := func() {
		t.Helper()
		if _, err := f.h.DeliverHandoffs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	data := []byte("the NDA, redlined")
	input := saveFile(t, f, src, "save", data)

	hid := handoffID(t, f.call(t, "worker", "handoff", "offer", map[string]any{"agent": "partner", "task": "Review the NDA", "skill": "review",
		"required_artifacts": []string{"review"}}), "pending")
	share := map[string]string{"artifact_id": input, "handoff_id": hid}
	if text := f.call(t, "worker", "share_artifact", "early", share); strings.Contains(text, "shared_as") {
		t.Fatalf("shared before acceptance: %s", text)
	}
	deliver()
	thread := "handoff-" + hid
	handoffID(t, f.partnerCall(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": hid}), "accepted")
	deliver()

	// The caller shares an input: the receiver gets its own read-only copy.
	copyID := agentstore.ArtifactCopyID(hid, input)
	for range 2 {
		if text := f.call(t, "worker", "share_artifact", "share", share); !strings.Contains(text, `"shared_as":"`+copyID+`"`) {
			t.Fatalf("share: %s", text)
		}
	}
	if got := readObject(t, f, partnerAccount, copyID); !bytes.Equal(got, data) {
		t.Fatalf("copy bytes: %q", got)
	}
	// Once the copy's own time is up, sharing again stores it again. While
	// the cleanup is still removing it, the caller is told to wait.
	f.sql(t, `UPDATE agent_artifacts SET expires_at = now() - interval '1 minute' WHERE id = $1`, copyID)
	if err := files.Delete(ctx, agentartifacts.Key(partnerAccount, copyID)); err != nil {
		t.Fatal(err)
	}
	if text := f.call(t, "worker", "share_artifact", "renew", share); !strings.Contains(text, `"shared_as":"`+copyID+`"`) {
		t.Fatalf("share after expiry: %s", text)
	}
	if got := readObject(t, f, partnerAccount, copyID); !bytes.Equal(got, data) {
		t.Fatalf("renewed copy bytes: %q", got)
	}
	f.sql(t, `UPDATE agent_artifacts SET deleted_at = now() WHERE id = $1`, copyID)
	if text := f.call(t, "worker", "share_artifact", "removing", share); !strings.Contains(text, "is being removed") {
		t.Fatalf("share during cleanup: %s", text)
	}
	f.sql(t, `UPDATE agent_artifacts SET deleted_at = NULL WHERE id = $1`, copyID)
	list := f.partnerCall(t, thread, "list_artifacts", "list", map[string]any{})
	if !strings.Contains(list, copyID) || !strings.Contains(list, `"owned":false`) || strings.Contains(list, input) {
		t.Fatalf("receiver list: %s", list)
	}
	if text := f.partnerCall(t, thread, "share_artifact", "onward", map[string]string{"artifact_id": copyID, "handoff_id": hid}); strings.Contains(text, "shared_as") {
		t.Fatalf("a copy was shared onward: %s", text)
	}
	if text := f.partnerCall(t, thread, "delete_artifact", "delete", map[string]string{"artifact_id": copyID}); strings.Contains(text, `"deleted":true`) {
		t.Fatalf("the reader deleted a copy: %s", text)
	}
	var by string
	if err := f.pool.QueryRow(ctx, `SELECT copied_by_account::text FROM agent_artifacts WHERE id = $1 AND account_id = $2`, copyID, partnerAccount).Scan(&by); err != nil || by != callbackAccount {
		t.Fatalf("copy counted against %q: %v", by, err)
	}

	// The receiver completes with a file: the caller reads a copy.
	done := map[string]any{"handoff_id": hid, "result": "Reviewed.", "files": map[string]string{"review": input}}
	if text := f.partnerCall(t, thread, "complete_handoff", "bad", done); !strings.Contains(text, `"completed":false`) {
		t.Fatalf("completed with a file the receiver does not own: %s", text)
	}
	review := []byte("looks fine")
	own := partnerFile(t, f, src.ID, hid, review)
	done["files"] = map[string]string{"review": own}
	back := agentstore.ArtifactCopyID(hid, own)
	for range 2 {
		if text := f.partnerCall(t, thread, "complete_handoff", "done", done); !strings.Contains(text, `"completed"`) || strings.Contains(text, `"completed":false`) {
			t.Fatalf("complete: %s", text)
		}
	}
	deliver()
	got := f.call(t, "worker", "get_handoff", "read", map[string]string{"handoff_id": hid})
	if !strings.Contains(got, back) || strings.Contains(got, own) {
		t.Fatalf("the caller's result does not name its copy: %s", got)
	}
	if b := readObject(t, f, callbackAccount, back); !bytes.Equal(b, review) {
		t.Fatalf("returned copy bytes: %q", b)
	}
	if text := f.call(t, "worker", "get_artifact", "get-back", map[string]string{"artifact_id": back}); !strings.Contains(text, `"owned":false`) {
		t.Fatalf("caller reads the copy: %s", text)
	}

	// A cancelled handoff hides its copies; the sweep removes them.
	hid2 := handoffID(t, f.call(t, "worker", "handoff", "offer2", map[string]any{"agent": "partner", "task": "Again", "skill": "review"}), "pending")
	deliver()
	handoffID(t, f.partnerCall(t, "handoff-"+hid2, "accept_handoff", "accept2", map[string]string{"handoff_id": hid2}), "accepted")
	deliver()
	if text := f.call(t, "worker", "share_artifact", "share2", map[string]string{"artifact_id": input, "handoff_id": hid2}); !strings.Contains(text, "shared_as") {
		t.Fatalf("second share: %s", text)
	}
	copy2 := agentstore.ArtifactCopyID(hid2, input)
	f.call(t, "worker", "cancel_handoff", "cancel2", map[string]string{"handoff_id": hid2})
	if text := f.partnerCall(t, "handoff-"+hid2, "list_artifacts", "list2", map[string]any{}); strings.Contains(text, copy2) {
		t.Fatalf("a cancelled handoff's copy is still listed: %s", text)
	}
	if err := f.h.SweepAgentArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.Files.Get(ctx, agentartifacts.Key(partnerAccount, copy2)); err == nil {
		t.Fatal("the sweep kept a cancelled handoff's copy")
	}
}
