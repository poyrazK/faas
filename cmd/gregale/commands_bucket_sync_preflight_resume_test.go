package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncPreflightResume(t *testing.T) {
	const size, count, tag = int64(3), 1000, `"planned"`
	plan := bucketSyncPlan{
		App: "demo", Bucket: uuid.NewString(), Direction: "pull", Directory: t.TempDir(),
		AsOf: time.Now().Add(-time.Hour).UTC(),
	}
	plan.Entries = []bucketSyncEntry{{
		Key: "skip", Path: "skip", Action: "already_present",
		Remote: &bucketSyncRemoteObject{SizeBytes: size, ETag: tag, VersionID: uuid.NewString(), LastModified: plan.AsOf},
	}}
	for i := 1; i <= count; i++ {
		key := fmt.Sprintf("object-%04d", i)
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: key, Path: key, Action: "would_download",
			Remote: &bucketSyncRemoteObject{SizeBytes: size, ETag: tag, VersionID: uuid.NewString(), LastModified: plan.AsOf},
		})
	}
	var batches atomic.Int32
	var purgePending atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/buckets/"+plan.Bucket+"/objects/sync-head" {
			t.Errorf("unexpected preflight request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		batch := (int(batches.Add(1)) - 1) % 2
		var request api.ObjectSyncHeadBatchRequest
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil || len(request.Entries) != api.MaxObjectSyncHeadBatch {
			t.Errorf("unexpected batch size %d (%v)", len(request.Entries), err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		response := api.ObjectSyncHeadBatch{Entries: make([]api.ObjectSyncHeadResult, 0, len(request.Entries))}
		for i, target := range request.Entries {
			entry := plan.Entries[(batch*api.MaxObjectSyncHeadBatch+i+1)*10]
			if target.Key != entry.Key || target.VersionID != entry.Remote.VersionID {
				t.Errorf("unexpected remote lookup %+v, expected %q at %q", target, entry.Key, entry.Remote.VersionID)
			}
			observedSize := size
			result := api.ObjectSyncHeadResult{
				ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: tag, SizeBytes: &observedSize,
			}
			if purgePending.Load() && target.Key == "object-0010" {
				result.Status, result.ETag, result.SizeBytes = api.ObjectSyncHeadMissing, "", nil
			}
			response.Entries = append(response.Entries, result)
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()
	out, stderr := captureBucketSyncPullCLI(t, server.URL)
	filename := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
		t.Fatal(err)
	}
	_, digest, err := readSavedBucketSyncPlan(filename)
	if err != nil {
		t.Fatal(err)
	}
	dir := bucketSyncCheckpointDirectory(os.Getenv("XDG_STATE_HOME"), digest)
	args := []string{"bucket", "sync", "preflight", filename, "--resume"}
	if code := run(args); code != 1 || !strings.Contains(stderr.String(), "no checkpoint for this saved plan") {
		t.Fatalf("expected missing checkpoint error, exit %d. stdout %s, stderr %s", code, out, stderr)
	}
	if batches.Load() != 0 {
		t.Fatal("preflight contacted the API without a resume checkpoint")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("preflight touched the checkpoint directory (%v)", err)
	}
	args = append(args, "--json")

	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	runPath := filepath.Join(dir, "run.json")
	if err := writeBucketSyncCheckpoint(runPath, bucketSyncCheckpoint{Version: bucketSyncCheckpointVersion, PlanSHA256: digest}); err != nil {
		t.Fatal(err)
	}
	body := []byte("old")
	hash := sha256.Sum256(body)
	checksum := hex.EncodeToString(hash[:])
	writeEntry := func(index int, saved bucketSyncEntryCheckpoint) {
		t.Helper()
		data, err := json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bucketSyncEntryCheckpointPath(dir, index), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i, entry := range plan.Entries {
		if i%10 == 0 {
			continue
		}
		if err := os.WriteFile(filepath.Join(plan.Directory, entry.Path), body, 0600); err != nil {
			t.Fatal(err)
		}
		writeEntry(i, bucketSyncEntryCheckpoint{
			Result:     bucketSyncApplyResult{Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "completed", ETag: tag, Version: entry.Remote.VersionID},
			PullSHA256: checksum, PullStage: bucketSyncPullStagePrefix + uuid.NewString(),
		})
	}

	check := func(wantCode int, problems map[int]string) {
		t.Helper()
		before := batches.Load()
		out.Reset()
		stderr.Reset()
		if code := run(args); code != wantCode {
			t.Fatalf("unexpected preflight exit %d, want %d. stderr %s", code, wantCode, stderr)
		}
		var report bucketSyncPreflightReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready != (wantCode == 0) || len(report.Entries) != count {
			t.Fatalf("unexpected report with %d entries, ready %t (%v)", len(report.Entries), report.Ready, err)
		}
		for index, row := range report.Entries {
			i := index + 1
			want := problems[i]
			if want == "" {
				want = "already_restored"
				if i%10 == 0 {
					want = "ready"
				}
			}
			if row.Status != want || row.Key != plan.Entries[i].Key {
				t.Errorf("unexpected result at %d %+v, expected %s", i, row, want)
			}
		}
		if got := batches.Load() - before; got != 2 {
			t.Errorf("preflight made %d batch requests, expected 2", got)
		}
	}
	check(0, nil)

	if err := os.WriteFile(filepath.Join(plan.Directory, plan.Entries[1].Path), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(plan.Directory, plan.Entries[2].Path)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bucketSyncEntryCheckpointPath(dir, 3), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := plan.Entries[4]
	writeEntry(4, bucketSyncEntryCheckpoint{Result: bucketSyncApplyResult{
		Key: entry.Key, Path: entry.Path, Action: entry.Action, Status: "conflict", Detail: "destination conflict", Version: entry.Remote.VersionID,
	}})
	purgePending.Store(true)
	before, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatal(err)
	}
	check(1, map[int]string{1: "local_changed", 2: "local_missing", 3: "checkpoint_unreadable", 4: "conflict", 10: "missing"})
	after, err := os.ReadFile(runPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("preflight modified the run checkpoint (%v)", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 901 {
		t.Fatalf("preflight changed the checkpoint directory, %d entries (%v)", len(files), err)
	}
}
