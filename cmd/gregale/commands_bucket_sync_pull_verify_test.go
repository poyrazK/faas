package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectchecksum"
)

func TestBucketSyncPullVerifyReportsReadOnlyComparisons(t *testing.T) {
	const prefix, tag = "reports/", `"listed"`
	destination := t.TempDir()
	local := map[string]string{
		"full": "abc", "edited": "new", "multipart": "abcd", "empty": "",
		"short": "x", "unknown": "abc", "remote-changed": "abc", "local-changed": "abc",
	}
	remote := map[string]string{
		"full": "abc", "edited": "old", "multipart": "abcd", "empty": "",
		"short": "abc", "unknown": "abc", "remote-changed": "abc", "local-changed": "abc",
		"missing": "restore",
	}
	for name, body := range local {
		if err := os.WriteFile(filepath.Join(destination, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checksum := func(body string) string {
		sum := sha256.Sum256([]byte(body))
		return base64.StdEncoding.EncodeToString(sum[:])
	}
	parts := []objectchecksum.Part{
		{Number: 1, Size: 1, Value: checksum("a")},
		{Number: 2, Size: 3, Value: checksum("bcd")},
	}
	composite, err := objectchecksum.Build(objectchecksum.Policy{Algorithm: "SHA256", Type: objectchecksum.Composite}, parts)
	if err != nil {
		t.Fatal(err)
	}
	bucket := uuid.NewString()
	bucketPath := "/v1/apps/demo/buckets/" + bucket
	var mu sync.Mutex
	var checks, signs []string
	var downloads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		encoder := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			if r.URL.Query().Get("prefix") != prefix {
				t.Error("incorrect listing prefix", r.URL.Query())
			}
			page := api.BucketObjectPage{Items: []api.BucketObject{}}
			for name, body := range remote {
				page.Items = append(page.Items, api.BucketObject{Key: prefix + name, SizeBytes: int64(len(body)), ETag: tag})
			}
			_ = encoder.Encode(page)
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/checksum":
			name, underPrefix := strings.CutPrefix(r.URL.Query().Get("key"), prefix)
			body, exists := remote[name]
			if !underPrefix || !exists || r.Header.Get("If-Match") != tag {
				t.Errorf("checksum request lacked the planned revision: %q, %s", name, r.Header.Get("If-Match"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			checks = append(checks, name)
			result := api.ObjectSyncChecksum{ETag: tag, SizeBytes: int64(len(body))}
			switch name {
			case "remote-changed":
				api.WriteProblem(w, api.NewProblem(http.StatusPreconditionFailed, "object_storage_precondition_failed", "", ""))
				return
			case "unknown":
				api.WriteProblem(w, api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "", ""))
				return
			case "multipart":
				result.MultipartChecksum = &api.ObjectMultipartDownloadChecksum{
					ChecksumSHA256: composite.Value,
					Parts: []api.ObjectMultipartDownloadPart{
						{PartNumber: 1, SizeBytes: parts[0].Size, ChecksumSHA256: parts[0].Value},
						{PartNumber: 2, SizeBytes: parts[1].Size, ChecksumSHA256: parts[1].Value},
					},
				}
			default:
				if name == "local-changed" {
					if err := os.WriteFile(filepath.Join(destination, name), []byte("edited during verification"), 0600); err != nil {
						t.Error(err)
					}
				}
				result.SHA256 = checksum(body)
			}
			_ = encoder.Encode(result)
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var request api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			signs = append(signs, request.Key)
			if err != nil || !request.ValidSignedChecksumRead() || request.IfMatch != tag || request.Key != prefix+"missing" {
				t.Errorf("unexpected signing request %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = encoder.Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read", Method: http.MethodGet, Headers: map[string]string{"If-Match": tag},
				ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/read":
			downloads++
			if r.Header.Get("If-Match") != tag {
				t.Error("download lacked the planned revision")
			}
			w.Header().Set("ETag", tag)
			_, _ = io.WriteString(w, remote["missing"])
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	filename := filepath.Join(t.TempDir(), "verified-pull.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull",
		"--prefix", prefix, "--verify", "--out", filename, "--json"}); code != 0 {
		t.Fatalf("verify plan exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	plan, _, err := readSavedBucketSyncPlan(filename)
	if err != nil || plan.Version != bucketSyncVerifiedPullPlanVersion || plan.Direction != "pull" || len(plan.Entries) != len(remote) {
		t.Fatalf("invalid verified pull plan %+v (%v)", plan, err)
	}
	want := map[string]string{
		"full": "unchanged", "edited": "differs", "multipart": "unchanged", "empty": "unchanged",
		"short": "differs", "unknown": "needs_verification", "remote-changed": "needs_verification",
		"local-changed": "needs_verification", "missing": "would_download",
	}
	for _, entry := range plan.Entries {
		if entry.Action != want[entry.Path] || entry.Key != prefix+entry.Path {
			t.Fatalf("unexpected plan entry %+v", entry)
		}
		hasProof := entry.Path == "full" || entry.Path == "edited" || entry.Path == "multipart" || entry.Path == "empty"
		if (entry.Verification != nil) != hasProof ||
			entry.Path == "multipart" && entry.Verification.Type != objectchecksum.Composite {
			t.Fatalf("unexpected verification proof for %s: %+v", entry.Path, entry.Verification)
		}
	}
	if _, err := os.Stat(filepath.Join(destination, "missing")); !os.IsNotExist(err) {
		t.Fatal("planning wrote a destination file", err)
	}
	mu.Lock()
	wantChecks := []string{"edited", "empty", "full", "local-changed", "multipart", "remote-changed", "unknown"}
	metadataOnly := slices.Equal(checks, wantChecks) && len(signs) == 0 && downloads == 0
	mu.Unlock()
	if !metadataOnly {
		t.Fatal("verification should request metadata only for equal-size files", checks, signs, downloads)
	}
	stdout.Reset()
	if code := run([]string{"bucket", "sync", "apply", filename, "--confirm", "--json"}); code != 0 {
		t.Fatalf("apply exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	var report bucketSyncApplyReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Entries) != len(want) {
		t.Fatalf("invalid apply report %s (%v)", stdout, err)
	}
	for _, entry := range report.Entries {
		status := "skipped"
		if entry.Path == "missing" {
			status = "completed"
		}
		if entry.Status != status {
			t.Fatalf("unexpected %s status %+v", entry.Path, entry)
		}
	}
	local["local-changed"], local["missing"] = "edited during verification", remote["missing"]
	for name, want := range local {
		body, err := os.ReadFile(filepath.Join(destination, name))
		if err != nil || string(body) != want {
			t.Errorf("local %s = %q (%v), want %q", name, body, err, want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if downloads != 1 || !slices.Equal(signs, []string{prefix + "missing"}) {
		t.Fatal("apply transferred files outside the reviewed pull actions", downloads, signs)
	}
}
