package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketBackupResumeAndRestoreWithoutSource(t *testing.T) {
	t.Run("current objects", func(t *testing.T) { testBucketBackupJourney(t, false, false) })
	t.Run("retained versions", func(t *testing.T) { testBucketBackupJourney(t, true, false) })
	t.Run("versioned backup destination", func(t *testing.T) { testBucketBackupJourney(t, false, true) })
}

func testBucketBackupJourney(t *testing.T, historical, versioned bool) {
	t.Helper()
	const etag = `"source-etag"`
	const first, second = "docs/a/first", "docs/second"
	const originalType = "application/vnd.gregale.original"
	bucket := uuid.NewString()
	var version string
	var asOf time.Time
	format := 3
	if historical {
		version, asOf, format = uuid.NewString(), time.Now().UTC().Add(-time.Hour), 5
	}
	var failSecond atomic.Bool
	failSecond.Store(true)
	var firstReads atomic.Int32
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/objects/sync-head":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such API route"))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
			var req api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&req)
			if err != nil || req.Method != http.MethodGet && req.Method != http.MethodHead ||
				(req.Key != first && req.Key != second) || req.VersionID != version {
				t.Errorf("unexpected source signing request %+v (%v)", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headers := map[string]string{}
			if version == "" && req.Method == http.MethodGet {
				if req.IfMatch != etag || req.ChecksumMode != "ENABLED" {
					t.Errorf("unbound current-object read: %+v", req)
				}
				headers["If-Match"] = req.IfMatch
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: req.Method, URL: "http://" + r.Host + "/payload?key=" + url.QueryEscape(req.Key),
				Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodHead && r.URL.Path == "/payload":
			w.Header().Set("ETag", etag)
			if version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			if r.URL.Query().Get("key") == first {
				contentType := originalType
				if !failSecond.Load() {
					contentType = "text/plain"
				}
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("Content-Length", "6")
			} else {
				w.Header().Set("Content-Length", "0")
			}
		case r.Method == http.MethodGet && r.URL.Path == "/payload":
			if r.Header.Get("Authorization") != "" || version == "" && r.Header.Get("If-Match") != etag {
				t.Error("unexpected source capability headers")
			}
			key := r.URL.Query().Get("key")
			if key == second && failSecond.Load() {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			w.Header().Set("ETag", etag)
			if version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			if key == first {
				firstReads.Add(1)
				_, _ = io.WriteString(w, "backup")
			}
		default:
			t.Error("unexpected source request", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(source.Close)
	target, objects := serveBucketBackupTestStoreMode(t, versioned)
	oldTransport := http.DefaultTransport
	http.DefaultTransport = target.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("GREGALE_API_URL", source.URL)
	t.Setenv("GREGALE_TOKEN", "gregale-test-token")
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", "backup-test-key")
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", "backup-test-secret")
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", "")

	tmp := t.TempDir()
	planDir, planPath, state := filepath.Join(tmp, "unused-plan-dir"), filepath.Join(tmp, "plan.json"), filepath.Join(tmp, "state")
	plan := map[string]any{
		"version": format, "app": "demo", "bucket_id": bucket, "prefix": "docs/", "direction": "pull",
		"api_base": source.URL, "directory": planDir,
		"entries": []map[string]any{
			{"key": first, "action": "already_present", "path": "a/first",
				"remote": map[string]any{"etag": etag, "size_bytes": 6, "version_id": version, "last_modified": asOf}},
			{"key": second, "action": "would_download", "path": "second",
				"remote": map[string]any{"etag": etag, "size_bytes": 0, "version_id": version, "last_modified": asOf}},
		},
	}
	if historical {
		plan["as_of"] = asOf
	}
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	targetArgs := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	create := append([]string{"bucket", "backup", "create", planPath, "--state", state}, targetArgs...)
	if versioned {
		create = append(create, "--versioned")
	}
	if code, _, stderr := runCLI(t, create...); code == 0 || !strings.Contains(stderr, "remote object changed") || objects.count() != 1 {
		t.Fatalf("changed source published a manifest or lost the first object: %d (%d writes) %s", code, objects.count(), stderr)
	}
	failSecond.Store(false)
	mismatched := append(slices.Clone(create), "--resume")
	mismatched[slices.Index(mismatched, "--destination")+1] = "different-backups"
	if code, _, stderr := runCLI(t, mismatched...); code == 0 || !strings.Contains(stderr, "different plan or destination") {
		t.Fatalf("resume with a different destination: %d %s", code, stderr)
	}
	code, stdout, stderr := runCLI(t, append(slices.Clone(create), "--resume", "--json")...)
	var receipt struct {
		ID              string `json:"backup_id"`
		SHA             string `json:"manifest_sha256"`
		Count           int    `json:"object_count"`
		ManifestVersion string `json:"manifest_version_id"`
	}
	err = json.Unmarshal([]byte(stdout), &receipt)
	if code != 0 || err != nil || receipt.Count != 2 || versioned != (receipt.ManifestVersion != "") || firstReads.Load() != 1 || objects.count() != 3 {
		t.Fatalf("could not resume the verified backup: %d %+v %v (%d reads, %d writes) %s",
			code, receipt, err, firstReads.Load(), objects.count(), stderr)
	}

	var manifest struct {
		Objects []struct {
			Key         string `json:"key"`
			ContentType string `json:"content_type"`
		} `json:"objects"`
	}
	objects.mu.Lock()
	rawManifest := objects.data["/backups/gregale-backups/"+receipt.ID+"/manifest.json"]
	objects.mu.Unlock()
	if err := json.Unmarshal(rawManifest, &manifest); err != nil || len(manifest.Objects) != 2 ||
		manifest.Objects[0].Key != first || manifest.Objects[0].ContentType != originalType {
		t.Fatalf("resumed backup did not keep the first object's captured Content-Type: %+v (%v)", manifest, err)
	}
	source.Close()
	t.Setenv("GREGALE_TOKEN", "")
	restoreDir := filepath.Join(tmp, "restored")
	restore := append([]string{"bucket", "backup", "restore", receipt.ID, restoreDir}, targetArgs...)
	if code, _, _ := runCLI(t, append(restore, "--manifest-sha256", strings.Repeat("0", 64))...); code == 0 {
		t.Fatal("restore accepted a different manifest digest")
	}
	if _, err := os.Stat(restoreDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untrusted manifest caused local writes: %v", err)
	}
	hash := sha256.Sum256([]byte(first))
	firstBackupPath := "/backups/gregale-backups/" + receipt.ID + "/objects/" + hex.EncodeToString(hash[:])
	objects.set(firstBackupPath, []byte("damage"))
	restore = append(restore, "--manifest-sha256", receipt.SHA)
	if versioned {
		secondHash := sha256.Sum256([]byte(second))
		objects.hide("/backups/gregale-backups/" + receipt.ID + "/objects/" + hex.EncodeToString(secondHash[:]))
		objects.hide("/backups/gregale-backups/" + receipt.ID + "/manifest.json")
		if code, _, _ := runCLI(t, restore...); code == 0 {
			t.Fatal("restore without the pinned manifest ID read through a delete marker")
		}
		restore = append(restore, "--manifest-version-id", receipt.ManifestVersion)
	} else {
		if code, _, _ := runCLI(t, restore...); code == 0 {
			t.Fatal("restore accepted corrupt same-size bytes")
		}
		if _, err := os.Stat(filepath.Join(restoreDir, "a", "first")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("corrupt file was published: %v", err)
		}
		objects.set(firstBackupPath, []byte("backup"))
	}
	for range 2 {
		if code, _, stderr := runCLI(t, restore...); code != 0 {
			t.Fatalf("could not restore using only the backup: %d %s", code, stderr)
		}
	}
	for relative, want := range map[string]string{"a/first": "backup", "second": ""} {
		data, err := os.ReadFile(filepath.Join(restoreDir, relative))
		if err != nil || string(data) != want {
			t.Fatalf("restored %s = %q, %v", relative, data, err)
		}
	}
	local := filepath.Join(restoreDir, "second")
	if err := os.WriteFile(local, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := runCLI(t, restore...); code == 0 {
		t.Fatal("restore replaced a locally edited file")
	}
	if data, err := os.ReadFile(local); err != nil || string(data) != "local" {
		t.Fatalf("locally edited file changed: %q, %v", data, err)
	}
	if versioned {
		objects.mu.Lock()
		delete(objects.versions, firstBackupPath)
		objects.mu.Unlock()
		objects.set(firstBackupPath, []byte("backup"))
		missing := slices.Clone(restore)
		missing[4] = filepath.Join(tmp, "missing-version")
		if code, _, stderr := runCLI(t, missing...); code == 0 || !strings.Contains(stderr, "backup object is missing") {
			t.Fatalf("a matching current copy stood in for an exact missing version: %d %s", code, stderr)
		}
	}
}

type bucketBackupTestObjects struct {
	mu             sync.Mutex
	data           map[string][]byte
	currentVersion map[string]string
	versions       map[string]map[string][]byte
}

func (o *bucketBackupTestObjects) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.data)
}

func (o *bucketBackupTestObjects) set(key string, data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.put(key, data)
}

func (o *bucketBackupTestObjects) put(key string, data []byte) string {
	o.data[key] = data
	if o.versions == nil {
		return ""
	}
	version := "+/" + uuid.NewString() + "="
	if o.versions[key] == nil {
		o.versions[key] = make(map[string][]byte)
	}
	o.currentVersion[key], o.versions[key][version] = version, data
	return version
}

func (o *bucketBackupTestObjects) hide(key string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.data, key)
	delete(o.currentVersion, key)
}

func serveBucketBackupTestStore(t *testing.T) (*httptest.Server, *bucketBackupTestObjects) {
	t.Helper()
	return serveBucketBackupTestStoreMode(t, false)
}

func serveBucketBackupTestStoreMode(t *testing.T, versioned bool) (*httptest.Server, *bucketBackupTestObjects) {
	t.Helper()
	objects := &bucketBackupTestObjects{data: make(map[string][]byte)}
	if versioned {
		objects.currentVersion = make(map[string]string)
		objects.versions = make(map[string]map[string][]byte)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/backups" && r.URL.Query().Has("versioning") {
			if versioned {
				_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
			} else {
				_, _ = io.WriteString(w, "<VersioningConfiguration/>")
			}
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/backups/gregale-backups/") ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=backup-test-key/") {
			t.Error("unexpected backup endpoint path or credentials")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		objects.mu.Lock()
		defer objects.mu.Unlock()
		existing, found := objects.data[r.URL.Path]
		switch r.Method {
		case http.MethodGet:
			version := objects.currentVersion[r.URL.Path]
			if want := r.URL.Query().Get("versionId"); want != "" {
				existing, found = objects.versions[r.URL.Path][want]
				version = want
				if !found {
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, "<Error><Code>NoSuchVersion</Code></Error>")
					return
				}
			}
			if !found {
				if len(objects.versions[r.URL.Path]) != 0 {
					w.Header().Set("X-Amz-Delete-Marker", "true")
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			if version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			w.Header().Set("ETag", bucketBackupTestETag(existing))
			_, _ = w.Write(existing)
		case http.MethodPut:
			ifMatch := r.Header.Get("If-Match")
			if ifMatch == "" && r.Header.Get("If-None-Match") != "*" ||
				ifMatch != "" && !strings.HasSuffix(r.URL.Path, "/latest.json") && !strings.HasSuffix(r.URL.Path, "/guard.json") &&
					!strings.HasSuffix(r.URL.Path, "/snapshot.json") {
				t.Error("backup destination write lacks the correct precondition")
			}
			if (ifMatch == "" && found) || (ifMatch != "" && (!found || ifMatch != bucketBackupTestETag(existing))) {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if version := objects.put(r.URL.Path, data); version != "" {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			if len(objects.data) == 1 {
				// Commit the bytes, then lose the acknowledgement.
				w.WriteHeader(http.StatusInternalServerError)
			}
		default:
			t.Errorf("unexpected backup method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return server, objects
}

func bucketBackupTestETag(data []byte) string {
	digest := sha256.Sum256(data)
	return `"` + hex.EncodeToString(digest[:]) + `"`
}
