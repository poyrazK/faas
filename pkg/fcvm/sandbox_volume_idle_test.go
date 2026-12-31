package fcvm

// adr: 20261231023000

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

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
	v.clone = func(dst, src string) (bool, error) {
		_, err := storage.CloneFile(dst, src)
		return true, err
	}
	v.changedRanges = func(prev, cur string) ([]storage.Range, error) {
		a, errA := os.ReadFile(prev)
		b, errB := os.ReadFile(cur)
		if err := errors.Join(errA, errB); err != nil {
			return nil, err
		}
		if !bytes.Equal(a, b) {
			return []storage.Range{{Start: 0, End: 1}}, nil
		}
		return nil, nil
	}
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

// A session closed at a stored backup leaves nothing else to keep, though its
// guest wrote on for a moment. The next session's writes are its own again.
func TestIdleVolumeClosedAtItsBackupGoes(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		closedAt string
		reopened bool
		gone     bool
	}{
		"closed at its backup":             {closedAt: "backup-" + idleA, gone: true},
		"closed at another one":            {closedAt: "backup-other"},
		"used again since it was closed":   {closedAt: "backup-" + idleA, reopened: true},
		"its session ended some other way": {},
	} {
		t.Run(name, func(t *testing.T) {
			v, store, pathOf := idleFixture(ctx, t, idleA)
			defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
			if err := os.WriteFile(pathOf(idleA), bytes.Repeat([]byte{9}, 8<<20), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.closedAt != "" {
				if err := v.MarkClosed(backupAccount, idleA, tc.closedAt); err != nil {
					t.Fatal(err)
				}
			}
			if tc.reopened {
				if _, _, err := v.Ensure(ctx, backupAccount, idleA, 1); err != nil {
					t.Fatal(err)
				}
			}
			got, err := v.ReclaimIdle(ctx, store)
			if err != nil || (got.Evicted == 1) != tc.gone || fileThere(pathOf(idleA)) == tc.gone {
				t.Fatalf("reclaim = %+v, %v; want gone %v", got, err, tc.gone)
			}
		})
	}
}

// Without reflinks nothing is proven, and the volume is copied to find that
// out only once.
func TestIdleVolumesStayWithoutReflinks(t *testing.T) {
	ctx := context.Background()
	v, store, pathOf := idleFixture(ctx, t, idleA)
	defer mustClaim(t, v, claimOf("other", api.LargestSandboxVolumeSessionGB()))()
	copied := 0
	v.clone = func(dst, src string) (bool, error) {
		copied++
		_, err := storage.CloneFile(dst, src)
		return false, err
	}
	for range 2 {
		if got, err := v.ReclaimIdle(ctx, store); err != nil || got.Evicted != 0 || got.Kept != 1 {
			t.Fatalf("reclaim = %+v, %v", got, err)
		}
	}
	if copied != 1 || !fileThere(pathOf(idleA)) || fileThere(pathOf(idleA)+volumeCheckSuffix) {
		t.Fatalf("copied %d times, or a file is missing or left over", copied)
	}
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
