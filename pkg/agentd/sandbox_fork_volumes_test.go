// adr: 20261227150000 §3–§4 — agentd gives each fork of a named volume's
// writer its own copy of the version the fork capture took, once the shared
// store holds it, and deletes the chunks no backup names.
package agentd_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

func localBlobs(t *testing.T) *storage.LocalStorageBackend {
	t.Helper()
	b, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// storeVolume backs a small volume up as volume/version, as vmmd's upload does.
func storeVolume(t *testing.T, blobs storage.StorageBackend, volume, version, data string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "volume")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 2*volbackup.ChunkBytes); err != nil {
		t.Fatal(err)
	}
	if _, _, err := volbackup.Backup(context.Background(), blobs, account, volume, version, path, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxForkOfANamedVolumeWriter(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	src, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := localBlobs(t)
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src.ID).State == agentstore.SandboxReady })
	forks, err := store.ForkSandbox(ctx, agentstore.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1,
		Kind: "ephemeral", ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, AllowWriters: true})
	if err != nil {
		t.Fatal(err)
	}
	fork := forks[0].ID
	var version string
	waitFor(t, "the fork capture's version", func() bool {
		up, _ := store.UploadingSandboxNamedVolumeVersions(ctx, 10)
		if len(up) == 1 {
			version = up[0].VersionID
		}
		return version != ""
	})
	if found, err := sbx.ClaimOnce(ctx); err != nil || found {
		t.Fatalf("claimed a fork before its volume: %v, %v", found, err)
	}

	// vmmd's uploads land; the watch copies the version for the fork.
	storeVolume(t, blobs, vol.ID, version, "at the fork")
	fake.mu.Lock()
	mem := "snap/sandbox-session-" + account + "/captures/" + fake.forks[0] + "/v2/mem"
	fake.mu.Unlock()
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		if err := blobs.Put(ctx, key, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the fork's copy", func() bool {
		atts, _ := store.SandboxVolumeAttachments(ctx, fork)
		return len(atts) == 1 && atts[0].LatestVersionID != ""
	})
	forkDone := holdSandbox(t, sbx)
	waitFor(t, "the fork ready", func() bool { return sandboxState(t, store, fork).State == agentstore.SandboxReady })
	start := lastStart(t, fake, fork)
	vols := start.GetNamedVolumes()
	if len(vols) != 1 || vols[0].GetMode() != "rw" || vols[0].GetMountPath() != "/data" || vols[0].GetVolumeId() == vol.ID ||
		vols[0].GetLatestVersionId() == "" || !start.GetResume().GetFork() || start.GetResume().GetStorageKey() != mem {
		t.Fatalf("fork's start = %v", start)
	}
	m, err := volbackup.ReadManifest(ctx, blobs, account, vols[0].GetVolumeId(), vols[0].GetLatestVersionId())
	if err != nil || m.DataChunks() != 1 {
		t.Fatalf("the fork's manifest = %+v, %v", m, err)
	}
	for id, done := range map[string]<-chan bool{fork: forkDone, src.ID: srcDone} {
		if _, err := store.CloseSandbox(ctx, account, id); err != nil {
			t.Fatal(err)
		}
		<-done
	}
}

func TestVolumeChunksNoBackupNamesAreCollected(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	const kept, gone = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	blobs := localBlobs(t)
	storeVolume(t, blobs, vol.ID, kept, "kept")
	storeVolume(t, blobs, vol.ID, gone, "gone")
	for _, id := range []string{kept} {
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at)
			VALUES ($1, $2, $3, 'n', 'requested', 'stored', now())`, id, vol.ID, account); err != nil {
			t.Fatal(err)
		}
	}
	if err := blobs.Delete(ctx, volbackup.ManifestKey(account, vol.ID, gone)); err != nil {
		t.Fatal(err)
	}
	chunks := func() int {
		t.Helper()
		keys, err := blobs.List(ctx, "sandbox-volumes/"+account+"/chunks/")
		if err != nil {
			t.Fatal(err)
		}
		return len(keys)
	}
	sbx := newSandboxes(t, store, &fakeSandboxSchedd{}, agentd.SandboxConfig{Workspaces: blobs, CollectVolumeChunks: true})
	now := time.Now()
	sbx.SetNow(func() time.Time { return now })
	sbx.CollectVolumeChunksOnce(ctx)
	if n := chunks(); n != 2 {
		t.Fatalf("%d chunks after the first collection, want both: one waits out its day", n)
	}
	now = now.Add(time.Hour)
	sbx.CollectVolumeChunksOnce(ctx) // too soon for the account
	now = now.Add(25 * time.Hour)
	sbx.CollectVolumeChunksOnce(ctx)
	if n := chunks(); n != 1 {
		t.Fatalf("%d chunks after a day, want 1", n)
	}
	m, err := volbackup.ReadManifest(ctx, blobs, account, vol.ID, kept)
	if err != nil {
		t.Fatal(err)
	}
	if err := volbackup.Restore(ctx, blobs, account, m, filepath.Join(t.TempDir(), "out")); err != nil {
		t.Fatalf("the kept backup does not restore: %v", err)
	}
}
