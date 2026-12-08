package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBucketSyncPreflightRejectsProtectedStages(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag int
	}{
		{name: "immutable", flag: unix.UF_IMMUTABLE},
		{name: "append only", flag: unix.UF_APPEND},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const name = "replacement"
			if err := root.WriteFile(name, make([]byte, 4096), 0600); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(root.Name(), name)
			if err := unix.Chflags(file, tc.flag); err != nil {
				if errors.Is(err, unix.ENOTSUP) {
					t.Skipf("test filesystem does not support file flags: %v", err)
				}
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := unix.Chflags(file, 0); err != nil {
					t.Errorf("could not clear temporary file flags: %v", err)
				}
			})
			check := bucketSyncSpaceCheck{probe: func(*os.Root) (bucketSyncFilesystemSample, error) {
				t.Fatal("preflight tried to credit a protected replacement")
				return bucketSyncFilesystemSample{}, nil
			}}
			var row bucketSyncPreflightEntry
			checkBucketSyncResumeReplacement(root, ".", name, &check, &row)
			if row.Status != "local_conflict" {
				t.Fatalf("expected a local conflict for the protected replacement: %+v", row)
			}
			if stage := estimateBucketSyncReclaimableStage(root, name); stage.bytes != 0 {
				t.Fatalf("credited %d bytes for a protected download stage", stage.bytes)
			}
			entry := bucketSyncEntry{Path: "destination"}
			row = bucketSyncPreflightEntry{}
			parent, _, _ := checkBucketSyncDestination(t.Context(), root, entry, bucketSyncEntryCheckpoint{PullStage: name}, false, &row)
			if parent != nil {
				_ = parent.Close()
			}
			if row.Status != "local_conflict" || row.Detail != bucketSyncProtectedStageDetail {
				t.Fatalf("expected a local conflict for the obsolete download stage: %+v", row)
			}
			if err := removeBucketSyncPullReplacement(root, name); !errors.Is(err, errBucketSyncPullDestination) {
				t.Fatalf("apply did not reject the protected replacement: %v", err)
			}
			if _, err := root.Lstat(name); err != nil {
				t.Fatalf("protected replacement did not survive: %v", err)
			}
		})
	}
}

func TestBucketSyncAPFSVolumesShareRestoreReservations(t *testing.T) {
	var space unix.Statfs_t
	copy(space.Fstypename[:], "apfs")
	copy(space.Mntfromname[:], "/dev/disk13s2")
	first, err := bucketSyncFilesystemPool(101, space)
	if err != nil {
		t.Fatal(err)
	}
	clear(space.Mntfromname[:])
	copy(space.Mntfromname[:], "snapshot@/dev/disk13s10")
	second, err := bucketSyncFilesystemPool(102, space)
	if err != nil || first != second {
		t.Fatalf("sibling APFS volumes must share a pool: %d and %d (%v)", first, second, err)
	}
	clear(space.Mntfromname[:])
	copy(space.Mntfromname[:], "/dev/disk14s1s1")
	other, err := bucketSyncFilesystemPool(103, space)
	if err != nil || first == other {
		t.Fatalf("independent containers must have separate pools: %d and %d (%v)", first, other, err)
	}
	clear(space.Mntfromname[:])
	copy(space.Mntfromname[:], "unknown")
	if _, err := bucketSyncFilesystemPool(104, space); err == nil {
		t.Fatal("unknown APFS mount source should leave the space guard unverified")
	}

	const gib = 1 << 30
	pool, available := first, uint64(100*gib)
	budget := bucketSyncRestoreSpaceBudget{
		floor: 20 * gib, reserved: make(map[uint64]bucketSyncRestoreSpaceReservations),
		probe: func(*os.Root) (uint64, uint64, error) { return pool, available, nil },
	}
	release, err := budget.reserve(t.Context(), nil, 60*gib)
	if err != nil {
		t.Fatal(err)
	}
	pool = second
	var wait bucketSyncRestoreSpaceWait
	if _, err := budget.reserve(t.Context(), nil, 60*gib); !errors.As(err, &wait) {
		t.Fatalf("second APFS volume should wait for the first reservation: %v", err)
	}
	release()
	select {
	case <-wait.released:
	default:
		t.Fatal("releasing one volume did not notify its sibling")
	}
	available = 50 * gib
	var shortage bucketSyncRestoreSpaceError
	if _, err := budget.reserve(t.Context(), nil, 35*gib); !errors.As(err, &shortage) {
		t.Fatalf("the destination's own available space must constrain admission: %v", err)
	}
}

func TestBucketSyncPreflightDoesNotCreditClonedAPFSBlocks(t *testing.T) {
	dir := t.TempDir()
	var space unix.Statfs_t
	if err := unix.Statfs(dir, &space); err != nil {
		t.Fatal(err)
	}
	if unix.ByteSliceToString(space.Fstypename[:]) != "apfs" {
		t.Skip("requires APFS cloning")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const stage = "obsolete-stage"
	const size = 256 << 10
	if err := root.WriteFile(stage, make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	before := estimateBucketSyncReclaimableStage(root, stage)
	if before.bytes != size {
		t.Fatalf("expected %d bytes of exclusive allocation, got %d", size, before.bytes)
	}
	if err := unix.Clonefile(filepath.Join(dir, stage), filepath.Join(dir, "clone"), 0); err != nil {
		t.Fatal(err)
	}
	if after := estimateBucketSyncReclaimableStage(root, stage); after.bytes != 0 {
		t.Fatalf("preflight credited %d bytes still held by an APFS clone", after.bytes)
	}
}

func TestBucketSyncReadsAPFSContainerCapacity(t *testing.T) {
	output := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Containers</key><array>
  <dict><key>ContainerReference</key><string>disk12</string>
    <key>CapacityFree</key><integer>0</integer></dict>
  <dict><key>ContainerReference</key><string>disk13</string>
    <key>CapacityFree</key><integer>107374182400</integer>
    <key>Volumes</key><array><dict><key>CapacityQuota</key><integer>42949672960</integer></dict></array>
  </dict>
  <dict><key>ContainerReference</key><string>disk14</string>
    <key>CapacityFree</key><string>0</string></dict>
</array></dict></plist>`)
	for _, test := range []struct {
		container string
		available uint64
		wantErr   bool
	}{
		{container: "disk12"},
		{container: "disk13", available: 100 << 30},
		{container: "disk14", wantErr: true},
		{container: "disk15", wantErr: true},
	} {
		available, err := bucketSyncAPFSContainerAvailable(output, test.container)
		if available != test.available || (err != nil) != test.wantErr {
			t.Errorf("container %q available=%d (%v), wanted %d, error=%t", test.container, available, err, test.available, test.wantErr)
		}
	}
}
