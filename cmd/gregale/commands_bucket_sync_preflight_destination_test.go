package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncPreflightChecksDestination(t *testing.T) {
	const size, tag = int64(3), `"planned"`
	keys := []string{"blocked-parent/file", "missing-parent/file", "occupied", "linked-parent/file", "linked-target"}
	bucket := uuid.NewString()
	checked := make(chan []string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets" {
			writeBucketSyncVerifiedCatalog(w, bucket)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/buckets/"+bucket+"/objects/sync-head" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var request api.ObjectSyncHeadBatchRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		targets := make([]string, 0, len(request.Entries))
		result := api.ObjectSyncHeadBatch{}
		for _, target := range request.Entries {
			targets = append(targets, target.Key)
			observedSize := size
			result.Entries = append(result.Entries, api.ObjectSyncHeadResult{
				ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: tag, SizeBytes: &observedSize,
			})
		}
		select {
		case checked <- targets:
		default:
			t.Error("unexpected extra metadata request")
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()

	out, stderr := captureBucketSyncPullCLI(t, server.URL)
	destination := filepath.Join(t.TempDir(), "restore")
	plan := bucketSyncPlan{App: "demo", Bucket: bucket, Direction: "pull", Directory: destination}
	for _, key := range keys {
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: tag, SizeBytes: size},
		})
	}
	filename := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
		t.Fatal(err)
	}
	args := []string{"bucket", "sync", "preflight", filename, "--json"}
	check := func(wantCode int, wantKeys, wantStatuses []string, flags ...string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if code := run(append(slices.Clone(args), flags...)); code != wantCode {
			t.Fatalf("preflight exit %d, expected %d. stdout %s, stderr %s", code, wantCode, out, stderr)
		}
		select {
		case got := <-checked:
			if !slices.Equal(got, wantKeys) {
				t.Errorf("checked revisions %v, expected %v", got, wantKeys)
			}
		default:
			t.Fatal("preflight made no metadata request")
		}
		if len(checked) != 0 {
			t.Fatal("unexpected extra metadata requests")
		}
		var report bucketSyncPreflightReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready != (wantCode == 0) || len(report.Entries) != len(keys) {
			t.Fatalf("unexpected report %s (%v)", out, err)
		}
		for i, row := range report.Entries {
			if row.Key != keys[i] || row.Status != wantStatuses[i] {
				t.Errorf("unexpected entry %d %+v", i, row)
			}
			if row.Status == "local_conflict" && (row.Detail == "" || row.Observed != nil) {
				t.Errorf("local blocker carries unexpected metadata %+v", row)
			}
		}
	}
	ready := []string{"ready", "ready", "ready", "ready", "ready"}
	check(0, keys, ready, "--check-destination")
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		t.Fatalf("preflight touched the missing restore directory (%v)", err)
	}
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"blocked-parent", "occupied"} {
		if err := os.WriteFile(filepath.Join(destination, path), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(destination, "linked-parent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(destination, "occupied"), filepath.Join(destination, "linked-target")); err != nil {
		t.Fatal(err)
	}
	check(1, []string{"missing-parent/file"}, []string{"local_conflict", "ready", "local_conflict", "local_conflict", "local_conflict"}, "--check-destination")
	check(0, keys, ready)
	for _, path := range []string{filepath.Join(destination, "missing-parent"), filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("preflight touched %q (%v)", path, err)
		}
	}
}

func TestBucketSyncPreflightRejectsNonWritableRestorePaths(t *testing.T) {
	if (runtime.GOOS != "darwin" && runtime.GOOS != "linux") || os.Geteuid() == 0 {
		t.Skip("requires Unix directory permissions enforced for the caller")
	}
	for _, tc := range []struct {
		name, directory, key string
	}{
		{name: "existing parent", directory: ".", key: "object"},
		{name: "missing nested parent", directory: ".", key: "nested/object"},
		{name: "missing restore root", directory: "restore", key: "object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ancestor := t.TempDir()
			if err := os.Chmod(ancestor, 0500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(ancestor, 0700); err != nil {
					t.Error(err)
				}
			})
			remote := bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 128}
			plan := bucketSyncPlan{Direction: "pull", Directory: filepath.Join(ancestor, tc.directory), Entries: []bucketSyncEntry{
				{Key: tc.key, Path: tc.key, Action: "would_download", Remote: &remote},
			}}
			for _, opts := range []bucketSyncPreflightOptions{
				{checkDestination: true},
				{spaceProbe: func(*os.Root) (bucketSyncFilesystemSample, error) {
					t.Error("preflight tried to budget a blocked download")
					return bucketSyncFilesystemSample{device: 1, pool: 1, available: 1 << 20}, nil
				}},
			} {
				metadata := &bucketSyncSpaceTestClient{objects: map[string]bucketSyncRemoteObject{tc.key: remote}}
				report, err := preflightBucketSync(t.Context(), metadata, plan, opts)
				if err != nil || report.Ready || len(report.Entries) != 1 ||
					report.Entries[0].Status != "local_conflict" || len(metadata.checked) != 0 {
					t.Fatalf("expected a local conflict before any remote checks: %+v (%v)", report, err)
				}
			}
			if entries, err := os.ReadDir(ancestor); err != nil || len(entries) != 0 {
				t.Fatalf("preflight changed the restore directory: %v (%v)", entries, err)
			}
		})
	}
}
