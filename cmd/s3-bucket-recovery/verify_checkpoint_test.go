package main

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestVerifySnapshotCheckpointCLI(t *testing.T) {
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const kept, replaced, changedMeta, unversioned, interrupted = "keep", "replace", "metadata", "null", "later"
	const body, etag, contentType = "data", `"same-etag"`, "text/plain"
	started := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest := snapshotManifest{Version: snapshotVersionWithMetadata, ID: id, StartedAt: started, FinishedAt: started}
	metadataDigest := snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)})
	type objectState struct{ version, body, contentType string }
	objects := make(map[string]objectState)
	keysByPath := make(map[string]string)
	for _, key := range []string{kept, replaced, changedMeta, unversioned, interrupted} {
		version := "version-one"
		if key == unversioned {
			version = "null"
		}
		objects[key] = objectState{version: version, body: body, contentType: contentType}
		keysByPath["/vault/"+snapshotObjectKey(id, key)] = key
		manifest.Objects = append(manifest.Objects, snapshotEntry{
			Key: key, Bytes: int64(len(body)), SHA256: digest([]byte(body)), MetadataSHA256: metadataDigest,
		})
	}
	manifestBody, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	heads, gets := make(map[string]int), make(map[string]int)
	interrupt := true
	endpoint := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
			t.Errorf("unexpected verification request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(id) {
			_, _ = w.Write(manifestBody)
			return
		}
		key, ok := keysByPath[r.URL.Path]
		if !ok {
			t.Errorf("unexpected object %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		object := objects[key]
		if r.Method == http.MethodGet {
			gets[key]++
			if key == interrupted && interrupt {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, "<Error><Code>ServiceUnavailable</Code></Error>")
				return
			}
		} else {
			heads[key]++
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(object.body)))
		w.Header().Set("Content-Type", object.contentType)
		w.Header().Set("ETag", etag)
		w.Header().Set("X-Amz-Version-Id", object.version)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, object.body)
		}
	}))
	args := []string{
		"verify-snapshot", "--snapshot", id, "--checkpoint", filepath.Join(t.TempDir(), "verify.db"),
		"--vault-endpoint", endpoint, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	runAudit := func(flags ...string) (snapshotVerificationReport, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), append(slices.Clone(args), flags...), &out)
		var report snapshotVerificationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode verification report: %v (%v)", decodeErr, err)
		}
		return report, err
	}
	first, err := runAudit()
	if err == nil || first.Verified || first.Objects != 4 || first.ReusedObjects != 0 ||
		!slices.Equal(first.Issues, []snapshotVerificationIssue{{Key: interrupted, Reason: "read_error"}}) {
		t.Fatalf("unexpected interrupted audit: %+v %v", first, err)
	}

	mu.Lock()
	objects[replaced] = objectState{version: "version-two", body: "oops", contentType: contentType}
	objects[changedMeta] = objectState{version: "version-one", body: body, contentType: "application/json"}
	interrupt = false
	mu.Unlock()

	resumed, err := runAudit("--workers", "3")
	wantIssues := []snapshotVerificationIssue{{Key: replaced, Reason: "sha256_mismatch"}, {Key: changedMeta, Reason: "metadata_mismatch"}}
	if err == nil || resumed.Verified || resumed.Objects != 3 || resumed.ReusedObjects != 1 ||
		resumed.ReusedBytes != int64(len(body)) || !slices.Equal(resumed.Issues, wantIssues) {
		t.Fatalf("unexpected resumed audit: %+v %v", resumed, err)
	}
	mu.Lock()
	wantGets := map[string]int{kept: 1, replaced: 2, changedMeta: 2, unversioned: 2, interrupted: 2}
	wantHeads := map[string]int{kept: 1, replaced: 1, changedMeta: 1}
	observedGets, observedHeads := maps.Clone(gets), maps.Clone(heads)
	mu.Unlock()
	if !maps.Equal(observedGets, wantGets) || !maps.Equal(observedHeads, wantHeads) {
		t.Fatalf("unexpected body and metadata reads: GET=%v HEAD=%v", observedGets, observedHeads)
	}
	selected, err := runAudit("--key", kept, "--max-objects", "1", "--max-bytes", strconv.Itoa(len(body)))
	if err != nil || !selected.Verified || selected.ExpectedObjects != 1 || selected.Objects != 1 ||
		selected.ReusedObjects != 1 || !slices.Equal(selected.Keys, []string{kept}) {
		t.Fatalf("exact-key verification did not reuse the matching checkpoint proof: %+v %v", selected, err)
	}
	wantHeads[kept]++
	mu.Lock()
	manifestBody = append(manifestBody, '\n')
	mu.Unlock()

	changed, err := runAudit("--workers", "3")
	if err == nil || !strings.Contains(err.Error(), "vault manifest changed") || changed.Objects != 0 {
		t.Fatalf("byte-level manifest change reused checkpoint: %+v %v", changed, err)
	}
	if err := run(t.Context(), append(slices.Clone(args), "--vault-bucket", "another-vault"), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "different vault or snapshot") {
		t.Fatalf("accepted verification checkpoint for another vault: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !maps.Equal(gets, wantGets) || !maps.Equal(heads, wantHeads) {
		t.Fatalf("mismatched checkpoint allowed object reads: GET=%v HEAD=%v", gets, heads)
	}
}
