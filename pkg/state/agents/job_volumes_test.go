// adr: 20261228093500 §4 — Postgres fixes what a job run reads as it is
// created. A run that writes has the volume's one writer lease from its first
// attempt until it ends, and only the attempt holding the task makes a version.
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestJobRunVolumes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	volume := func(name string) agents.SandboxNamedVolume {
		t.Helper()
		v, err := s.CreateSandboxNamedVolume(ctx, agents.SandboxNamedVolumeCreate{AccountID: account, Name: name, SizeGB: 4, Max: 5})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	version := func(vol string) string {
		id := uuid.NewString()
		exec(`INSERT INTO sandbox_named_volume_versions (id, volume_id, account_id, node_id, reason, state, stored_at, created_at)
			VALUES ($1, $2, $3, 'node-a', 'end', 'stored', now(), now()-interval '3 days')`, id, vol, account)
		exec(`UPDATE sandbox_named_volumes SET latest_version_id=$2 WHERE id=$1`, vol, id)
		return id
	}
	job := uuid.NewString()
	exec(`INSERT INTO jobs (id, account_id) VALUES ($1, $2)`, job, account)
	newRun := func(tasks int) (string, error) {
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO job_runs (job_id, account_id, tasks) VALUES ($1, $2, $3) RETURNING id::text`, job, account, tasks).Scan(&id)
		return id, err
	}
	run := func() string {
		t.Helper()
		id, err := newRun(1)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	claim := func(run string) agents.JobAttempt {
		a := agents.JobAttempt{RunID: run, InstanceID: uuid.NewString(), LeaseToken: uuid.NewString()}
		exec(`INSERT INTO job_tasks (run_id, status, instance_id, lease_token, lease_expires_at) VALUES ($1, 'claimed', $2, $3, now()+interval '1 minute')
			ON CONFLICT (run_id, task_index) DO UPDATE SET status='claimed', instance_id=$2, lease_token=$3, lease_expires_at=now()+interval '1 minute'`,
			run, a.InstanceID, a.LeaseToken)
		return a
	}
	constraint := func(err error) string {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			return pg.ConstraintName + " " + pg.Detail
		}
		return ""
	}

	data, out := volume("data"), volume("out")
	reads := agents.SandboxVolumeAttach{Volume: "data", MountPath: "/data", Mode: agents.SandboxVolumeRO}
	writes := agents.SandboxVolumeAttach{Volume: "out", MountPath: "/out", Mode: agents.SandboxVolumeRW}
	if err := s.SetJobVolumes(ctx, account, job, []agents.SandboxVolumeAttach{reads, writes}); !errors.Is(err, agents.ErrNamedVolumeNoVersion) {
		t.Fatalf("a job reads an empty volume = %v", err)
	}
	d1 := version(data.ID)
	if err := s.SetJobVolumes(ctx, uuid.NewString(), job, nil); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account's job = %v", err)
	}
	if err := s.SetJobVolumes(ctx, account, job, []agents.SandboxVolumeAttach{reads, writes}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.JobVolumes(ctx, job); err != nil || len(got[job]) != 2 || got[job][0].Name != "data" || got[job][1].Mode != agents.SandboxVolumeRW {
		t.Fatalf("job volumes = %+v, %v", got, err)
	}
	if _, err := newRun(2); constraint(err) != "job_volume_writer_tasks out" {
		t.Fatalf("two tasks write one volume = %v", err)
	}

	// The run keeps what it started with.
	first := run()
	d2 := version(data.ID)
	vols, err := s.JobRunVolumes(ctx, first)
	if err != nil || len(vols) != 2 || vols[0].VersionID != d1 || !vols[0].Stored || !vols[1].Writes() || vols[1].VersionID != "" || vols[1].SizeGB != 4 {
		t.Fatalf("run volumes = %+v, %v", vols, err)
	}
	if marked, err := s.MarkSandboxNamedVolumeVersionDeleted(ctx, d1); err != nil || marked {
		t.Fatalf("deleted a version a run reads = %v, %v", marked, err)
	}

	// One writer: the first run keeps the lease over its attempts.
	second := run()
	if base, err := s.TakeJobVolumeWriter(ctx, first, out.ID); err != nil || base != "" {
		t.Fatalf("first writer = %q, %v", base, err)
	}
	var inUse *agents.NamedVolumeInUseError
	if _, err := s.TakeJobVolumeWriter(ctx, second, out.ID); !errors.As(err, &inUse) || inUse.JobRun != first {
		t.Fatalf("second writer = %v", err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "out"); !errors.As(err, &inUse) {
		t.Fatalf("delete a volume a job writes = %v", err)
	}
	a := claim(first)
	stale := agents.JobAttempt{RunID: first, InstanceID: uuid.NewString(), LeaseToken: a.LeaseToken}
	if _, err := s.BeginJobVolumePublish(ctx, stale, nil, time.Hour); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another attempt publishes = %v", err)
	}
	v1 := agents.JobVolumeVersion{VersionID: uuid.NewString(), NodeID: "node-a", SizeBytes: 4 << 30, DataChunks: 3, UploadedBytes: 99}
	if held, err := s.RecordJobVolumeVersion(ctx, a, v1); err != nil || held {
		t.Fatalf("recorded before the attempt succeeded = %v, %v", held, err)
	}
	manifest := json.RawMessage(`{"version": 1}`)
	if pub, err := s.BeginJobVolumePublish(ctx, a, manifest, time.Hour); err != nil || pub.VolumeID != out.ID || pub.AccountID != account {
		t.Fatalf("begin = %+v, %v", pub, err)
	}
	if pub, err := s.BeginJobVolumePublish(ctx, a, nil, time.Hour); err != nil || string(pub.OutputManifest) != string(manifest) {
		t.Fatalf("a scheduler that restarted reads %+v, %v", pub, err)
	}
	if got, err := s.PublishingJobAttempts(ctx, 10); err != nil || len(got) != 1 || got[0].JobAttempt != a || got[0].AccountID != account {
		t.Fatalf("publishing = %+v, %v", got, err)
	}
	for range 2 { // An answer can be lost.
		if held, err := s.RecordJobVolumeVersion(ctx, a, v1); err != nil || !held {
			t.Fatalf("record = %v, %v", held, err)
		}
	}
	vol, err := s.SandboxNamedVolume(ctx, account, "out")
	if err != nil || vol.LatestVersion == nil || vol.LatestVersion.ID != v1.VersionID || vol.WriterJobRunID != first {
		t.Fatalf("after the publication: %+v, %v", vol, err)
	}
	if got, err := s.SandboxNamedVolumeVersions(ctx, account, "out", 5); err != nil || len(got) != 1 || got[0].JobRunID != first {
		t.Fatalf("versions = %+v, %v", got, err)
	}

	// The lease ends with the run, and the next writer starts from its output,
	// unless a sandbox's last writes never reached a version.
	exec(`UPDATE job_tasks SET status='succeeded' WHERE run_id=$1`, first)
	exec(`UPDATE job_runs SET aggregate_status='succeeded' WHERE id=$1`, first)
	exec(`UPDATE sandbox_named_volumes SET unsaved_writes=true WHERE id=$1`, out.ID)
	if _, err := s.TakeJobVolumeWriter(ctx, second, out.ID); !errors.Is(err, agents.ErrNamedVolumeUnsaved) {
		t.Fatalf("a job writes over unsaved writes = %v", err)
	}
	if v, err := s.SandboxNamedVolume(ctx, account, "out"); err != nil || v.WriterJobRunID != "" {
		t.Fatalf("the refused run kept the lease: %+v, %v", v, err)
	}
	exec(`UPDATE sandbox_named_volumes SET unsaved_writes=false WHERE id=$1`, out.ID)
	if base, err := s.TakeJobVolumeWriter(ctx, second, out.ID); err != nil || base != v1.VersionID {
		t.Fatalf("the next writer = %q, %v", base, err)
	}
	if vols, err := s.JobRunVolumes(ctx, second); err != nil || vols[0].VersionID != d2 {
		t.Fatalf("the second run reads %+v, %v", vols, err)
	}

	// A cancelled run publishes nothing more.
	b := claim(second)
	if _, err := s.BeginJobVolumePublish(ctx, b, nil, time.Hour); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE job_tasks SET status='cancelled' WHERE run_id=$1`, second)
	exec(`UPDATE job_runs SET aggregate_status='cancelled' WHERE id=$1`, second)
	v2 := v1
	v2.VersionID = uuid.NewString()
	if held, err := s.RecordJobVolumeVersion(ctx, b, v2); err != nil || held {
		t.Fatalf("a cancelled run recorded = %v, %v", held, err)
	}
	if _, err := s.TakeJobVolumeWriter(ctx, second, out.ID); !errors.Is(err, agents.ErrJobRunEnded) {
		t.Fatalf("a run that ended writes = %v", err)
	}

	// Both runs over: only the job itself keeps the volume.
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "out"); !errors.As(err, &inUse) || inUse.Jobs != 1 {
		t.Fatalf("delete a volume a job attaches = %v", err)
	}
	if err := s.SetJobVolumes(ctx, account, job, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteSandboxNamedVolume(ctx, account, "out"); err != nil {
		t.Fatal(err)
	}
}
