package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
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

func TestBucketSyncCleanupChecksDeletePermission(t *testing.T) {
	for _, tc := range []struct {
		name, directoryACL, stageACL string
		flags                        int
		blocked                      bool
	}{
		{name: "append-only directory", flags: unix.UF_APPEND, blocked: true},
		{name: "directory denies delete", directoryACL: "everyone deny delete_child", blocked: true},
		{name: "file denies delete", stageACL: "everyone deny delete", blocked: true},
		{name: "directory denies only mkdir", directoryACL: "everyone deny add_subdirectory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const name = "replacement"
			if err := root.WriteFile(name, make([]byte, 4096), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.flags != 0 {
				if err := unix.Chflags(dir, tc.flags); err != nil {
					if errors.Is(err, unix.ENOTSUP) {
						t.Skipf("test filesystem does not support file flags: %v", err)
					}
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := unix.Chflags(dir, 0); err != nil {
						t.Error(err)
					}
				})
			}
			if tc.directoryACL != "" {
				setBucketSyncTestACL(t, dir, tc.directoryACL)
			}
			if tc.stageACL != "" {
				setBucketSyncTestACL(t, filepath.Join(dir, name), tc.stageACL)
			}
			var row bucketSyncPreflightEntry
			checkBucketSyncResumeReplacement(root, ".", name, &bucketSyncSpaceCheck{}, &row)
			reclaim := estimateBucketSyncReclaimableStage(root, name)
			err = removeBucketSyncPullReplacement(root, name)
			if tc.blocked {
				if row.Status != "local_conflict" || reclaim.bytes != 0 || !errors.Is(err, errBucketSyncPullDestination) {
					t.Fatalf("expected blocked unlink without reclaim credit: %+v, %d bytes (%v)", row, reclaim.bytes, err)
				}
				if _, err := root.Lstat(name); err != nil {
					t.Fatalf("blocked stage did not survive: %v", err)
				}
			} else if row.Status != "" || reclaim.bytes == 0 || err != nil {
				t.Fatalf("unrelated ACL should allow cleanup: %+v, %d bytes (%v)", row, reclaim.bytes, err)
			}
		})
	}
}

func TestBucketSyncPublishOnlyAllowsACLThatBlocksSubdirectories(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const stage, key, body = "stage", "destination", "verified bytes"
	if err := root.WriteFile(stage, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	setBucketSyncTestACL(t, dir, "everyone deny add_subdirectory")
	hash := sha256.Sum256([]byte(body))
	saved := bucketSyncEntryCheckpoint{PullStage: stage, PullSHA256: hex.EncodeToString(hash[:])}
	entry := bucketSyncEntry{Key: key, Path: key, Remote: &bucketSyncRemoteObject{SizeBytes: int64(len(body))}}
	var row bucketSyncPreflightEntry
	checkBucketSyncPublishReady(t.Context(), root, root, entry, saved, &row)
	if row.Status != "ready" {
		t.Fatalf("expected an ACL that only blocks mkdir to allow publication: %+v", row)
	}
	entry.Path = "nested/destination"
	row = bucketSyncPreflightEntry{}
	parent, _, _ := checkBucketSyncDestination(t.Context(), root, entry, bucketSyncEntryCheckpoint{}, false, &row)
	if parent != nil {
		_ = parent.Close()
	}
	if row.Status != "local_conflict" {
		t.Fatalf("preflight should reject a restore that needs to create a subdirectory: %+v", row)
	}
}

func TestBucketSyncPreflightCreditsCleanupWhenStageCreationIsBlocked(t *testing.T) {
	const mib = 1 << 20
	const first, second = "blocked/a", "b"
	for _, test := range []struct {
		name, status string
		parts        *bucketSyncPullParts
		reclaimable  uint64
	}{
		{name: "obsolete single-stream stage", status: "space_unverified", reclaimable: 4 * mib},
		{name: "retained multipart stage", status: "insufficient_space",
			parts: &bucketSyncPullParts{LayoutSHA256: strings.Repeat("a", 64), Completed: []byte{1, 0}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			blocked := filepath.Join(parent, "blocked")
			if err := os.Mkdir(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			old := bucketSyncPullStagePrefix + uuid.NewString()
			if err := os.WriteFile(filepath.Join(blocked, old), make([]byte, 4*mib), 0600); err != nil {
				t.Fatal(err)
			}
			setBucketSyncTestACL(t, blocked, "everyone deny add_file")
			saved := bucketSyncEntryCheckpoint{
				Result:    bucketSyncApplyResult{Key: first, Path: first, Action: "would_download", Status: "pending", Resumable: true},
				PullStage: old, PullParts: test.parts,
			}
			dir := t.TempDir()
			if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, 0), saved); err != nil {
				t.Fatal(err)
			}
			firstRemote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 6 * mib}
			secondRemote := firstRemote
			plan := bucketSyncPlan{Directory: parent, Direction: "pull", Entries: []bucketSyncEntry{
				{Key: first, Path: first, Action: "would_download", Remote: &firstRemote},
				{Key: second, Path: second, Action: "would_download", Remote: &secondRemote},
			}}
			client := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{first: firstRemote, second: secondRemote}}
			space := func(*os.Root) (uint64, uint64, error) { return 1, 5 * mib, nil }
			report, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
				checkpointDir: dir, minFreeBytes: mib, spaceProbe: bucketSyncTestVolumeProbe(space),
			})
			if err != nil || len(report.Entries) != 2 || report.Entries[0].Status != "local_conflict" ||
				report.Entries[1].Status != test.status || len(report.Filesystems) != 1 ||
				report.Filesystems[0].ReclaimableBytes != test.reclaimable {
				t.Fatalf("unexpected estimate for a restore with blocked stage creation: %+v (%v)", report, err)
			}
		})
	}
}

func TestBucketSyncFallbackRejectsUnreplaceableStageBeforeDownload(t *testing.T) {
	const key, body = "destination", "truncated stage"
	const mib = 1 << 20
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	saved := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: key, Path: key, Action: "would_download", Status: "pending", Resumable: true},
		PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		PullParts: &bucketSyncPullParts{LayoutSHA256: strings.Repeat("a", 64), Completed: []byte{1, 1}},
	}
	if err := root.WriteFile(saved.PullStage, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chflags(dir, unix.UF_APPEND); err != nil {
		if errors.Is(err, unix.ENOTSUP) {
			t.Skipf("test filesystem does not support file flags: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Chflags(dir, 0); err != nil {
			t.Error(err)
		}
	})
	remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 6 * mib}
	entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download", Remote: &remote}
	plan := bucketSyncPlan{Directory: dir, Direction: "pull", Entries: []bucketSyncEntry{entry}}
	checkpoints := t.TempDir()
	checkpoint := bucketSyncEntryCheckpointPath(checkpoints, 0)
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		t.Fatal(err)
	}
	client := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{key: remote}}
	space := func(*os.Root) (uint64, uint64, error) { return 1, 16 * mib, nil }
	preview, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
		checkpointDir: checkpoints, minFreeBytes: mib, spaceProbe: bucketSyncTestVolumeProbe(space),
	})
	if err != nil || len(preview.Entries) != 1 || preview.Entries[0].Status != "local_conflict" {
		t.Fatalf("preflight should reject the blocked replacement: %+v (%v)", preview, err)
	}
	var progress bucketSyncFileProgress
	result, err := applyBucketSyncPullEntry(t.Context(), client, root, plan, entry, checkpoint, saved, bucketSyncApplyOptions{}, nil, nil, &progress)
	if err != nil || result.Status != "conflict" || !result.Resumable {
		t.Fatalf("apply should preserve a resumable conflict: %+v (%v)", result, err)
	}
	if info, err := os.ReadDir(dir); err != nil || len(info) != 1 || info[0].Name() != saved.PullStage {
		t.Fatalf("apply should keep only the original stage: %v (%v)", info, err)
	}
	if observed, err := loadBucketSyncEntryCheckpoint(checkpoint, entry); err != nil || observed.PullReplacement != "" {
		t.Fatalf("apply recorded an unexpected replacement: %+v (%v)", observed, err)
	}
}

func setBucketSyncTestACL(t *testing.T, name, rule string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("requires ACLs enforced for the caller")
	}
	var space unix.Statfs_t
	if err := unix.Statfs(name, &space); err != nil {
		t.Fatal(err)
	}
	if unix.ByteSliceToString(space.Fstypename[:]) != "apfs" {
		t.Skip("requires APFS ACLs")
	}
	if output, err := exec.Command("/bin/chmod", "+a", rule, name).CombinedOutput(); err != nil {
		t.Fatalf("set ACL: %s (%v)", output, err)
	}
	t.Cleanup(func() {
		if output, err := exec.Command("/bin/chmod", "-N", name).CombinedOutput(); err != nil {
			t.Errorf("clear ACL: %s (%v)", output, err)
		}
	})
}

func TestBucketSyncPublishOnlyWithImmutableVerifiedStage(t *testing.T) {
	const key, body = "destination", "verified bytes"
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download",
		Remote: &bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: int64(len(body))}}
	plan := bucketSyncPlan{Direction: "pull", Directory: t.TempDir(), Entries: []bucketSyncEntry{entry}}
	digest := strings.Repeat("a", 64)
	dir, lock, err := openBucketSyncCheckpoint(digest, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(body))
	saved := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: key, Path: key, Action: entry.Action, Status: "pending", Resumable: true},
		PullStage: bucketSyncPullStagePrefix + uuid.NewString(), PullSHA256: hex.EncodeToString(hash[:]),
	}
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, 0), saved); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(plan.Directory, saved.PullStage)
	if err := os.WriteFile(stage, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chflags(stage, unix.UF_IMMUTABLE); err != nil {
		if errors.Is(err, unix.ENOTSUP) {
			t.Skipf("test filesystem does not support file flags: %v", err)
		}
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Chflags(stage, 0); err != nil {
			t.Error(err)
		}
	})
	preview := func(status string, ready bool) {
		t.Helper()
		report, err := preflightBucketSync(t.Context(), nil, plan, bucketSyncPreflightOptions{checkpointDir: dir, publishOnly: true})
		if err != nil || report.Ready != ready || len(report.Entries) != 1 || report.Entries[0].Status != status {
			t.Fatalf("publish-only preflight should report %s: %+v (%v)", status, report, err)
		}
	}
	apply := func(status string) {
		t.Helper()
		report, err := applyBucketSync(t.Context(), nil, plan, digest, bucketSyncApplyOptions{resume: true, parallel: 1, publishOnly: true}, nil)
		if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != status {
			t.Fatalf("publish-only apply should report %s: %+v (%v)", status, report, err)
		}
	}
	preview("local_conflict", false)
	apply("conflict")
	destination := filepath.Join(plan.Directory, key)
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("the blocked stage was published: %v", err)
	}
	if data, err := os.ReadFile(stage); err != nil || string(data) != body {
		t.Fatalf("the verified stage changed: %q (%v)", data, err)
	}
	// Simulate interruption after the link was created but before the
	// checkpoint was updated, then make the linked file immutable.
	if err := unix.Chflags(stage, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(stage, destination); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chflags(stage, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	preview("already_restored", true)
	apply("completed")
	if data, err := os.ReadFile(destination); err != nil || string(data) != body {
		t.Fatalf("published file changed: %q (%v)", data, err)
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
