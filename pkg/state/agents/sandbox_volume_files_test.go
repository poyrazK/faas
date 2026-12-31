// adr: 20261228053000 — a volume no session writes is rolled back to one of
// its stored versions, stored again as the newest; uploads wait for one
// version each batch and keep writers away until they are in it.
package agents_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

var uploadSHA = strings.Repeat("a", 64)

// storedVolume is a volume a closed writer left with n versions, oldest first.
func storedVolume(t *testing.T, pool *pgxpool.Pool, s *agents.Store, name string, n int) (agents.SandboxNamedVolume, []string) {
	t.Helper()
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 2, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	writer := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: name, MountPath: "/data", Mode: agents.SandboxVolumeRW}}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', node_id='node-a', instance_id='i',
		lease_token='tok', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range n {
		id := uuid.NewString()
		if ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, writer.ID, "tok", agents.SandboxNamedVolumeVersionRecord{VolumeID: vol.ID,
			VersionID: id, NodeID: "node-a", SizeBytes: 2 << 30, DataChunks: i + 1, Final: i == n-1}); err != nil || !ok {
			t.Fatalf("record = %v, %v", ok, err)
		}
		ids = append(ids, id)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, writer.ID); err != nil {
		t.Fatal(err)
	}
	return vol, ids
}

func TestSandboxVolumeRollback(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, ids := storedVolume(t, pool, s, "data", 3)
	_, other := storedVolume(t, pool, s, "other", 1)

	for name, version := range map[string]string{"unknown": uuid.NewString(), "malformed": "v1", "another volume's": other[0]} {
		if _, err := s.RollbackSandboxNamedVolume(ctx, account, "data", version); !errors.Is(err, agents.ErrNamedVolumeVersionNotFound) {
			t.Fatalf("%s version: %v", name, err)
		}
	}
	if v, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[2]); err != nil || v.CopyFromVersionID != "" {
		t.Fatalf("to the newest = %+v, %v", v, err)
	}
	v, err := s.RollbackSandboxNamedVolume(ctx, account, vol.ID, ids[0])
	if err != nil || v.CopyFromVersionID != ids[0] || v.LatestVersion == nil || v.LatestVersion.ID != ids[2] {
		t.Fatalf("rollback = %+v, %v", v, err)
	}
	if _, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[1]); !errors.Is(err, agents.ErrNamedVolumeCopying) {
		t.Fatalf("second rollback meanwhile: %v", err)
	}
	if _, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/a", 0o644); !errors.Is(err, agents.ErrNamedVolumeCopying) {
		t.Fatalf("upload meanwhile: %v", err)
	}
	for _, mode := range []string{agents.SandboxVolumeRW, agents.SandboxVolumeRO} {
		if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{
			{Volume: "data", MountPath: "/data", Mode: mode}}})); !errors.Is(err, agents.ErrNamedVolumeCopying) {
			t.Fatalf("%s attach meanwhile: %v", mode, err)
		}
	}

	jobs, err := s.PendingSandboxNamedVolumeCopies(ctx, 10)
	if err != nil || len(jobs) != 1 || jobs[0].VolumeID != vol.ID || jobs[0].SourceVolumeID != vol.ID || jobs[0].SourceVersionID != ids[0] ||
		jobs[0].LatestVersionID != ids[2] {
		t.Fatalf("jobs = %+v, %v", jobs, err)
	}
	back := uuid.NewString()
	if ok, err := s.FinishSandboxNamedVolumeCopy(ctx, jobs[0], back); err != nil || !ok {
		t.Fatalf("finish = %v, %v", ok, err)
	}
	v, _ = s.SandboxNamedVolume(ctx, account, "data")
	if v.CopyFromVersionID != "" || v.LatestVersion == nil || v.LatestVersion.ID != back {
		t.Fatalf("after = %+v", v)
	}
	vs, _ := s.SandboxNamedVolumeVersions(ctx, account, vol.ID, 10)
	if len(vs) != 4 || vs[0].ID != back || vs[0].Reason != "rollback" || vs[0].State != "stored" {
		t.Fatalf("versions = %+v", vs)
	}
	// The state before is still there to go back to.
	if v, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[2]); err != nil || v.CopyFromVersionID != ids[2] {
		t.Fatalf("undo = %+v, %v", v, err)
	}
}

func TestSandboxVolumeRollbackWhileWritten(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	_, ids := storedVolume(t, pool, s, "data", 2)
	admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW}}})
	if _, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[0]); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("rollback under a writer: %v", err)
	}
	if _, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/a", 0o644); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("upload under a writer: %v", err)
	}
}

// adr: 20261228053000 §1 — a version stays the keep window long after a
// later one replaced it, not after it was taken.
func TestSandboxVolumeVersionsKeptAfterReplaced(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	_, ids := storedVolume(t, pool, s, "data", 3)
	age := func(id string, hours int) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volume_versions SET created_at=now()-make_interval(hours => $2),
			stored_at=now()-make_interval(hours => $2) WHERE id=$1`, id, hours); err != nil {
			t.Fatal(err)
		}
	}
	superseded := func() (out []string) {
		t.Helper()
		old, err := s.SupersededSandboxNamedVolumeVersions(ctx, 24, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range old {
			out = append(out, v.VersionID)
		}
		return out
	}
	age(ids[0], 100)
	age(ids[1], 50)
	age(ids[2], 1)
	// The first was replaced 50 hours ago; the second one hour ago.
	if got := superseded(); !slices.Equal(got, ids[:1]) {
		t.Fatalf("superseded = %v, want only %s", got, ids[0])
	}
	age(ids[2], 25)
	if got := superseded(); len(got) != 2 || slices.Contains(got, ids[2]) {
		t.Fatalf("superseded = %v, want both but the newest", got)
	}
}

// receiveUpload takes one upload all the way to pending.
func receiveUpload(t *testing.T, s *agents.Store, volume, path string, size int64) agents.SandboxVolumeUpload {
	t.Helper()
	ctx := context.Background()
	u, err := s.BeginSandboxVolumeUpload(ctx, account, volume, path, 0o600)
	if err != nil || u.State != "receiving" {
		t.Fatalf("begin = %+v, %v", u, err)
	}
	if u, err = s.ReceiveSandboxVolumeUpload(ctx, account, u.VolumeID, u.ID, size, uploadSHA); err != nil || u.State != "pending" {
		t.Fatalf("receive = %+v, %v", u, err)
	}
	return u
}

func TestSandboxVolumeUploads(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, ids := storedVolume(t, pool, s, "data", 2)

	// Bytes still on their way hold nobody up.
	begun, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/late", 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := s.SandboxNamedVolume(ctx, account, "data"); v.PendingUploads != 0 {
		t.Fatalf("pending while receiving = %d", v.PendingUploads)
	}
	if _, ok, err := s.ClaimSandboxVolumeUploads(ctx); err != nil || ok {
		t.Fatalf("claim while receiving = %v, %v", ok, err)
	}
	a, b := receiveUpload(t, s, "data", "/a", 10), receiveUpload(t, s, vol.ID, "/a", 20)
	if v, _ := s.SandboxNamedVolume(ctx, account, "data"); v.PendingUploads != 2 {
		t.Fatalf("pending = %d", v.PendingUploads)
	}
	attach := func(mode string) error {
		_, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: mode}}}))
		return err
	}
	if err := attach(agents.SandboxVolumeRW); !errors.Is(err, agents.ErrNamedVolumeUploading) {
		t.Fatalf("writer meanwhile: %v", err)
	}
	if err := attach(agents.SandboxVolumeRO); err != nil {
		t.Fatalf("reader meanwhile: %v", err)
	}
	if _, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[0]); !errors.Is(err, agents.ErrNamedVolumeUploading) {
		t.Fatalf("rollback meanwhile: %v", err)
	}
	if _, err := s.SandboxVolumeUpload(ctx, uuid.NewString(), vol.ID, a.ID); !errors.Is(err, agents.ErrVolumeUploadNotFound) {
		t.Fatalf("another account's read: %v", err)
	}

	job, ok, err := s.ClaimSandboxVolumeUploads(ctx)
	if err != nil || !ok || job.VolumeID != vol.ID || job.BaseVersionID != ids[1] || job.NodeID != "node-a" || job.SizeGB != 2 ||
		!slices.Equal(job.IDs(), []string{a.ID, b.ID}) || job.Uploads[1].SizeBytes != 20 || job.Uploads[0].Mode != 0o600 || job.Uploads[0].Attempts != 1 {
		t.Fatalf("claim = %+v, %v, %v", job, ok, err)
	}
	if _, ok, _ := s.ClaimSandboxVolumeUploads(ctx); ok {
		t.Fatal("claimed twice")
	}
	next := uuid.NewString()
	done, err := s.FinishSandboxVolumeUploads(ctx, job, agents.SandboxVolumeUploadResult{VersionID: next, NodeID: "node-b", SizeBytes: 2 << 30,
		DataChunks: 4, UploadedBytes: 30, Failed: map[string]string{a.ID: "no room"}})
	if err != nil || !done {
		t.Fatalf("finish = %v, %v", done, err)
	}
	if u, _ := s.SandboxVolumeUpload(ctx, account, vol.ID, a.ID); u.State != "failed" || u.Error != "no room" || u.VersionID != "" {
		t.Fatalf("failed upload = %+v", u)
	}
	if u, _ := s.SandboxVolumeUpload(ctx, account, vol.ID, b.ID); u.State != "applied" || u.VersionID != next {
		t.Fatalf("applied upload = %+v", u)
	}
	v, _ := s.SandboxNamedVolume(ctx, account, "data")
	if v.PendingUploads != 0 || v.LatestVersion == nil || v.LatestVersion.ID != next {
		t.Fatalf("after = %+v", v)
	}
	if vs, _ := s.SandboxNamedVolumeVersions(ctx, account, vol.ID, 1); vs[0].Reason != "upload" {
		t.Fatalf("version = %+v", vs[0])
	}
	// A session took the volume while the last bytes arrived.
	if err := attach(agents.SandboxVolumeRW); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReceiveSandboxVolumeUpload(ctx, account, vol.ID, begun.ID, 1, uploadSHA); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("receive under a writer: %v", err)
	}
	if mine, err := s.AbandonSandboxVolumeUpload(ctx, b.ID); err != nil || mine {
		t.Fatalf("abandon a received upload = %v, %v", mine, err)
	}
	for _, id := range []string{begun.ID, uuid.NewString()} {
		if mine, err := s.AbandonSandboxVolumeUpload(ctx, id); err != nil || !mine {
			t.Fatalf("abandon = %v, %v", mine, err)
		}
	}
	if err := s.DropSandboxVolumeUpload(ctx, begun.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SandboxVolumeUpload(ctx, account, vol.ID, begun.ID); !errors.Is(err, agents.ErrVolumeUploadNotFound) {
		t.Fatalf("after the drop: %v", err)
	}
}

func TestSandboxVolumeUploadsRetryAndExpire(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	u := receiveUpload(t, s, "data", "/a", 1)
	var tried []string
	for i := range api.SandboxVolumeUploadAttempts {
		job, ok, err := s.ClaimSandboxVolumeUploads(ctx)
		if err != nil || !ok || job.BaseVersionID != "" || job.Uploads[0].Attempts != i+1 {
			t.Fatalf("claim %d = %+v, %v, %v", i, job, ok, err)
		}
		tried = append(tried, job.VersionID)
		if err := s.RetrySandboxVolumeUploads(ctx, job, time.Hour, "gave up"); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := s.ClaimSandboxVolumeUploads(ctx); ok {
			t.Fatal("claimed before its wait ran out")
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET retry_at=now()-interval '1 second' WHERE retry_at IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.SandboxVolumeUpload(ctx, account, vol.ID, u.ID); got.State != "failed" || got.Error != "gave up" {
		t.Fatalf("after the last attempt = %+v", got)
	}
	expired := func() int {
		t.Helper()
		refs, err := s.ExpiredSandboxVolumeUploads(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(refs)
	}
	if n := expired(); n != 0 {
		t.Fatalf("expired at once: %d", n)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET updated_at=now()-interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	// Every version it was tried in goes with it, unless it is the volume's.
	if refs, err := s.ExpiredSandboxVolumeUploads(ctx, 10); err != nil || len(refs) != 1 || refs[0].VolumeID != vol.ID || !sameIDs(refs[0].Unrecorded, tried) {
		t.Fatalf("expired after a day: %+v, %v; tried %v", refs, err, tried)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at)
		VALUES ($1, $2, $3, 'n', 'upload', 'stored', now())`, tried[0], vol.ID, account); err != nil {
		t.Fatal(err)
	}
	if refs, _ := s.ExpiredSandboxVolumeUploads(ctx, 10); len(refs) != 1 || !sameIDs(refs[0].Unrecorded, tried[1:]) {
		t.Fatalf("with a recorded version: %+v", refs)
	}
	if err := s.PurgeSandboxVolumeUpload(ctx, u.ID); err != nil || expired() != 0 {
		t.Fatalf("purge: %v", err)
	}
	// A deleted volume's uploads go, pending ones too, and are not claimed.
	receiveUpload(t, s, "data", "/b", 1)
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "data"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.ClaimSandboxVolumeUploads(ctx); ok || expired() != 1 {
		t.Fatal("a deleted volume's upload was claimed or kept")
	}
}

func TestSandboxVolumeUploadLimits(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	// Files over one version's bytes wait for the next one.
	const want = 4
	for range want + 1 {
		receiveUpload(t, s, "data", "/big", int64(api.SandboxVolumeUploadBatchBytes/want))
	}
	job, ok, err := s.ClaimSandboxVolumeUploads(ctx)
	if err != nil || !ok || len(job.Uploads) != want {
		t.Fatalf("claimed %d uploads, want %d (%v)", len(job.Uploads), want, err)
	}
	// Every upload failed: there is no version.
	failed := map[string]string{}
	for _, id := range job.IDs() {
		failed[id] = "no room"
	}
	if done, err := s.FinishSandboxVolumeUploads(ctx, job, agents.SandboxVolumeUploadResult{Failed: failed}); err != nil || !done {
		t.Fatalf("finish = %v, %v", done, err)
	}
	if v, _ := s.SandboxNamedVolume(ctx, account, "data"); v.LatestVersion != nil || v.PendingUploads != 1 {
		t.Fatalf("after = %+v", v)
	}
	// A volume deleted meanwhile takes no version.
	job, _, err = s.ClaimSandboxVolumeUploads(ctx)
	if err != nil || len(job.Uploads) != 1 {
		t.Fatalf("second claim = %+v, %v", job, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET deleted_at=now() WHERE id=$1`, vol.ID); err != nil {
		t.Fatal(err)
	}
	if done, err := s.FinishSandboxVolumeUploads(ctx, job, agents.SandboxVolumeUploadResult{VersionID: uuid.NewString(), NodeID: "n", SizeBytes: 1, DataChunks: 1}); err != nil || done {
		t.Fatalf("finish on a deleted volume = %v, %v", done, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_named_volumes SET deleted_at=NULL WHERE id=$1`, vol.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_volume_uploads (account_id, volume_id, path, mode)
		SELECT $1, $2, '/x', 420 FROM generate_series(1, $3)`, account, vol.ID, api.SandboxVolumeUploadsPendingMax); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/a", 0o644); !errors.As(err, &limit) || limit.Limit != "SandboxVolumeUploadsPendingMax" {
		t.Fatalf("over the cap: %v", err)
	}
	if _, err := s.EditSandboxVolumeFiles(ctx, account, "data", agents.SandboxVolumeEdit{Operation: "delete", Path: "/a"}); !errors.As(err, &limit) {
		t.Fatalf("a delete over the cap: %v", err)
	}
}

// Replicas woken by one notification: one of them claims.
func TestSandboxVolumeUploadsAreClaimedOnce(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 5}); err != nil {
		t.Fatal(err)
	}
	receiveUpload(t, s, "data", "/a", 1)
	for round := range 40 {
		var claims atomic.Int32
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, ok, err := s.ClaimSandboxVolumeUploads(ctx); err != nil {
					t.Error(err)
				} else if ok {
					claims.Add(1)
				}
			})
		}
		wg.Wait()
		if claims.Load() != 1 {
			t.Fatalf("round %d: %d claims", round, claims.Load())
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET claimed_until=NULL`); err != nil {
			t.Fatal(err)
		}
	}
	// One that lost its claim does not touch the next one's.
	old, _, err := s.ClaimSandboxVolumeUploads(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET claimed_until=now()-interval '1 second', attempts=0`); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimSandboxVolumeUploads(ctx); err != nil || !ok {
		t.Fatalf("claim again = %v, %v", ok, err)
	}
	if err := s.RetrySandboxVolumeUploads(ctx, old, 0, "late"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.ClaimSandboxVolumeUploads(ctx); ok {
		t.Fatal("a late retry gave another replica's claim away")
	}
}

func sameIDs(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// A volume whose uploads fail together gets them one at a time, so only the
// bad one fails; and none holds the volume for long.
func TestSandboxVolumeUploadsTriedAlone(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: "data", SizeGB: 1, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	var ups []agents.SandboxVolumeUpload
	for _, p := range []string{"/good", "/bad", "/good2"} {
		ups = append(ups, receiveUpload(t, s, "data", p, 1))
	}
	claim := func(paths ...string) agents.SandboxVolumeUploadJob {
		t.Helper()
		job, ok, err := s.ClaimSandboxVolumeUploads(ctx)
		var got []string
		for _, u := range job.Uploads {
			got = append(got, u.Path)
		}
		if err != nil || !ok || !slices.Equal(got, paths) {
			t.Fatalf("claimed %v, %v; want %v", got, err, paths)
		}
		return job
	}
	retry := func(job agents.SandboxVolumeUploadJob) {
		t.Helper()
		if err := s.RetrySandboxVolumeUploads(ctx, job, 0, "gave up"); err != nil {
			t.Fatal(err)
		}
	}
	state := func(i int) string {
		u, _ := s.SandboxVolumeUpload(ctx, account, vol.ID, ups[i].ID)
		return u.State
	}
	for range api.SandboxVolumeUploadBatchTries {
		retry(claim("/good", "/bad", "/good2"))
	}
	apply := func(job agents.SandboxVolumeUploadJob) {
		t.Helper()
		if done, err := s.FinishSandboxVolumeUploads(ctx, job, agents.SandboxVolumeUploadResult{VersionID: job.VersionID, NodeID: "n", SizeBytes: 1, DataChunks: 1}); err != nil || !done {
			t.Fatalf("finish = %v, %v", done, err)
		}
	}
	apply(claim("/good"))
	for range api.SandboxVolumeUploadAttempts - api.SandboxVolumeUploadBatchTries {
		retry(claim("/bad"))
	}
	last := claim("/good2")
	if state(0) != "applied" || state(1) != "failed" || state(2) != "pending" {
		t.Fatalf("states = %s %s %s", state(0), state(1), state(2))
	}
	// Past the time limit a failed try ends every upload of the volume.
	ups = append(ups, receiveUpload(t, s, "data", "/late", 1))
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET created_at=now()-interval '31 minutes', attempts=1 WHERE state='pending'`); err != nil {
		t.Fatal(err)
	}
	retry(last)
	if state(2) != "failed" || state(3) != "failed" {
		t.Fatalf("past the limit = %s %s", state(2), state(3))
	}
}

// One account's slow volumes leave agentd's writers to others.
func TestSandboxVolumeUploadsOneVolumeAnAccount(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	for _, name := range []string{"one", "two"} {
		if _, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 1, Max: 5}); err != nil {
			t.Fatal(err)
		}
		receiveUpload(t, s, name, "/a", 1)
	}
	var claims atomic.Int32
	var first agents.SandboxVolumeUploadJob
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if job, ok, err := s.ClaimSandboxVolumeUploads(ctx); err != nil {
				t.Error(err)
			} else if ok && claims.Add(1) == 1 {
				first = job
			}
		})
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatalf("%d volumes of the account are written at once", claims.Load())
	}
	// One that waits for another try is not being written.
	if err := s.RetrySandboxVolumeUploads(ctx, first, time.Hour, "gave up"); err != nil {
		t.Fatal(err)
	}
	if job, ok, err := s.ClaimSandboxVolumeUploads(ctx); err != nil || !ok || job.VolumeID == first.VolumeID {
		t.Fatalf("the other volume = %+v, %v, %v", job, ok, err)
	}
}

// A writer that had a VM and ended without a final version left its last
// writes on its node only: an upload would replace them.
func TestSandboxVolumeUploadAfterUnsavedWrites(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, ids := storedVolume(t, pool, s, "data", 2)
	lose := func(node any) {
		t.Helper()
		sess := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW}}}) //nolint:contextcheck // the helper has its own.
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='failed', node_id=$2, closed_at=now()-interval '2 minutes' WHERE id=$1`, sess.ID, node); err != nil {
			t.Fatal(err)
		}
		if n, err := s.ReleaseEndedSandboxNamedVolumeWriters(ctx); err != nil || n != 1 {
			t.Fatalf("release = %d, %v", n, err)
		}
	}
	begin := func() error {
		u, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/a", 0o644)
		if err == nil {
			err = s.DropSandboxVolumeUpload(ctx, u.ID)
		}
		return err
	}
	lose(nil)
	if err := begin(); err != nil {
		t.Fatalf("after a session that never ran: %v", err)
	}
	begun, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/b", 0o644)
	if err != nil {
		t.Fatal(err)
	}
	lose("agents-1")
	if err := begin(); !errors.Is(err, agents.ErrNamedVolumeUnsaved) {
		t.Fatalf("after a lost writer: %v", err)
	}
	if _, err := s.ReceiveSandboxVolumeUpload(ctx, account, vol.ID, begun.ID, 1, strings.Repeat("a", 64)); !errors.Is(err, agents.ErrNamedVolumeUnsaved) {
		t.Fatalf("an upload begun before it: %v", err)
	}
	// A later writer's version has them.
	next := admitSandbox(t, s, agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW}}})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='ready', lease_token='tok', lease_expires_at=now()+interval '1 minute', node_id='agents-1' WHERE id=$1`, next.ID); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := s.RecordSandboxNamedVolumeVersion(ctx, next.ID, "tok", agents.SandboxNamedVolumeVersionRecord{VolumeID: vol.ID, VersionID: uuid.NewString(),
		NodeID: "agents-1", SizeBytes: 1, DataChunks: 1, Final: true}); err != nil || !ok {
		t.Fatalf("final version = %v, %v", ok, err)
	}
	if err := begin(); err != nil {
		t.Fatalf("after the next writer: %v", err)
	}
	// A rollback gives them up.
	lose("agents-1")
	if _, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[0]); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.PendingSandboxNamedVolumeCopies(ctx, 10)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("copies = %+v, %v", jobs, err)
	}
	if ok, err := s.FinishSandboxNamedVolumeCopy(ctx, jobs[0], uuid.NewString()); err != nil || !ok {
		t.Fatalf("rollback = %v, %v", ok, err)
	}
	if err := begin(); err != nil {
		t.Fatalf("after a rollback: %v", err)
	}
	// Also one to the newest version, the only one there may be.
	lose("agents-1")
	v, err := s.SandboxNamedVolume(ctx, account, "data")
	if err != nil {
		t.Fatal(err)
	}
	if v, err = s.RollbackSandboxNamedVolume(ctx, account, "data", v.LatestVersion.ID); err != nil || v.CopyFromVersionID == "" {
		t.Fatalf("rollback to the newest = %+v, %v", v, err)
	}
	if jobs, err = s.PendingSandboxNamedVolumeCopies(ctx, 10); err != nil || len(jobs) != 1 {
		t.Fatalf("copies = %+v, %v", jobs, err)
	}
	if ok, err := s.FinishSandboxNamedVolumeCopy(ctx, jobs[0], uuid.NewString()); err != nil || !ok {
		t.Fatalf("rollback to the newest = %v, %v", ok, err)
	}
	if err := begin(); err != nil {
		t.Fatalf("after a rollback to the newest: %v", err)
	}
}

// A change that waited for the volume's lock sees the upload received by the
// transaction it waited for.
func TestSandboxVolumeUploadReceivedWhileLocked(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, ids := storedVolume(t, pool, s, "data", 2)
	u, err := s.BeginSandboxVolumeUpload(ctx, account, "data", "/a", 0o644)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM sandbox_named_volumes WHERE id=$1 FOR UPDATE`, vol.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.RollbackSandboxNamedVolume(ctx, account, "data", ids[0])
		done <- err
	}()
	for waiting := 0; waiting == 0; time.Sleep(10 * time.Millisecond) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Fatalf("did not wait for the lock: %v", err)
		default:
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE sandbox_volume_uploads SET state='pending', size_bytes=1, sha256=$2 WHERE id=$1`, u.ID, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, agents.ErrNamedVolumeUploading) {
		t.Fatalf("a rollback past an upload: %v", err)
	}
}

// adr: 20261228053000 amendment 1 — a delete, a move and a new directory are
// claimed with the uploads in the order they came, and hold a writer up as
// uploads do; the claim records the nodes that may write it.
func TestSandboxVolumeEdits(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	vol, _ := storedVolume(t, pool, s, "data", 1)
	first := receiveUpload(t, s, "data", "/a", 10)
	want := []string{first.ID}
	for _, e := range []agents.SandboxVolumeEdit{
		{Operation: "move", Path: "/a", ToPath: "/b/c"},
		{Operation: "delete", Path: "/old", Recursive: true},
		{Operation: "mkdir", Path: "/new", Mode: 0o755},
	} {
		u, err := s.EditSandboxVolumeFiles(ctx, account, "data", e)
		if err != nil || u.State != "pending" || u.VolumeID != vol.ID || u.Operation != e.Operation || u.Path != e.Path || u.ToPath != e.ToPath ||
			u.Recursive != e.Recursive || u.SizeBytes != 0 {
			t.Fatalf("%s = %+v, %v", e.Operation, u, err)
		}
		want = append(want, u.ID)
	}
	if _, err := s.EditSandboxVolumeFiles(ctx, uuid.NewString(), "data", agents.SandboxVolumeEdit{Operation: "delete", Path: "/a"}); !errors.Is(err, agents.ErrNamedVolumeNotFound) {
		t.Fatalf("another account's volume: %v", err)
	}
	if v, _ := s.SandboxNamedVolume(ctx, account, "data"); v.PendingUploads != 4 {
		t.Fatalf("pending = %d", v.PendingUploads)
	}
	attach := func() (agents.Sandbox, error) {
		return s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Volumes: []agents.SandboxVolumeAttach{{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRW}}}))
	}
	if _, err := attach(); !errors.Is(err, agents.ErrNamedVolumeUploading) {
		t.Fatalf("writer meanwhile: %v", err)
	}
	job, ok, err := s.ClaimSandboxVolumeUploads(ctx)
	if err != nil || !ok || !slices.Equal(job.IDs(), want) || job.Uploads[1].ToPath != "/b/c" || !job.Uploads[2].Recursive || job.Uploads[3].Operation != "mkdir" {
		t.Fatalf("claim = %+v, %v, %v", job, ok, err)
	}
	writers := func() (out []string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT writer_node_ids FROM sandbox_volume_uploads WHERE id=$1`, first.ID).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if err := s.PlaceSandboxVolumeUploads(ctx, job, []string{"n1", "n2"}); err != nil || !slices.Equal(writers(), []string{"n1", "n2"}) {
		t.Fatalf("placed = %v, %v", writers(), err)
	}
	// Claimed again after the claim ran out: the nodes of the first may no
	// longer be placed, nor count.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_volume_uploads SET claimed_until=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := s.PlaceSandboxVolumeUploads(ctx, job, []string{"n1"}); err == nil {
		t.Fatal("placed past the claim")
	}
	again, ok, err := s.ClaimSandboxVolumeUploads(ctx)
	if err != nil || !ok || len(writers()) != 0 {
		t.Fatalf("second claim = %v, %v, writers %v", ok, err, writers())
	}
	if err := s.PlaceSandboxVolumeUploads(ctx, job, []string{"n1"}); err == nil {
		t.Fatal("the first claim placed the second")
	}
	if done, err := s.FinishSandboxVolumeUploads(ctx, again, agents.SandboxVolumeUploadResult{VersionID: uuid.NewString(), NodeID: "n1", SizeBytes: 1, DataChunks: 1}); err != nil || !done {
		t.Fatalf("finish = %v, %v", done, err)
	}
	if _, err := attach(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EditSandboxVolumeFiles(ctx, account, "data", agents.SandboxVolumeEdit{Operation: "delete", Path: "/a"}); !errors.Is(err, agents.ErrNamedVolumeInUse) {
		t.Fatalf("under a writer: %v", err)
	}
}
