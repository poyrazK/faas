// adr: 20261209094558 §1 — checkpoints: apid records a checkpoint of a
// running session; agentd asks vmmd for a capture that requires an empty
// session environment and records it on the checkpoint, which is ready once
// the shared store holds it. Sessions from the checkpoint restore that
// capture as forks do, any number of times; the capture outlives its
// source, is metered as storage, and goes once the checkpoint is deleted. A
// refusal for set env, or a node that did not check it, fails the
// checkpoint.
package agentd_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

func createCheckpoint(t *testing.T, s *agentstore.Store, sessionID, name string) agentstore.SandboxCheckpoint {
	t.Helper()
	k, err := s.CreateSandboxCheckpoint(context.Background(), agentstore.SandboxCheckpointCreate{AccountID: account,
		SessionID: sessionID, Name: name, Labels: map[string]string{"team": "evals"}, Max: 3})
	if err != nil {
		t.Fatal(err)
	}
	if k.State != agentstore.SandboxCheckpointSaving || k.SourceID != sessionID || k.Name != name || k.RAMMB != 1024 ||
		k.Preset != "codex" || k.NetworkMode != "registries" || k.Kind != "ephemeral" || k.Labels["team"] != "evals" {
		t.Fatalf("checkpoint %+v", k)
	}
	return k
}

func checkpoint(t *testing.T, s *agentstore.Store, ref string) agentstore.SandboxCheckpoint {
	t.Helper()
	k, err := s.SandboxCheckpoint(context.Background(), account, ref)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func captureState(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	var st string
	err := pool.QueryRow(context.Background(), `SELECT state FROM sandbox_session_captures WHERE id=$1`, id).Scan(&st)
	if err != nil {
		return "gone"
	}
	return st
}

// startCheckpoint starts count ephemeral sessions from the checkpoint ref.
func startCheckpoint(ctx context.Context, s *agentstore.Store, ref string, count int) ([]agentstore.Sandbox, error) {
	return s.StartSandboxCheckpoint(ctx, agentstore.SandboxCheckpointStart{AccountID: account, Ref: ref, Count: count,
		Kind: "ephemeral", ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 0})
}

func TestSandboxCheckpoint(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := queueSandbox(t, store, 600)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	k := createCheckpoint(t, store, src, "warm")
	if _, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: account, SessionID: src,
		Name: "warm", Max: 3}); !errors.Is(err, agentstore.ErrCheckpointExists) {
		t.Fatalf("a second checkpoint under the name: %v", err)
	}
	// A start from a checkpoint still saving is refused.
	if _, err := startCheckpoint(ctx, store, "warm", 1); !errors.Is(err, agentstore.ErrCheckpointNotReady) {
		t.Fatalf("a start from a saving checkpoint: %v", err)
	}
	waitFor(t, "the checkpoint capture", func() bool { return checkpoint(t, store, "warm").CaptureID != "" })
	fake.mu.Lock()
	captureID := fake.forks[0]
	fake.mu.Unlock()
	if got := checkpoint(t, store, k.ID); got.CaptureID != captureID || got.State != agentstore.SandboxCheckpointSaving ||
		got.StoredBytes != 2<<30+40_000 {
		t.Fatalf("captured checkpoint %+v", got)
	}
	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		blobs.blob[key] = []byte("x")
	}
	// The replica that recorded the capture watches its upload.
	waitFor(t, "the checkpoint ready", func() bool { return checkpoint(t, store, "warm").State == agentstore.SandboxCheckpointReady })
	if got := checkpoint(t, store, "warm"); got.ReadyAt == nil {
		t.Fatalf("ready checkpoint without ready_at: %+v", got)
	}

	// The source ends; its checkpoint capture stays.
	if _, err := store.CloseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	<-srcDone
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if st := captureState(t, pool, captureID); st != "live" {
		t.Fatalf("the checkpoint capture is %s after its source ended", st)
	}
	var captureBytes int64
	if err := pool.QueryRow(ctx, `SELECT capture_bytes FROM sandbox_storage_hours WHERE account_id=$1`, account).Scan(&captureBytes); err != nil || captureBytes != 2<<30+40_000 {
		t.Fatalf("metered capture bytes %d: %v", captureBytes, err)
	}

	// Two sessions from the checkpoint restore its capture as forks do,
	// with the source's shape and the checkpoint's labels.
	sessions, err := startCheckpoint(ctx, store, "warm", 2)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("start: %v %v", sessions, err)
	}
	pending := map[string]bool{sessions[0].ID: true, sessions[1].ID: true}
	for len(pending) > 0 {
		// Each claim holds one session, either of the two.
		done := holdSandbox(t, sbx)
		var sb agentstore.Sandbox
		waitFor(t, "a session from the checkpoint ready", func() bool {
			for id := range pending {
				if got := sandboxState(t, store, id); got.State == agentstore.SandboxReady {
					sb = got
					return true
				}
			}
			return false
		})
		delete(pending, sb.ID)
		start := lastStart(t, fake, sb.ID)
		if r := start.GetResume(); r == nil || !r.GetFork() || r.GetStorageKey() != mem || r.GetForkedFrom() != src || start.GetPersistent() {
			t.Fatalf("session from the checkpoint: start = %v", start)
		}
		got := sandboxState(t, store, sb.ID)
		if got.ForkedFrom != "" || got.CheckpointID != k.ID || got.RAMMB != 1024 || got.Preset != "codex" {
			t.Fatalf("a session from a checkpoint: %+v", got)
		}
		if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
			t.Fatal(err)
		}
		<-done
	}
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if st := captureState(t, pool, captureID); st != "live" {
		t.Fatalf("the checkpoint capture is %s after sessions from it ended", st)
	}

	// adr: 20261218142233 §1 — a session from the account's checkpoint keeps
	// the source's brokered credentials; one from a tool version's never
	// does, even credentials added to the source after the publish.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET credentials_sealed='\x01', credentials_set=gen_random_uuid(),
		credentials='[]'::jsonb WHERE id=$1`, src); err != nil {
		t.Fatal(err)
	}
	hasCredentials := func(id string) bool {
		t.Helper()
		var has bool
		if err := pool.QueryRow(ctx, `SELECT credentials_sealed IS NOT NULL OR credentials_set IS NOT NULL OR credentials IS NOT NULL
			FROM sandbox_sessions WHERE id=$1`, id).Scan(&has); err != nil {
			t.Fatal(err)
		}
		return has
	}
	own, err := startCheckpoint(ctx, store, "warm", 1)
	if err != nil || len(own) != 1 || !hasCredentials(own[0].ID) {
		t.Fatalf("a session from the account's checkpoint dropped the credentials: %v %v", own, err)
	}
	toolVersion := "33333333-3333-3333-3333-333333333333"
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET tool_version_id=$2 WHERE id=$1`, k.ID, toolVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseSandbox(ctx, account, own[0].ID); err != nil {
		t.Fatal(err)
	}
	reserved := "44444444-4444-4444-8444-444444444444"
	toolStart := agentstore.SandboxCheckpointStart{AccountID: account, Ref: k.ID, Count: 1, SessionID: reserved, DiskOnly: true,
		Kind: "ephemeral", ToolVersionID: toolVersion, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100}
	tool, err := store.StartSandboxCheckpoint(ctx, toolStart)
	if err != nil || len(tool) != 1 || hasCredentials(tool[0].ID) {
		t.Fatalf("a session from a tool version's checkpoint kept the credentials: %v %v", tool, err)
	}
	// A reserved id starts one session: starting it again returns that one.
	again, err := store.StartSandboxCheckpoint(ctx, toolStart)
	if err != nil || len(again) != 1 || tool[0].ID != reserved || again[0].ID != reserved {
		t.Fatalf("reserved session started as %v, then %v: %v", tool, again, err)
	}
	// adr: 20270101150000 — a set that holds package rules and no credential
	// is passed on; with a credential beside them it is not.
	for id, tc := range map[string]struct {
		credentials string
		want        bool
	}{"55555555-5555-4555-8555-555555555555": {`[]`, true}, "66666666-6666-4666-8666-666666666666": {`[{"env":"T"}]`, false}} {
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET packages='{"malware":"block"}', credentials=$2::jsonb WHERE id=$1`, src, tc.credentials); err != nil {
			t.Fatal(err)
		}
		start := toolStart
		start.SessionID = id
		got, err := store.StartSandboxCheckpoint(ctx, start)
		if err != nil || len(got) != 1 || hasCredentials(id) != tc.want || (got[0].Packages != nil) != tc.want {
			t.Fatalf("credentials %s: a tool version's session = %+v, %v", tc.credentials, got, err)
		}
		if _, err := store.CloseSandbox(ctx, account, id); err != nil {
			t.Fatal(err)
		}
	}
	// schedd is asked to boot it disk only (ADR-20261218142233 §5).
	toolDone := holdSandbox(t, sbx)
	waitFor(t, "the disk-only start", func() bool { return sandboxState(t, store, reserved).State != agentstore.SandboxQueued })
	waitFor(t, "schedd's start frame", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.starts[len(fake.starts)-1].GetSandboxId() == reserved
	})
	if r := lastStart(t, fake, reserved).GetResume(); !r.GetFork() || !r.GetDiskOnly() {
		t.Fatalf("disk-only session's resume = %v", r)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_checkpoints SET tool_version_id=NULL WHERE id=$1`, k.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseSandbox(ctx, account, reserved); err != nil {
		t.Fatal(err)
	}
	<-toolDone

	// Deleting the checkpoint frees the name and lets the sweep take its
	// capture.
	if err := store.DeleteSandboxCheckpoint(ctx, account, "warm"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SandboxCheckpoint(ctx, account, k.ID); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatalf("read a deleted checkpoint: %v", err)
	}
	if _, err := startCheckpoint(ctx, store, k.ID, 1); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatalf("a start from a deleted checkpoint: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_captures SET created_at=now()-interval '2 minutes' WHERE id=$1`, captureID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := blobs.blob[mem]; ok {
		t.Fatal("the deleted checkpoint's capture was kept")
	}
}

func TestSandboxCheckpointRefusals(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})

	// Only a running session is checkpointed.
	queued := queueSandbox(t, store, 600)
	if _, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: account, SessionID: queued,
		Name: "early", Max: 3}); !errors.Is(err, agentstore.ErrSandboxNotCheckpointable) {
		t.Fatalf("a checkpoint of a queued session: %v", err)
	}
	fake.mu.Lock()
	fake.scripts[queued] = "env-set"
	fake.mu.Unlock()
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, queued).State == agentstore.SandboxReady })

	// A session with env set is refused for good.
	createCheckpoint(t, store, queued, "envy")
	waitFor(t, "the checkpoint failed", func() bool { return checkpoint(t, store, "envy").State == agentstore.SandboxCheckpointFailed })
	if k := checkpoint(t, store, "envy"); k.OutcomeCode != "session_env_set" || k.OutcomeMessage == "" {
		t.Fatalf("refused checkpoint %+v", k)
	}
	// The cap counts failed checkpoints until they are deleted.
	createCheckpoint(t, store, queued, "two")
	if _, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: account, SessionID: queued,
		Name: "three", Max: 2}); err == nil {
		t.Fatal("a checkpoint over SandboxCheckpointsMax was admitted")
	} else if limit := (*agentstore.LimitError)(nil); !errors.As(err, &limit) || limit.Limit != "SandboxCheckpointsMax" {
		t.Fatalf("a checkpoint over the cap: %v", err)
	}
	if _, err := store.CloseSandbox(ctx, account, queued); err != nil {
		t.Fatal(err)
	}
	<-done
	// A checkpoint never captured whose source ended fails.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if k := checkpoint(t, store, "two"); k.State != agentstore.SandboxCheckpointFailed || k.OutcomeCode != "source_ended" {
		t.Fatalf("orphaned checkpoint %+v", k)
	}

	// A node that did not check the env cannot serve a checkpoint.
	old := queueSandbox(t, store, 600)
	fake.mu.Lock()
	fake.scripts[old] = "old-vmmd"
	fake.mu.Unlock()
	done = holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, old).State == agentstore.SandboxReady })
	if err := store.DeleteSandboxCheckpoint(ctx, account, "envy"); err != nil {
		t.Fatal(err)
	}
	// A deleted checkpoint frees its name.
	createCheckpoint(t, store, old, "envy")
	waitFor(t, "the checkpoint failed", func() bool { return checkpoint(t, store, "envy").State == agentstore.SandboxCheckpointFailed })
	if k := checkpoint(t, store, "envy"); k.OutcomeCode != "unsupported_node" || k.CaptureID != "" {
		t.Fatalf("checkpoint on an old node %+v", k)
	}
	if _, err := store.CloseSandbox(ctx, account, old); err != nil {
		t.Fatal(err)
	}
	<-done
}

// A persistent session's checkpoint keeps the volume backup taken with its
// capture: the checkpoint is ready once the backup is stored too, the backup
// outlives the source, and sessions from the checkpoint restore it.
func TestSandboxCheckpointWithVolume(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	src := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src).State == agentstore.SandboxReady })

	if _, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: account, SessionID: src,
		Name: "disk", Max: 3}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the checkpoint capture", func() bool { return checkpoint(t, store, "disk").CaptureID != "" })
	fake.mu.Lock()
	captureID := fake.forks[0]
	backup := fake.volumeBackups[len(fake.volumeBackups)-1]
	fake.mu.Unlock()
	if k := checkpoint(t, store, "disk"); k.Kind != "persistent" || k.VolumeGB != 10 {
		t.Fatalf("checkpoint of a persistent session %+v", k)
	}
	waitFor(t, "the backup recorded", func() bool { return backupStates(t, pool, src)[backup] == "uploading" })
	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		blobs.blob[key] = []byte("x")
	}
	// Without the volume manifest the checkpoint is not ready.
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if k := checkpoint(t, store, "disk"); k.State != agentstore.SandboxCheckpointSaving {
		t.Fatalf("checkpoint ready before its volume backup: %+v", k)
	}
	blobs.blob[volbackup.ManifestKey(account, src, backup)] = []byte("x")
	waitFor(t, "the checkpoint ready", func() bool { return checkpoint(t, store, "disk").State == agentstore.SandboxCheckpointReady })
	// The source's volume grows after the checkpoint: its sessions keep the
	// checkpoint's size, which its capture's memory holds.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET volume_gb=50 WHERE id=$1`, src); err != nil {
		t.Fatal(err)
	}

	// The source ends: its volume backup stays for the checkpoint.
	if _, err := store.CloseSandbox(ctx, account, src); err != nil {
		t.Fatal(err)
	}
	<-srcDone
	for range 2 {
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := blobs.blob[volbackup.ManifestKey(account, src, backup)]; !ok {
		t.Fatal("the checkpoint's volume backup went with its source")
	}
	sessions, err := startCheckpoint(ctx, store, "disk", 1)
	if err != nil {
		t.Fatal(err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "the session ready", func() bool { return sandboxState(t, store, sessions[0].ID).State == agentstore.SandboxReady })
	start := lastStart(t, fake, sessions[0].ID)
	if r := start.GetResume(); r == nil || !r.GetFork() || r.GetStorageKey() != mem || start.GetVolumeGb() != 10 ||
		start.GetVolumeBackupId() != backup || start.GetVolumeSourceSandboxId() != src {
		t.Fatalf("session from a checkpoint with a volume: start = %v", start)
	}
	if _, err := store.CloseSandbox(ctx, account, sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	<-done
}

// adr: 20261209094558 §2.5 — a fork or checkpoint of a session reading a
// named volume version carries that version: its sessions restore the
// capture with the same read-only drive. A volume a live checkpoint names is
// not deleted.
func TestSandboxCheckpointCarriesReadOnlyVolumes(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	vol, err := store.CreateSandboxNamedVolume(ctx, agentstore.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	version := "0b9e7c3e-5f0e-4d43-9a43-7d9b3c0e5a11"
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at)
		VALUES ($1, $2, $3, 'agents-1', 'end', 'stored', now())`, version, vol.ID, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET latest_version_id=$1 WHERE id=$2`, version, vol.ID); err != nil {
		t.Fatal(err)
	}
	src, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100,
		Volumes: []agentstore.SandboxVolumeAttach{{Volume: "weights", MountPath: "/models", Mode: agentstore.SandboxVolumeRO}}})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	srcDone := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, src.ID).State == agentstore.SandboxReady })

	fork := agentstore.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1, Kind: "ephemeral", QueuedMax: 100,
		ExpiresAt: time.Now().Add(time.Hour)}
	forks, err := store.ForkSandbox(ctx, fork)
	if err != nil || len(forks) != 1 {
		t.Fatalf("fork: %v %v", forks, err)
	}
	if atts, _ := store.SandboxVolumeAttachments(ctx, forks[0].ID); len(atts) != 1 || atts[0].VersionID != version ||
		atts[0].Mode != agentstore.SandboxVolumeRO || atts[0].MountPath != "/models" || atts[0].Position != 0 {
		t.Fatalf("fork attachments = %+v", atts)
	}

	createCheckpoint(t, store, src.ID, "warm")
	waitFor(t, "the checkpoint capture", func() bool { return checkpoint(t, store, "warm").CaptureID != "" })
	captureID := checkpoint(t, store, "warm").CaptureID
	mem := "snap/sandbox-session-" + account + "/captures/" + captureID + "/v2/mem"
	snap := state.Snapshot{StorageKey: mem}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		blobs.blob[key] = []byte("x")
	}
	waitFor(t, "the checkpoint ready", func() bool { return checkpoint(t, store, "warm").State == agentstore.SandboxCheckpointReady })
	for _, id := range []string{src.ID, forks[0].ID} {
		if _, err := store.CloseSandbox(ctx, account, id); err != nil {
			t.Fatal(err)
		}
	}
	<-srcDone
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE closed_at IS NULL AND id=$1`, forks[0].ID); err != nil {
		t.Fatal(err)
	}

	// The checkpoint keeps the volume and its version.
	var inUse *agentstore.NamedVolumeInUseError
	if _, err := store.DeleteSandboxNamedVolume(ctx, account, "weights"); !errors.As(err, &inUse) || inUse.Checkpoints != 1 {
		t.Fatalf("delete a volume a checkpoint names: %v", err)
	}
	if old, err := store.SupersededSandboxNamedVolumeVersions(ctx, 0, 10); err != nil {
		t.Fatal(err)
	} else {
		for _, v := range old {
			if v.VersionID == version {
				t.Fatal("the sweep would delete a version a checkpoint names")
			}
		}
	}

	sessions, err := startCheckpoint(ctx, store, "warm", 1)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("start: %v %v", sessions, err)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "the session from the checkpoint ready", func() bool {
		return sandboxState(t, store, sessions[0].ID).State == agentstore.SandboxReady
	})
	start := lastStart(t, fake, sessions[0].ID)
	vols := start.GetNamedVolumes()
	if r := start.GetResume(); r == nil || r.GetStorageKey() != mem || len(vols) != 1 || vols[0].GetMode() != "ro" ||
		vols[0].GetVersionId() != version || vols[0].GetMountPath() != "/models" {
		t.Fatalf("start from the checkpoint = %v", start)
	}
	if _, err := store.CloseSandbox(ctx, account, sessions[0].ID); err != nil {
		t.Fatal(err)
	}
	<-done
}
