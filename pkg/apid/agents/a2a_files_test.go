package agents_test

// ADR-20261218143724 slice 5b-2: file parts of A2A tasks, against migrated
// Postgres.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// failingPuts is a storage backend that is down for writes.
type failingPuts struct{ storage.StorageBackend }

func (failingPuts) Put(context.Context, string, io.Reader) error { return errors.New("storage down") }

func TestA2AFiles(t *testing.T) {
	f, _ := newCrossAccountFixture(t)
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
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Accepts: []string{"handoffs", "a2a"},
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract.", Output: &api.AgentSkillOutput{Publications: []string{"review.md"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 4}); err != nil {
		t.Fatal(err)
	}
	caller := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Account: callbackAccount}}
	deliver := func() {
		t.Helper()
		if _, err := deliverAll(ctx, f.h); err != nil {
			t.Fatal(err)
		}
	}

	// A raw file part becomes an input file in the receiving account.
	nda := []byte("the NDA, as signed")
	send := func(id string, parts ...map[string]any) (map[string]any, int) {
		return caller.rpc("SendMessage", map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER",
			"parts": append([]map[string]any{{"text": "Review the attached NDA"}}, parts...)}, "configuration": map[string]any{"returnImmediately": true}})
	}
	part := map[string]any{"raw": nda, "filename": "../nda.txt", "mediaType": "text/plain"}
	if _, code := send("u1", map[string]any{"url": "https://example.com/x.pdf"}); code != -32005 {
		t.Fatalf("a URL part: %d", code)
	}
	if _, code := send("d1", part, part); code != -32005 {
		t.Fatalf("two parts with one name: %d", code)
	}
	res, code := send("m1", part)
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)
	if _, code := send("m1", part); code != 0 {
		t.Fatalf("resend: %d", code)
	}
	var fileID string
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT min(id::text), count(*) FROM agent_artifacts WHERE copy_handoff_id = $1 AND name = 'nda.txt' AND account_id = $2`,
		id, partnerAccount).Scan(&fileID, &n); err != nil || n != 1 {
		t.Fatalf("input file rows: %d %v", n, err)
	}
	if got := readObject(t, f, partnerAccount, fileID); !bytes.Equal(got, nda) {
		t.Fatalf("input bytes: %q", got)
	}
	var counted int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_artifacts f JOIN sandbox_actions a ON a.id = f.id WHERE f.id = $1`, fileID).Scan(&counted); err != nil || counted != 0 {
		t.Fatalf("an input file counts against the quota: %d %v", counted, err)
	}

	// A task whose file could not be stored is not offered until the caller
	// resends the message and the file is there.
	f.h.Files = failingPuts{files}
	if _, code := send("m2", part); code != -32603 {
		t.Fatalf("send with failing storage: %d", code)
	}
	var late string
	if err := f.pool.QueryRow(ctx, `SELECT id::text FROM agent_handoffs WHERE a2a_consumer_id IS NOT NULL AND id <> $1`, id).Scan(&late); err != nil {
		t.Fatal(err)
	}
	offered := func() bool {
		return slices.ContainsFunc(f.inbox.messages, func(m state.ManagedRealtimeChannelMessage) bool { return strings.Contains(string(m.Data), late) })
	}
	deliver()
	if offered() {
		t.Fatal("offered before its file was stored")
	}
	f.h.Files = files
	if _, code := send("m2", part); code != 0 {
		t.Fatalf("resend: %d", code)
	}
	deliver()
	if !offered() {
		t.Fatal("not offered once its file was stored")
	}

	// The accepting thread sees and lists it; it cannot delete it.
	deliver()
	thread := "handoff-" + id
	if text := f.partnerCall(t, thread, "get_handoff", "read", map[string]string{"handoff_id": id}); !strings.Contains(text, `"input_files":[{"name":"nda.txt","artifact_id":"`+fileID) {
		t.Fatalf("the receiver's view: %s", text)
	}
	handoffID(t, f.partnerCall(t, thread, "accept_handoff", "accept", map[string]string{"handoff_id": id}), "accepted")
	if list := f.partnerCall(t, thread, "list_artifacts", "list", map[string]any{}); !strings.Contains(list, fileID) || !strings.Contains(list, `"owned":false`) {
		t.Fatalf("receiver list: %s", list)
	}
	if text := f.partnerCall(t, "handoff-other", "list_artifacts", "list2", map[string]any{}); strings.Contains(text, fileID) {
		t.Fatalf("another thread lists the input: %s", text)
	}

	// Completion files are links on the caller's authenticated route.
	review := []byte("# Review\nLooks fine.")
	own := partnerFile(t, f, src.ID, id, review)
	done := map[string]any{"handoff_id": id, "result": "Reviewed.", "files": map[string]string{"review.md": own}}
	if text := f.partnerCall(t, thread, "complete_handoff", "done", done); strings.Contains(text, `"completed":false`) {
		t.Fatalf("complete: %s", text)
	}
	deliver()
	res, _ = caller.rpc("GetTask", map[string]any{"id": id})
	body, _ := json.Marshal(res)
	link := "https://api.example.test/v1/a2a/agents/partner/tasks/" + id + "/files/review.md"
	if !strings.Contains(string(body), `"TASK_STATE_COMPLETED"`) || !strings.Contains(string(body), `"url":"`+link+`"`) {
		t.Fatalf("completed task: %s", body)
	}
	w := caller.do("GET", "/tasks/"+id+"/files/review.md", nil, true)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), review) || !strings.Contains(w.Header().Get("Content-Disposition"), "review.md") {
		t.Fatalf("download: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w := caller.do("GET", "/tasks/"+id+"/files/other.md", nil, true); w.Code != http.StatusNotFound {
		t.Fatalf("an unknown file: %d", w.Code)
	}
	other := a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Consumer: "00000000-0000-4000-8000-000000000001"}}
	if w := other.do("GET", "/tasks/"+id+"/files/review.md", nil, true); w.Code == http.StatusOK {
		t.Fatalf("another caller downloaded: %d", w.Code)
	}
	if list := f.partnerCall(t, thread, "list_artifacts", "list3", map[string]any{}); strings.Contains(list, fileID) {
		t.Fatalf("an input file outlived acceptance: %s", list)
	}
}
