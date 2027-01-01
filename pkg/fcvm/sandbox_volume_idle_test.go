package fcvm

// adr: 20261231023000

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// changedBytes is storage.ChangedRanges by content, a piece at a time: some
// volumes here are 1 GB.
func changedBytes(prev, cur string) ([]storage.Range, error) {
	a, errA := os.Open(prev)
	b, errB := os.Open(cur)
	if err := errors.Join(errA, errB); err != nil {
		return nil, err
	}
	defer func() { _, _ = a.Close(), b.Close() }()
	x, y := make([]byte, 1<<20), make([]byte, 1<<20)
	for off := int64(0); ; off += int64(len(x)) {
		n, errA := a.ReadAt(x, off)
		m, errB := b.ReadAt(y, off)
		if !bytes.Equal(x[:n], y[:m]) {
			return []storage.Range{{Start: off, End: off + int64(max(n, m))}}, nil
		}
		if errors.Is(errA, io.EOF) && errors.Is(errB, io.EOF) {
			return nil, nil
		}
		if err := errors.Join(errA, errB); err != nil {
			return nil, err
		}
	}
}

// idleFixture has the volumes ids, oldest first, each 8 MB written and backed
// up, in a budget one larger session leaves nothing of.
func idleFixture(ctx context.Context, t *testing.T, ids ...string) (*SandboxVolumes, storage.StorageBackend, func(string) string) {
	t.Helper()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v := NewSandboxVolumes(t.TempDir())
	v.run = (&volumeRuns{fs: 1 << 30}).run
	// Test filesystems share no blocks between clones: compare the bytes.
	v.reflink = func(dst, src string) error {
		_, err := storage.CloneFile(dst, src)
		return err
	}
	v.changedRanges = changedBytes
	pathOf := func(id string) string {
		p, err := v.Path(backupAccount, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for i, id := range ids {
		if err := os.MkdirAll(filepath.Dir(pathOf(id)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pathOf(id), bytes.Repeat([]byte{byte(i + 1)}, 8<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := v.Backup(ctx, store, backupAccount, id, "backup-"+id); err != nil {
			t.Fatal(err)
		}
		used := time.Now().Add(time.Duration(i-len(ids)) * time.Hour)
		if err := os.Chtimes(pathOf(id), used, used); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.SetNodeBudgetGB(api.LargestSandboxVolumeSessionGB()); err != nil {
		t.Fatal(err)
	}
	return v, store, pathOf
}

const (
	idleA = "aaaaaaaa-1111-4111-8111-111111111111"
	idleB = "bbbbbbbb-1111-4111-8111-111111111111"
	idleC = "cccccccc-1111-4111-8111-111111111111"
)

func fileThere(path string) bool { _, err := os.Stat(path); return err == nil }

func TestIdleVolumesStayWhileThereIsRoom(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA, idleB)
	got, err := v.ReclaimIdle(ctx, store)
	if err != nil || got.Evicted != 0 || got.Bytes < 16<<20 {
		t.Fatalf("reclaim with room = %+v, %v", got, err)
	}
	if !fileThere(pathOf(idleA)) || !fileThere(pathOf(idleB)) {
		t.Fatal("a copy went with room for it")
	}
}

func TestIdleVolumesGoOldestFirstAndComeBack(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA, idleB, idleC)
	// Room for two of the three: the disk is short by one copy's bytes.
	want := int64(api.LargestSandboxVolumeSessionGB()) << 30
	v.budget.free = func(string) (int64, error) { return want, nil }
	v.budget.floor = func() int64 { return 1 << 20 }
	before, err := os.ReadFile(pathOf(idleA))
	if err != nil {
		t.Fatal(err)
	}
	got, err := v.ReclaimIdle(ctx, store)
	if err != nil || got.Evicted != 1 || got.Kept != 0 {
		t.Fatalf("reclaim = %+v, %v", got, err)
	}
	if fileThere(pathOf(idleA)) || !fileThere(pathOf(idleB)) || !fileThere(pathOf(idleC)) {
		t.Fatal("not the longest unused copy went")
	}
	if left := backupFiles(t, pathOf(idleA), ".backup*"); len(left) != 0 {
		t.Fatalf("its clones stayed: %v", left)
	}
	was, ok := v.Evicted(backupAccount, idleA)
	if !ok || was.ID != "backup-"+idleA || was.CreatedAt.IsZero() {
		t.Fatalf("evicted = %+v, %v", was, ok)
	}
	if _, err := v.RestoreBackup(ctx, store, backupAccount, idleA, was.ID); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(pathOf(idleA))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("the restored copy differs: %v", err)
	}
	// Deleting the volume forgets it whole.
	if err := v.Remove(backupAccount, idleA); err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Evicted(backupAccount, idleA); ok {
		t.Fatal("a deleted volume still names a backup")
	}
}

// A live session's promise leaves idle copies less room.
func TestIdleVolumesLeaveTheBudgetToLiveSessions(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA, idleB)
	release := mustClaim(t, v, SandboxVolumeClaim{AccountID: backupAccount, Key: idleA, SizeGB: api.LargestSandboxVolumeSessionGB()})
	got, err := v.ReclaimIdle(ctx, store)
	if err != nil || got.Evicted != 1 || !fileThere(pathOf(idleA)) || fileThere(pathOf(idleB)) {
		t.Fatalf("reclaim = %+v, %v; want the idle copy gone and the claimed one kept", got, err)
	}
	// The end of a session is the last use of its volume.
	start := time.Now().Add(-time.Minute)
	release()
	if info, err := os.Stat(pathOf(idleA)); err != nil || info.ModTime().Before(start) {
		t.Fatalf("a released volume was last used %v: %v", info.ModTime(), err)
	}
}

// A copy that may be the only one of something never goes.
func TestIdleVolumesWithUnstoredDataStay(t *testing.T) {
	ctx := context.Background()
	for name, spoil := range map[string]func(t *testing.T, v *SandboxVolumes, store storage.StorageBackend, path string){
		"written since its backup": func(t *testing.T, _ *SandboxVolumes, _ storage.StorageBackend, path string) {
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if _, err := f.WriteAt([]byte("new"), 100); err != nil {
				t.Fatal(err)
			}
		},
		"grown since its backup": func(t *testing.T, _ *SandboxVolumes, _ storage.StorageBackend, path string) {
			if err := os.Truncate(path, 16<<20); err != nil {
				t.Fatal(err)
			}
		},
		"a backup still to upload": func(t *testing.T, v *SandboxVolumes, _ storage.StorageBackend, _ string) {
			if _, err := v.PrepareBackup(backupAccount, idleA, "pending"); err != nil {
				t.Fatal(err)
			}
		},
		"a pause backup that was given up": func(t *testing.T, v *SandboxVolumes, _ storage.StorageBackend, _ string) {
			p, err := v.PrepareBackup(backupAccount, idleA, "given-up")
			if err != nil {
				t.Fatal(err)
			}
			p.Discard()
		},
		"its backup is gone from the store": func(t *testing.T, _ *SandboxVolumes, store storage.StorageBackend, _ string) {
			if err := store.Delete(ctx, volbackup.ManifestKey(backupAccount, idleA, "backup-"+idleA)); err != nil {
				t.Fatal(err)
			}
		},
		"never backed up": func(_ *testing.T, v *SandboxVolumes, _ storage.StorageBackend, path string) { v.dropBackupBase(path) },
		"still loading": func(t *testing.T, _ *SandboxVolumes, _ storage.StorageBackend, path string) {
			if err := os.WriteFile(path+volumeLoadingSuffix, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			v, store, pathOf := idleFixture(ctx, t, idleA)
			defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
			spoil(t, v, store, pathOf(idleA))
			got, err := v.ReclaimIdle(ctx, store)
			if err != nil || got.Evicted != 0 || got.Kept != 1 || !fileThere(pathOf(idleA)) {
				t.Fatalf("reclaim = %+v, %v; the copy must stay", got, err)
			}
		})
	}
}

// Without a reflink nothing is proven and nothing is copied; the next reclaim
// tries again.
func TestIdleVolumesStayWithoutReflinks(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA)
	defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
	reflink := v.reflink
	v.reflink = func(string, string) error { return errors.New("no space left on device") }
	for range 2 {
		if got, err := v.ReclaimIdle(ctx, store); err != nil || got.Evicted != 0 || got.Kept != 1 {
			t.Fatalf("reclaim = %+v, %v", got, err)
		}
	}
	if !fileThere(pathOf(idleA)) || fileThere(pathOf(idleA)+volumeCheckSuffix) {
		t.Fatal("a file is missing or left over")
	}
	v.reflink = reflink
	if got, err := v.ReclaimIdle(ctx, store); err != nil || got.Evicted != 1 {
		t.Fatalf("reclaim after one failed reflink = %+v, %v", got, err)
	}
}

// A backup that stored nothing new, or that belongs to a fork, leaves the copy
// as stored as it was.
func TestIdleVolumesGoAfterABackupNobodyAsksFor(t *testing.T) {
	ctx := context.Background()
	for name, backUp := range map[string]func(*SandboxVolumes, storage.StorageBackend) error{
		"abandoned": func(v *SandboxVolumes, _ storage.StorageBackend) error {
			p, err := v.PrepareBackup(backupAccount, idleA, "b2")
			if err == nil {
				p.Discard()
				p.unmark()
			}
			return err
		},
		"a failed upload": func(v *SandboxVolumes, _ storage.StorageBackend) error {
			if _, err := v.Backup(ctx, nil, backupAccount, idleA, "b2"); err == nil {
				return errors.New("a backup without a store succeeded")
			}
			return nil
		},
		"a fork's": func(v *SandboxVolumes, store storage.StorageBackend) error {
			p, err := v.PrepareBackup(backupAccount, idleA, "fork")
			if err != nil {
				return err
			}
			p.Aside = true
			_, err = p.Upload(ctx, store)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			v, store, _ := idleFixture(ctx, t, idleA)
			defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
			if err := backUp(v, store); err != nil {
				t.Fatal(err)
			}
			if got, err := v.ReclaimIdle(ctx, store); err != nil || got.Evicted != 1 {
				t.Fatalf("reclaim = %+v, %v", got, err)
			}
		})
	}
}

// An abandoned backup leaves a later one's mark alone.
func TestUnmarkKeepsALaterBackupsMark(t *testing.T) {
	v, _, _ := idleFixture(context.Background(), t, idleA)
	first, err := v.PrepareBackup(backupAccount, idleA, "periodic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.PrepareBackup(backupAccount, idleA, "pause"); err != nil {
		t.Fatal(err)
	}
	first.Discard()
	first.unmark()
	if !v.TookBackup(backupAccount, idleA, "pause") {
		t.Fatal("the pause's mark went")
	}
}

// A finished load keeps the volume's file open; eviction ends that, or the
// disk would not come back.
func TestIdleVolumeEvictionClosesItsLoad(t *testing.T) {
	ctx := context.Background()
	v, held, _, path := loadingFixture(t)
	fresh, _, _ := idleFixture(ctx, t)
	v.reflink, v.changedRanges = fresh.reflink, fresh.changedRanges
	held.let()
	waitLoaded(t, v, backupSandbox)
	if _, err := v.Backup(ctx, held, backupAccount, backupSandbox, "b2"); err != nil {
		t.Fatal(err)
	}
	load := v.loader.at(path)
	if load == nil {
		t.Fatal("the finished load is gone: this test proves nothing")
	}
	if err := v.SetNodeBudgetGB(api.LargestSandboxVolumeSessionGB()); err != nil {
		t.Fatal(err)
	}
	defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
	if got, err := v.ReclaimIdle(ctx, held.StorageBackend); err != nil || got.Evicted != 1 {
		t.Fatalf("reclaim = %+v, %v", got, err)
	}
	if _, err := load.file.Stat(); !errors.Is(err, os.ErrClosed) || v.loader.at(path) != nil {
		t.Fatalf("the evicted volume's file is still open: %v", err)
	}
}

func TestHoldsOnly(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA, idleB)
	if err := os.WriteFile(pathOf(idleB), []byte("written since"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(id, backup string, want bool) {
		t.Helper()
		if got := v.HoldsOnly(backupAccount, id, backup); got != want {
			t.Errorf("HoldsOnly(%s, %q) = %v, want %v", id, backup, got, want)
		}
	}
	check(idleA, "backup-"+idleA, false)
	check(idleA, "an-older-one", true)
	check(idleA, "", true)
	check(idleB, "backup-"+idleB, true)
	check(idleC, "", false) // no copy here
	// Evicted: its backup may be newer than the one on record.
	defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
	if got, err := v.ReclaimIdle(ctx, store); err != nil || got.Evicted != 1 {
		t.Fatalf("reclaim = %+v, %v", got, err)
	}
	check(idleA, "backup-"+idleA, false)
	check(idleA, "an-older-one", true)
}

func TestVolumeFitsPromisesNothing(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	whole := api.LargestSandboxVolumeSessionGB()
	if err := v.SetNodeBudgetGB(whole); err != nil {
		t.Fatal(err)
	}
	if err := v.Fits([]SandboxVolumeClaim{claimOf("a", whole)}); err != nil {
		t.Fatal(err)
	}
	defer mustClaim(t, v, claimOf("b", 1))()
	if err := v.Fits([]SandboxVolumeClaim{claimOf("a", whole)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("past the budget: %v", err)
	}
	if v.RefusedClaims() != 0 || v.ClaimedBytes() != budgetGB {
		t.Fatalf("a question counted: %d refused, %d bytes", v.RefusedClaims(), v.ClaimedBytes())
	}
}
