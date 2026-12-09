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
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncApplyPreservesChangedSourceAndDestination(t *testing.T) {
	const app, prefix = "demo", "reports/"
	const changed, eligible, replacement = prefix + "changed.txt", prefix + "eligible.txt", prefix + "replacement.txt"
	const competingCreate = prefix + "new.txt"
	bucket := uuid.NewString()
	collection := "/v1/apps/" + app + "/buckets"
	bucketPath := collection + "/" + bucket
	source := t.TempDir()
	var mu sync.Mutex
	objects := map[string]string{replacement: "earlier", prefix + "same-size.txt": "abc", prefix + "remote-only.txt": "keep"}
	etags := map[string]string{replacement: `"earlier"`, prefix + "same-size.txt": `"same"`, prefix + "remote-only.txt": `"keep"`}
	conditions := map[string]api.ObjectWriteConditions{}
	var puts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			if r.URL.Query().Get("prefix") != prefix {
				t.Error("plan listed a different prefix", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			page := api.BucketObjectPage{Items: []api.BucketObject{}}
			for key, body := range objects {
				page.Items = append(page.Items, api.BucketObject{Key: key, SizeBytes: int64(len(body)), ETag: etags[key]})
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodGet && r.URL.Path == collection:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Enabled: true, MaxSinglePutBytes: 32, MaxUploadBytes: 64})
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != http.MethodPut || req.Key != eligible && req.Key != replacement && req.Key != competingCreate {
				t.Error("unexpected write signing", req.Key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			conditions[req.Key] = api.ObjectWriteConditions{IfMatch: req.IfMatch, IfNoneMatch: req.IfNoneMatch}
			if req.Key == eligible {
				// The provider must receive the staged bytes even if the source
				// changes after apply has verified its fingerprint.
				if err := os.WriteFile(filepath.Join(source, "eligible.txt"), []byte("latest"), 0600); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL:       "http://" + r.Host + "/provider?key=" + url.QueryEscape(req.Key),
				Method:    http.MethodPut,
				Headers:   map[string]string{"If-Match": req.IfMatch, "If-None-Match": req.IfNoneMatch},
				ExpiresAt: time.Now().Add(time.Minute),
				UploadID:  "receipt",
			})
		case r.Method == http.MethodPut && r.URL.Path == "/provider":
			key := r.URL.Query().Get("key")
			puts = append(puts, key)
			guard := api.ObjectWriteConditions{IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}
			if r.Header.Get("Authorization") != "" || guard.Empty() || guard != conditions[key] {
				t.Error("provider upload used an unguarded or authenticated request", key, guard)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, exists := objects[key]; guard.IfNoneMatch == "*" && exists || guard.IfMatch != "" && guard.IfMatch != etags[key] {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[key], etags[key] = string(body), `"uploaded"`
			w.Header().Set("ETag", etags[key])
		default:
			t.Error("unexpected sync request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-apply-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	writeFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("changed.txt", "old")
	writeFile("eligible.txt", "upload")
	writeFile("new.txt", "planned")
	writeFile("replacement.txt", "replacement")
	writeFile("same-size.txt", "xyz")
	file := filepath.Join(t.TempDir(), "sync.json")
	var out bytes.Buffer
	previousOut, previousJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, false
	t.Cleanup(func() { osStdout, jsonOutput = previousOut, previousJSON })
	if code := run([]string{"bucket", "sync", "plan", app, bucket, source, "--prefix", prefix, "--out", file, "--json"}); code != 0 {
		t.Fatal("could not save plan", code, out.String())
	}
	plan, _, err := readSavedBucketSyncPlan(file)
	if err != nil || plan.APIBase != server.URL || plan.Bucket != bucket {
		t.Fatal("plan did not bind its destination", plan, err)
	}
	for _, entry := range plan.Entries {
		if (entry.Action == "would_upload" || entry.Action == "would_replace") && !validBucketFileHash(entry.Local.SHA256) {
			t.Fatal("eligible file is missing its fingerprint", entry)
		}
	}
	if code := run([]string{"bucket", "sync", "apply", file, "--json"}); code == 0 {
		t.Fatal("apply succeeded without --confirm")
	}
	writeFile("changed.txt", "new")
	mu.Lock()
	objects[replacement], etags[replacement] = "another writer", `"winner"`
	objects[competingCreate], etags[competingCreate] = "created first", `"first"`
	mu.Unlock()
	out.Reset()
	if code := run([]string{"bucket", "sync", "apply", file, "--confirm", "--json"}); code != 1 {
		t.Fatal("partial apply did not return an error status", code, out.String())
	}
	var report bucketSyncApplyReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err, out.String())
	}
	want := map[string]string{
		changed: "source_changed", eligible: "completed", replacement: "conflict", competingCreate: "conflict",
		prefix + "remote-only.txt": "skipped", prefix + "same-size.txt": "skipped",
	}
	statuses := make(map[string]string)
	for _, entry := range report.Entries {
		statuses[entry.Key] = entry.Status
	}
	if !reflect.DeepEqual(statuses, want) {
		t.Fatal("wrong per-file apply results", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(puts, []string{eligible, competingCreate, replacement}) || len(conditions) != 3 ||
		conditions[eligible].IfNoneMatch != "*" || conditions[competingCreate].IfNoneMatch != "*" || conditions[replacement].IfMatch != `"earlier"` ||
		objects[eligible] != "upload" || objects[replacement] != "another writer" || objects[competingCreate] != "created first" || objects[changed] != "" {
		t.Fatal("apply attempted an unreviewed write or lost the competing write", puts, conditions, objects)
	}
}
