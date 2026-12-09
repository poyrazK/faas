package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type bucketSyncSpaceTestClient struct {
	bucketTransferClient
	bucket  string
	checked []string
	objects map[string]bucketSyncRemoteObject
}

func bucketSyncTestVolumeProbe(probe bucketSyncSpaceProbe) bucketSyncPreflightSpaceProbe {
	return func(root *os.Root) (bucketSyncFilesystemSample, error) {
		device, available, err := probe(root)
		return bucketSyncFilesystemSample{device: device, pool: device, available: available}, err
	}
}

func (client *bucketSyncSpaceTestClient) ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error) {
	return api.ObjectBucketList{Items: []api.ObjectBucket{{ID: client.bucket, VerifiedDownloadSHA256: true}}}, nil
}

func (client *bucketSyncSpaceTestClient) BatchBucketObjectSyncHead(_ context.Context, _, bucket string, request api.ObjectSyncHeadBatchRequest) (api.ObjectSyncHeadBatch, error) {
	client.bucket = bucket
	response := api.ObjectSyncHeadBatch{}
	for _, target := range request.Entries {
		client.checked = append(client.checked, target.Key)
		object := client.objects[target.Key]
		response.Entries = append(response.Entries, api.ObjectSyncHeadResult{
			ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: object.ETag, SizeBytes: &object.SizeBytes,
		})
	}
	return response, nil
}

func TestBucketSyncPreflightSpaceByFilesystem(t *testing.T) {
	const gib = 1 << 30
	dir := t.TempDir()
	for _, relative := range []string{"volume-a/existing", "volume-b", "volume-c"} {
		if err := os.MkdirAll(filepath.Join(dir, relative), 0700); err != nil {
			t.Fatal(err)
		}
	}
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: dir, Direction: "pull"}
	client := &bucketSyncSpaceTestClient{objects: make(map[string]bucketSyncRemoteObject)}
	paths := []string{"volume-a/existing/partial", "volume-a/missing/nested/file", "volume-b/remaining", "volume-b/done", "volume-b/occupied", "volume-c/unknown"}
	sizes := []int64{5 * gib, 3 * gib, gib, 3, 8 * gib, gib}
	for i, path := range paths {
		remote := &bucketSyncRemoteObject{SizeBytes: sizes[i], ETag: `"planned"`}
		plan.Entries = append(plan.Entries, bucketSyncEntry{Key: path, Path: path, Action: "would_download", Remote: remote})
		client.objects[path] = *remote
	}
	for _, i := range []int{3, 4} {
		if err := os.WriteFile(filepath.Join(dir, paths[i]), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkpoints := t.TempDir()
	partial := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: paths[0], Path: paths[0], Action: "would_download", Status: "pending"},
		PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
	}
	if err := os.WriteFile(filepath.Join(dir, "volume-a/existing", partial.PullStage), []byte("part"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, 0), partial); err != nil {
		t.Fatal(err)
	}
	completed := bucketSyncEntryCheckpoint{
		Result:     bucketSyncApplyResult{Key: paths[3], Path: paths[3], Action: "would_download", Status: "completed", ETag: `"planned"`},
		PullStage:  bucketSyncPullStagePrefix + uuid.NewString(),
		PullSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("old"))),
	}
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, 3), completed); err != nil {
		t.Fatal(err)
	}

	var probed []string
	report, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
		checkpointDir: checkpoints,
		spaceProbe: bucketSyncTestVolumeProbe(func(root *os.Root) (uint64, uint64, error) {
			relative, err := filepath.Rel(dir, root.Name())
			if err != nil {
				t.Fatal(err)
			}
			relative = filepath.ToSlash(relative)
			probed = append(probed, relative)
			switch relative {
			case "volume-a/existing":
				return 1, 6 * gib, nil
			case "volume-a":
				return 1, 5 * gib, nil
			case "volume-b":
				return 2, gib, nil
			default:
				return 0, 0, errors.New("space measurement unavailable")
			}
		}),
	})
	if err != nil || report.Ready || len(report.Entries) != len(paths) || len(report.Filesystems) != 3 {
		t.Fatalf("unexpected preflight report %+v (%v)", report, err)
	}
	wantProbes := []string{"volume-a/existing", "volume-a", "volume-b", "volume-c"}
	if len(probed) == len(wantProbes)+1 && probed[len(wantProbes)] == "volume-a/existing" {
		wantProbes = append(wantProbes, "volume-a/existing")
	}
	if !slices.Equal(probed, wantProbes) {
		t.Errorf("unexpected filesystem probes %v", probed)
	}
	if !slices.Equal(client.checked, []string{paths[2]}) {
		t.Errorf("unexpected remote metadata checks %v", client.checked)
	}
	wantStatuses := []string{"insufficient_space", "insufficient_space", "ready", "already_restored", "local_conflict", "space_unverified"}
	for i, entry := range report.Entries {
		if entry.Status != wantStatuses[i] {
			t.Errorf("unexpected entry %d %+v", i, entry)
		}
	}
	first, second, third := report.Filesystems[0], report.Filesystems[1], report.Filesystems[2]
	if first.Status != "insufficient_space" || first.RequiredBytes != 8*gib ||
		first.AvailableBytes == nil || *first.AvailableBytes != 5*gib || first.Directory != filepath.Join(dir, "volume-a/existing") {
		t.Errorf("unexpected capacity on the first filesystem %+v", first)
	}
	if second.Status != "sufficient" || second.RequiredBytes != gib || second.AvailableBytes == nil || *second.AvailableBytes != gib {
		t.Errorf("unexpected capacity on the second filesystem %+v", second)
	}
	if third.Status != "space_unverified" || third.RequiredBytes != gib || third.AvailableBytes != nil || third.Detail == "" {
		t.Errorf("unexpected capacity on the third filesystem %+v", third)
	}
	if report.Entries[0].Filesystem != first.Directory || report.Entries[1].Filesystem != first.Directory {
		t.Error("entries on the same filesystem did not share the capacity report")
	}
	if _, err := os.Stat(filepath.Join(dir, "volume-a/missing")); !os.IsNotExist(err) {
		t.Fatalf("preflight touched a missing directory (%v)", err)
	}
}

func TestBucketSyncPreflightChecksSharedCapacityAndVolumeLimits(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		name           string
		firstFree      uint64
		secondFree     uint64
		secondRecheck  uint64
		firstReserve   uint64
		firstUsed      uint64
		secondReserve  uint64
		secondUsed     uint64
		reserveUnknown bool
		firstRequired  int64
		secondRequired int64
		poolError      bool
		poolReserved   bool
		want           [2]string
	}{
		{name: "overcommitted pool", firstFree: 100 * gib, secondFree: 100 * gib, firstRequired: 60 * gib, secondRequired: 60 * gib, want: [2]string{"insufficient_space", "insufficient_space"}},
		{name: "volume quota", firstFree: 45 * gib, secondFree: 100 * gib, firstRequired: 35 * gib, secondRequired: 35 * gib, want: [2]string{"insufficient_space", "ready"}},
		{name: "impossible download does not block its sibling", firstFree: 100 * gib, secondFree: 40 * gib, firstRequired: 50 * gib, secondRequired: 60 * gib, want: [2]string{"ready", "insufficient_space"}},
		{name: "volume loses space during the pool recheck", firstFree: 80 * gib, secondFree: 80 * gib, secondRecheck: 32 * gib, firstRequired: 30 * gib, secondRequired: 20 * gib, want: [2]string{"ready", "insufficient_space"}},
		{name: "capacity within both limits", firstFree: 45 * gib, secondFree: 100 * gib, firstRequired: 20 * gib, secondRequired: 50 * gib, want: [2]string{"ready", "ready"}},
		{name: "both volumes quota-limited", firstFree: 40 * gib, secondFree: 40 * gib, firstRequired: 20 * gib, secondRequired: 20 * gib, want: [2]string{"ready", "ready"}},
		{name: "destination can use its own reserve", firstFree: 170 * gib, secondFree: 100 * gib, firstReserve: 90 * gib, firstUsed: 20 * gib, firstRequired: 80 * gib, secondRequired: 55 * gib, want: [2]string{"ready", "ready"}},
		{name: "both destinations can use their own reserve", firstFree: 170 * gib, secondFree: 160 * gib, firstReserve: 90 * gib, firstUsed: 20 * gib, secondReserve: 65 * gib, secondUsed: 5 * gib, firstRequired: 110 * gib, secondRequired: 100 * gib, want: [2]string{"ready", "ready"}},
		{name: "both reserves can also cover the free-space floor", firstFree: 100 * gib, secondFree: 100 * gib, firstReserve: 100 * gib, secondReserve: 100 * gib, firstRequired: 70 * gib, secondRequired: 80 * gib, poolReserved: true, want: [2]string{"ready", "ready"}},
		{name: "used reserves do not increase available capacity", firstFree: 105 * gib, secondFree: 100 * gib, firstReserve: 90 * gib, firstUsed: 85 * gib, secondReserve: 60 * gib, secondUsed: 60 * gib, firstRequired: 60 * gib, secondRequired: 60 * gib, want: [2]string{"insufficient_space", "insufficient_space"}},
		{name: "unknown reserves cannot prove capacity", firstFree: 170 * gib, secondFree: 100 * gib, reserveUnknown: true, firstRequired: 80 * gib, secondRequired: 55 * gib, want: [2]string{"space_unverified", "space_unverified"}},
		{name: "quota samples cannot verify pool", firstFree: 40 * gib, secondFree: 40 * gib, firstRequired: 20 * gib, secondRequired: 20 * gib, poolError: true, want: [2]string{"space_unverified", "space_unverified"}},
		{name: "volume sample proves sufficient pool capacity", firstFree: 80 * gib, secondFree: 40 * gib, firstRequired: 30 * gib, secondRequired: 20 * gib, poolError: true, want: [2]string{"ready", "ready"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: dir, Direction: "pull"}
			client := &bucketSyncSpaceTestClient{objects: make(map[string]bucketSyncRemoteObject)}
			for i, name := range []string{"a", "b"} {
				if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
					t.Fatal(err)
				}
				file := name + "/object"
				remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: [2]int64{tc.firstRequired, tc.secondRequired}[i]}
				client.objects[file] = remote
				plan.Entries = append(plan.Entries, bucketSyncEntry{Key: file, Path: file, Action: "would_download", Remote: &remote})
			}
			secondAvailable := tc.secondFree
			probe := func(parent *os.Root) (bucketSyncFilesystemSample, error) {
				if filepath.Base(parent.Name()) == "a" {
					return bucketSyncFilesystemSample{device: 1, pool: 3, available: tc.firstFree, reserve: tc.firstReserve, used: tc.firstUsed, reserveUnknown: tc.reserveUnknown}, nil
				}
				return bucketSyncFilesystemSample{device: 2, pool: 3, available: secondAvailable, reserve: tc.secondReserve, used: tc.secondUsed}, nil
			}
			report, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
				spaceProbe: probe, minFreeBytes: 20 * gib,
				poolProbe: func(_ context.Context, pool uint64) (uint64, error) {
					if pool != 3 {
						t.Fatalf("unexpected pool %d", pool)
					}
					if tc.secondRecheck != 0 {
						secondAvailable = tc.secondRecheck
					}
					if tc.poolError {
						return 0, errors.New("container capacity unavailable")
					}
					if tc.poolReserved {
						return 0, nil
					}
					return 100 * gib, nil
				},
			})
			if err != nil || len(report.Entries) != 2 || len(report.Filesystems) != 2 {
				t.Fatalf("unexpected preflight report: %+v (%v)", report, err)
			}
			got := [2]string{report.Entries[0].Status, report.Entries[1].Status}
			if got != tc.want || report.Ready != (tc.want == [2]string{"ready", "ready"}) {
				t.Fatalf("expected %v, got %+v", tc.want, report)
			}
			if reported := report.Filesystems[1].AvailableBytes; reported == nil || *reported != secondAvailable {
				t.Fatalf("unexpected reported space on the second volume: %+v", report.Filesystems[1])
			}
		})
	}
}

func TestBucketSyncSharedCapacityCountsRunnableFilesOnBlockedVolume(t *testing.T) {
	for _, tc := range []struct {
		name     string
		capacity uint64
		files    []uint64
		lower    uint64
		upper    uint64
		runnable bool
	}{
		{name: "nothing fits", capacity: 60, files: []uint64{50, 60}},
		{name: "some files fit", capacity: 60, files: []uint64{30, 70}, lower: 30, upper: 30, runnable: true},
		{name: "headroom fits only one whole file", capacity: 60, files: []uint64{30, 30, 70}, lower: 30, upper: 30, runnable: true},
		{name: "zero bytes do not raise the nonempty file limit", capacity: 60, files: []uint64{0, 30, 30}, lower: 30, upper: 30, runnable: true},
		{name: "admission order determines which file fits", capacity: 72, files: []uint64{30, 48}, lower: 30, upper: 48, runnable: true},
		{name: "different file sizes leave uncertainty", capacity: 90, files: []uint64{30, 30, 65}, lower: 41, upper: 70, runnable: true},
		{name: "zero-byte file fits at floor", capacity: 20, files: []uint64{0, 70}, runnable: true},
		{name: "below the floor", capacity: 15, files: []uint64{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := bucketSyncSpaceGroup{bucketSyncFilesystemReport: bucketSyncFilesystemReport{
				AvailableBytes: &tc.capacity, MinFreeBytes: 20,
			}}
			for _, size := range tc.files {
				group.entries = append(group.entries, bucketSyncSpaceEntry{required: size})
				group.RequiredBytes += size
			}
			if lower, upper, runnable := group.runnableDemand(group.localCapacity(), false); lower != tc.lower || upper != tc.upper || runnable != tc.runnable {
				t.Fatalf("got demand [%d, %d] and runnable %t, want [%d, %d] and %t", lower, upper, runnable, tc.lower, tc.upper, tc.runnable)
			}
		})
	}
}

func TestBucketSyncSharedCapacityAccountsForWholeQuotaLimitedFiles(t *testing.T) {
	for _, tc := range []struct {
		name      string
		quotaFree uint64
		first     int64
		other     []int64
		want      string
	}{
		{name: "only one whole file fits", quotaFree: 45, first: 60, other: []int64{30, 30}, want: "sufficient"},
		{name: "admission order determines the shared result", quotaFree: 62, first: 55, other: []int64{30, 48}, want: "space_unverified"},
		{name: "only the upper bound exceeds capacity", quotaFree: 80, first: 25, other: []int64{30, 30, 65}, want: "space_unverified"},
		{name: "every maximal runnable subset exceeds capacity", quotaFree: 80, first: 50, other: []int64{30, 30, 65}, want: "insufficient_space"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ordinary, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer ordinary.Close()
			limited, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer limited.Close()
			check := bucketSyncSpaceCheck{floor: 10, index: make(map[bucketSyncFilesystemKey]int),
				probe: func(root *os.Root) (bucketSyncFilesystemSample, error) {
					if root.Name() == limited.Name() {
						return bucketSyncFilesystemSample{device: 2, pool: 3, available: tc.quotaFree}, nil
					}
					return bucketSyncFilesystemSample{device: 1, pool: 3, available: 100}, nil
				},
				poolProbe: func(context.Context, uint64) (uint64, error) { return 100, nil },
			}
			check.add(ordinary, bucketSyncSpaceEntry{required: uint64(tc.first)}, bucketSyncReclaimableStage{})
			for i, size := range tc.other {
				check.add(limited, bucketSyncSpaceEntry{index: i + 1, required: uint64(size)}, bucketSyncReclaimableStage{})
			}
			report := bucketSyncPreflightReport{Entries: make([]bucketSyncPreflightEntry, len(tc.other)+1)}
			check.finish(t.Context(), &report)
			if report.Filesystems[0].Status != tc.want || report.Filesystems[1].Status != "insufficient_space" {
				t.Fatalf("unexpected shared capacity report: %+v", report.Filesystems)
			}
		})
	}
}

func TestBucketSyncPreflightAccountsForPossibleInPlacePublication(t *testing.T) {
	for _, tc := range []struct {
		name     string
		free     uint64
		separate bool
		want     [2]string
	}{
		{name: "shared capacity depends on in-place publication", free: 7, separate: true, want: [2]string{"space_unverified", "space_unverified"}},
		{name: "local capacity depends on in-place publication", free: 7, want: [2]string{"space_unverified", "space_unverified"}},
		{name: "unrelated download still lacks space", free: 5, want: [2]string{"insufficient_space", "space_unverified"}},
		{name: "enough space even if the stage needs replacing", free: 13, separate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ordinary, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer ordinary.Close()
			staged, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer staged.Close()
			check := bucketSyncSpaceCheck{
				probe: func(parent *os.Root) (bucketSyncFilesystemSample, error) {
					device := uint64(1)
					if tc.separate && parent.Name() == staged.Name() {
						device++
					}
					return bucketSyncFilesystemSample{device: device, pool: 3, available: tc.free}, nil
				},
				poolProbe: func(context.Context, uint64) (uint64, error) { return tc.free, nil },
				floor:     1, index: make(map[bucketSyncFilesystemKey]int),
			}
			check.add(ordinary, bucketSyncSpaceEntry{required: 6}, bucketSyncReclaimableStage{})
			check.add(staged, bucketSyncSpaceEntry{index: 1, required: 6, mayPublishInPlace: true}, bucketSyncReclaimableStage{})
			report := bucketSyncPreflightReport{Entries: make([]bucketSyncPreflightEntry, 2)}
			check.finish(t.Context(), &report)
			got := [2]string{report.Entries[0].Status, report.Entries[1].Status}
			if got != tc.want {
				t.Fatalf("got statuses %q, want %q: %+v", got, tc.want, report)
			}
		})
	}
}

func TestBucketSyncPreflightCreditsStartupCleanupOnBlockedVolume(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("filesystem allocation measurements require Linux or macOS")
	}
	const mib = 1 << 20
	for _, tc := range []struct {
		name               string
		replacement        bool
		replacementProblem string
		conflict           bool
		reserve            uint64
		free               uint64
		quota              uint64
		oneSibling         bool
		workerFits         bool
		sameVolume         bool
		wantSibling        string
		wantBlocked        string
	}{
		{name: "shared replacement bytes", replacement: true, wantSibling: "ready", wantBlocked: "insufficient_space"},
		{name: "private replacement bytes", replacement: true, reserve: 4 * mib, wantSibling: "insufficient_space", wantBlocked: "insufficient_space"},
		{name: "hard-linked replacement blocks resume", replacement: true, replacementProblem: "hard link", free: 16 * mib, oneSibling: true, sameVolume: true, wantSibling: "ready", wantBlocked: "local_conflict"},
		{name: "non-private replacement blocks resume", replacement: true, replacementProblem: "permissions", free: 16 * mib, oneSibling: true, sameVolume: true, wantSibling: "ready", wantBlocked: "local_conflict"},
		{name: "missing replacement needs no cleanup", replacement: true, replacementProblem: "missing", free: 16 * mib, oneSibling: true, sameVolume: true, wantSibling: "ready", wantBlocked: "ready"},
		{name: "siblings depend on cleanup by a quota-blocked worker", wantSibling: "space_unverified", wantBlocked: "insufficient_space"},
		{name: "worker cleanup could admit a previously blocked sibling", free: 5 * mib, oneSibling: true, wantSibling: "space_unverified", wantBlocked: "insufficient_space"},
		{name: "quota-blocked worker only frees private reserve", reserve: 4 * mib, free: 5 * mib, oneSibling: true, wantSibling: "insufficient_space", wantBlocked: "insufficient_space"},
		{name: "conflicting destination has a shared replacement", replacement: true, conflict: true, wantSibling: "ready", wantBlocked: "local_conflict"},
		{name: "occupied destination frees an obsolete stage on a sibling volume", conflict: true, oneSibling: true, free: 5 * mib, wantSibling: "space_unverified", wantBlocked: "local_conflict"},
		{name: "occupied destination frees an obsolete stage on the same volume", conflict: true, oneSibling: true, free: 5 * mib, sameVolume: true, wantSibling: "space_unverified", wantBlocked: "local_conflict"},
		{name: "startup cleanup could admit a previously blocked sibling", replacement: true, conflict: true, free: 5 * mib, oneSibling: true, wantSibling: "space_unverified", wantBlocked: "local_conflict"},
		{name: "startup cleanup cannot raise a sibling quota", replacement: true, conflict: true, free: 5 * mib, quota: 4 * mib, oneSibling: true, wantSibling: "insufficient_space", wantBlocked: "local_conflict"},
		{name: "siblings depend on later worker cleanup", workerFits: true, wantSibling: "space_unverified", wantBlocked: "space_unverified"},
		{name: "siblings fit even before worker cleanup", workerFits: true, free: 11 * mib, wantSibling: "ready", wantBlocked: "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			checkpoints := t.TempDir()
			plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: dir, Direction: "pull"}
			client := &bucketSyncSpaceTestClient{objects: make(map[string]bucketSyncRemoteObject)}
			parents := []string{"a", "b", "limited"}
			free := tc.free
			if free == 0 {
				free = 8 * mib
			}
			if tc.oneSibling {
				parents = []string{"a", "limited"}
			}
			for _, parent := range parents {
				if err := os.Mkdir(filepath.Join(dir, parent), 0700); err != nil {
					t.Fatal(err)
				}
				key := parent + "/file"
				size := int64(4 * mib)
				if parent == "limited" || tc.oneSibling {
					size = 6 * mib
				}
				if parent == "limited" && tc.workerFits {
					size = 2 * mib
				}
				remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: size}
				client.objects[key] = remote
				plan.Entries = append(plan.Entries, bucketSyncEntry{Key: key, Path: key, Action: "would_download", Remote: &remote})
			}
			root, err := os.OpenRoot(filepath.Join(dir, "limited"))
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			saved := bucketSyncEntryCheckpoint{
				Result:    bucketSyncApplyResult{Key: "limited/file", Path: "limited/file", Action: "would_download", Status: "pending", Resumable: true},
				PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
			}
			stage := saved.PullStage
			if tc.replacement {
				saved.PullParts = &bucketSyncPullParts{LayoutSHA256: fmt.Sprintf("%064d", 1), Completed: []byte{1, 1}}
				saved.PullReplacement = bucketSyncPullReplacementPrefix + uuid.NewString()
				stage = saved.PullReplacement
				if err := root.WriteFile(saved.PullStage, []byte("original stage"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := root.WriteFile(stage, bytes.Repeat([]byte("x"), 3*mib), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.conflict {
				if err := root.WriteFile("file", []byte("existing destination"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			reclaimable := estimateBucketSyncReclaimableStage(root, stage)
			if reclaimable.bytes < 3*mib {
				t.Fatalf("expected allocated stage bytes, got %+v", reclaimable)
			}
			switch tc.replacementProblem {
			case "hard link":
				if err := root.Link(stage, "linked-replacement"); err != nil {
					t.Fatal(err)
				}
			case "permissions":
				if err := os.Chmod(filepath.Join(root.Name(), stage), 0644); err != nil {
					t.Fatal(err)
				}
			case "missing":
				if err := root.Remove(stage); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, len(parents)-1), saved); err != nil {
				t.Fatal(err)
			}
			device := reclaimable.identity[0]
			report, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
				checkpointDir: checkpoints, minFreeBytes: mib,
				spaceProbe: func(parent *os.Root) (bucketSyncFilesystemSample, error) {
					switch filepath.Base(parent.Name()) {
					case "a":
						available := free
						if tc.quota != 0 {
							available = min(available, tc.quota)
						}
						if tc.sameVolume {
							return bucketSyncFilesystemSample{device: device, pool: 3, available: available}, nil
						}
						return bucketSyncFilesystemSample{device: device + 1, pool: 3, available: available}, nil
					case "b":
						return bucketSyncFilesystemSample{device: device + 2, pool: 3, available: free}, nil
					default:
						available := uint64(mib)
						if tc.workerFits || tc.sameVolume {
							available = free
						}
						return bucketSyncFilesystemSample{device: device, pool: 3, available: available, reserve: tc.reserve, used: tc.reserve}, nil
					}
				},
				poolProbe: func(context.Context, uint64) (uint64, error) { return free, nil },
			})
			wantReady := tc.wantSibling == "ready" && tc.wantBlocked == "ready"
			if err != nil || report.Ready != wantReady || len(report.Entries) != len(parents) ||
				report.Entries[len(parents)-1].Status != tc.wantBlocked {
				t.Fatalf("unexpected preflight report: %+v (%v)", report, err)
			}
			for _, sibling := range report.Entries[:len(parents)-1] {
				if sibling.Status != tc.wantSibling {
					t.Fatalf("unexpected sibling status: %+v", sibling)
				}
			}
		})
	}
}

func TestBucketSyncPreflightCreditsRejectedMultipartStage(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("filesystem allocation measurements require Linux or macOS")
	}
	const mib = 1 << 20
	for _, tc := range []struct {
		name, code             string
		status                 int
		free                   uint64
		emptyStage             bool
		changedInHead          bool
		wantStage, wantSibling string
	}{
		{name: "stale revision", status: http.StatusPreconditionFailed, code: "object_storage_precondition_failed", wantStage: "changed", wantSibling: "space_unverified"},
		{name: "temporary planner failure", status: http.StatusServiceUnavailable, code: "object_storage_unavailable", wantStage: "insufficient_space", wantSibling: "insufficient_space"},
		{name: "planner failure with enough space", status: http.StatusServiceUnavailable, code: "object_storage_unavailable", free: 16 * mib, wantStage: "unverified", wantSibling: "ready"},
		{name: "planner failure with an empty retained stage", status: http.StatusServiceUnavailable, code: "object_storage_unavailable", free: 16 * mib, emptyStage: true, wantStage: "unverified", wantSibling: "ready"},
		{name: "HEAD confirms a change after planner failure", status: http.StatusServiceUnavailable, code: "object_storage_unavailable", free: 16 * mib, changedInHead: true, wantStage: "changed", wantSibling: "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const stagedPath, siblingPath = "staged/file", "sibling/file"
			remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 6 * mib}
			plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: t.TempDir(), Direction: "pull", Entries: []bucketSyncEntry{
				{Key: stagedPath, Path: stagedPath, Action: "would_download", Remote: &remote},
				{Key: siblingPath, Path: siblingPath, Action: "would_download", Remote: &remote},
			}}
			for _, parent := range []string{"staged", "sibling"} {
				if err := os.Mkdir(filepath.Join(plan.Directory, parent), 0700); err != nil {
					t.Fatal(err)
				}
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets" {
					writeBucketSyncVerifiedCatalog(w, plan.Bucket)
					return
				}
				if r.Method == http.MethodPost && filepath.Base(r.URL.Path) == "sync-head" && tc.free != 0 {
					var request api.ObjectSyncHeadBatchRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Errorf("could not decode HEAD request: %v", err)
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					response := api.ObjectSyncHeadBatch{}
					for _, entry := range request.Entries {
						tag := remote.ETag
						if tc.changedInHead && entry.Key == stagedPath {
							tag = `"changed"`
						}
						response.Entries = append(response.Entries, api.ObjectSyncHeadResult{
							ObjectSyncHeadTarget: entry, Status: api.ObjectSyncHeadObserved, ETag: tag, SizeBytes: &remote.SizeBytes,
						})
					}
					_ = json.NewEncoder(w).Encode(response)
					return
				}
				if r.Method != http.MethodPost || filepath.Base(r.URL.Path) != "download-plan" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				api.WriteProblem(w, api.NewProblem(tc.status, tc.code, "", ""))
			}))
			defer server.Close()
			parent, err := os.OpenRoot(filepath.Join(plan.Directory, "staged"))
			if err != nil {
				t.Fatal(err)
			}
			defer parent.Close()
			saved := bucketSyncEntryCheckpoint{
				Result:    bucketSyncApplyResult{Key: stagedPath, Path: stagedPath, Action: "would_download", Status: "pending", Resumable: true},
				PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
				PullParts: &bucketSyncPullParts{LayoutSHA256: fmt.Sprintf("%064d", 1), Completed: []byte{0, 0}},
			}
			var contents []byte
			if !tc.emptyStage {
				contents = bytes.Repeat([]byte("s"), 3*mib)
			}
			if err := parent.WriteFile(saved.PullStage, contents, 0600); err != nil {
				t.Fatal(err)
			}
			before, err := parent.Lstat(saved.PullStage)
			if err != nil {
				t.Fatal(err)
			}
			stage := estimateBucketSyncReclaimableStage(parent, saved.PullStage)
			if stage.bytes < uint64(len(contents)) {
				t.Fatalf("expected allocated stage bytes, got %+v", stage)
			}
			checkpoints := t.TempDir()
			if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, 0), saved); err != nil {
				t.Fatal(err)
			}
			free := tc.free
			if free == 0 {
				free = 5 * mib
			}
			report, err := preflightBucketSync(t.Context(), api.NewClient(server.URL, "fixture"), plan, bucketSyncPreflightOptions{
				checkpointDir: checkpoints, minFreeBytes: mib,
				spaceProbe: func(parent *os.Root) (bucketSyncFilesystemSample, error) {
					device := stage.identity[0]
					if filepath.Base(parent.Name()) == "sibling" {
						device++
					}
					return bucketSyncFilesystemSample{device: device, pool: 3, available: free}, nil
				},
				poolProbe: func(context.Context, uint64) (uint64, error) { return free, nil },
			})
			if err != nil || report.Ready || len(report.Entries) != 2 ||
				report.Entries[0].Status != tc.wantStage || report.Entries[1].Status != tc.wantSibling {
				t.Fatalf("unexpected preflight report: %+v (%v)", report, err)
			}
			if tc.wantStage == "unverified" && !strings.Contains(report.Entries[0].Detail, tc.code) {
				t.Fatalf("planner failure was omitted: %+v", report.Entries[0])
			}
			if info, err := parent.Lstat(saved.PullStage); err != nil || !sameBucketSyncStage(before, info) {
				t.Fatalf("preflight changed the stage (%v)", err)
			}
		})
	}
}

func TestBucketSyncPreflightGroupsOnlyStableReclaimableStages(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("filesystem allocation measurements require Linux or macOS")
	}
	const kib = 1024
	for _, test := range []struct {
		name        string
		removeAt    int
		wantStatus  string
		wantProbes  int
		wantReclaim bool
	}{
		{name: "stage remains allocated but readiness depends on cleanup order", wantStatus: "space_unverified", wantProbes: 3, wantReclaim: true},
		{name: "stage removed during a later entry probe", removeAt: 2, wantStatus: "insufficient_space", wantProbes: 2},
		{name: "stage removed during the shared probe", removeAt: 3, wantStatus: "insufficient_space", wantProbes: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const stage = "obsolete-stage"
			if err := root.WriteFile(stage, bytes.Repeat([]byte("x"), 32*kib), 0600); err != nil {
				t.Fatal(err)
			}
			reclaim := estimateBucketSyncReclaimableStage(root, stage)
			if reclaim.bytes < 32*kib {
				t.Fatalf("expected an allocated stage, got %d bytes", reclaim.bytes)
			}
			probes := 0
			check := bucketSyncSpaceCheck{
				floor: 8 * kib, index: make(map[bucketSyncFilesystemKey]int), credited: make(map[[2]uint64]bool),
				probe: bucketSyncTestVolumeProbe(func(*os.Root) (uint64, uint64, error) {
					probes++
					if probes == test.removeAt {
						if err := root.Remove(stage); err != nil {
							t.Fatal(err)
						}
					}
					if probes == 2 {
						return 1, 104 * kib, nil
					}
					return 1, 105 * kib, nil
				}),
			}
			check.add(root, bucketSyncSpaceEntry{required: 64 * kib}, reclaim)
			check.add(root, bucketSyncSpaceEntry{index: 1, required: 64 * kib}, bucketSyncReclaimableStage{})
			report := bucketSyncPreflightReport{Entries: make([]bucketSyncPreflightEntry, 2)}
			check.finish(t.Context(), &report)
			group := report.Filesystems[0]
			if probes != test.wantProbes || group.Status != test.wantStatus ||
				(group.ReclaimableBytes != 0) != test.wantReclaim || *group.AvailableBytes != 104*kib {
				t.Fatalf("unexpected result after %d probes: %+v", probes, group)
			}
		})
	}
}

func TestBucketSyncPreflightRejectsHardlinkedMultipartStageWithoutProgress(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("hard link validation requires Unix metadata")
	}
	dir := t.TempDir()
	remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: api.MinMultipartPartBytes + 1}
	entry := bucketSyncEntry{Key: "file", Path: "file", Action: "would_download", Remote: &remote}
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: dir, Direction: "pull", Entries: []bucketSyncEntry{entry}}
	saved := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "pending", Resumable: true},
		PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		PullParts: &bucketSyncPullParts{LayoutSHA256: fmt.Sprintf("%064x", 1), Completed: []byte{0, 0}},
	}
	stage := filepath.Join(dir, saved.PullStage)
	if err := os.WriteFile(stage, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(stage, filepath.Join(dir, "other-link")); err != nil {
		t.Fatal(err)
	}
	checkpoints := t.TempDir()
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, 0), saved); err != nil {
		t.Fatal(err)
	}
	probe := func(*os.Root) (uint64, uint64, error) {
		t.Error("preflight sampled space for a conflicting stage")
		return 1, 1 << 30, nil
	}
	client := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{entry.Key: remote}}
	for _, options := range []bucketSyncPreflightOptions{
		{checkpointDir: checkpoints, checkDestination: true},
		{checkpointDir: checkpoints, spaceProbe: bucketSyncTestVolumeProbe(probe)},
	} {
		report, err := preflightBucketSync(t.Context(), client, plan, options)
		if err != nil || report.Ready || len(report.Entries) != 1 || report.Entries[0].Status != "local_conflict" {
			t.Fatalf("preflight accepted a hard-linked multipart stage: %+v (%v)", report, err)
		}
	}
	if len(client.checked) != 0 {
		t.Fatalf("preflight checked a conflicting stage's remote object: %v", client.checked)
	}
}

func TestBucketSyncPreflightCreditsDiscardedWholeObjectStage(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("filesystem allocation measurements require Linux or macOS")
	}
	const size, available, floor = 64 << 10, 48 << 10, 8 << 10
	for _, test := range []struct {
		name, status                string
		linked, removed, nonprivate bool
	}{
		{name: "private stage", status: "ready"},
		{name: "stage with another hard link", status: "insufficient_space", linked: true},
		{name: "stage removed during the free-space sample", status: "insufficient_space", removed: true},
		{name: "nonprivate restart stage", status: "local_conflict", nonprivate: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: size}
			entry := bucketSyncEntry{Key: "file", Path: "file", Action: "would_download", Remote: &remote}
			plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: dir, Direction: "pull", Entries: []bucketSyncEntry{entry}}
			saved := bucketSyncEntryCheckpoint{
				Result:    bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "pending"},
				PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
			}
			stage := filepath.Join(dir, saved.PullStage)
			content := bytes.Repeat([]byte("a"), 32<<10)
			if err := os.WriteFile(stage, content, 0600); err != nil {
				t.Fatal(err)
			}
			if test.linked {
				if err := os.Link(stage, filepath.Join(dir, "other-link")); err != nil {
					t.Fatal(err)
				}
			}
			if test.nonprivate {
				if err := os.Chmod(stage, 0644); err != nil {
					t.Fatal(err)
				}
			}
			checkpoints := t.TempDir()
			if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpoints, 0), saved); err != nil {
				t.Fatal(err)
			}
			client := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{entry.Key: remote}}
			report, err := preflightBucketSync(t.Context(), client, plan, bucketSyncPreflightOptions{
				checkpointDir: checkpoints, minFreeBytes: floor,
				spaceProbe: bucketSyncTestVolumeProbe(func(*os.Root) (uint64, uint64, error) {
					if test.nonprivate {
						t.Error("preflight sampled space for a conflicting stage")
					}
					if test.removed {
						// Simulate an external cleanup whose freed bytes are
						// already reflected in the space sample below.
						if err := os.Remove(stage); err != nil {
							t.Fatal(err)
						}
					}
					return 1, available, nil
				}),
			})
			if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != test.status || report.Ready != (test.status == "ready") {
				t.Fatalf("unexpected preflight report %+v (%v)", report, err)
			}
			if test.nonprivate {
				if len(report.Filesystems) != 0 || len(client.checked) != 0 {
					t.Fatalf("preflight checked a conflicting stage's filesystem or remote object: %+v", report)
				}
				return
			}
			if len(report.Filesystems) != 1 {
				t.Fatalf("unexpected filesystem report %+v", report)
			}
			filesystem := report.Filesystems[0]
			if filesystem.RequiredBytes != size || filesystem.AvailableBytes == nil || *filesystem.AvailableBytes != available {
				t.Fatalf("unexpected required or measured bytes: %+v", filesystem)
			}
			if test.status == "ready" && filesystem.ReclaimableBytes < size+floor-available {
				t.Fatalf("preflight skipped the space it could reclaim: %+v", report)
			}
			if test.status != "ready" && filesystem.ReclaimableBytes != 0 {
				t.Fatalf("preflight credited a stage that would not free space: %+v", report)
			}
			if test.removed {
				return
			}
			if got, err := os.ReadFile(stage); err != nil || !bytes.Equal(got, content) {
				t.Fatalf("preflight modified the staged file: %v", err)
			}
		})
	}
}

func TestBucketSyncPreflightCheckSpaceCLI(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("filesystem measurements require Linux or macOS")
	}
	const key, etag = "new-directory/empty", `"empty"`
	size := int64(0)
	bucket := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets" {
			writeBucketSyncVerifiedCatalog(w, bucket)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/buckets/"+bucket+"/objects/sync-head" {
			t.Errorf("unexpected API request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.ObjectSyncHeadBatch{Entries: []api.ObjectSyncHeadResult{{
			ObjectSyncHeadTarget: api.ObjectSyncHeadTarget{Key: key},
			Status:               api.ObjectSyncHeadObserved, ETag: etag, SizeBytes: &size,
		}}})
	}))
	defer server.Close()
	out, stderr := captureBucketSyncPullCLI(t, server.URL)
	ancestor := t.TempDir()
	destination := filepath.Join(ancestor, "missing", "restore")
	plan := bucketSyncPlan{
		App: "demo", Bucket: bucket, Directory: destination, Direction: "pull",
		Entries: []bucketSyncEntry{{
			Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag},
		}},
	}
	filename := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
		t.Fatal(err)
	}
	args := []string{"bucket", "sync", "preflight", filename, "--check-space", "--json"}
	if code := run(args); code != 0 {
		t.Fatalf("preflight exited %d. stdout %s, stderr %s", code, out, stderr)
	}
	var report bucketSyncPreflightReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Ready ||
		len(report.Filesystems) != 1 || len(report.Entries) != 1 {
		t.Fatalf("unexpected report %s (%v)", out, err)
	}
	filesystem := report.Filesystems[0]
	if filesystem.Directory != ancestor || filesystem.Status != "sufficient" ||
		filesystem.RequiredBytes != 0 || filesystem.AvailableBytes == nil || report.Entries[0].Status != "ready" {
		t.Fatalf("unexpected capacity report %s", out)
	}
	out.Reset()
	stderr.Reset()
	const floor = uint64(1<<63 - 1)
	args = []string{"bucket", "sync", "preflight", filename, "--min-free-bytes", fmt.Sprint(floor, "B"), "--json"}
	if code := run(args); code != 1 {
		t.Fatalf("preflight with a free-space floor exited %d. stdout %s, stderr %s", code, out, stderr)
	}
	report = bucketSyncPreflightReport{}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready || len(report.Filesystems) != 1 ||
		report.Filesystems[0].MinFreeBytes != floor || report.Filesystems[0].RequiredBytes != 0 ||
		len(report.Entries) != 1 || report.Entries[0].Status != "insufficient_space" {
		t.Fatalf("unexpected free-space floor report %s (%v)", out, err)
	}
	for _, path := range []string{filepath.Dir(destination), filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("space check touched %q (%v)", path, err)
		}
	}
}
