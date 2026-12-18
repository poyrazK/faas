// adr: 20261122132055 memory delta amendment — a restored session's next
// pause names the capture it was restored from as its memory delta base;
// agentd records the base vmmd used, keeps the base while a capture names
// it, counts the base in the capture's durability, and the sweep deletes
// the chain once the session ends.
package agentd_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

func TestPausedSandboxCaptureChainsAMemoryDelta(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	memKey := func(capture string) string {
		return "snap/sandbox-session-" + account + "/captures/" + capture + "/v2/mem"
	}
	upload := func(capture string) {
		snap := state.Snapshot{StorageKey: memKey(capture)}
		for _, key := range []string{snap.StorageKey, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap), state.SnapshotBackingKey(snap)} {
			blobs.blob[key] = []byte("x")
		}
	}
	pauseAndWait := func(done <-chan bool) {
		t.Helper()
		if _, err := store.PauseSandbox(ctx, account, id); err != nil {
			t.Fatal(err)
		}
		if !<-done {
			t.Fatal("nothing was claimed")
		}
	}
	deltaOf := func(capture string) (base string, depth int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT coalesce(delta_base::text, ''), delta_depth FROM sandbox_session_captures WHERE id=$1`,
			capture).Scan(&base, &depth); err != nil {
			t.Fatal(err)
		}
		return base, depth
	}

	// A cold-started session's first pause names no base.
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	pauseAndWait(done)
	first := fake.pauses[0]
	if fake.pauseBases[0] != "" {
		t.Fatalf("a cold-started session's pause named base %q", fake.pauseBases[0])
	}
	if base, depth := deltaOf(first); base != "" || depth != 0 {
		t.Fatalf("first capture delta = %q %d", base, depth)
	}
	upload(first)

	// Restored from it, the next pause names it, and agentd records the base
	// vmmd used one deeper in the chain.
	if _, err := store.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	pauseAndWait(done)
	second := fake.pauses[1]
	if fake.pauseBases[1] != memKey(first) {
		t.Fatalf("second pause named base %q, want %q", fake.pauseBases[1], memKey(first))
	}
	if base, depth := deltaOf(second); base != first || depth != 1 {
		t.Fatalf("second capture delta = %q %d, want %q 1", base, depth, first)
	}

	// The used first capture stays: the second's memory rebuilds from it.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := blobs.blob[memKey(first)]; !ok {
		t.Fatal("the sweep deleted a capture another names as its delta base")
	}

	// The second capture is remote only once the store holds its base too.
	upload(second)
	backups, _ := fake.volumeState()
	blobs.blob[volbackup.ManifestKey(account, id, backups[len(backups)-1])] = []byte("{}")
	delete(blobs.blob, memKey(first))
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sb := sandboxState(t, store, id); sb.Durability != "node" {
		t.Fatalf("durability %q without the delta base uploaded", sb.Durability)
	}
	blobs.blob[memKey(first)] = []byte("x")
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sb := sandboxState(t, store, id); sb.Durability != "remote" {
		t.Fatalf("durability %q with the chain uploaded", sb.Durability)
	}

	// Once the session ends, the sweep deletes the whole chain.
	if _, err := store.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	for range 3 {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for key := range blobs.blob {
		if strings.Contains(key, first) || strings.Contains(key, second) {
			t.Fatalf("the ended session's %s was kept", key)
		}
	}
}

func TestPausedSandboxDeltaChainIsBounded(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.PauseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	// The capture sits at the bound: the next pause starts a new chain.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_captures SET delta_base=gen_random_uuid(), delta_depth=8 WHERE id=$1`,
		fake.pauses[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.PauseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	if fake.pauseBases[1] != "" {
		t.Fatalf("a pause over a full chain named base %q", fake.pauseBases[1])
	}
}
