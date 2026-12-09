package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketSyncAsOfVerifiesRetainedChecksums(t *testing.T) {
	const prefix, tag, retainedBody = "reports/", `"retained"`, "past"
	cutoff := time.Date(2024, 11, 2, 18, 0, 0, 0, time.UTC)
	bucket := uuid.NewString()
	bucketPath := "/v1/apps/demo/buckets/" + bucket
	destination := t.TempDir()
	want := map[string]string{
		"full": "unchanged", "multipart": "unchanged", "edited": "differs",
		"wrong-version": "needs_verification", "purged": "needs_verification", "unsupported": "needs_verification", "legacy": "needs_verification",
	}
	retained := make(map[string]api.ObjectVersion)
	current := make(map[string]api.ObjectVersion)
	page := api.ObjectVersionList{Items: []api.ObjectVersion{}}
	for name := range want {
		local := retainedBody
		if name == "edited" {
			local = "news"
		}
		if err := os.WriteFile(filepath.Join(destination, name), []byte(local), 0600); err != nil {
			t.Fatal(err)
		}
		key := prefix + name
		old := api.ObjectVersion{Key: key, VersionID: uuid.NewString(), ETag: tag, SizeBytes: int64(len(retainedBody)), LastModified: cutoff}
		newest := old
		newest.VersionID, newest.ETag, newest.LastModified, newest.IsLatest = uuid.NewString(), `"current"`, cutoff.Add(time.Hour), true
		retained[key], current[key] = old, newest
		page.Items = append(page.Items, newest, old)
	}
	digest := func(body string) string {
		sum := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(sum[:])
	}
	parts := []objectchecksum.Part{{Number: 1, Size: 1, Value: digest("p")}, {Number: 2, Size: 3, Value: digest("ast")}}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var checks []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/versions":
			_ = enc.Encode(page)
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/checksum":
			key := r.URL.Query().Get("key")
			old, exists := retained[key]
			if !exists || r.Header.Get("If-Match") != "" || r.URL.Query().Get("version_id") != old.VersionID {
				t.Error("checksum lookup was not pinned to the retained version", key, r.URL.Query(), r.Header.Get("If-Match"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			checks = append(checks, key)
			mu.Unlock()
			out := api.ObjectSyncChecksum{ETag: old.ETag, VersionID: old.VersionID, SizeBytes: old.SizeBytes}
			switch key {
			case prefix + "purged":
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "object_storage_not_found", "", ""))
				return
			case prefix + "unsupported":
				api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "", ""))
				return
			case prefix + "legacy":
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "object_storage_invalid", "", ""))
				return
			case prefix + "multipart":
				out.MultipartChecksum = &api.ObjectMultipartDownloadChecksum{
					ChecksumSHA256: composite.Value,
					Parts: []api.ObjectMultipartDownloadPart{
						{PartNumber: 1, SizeBytes: parts[0].Size, ChecksumSHA256: parts[0].Value},
						{PartNumber: 2, SizeBytes: parts[1].Size, ChecksumSHA256: parts[1].Value},
					},
				}
			default:
				out.SHA256 = digest(retainedBody)
				if key == prefix+"wrong-version" {
					out.VersionID = current[key].VersionID
				}
			}
			_ = enc.Encode(out)
		default:
			t.Errorf("historical verification made a non-metadata request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	path := filepath.Join(t.TempDir(), "verified-restore.json")
	args := []string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull", "--prefix", prefix,
		"--as-of", cutoff.Format(time.RFC3339), "--verify", "--out", path, "--json"}
	if code := run(args); code != 0 {
		t.Fatalf("historical verify exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	plan, _, err := readSavedBucketSyncPlan(path)
	if err != nil || len(plan.Entries) != len(want) || !plan.AsOf.Equal(cutoff) {
		t.Fatalf("invalid verified historical plan %+v (%v)", plan, err)
	}
	var wantChecks []string
	for _, entry := range plan.Entries {
		action := want[entry.Path]
		hasProof := action == "unchanged" || action == "differs"
		if entry.Action != action || entry.Remote.VersionID != retained[entry.Key].VersionID ||
			(entry.Verification != nil) != hasProof {
			t.Errorf("unexpected verified revision %+v", entry)
		}
		wantChecks = append(wantChecks, entry.Key)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(checks, wantChecks) {
		t.Fatalf("unexpected checksum reads %v, want %v", checks, wantChecks)
	}
}
