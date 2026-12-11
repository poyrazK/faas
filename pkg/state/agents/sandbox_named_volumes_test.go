// adr: 20261209094558 §2 — a named volume has one writer at a time, taken
// with the session's admission; readers attach a stored version fixed at
// create; a volume in use is neither grown nor deleted; a session holding
// named volumes is neither forked nor checkpointed.
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNamedVolumes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()

	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 4,
		Labels: map[string]string{"team": "ml"}, Max: 2})
	if err != nil || vol.Name != "data" || vol.SizeGB != 4 || vol.Labels["team"] != "ml" || vol.LatestVersion != nil || vol.WriterSessionID != "" {
		t.Fatalf("create = %+v, %v", vol, err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 2}); !errors.Is(err, agents.ErrNamedVolumeExists) {
		t.Fatalf("same name = %v", err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 2}); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "third", SizeGB: 1, Max: 2}); !errors.As(err, &limit) || limit.Limit != "SandboxNamedVolumesMax" {
		t.Fatalf("over the cap = %v", err)
	}
	if list, err := s.SandboxNamedVolumes(ctx, account, 10); err != nil || len(list) != 2 || list[0].Name != "weights" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// The writer takes the lease with its admission.
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if got, _ := s.SandboxNamedVolume(ctx, account, vol.ID); got.WriterSessionID != writer.ID {
		t.Fatalf("writer = %q, want %q", got.WriterSessionID, writer.ID)
	}
	_, err = s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: vol.ID, MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}}))
	var inUse *agents.NamedVolumeInUseError
	if !errors.As(err, &inUse) || inUse.Writer != writer.ID || !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("second writer = %v", err)
	}
	// A refused writer admits nothing: a batch is all or nothing.
	if _, err := s.CreateSandboxes(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "weights", MountPath: "/w", Mode: agents.SandboxVolumeRW},
	}}), 2); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("two writers in a batch = %v", err)
	}
	if got, _ := s.SandboxNamedVolume(ctx, account, "weights"); got.WriterSessionID != "" {
		t.Fatalf("refused batch kept the lease: %+v", got)
	}

	// Readers attach the newest stored version, or the one they name.
	reader := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO},
		{Volume: "weights", MountPath: "/models/w", Mode: agents.SandboxVolumeRO},
	}})
	atts, err := s.SandboxVolumeAttachments(ctx, reader.ID)
	if err != nil || len(atts) != 2 || atts[0].VolumeID != vol.ID || atts[0].VersionID != "" || atts[1].Position != 1 ||
		atts[1].MountPath != "/models/w" || atts[1].Mode != agents.SandboxVolumeRO {
		t.Fatalf("attachments = %+v, %v", atts, err)
	}
	version := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at)
		VALUES ($1, $2, $3, 'node', 'requested', 'stored', now())`, version, vol.ID, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET latest_version_id=$1 WHERE id=$2`, version, vol.ID); err != nil {
		t.Fatal(err)
	}
	pinned := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO},
	}})
	if atts, _ := s.SandboxVolumeAttachments(ctx, pinned.ID); len(atts) != 1 || atts[0].VersionID != version {
		t.Fatalf("newest version = %+v", atts)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO, Version: uuid.NewString()},
	}})); !errors.Is(err, agents.ErrNamedVolumeVersionNotFound) {
		t.Fatalf("unknown version = %v", err)
	}
	if versions, err := s.SandboxNamedVolumeVersions(ctx, account, "data", 10); err != nil || len(versions) != 1 || versions[0].ID != version {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if got, _ := s.SandboxNamedVolume(ctx, account, "data"); got.LatestVersion == nil || got.LatestVersion.ID != version {
		t.Fatalf("latest version = %+v", got.LatestVersion)
	}

	// In use: no grow, no delete.
	if _, err := s.GrowSandboxNamedVolume(ctx, account, "data", 8); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("grow with a writer = %v", err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "weights"); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("delete while read = %v", err)
	}
	if _, err := s.GrowSandboxNamedVolume(ctx, account, "weights", 0); !errors.Is(err, agents.ErrNamedVolumeShrink) {
		t.Fatalf("shrink = %v", err)
	}
	if got, err := s.GrowSandboxNamedVolume(ctx, account, "weights", 3); err != nil || got.SizeGB != 3 {
		t.Fatalf("grow = %+v, %v", got, err)
	}

	// A session reading a volume that had no version is neither forked nor
	// checkpointed: there is no version to carry.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='instance',
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, reader.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: reader.ID, Count: 1,
		Kind: reader.Kind, QueuedMax: 100, ExpiresAt: time.Now().Add(time.Hour)}); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("fork = %v", err)
	}
	if _, err := s.CreateSandboxCheckpoint(ctx, agents.SandboxCheckpointCreate{AccountID: account, SessionID: reader.ID,
		Name: "ckpt", Max: 10}); !errors.Is(err, agents.ErrSandboxVolumeAttached) {
		t.Fatalf("checkpoint = %v", err)
	}

	// Once the readers end, the volume deletes and frees its name.
	for _, id := range []string{reader.ID} {
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	if id, err := s.DeleteSandboxNamedVolume(ctx, account, "weights"); err != nil || id == "" {
		t.Fatalf("delete = %q, %v", id, err)
	}
	if _, err := s.SandboxNamedVolume(ctx, account, "weights"); !errors.Is(err, agents.ErrNamedVolumeNotFound) {
		t.Fatalf("deleted volume = %v", err)
	}
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "weights", SizeGB: 1, Max: 2}); err != nil {
		t.Fatalf("name reuse = %v", err)
	}
}

func TestSandboxNamedVolumeVersions(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i',
		lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	record := func(token string, final bool) (string, bool) {
		t.Helper()
		id := uuid.NewString()
		ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, token, agents.SandboxNamedVolumeVersionRecord{
			VolumeID: vol.ID, VersionID: id, NodeID: "node-a", SizeBytes: 2 << 30, DataChunks: 3, UploadedBytes: 100, Final: final})
		if err != nil {
			t.Fatal(err)
		}
		return id, ok
	}
	if _, ok := record("other", false); ok {
		t.Fatal("a version under another lease token was recorded")
	}
	first, ok := record("tok", false)
	if !ok {
		t.Fatal("periodic version not recorded")
	}
	got, _ := s.SandboxNamedVolume(ctx, account, vol.ID)
	if got.LatestVersion == nil || got.LatestVersion.ID != first || got.NodeID != "node-a" || got.WriterSessionID != writer.ID ||
		got.StoredBytes != 3*4194304 {
		t.Fatalf("after a periodic version = %+v", got)
	}
	// A reader pins the first version.
	reader := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO},
	}})
	last, ok := record("tok", true)
	if !ok {
		t.Fatal("final version not recorded")
	}
	got, _ = s.SandboxNamedVolume(ctx, account, vol.ID)
	if got.LatestVersion == nil || got.LatestVersion.ID != last || got.WriterSessionID != "" {
		t.Fatalf("after the final version = %+v", got)
	}
	if _, ok := record("tok", false); ok {
		t.Fatal("a version after the lease was released was recorded")
	}
	// Nothing is superseded inside the keep window; with none, the pinned
	// first version stays while its reader lives.
	if old, err := s.SupersededSandboxNamedVolumeVersions(ctx, 24, 10); err != nil || len(old) != 0 {
		t.Fatalf("superseded in the window = %+v, %v", old, err)
	}
	if old, _ := s.SupersededSandboxNamedVolumeVersions(ctx, 0, 10); len(old) != 0 {
		t.Fatalf("superseded while read = %+v", old)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, reader.ID); err != nil {
		t.Fatal(err)
	}
	old, err := s.SupersededSandboxNamedVolumeVersions(ctx, 0, 10)
	if err != nil || len(old) != 1 || old[0].VersionID != first || old[0].VolumeID != vol.ID {
		t.Fatalf("superseded = %+v, %v", old, err)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, first); err != nil || !marked {
		t.Fatalf("mark superseded = %v, %v", marked, err)
	}
	if vs, _ := s.SandboxNamedVolumeVersions(ctx, account, vol.ID, 10); len(vs) != 1 || vs[0].ID != last {
		t.Fatalf("versions = %+v", vs)
	}

	// A writer that ended without a final version gives the lease up after
	// a minute.
	second := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if n, err := s.ReleaseEndedSandboxNamedVolumeWriters(ctx); err != nil || n != 0 {
		t.Fatalf("release while live = %d, %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='failed', closed_at=now()-interval '2 minutes' WHERE id=$1`, second.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReleaseEndedSandboxNamedVolumeWriters(ctx); err != nil || n != 1 {
		t.Fatalf("release = %d, %v", n, err)
	}
	if got, _ := s.SandboxNamedVolume(ctx, account, vol.ID); got.WriterSessionID != "" {
		t.Fatalf("lease kept: %+v", got)
	}
}

// adr: 20261209094558 §2.3 — a version asked of a volume's writer shows on
// the writer's lease renewal until a requested version taken after the ask
// is recorded; a volume without a writer answers with its newest version.
func TestSandboxNamedVolumeVersionRequest(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	if _, requested, err := s.RequestSandboxNamedVolumeVersion(ctx, account, "data"); err != nil || requested {
		t.Fatalf("no writer: requested %v, %v", requested, err)
	}
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i',
		lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	renew := func() bool {
		t.Helper()
		lease, err := s.RenewSandbox(ctx, writer.ID, "tok", time.Minute, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return lease.VolumeVersionRequested
	}
	if renew() {
		t.Fatal("a version was requested before any request")
	}
	got, requested, err := s.RequestSandboxNamedVolumeVersion(ctx, account, vol.ID)
	if err != nil || !requested || got.VersionRequestedAt == nil {
		t.Fatalf("request = %+v %v %v", got, requested, err)
	}
	if !renew() {
		t.Fatal("the writer's renewal does not report the request")
	}
	record := func(requested bool, before time.Time) {
		t.Helper()
		ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, "tok", agents.SandboxNamedVolumeVersionRecord{VolumeID: vol.ID,
			VersionID: uuid.NewString(), NodeID: "node-a", SizeBytes: 2 << 30, DataChunks: 1, Requested: requested, RequestedBefore: before})
		if err != nil || !ok {
			t.Fatalf("record = %v, %v", ok, err)
		}
	}
	// A periodic version answers no request, nor a requested one asked for
	// before the request was made.
	record(false, time.Time{})
	record(true, got.VersionRequestedAt.Add(-time.Second))
	if !renew() {
		t.Fatal("a version taken before the request answered it")
	}
	record(true, time.Now().Add(time.Second))
	if renew() {
		t.Fatal("the requested version did not answer the request")
	}
	if v, _ := s.SandboxNamedVolume(ctx, account, vol.ID); v.VersionRequestedAt != nil || v.LatestVersion == nil {
		t.Fatalf("after the requested version = %+v", v)
	}
	vs, _ := s.SandboxNamedVolumeVersions(ctx, account, vol.ID, 10)
	if len(vs) != 3 || vs[0].Reason != agents.SandboxNamedVolumeVersionRequested {
		t.Fatalf("versions = %+v", vs)
	}
}

// adr: 20261209094558 §2.4 — a volume created from another volume's version
// takes that volume's size at least, attaches only once agentd stored the
// copy, and keeps the source version from the sweep until then.
func TestSandboxNamedVolumeFromVersion(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	src, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW},
	}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i',
		lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	version := uuid.NewString()
	if ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, "tok", agents.SandboxNamedVolumeVersionRecord{VolumeID: src.ID,
		VersionID: version, NodeID: "node-a", SizeBytes: 2 << 30, DataChunks: 3, Final: true}); err != nil || !ok {
		t.Fatalf("record = %v, %v", ok, err)
	}

	for _, tc := range []struct {
		name, from string
		size       int
		want       error
	}{
		{"smaller", version, 1, agents.ErrNamedVolumeShrink},
		{"unknown", uuid.NewString(), 0, agents.ErrNamedVolumeVersionNotFound},
		{"malformed", "v1", 0, agents.ErrNamedVolumeVersionNotFound},
	} {
		if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: tc.name, SizeGB: tc.size,
			FromVersion: tc.from, Max: 5}); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	cp, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "copy", FromVersion: version, Max: 5})
	if err != nil || cp.SizeGB != 2 || cp.CopyFromVersionID != version || cp.LatestVersion != nil {
		t.Fatalf("copy = %+v, %v", cp, err)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "copy", MountPath: "/data", Mode: agents.SandboxVolumeRO},
	}})); !errors.Is(err, agents.ErrNamedVolumeCopying) {
		t.Fatalf("attach while copying: %v", err)
	}

	// The source volume goes; its version stays for the pending copy.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, src.ID); err != nil {
		t.Fatal(err)
	}
	if old, err := s.SupersededSandboxNamedVolumeVersions(ctx, 0, 10); err != nil || len(old) != 0 {
		t.Fatalf("superseded while a copy is pending = %+v, %v", old, err)
	}
	jobs, err := s.PendingSandboxNamedVolumeCopies(ctx, 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("pending copies = %+v, %v", jobs, err)
	}
	if j := jobs[0]; j.VolumeID != cp.ID || j.SourceVolumeID != src.ID || j.SourceVersionID != version || j.SourceNodeID != "node-a" ||
		j.DataChunks != 3 || j.SizeBytes != 2<<30 {
		t.Fatalf("job = %+v", j)
	}
	copied := uuid.NewString()
	if ok, err := s.FinishSandboxNamedVolumeCopy(ctx, jobs[0], copied); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	if ok, err := s.FinishSandboxNamedVolumeCopy(ctx, jobs[0], uuid.NewString()); err != nil || ok {
		t.Fatalf("finish again = %v, %v", ok, err)
	}
	got, _ := s.SandboxNamedVolume(ctx, account, "copy")
	if got.CopyFromVersionID != "" || got.LatestVersion == nil || got.LatestVersion.ID != copied || got.StoredBytes != 3*4194304 {
		t.Fatalf("after the copy = %+v", got)
	}
	if vs, _ := s.SandboxNamedVolumeVersions(ctx, account, "copy", 10); len(vs) != 1 || vs[0].Reason != "copy" {
		t.Fatalf("copy versions = %+v", vs)
	}
	if jobs, _ := s.PendingSandboxNamedVolumeCopies(ctx, 10); len(jobs) != 0 {
		t.Fatalf("pending after the copy = %+v", jobs)
	}
	if old, _ := s.SupersededSandboxNamedVolumeVersions(ctx, 0, 10); len(old) != 1 || old[0].VersionID != version {
		t.Fatalf("superseded after the copy = %+v", old)
	}
	admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
		{Volume: "copy", MountPath: "/data", Mode: agents.SandboxVolumeRO},
	}})
}
