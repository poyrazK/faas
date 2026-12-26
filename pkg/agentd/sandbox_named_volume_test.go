// adr: 20261209094558 §2.4 — a session's named volumes ride its start in
// drive order; each version the writer's vmmd stores becomes the volume's
// newest, and the final one, taken as the session closes, releases the
// writer lease. The versions are metered as sandbox storage.
package agentd_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

func TestSandboxNamedVolumes(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	data, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 5}); err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100,
		Volumes: []agentstore.SandboxVolumeAttach{
			{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW},
			{Volume: "weights", MountPath: "/models", Mode: agentstore.SandboxVolumeRO},
		}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })

	fake.mu.Lock()
	start := fake.starts[0]
	fake.mu.Unlock()
	vols := start.GetNamedVolumes()
	if len(vols) != 2 || vols[0].GetVolumeId() != data.ID || vols[0].GetMode() != "rw" || vols[0].GetMountPath() != "/data" ||
		vols[0].GetSizeGb() != 2 || vols[1].GetMode() != "ro" || vols[1].GetMountPath() != "/models" || vols[1].GetVersionId() != "" {
		t.Fatalf("start's named volumes = %+v", vols)
	}

	// The periodic version is the newest; the writer keeps the lease.
	waitFor(t, "a version", func() bool {
		v, _ := store.SandboxNamedVolume(ctx, account, data.ID)
		return v.LatestVersion != nil
	})
	if v, _ := store.SandboxNamedVolume(ctx, account, data.ID); v.WriterSessionID != sb.ID || v.NodeID != "agents-1" {
		t.Fatalf("after a periodic version = %+v", v)
	}

	// The close's final version releases it.
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	fake.mu.Lock()
	versions := slices.Clone(fake.namedVersions)
	fake.mu.Unlock()
	if len(versions) != 2 {
		t.Fatalf("versions = %v", versions)
	}
	final := strings.TrimPrefix(versions[1], data.ID+"/")
	v, _ := store.SandboxNamedVolume(ctx, account, data.ID)
	if v.WriterSessionID != "" || v.LatestVersion == nil || v.LatestVersion.ID != final {
		t.Fatalf("after the final version = %+v (want %s)", v, final)
	}

	// Both versions are metered until the sweep deletes the superseded one
	// (after the keep window).
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var volumeBytes int64
	if err := pool.QueryRow(ctx, `SELECT volume_bytes FROM sandbox_storage_hours WHERE account_id=$1`, account).Scan(&volumeBytes); err != nil ||
		volumeBytes != 2*2*4194304 {
		t.Fatalf("metered volume bytes %d: %v", volumeBytes, err)
	}

	// A deleted volume's versions and its node copy go in the sweep.
	if _, err := store.DeleteSandboxNamedVolume(ctx, account, data.ID); err != nil {
		t.Fatal(err)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, deletes := fake.volumeState(); !slices.Contains(deletes, "agents-1/"+data.ID) {
		t.Fatalf("node copy deletions = %v", deletes)
	}
	var stored int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_named_volume_versions WHERE volume_id=$1 AND state='stored'`, data.ID).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("stored versions of a deleted volume = %d, %v", stored, err)
	}
}

// adr: 20261209094558 §2.3 — a version apid asks of the writer reaches vmmd
// through the writer's lease renewal, and the requested version it stores
// answers the request.
func TestSandboxNamedVolumeVersionOnRequest(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	data, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "a periodic version", func() bool {
		v, _ := store.SandboxNamedVolume(ctx, account, data.ID)
		return v.LatestVersion != nil
	})
	if _, requested, err := store.RequestSandboxNamedVolumeVersion(ctx, account, "data"); err != nil || !requested {
		t.Fatalf("request = %v, %v", requested, err)
	}
	waitFor(t, "the requested version", func() bool {
		v, _ := store.SandboxNamedVolume(ctx, account, data.ID)
		return v.VersionRequestedAt == nil
	})
	vs, err := store.SandboxNamedVolumeVersions(ctx, account, data.ID, 10)
	if err != nil || len(vs) != 2 || vs[0].Reason != agentstore.SandboxNamedVolumeVersionRequested {
		t.Fatalf("versions = %+v, %v", vs, err)
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
}

// adr: 20261209094558 §2.4 — the sweep stores a from_version copy as the
// new volume's first version: the source manifest under the new volume,
// sharing its chunks.
func TestSandboxNamedVolumeCopy(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	version := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state,
		size_bytes, data_chunks, stored_at) VALUES ($1, $2, $3, 'agents-1', 'end', 'stored', $4, 1, now())`,
		version, src.ID, account, int64(volbackup.ChunkBytes)); err != nil {
		t.Fatal(err)
	}
	blobs := &memStore{blob: map[string][]byte{}}
	raw, _ := json.Marshal(volbackup.Manifest{Version: 1, ID: version, SizeBytes: volbackup.ChunkBytes, ChunkBytes: volbackup.ChunkBytes,
		Chunks: []string{"ab"}})
	blobs.blob[volbackup.ManifestKey(account, src.ID, version)] = raw
	cp, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "copy",
		FromVersion: version, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sbx := newSandboxes(t, store, &fakeSandboxSchedd{scripts: map[string]string{}}, agentd.SandboxConfig{Workspaces: blobs})
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := store.SandboxNamedVolume(ctx, account, cp.ID)
	if got.CopyFromVersionID != "" || got.LatestVersion == nil {
		t.Fatalf("after the sweep = %+v", got)
	}
	m, err := volbackup.ReadManifest(ctx, blobs, account, cp.ID, got.LatestVersion.ID)
	if err != nil || !slices.Equal(m.Chunks, []string{"ab"}) {
		t.Fatalf("copied manifest = %+v, %v", m, err)
	}
}

// adr: 20261209094558 §2.5 — a persistent writer's pause versions its volume
// as the VM left it and keeps the writer lease; its resume restores the
// capture with that version as the volume's newest copy.
func TestSandboxNamedVolumePauseAndResume(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: agentstore.SandboxPersistent,
		Preset: "codex", RAMMB: 2048, VCPU: 2, VolumeGB: 10, NetworkMode: "registries", IdleTimeoutSec: 600,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	if _, err := store.PauseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	if got := sandboxState(t, store, sb.ID); got.State != agentstore.SandboxPaused {
		t.Fatalf("paused session = %+v", got)
	}
	fake.mu.Lock()
	versions := slices.Clone(fake.namedVersions)
	fake.mu.Unlock()
	pauseVersion := strings.TrimPrefix(versions[len(versions)-1], vol.ID+"/")
	v, _ := store.SandboxNamedVolume(ctx, account, vol.ID)
	if v.WriterSessionID != sb.ID || v.LatestVersion == nil || v.LatestVersion.ID != pauseVersion {
		t.Fatalf("after the pause = %+v (want version %s)", v, pauseVersion)
	}
	if vs, _ := store.SandboxNamedVolumeVersions(ctx, account, vol.ID, 1); len(vs) != 1 || vs[0].Reason != agentstore.SandboxNamedVolumeVersionPause {
		t.Fatalf("pause version = %+v", vs)
	}
	// The sweep does not release a paused writer's lease.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ := store.SandboxNamedVolume(ctx, account, vol.ID); v.WriterSessionID != sb.ID {
		t.Fatalf("a paused writer lost its lease: %+v", v)
	}

	if _, err := store.ResumeSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "resumed", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	start := lastStart(t, fake, sb.ID)
	vols := start.GetNamedVolumes()
	if start.GetResume() == nil || len(vols) != 1 || vols[0].GetMode() != "rw" || vols[0].GetLatestVersionId() != pauseVersion {
		t.Fatalf("resume start = %v", start)
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	if v, _ := store.SandboxNamedVolume(ctx, account, vol.ID); v.WriterSessionID != "" {
		t.Fatalf("the close's final version kept the lease: %+v", v)
	}
}

// adr: 20261209094558 §1.6, §2.6 — the storage meter counts an account's
// distinct chunks once: a volume copied from another's version shares its
// chunks, and a manifest the meter cannot read counts its data chunks.
func TestSandboxStorageMeterCountsSharedChunksOnce(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	blobs := &memStore{blob: map[string][]byte{}}
	hash := func(i int) string { return strings.Repeat(strconv.Itoa(i), 64) }
	version := func(name string, dataChunks int, chunks []string) {
		t.Helper()
		vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 1, Max: 5})
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state,
			data_chunks, stored_at) VALUES ($1, $2, $3, 'agents-1', 'end', 'stored', $4, now())`, id, vol.ID, account, dataChunks); err != nil {
			t.Fatal(err)
		}
		if chunks == nil {
			return
		}
		raw, _ := json.Marshal(volbackup.Manifest{Version: 1, ID: id, SizeBytes: int64(len(chunks)) * volbackup.ChunkBytes,
			ChunkBytes: volbackup.ChunkBytes, Chunks: chunks})
		blobs.blob[volbackup.ManifestKey(account, vol.ID, id)] = raw
	}
	version("data", 2, []string{hash(1), hash(2), ""})
	version("copy", 3, []string{hash(1), hash(2), hash(3)})
	version("pending", 1, nil)
	sbx := newSandboxes(t, store, &fakeSandboxSchedd{scripts: map[string]string{}}, agentd.SandboxConfig{Workspaces: blobs})
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var volumeBytes int64
	if err := pool.QueryRow(ctx, `SELECT volume_bytes FROM sandbox_storage_hours WHERE account_id=$1`, account).Scan(&volumeBytes); err != nil ||
		volumeBytes != (3+1)*volbackup.ChunkBytes {
		t.Fatalf("metered volume bytes %d (want %d): %v", volumeBytes, (3+1)*volbackup.ChunkBytes, err)
	}
}

// adr: 20261209094558 amendment 1 — a paused writer whose pause stored no
// version of its named volume and whose node has not come back within
// SandboxPinnedResumeWaitSec is refused, staying paused with
// sandbox_volume_version_behind as its outcome; once the owner accepts the
// older version it cold-boots from the newest one, and the pins clear so a
// later loss is never taken as accepted.
func TestSandboxNamedVolumeStaleResumeNeedsTheOwner(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	_, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: agentstore.SandboxPersistent,
		Preset: "codex", RAMMB: 2048, VCPU: 2, VolumeGB: 10, NetworkMode: "registries", IdleTimeoutSec: 600,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	if _, err := store.PauseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	// The resume is asked while the node may still come back; by the claim
	// the wait is over (the pause's version never reached the store).
	if _, err := store.ResumeSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	stale := time.Duration(api.SandboxPinnedResumeWaitSec+60) * time.Second
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_volume_attachments SET pause_version_missing_at = now() - make_interval(secs => $2)
		WHERE session_id = $1`, sb.ID, stale.Seconds()); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "refused", func() bool {
		got := sandboxState(t, store, sb.ID)
		return got.State == agentstore.SandboxPaused && got.ResumeRequestedAt == nil && got.OutcomeCode != ""
	})
	if got := sandboxState(t, store, sb.ID); got.OutcomeCode != api.CodeSandboxVolumeVersionBehind {
		t.Fatalf("refused resume outcome = %q %q", got.OutcomeCode, got.OutcomeMessage)
	}
	// The refused claim ends; the accepted resume is a new one.
	<-done
	// A plain resume asked now is refused at once.
	if _, err := store.ResumeSandbox(ctx, account, sb.ID); !errors.Is(err, agentstore.ErrSandboxVolumeVersionBehind) {
		t.Fatalf("plain resume after the wait = %v", err)
	}
	if _, err := store.ResumeSandboxAccepting(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	done = holdSandbox(t, sbx)
	waitFor(t, "resumed cold", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	start := lastStart(t, fake, sb.ID)
	if start.GetResume() != nil || len(start.GetNamedVolumes()) != 1 {
		t.Fatalf("accepted resume start = %v", start)
	}
	waitFor(t, "pins cleared", func() bool {
		atts, err := store.SandboxVolumeAttachments(ctx, sb.ID)
		return err == nil && len(atts) == 1 && atts[0].PauseVersionMissingAt.IsZero() && atts[0].OlderVersionAcceptedAt.IsZero()
	})
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A session whose VM ended is paused when it has a workspace volume, and
// keeps the lease of the named volumes it writes for its resume
// (ADR-20261116191801 amendment "headroom scales with RAM").
func TestSandboxNamedVolumeLeaseOutlivesALostVM(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: agentstore.SandboxPersistent,
		Preset: "codex", RAMMB: 2048, VCPU: 2, VolumeGB: 10, NetworkMode: "registries", IdleTimeoutSec: 600,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agentstore.SandboxVolumeRW}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: "vm-ended"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
	if found := <-holdSandbox(t, sbx); !found {
		t.Fatal("nothing was claimed")
	}
	if got := sandboxState(t, store, sb.ID); got.State != agentstore.SandboxPaused {
		t.Fatalf("after the VM ended = %s %q, want paused", got.State, got.OutcomeCode)
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if v, _ := store.SandboxNamedVolume(ctx, account, vol.ID); v.WriterSessionID != sb.ID || v.LatestVersion == nil {
		t.Fatalf("the paused writer's volume = %+v", v)
	}
}
