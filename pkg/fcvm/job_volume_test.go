package fcvm

// adr: 20261228093500 §4

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/volbackup"
)

// The copy a job wrote becomes one version however often the scheduler asks,
// uploads only what changed, and is gone afterwards.
func TestPublishJobVolume(t *testing.T) {
	ctx := context.Background()
	v, store, _, write := volumeFixture(t)
	write(0, "kept")
	write(64<<20, "old")
	account, volume, base := backupAccount, backupSandbox, uuid.NewString()
	if _, err := v.Backup(ctx, store, account, volume, base); err != nil {
		t.Fatal(err)
	}
	jobs := NewSandboxVolumes(t.TempDir())
	jobs.run = (&volumeRuns{fs: 1 << 30}).run
	reads := NewVolumeReadCache(t.TempDir(), 1<<40, v)
	reads.disk = func(string) (int64, int64, error) { return 100 << 30, 90 << 30, nil }
	m := (&Manager{storage: store}).WithVolumeReads(reads).WithJobVolumes(jobs)

	req := JobBootRequest{Instance: uuid.NewString(), AccountID: account,
		Volumes: []JobVolume{{VolumeID: volume, VersionID: base, MountPath: "/out", Write: true, SizeGB: 1}}}
	drives, err := m.acquireJobVolumes(ctx, req)
	if err != nil || len(drives) != 1 || drives[0].ReadOnly {
		t.Fatalf("drives = %+v, %v", drives, err)
	}
	f, err := os.OpenFile(drives[0].Path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("new"), 64<<20); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	reads.Release(req.Instance)

	p := JobVolumePublish{Instance: req.Instance, AccountID: account, VolumeID: volume, VersionID: uuid.NewString()}
	b, err := m.PublishJobVolume(ctx, p)
	if err != nil || b.Stats.ChunksUploaded != 1 {
		t.Fatalf("publish = %+v, %v; want one changed chunk sent", b.Stats, err)
	}
	if again, err := m.PublishJobVolume(ctx, p); err != nil || again.Manifest.SizeBytes != b.Manifest.SizeBytes {
		t.Fatalf("asked again = %+v, %v", again.Manifest, err)
	}
	if _, err := os.Stat(drives[0].Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the copy stays: %v", err)
	}
	if _, err := volbackup.ReadManifest(ctx, store, account, volume, p.VersionID); err != nil {
		t.Fatal(err)
	}
	p.VersionID = uuid.NewString()
	if _, err := m.PublishJobVolume(ctx, p); !errors.Is(err, ErrJobVolumeGone) {
		t.Fatalf("publish without a copy = %v", err)
	}
}

// Copies whose scheduler went away are deleted, but not before it had time to
// come back.
func TestSweepJobVolumes(t *testing.T) {
	jobs := NewSandboxVolumes(t.TempDir())
	jobs.run = (&volumeRuns{}).run
	m := (&Manager{}).WithJobVolumes(jobs)
	path, _, err := jobs.Ensure(context.Background(), backupAccount, uuid.NewString(), 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 0}, {jobVolumeOrphanKeep - time.Minute, 0}, {jobVolumeOrphanKeep, 1}} {
		if n, err := m.SweepJobVolumes(now.Add(step.after)); err != nil || n != step.want {
			t.Fatalf("sweep after %s = %d, %v; want %d", step.after, n, err, step.want)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the copy stays: %v", err)
	}
}
