package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const retentionVersionTestPolicy = "gregale-backups/policies/reports/"

type retentionTestVersion struct {
	Key    string `xml:"Key"`
	ID     string `xml:"VersionId"`
	Latest bool   `xml:"IsLatest"`
	Size   int    `xml:"Size"`
	body   []byte
	marker bool
}

func TestBucketBackupVersionedRetentionPreviewsExactVersions(t *testing.T) {
	data, old, frozen, latest := seedBucketBackupRetention(t)
	const policy = retentionVersionTestPolicy
	versions := make(map[string][]retentionTestVersion)
	var policyData map[string]any
	if err := json.Unmarshal(data.entries[policy+"policy.json"], &policyData); err != nil {
		t.Fatal(err)
	}
	policyData["cleanup_guard"] = true
	data.entries[policy+"policy.json"] = marshalRetentionVersionTest(t, policyData)
	data.entries[policy+"guard.json"] = marshalRetentionVersionTest(t, map[string]string{"revision": uuid.NewString()})

	pinRetentionTestManifest(t, data, versions, &old, "old-manifest")
	pinRetentionTestManifest(t, data, versions, &latest, "+/latest=manifest")
	data.entries[policy+"latest.json"] = marshalRetentionVersionTest(t, latest)

	shared := retentionTestPayloadKey(old.ID, "docs/shared")
	expired := retentionTestPayloadKey(old.ID, "docs/old-only")
	fresh := retentionTestPayloadKey(latest.ID, "docs/fresh")
	legacy := retentionTestPayloadKey(frozen.ID, "docs/pending-a")
	legacyOther := retentionTestPayloadKey(frozen.ID, "docs/pending-b")
	putRetentionTestVersion(data, versions, legacy, "null", data.entries[legacy], false)
	putRetentionTestVersion(data, versions, legacy, "new-legacy-version", data.entries[legacy], false)
	putRetentionTestVersion(data, versions, legacyOther, "null", data.entries[legacyOther], false)
	putRetentionTestVersion(data, versions, shared, "foreign-overwrite", []byte("over"), false)
	putRetentionTestVersion(data, versions, fresh, "payload-delete-marker", nil, true)
	putRetentionTestVersion(data, versions, expired, "expired-delete-marker", nil, true)
	putRetentionTestVersion(data, versions, latest.ManifestKey, "manifest-delete-marker", nil, true)

	target := serveVersionedRetentionTest(t, data, versions)
	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups", "--json"}
	preview := append([]string{"bucket", "backup", "retention-preview", "reports", "--keep-last", "1", "--versioned"}, options...)
	readPreview := func(args []string, wantCode int) retentionTestReport {
		t.Helper()
		code, stdout, stderr := runCLI(t, args...)
		var report retentionTestReport
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != wantCode {
			t.Fatalf("retention preview returned %d, want %d: %s %s (%v)", code, wantCode, stdout, stderr, err)
		}
		return report
	}
	report := readPreview(preview, 0)
	if !report.Complete || !report.Versioned || report.Reclaimable.Bytes != 5 || report.Protected.Bytes != 15 || report.Unverified.Bytes != 4 {
		t.Fatalf("unexpected versioned retention totals: %+v", report)
	}
	want := map[[2]string]string{
		{shared, versions[shared][1].ID}:   "protected",
		{shared, "foreign-overwrite"}:      "unverified",
		{expired, versions[expired][1].ID}: "reclaim_candidate",
		{fresh, versions[fresh][1].ID}:     "protected",
		{legacy, "null"}:                   "protected",
		{legacy, "new-legacy-version"}:     "protected",
		{legacyOther, "null"}:              "protected",
	}
	if len(report.Payloads) != len(want) {
		t.Fatalf("unexpected payload versions: %+v", report.Payloads)
	}
	for _, payload := range report.Payloads {
		if payload.State != want[[2]string{payload.Key, payload.VersionID}] {
			t.Fatalf("unexpected version classification: %+v", payload)
		}
	}

	checkpointed := append(slices.Clone(preview), "--state", filepath.Join(t.TempDir(), "preview-state"), "--batch-runs", "1")
	for range 3 {
		if partial := readPreview(checkpointed, 1); partial.Reclaimable.Bytes != 0 {
			t.Fatalf("incomplete scan estimated reclaimable storage: %+v", partial)
		}
	}
	if resumed := readPreview(checkpointed, 0); resumed.Reclaimable.Bytes != report.Reclaimable.Bytes {
		t.Fatalf("checkpoint changed the reclaimable estimate: %+v", resumed)
	}

	manifestHistory := versions[latest.ManifestKey]
	versions[latest.ManifestKey] = manifestHistory[:1]
	if missing := readPreview(checkpointed, 1); missing.Complete || missing.Reclaimable.Bytes != 0 ||
		!strings.Contains(strings.Join(missing.Issues, " "), "recorded backup manifest version is missing") {
		t.Fatalf("cached observation hid the loss of a manifest version: %+v", missing)
	}
	versions[latest.ManifestKey] = manifestHistory

	sharedHistory := versions[shared]
	versions[shared] = sharedHistory[:1]
	if missing := readPreview(preview, 1); missing.Complete || missing.Reclaimable.Bytes != 0 ||
		!strings.Contains(strings.Join(missing.Issues, " "), "protected payload references are missing") {
		t.Fatalf("missing exact version did not suppress estimates: %+v", missing)
	}
	versions[shared] = sharedHistory

	// A run hidden from the current-key listing can still own references.
	hidden := policy + "runs/" + uuid.NewString() + "/snapshot.json"
	putRetentionTestVersion(data, versions, hidden, "older-snapshot", []byte("{}"), false)
	putRetentionTestVersion(data, versions, hidden, "hidden-snapshot", nil, true)
	if incomplete := readPreview(preview, 1); incomplete.Complete || incomplete.Reclaimable.Bytes != 0 ||
		!strings.Contains(strings.Join(incomplete.Issues, " "), "read resumable snapshot") {
		t.Fatalf("hidden run did not block estimates: %+v", incomplete)
	}
	delete(versions, hidden)

	// Simulate expiring the only candidate in the fixture. Preview made no writes.
	delete(versions, expired)
	delete(data.entries, expired)
	delete(versions, old.ManifestKey)
	delete(data.entries, old.ManifestKey)
	directory := t.TempDir()
	restore := append([]string{"bucket", "backup", "restore", latest.ID, directory, "--manifest-sha256", latest.ManifestSHA256,
		"--manifest-version-id", latest.ManifestVersionID}, options...)
	if code, _, stderr := runCLI(t, restore...); code != 0 {
		t.Fatalf("could not recover retained versions after simulated expiration: %d %s", code, stderr)
	}
	for name, want := range map[string]string{"shared": "kept", "fresh": "x"} {
		body, err := os.ReadFile(filepath.Join(directory, name))
		if err != nil || string(body) != want {
			t.Fatalf("restore %s = %q (%v), want %q", name, body, err, want)
		}
	}
}

func putRetentionTestVersion(data *retentionTestObjects, versions map[string][]retentionTestVersion,
	key, id string, body []byte, marker bool,
) {
	history := versions[key]
	if len(history) > 0 {
		history[0].Latest = false
	}
	versions[key] = append([]retentionTestVersion{{Key: key, ID: id, Latest: true, Size: len(body), body: body, marker: marker}}, history...)
	if marker {
		delete(data.entries, key)
	} else {
		data.entries[key] = body
	}
}

func marshalRetentionVersionTest(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type retentionTestPinnedManifest struct {
	Version     int              `json:"version"`
	ID          string           `json:"backup_id"`
	PlanSHA256  string           `json:"plan_sha256"`
	App         string           `json:"source_app"`
	Bucket      string           `json:"source_bucket_id"`
	Prefix      string           `json:"source_prefix"`
	Incremental bool             `json:"incremental,omitempty"`
	Objects     []map[string]any `json:"objects"`
}

func pinRetentionTestManifest(t *testing.T, data *retentionTestObjects, versions map[string][]retentionTestVersion,
	receipt *retentionTestReceipt, manifestID string,
) {
	t.Helper()
	var manifest retentionTestPinnedManifest
	if err := json.Unmarshal(data.entries[receipt.ManifestKey], &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Version = 3
	manifest.Incremental = receipt.Transfer != nil
	for _, object := range manifest.Objects {
		owner := receipt.ID
		if prior, ok := object["payload_backup_id"].(string); ok {
			owner = prior
		}
		key := retentionTestPayloadKey(owner, object["key"].(string))
		if len(versions[key]) == 0 {
			putRetentionTestVersion(data, versions, key, "+/payload="+uuid.NewString(), data.entries[key], false)
		}
		object["payload_version_id"] = versions[key][0].ID
	}
	raw := marshalRetentionVersionTest(t, manifest)
	digest := sha256.Sum256(raw)
	receipt.ManifestSHA256 = hex.EncodeToString(digest[:])
	receipt.ManifestVersionID = manifestID
	putRetentionTestVersion(data, versions, receipt.ManifestKey, manifestID, raw, false)
	data.entries[retentionVersionTestPolicy+"runs/"+receipt.RunID+"/verified.json"] = marshalRetentionVersionTest(t, *receipt)
}

func serveVersionedRetentionTest(t *testing.T, data *retentionTestObjects, versions map[string][]retentionTestVersion) *httptest.Server {
	t.Helper()
	base := serveBucketBackupRetention(t, data, false)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, object := strings.CutPrefix(r.URL.Path, "/backups/")
		if r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/backups" && r.URL.Query().Has("versions") {
			writeTestRetentionVersions(w, r, data.entries, versions)
			return
		}
		if id := r.URL.Query().Get("versionId"); r.Method == http.MethodGet && object && id != "" {
			for _, version := range versions[key] {
				if version.ID == id && !version.marker {
					w.Header().Set("X-Amz-Version-Id", id)
					w.Header().Set("ETag", bucketBackupTestETag(version.body))
					_, _ = w.Write(version.body)
					return
				}
			}
			if body, found := data.entries[key]; id == "null" && len(versions[key]) == 0 && found {
				w.Header().Set("X-Amz-Version-Id", id)
				w.Header().Set("ETag", bucketBackupTestETag(body))
				_, _ = w.Write(body)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, "<Error><Code>NoSuchVersion</Code></Error>")
			return
		}
		base.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(target.Close)
	configureBucketBackupRetentionTest(t, target)
	return target
}

func writeTestRetentionVersions(w http.ResponseWriter, r *http.Request, entries map[string][]byte, versions map[string][]retentionTestVersion) {
	q := r.URL.Query()
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	var output struct {
		XMLName             xml.Name `xml:"ListVersionsResult"`
		Truncated           bool     `xml:"IsTruncated"`
		NextKeyMarker       string   `xml:"NextKeyMarker,omitempty"`
		NextVersionIDMarker string   `xml:"NextVersionIdMarker,omitempty"`
		Prefixes            []struct {
			Prefix string `xml:"Prefix"`
		} `xml:"CommonPrefixes"`
		Versions      []retentionTestVersion `xml:"Version"`
		DeleteMarkers []retentionTestVersion `xml:"DeleteMarker"`
	}
	if delimiter == "/" {
		groups := make(map[string]bool)
		addGroup := func(key string) {
			if tail, ok := strings.CutPrefix(key, prefix); ok {
				if component, _, ok := strings.Cut(tail, delimiter); ok {
					groups[prefix+component+delimiter] = true
				}
			}
		}
		for key := range entries {
			addGroup(key)
		}
		for key := range versions {
			addGroup(key)
		}
		for group := range groups {
			output.Prefixes = append(output.Prefixes, struct {
				Prefix string `xml:"Prefix"`
			}{group})
		}
	} else {
		var keys []string
		for key := range versions {
			if strings.HasPrefix(key, prefix) {
				keys = append(keys, key)
			}
		}
		for key := range entries {
			if len(versions[key]) == 0 && strings.HasPrefix(key, prefix) {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		var candidates []retentionTestVersion
		for _, key := range keys {
			if history := versions[key]; len(history) > 0 {
				candidates = append(candidates, history...)
			} else {
				candidates = append(candidates, retentionTestVersion{Key: key, ID: "null", Latest: true, Size: len(entries[key])})
			}
		}
		if key := q.Get("key-marker"); key != "" {
			index := slices.IndexFunc(candidates, func(version retentionTestVersion) bool {
				return version.Key == key && version.ID == q.Get("version-id-marker")
			})
			if index == -1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			candidates = candidates[index+1:]
		}
		// Force a cursor inside a key with multiple versions.
		if len(candidates) > 1 {
			output.Truncated = true
			output.NextKeyMarker, output.NextVersionIDMarker = candidates[0].Key, candidates[0].ID
			candidates = candidates[:1]
		}
		for _, version := range candidates {
			if version.marker {
				output.DeleteMarkers = append(output.DeleteMarkers, version)
			} else {
				output.Versions = append(output.Versions, version)
			}
		}
	}
	_ = xml.NewEncoder(w).Encode(output)
}
