package main_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketBackupIncrementalRestoresWithoutPreviousManifests(t *testing.T) {
	t.Run("unversioned", func(t *testing.T) { testBucketBackupIncremental(t, false) })
	t.Run("versioned", func(t *testing.T) { testBucketBackupIncremental(t, true) })
}

func testBucketBackupIncremental(t *testing.T, versioned bool) {
	t.Helper()
	const stable, changed, unproved = "docs/stable", "docs/changed", "docs/unproved"
	const etag = `"provider-tag"`
	bucket := uuid.NewString()
	var generation atomic.Int32
	generation.Store(1)
	objects := map[string]*atomic.Int32{stable: {}, changed: {}, unproved: {}}
	content := func(key string) string {
		switch key {
		case stable:
			return "same"
		case changed:
			if generation.Load() > 1 {
				return "new!"
			}
			return "old!"
		case unproved:
			return "kept"
		default:
			return ""
		}
	}
	base := "/v1/apps/demo/buckets/" + bucket
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("key")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects":
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: []api.BucketObject{
				{Key: stable, SizeBytes: 4, ETag: etag}, {Key: changed, SizeBytes: 4, ETag: etag},
				{Key: unproved, SizeBytes: 4, ETag: etag},
			}})
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects/checksum":
			if r.Header.Get("If-Match") != etag || content(key) == "" {
				t.Error("checksum check did not bind the selected current object", key)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			proof := api.ObjectSyncChecksum{ETag: etag, SizeBytes: 4}
			if key != unproved || generation.Load() > 2 {
				digest := sha256.Sum256([]byte(content(key)))
				proof.SHA256 = base64.StdEncoding.EncodeToString(digest[:])
			}
			_ = json.NewEncoder(w).Encode(proof)
		case r.Method == http.MethodPost && r.URL.Path == base+"/objects/sync-head":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such API route"))
		case r.Method == http.MethodPost && r.URL.Path == base+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || content(req.Key) == "" ||
				!(req.Method == http.MethodHead && req.IfMatch == "" || req.Method == http.MethodGet && req.IfMatch == etag) {
				t.Errorf("unexpected signed read: %+v (%v)", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headers := map[string]string{}
			if req.Method == http.MethodGet {
				headers["If-Match"] = etag
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: req.Method, URL: "http://" + r.Host + "/payload?key=" + url.QueryEscape(req.Key),
				Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodHead && r.URL.Path == "/payload" && content(key) != "":
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", strconv.Itoa(len(content(key))))
			w.Header().Set("Content-Type", "application/octet-stream")
		case r.Method == http.MethodGet && r.URL.Path == "/payload":
			if r.Header.Get("If-Match") != etag || objects[key] == nil {
				t.Error("unexpected source byte read", key)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[key].Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, content(key))
		default:
			t.Errorf("unexpected source request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(source.Close)
	target, saved := serveBucketBackupTestStoreMode(t, versioned)
	oldTransport := http.DefaultTransport
	http.DefaultTransport = target.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("GREGALE_API_URL", source.URL)
	t.Setenv("GREGALE_TOKEN", "gregale-test-token")
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", "backup-test-key")
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", "backup-test-secret")
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", "")

	targetArgs := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	run := append([]string{"bucket", "backup", "run", "nightly-docs", "demo", bucket, "--prefix", "docs/"}, targetArgs...)
	t.Setenv("GREGALE_RUN_ID", uuid.NewString())
	if versioned {
		code, _, stderr := runCLI(t, run...)
		writes := saved.count()
		if code == 0 || !strings.Contains(stderr, "without versioning") || writes != 0 {
			t.Fatalf("an unpinned scheduled run must reject a versioned destination before writing: %d %s (%d objects)", code, stderr, writes)
		}
		run = append(run, "--versioned")
	}
	first := testBucketBackupRunResult(t, run)
	if first.Objects != 3 || versioned != (first.ManifestVersion != "") {
		t.Fatalf("expected three objects in the full base backup: %+v", first)
	}
	abandon := func(id string) (int, string, string) {
		return runCLI(t, append([]string{"bucket", "backup", "abandon", "nightly-docs",
			"--run-id", id, "--confirm"}, targetArgs...)...)
	}
	if code, _, stderr := abandon(os.Getenv("GREGALE_RUN_ID")); code == 0 || !strings.Contains(stderr, "verified backup run") {
		t.Fatalf("abandon must reject verified runs: %d %s", code, stderr)
	}
	failed := uuid.NewString()
	policyPath := "/backups/gregale-backups/policies/nightly-docs/"
	saved.set(policyPath+"runs/"+failed+"/snapshot.json", []byte(fmt.Sprintf(
		`{"policy":{"version":1,"source_api":%q,"source_app":"demo","source_bucket_id":%q,"source_prefix":"docs/"},"captured_at":%q,"objects":[]}`,
		source.URL, bucket, time.Now().UTC().Format(time.RFC3339Nano))))
	for range 2 {
		if code, _, stderr := abandon(failed); code != 0 {
			t.Fatalf("could not idempotently abandon unfinished run: %d %s", code, stderr)
		}
	}
	t.Setenv("GREGALE_RUN_ID", failed)
	if code, _, stderr := runCLI(t, run...); code == 0 || !strings.Contains(stderr, "has been abandoned") {
		t.Fatalf("the abandoned run resumed: %d %s", code, stderr)
	}

	if versioned {
		saved.hide("/backups/gregale-backups/" + first.ID + "/manifest.json")
		hash := sha256.Sum256([]byte(stable))
		saved.set("/backups/gregale-backups/"+first.ID+"/objects/"+hex.EncodeToString(hash[:]), []byte("gone"))
	}
	generation.Store(2)
	incremental := append(slices.Clone(run), "--incremental")
	t.Setenv("GREGALE_RUN_ID", uuid.NewString())
	second := runIncrementalBackupFixture(t, incremental, 8, 4)
	if objects[stable].Load() != 1 || objects[changed].Load() != 2 || objects[unproved].Load() != 2 {
		t.Fatalf("unexpected source transfers after checksum comparison: %d, %d, %d",
			objects[stable].Load(), objects[changed].Load(), objects[unproved].Load())
	}

	// The second manifest still points to the first backup's stable blob.
	// Remove that older manifest, and remove a different reused candidate
	// to ensure an unavailable payload falls back to a current-source copy.
	changedHash := sha256.Sum256([]byte(changed))
	saved.hide("/backups/gregale-backups/" + first.ID + "/manifest.json")
	changedPath := "/backups/gregale-backups/" + second.ID + "/objects/" + hex.EncodeToString(changedHash[:])
	saved.hide(changedPath)
	saved.mu.Lock()
	delete(saved.versions, changedPath)
	saved.mu.Unlock()

	generation.Store(3)
	t.Setenv("GREGALE_RUN_ID", uuid.NewString())
	third := runIncrementalBackupFixture(t, incremental, 4, 8)
	if objects[stable].Load() != 1 || objects[changed].Load() != 3 || objects[unproved].Load() != 2 {
		t.Fatalf("missing destination blob did not trigger exactly one copy: %d, %d, %d",
			objects[stable].Load(), objects[changed].Load(), objects[unproved].Load())
	}
	saved.hide("/backups/gregale-backups/" + second.ID + "/manifest.json")
	if versioned {
		saved.hide("/backups/gregale-backups/" + third.ID + "/manifest.json")
		hash := sha256.Sum256([]byte(unproved))
		saved.hide("/backups/gregale-backups/" + second.ID + "/objects/" + hex.EncodeToString(hash[:]))
	}
	source.Close()
	t.Setenv("GREGALE_TOKEN", "")
	status := append([]string{"bucket", "backup", "status", "nightly-docs", "--max-age", "24h", "--json"}, targetArgs...)
	if code, stdout, stderr := runCLI(t, status...); code != 0 || !json.Valid([]byte(stdout)) {
		t.Fatalf("latest incremental manifest failed freshness validation: %d %s %s", code, stdout, stderr)
	}

	for _, check := range []string{"verify", "restore-drill"} {
		args := append([]string{"bucket", "backup", check, "nightly-docs", "--json"}, targetArgs...)
		if code, stdout, stderr := runCLI(t, args...); code != 0 || !json.Valid([]byte(stdout)) {
			t.Fatalf("%s failed on retained payloads: %d %s %s", check, code, stdout, stderr)
		}
	}
	directory := t.TempDir()
	restore := append([]string{"bucket", "backup", "restore", third.ID, directory, "--manifest-sha256", third.SHA256}, targetArgs...)
	if versioned {
		restore = append(restore, "--manifest-version-id", third.ManifestVersion)
	}
	if code, _, stderr := runCLI(t, restore...); code != 0 {
		t.Fatalf("restore depended on an earlier manifest or on the source: %d %s", code, stderr)
	}
	for name, want := range map[string]string{"stable": "same", "changed": "new!", "unproved": "kept"} {
		got, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil || string(got) != want {
			t.Fatalf("restore %s = %q (%v), want %q", name, got, err, want)
		}
	}
}

func runIncrementalBackupFixture(t *testing.T, args []string, copied, reused int64) bucketBackupTestRunReceipt {
	t.Helper()
	code, stdout, stderr := runCLI(t, append(slices.Clone(args), "--json")...)
	var receipt struct {
		bucketBackupTestRunReceipt
		Transfer struct {
			CopiedBytes int64 `json:"copied_bytes"`
			ReusedBytes int64 `json:"reused_bytes"`
		} `json:"transfer"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil || code != 0 || receipt.Objects != 3 ||
		receipt.ID == "" || receipt.Transfer.CopiedBytes != copied || receipt.Transfer.ReusedBytes != reused {
		t.Fatalf("unexpected incremental backup: %d %s %s (%v), want %d copied and %d reused", code, stdout, stderr, err, copied, reused)
	}
	return receipt.bucketBackupTestRunReceipt
}
