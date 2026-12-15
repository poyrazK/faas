package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncPullGuardsAndResumes(t *testing.T) {
	const tag, prefix = `"planned"`, "reports/"
	bucket := uuid.NewString()
	bucketPath := "/v1/apps/demo/buckets/" + bucket
	destination := t.TempDir()
	local := map[string]string{"existing": "local copy"}
	writeLocal := func(name, content string) error {
		return os.WriteFile(filepath.Join(destination, name), []byte(content), 0600)
	}
	if err := writeLocal("existing", local["existing"]); err != nil {
		t.Fatal(err)
	}
	objects := map[string]string{
		"existing": "remote copy", "remote": "old", "late": "late", "during": "guarded",
		"nested/done": "done", "retry": "retriable", "empty": "",
	}
	var mu sync.Mutex
	gets := make(map[string]int)
	remoteETag := tag
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			if r.URL.Query().Get("prefix") != prefix {
				t.Error("incorrect pull listing prefix", r.URL.Query())
			}
			page := api.BucketObjectPage{Items: []api.BucketObject{}}
			for key, body := range objects {
				page.Items = append(page.Items, api.BucketObject{Key: prefix + key, ETag: tag, SizeBytes: int64(len(body))})
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var request api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			key, underPrefix := strings.CutPrefix(request.Key, prefix)
			if err != nil || !request.ValidSignedChecksumRead() || request.IfMatch != tag || !underPrefix || key == "existing" || key == "late" {
				t.Errorf("unexpected pull signing request %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read?key=" + url.QueryEscape(key), Method: http.MethodGet,
				Headers: map[string]string{"If-Match": request.IfMatch, "X-Amz-Checksum-Mode": "ENABLED"}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/read":
			key := r.URL.Query().Get("key")
			body, ok := objects[key]
			if !ok || r.Header.Get("If-Match") != tag || r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" || r.Header.Get("Authorization") != "" {
				t.Error("invalid guarded read", key, r.Header)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			gets[key]++
			if key == "remote" && r.Header.Get("If-Match") != remoteETag {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if key == "during" {
				if err := writeLocal(key, "arrived during GET"); err != nil {
					t.Error(err)
				}
			}
			w.Header().Set("ETag", tag)
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			if key == "retry" && gets[key] == 1 {
				body = body[:2]
			}
			_, _ = io.WriteString(w, body)
		default:
			t.Error("unexpected pull request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	savedPath := filepath.Join(t.TempDir(), "pull.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull", "--prefix", "reports", "--out", savedPath, "--json"}); code != 0 {
		t.Fatalf("plan exited %d, stdout %s, stderr %s", code, stdout, stderr)
	}
	plan, digest, err := readSavedBucketSyncPlan(savedPath)
	if err != nil || plan.Direction != "pull" || plan.Version != bucketSyncPullPlanVersion || len(plan.Entries) != len(objects) {
		t.Fatalf("unexpected saved pull plan %+v (%v)", plan, err)
	}
	if _, err := os.Stat(filepath.Join(destination, "nested")); !os.IsNotExist(err) {
		t.Fatal("planning modified the restore directory", err)
	}
	if err := writeLocal("late", "arrived before apply"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	remoteETag = `"changed"`
	mu.Unlock()
	apply := []string{"bucket", "sync", "apply", savedPath, "--confirm", "--plan-sha256", digest, "--parallel", "4", "--progress", "ndjson", "--json"}
	first := runBucketSyncPullReport(t, stdout, stderr, apply, 1)
	want := map[string]string{"existing": "skipped", "remote": "conflict", "late": "conflict", "during": "conflict",
		"nested/done": "completed", "retry": "failed", "empty": "completed"}
	for _, entry := range first.Entries {
		if entry.Path == "" || entry.Status != want[entry.Path] {
			t.Errorf("unexpected pull result %+v", entry)
		}
	}
	if len(first.Entries) != len(want) {
		t.Fatal("incomplete first pull report", first)
	}
	for _, name := range []string{"remote", "retry"} {
		if _, err := os.Lstat(filepath.Join(destination, name)); !os.IsNotExist(err) {
			t.Errorf("published an unconfirmed object %s (%v)", name, err)
		}
	}
	resumed := runBucketSyncPullReport(t, stdout, stderr, append(apply, "--resume"), 1)
	want["retry"] = "completed"
	for _, entry := range resumed.Entries {
		if entry.Status != want[entry.Path] {
			t.Errorf("unexpected resumed pull result %+v", entry)
		}
	}
	for name, want := range map[string]string{
		"existing": local["existing"], "late": "arrived before apply", "during": "arrived during GET",
		"nested/done": "done", "retry": "retriable", "empty": "",
	} {
		body, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(name)))
		if err != nil || string(body) != want {
			t.Errorf("local file %s = %q (%v), want %q", name, body, err, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for key, count := range map[string]int{"nested/done": 1, "retry": 2, "remote": 1, "existing": 0, "late": 0, "during": 1, "empty": 1} {
		if gets[key] != count {
			t.Errorf("read %s %d times, expected %d", key, gets[key], count)
		}
	}
}

func TestBucketSyncPullRejectsUnsafePaths(t *testing.T) {
	destination := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(destination, "symlink")); err != nil {
		t.Fatal(err)
	}
	keys := []string{
		"reports/../outside", "reports/", "reports/tree", "reports/Tree/leaf", "reports/symlink/file",
		"reports/Report.txt", "reports/report.txt", "reports/café.txt", "reports/cafe\u0301.txt",
		"reports/one", "reports/unpinned",
	}
	page := api.BucketObjectPage{Items: []api.BucketObject{}}
	for _, key := range keys {
		page.Items = append(page.Items, api.BucketObject{Key: key, SizeBytes: 2, ETag: `"etag"`})
	}
	page.Items[len(page.Items)-1].ETag = ""
	lister := &bucketSyncTestLister{pages: []api.BucketObjectPage{page, page}}
	o := bucketSyncOptions{directory: destination, prefix: "reports/", direction: "pull"}
	plan, err := planBucketSync(t.Context(), lister, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range plan.Entries {
		if entry.Key == "reports/one" {
			if entry.Path != "one" || entry.Action != "would_download" {
				t.Errorf("safe object is not transferable %+v", entry)
			}
		} else if entry.Action != "blocked" || entry.Reason == "" {
			t.Errorf("unsafe or conflicting object was not blocked %+v", entry)
		}
	}
	// A new restore directory can be planned without creating it.
	o.directory = filepath.Join(destination, "missing", "restore")
	if _, err := planBucketSync(t.Context(), lister, o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Dir(o.directory)); !os.IsNotExist(err) {
		t.Fatal("pull plan created a missing directory", err)
	}
}

func TestBucketSyncPullRecoversVerifiedCheckpoint(t *testing.T) {
	t.Run("before publication", func(t *testing.T) {
		testBucketSyncPullRecoversVerifiedCheckpoint(t, false)
	})
	t.Run("after publication", func(t *testing.T) {
		testBucketSyncPullRecoversVerifiedCheckpoint(t, true)
	})
}

func testBucketSyncPullRecoversVerifiedCheckpoint(t *testing.T, published bool) {
	t.Helper()
	const key, body, tag = "nested/file", "restored", `"original"`
	const floor = "9223372036854775807B"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("publishing recovery should use local evidence", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	destination := filepath.Join(t.TempDir(), "missing", "restore")
	root, err := openBucketSyncPullRoot(destination, true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	parent, err := openBucketSyncPullDirectory(root, "nested", true)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	entry := bucketSyncEntry{Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{SizeBytes: int64(len(body)), ETag: tag}}
	plan := bucketSyncPlan{Version: bucketSyncPullPlanVersion, Direction: "pull", APIBase: server.URL, App: "demo",
		Bucket: uuid.NewString(), Directory: destination, Entries: []bucketSyncEntry{entry}}
	filename := filepath.Join(t.TempDir(), "pull.json")
	if err := writeNewPrivateJSONFile(filename, plan); err != nil {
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
	stage := bucketSyncPullStagePrefix + uuid.NewString()
	if err := parent.WriteFile(stage, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(body))
	saved := bucketSyncEntryCheckpoint{
		Result:    bucketSyncApplyResult{Key: key, Path: key, Action: entry.Action, Status: "pending", Resumable: true},
		PullStage: stage, PullSHA256: hex.EncodeToString(hash[:]),
	}
	checkpoint := bucketSyncEntryCheckpointPath(dir, 0)
	if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
		t.Fatal(err)
	}
	// The verified checkpoint is durable in both cases. Publication may
	// already have created the destination link.
	if published {
		if err := parent.Link(stage, "file"); err != nil {
			t.Fatal(err)
		}
	}
	preflight := func(wantStatus string, wantCode int, flags ...string) {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"bucket", "sync", "preflight", filename, "--resume", "--json"}, flags...)
		if code := run(args); code != wantCode {
			t.Fatalf("preflight exited %d, expected %d. stdout %s, stderr %s", code, wantCode, stdout, stderr)
		}
		var report bucketSyncPreflightReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Ready != (wantCode == 0) ||
			len(report.Entries) != 1 || report.Entries[0].Status != wantStatus || len(report.Filesystems) != 0 {
			t.Fatalf("unexpected preflight report %s (%v)", stdout, err)
		}
		if wantStatus == "ready" && report.Entries[0].Detail != "verified stage is ready to publish" {
			t.Fatalf("preflight did not report the local publication path %s", stdout)
		}
	}
	if err := parent.WriteFile(stage, []byte("altered!"), 0600); err != nil {
		t.Fatal(err)
	}
	preflight("local_conflict", 1)
	if data, err := parent.ReadFile(stage); err != nil || string(data) != "altered!" {
		t.Fatalf("preflight changed the stage %q (%v)", data, err)
	}
	if err := parent.WriteFile(stage, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if published {
		preflight("already_restored", 0, "--check-destination")
		if !publishedBucketSyncStage(parent, stage, "file") {
			t.Fatal("preflight removed the staged link")
		}
	} else {
		preflight("ready", 0)
		preflight("ready", 0, "--min-free-bytes", floor)
		if _, err := parent.Lstat("file"); !os.IsNotExist(err) {
			t.Fatalf("preflight published the destination (%v)", err)
		}
	}
	if observed, err := loadBucketSyncEntryCheckpoint(checkpoint, entry); err != nil || observed != saved {
		t.Fatalf("preflight changed the pending checkpoint %+v (%v)", observed, err)
	}
	report := runBucketSyncPullReport(t, stdout, stderr,
		[]string{"bucket", "sync", "apply", filename, "--confirm", "--resume", "--min-free-bytes", floor, "--progress", "ndjson", "--json"}, 0)
	if len(report.Entries) != 1 || report.Entries[0].Status != "completed" || report.Entries[0].ETag != tag {
		t.Fatalf("pull did not publish its verified file %+v", report)
	}
	if data, err := parent.ReadFile("file"); err != nil || string(data) != body {
		t.Fatalf("published file differs from the verified stage %q (%v)", data, err)
	}
	if _, err := parent.Lstat(stage); !os.IsNotExist(err) {
		t.Fatal("completed pull left its staging name behind", err)
	}
}

func TestBucketSyncPullPublishOnly(t *testing.T) {
	const verifiedBody, partialBody, tag = "verified bytes", "par", `"pinned"`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("publish-only contacted the API: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	// A whitespace override resolves to no token and avoids the host keychain.
	t.Setenv("GREGALE_TOKEN", " ")
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("GREGALE_API_URL", "http://127.0.0.1:1")

	destination := t.TempDir()
	plan := bucketSyncPlan{App: "demo", Bucket: uuid.NewString(), Directory: destination, Direction: "pull", Entries: []bucketSyncEntry{
		{Key: "verified", Path: "verified", Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: int64(len(verifiedBody))}},
		{Key: "partial", Path: "partial", Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: int64(len("partial bytes"))}},
		{Key: "occupied", Path: "occupied", Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: int64(len(verifiedBody))}},
	}}
	planFile := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, planFile, &plan); err != nil {
		t.Fatal(err)
	}
	_, digest, err := readSavedBucketSyncPlan(planFile)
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
	stages := make([]string, len(plan.Entries))
	before := make([][]byte, len(plan.Entries))
	bodies := []string{verifiedBody, partialBody, verifiedBody}
	for i, body := range bodies {
		entry := plan.Entries[i]
		saved := bucketSyncEntryCheckpoint{
			Result:    bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "pending", Resumable: true},
			PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		}
		if entry.Key != "partial" {
			hash := sha256.Sum256([]byte(body))
			saved.PullSHA256 = hex.EncodeToString(hash[:])
		}
		stages[i] = filepath.Join(destination, saved.PullStage)
		if err := os.WriteFile(stages[i], []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		checkpoint := bucketSyncEntryCheckpointPath(dir, i)
		if err := writeBucketSyncCheckpoint(checkpoint, saved); err != nil {
			t.Fatal(err)
		}
		before[i], err = os.ReadFile(checkpoint)
		if err != nil {
			t.Fatal(err)
		}
	}

	checkStage := func(i int, body string) {
		t.Helper()
		if data, err := os.ReadFile(stages[i]); err != nil || string(data) != body {
			t.Fatalf("staged file changed %q (%v)", data, err)
		}
		if data, err := os.ReadFile(bucketSyncEntryCheckpointPath(dir, i)); err != nil || !bytes.Equal(data, before[i]) {
			t.Fatalf("checkpoint changed for entry %d (%v)", i, err)
		}
	}
	occupied := filepath.Join(destination, "occupied")
	if err := os.WriteFile(occupied, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	previewArgs := []string{"bucket", "sync", "preflight", planFile, "--resume", "--publish-only", "--check-space",
		"--min-free-bytes", "2GiB", "--json"}
	if code := run(previewArgs); code != 1 {
		t.Fatalf("offline preview exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	var preview bucketSyncPreflightReport
	if err := json.Unmarshal(stdout.Bytes(), &preview); err != nil || preview.Ready ||
		preview.PlanSHA256 != digest || len(preview.Entries) != 3 || len(preview.Filesystems) != 0 {
		t.Fatalf("unexpected offline preview %s (%v)", stdout, err)
	}
	for i, want := range []string{"ready", "deferred", "local_conflict"} {
		row := preview.Entries[i]
		if row.Key != plan.Entries[i].Key || row.Status != want || row.Observed != nil {
			t.Fatalf("unexpected offline preview entry %+v, want %s", row, want)
		}
		checkStage(i, bodies[i])
	}
	target := filepath.Join(destination, "verified")
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("offline preview published the verified stage (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(destination, "partial")); !os.IsNotExist(err) {
		t.Fatalf("offline preview published the partial stage (%v)", err)
	}
	if data, err := os.ReadFile(occupied); err != nil || string(data) != "existing" {
		t.Fatalf("offline preview changed the occupied destination %q (%v)", data, err)
	}

	args := []string{"bucket", "sync", "apply", planFile, "--confirm", "--resume", "--publish-only", "--parallel", "2",
		"--progress", "ndjson", "--json"}
	report := runBucketSyncPullReport(t, stdout, stderr, args, 1)
	if len(report.Entries) != 3 || report.Entries[0].Status != "completed" || report.Entries[0].ETag != tag ||
		report.Entries[1].Status != "deferred" || !report.Entries[1].Resumable || report.Entries[2].Status != "conflict" {
		t.Fatalf("unexpected offline apply report %+v", report)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != verifiedBody {
		t.Fatalf("verified stage was not published %q (%v)", data, err)
	}
	if _, err := os.Lstat(stages[0]); !os.IsNotExist(err) {
		t.Fatalf("completed publication left its staging file (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(destination, "partial")); !os.IsNotExist(err) {
		t.Fatalf("publish-only published incomplete data (%v)", err)
	}
	checkStage(1, partialBody)
	checkStage(2, verifiedBody)
	if data, err := os.ReadFile(occupied); err != nil || string(data) != "existing" {
		t.Fatalf("publish-only changed the occupied destination %q (%v)", data, err)
	}
	if err := os.Remove(occupied); err != nil {
		t.Fatal(err)
	}
	report = runBucketSyncPullReport(t, stdout, stderr, args, 1)
	if len(report.Entries) != 3 || report.Entries[2].Status != "completed" {
		t.Fatalf("offline retry did not publish after the conflict cleared %+v", report)
	}
	if data, err := os.ReadFile(occupied); err != nil || string(data) != verifiedBody {
		t.Fatalf("offline retry published unexpected bytes %q (%v)", data, err)
	}
	checkStage(1, partialBody)
}

func TestBucketSyncPullRestartsSingleStreamAfterQuotaError(t *testing.T) {
	const key, body, tag = "file", "reviewed contents", `"reviewed"`
	bucket := uuid.NewString()
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Key != key ||
				request.IfMatch != tag || !request.ValidSignedChecksumRead() || request.PartNumber != nil {
				t.Errorf("unexpected signing request %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read", Method: http.MethodGet,
				Headers: map[string]string{"If-Match": tag}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/read" && r.Header.Get("If-Match") == tag && r.Header.Get("Range") == "":
			reads.Add(1)
			w.Header().Set("ETag", tag)
			_, _ = io.WriteString(w, body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	destination := t.TempDir()
	filename := filepath.Join(destination, key)
	planFile := filepath.Join(t.TempDir(), "restore.json")
	plan := bucketSyncPlan{App: "demo", Bucket: bucket, Directory: destination, Direction: "pull", Entries: []bucketSyncEntry{{
		Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: int64(len(body))},
	}}}
	if err := saveBucketSyncPlan(t.Context(), server.URL, planFile, &plan); err != nil {
		t.Fatal(err)
	}
	plan, digest, err := readSavedBucketSyncPlan(planFile)
	if err != nil {
		t.Fatal(err)
	}
	options := bucketSyncApplyOptions{parallel: 1, wrapPullStage: func(file *os.File) bucketSyncPullStage {
		return &bucketSyncLimitedStage{File: file, limit: 2, err: syscall.EDQUOT}
	}}
	report, err := applyBucketSync(t.Context(), api.NewClient(server.URL, "sync-pull-fixture-token"), plan, digest, options, nil)
	if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != "insufficient_space" || !report.Entries[0].Resumable {
		t.Fatalf("quota failure was not reported as resumable: %+v (%v)", report, err)
	}
	if entries, err := os.ReadDir(destination); err != nil || len(entries) != 0 || reads.Load() != 1 {
		t.Fatalf("quota failure left restore files or retried early: %v, reads %d (%v)", entries, reads.Load(), err)
	}
	report = runBucketSyncPullReport(t, stdout, stderr,
		[]string{"bucket", "sync", "apply", planFile, "--confirm", "--resume", "--progress", "ndjson", "--json"}, 0)
	if len(report.Entries) != 1 || report.Entries[0].Status != "completed" || report.Entries[0].ETag != tag {
		t.Fatalf("retry did not complete the pinned restore: %+v", report)
	}
	if data, err := os.ReadFile(filename); err != nil || string(data) != body || reads.Load() != 2 {
		t.Fatalf("retry did not restart the download: %q, reads %d (%v)", data, reads.Load(), err)
	}
}

type bucketSyncLimitedStage struct {
	*os.File
	limit  int64
	offset int64
	err    error
}

func (s *bucketSyncLimitedStage) Write(p []byte) (int, error) {
	n, err := s.WriteAt(p, s.offset)
	s.offset += int64(n)
	return n, err
}

func (s *bucketSyncLimitedStage) WriteAt(p []byte, offset int64) (int, error) {
	available := max(0, s.limit-offset)
	if int64(len(p)) <= available {
		return s.File.WriteAt(p, offset)
	}
	n, err := s.File.WriteAt(p[:available], offset)
	if err != nil {
		return n, err
	}
	return n, &os.PathError{Op: "write", Path: s.Name(), Err: s.err}
}

func captureBucketSyncPullCLI(t *testing.T, endpoint string) (*bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv("GREGALE_API_URL", endpoint)
	t.Setenv("GREGALE_TOKEN", "sync-pull-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	out, errOut := new(bytes.Buffer), new(bytes.Buffer)
	previousOut, previousErr := osStdout, osStderr
	osStdout, osStderr = out, errOut
	t.Cleanup(func() { osStdout, osStderr = previousOut, previousErr })
	return out, errOut
}

func runBucketSyncPullReport(t *testing.T, stdout, stderr *bytes.Buffer, args []string, wantCode int) bucketSyncApplyReport {
	t.Helper()
	stdout.Reset()
	stderr.Reset()
	if code := run(args); code != wantCode {
		t.Fatalf("apply exited %d, expected %d. stdout %s, stderr %s", code, wantCode, stdout, stderr)
	}
	var report bucketSyncApplyReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Direction != "pull" {
		t.Fatalf("invalid pull report %s (%v)", stdout, err)
	}
	var final bucketSyncProgressEvent
	for _, line := range bytes.Split(bytes.TrimSpace(stderr.Bytes()), []byte("\n")) {
		var event bucketSyncProgressEvent
		if err := json.Unmarshal(line, &event); err != nil || event.Type != "bucket_sync_progress" {
			t.Fatalf("invalid pull progress %s (%v)", line, err)
		}
		final = event
	}
	wantFiles := make(map[string]int)
	for _, entry := range report.Entries {
		wantFiles[entry.Status]++
	}
	if final.Event != "finished" || !maps.Equal(final.Files, wantFiles) {
		t.Fatalf("missing final pull progress %+v", final)
	}
	return report
}
