// adr: 20261224185300 — a filesystem pause keeps the session's disk alone:
// its capture is whole in the shared store with its drive (and volume
// backup) only, the resume and a fork boot that disk, and the sweep deletes
// it once used. A node that kept the memory instead says so, and the session
// then resumes as from a full pause.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// pauseFilesystem runs a new persistent session and pauses its disk alone.
func pauseFilesystem(t *testing.T, store *agentstore.Store, sbx *agentd.Sandboxes, id string) agentstore.Sandbox {
	t.Helper()
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if _, err := store.PauseSandboxFilesystem(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	sb := sandboxState(t, store, id)
	if sb.State != agentstore.SandboxPaused {
		t.Fatalf("session = %s, want paused", sb.State)
	}
	return sb
}

func TestFilesystemPauseResumesFromTheDisk(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	if sb := pauseFilesystem(t, store, sbx, id); sb.PauseMode != api.SandboxPauseFilesystem || sb.Durability != "node" {
		t.Fatalf("paused = mode %q durability %q", sb.PauseMode, sb.Durability)
	}
	mem := "snap/sandbox-session-" + account + "/captures/" + fake.pauses[0] + "/v2/mem"
	drive := state.SnapshotDriveKey(state.Snapshot{StorageKey: mem})
	backups, _ := fake.volumeState()
	blobs.blob[drive] = []byte("x")
	blobs.blob[volbackup.ManifestKey(account, id, backups[len(backups)-1])] = []byte("{}")
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sb := sandboxState(t, store, id); sb.Durability != "remote" {
		t.Fatalf("durability %q with the drive and volume backup uploaded", sb.Durability)
	}
	// Growing the volume keeps the capture: it holds no memory of the old
	// size.
	if grown, err := store.GrowPausedSandboxVolume(ctx, account, id, 20); err != nil || !grown {
		t.Fatalf("grow = %v, %v", grown, err)
	}
	if _, err := store.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	start := fake.starts[1]
	if r := start.GetResume(); !r.GetDiskOnly() || r.GetFork() || r.GetStorageKey() != mem || r.GetMemBytes() != 0 || r.GetRequireNode() || start.GetVolumeGb() != 20 {
		t.Fatalf("resume start = %v", start)
	}
	if sb := sandboxState(t, store, id); !sb.ResumedCold || sb.PauseMode != "" {
		t.Fatalf("resumed session = %+v", sb)
	}
	// The next pause has no memory image to upload a delta against.
	if _, err := store.PauseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	if sb := sandboxState(t, store, id); fake.pauseBases[1] != "" || sb.PauseMode != api.SandboxPauseFull {
		t.Fatalf("a full pause after a filesystem one: base %q, mode %q", fake.pauseBases[1], sb.PauseMode)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := blobs.blob[drive]; ok {
		t.Fatal("the sweep kept the used capture's drive")
	}
}

func TestFilesystemPauseThatKeptTheMemoryRestoresIt(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "pause-keeps-memory"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	if sb := pauseFilesystem(t, store, sbx, id); sb.PauseMode != api.SandboxPauseFull {
		t.Fatalf("pause mode %q, want full: the node kept the memory", sb.PauseMode)
	}
	if _, err := store.ResumeSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
	if sb := sandboxState(t, store, id); sb.ResumedCold || fake.starts[1].GetResume().GetDiskOnly() {
		t.Fatalf("resumed = %+v from %v", sb, fake.starts[1].GetResume())
	}
	if _, err := store.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestForkOfAFilesystemPauseBootsTheDisk(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	id := queuePersistentVolume(t, store, time.Hour, 0)
	fake := &fakeSandboxSchedd{}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	pauseFilesystem(t, store, sbx, id)
	forks, err := store.ForkSandbox(ctx, agentstore.SandboxForkAdmission{AccountID: account, SourceID: id, Count: 1,
		Kind: agentstore.SandboxEphemeral, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10})
	if err != nil {
		t.Fatal(err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "the fork", func() bool { return sandboxState(t, store, forks[0].ID).State == agentstore.SandboxReady })
	if r := lastStart(t, fake, forks[0].ID).GetResume(); !r.GetFork() || !r.GetDiskOnly() || r.GetForkedFrom() != id {
		t.Fatalf("fork start = %v", r)
	}
	if _, err := store.CloseSandbox(ctx, account, forks[0].ID); err != nil {
		t.Fatal(err)
	}
	<-done
}
