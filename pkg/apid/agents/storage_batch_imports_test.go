// adr: 20261217111000
package agents_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentStorageBatchImport(t *testing.T) {
	f, sb := newArtifactFixture(t)
	s, _, c, token := setupArtifactStorage(t, f, eventEndpoint, "worker")
	peer, code := f.issueAs(t, *c, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "sibling"})
	if code != 201 {
		t.Fatal(code)
	}
	large := bytes.Repeat([]byte{0xff}, api.AgentArtifactMaxBytes-16)
	small := bytes.Repeat([]byte{0}, 16)
	version := uuid.NewString()
	calls := 0
	s.read = func(q api.ObjectSyncHeadTarget) ([]byte, error) {
		calls++
		switch q.Key {
		case "large":
			if q.VersionID != version {
				t.Fatal("immutable source selector was lost")
			}
			return large, nil
		case "missing":
			return nil, state.ErrNotFound
		case "over-limit":
			return make([]byte, 17), nil
		case "fits":
			return small, nil
		default:
			t.Fatal("unexpected object", q.Key)
			return nil, state.ErrNotFound
		}
	}
	const start, check = "gregale_import_objects", "gregale_get_object_import_batch"
	invoke := func(token, thread, id, op string, args map[string]any) (string, int) {
		t.Helper()
		inv := invocation(token, thread, id, args)
		inv["operation"] = op
		n := len(f.inbox.messages)
		code := f.invokeAs(t, inv, c)
		if len(f.inbox.messages) == n {
			return "", code
		}
		if len(f.inbox.messages) != n+1 {
			t.Fatalf("%s posted multiple results", op)
		}
		return resultText(t, f.inbox.messages[n]), code
	}
	entries := []map[string]any{
		{"key": "large", "version_id": version, "path": "/workspace/out/large.bin"},
		{"key": "missing", "path": "out/missing.bin"},
		{"key": "over-limit", "path": "out/too-large.bin"},
		{"key": "fits", "path": "out/small.bin"},
	}
	args := map[string]any{"bucket_id": s.b.ID, "session_id": sb.ID, "items": entries}
	invalidEntries := []any{
		[]map[string]any{},
		append(append([]map[string]any{}, entries...), entries[0]),
		[]map[string]any{{"key": "fits", "path": "out"}, entries[0]},
		[]map[string]any{{"key": "fits", "path": "../outside"}},
		[]map[string]any{{"key": "fits", "path": "out/large.bin"}, entries[0]},
		[]map[string]any{{"key": "postgres-backups/a", "path": "out/db"}},
		[]map[string]any{{"key": "fits", "path": "out/entry", "url": "https://example.test"}},
	}
	for _, invalid := range invalidEntries {
		bad := maps.Clone(args)
		bad["items"] = invalid
		if body, code := invoke(token, "worker", uuid.NewString(), start, bad); code != 200 || !strings.Contains(body, "Invalid or unavailable") {
			t.Fatalf("invalid items HTTP %d: %s", code, body)
		}
	}
	if body, code := invoke(peer, "sibling", "foreign-start", start, args); code != 200 || !strings.Contains(body, "unavailable") {
		t.Fatal(code, body)
	}
	if calls != 0 {
		t.Fatal("a refused batch fetched files")
	}
	assertReceipt := func(body string, code int, statuses ...string) agentstore.ObjectImportBatchReceipt {
		t.Helper()
		var got agentstore.ObjectImportBatchReceipt
		if code != 200 || json.Unmarshal([]byte(body), &got) != nil || got.BatchID == "" || len(got.Items) != len(statuses) ||
			strings.Contains(body, "action_id") || strings.Contains(body, "private-") {
			t.Fatal(code, body)
		}
		for i, item := range got.Items {
			if item.Index != i+1 || item.Status != statuses[i] {
				t.Fatal(body)
			}
		}
		return got
	}
	first, code := invoke(token, "worker", "batch", start, args)
	accepted := assertReceipt(first, code, "queued", "unavailable", "byte_limit", "queued")
	if *accepted.Items[0].Bytes+*accepted.Items[3].Bytes != api.AgentArtifactMaxBytes ||
		accepted.Items[3].SHA256 != agentartifacts.Digest(small) || calls != 4 {
		t.Fatal(first, calls)
	}
	ref := map[string]any{"batch_id": accepted.BatchID}
	if body, code := invoke(peer, "sibling", "foreign-status", check, ref); code != 200 || !strings.Contains(body, "unavailable") {
		t.Fatal(code, body)
	}
	poll := func(statuses ...string) {
		t.Helper()
		body, code := invoke(token, "worker", uuid.NewString(), check, ref)
		if got := assertReceipt(body, code, statuses...); got.BatchID != accepted.BatchID {
			t.Fatal(body)
		}
	}
	for i, path := range []string{"out/large.bin", "out/small.bin"} {
		a := nextExec(t, f, sb, api.SandboxExecActionArtifactImport)
		if a.Args.Exec.Path != path {
			t.Fatal(a.Args.Exec.Path)
		}
		if allowed, err := f.store.CanTransferAgentArtifact(t.Context(), a.ID); err != nil || !allowed {
			t.Fatal(allowed, err)
		}
		staged, err := agentartifacts.Read(t.Context(), f.h.Files, callbackAccount, a.ID, a.Args.Text)
		if err != nil || !bytes.Equal(staged, [][]byte{large, small}[i]) {
			t.Fatal("staged content mismatch", err)
		}
		exit, raw := 1, []byte("private-worker-error")
		if i == 0 {
			poll("running", "unavailable", "byte_limit", "queued")
			exit = 0
			raw, _ = json.Marshal(api.AgentArtifactReceipt{Bytes: int64(len(staged)), SHA256: agentartifacts.Digest(staged)})
		}
		if err := f.store.FinishSandboxAction(t.Context(), a.ID, sb.LeaseToken, &exit, raw, agentstore.SandboxActionKept{}); err != nil {
			t.Fatal(err)
		}
	}
	poll("imported", "unavailable", "byte_limit", "failed")
	if n, err := f.h.DeliverSandboxActions(t.Context()); err != nil || n != 0 {
		t.Fatalf("batch item callback deliveries %d, %v", n, err)
	}
	if body, code := invoke(token, "worker", "batch", start, args); code != 200 || body != "" || calls != 4 {
		t.Fatal("batch replay called storage again or changed the receipt", code, body, calls)
	}
	bad := maps.Clone(args)
	bad["items"] = entries[1:]
	if _, code := invoke(token, "worker", "batch", start, bad); code != 409 || calls != 4 {
		t.Fatalf("changed batch replay HTTP %d, reads %d", code, calls)
	}
	if actions, err := f.store.NextSandboxActions(t.Context(), []string{sb.ID}); err != nil || len(actions) != 0 {
		t.Fatal("unexpected sandbox actions", actions, err)
	}
}
