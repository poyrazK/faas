package fcvm

// adr: 20270101200000 — sessions' volumes, the copies jobs write and the ones
// apps read share one disk budget per node.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// sharedDisk is a node whose read copies are sparse files counted at their
// length, with a budget of gb.
type sharedDisk struct {
	t       *testing.T
	sandbox *SandboxVolumes
	jobs    *SandboxVolumes
	reads   *VolumeReadCache
	used    time.Time
}

func newSharedDisk(t *testing.T, gb int) *sharedDisk {
	t.Helper()
	d := &sharedDisk{t: t, sandbox: NewSandboxVolumes(t.TempDir()), jobs: NewSandboxVolumes(t.TempDir()), used: time.Now().Add(-time.Hour)}
	d.jobs.run = (&volumeRuns{fs: 1 << 30}).run
	d.reads = NewVolumeReadCache(t.TempDir(), int64(api.VolumeReadCacheDefaultGB)<<30, d.sandbox)
	d.reads.disk = func(string) (int64, int64, error) { return 1000 * budgetGB, 900 * budgetGB, nil }
	d.reads.bytesOf = func(info os.FileInfo) int64 { return info.Size() }
	d.sandbox.ShareBudget(d.reads, d.jobs)
	if err := d.sandbox.SetNodeBudgetGB(gb); err != nil {
		t.Fatal(err)
	}
	return d
}

// copyOf adds a copy of gb, used after the earlier ones, and its readers.
func (d *sharedDisk) copyOf(version string, gb int64, readers ...string) string {
	d.t.Helper()
	path, err := d.reads.path(backupAccount, version)
	if err != nil {
		d.t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		d.t.Fatal(err)
	}
	if err := os.Truncate(path, gb*budgetGB); err != nil {
		d.t.Fatal(err)
	}
	d.used = d.used.Add(time.Minute)
	if err := os.Chtimes(path, d.used, d.used); err != nil {
		d.t.Fatal(err)
	}
	for _, r := range readers {
		d.reads.addReader(path, r)
	}
	return path
}

func TestSessionsTakeTheDiskOfCopiesNothingReads(t *testing.T) {
	d := newSharedDisk(t, 80)
	oldest, newer := d.copyOf("v1", 10), d.copyOf("v2", 10)
	read := d.copyOf("v3", 10, "vm")
	want := []SandboxVolumeClaim{claimOf("a", 60)}
	if err := d.sandbox.Fits(want); err != nil {
		t.Fatalf("idle copies kept a session out: %v", err)
	}
	if !fileThere(oldest) {
		t.Fatal("asking for room removed a copy")
	}
	mustClaim(t, d.sandbox, want...)
	if fileThere(oldest) || !fileThere(newer) || !fileThere(read) {
		t.Fatal("not just the longest unused copy went")
	}
	// The share apps keep stays, whoever asks.
	if _, err := d.sandbox.Claim([]SandboxVolumeClaim{claimOf("b", 1)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a session took the disk apps keep: %v", err)
	}
	if !fileThere(newer) {
		t.Fatal("a refused session removed a copy")
	}
}

func TestCopiesInUseKeepSessionsOut(t *testing.T) {
	d := newSharedDisk(t, 80)
	d.copyOf("v1", 30, "vm")
	if _, err := d.sandbox.Claim([]SandboxVolumeClaim{claimOf("a", 60)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a session was promised disk a VM reads from: %v", err)
	}
	d.reads.Release("vm")
	mustClaim(t, d.sandbox, claimOf("a", 60))
}

// The smallest budget still takes the largest session.
func TestTheLargestSessionFitsBesideIdleCopies(t *testing.T) {
	d := newSharedDisk(t, api.LargestSandboxVolumeSessionGB())
	d.copyOf("v1", 20)
	mustClaim(t, d.sandbox, claimOf("a", api.LargestSandboxVolumeSessionGB()))
}

func TestReadCopiesTakeWhatSessionsLeave(t *testing.T) {
	d := newSharedDisk(t, 80)
	release := mustClaim(t, d.sandbox, claimOf("a", 60))
	if err := d.reads.reserve("v1", 21*budgetGB); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("a copy took disk promised to a session: %v", err)
	}
	if d.sandbox.RefusedClaims() != 1 {
		t.Fatal("the refusal is not counted")
	}
	if err := d.reads.reserve("v1", 20*budgetGB); err != nil {
		t.Fatal(err)
	}
	d.reads.unreserve("v1")
	release()
	if err := d.reads.reserve("v1", 41*budgetGB); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("the copies passed their own limit: %v", err)
	}
}

// The free-disk floor counts the downloads that still run, and a claim makes
// room above it by dropping idle copies.
func TestSharedFreeDiskFloor(t *testing.T) {
	d := newSharedDisk(t, 80)
	free := 60 * budgetGB
	jailer := &JailerVMM{}
	jailer.CountVolumeDisk(d.sandbox.UnwrittenBytes)
	d.sandbox.KeepFreeDisk(jailer.SandboxMinFreeDiskBytes) // 20 GB
	d.sandbox.budget.free = func(string) (int64, error) { return free, nil }
	d.reads.disk = func(string) (int64, int64, error) { return 100 * budgetGB, free, nil }
	if err := d.reads.reserve("v1", 30*budgetGB); err != nil {
		t.Fatal(err)
	}
	if got := jailer.SandboxMinFreeDiskBytes(); got != 50*budgetGB {
		t.Fatalf("floor = %d GB with 30 to download, want 50", got/budgetGB)
	}
	if err := d.reads.reserve("v2", 10*budgetGB); err != nil {
		t.Fatalf("the running download was counted twice: %v", err)
	}
	d.reads.unreserve("v2")
	if err := d.reads.reserve("v2", 11*budgetGB); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("a copy went below the floor: %v", err)
	}
	if _, err := d.sandbox.Claim([]SandboxVolumeClaim{claimOf("a", 11)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a session took the disk of a running download: %v", err)
	}
	d.reads.unreserve("v1")

	oldest, newer := d.copyOf("v3", 10), d.copyOf("v4", 20)
	free = 30 * budgetGB
	mustClaim(t, d.sandbox, claimOf("a", 15))
	if fileThere(oldest) || !fileThere(newer) {
		t.Fatal("a claim short of disk did not remove just the longest unused copy")
	}
}

// A copy a job writes counts at its full size from before it exists until it
// is stored or dropped, also after a restart.
func TestJobCopiesTakeVolumeBudget(t *testing.T) {
	d := newSharedDisk(t, 80)
	m := (&Manager{}).WithVolumeReads(d.reads).WithJobVolumes(d.jobs)
	boot := func(gb int) (JobBootRequest, error) {
		req := JobBootRequest{Instance: uuid.NewString(), AccountID: backupAccount,
			Volumes: []JobVolume{{VolumeID: uuid.NewString(), MountPath: "/out", Write: true, SizeGB: gb}}}
		_, err := m.acquireJobVolumes(context.Background(), req)
		return req, err
	}
	first, err := boot(10)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.sandbox.ClaimedBytes(); got != 10*budgetGB {
		t.Fatalf("claimed %d bytes, want the job's 10 GB", got)
	}
	release := mustClaim(t, d.sandbox, claimOf("a", 65))
	if _, err := boot(6); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a job's copy passed the budget: %v", err)
	}
	release()

	// The next vmmd finds the copy before its job is published.
	next := NewSandboxVolumes(t.TempDir())
	jobs := NewSandboxVolumes(d.jobs.Root)
	jobs.run = d.jobs.run
	next.ShareBudget(NewVolumeReadCache(d.reads.root, d.reads.maxBytes, next), jobs)
	after := (&Manager{}).WithJobVolumes(jobs)
	if got := next.ClaimedBytes(); got != 10*budgetGB {
		t.Fatalf("after a restart %d bytes are claimed, want 10 GB", got)
	}
	if err := after.DropJobVolume(backupAccount, first.Instance); err != nil {
		t.Fatal(err)
	}
	if got := next.ClaimedBytes(); got != 0 {
		t.Fatalf("a dropped copy keeps %d bytes", got)
	}
}

// Copies go whole. One whose removal leaves apps their share goes before an
// older one whose removal does not.
func TestRoomComesFirstFromCopiesPastTheShare(t *testing.T) {
	d := newSharedDisk(t, 80)
	older, old, small := d.copyOf("v1", 10), d.copyOf("v2", 10), d.copyOf("v3", 5)
	mustClaim(t, d.sandbox, claimOf("a", 60))
	if !fileThere(older) || !fileThere(old) || fileThere(small) {
		t.Fatal("apps lost more than they had to")
	}
}

// A job's claim never removes the versions the same job is about to read.
func TestAJobsCopyLeavesTheVersionsItReads(t *testing.T) {
	d := newSharedDisk(t, 80)
	mustClaim(t, d.sandbox, claimOf("a", 40))
	m := (&Manager{}).WithVolumeReads(d.reads).WithJobVolumes(d.jobs)
	req := JobBootRequest{Instance: uuid.NewString(), AccountID: backupAccount,
		Volumes: []JobVolume{{VolumeID: uuid.NewString(), MountPath: "/out", Write: true, SizeGB: 10}}}
	var paths []string
	for range 3 {
		version := uuid.NewString()
		paths = append(paths, d.copyOf(version, 10))
		req.Volumes = append(req.Volumes, JobVolume{VolumeID: uuid.NewString(), VersionID: version, MountPath: "/in" + version})
	}
	unused := d.copyOf("unused", 10)
	if _, err := m.acquireJobVolumes(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if !fileThere(path) {
			t.Fatal("the job's claim removed a version it reads")
		}
	}
	if fileThere(unused) {
		t.Fatal("nothing made room")
	}
}
