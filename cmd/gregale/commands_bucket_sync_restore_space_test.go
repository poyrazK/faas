package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncResumeReclaimsReplacementBeforeSpaceAdmission(t *testing.T) {
	const first, later = "a.bin", "z.bin"
	const etag, body = `"planned"`, "restored"
	const floor = 1 << 20
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "download-plan":
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "object_storage_unavailable", "", ""))
		case "signed-url":
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != first || request.IfMatch != etag {
				t.Errorf("unexpected download request %+v (%v)", request, err)
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/body", Method: http.MethodGet,
				Headers: map[string]string{"If-Match": etag}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case "body":
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	captureBucketSyncPullCLI(t, server.URL)
	plan := bucketSyncPlan{
		APIBase: server.URL, App: "demo", Bucket: uuid.NewString(), Directory: t.TempDir(), Direction: "pull",
		Entries: []bucketSyncEntry{
			{Key: first, Path: first, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: int64(len(body))}},
			{Key: later, Path: later, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: api.MinMultipartPartBytes + 1}},
		},
	}
	digest := strings.Repeat("a", 64)
	checkpointDir, lock, err := openBucketSyncCheckpoint(digest, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	saved := bucketSyncEntryCheckpoint{
		Result:          bucketSyncApplyResult{Key: later, Path: later, Action: "would_download", Status: "pending", Resumable: true},
		PullStage:       bucketSyncPullStagePrefix + uuid.NewString(),
		PullReplacement: bucketSyncPullReplacementPrefix + uuid.NewString(),
		PullParts:       &bucketSyncPullParts{LayoutSHA256: strings.Repeat("b", 64), Completed: []byte{1, 1}},
	}
	const original = "damaged original"
	if err := os.WriteFile(filepath.Join(plan.Directory, saved.PullStage), []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plan.Directory, saved.PullReplacement), []byte("interrupted replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(checkpointDir, 1), saved); err != nil {
		t.Fatal(err)
	}
	options := bucketSyncApplyOptions{resume: true, parallel: 1, minFreeBytes: floor, spaceProbe: func(root *os.Root) (uint64, uint64, error) {
		_, err := root.Lstat(saved.PullReplacement)
		if os.IsNotExist(err) {
			return 1, floor + uint64(len(body)), nil
		}
		return 1, floor, err
	}}
	report, err := applyBucketSync(t.Context(), api.NewClient(server.URL, "fixture"), plan, digest, options, nil)
	if err != nil || len(report.Entries) != 2 || report.Entries[0].Status != "completed" || report.Entries[1].Status != "pending" {
		t.Fatalf("resume did not reclaim space before the first download: %+v (%v)", report, err)
	}
	if content, err := os.ReadFile(filepath.Join(plan.Directory, saved.PullStage)); err != nil || string(content) != original {
		t.Fatalf("resume changed the original stage: %q (%v)", content, err)
	}
}

func TestBucketSyncResumeRejectsReplacementInNonWritableDirectory(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions enforced for the caller")
	}
	const endpoint, key = "http://127.0.0.1:1", "nested/object"
	const mib = 1 << 20
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download",
		Remote: &bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 6 * mib}}
	plan := bucketSyncPlan{APIBase: endpoint, Direction: "pull", Directory: t.TempDir(), Entries: []bucketSyncEntry{entry}}
	saved := bucketSyncEntryCheckpoint{
		Result:          bucketSyncApplyResult{Key: key, Path: key, Action: entry.Action, Status: "pending", Resumable: true},
		PullStage:       bucketSyncPullStagePrefix + uuid.NewString(),
		PullReplacement: bucketSyncPullReplacementPrefix + uuid.NewString(),
		PullParts:       &bucketSyncPullParts{LayoutSHA256: strings.Repeat("b", 64), Completed: []byte{1, 0}},
	}
	parent := filepath.Join(plan.Directory, "nested")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(parent, saved.PullReplacement)
	if err := os.WriteFile(replacement, make([]byte, 3*mib), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(parent, 0700); err != nil {
			t.Error(err)
		}
	})
	digest := strings.Repeat("a", 64)
	dir, lock, err := openBucketSyncCheckpoint(digest, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, 0), saved); err != nil {
		t.Fatal(err)
	}
	space := func(*os.Root) (uint64, uint64, error) { return 1, 5 * mib, nil }
	metadata := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{key: *entry.Remote}}
	preview, err := preflightBucketSync(t.Context(), metadata, plan, bucketSyncPreflightOptions{
		checkpointDir: dir, minFreeBytes: mib, spaceProbe: bucketSyncTestVolumeProbe(space),
	})
	if err != nil || preview.Ready || len(preview.Entries) != 1 ||
		preview.Entries[0].Status != "local_conflict" || len(preview.Filesystems) != 0 {
		t.Fatalf("preflight should reject the replacement without crediting cleanup: %+v (%v)", preview, err)
	}
	report, err := applyBucketSync(t.Context(), api.NewClient(endpoint, "fixture"), plan, digest, bucketSyncApplyOptions{
		resume: true, parallel: 1, minFreeBytes: mib, spaceProbe: space,
	}, nil)
	if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != "conflict" || !report.Entries[0].Resumable {
		t.Fatalf("apply should preserve a resumable conflict: %+v (%v)", report, err)
	}
	if info, err := os.Stat(replacement); err != nil || info.Size() != 3*mib {
		t.Fatalf("replacement did not survive: %v (%v)", info, err)
	}
}

func TestBucketSyncRestoreSpaceBudgetKeepsFloor(t *testing.T) {
	const gib = 1 << 30
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	available := uint64(7 * gib)
	budget := bucketSyncRestoreSpaceBudget{
		floor: 2 * gib, reserved: make(map[uint64]bucketSyncRestoreSpaceReservations),
		probe: func(*os.Root) (uint64, uint64, error) { return 1, available, nil },
	}
	release, err := budget.reserve(t.Context(), root, 4*gib)
	if err != nil {
		t.Fatal(err)
	}
	available -= 4 * gib
	var wait bucketSyncRestoreSpaceWait
	if _, err := budget.reserve(t.Context(), root, 4*gib); !errors.As(err, &wait) {
		t.Fatalf("expected to recheck after the active download exits (%v)", err)
	}
	release()
	var shortage bucketSyncRestoreSpaceError
	if _, err := budget.reserve(t.Context(), root, 4*gib); !errors.As(err, &shortage) ||
		shortage.available != 3*gib || shortage.reserved != 0 || shortage.floor != 2*gib {
		t.Fatalf("expected a shortage after the active download used the headroom (%v)", err)
	}
	available = 7 * gib
	releaseAgain, err := budget.reserve(t.Context(), root, 4*gib)
	if err != nil {
		t.Fatalf("reservation was not released (%v)", err)
	}
	releaseAgain()
}

func TestBucketSyncRestoreSpaceBudgetRechecksAfterActiveDownload(t *testing.T) {
	const gib = 1 << 30
	available := uint64(10 * gib)
	budget := bucketSyncRestoreSpaceBudget{
		floor: 2 * gib, reserved: make(map[uint64]bucketSyncRestoreSpaceReservations),
		wake:  make(chan struct{}, 1),
		probe: func(*os.Root) (uint64, uint64, error) { return 1, available, nil },
	}
	release, err := budget.reserve(t.Context(), nil, 4*gib)
	if err != nil {
		t.Fatal(err)
	}
	// The active file has written most of its reserved bytes.
	available -= 3 * gib
	var wait bucketSyncRestoreSpaceWait
	if _, err := budget.reserve(t.Context(), nil, 4*gib); !errors.As(err, &wait) {
		t.Fatalf("expected an active reservation to defer admission: %v", err)
	}
	available -= gib
	release()
	select {
	case <-wait.released:
	default:
		t.Fatal("reservation release did not unblock the waiting download")
	}
	select {
	case <-budget.wake:
	default:
		t.Fatal("reservation release did not notify the scheduler")
	}
	release, err = budget.reserve(t.Context(), nil, 4*gib)
	if err != nil {
		t.Fatalf("a restore that fits was deferred: %v", err)
	}
	release()
}

func TestBucketSyncRestoreSpaceBudgetWaitsForStageToBeDiscarded(t *testing.T) {
	const gib = 1 << 30
	available := uint64(7 * gib)
	budget := bucketSyncRestoreSpaceBudget{
		floor: 2 * gib, reserved: make(map[uint64]bucketSyncRestoreSpaceReservations),
		wake:  make(chan struct{}, 1),
		probe: func(*os.Root) (uint64, uint64, error) { return 1, available, nil },
	}
	releaseActive, err := budget.reserve(t.Context(), nil, 4*gib)
	if err != nil {
		t.Fatal(err)
	}
	available -= 4 * gib
	var wait bucketSyncRestoreSpaceWait
	if _, err := budget.reserve(t.Context(), nil, 4*gib); !errors.As(err, &wait) {
		t.Fatalf("expected to wait for the active stage to be discarded (%v)", err)
	}
	available += 4 * gib
	releaseActive()
	select {
	case <-wait.released:
	default:
		t.Fatal("discarding the stage did not unblock the waiting download")
	}
	release, err := budget.reserve(t.Context(), nil, 4*gib)
	if err != nil {
		t.Fatalf("download did not fit after the stage was discarded (%v)", err)
	}
	release()
}

func TestBucketSyncRestoreQueueRevisitsWaitingEntryOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		released := make(chan struct{})
		done := make(chan error, 1)
		visited := 0
		go func() {
			done <- runBucketSyncRestoreQueue(ctx, 1, []bucketSyncApplyJob{{}}, nil, func(ctx context.Context, _ *bucketSyncApplyJob) error {
				visited++
				select {
				case <-ctx.Done():
					return nil
				default:
					return bucketSyncRestoreSpaceWait{released: released}
				}
			})
		}()
		synctest.Wait()
		if visited != 1 {
			t.Fatalf("waiting entry ran %d times before it could proceed", visited)
		}
		cancel()
		if err := <-done; err != nil || visited != 2 {
			t.Fatalf("cancellation did not revisit the entry: %v, visits=%d", err, visited)
		}
	})
}

func TestBucketSyncApplyDefersDownloadsOnOneFilesystem(t *testing.T) {
	const body, etag = "data", `"planned"`
	paths := []string{"volume-a/first", "volume-a/second", "volume-b/other"}
	bucket := uuid.NewString()
	signed := make(chan string, len(paths)+1)
	otherRead := make(chan struct{}, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.ValidSignedChecksumRead() || request.IfMatch != etag {
				t.Errorf("unexpected signing request %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			signed <- request.Key
			if strings.HasPrefix(request.Key, "volume-a/") {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/download?key=" + url.QueryEscape(request.Key), Method: http.MethodGet,
				ExpiresAt: time.Now().Add(time.Minute), Headers: map[string]string{"If-Match": etag},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/download" && r.Header.Get("If-Match") == etag:
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, body)
			if r.URL.Query().Get("key") == paths[2] {
				otherRead <- struct{}{}
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	defer unblock()
	_, _ = captureBucketSyncPullCLI(t, server.URL)
	destination := t.TempDir()
	for _, name := range []string{"volume-a", "volume-b"} {
		if err := os.Mkdir(filepath.Join(destination, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	plan := bucketSyncPlan{App: "demo", Bucket: bucket, Directory: destination, Direction: "pull"}
	for _, path := range paths {
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: path, Path: path, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: int64(len(body))},
		})
	}
	filename := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
		t.Fatal(err)
	}
	_, digest, err := readSavedBucketSyncPlan(filename)
	if err != nil {
		t.Fatal(err)
	}
	dir, lock, err := openBucketSyncCheckpoint(digest, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// Seed incomplete whole-object stages. The guard may reclaim the bytes
	// while retaining the deferred file's checkpoint for a retry.
	saved := make([]bucketSyncEntryCheckpoint, 2)
	for i := range saved {
		saved[i] = bucketSyncEntryCheckpoint{
			Result:    bucketSyncApplyResult{Key: paths[i], Path: paths[i], Action: "would_download", Status: "pending", Resumable: true},
			PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		}
		if err := os.WriteFile(filepath.Join(destination, "volume-a", saved[i].PullStage), []byte("da"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := writeBucketSyncCheckpoint(bucketSyncEntryCheckpointPath(dir, i), saved[i]); err != nil {
			t.Fatal(err)
		}
	}

	var available atomic.Uint64
	available.Store(7)
	probed := make(chan struct{}, len(paths)+2)
	options := bucketSyncApplyOptions{resume: true, parallel: 2, minFreeBytes: 2,
		spaceProbe: func(root *os.Root) (uint64, uint64, error) {
			device, free := uint64(2), uint64(10)
			if filepath.Base(root.Name()) == "volume-a" {
				device, free = 1, available.Load()
			}
			probed <- struct{}{}
			return device, free, nil
		},
	}
	client := api.NewClient(server.URL, "sync-pull-fixture-token")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	type outcome struct {
		report bucketSyncApplyReport
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		report, err := applyBucketSync(ctx, client, plan, digest, options, nil)
		done <- outcome{report, err}
	}()
	for range len(paths) {
		select {
		case <-probed:
		case result := <-done:
			t.Fatalf("apply stopped before checking all files %+v (%v)", result.report, result.err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	select {
	case <-otherRead:
	case <-time.After(3 * time.Second):
		t.Fatal("the reservation wait occupied the worker needed by the other filesystem")
	case <-ctx.Done():
		t.Fatal("the other filesystem did not proceed", ctx.Err())
	}
	// The first download consumes enough disk space that the second will
	// still miss the floor when its reservation is released.
	available.Store(3)
	unblock()
	var first bucketSyncApplyReport
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
		first = result.report
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if len(first.Entries) != len(paths) || first.Entries[2].Status != "completed" {
		t.Fatalf("unexpected apply results %+v", first)
	}
	deferred := -1
	for i, result := range first.Entries[:2] {
		switch result.Status {
		case "completed":
		case "insufficient_space":
			if deferred >= 0 || !result.Resumable {
				t.Fatalf("unexpected deferred result %+v", first)
			}
			deferred = i
		default:
			t.Fatalf("unexpected apply result %+v", result)
		}
	}
	if deferred < 0 || len(signed) != 2 {
		t.Fatalf("expected one volume-a download to be deferred, saw %d signing calls and %+v", len(signed), first)
	}
	for range 2 {
		if key := <-signed; key == paths[deferred] {
			t.Errorf("deferred download %q contacted S3", key)
		}
	}
	if checkpoint, err := loadBucketSyncEntryCheckpoint(bucketSyncEntryCheckpointPath(dir, deferred), plan.Entries[deferred]); err != nil || checkpoint != saved[deferred] {
		t.Fatalf("deferred checkpoint changed %+v (%v)", checkpoint, err)
	}
	if _, err := os.Lstat(filepath.Join(destination, "volume-a", saved[deferred].PullStage)); !os.IsNotExist(err) {
		t.Fatalf("obsolete whole-object stage was not reclaimed: %v", err)
	}

	available.Store(10)
	resumed, err := applyBucketSync(ctx, client, plan, digest, options, nil)
	if err != nil || len(resumed.Entries) != len(paths) {
		t.Fatalf("could not resume deferred download %+v (%v)", resumed, err)
	}
	for _, result := range resumed.Entries {
		if result.Status != "completed" {
			t.Errorf("unexpected resumed result %+v", result)
		}
	}
	if len(signed) != 1 || <-signed != paths[deferred] {
		t.Fatal("resume did not transfer only the deferred file")
	}
}

func TestBucketSyncApplyMinFreeBytesFlag(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("deferred download reached the API %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	out, stderr := captureBucketSyncPullCLI(t, server.URL)
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: t.TempDir(), Direction: "pull",
		Entries: []bucketSyncEntry{{
			Key: "file", Path: "file", Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 3},
		}},
	}
	filename := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
		t.Fatal(err)
	}
	report := runBucketSyncPullReport(t, out, stderr,
		[]string{"bucket", "sync", "apply", filename, "--confirm", "--min-free-bytes", "9223372036854775807B", "--progress", "ndjson", "--json"}, 1)
	want := "insufficient_space"
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		want = "space_unverified"
	}
	if len(report.Entries) != 1 || report.Entries[0].Status != want || !report.Entries[0].Resumable {
		t.Fatalf("unexpected free-space guard result %+v", report)
	}
}
