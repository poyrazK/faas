package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestBucketSyncVerifyAndApplyOnlyConfirmedDifferences(t *testing.T) {
	const app, etag = "demo", `"listed"`
	bucket := uuid.NewString()
	collection := "/v1/apps/" + app + "/buckets"
	bucketPath := collection + "/" + bucket
	hash := func(body string) string {
		digest := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(digest[:])
	}
	parts := []objectchecksum.Part{{Number: 1, Size: 1, Value: hash("a")}, {Number: 2, Size: 2, Value: hash("bc")}}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	objects := map[string]string{"same": "abc", "edited": "old", "race": "old", "unknown": "abc"}
	tags := map[string]string{"same": etag, "edited": etag, "race": etag, "unknown": etag}
	var checks, puts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := r.URL.Query().Get("key")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			page := api.BucketObjectPage{Items: []api.BucketObject{}}
			for key, body := range objects {
				page.Items = append(page.Items, api.BucketObject{Key: key, SizeBytes: int64(len(body)), ETag: tags[key]})
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/checksum":
			checks = append(checks, key)
			if r.Header.Get("If-Match") != etag || tags[key] != etag {
				t.Error("checksum request used a different revision", key, r.Header)
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			out := api.ObjectSyncChecksum{ETag: etag, SizeBytes: int64(len(objects[key]))}
			switch key {
			case "unknown":
				api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "", ""))
				return
			case "same":
				out.MultipartChecksum = &api.ObjectMultipartDownloadChecksum{
					ChecksumSHA256: composite.Value,
					Parts: []api.ObjectMultipartDownloadPart{
						{PartNumber: 1, SizeBytes: parts[0].Size, ChecksumSHA256: parts[0].Value},
						{PartNumber: 2, SizeBytes: parts[1].Size, ChecksumSHA256: parts[1].Value},
					},
				}
			default:
				out.SHA256 = hash(objects[key])
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == collection:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Enabled: true, MaxSinglePutBytes: 32, MaxUploadBytes: 64})
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != http.MethodPut ||
				(req.Key != "edited" && req.Key != "race") || req.IfMatch != etag {
				t.Error("unexpected write signing", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/provider?key=" + url.QueryEscape(req.Key), Method: http.MethodPut,
				Headers: map[string]string{"If-Match": req.IfMatch}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodPut && r.URL.Path == "/provider":
			puts = append(puts, key)
			if r.Header.Get("If-Match") != tags[key] {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[key], tags[key] = string(body), `"uploaded"`
			w.Header().Set("ETag", tags[key])
		default:
			t.Error("unexpected sync request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-verify-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	source := t.TempDir()
	for key, body := range map[string]string{"same": "abc", "edited": "new", "race": "new", "unknown": "abc"} {
		if err := os.WriteFile(filepath.Join(source, key), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	var out bytes.Buffer
	previousOut := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previousOut })
	if code := run([]string{"bucket", "sync", "plan", app, bucket, source, "--verify", "--out", file, "--json"}); code != 0 {
		t.Fatal("could not save verified plan", code, out.String())
	}
	plan, _, err := readSavedBucketSyncPlan(file)
	if err != nil || plan.Version != bucketSyncVerifiedPlanVersion {
		t.Fatal("could not load verified plan", plan, err)
	}
	wantActions := map[string]string{"same": "unchanged", "edited": "would_replace", "race": "would_replace", "unknown": "needs_verification"}
	for _, entry := range plan.Entries {
		if entry.Action != wantActions[entry.Key] {
			t.Fatal("unexpected plan action", entry.Key, entry.Action)
		}
	}
	mu.Lock()
	objects["race"], tags["race"] = "concurrent winner", `"winner"`
	mu.Unlock()
	out.Reset()
	if code := run([]string{"bucket", "sync", "apply", file, "--confirm", "--json"}); code != 1 {
		t.Fatal("expected a partial apply", code, out.String())
	}
	var report bucketSyncApplyReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err, out.String())
	}
	wantStatuses := map[string]string{"same": "skipped", "edited": "completed", "race": "conflict", "unknown": "skipped"}
	for _, entry := range report.Entries {
		if entry.Status != wantStatuses[entry.Key] {
			t.Fatal("unexpected apply status", entry.Key, entry.Status)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(checks, []string{"edited", "race", "same", "unknown"}) ||
		!slices.Equal(puts, []string{"edited", "race"}) || objects["edited"] != "new" || objects["race"] != "concurrent winner" {
		t.Fatal("verification missed a key or apply published an unreviewed replacement", checks, puts, objects)
	}
}
