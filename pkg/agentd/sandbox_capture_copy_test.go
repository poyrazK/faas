// adr: 20261218142233 §8 — once the shared store holds a tool version's
// ready checkpoint, agentd has the other nodes copy it; the account's own
// checkpoints, and a failed version's, are not copied.
package agentd_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestToolCaptureIsCopiedAhead(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := queueSandbox(t, store, 600)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	k := createCheckpoint(t, store, src, "tool")
	waitFor(t, "the checkpoint capture", func() bool { return checkpoint(t, store, "tool").CaptureID != "" })
	captureID := checkpoint(t, store, "tool").CaptureID
	serves := func(want bool, why string) {
		t.Helper()
		shape, err := store.SandboxToolCaptureShape(ctx, captureID)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) || (err == nil) != want || want && shape.RAMMB != 1024 {
			t.Fatalf("%s: shape = %+v, %v, want one: %v", why, shape, err, want)
		}
	}
	serves(false, "the account's own checkpoint")

	var version string
	if err := pool.QueryRow(ctx, `WITH t AS (INSERT INTO sandbox_tools (account_id, name) VALUES ($1, 'copied') RETURNING id)
		INSERT INTO sandbox_tool_versions (tool_id, account_id, n, state, step, source_session_id, command, description,
		  input_schema, examples, timeout_sec, progress)
		SELECT t.id, $1, 1, 'publishing', 'examples', $2, '{true}', 'x', '{"type":"object"}', '[]', 60,
		  jsonb_build_object('ready_checkpoint_id', $3::text) FROM t RETURNING id::text`, account, src, k.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET tool_version_id=$2 WHERE id=$1`, k.ID, version); err != nil {
		t.Fatal(err)
	}
	serves(true, "a publishing version's ready checkpoint")
	if n := len(fake.copiedCaptures()); n != 0 {
		t.Fatalf("%d copies before the upload", n)
	}

	// The sweep, which takes over when the upload outlives its watcher,
	// knows the capture's node too.
	waiting, err := store.UnuploadedSandboxForkCaptures(ctx, 10)
	if err != nil || len(waiting) != 1 || waiting[0].ID != captureID || waiting[0].NodeID == "" {
		t.Fatalf("captures waiting for their upload = %+v, %v", waiting, err)
	}

	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		_ = blobs.Put(ctx, key, strings.NewReader("x"))
	}
	waitFor(t, "the copy", func() bool { return len(fake.copiedCaptures()) > 0 })
	if got := fake.copiedCaptures()[0]; got.GetStorageKey() != mem || got.GetAccountId() != account || got.GetNodeId() == "" || got.GetRamMb() != 1024 {
		t.Fatalf("copy = %v", got)
	}

	if _, err := pool.Exec(ctx, `UPDATE sandbox_tool_versions SET state='failed', error_code='example_failed' WHERE id=$1`, version); err != nil {
		t.Fatal(err)
	}
	serves(false, "a failed version")

	// An account's own checkpoint becomes ready and is not copied.
	copies := len(fake.copiedCaptures())
	own := createCheckpoint(t, store, src, "own")
	waitFor(t, "the second capture", func() bool { return checkpoint(t, store, "own").CaptureID != "" })
	ownMem := "snap/sandbox-session-" + account + "/captures/" + checkpoint(t, store, own.ID).CaptureID + "/v2/mem"
	ownSnap := state.Snapshot{StorageKey: ownMem}
	for _, key := range []string{ownMem, state.SnapshotVMStateKey(ownSnap), state.SnapshotDriveKey(ownSnap)} {
		_ = blobs.Put(ctx, key, strings.NewReader("x"))
	}
	waitFor(t, "the own checkpoint ready", func() bool { return checkpoint(t, store, "own").State == agentstore.SandboxCheckpointReady })
	time.Sleep(100 * time.Millisecond)
	if n := len(fake.copiedCaptures()); n != copies {
		t.Fatalf("the account's own checkpoint was copied: %d copies, was %d", n, copies)
	}
	if _, err := store.CloseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	<-srcDone
}
