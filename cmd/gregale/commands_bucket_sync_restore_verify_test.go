package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncVerifyDetectsRestoreDriftOffline(t *testing.T) {
	const etag = `"reviewed"`
	bucket := uuid.NewString()
	bucketPath := "/v1/apps/demo/buckets/" + bucket
	objects := map[string]string{"changed": "old", "nested/removed": "gone", "intact": ""}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		enc := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			page := api.BucketObjectPage{Items: []api.BucketObject{}}
			for key, data := range objects {
				page.Items = append(page.Items, api.BucketObject{Key: key, ETag: etag, SizeBytes: int64(len(data))})
			}
			_ = enc.Encode(page)
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var request api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			if _, exists := objects[request.Key]; err != nil || !exists || !request.ValidSignedChecksumRead() || request.IfMatch != etag {
				t.Errorf("unexpected signing request %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = enc.Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read?key=" + url.QueryEscape(request.Key), Method: http.MethodGet,
				Headers: map[string]string{"If-Match": etag}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/read":
			body, exists := objects[r.URL.Query().Get("key")]
			if !exists || r.Header.Get("If-Match") != etag {
				t.Error("unexpected data request", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, body)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	destination := filepath.Join(t.TempDir(), "restore")
	filename := filepath.Join(t.TempDir(), "pull.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull", "--out", filename, "--json"}); code != 0 {
		t.Fatalf("plan exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	verify := func(planPath, directory string, statuses map[string]string, wantCode int, flags ...string) {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		before := requests.Load()
		args := append([]string{"bucket", "sync", "verify", planPath, "--json"}, flags...)
		if code := run(args); code != wantCode {
			t.Fatalf("verify exited %d, want %d. stdout %s, stderr %s", code, wantCode, stdout, stderr)
		}
		if requests.Load() != before {
			t.Fatal("verification contacted the API")
		}
		var report bucketSyncRestoreVerification
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Entries) != len(statuses) ||
			report.Bucket != bucket || report.Directory != directory || report.Verified != (wantCode == 0) {
			t.Fatalf("invalid verification report %s (%v)", stdout, err)
		}
		for _, entry := range report.Entries {
			if entry.Status != statuses[entry.Path] || entry.Key != entry.Path {
				t.Errorf("unexpected verification result %+v", entry)
			}
		}
	}
	verify(filename, destination, map[string]string{"changed": "not_restored", "nested/removed": "not_restored", "intact": "not_restored"}, 1)
	for _, name := range []string{destination, filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("verification created %s (%v)", name, err)
		}
	}
	stdout.Reset()
	if code := run([]string{"bucket", "sync", "apply", filename, "--confirm", "--json"}); code != 0 {
		t.Fatalf("apply exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	_, digest, err := readSavedBucketSyncPlan(filename)
	if err != nil {
		t.Fatal(err)
	}
	runPath := filepath.Join(bucketSyncCheckpointDirectory(os.Getenv("XDG_STATE_HOME"), digest), "run.json")
	before, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("GREGALE_TOKEN", "")
	t.Setenv("GREGALE_API_URL", "http://127.0.0.1:1")
	receiptPath := filepath.Join(filepath.Dir(filename), "restore.receipt.json")
	verified := map[string]string{"changed": "verified", "nested/removed": "verified", "intact": "verified"}
	drifted := map[string]string{"changed": "changed", "nested/removed": "missing", "intact": "verified"}
	verify(filename, destination, verified, 0, "--export-receipt", receiptPath)
	bundle := t.TempDir()
	if err := os.CopyFS(bundle, os.DirFS(filepath.Dir(filename))); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(bundle, "copied-restore")
	if err := os.CopyFS(moved, os.DirFS(destination)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(destination, "changed"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(destination, "nested", "removed")); err != nil {
		t.Fatal(err)
	}
	failedExport := filepath.Join(filepath.Dir(filename), "drifted.receipt.json")
	verify(filename, destination, drifted, 1, "--export-receipt", failedExport)
	if _, err := os.Lstat(failedExport); !os.IsNotExist(err) {
		t.Fatalf("verification exported a receipt for a changed restore (%v)", err)
	}
	after, err := os.ReadFile(runPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("verification changed its run checkpoint (%v)", err)
	}

	state := filepath.Join(t.TempDir(), "new-machine-state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Chdir(bundle)
	copiedPlan, copiedReceipt := filepath.Base(filename), filepath.Base(receiptPath)
	flags := []string{"--receipt", copiedReceipt, "--directory", "copied-restore"}
	verify(copiedPlan, moved, verified, 0, flags...)
	if err := os.WriteFile(filepath.Join(moved, "changed"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(moved, "nested", "removed")); err != nil {
		t.Fatal(err)
	}
	verify(copiedPlan, moved, drifted, 1, flags...)
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Fatalf("verification created CLI state (%v)", err)
	}
	body, err := os.ReadFile(copiedPlan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copiedPlan, append(body, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run(append([]string{"bucket", "sync", "verify", copiedPlan}, flags...)); code != 1 ||
		!strings.Contains(stderr.String(), "does not match the saved plan SHA-256") {
		t.Fatalf("verification accepted a different plan. Exit %d, stderr %s", code, stderr)
	}
}
