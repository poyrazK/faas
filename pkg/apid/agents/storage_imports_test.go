// adr: 20261217094200
package agents_test

import (
	"bytes"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentStorageImportObject(t *testing.T) {
	f, sb := newArtifactFixture(t)
	s, _, caller, token := setupArtifactStorage(t, f, eventEndpoint, "worker")
	foreignToken, code := f.issueAs(t, *caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "sibling"})
	if code != 201 {
		t.Fatal(code)
	}
	data := bytes.Repeat([]byte{0xff, 0, 1, 2}, api.AgentArtifactMaxBytes/4)
	version := uuid.NewString()
	args := map[string]any{"bucket_id": s.b.ID, "key": "report/data", "version_id": version,
		"session_id": sb.ID, "path": "/workspace/input/report"}
	reads := 0
	s.read = func(target api.ObjectSyncHeadTarget) ([]byte, error) {
		reads++
		if target.Key != "report/data" || target.VersionID != version {
			t.Fatal(target)
		}
		return data, nil
	}
	invoke := func(token, thread, id string, a map[string]any) int {
		t.Helper()
		inv := invocation(token, thread, id, a)
		inv["operation"] = "gregale_import_object"
		return f.invokeAs(t, inv, caller)
	}
	reject := func(grant, thread string, a map[string]any) {
		t.Helper()
		n := len(f.inbox.messages)
		if code := invoke(grant, thread, uuid.NewString(), a); code != 200 || len(f.inbox.messages) != n+1 ||
			!strings.Contains(resultText(t, f.inbox.messages[n]), "unavailable") {
			t.Fatalf("expected refusal, got HTTP %d and %d results", code, len(f.inbox.messages)-n)
		}
	}
	for field, value := range map[string]any{"path": "/workspace/../etc/file", "key": "postgres-backups/db", "url": "https://example.test/file",
		"bucket_id": uuid.NewString(), "version_id": "null"} {
		bad := maps.Clone(args)
		bad[field] = value
		reject(token, "worker", bad)
	}
	s.b.PublicRead = true
	reject(token, "worker", args)
	s.b.PublicRead = false
	reject(foreignToken, "sibling", args)
	if reads != 0 {
		t.Fatal("refused import read bytes")
	}
	if code := invoke(token, "worker", "import", args); code != 200 {
		t.Fatal(code)
	}
	if code := invoke(token, "worker", "import", args); code != 200 || reads != 1 {
		t.Fatalf("identical replay returned %d and read %d times", code, reads)
	}
	changed := maps.Clone(args)
	changed["key"] = "different"
	if code := invoke(token, "worker", "import", changed); code != 409 || reads != 1 {
		t.Fatalf("changed replay returned %d and read %d times", code, reads)
	}
	action := nextExec(t, f, sb, api.SandboxExecActionArtifactImport)
	if allowed, err := f.store.CanTransferAgentArtifact(t.Context(), action.ID); err != nil || !allowed {
		t.Fatal(allowed, err)
	}
	if action.Args.Exec.Path != "input/report" {
		t.Fatal(action.Args.Exec.Path)
	}
	copied, err := agentartifacts.Read(t.Context(), f.h.Files, callbackAccount, action.Args.Key, action.Args.Text)
	if err != nil || !bytes.Equal(copied, data) {
		t.Fatal("staged data differs", err)
	}
	receipt := api.AgentArtifactReceipt{Bytes: int64(len(data)), SHA256: agentartifacts.Digest(data)}
	out := finishExec(t, f, sb, action, receipt)
	if out["action"] != "import_object" || out["sha256"] != receipt.SHA256 || out["path"] != "input/report" || out["artifact_id"] != nil {
		t.Fatal(out)
	}
	if _, err := f.store.ArtifactDownload(t.Context(), callbackAccount, eventApp, action.ID, true); err == nil {
		t.Fatal("imported object appeared in artifact downloads")
	}
	f.sql(t, "UPDATE sandbox_actions SET finished_at=now()-interval '6 minutes' WHERE id=$1", action.ID)
	if err := f.h.SweepAgentArtifacts(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := agentartifacts.Read(t.Context(), f.h.Files, callbackAccount, action.ID, receipt.SHA256); err == nil {
		t.Fatal("temporary file survived cleanup")
	}
	s.read = func(api.ObjectSyncHeadTarget) ([]byte, error) { return nil, state.ErrNotFound }
	reject(token, "worker", args)
	if actions, err := f.store.NextSandboxActions(t.Context(), []string{sb.ID}); err != nil || len(actions) != 0 {
		t.Fatal("unexpected sandbox actions", actions, err)
	}
}
