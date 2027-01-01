// adr: 20261218142233 §4 — a tool version's session starts from its
// checkpoint's capture before the shared store holds it, on the capture's
// node; one that node refuses waits for the upload and starts on any node.
// The account's own checkpoints still wait for ready.
package agentd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestToolCheckpointStartsBeforeItsUpload(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := queueSandbox(t, store, 600)
	const local, refused = "55555555-5555-4555-8555-555555555501", "55555555-5555-4555-8555-555555555502"
	fake := &fakeSandboxSchedd{scripts: map[string]string{refused: "full"}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	k := createCheckpoint(t, store, src, "tool")
	if k.Startable {
		t.Fatal("a checkpoint with no capture is startable")
	}
	waitFor(t, "the checkpoint capture", func() bool { return checkpoint(t, store, "tool").Startable })
	if got := checkpoint(t, store, "tool"); got.State != agentstore.SandboxCheckpointSaving {
		t.Fatalf("the checkpoint is %s before its upload", got.State)
	}
	if _, err := startCheckpoint(ctx, store, "tool", 1); !errors.Is(err, agentstore.ErrCheckpointNotReady) {
		t.Fatalf("the account's own checkpoint started before its upload: %v", err)
	}
	const version = "55555555-5555-4555-8555-5555555555aa"
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET tool_version_id=$2 WHERE id=$1`, k.ID, version); err != nil {
		t.Fatal(err)
	}
	begin := func(id string) {
		t.Helper()
		if _, err := store.StartSandboxCheckpoint(ctx, agentstore.SandboxCheckpointStart{AccountID: account, Ref: k.ID, Count: 1,
			SessionID: id, DiskOnly: true, Kind: "ephemeral", ToolVersionID: version, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100}); err != nil {
			t.Fatalf("start before the upload: %v", err)
		}
	}

	begin(local)
	localDone := holdSandbox(t, sbx)
	waitFor(t, "the local start", func() bool { return sandboxState(t, store, local).State == agentstore.SandboxReady })
	if r := lastStart(t, fake, local).GetResume(); !r.GetRequireNode() || r.GetNodeId() == "" || !r.GetDiskOnly() {
		t.Fatalf("start before the upload: resume = %v", r)
	}

	begin(refused)
	if found, err := sbx.ClaimOnce(ctx); err != nil || !found {
		t.Fatalf("claim the start its node refuses: %v %v", found, err)
	}
	waitFor(t, "the refusal", func() bool { return forkLocalRefused(t, pool, refused) })
	if found, err := sbx.ClaimOnce(ctx); err != nil || found {
		t.Fatalf("a refused start was claimed again before the upload: %v %v", found, err)
	}
	fake.mu.Lock()
	captureID := fake.forks[0]
	delete(fake.scripts, refused)
	fake.mu.Unlock()
	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		blobs.blob[key] = []byte("x")
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	refusedDone := holdSandbox(t, sbx)
	waitFor(t, "the start after the upload", func() bool { return sandboxState(t, store, refused).State == agentstore.SandboxReady })
	if r := lastStart(t, fake, refused).GetResume(); r.GetRequireNode() {
		t.Fatalf("start after the upload: resume = %v, want any node", r)
	}
	for _, id := range []string{local, refused, src} {
		if _, err := store.CloseSandbox(ctx, account, id); err != nil {
			t.Fatal(err)
		}
	}
	<-localDone
	<-refusedDone
	<-srcDone
}
