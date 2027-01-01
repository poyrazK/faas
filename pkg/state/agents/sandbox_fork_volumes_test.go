// adr: 20261227150000 §4 — a fork of a session that writes named volumes
// waits for private copies of them, taken with its capture; they are hidden,
// not counted, and end with the fork. §2 — periodic versions thin out to one
// per ten minutes.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// runningWriter is a ready session writing a new volume named name.
func runningWriter(t *testing.T, pool *pgxpool.Pool, s *agents.Store, name string) (agents.Sandbox, agents.SandboxNamedVolume) {
	t.Helper()
	vol, err := s.CreateSandboxNamedVolume(context.Background(), agents.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 4, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: name, MountPath: "/data", Mode: agents.SandboxVolumeRW}}})
	execSQL(t, pool, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i', lease_token='tok',
		lease_expires_at=now()+interval '1 hour' WHERE id=$1`, sb.ID)
	return sb, vol
}

func forkWriter(s *agents.Store, sourceID string, count int, writers bool) ([]agents.Sandbox, error) {
	return s.ForkSandbox(context.Background(), agents.SandboxForkAdmission{AccountID: account, SourceID: sourceID, Count: count,
		Kind: "ephemeral", QueuedMax: 100, ExpiresAt: time.Now().Add(time.Hour), AllowWriters: writers})
}

func claimFork(t *testing.T, s *agents.Store) (string, bool) {
	t.Helper()
	c, found, err := s.ClaimSandbox(context.Background(), "test", uuid.NewString(), time.Minute, func(string) int { return 50 })
	if err != nil {
		t.Fatal(err)
	}
	return c.ID, found
}

func forkCapture(versions ...agents.SandboxNamedVolumeVersionRef) agents.SandboxCapture {
	id := uuid.NewString()
	prefix := "snap/sandbox-session-" + account + "/captures/" + id + "/v2/"
	return agents.SandboxCapture{ID: id, NodeID: "node-a", StorageKey: prefix + "mem", VMStateStorageKey: prefix + "vmstate",
		FCVersion: "1", MemBytes: 1, NamedVersions: versions}
}

func finishCopies(t *testing.T, s *agents.Store, want int) {
	t.Helper()
	jobs, err := s.PendingSandboxNamedVolumeCopies(context.Background(), 10)
	if err != nil || len(jobs) != want {
		t.Fatalf("pending copies = %+v, %v; want %d", jobs, err, want)
	}
	for _, j := range jobs {
		if ok, err := s.FinishSandboxNamedVolumeCopy(context.Background(), j, uuid.NewString()); err != nil || !ok {
			t.Fatalf("finish copy = %v, %v", ok, err)
		}
	}
}

func TestForksOfARunningWriterGetPrivateVolumes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	src, vol := runningWriter(t, pool, s, "data")
	if _, err := forkWriter(s, src.ID, 1, false); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("fork without the switch = %v", err)
	}
	forks, err := forkWriter(s, src.ID, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	private := map[string]bool{}
	for _, f := range forks {
		atts, err := s.SandboxVolumeAttachments(ctx, f.ID)
		if err != nil || len(atts) != 1 || atts[0].Mode != agents.SandboxVolumeRW || atts[0].MountPath != "/data" ||
			atts[0].SizeGB != 4 || atts[0].VolumeID == vol.ID || atts[0].LatestVersionID != "" {
			t.Fatalf("fork's volumes = %+v, %v", atts, err)
		}
		private[atts[0].VolumeID] = true
		if v, err := s.SandboxNamedVolume(ctx, account, atts[0].VolumeID); err != nil || v.WriterSessionID != f.ID {
			t.Fatalf("private volume = %+v, %v", v, err)
		}
	}
	if len(private) != 2 {
		t.Fatal("two forks share a volume")
	}
	if list, err := s.SandboxNamedVolumes(ctx, account, 10); err != nil || len(list) != 1 || list[0].ID != vol.ID {
		t.Fatalf("listed volumes = %+v, %v", list, err)
	}
	if v, err := s.SandboxNamedVolume(ctx, account, vol.ID); err != nil || v.WriterSessionID != src.ID {
		t.Fatalf("the source lost its volume: %+v, %v", v, err)
	}

	// The capture is recorded with the version it took; the forks wait for
	// the version's upload and their copies of it, not for the capture alone.
	version := uuid.NewString()
	n, err := s.RecordSandboxFork(ctx, src.ID, "tok", forkCapture(agents.SandboxNamedVolumeVersionRef{VolumeID: vol.ID, VersionID: version}))
	if err != nil || n != 2 {
		t.Fatalf("record fork = %d, %v", n, err)
	}
	if id, found := claimFork(t, s); found {
		t.Fatalf("fork %s was claimed before its volume", id)
	}
	finishCopies(t, s, 0)
	up, err := s.UploadingSandboxNamedVolumeVersions(ctx, 10)
	if err != nil || len(up) != 1 || up[0].VersionID != version || up[0].VolumeID != vol.ID || up[0].AccountID != account {
		t.Fatalf("uploading = %+v, %v", up, err)
	}
	if refs, err := s.StoredSandboxVolumeManifests(ctx, account); err != nil || len(refs) != 0 {
		t.Fatalf("an uploading version counts as stored: %+v, %v", refs, err)
	}
	if err := s.StoreSandboxNamedVolumeVersion(ctx, version, 4<<30, 7); err != nil {
		t.Fatal(err)
	}
	finishCopies(t, s, 2)
	if refs, err := s.StoredSandboxVolumeManifests(ctx, account); err != nil || len(refs) != 3 {
		t.Fatalf("stored manifests = %+v, %v", refs, err)
	}
	if ids, err := s.SandboxVolumeAccounts(ctx); err != nil || len(ids) != 1 || ids[0] != account {
		t.Fatalf("volume accounts = %v, %v", ids, err)
	}
	for range 2 {
		if _, found := claimFork(t, s); !found {
			t.Fatal("a fork with its volume was not claimed")
		}
	}

	// A volume lives as long as its fork, and a minute.
	if _, deleted, err := s.SweepSandboxForkVolumes(ctx); err != nil || deleted != 0 {
		t.Fatalf("swept %d volumes of running forks, %v", deleted, err)
	}
	execSQL(t, pool, `UPDATE sandbox_sessions SET state='closed', closed_at=now()-interval '2 minutes' WHERE id=$1`, forks[0].ID)
	if failed, deleted, err := s.SweepSandboxForkVolumes(ctx); err != nil || deleted != 1 || failed != 0 {
		t.Fatalf("swept %d volumes, failed %d, %v", deleted, failed, err)
	}
	if atts, _ := s.SandboxVolumeAttachments(ctx, forks[1].ID); len(atts) != 1 {
		t.Fatalf("the other fork's volumes = %+v", atts)
	}
}

// A node from before these forks answers without versions, and an upload may
// never end: the forks fail rather than start on an empty volume.
func TestForksWithoutTheirVolumesFail(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	src, vol := runningWriter(t, pool, s, "data")
	failed := func() int {
		t.Helper()
		n, _, err := s.SweepSandboxForkVolumes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	old, err := forkWriter(s, src.ID, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if failed() != 0 {
		t.Fatal("a fork waiting for its capture failed")
	}
	if _, err := s.RecordSandboxFork(ctx, src.ID, "tok", forkCapture()); err != nil {
		t.Fatal(err)
	}
	if failed() != 1 {
		t.Fatal("a fork without a version did not fail")
	}
	if sb, err := s.Sandbox(ctx, account, old[0].ID); err != nil || sb.State != agents.SandboxFailed || sb.OutcomeCode != "fork_volume_unavailable" {
		t.Fatalf("fork = %+v, %v", sb, err)
	}

	if _, err := forkWriter(s, src.ID, 1, true); err != nil {
		t.Fatal(err)
	}
	version := uuid.NewString()
	if _, err := s.RecordSandboxFork(ctx, src.ID, "tok", forkCapture(agents.SandboxNamedVolumeVersionRef{VolumeID: vol.ID, VersionID: version})); err != nil {
		t.Fatal(err)
	}
	if failed() != 0 {
		t.Fatal("a fork whose version uploads failed")
	}
	if err := s.AbandonSandboxNamedVolumeVersion(ctx, version); err != nil {
		t.Fatal(err)
	}
	if failed() != 1 {
		t.Fatal("a fork whose version was given up did not fail")
	}
}

// A paused writer's forks copy its pause's version; without one they are
// refused.
func TestForksOfAPausedWriter(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	src, vol := runningWriter(t, pool, s, "data")
	version, capture := uuid.NewString(), uuid.NewString()
	if ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, src.ID, "tok", agents.SandboxNamedVolumeVersionRecord{VolumeID: vol.ID,
		VersionID: version, NodeID: "node-a", SizeBytes: 4 << 30, DataChunks: 1, Pause: true}); err != nil || !ok {
		t.Fatalf("pause version = %v, %v", ok, err)
	}
	execSQL(t, pool, `INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key,
		fc_version, mem_bytes, vmstate_bytes, purpose, uploaded_at) VALUES ($1, $2, $3, 'node-a', $4, $5, '1', 1, 1, 'pause', now())`,
		capture, src.ID, account, forkCapture().StorageKey, forkCapture().VMStateStorageKey)
	execSQL(t, pool, `UPDATE sandbox_sessions SET kind='persistent', state='paused', paused_at=now(), lease_token=NULL, lease_expires_at=NULL,
		node_id=NULL, instance_id=NULL WHERE id=$1`, src.ID)
	if err := s.MarkSandboxPauseVersions(ctx, src.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := forkWriter(s, src.ID, 1, true); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("fork without the pause's version = %v", err)
	}
	if err := s.MarkSandboxPauseVersions(ctx, src.ID, []string{vol.ID}); err != nil {
		t.Fatal(err)
	}
	forks, err := forkWriter(s, src.ID, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := claimFork(t, s); found {
		t.Fatal("the fork was claimed before its volume")
	}
	finishCopies(t, s, 1)
	if id, found := claimFork(t, s); !found || id != forks[0].ID {
		t.Fatalf("claimed %q, %v", id, found)
	}
}

func TestPeriodicVersionsThinOut(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	src, vol := runningWriter(t, pool, s, "data")
	bucket := time.Now().UTC().Add(-time.Hour).Truncate(10 * time.Minute)
	add := func(at time.Time, reason string) string {
		id := uuid.NewString()
		execSQL(t, pool, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, session_id, node_id, reason, state, stored_at, created_at)
			VALUES ($1, $2, $3, $4, 'node-a', $5, 'stored', $6, $6)`, id, vol.ID, account, src.ID, reason, at)
		return id
	}
	thin := map[string]bool{add(bucket, "periodic"): true, add(bucket.Add(2*time.Minute), "periodic"): true}
	add(bucket.Add(3*time.Minute), "requested")   // asked for: kept
	add(bucket.Add(9*time.Minute), "periodic")    // the bucket's last: kept
	add(bucket.Add(11*time.Minute), "periodic")   // the next bucket's only one: kept
	add(time.Now().Add(-time.Minute), "periodic") // recent
	add(time.Now().Add(-time.Second), "periodic") // recent
	old, err := s.SupersededSandboxNamedVolumeVersions(ctx, 24, 10)
	if err != nil || len(old) != len(thin) {
		t.Fatalf("superseded = %+v, %v", old, err)
	}
	for _, v := range old {
		if !thin[v.VersionID] {
			t.Fatalf("%s should be kept", v.VersionID)
		}
	}
}

// adr: 20261227150000 §3 — two replicas never collect one account at once.
func TestSandboxVolumeChunksHaveOneCollector(t *testing.T) {
	s := agents.New(open(t))
	ctx := context.Background()
	other, ran := "99999999-9999-4999-8999-999999999999", 0
	run := func(context.Context) error { ran++; return nil }
	mine, err := s.CollectSandboxVolumeChunks(ctx, account, func(ctx context.Context) error {
		if ok, err := s.CollectSandboxVolumeChunks(ctx, account, run); err != nil || ok || ran != 0 {
			t.Errorf("a second collector: %v, %v, ran %d", ok, err, ran)
		}
		if ok, err := s.CollectSandboxVolumeChunks(ctx, other, run); err != nil || !ok {
			t.Errorf("another account: %v, %v", ok, err)
		}
		return nil
	})
	if err != nil || !mine {
		t.Fatalf("collect = %v, %v", mine, err)
	}
	if ok, err := s.CollectSandboxVolumeChunks(ctx, account, run); err != nil || !ok || ran != 2 {
		t.Fatalf("after the first ended: %v, %v, ran %d", ok, err, ran)
	}
}
