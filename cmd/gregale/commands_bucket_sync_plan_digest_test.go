package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncApplyGuardsReviewedPlanDigest(t *testing.T) {
	const etag, key = `"reviewed"`, "file.txt"
	size := int64(3)
	bucket := uuid.NewString()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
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
	destination := filepath.Join(t.TempDir(), "missing", "restore")
	plan := bucketSyncPlan{
		App: "demo", Bucket: bucket, Direction: "pull", Directory: destination,
		Entries: []bucketSyncEntry{{
			Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{SizeBytes: size, ETag: etag},
		}},
	}
	planPath := filepath.Join(t.TempDir(), "restore.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, planPath, &plan); err != nil {
		t.Fatal(err)
	}
	reviewedBytes, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf("%x", sha256.Sum256(reviewedBytes))
	preflight := []string{"bucket", "sync", "preflight", planPath}
	if code := run(append(preflight, "--json")); code != 0 {
		t.Fatalf("preflight exited %d. stdout %s, stderr %s", code, out, stderr)
	}
	var report bucketSyncPreflightReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Ready || report.PlanSHA256 != expected {
		t.Fatalf("preflight did not identify the reviewed file %s (%v)", out, err)
	}
	out.Reset()
	if code := run(preflight); code != 0 || !strings.Contains(out.String(), "Plan SHA-256 "+expected) {
		t.Fatalf("preflight text exited %d. stdout %s, stderr %s", code, out, stderr)
	}
	reject := func(digest, detail string) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		before := requests.Load()
		code := run([]string{"bucket", "sync", "apply", planPath, "--confirm", "--plan-sha256", digest})
		if code != 1 || !strings.Contains(stderr.String(), detail) {
			t.Fatalf("expected apply to reject the digest, exit %d. stdout %s, stderr %s", code, out, stderr)
		}
		if requests.Load() != before {
			t.Fatal("rejected apply contacted the API")
		}
		for _, path := range []string{filepath.Dir(destination), filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("rejected apply touched %q (%v)", path, err)
			}
		}
	}
	reject("", "--plan-sha256 requires 64 lowercase hexadecimal characters")
	reject(strings.Repeat("G", 64), "--plan-sha256 requires 64 lowercase hexadecimal characters")

	if err := os.WriteFile(planPath, append(reviewedBytes, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	reject(report.PlanSHA256, "differs from reviewed SHA-256")

	plan.Entries[0].Remote.ETag = `"replacement"`
	replacement := filepath.Join(filepath.Dir(planPath), "replacement.json")
	if err := saveBucketSyncPlan(t.Context(), server.URL, replacement, &plan); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, planPath); err != nil {
		t.Fatal(err)
	}
	reject(report.PlanSHA256, "differs from reviewed SHA-256")
}
