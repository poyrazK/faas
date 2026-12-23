package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type retentionTestManifestEntry struct {
	Key     string
	Body    string
	Payload string
}

type retentionTestReceipt struct {
	ID                string    `json:"backup_id"`
	RunID             string    `json:"run_id"`
	ManifestKey       string    `json:"manifest_key"`
	ManifestSHA256    string    `json:"manifest_sha256"`
	ManifestVersionID string    `json:"manifest_version_id,omitempty"`
	ObjectCount       int       `json:"object_count"`
	CapturedAt        time.Time `json:"captured_at"`
	VerifiedAt        time.Time `json:"verified_at"`
	Transfer          any       `json:"transfer,omitempty"`
}

type retentionTestReport struct {
	Complete    bool `json:"complete"`
	Versioned   bool `json:"versioned"`
	Reclaimable struct {
		Bytes int64 `json:"bytes"`
	} `json:"reclaimable"`
	Protected struct {
		Bytes int64 `json:"bytes"`
	} `json:"protected"`
	Unverified struct {
		Bytes int64 `json:"bytes"`
	} `json:"unverified"`
	Payloads []struct {
		Key       string `json:"key"`
		VersionID string `json:"version_id"`
		State     string `json:"state"`
	} `json:"payloads"`
	Issues []string `json:"issues"`
}

func TestBucketBackupRetentionPreviewProtectsSharedAndResumablePayloads(t *testing.T) {
	data, old, middle, latest := seedBucketBackupRetention(t)
	target := serveBucketBackupRetention(t, data, false)
	configureBucketBackupRetentionTest(t, target)
	preview := []string{"bucket", "backup", "retention-preview", "reports", "--keep-last", "1",
		"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	code, stdout, stderr := runCLI(t, preview...)
	var report retentionTestReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 0 || !report.Complete ||
		report.Reclaimable.Bytes != 5 || report.Protected.Bytes != 10 || report.Unverified.Bytes != 0 {
		t.Fatalf("unexpected complete retention preview: %d %s %s (%v)", code, stdout, stderr, err)
	}
	want := map[string]string{
		retentionTestPayloadKey(old.ID, "docs/old-only"):     "reclaim_candidate",
		retentionTestPayloadKey(old.ID, "docs/shared"):       "protected",
		retentionTestPayloadKey(middle.ID, "docs/pending-a"): "protected",
		retentionTestPayloadKey(middle.ID, "docs/pending-b"): "protected",
	}
	if len(report.Payloads) != len(want) {
		t.Fatalf("preview reported %d payloads, want %d", len(report.Payloads), len(want))
	}
	for _, payload := range report.Payloads {
		if want[payload.Key] != payload.State {
			t.Fatalf("unexpected classification for %s: %s", payload.Key, payload.State)
		}
	}
	// Simulate an operator deleting the previewed payload and the expired
	// manifest in the fake bucket. The real preview issues no write requests.
	data.mu.Lock()
	delete(data.entries, retentionTestPayloadKey(old.ID, "docs/old-only"))
	delete(data.entries, old.ManifestKey)
	data.mu.Unlock()
	recovered := t.TempDir()
	code, stdout, stderr = runCLI(t, "bucket", "backup", "restore", latest.ID, recovered,
		"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--manifest-sha256", latest.ManifestSHA256)
	if code != 0 {
		t.Fatalf("newer backup could not restore after simulated expiration: %d %s %s", code, stdout, stderr)
	}
	got, err := os.ReadFile(filepath.Join(recovered, "shared"))
	if err != nil || string(got) != "kept" {
		t.Fatalf("shared payload restore = %q (%v)", got, err)
	}
}

func TestBucketBackupRetentionPreviewSuppressesUnverifiedEstimates(t *testing.T) {
	for _, scenario := range []string{"missing retained manifest", "truncated inventory"} {
		t.Run(scenario, func(t *testing.T) {
			data, _, _, latest := seedBucketBackupRetention(t)
			if scenario == "missing retained manifest" {
				delete(data.entries, latest.ManifestKey)
			}
			target := serveBucketBackupRetention(t, data, scenario == "truncated inventory")
			configureBucketBackupRetentionTest(t, target)
			code, stdout, stderr := runCLI(t, "bucket", "backup", "retention-preview", "reports", "--keep-last", "1",
				"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json")
			var report retentionTestReport
			if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != 1 || report.Complete ||
				report.Reclaimable.Bytes != 0 || len(report.Issues) == 0 {
				t.Fatalf("incomplete inventory produced an actionable estimate: %d %s %s (%v)", code, stdout, stderr, err)
			}
			if scenario == "missing retained manifest" && report.Unverified.Bytes != 9 {
				t.Fatalf("bytes with an unknown reference should remain unverified: %s", stdout)
			}
		})
	}
}

func configureBucketBackupRetentionTest(t *testing.T, target *httptest.Server) {
	t.Helper()
	old := http.DefaultTransport
	http.DefaultTransport = target.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", "backup-test-key")
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", "backup-test-secret")
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", "")
}

func retentionTestPayloadKey(id, key string) string {
	digest := sha256.Sum256([]byte(key))
	return "gregale-backups/" + id + "/objects/" + hex.EncodeToString(digest[:])
}

type retentionTestObjects struct {
	mu                     sync.Mutex
	entries                map[string][]byte
	allowCleanup           bool
	failDelete             string
	failOutcomePut         string
	failProbeHeadOnce      bool
	ignoreDeleteConditions bool
	runsPerPage            int
	runReceiptReads        int
	payloadReads           int
	beforeRequest          func(*http.Request)
}

func seedBucketBackupRetention(t *testing.T) (*retentionTestObjects, retentionTestReceipt, retentionTestReceipt, retentionTestReceipt) {
	t.Helper()
	return seedBucketBackupRetentionWithExpiredReference(t, false)
}

func seedBucketBackupRetentionWithExpiredReference(t *testing.T, expiredReference bool) (*retentionTestObjects, retentionTestReceipt, retentionTestReceipt, retentionTestReceipt) {
	t.Helper()
	data := &retentionTestObjects{entries: make(map[string][]byte)}
	base := "gregale-backups/policies/reports/"
	policy := map[string]any{
		"version": 1, "source_api": "https://api.gregale.dev", "source_app": "demo",
		"source_bucket_id": uuid.NewString(), "source_prefix": "docs/",
	}
	put := func(key string, value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		data.entries[key] = raw
		return raw
	}
	put(base+"policy.json", policy)
	now := time.Now().UTC()
	backup := func(age time.Duration, objects ...retentionTestManifestEntry) retentionTestReceipt {
		t.Helper()
		runID := uuid.NewString()
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(base+"runs/"+runID)).String()
		version := 1
		entries := make([]map[string]any, 0, len(objects))
		var copied, reused, copiedBytes, reusedBytes int
		for _, object := range objects {
			content := []byte(object.Body)
			digest := sha256.Sum256(content)
			entry := map[string]any{
				"key": object.Key, "sha256": hex.EncodeToString(digest[:]),
				"source": map[string]any{"size_bytes": len(content), "etag": `"source"`},
			}
			if object.Payload == "" {
				data.entries[retentionTestPayloadKey(id, object.Key)] = content
				copied++
				copiedBytes += len(content)
			} else {
				version = 2
				entry["payload_backup_id"] = object.Payload
				reused++
				reusedBytes += len(content)
			}
			entries = append(entries, entry)
		}
		key := "gregale-backups/" + id + "/manifest.json"
		digest := sha256.Sum256(put(key, map[string]any{
			"version": version, "backup_id": id, "source_app": policy["source_app"],
			"source_bucket_id": policy["source_bucket_id"], "source_prefix": policy["source_prefix"],
			"plan_sha256": strings.Repeat("0", 64), "objects": entries,
		}))
		receipt := retentionTestReceipt{
			ID: id, RunID: runID, ManifestKey: key, ManifestSHA256: hex.EncodeToString(digest[:]),
			ObjectCount: len(entries), CapturedAt: now.Add(-age), VerifiedAt: now.Add(-age + time.Second),
		}
		if version == 2 {
			receipt.Transfer = map[string]any{
				"recorded": true, "copied_objects": copied, "reused_objects": reused,
				"copied_bytes": copiedBytes, "reused_bytes": reusedBytes,
			}
		}
		put(base+"runs/"+runID+"/verified.json", receipt)
		return receipt
	}
	old := backup(72*time.Hour, retentionTestManifestEntry{Key: "docs/shared", Body: "kept"}, retentionTestManifestEntry{Key: "docs/old-only", Body: "stale"})
	if expiredReference {
		middle := backup(48*time.Hour, retentionTestManifestEntry{Key: "docs/shared", Body: "kept", Payload: old.ID})
		latest := backup(time.Hour, retentionTestManifestEntry{Key: "docs/fresh", Body: "x"})
		put(base+"latest.json", latest)
		return data, old, middle, latest
	}
	middle := backup(48*time.Hour, retentionTestManifestEntry{Key: "docs/pending-a", Body: "data"}, retentionTestManifestEntry{Key: "docs/pending-b", Body: "ok"})
	latest := backup(time.Hour, retentionTestManifestEntry{Key: "docs/shared", Body: "kept", Payload: old.ID}, retentionTestManifestEntry{Key: "docs/fresh", Body: "x"})
	put(base+"latest.json", latest)
	put(base+"runs/"+uuid.NewString()+"/snapshot.json", map[string]any{
		"policy": policy, "captured_at": now, "objects": []any{}, "incremental": true,
		"base": map[string]string{"backup_id": middle.ID, "manifest_sha256": middle.ManifestSHA256},
	})
	return data, old, middle, latest
}

func serveBucketBackupRetention(t *testing.T, data *retentionTestObjects, brokenCursor bool) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if data.beforeRequest != nil {
			data.beforeRequest(r)
		}
		data.mu.Lock()
		defer data.mu.Unlock()
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=backup-test-key/") ||
			(r.Method != http.MethodGet && r.Method != http.MethodHead && !data.allowCleanup) {
			t.Errorf("unexpected retention request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.TrimSuffix(r.URL.Path, "/") == "/backups" && r.URL.Query().Get("list-type") == "2" {
			writeBucketBackupRetentionList(t, w, r, data.entries, brokenCursor, data.runsPerPage)
			return
		}
		if strings.TrimSuffix(r.URL.Path, "/") == "/backups" && r.URL.Query().Has("versioning") && data.allowCleanup {
			_, _ = fmt.Fprint(w, "<VersioningConfiguration/>")
			return
		}
		key, ok := strings.CutPrefix(r.URL.Path, "/backups/")
		if !ok {
			t.Errorf("unexpected backup path %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet && strings.Contains(key, "/objects/") {
			data.payloadReads++
		}
		if r.Method == http.MethodGet && strings.Contains(key, "/runs/") && strings.HasSuffix(key, "/verified.json") {
			data.runReceiptReads++
		}
		body, found := data.entries[key]
		writeError := func(status int, code string) {
			w.WriteHeader(status)
			_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if r.Method == http.MethodHead && data.failProbeHeadOnce && strings.Contains(key, "/cleanup/probes/") {
				data.failProbeHeadOnce = false
				writeError(http.StatusInternalServerError, "InternalError")
				return
			}
			if !found {
				writeError(http.StatusNotFound, "NoSuchKey")
				return
			}
			w.Header().Set("ETag", bucketBackupTestETag(body))
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			if r.Method == http.MethodGet {
				_, _ = w.Write(body)
			}
		case http.MethodPut:
			match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
			if (match == "" && none != "*") || (match != "" && none != "") {
				t.Errorf("unguarded backup write for %s", key)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if (match == "" && found) || (match != "" && (!found || match != bucketBackupTestETag(body))) {
				writeError(http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			content, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if key == data.failOutcomePut {
				data.failOutcomePut = ""
				writeError(http.StatusForbidden, "AccessDenied")
				return
			}
			data.entries[key] = content
			w.Header().Set("ETag", bucketBackupTestETag(content))
		case http.MethodDelete:
			match := r.Header.Get("If-Match")
			if match == "" {
				t.Errorf("unguarded backup delete for %s", key)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if found && !data.ignoreDeleteConditions && bucketBackupTestETag(body) != match {
				writeError(http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			if key == data.failDelete {
				writeError(http.StatusInternalServerError, "InternalError")
				return
			}
			delete(data.entries, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected backup method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func writeBucketBackupRetentionList(t *testing.T, w http.ResponseWriter, r *http.Request,
	entries map[string][]byte, brokenCursor bool, runsPerPage int,
) {
	t.Helper()
	prefix, delimiter := r.URL.Query().Get("prefix"), r.URL.Query().Get("delimiter")
	grouped := make(map[string]bool)
	for key := range entries {
		if relative, ok := strings.CutPrefix(key, prefix); ok {
			if head, _, found := strings.Cut(relative, "/"); delimiter == "/" && found {
				grouped[prefix+head+"/"] = true
			} else {
				grouped[key] = false
			}
		}
	}
	var keys []string
	for key := range grouped {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	start := 0
	if cursor := r.URL.Query().Get("continuation-token"); cursor != "" {
		n, err := strconv.Atoi(cursor)
		if err != nil || n < 0 || n > len(keys) {
			t.Errorf("invalid test continuation cursor: %s", cursor)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		start = n
	}
	pageSize := 2
	if delimiter == "/" && runsPerPage > 0 {
		pageSize = runsPerPage
	}
	end := min(start+pageSize, len(keys))
	_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated>", end < len(keys))
	if end < len(keys) && !brokenCursor {
		_, _ = fmt.Fprintf(w, "<NextContinuationToken>%d</NextContinuationToken>", end)
	}
	for _, key := range keys[start:end] {
		if grouped[key] {
			_, _ = fmt.Fprint(w, "<CommonPrefixes><Prefix>")
			_ = xml.EscapeText(w, []byte(key))
			_, _ = fmt.Fprint(w, "</Prefix></CommonPrefixes>")
		} else {
			_, _ = fmt.Fprint(w, "<Contents><Key>")
			_ = xml.EscapeText(w, []byte(key))
			_, _ = fmt.Fprintf(w, "</Key><Size>%d</Size></Contents>", len(entries[key]))
		}
	}
	_, _ = fmt.Fprint(w, "</ListBucketResult>")
}
