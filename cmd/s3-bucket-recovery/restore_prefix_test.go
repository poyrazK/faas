package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRestorePrefixCLI(t *testing.T) {
	const id, prefix, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "reports/", "data"
	const first, second = "reports/a.txt", "reports/sub/b.txt"
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data,
		first, second, "reports-old/legacy.txt", "Reports/a.txt"), nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, _, publicKey := writeSnapshotTestKeys(t)
	body, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Objects[len(manifest.Objects)-1].SHA256 = "invalid-checksum"
	invalidBody, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}
	var invalidManifest atomic.Bool
	var manifestReads, objectRequests atomic.Int32
	var mu sync.Mutex
	target := map[string]string{first: data}
	writes := make(map[string]int)
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vault/"+manifestKey(id) && r.Method == http.MethodGet {
			manifestReads.Add(1)
			if invalidManifest.Load() {
				_, _ = w.Write(invalidBody)
			} else {
				_, _ = w.Write(body)
			}
			return
		}
		objectRequests.Add(1)
		if r.Method == http.MethodGet && (r.URL.Path == "/vault/"+snapshotObjectKey(id, first) ||
			r.URL.Path == "/vault/"+snapshotObjectKey(id, second)) {
			_, _ = io.WriteString(w, data)
			return
		}
		key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
		if !inTarget || key != first && key != second {
			t.Errorf("restore tried to access an object outside the selection: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if current, exists := target[key]; exists {
				_, _ = io.WriteString(w, current)
			} else {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
			}
		case http.MethodPut:
			payload, err := io.ReadAll(r.Body)
			if err != nil || string(payload) != data || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("unexpected restore write for %q: %v", key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, exists := target[key]; exists {
				writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			target[key] = string(payload)
			writes[key]++
		default:
			t.Errorf("unexpected restore method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	dir := t.TempDir()
	receiptPath := filepath.Join(dir, "receipt.json")
	if err := writeSnapshotReceipt(receiptPath, snapshotReceipt{
		Version: snapshotReceiptVersion, SnapshotID: id, ManifestSHA256: digest(body), FinishedAt: manifest.FinishedAt,
		VaultScopeSHA256: snapshotBucketScope(bucket{vault, "us-east-1", "vault"}),
	}); err != nil {
		t.Fatal(err)
	}
	baseArgs := []string{
		"restore", "--prefix", prefix, "--workers", "2", "--max-objects", "2", "--max-bytes", "8",
		"--trusted-public-key", publicKey, "--primary-endpoint", primary, "--primary-bucket", "target",
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	withReceipt := append(slices.Clone(baseArgs), "--from-receipt", receiptPath)
	var out bytes.Buffer
	if err := run(t.Context(), append(slices.Clone(withReceipt), "--preflight-only"), &out); err != nil {
		t.Fatalf("prefix preflight: %v", err)
	}
	var preflight recoveryReport
	if err := json.Unmarshal(out.Bytes(), &preflight); err != nil || preflight.Prefix != prefix || preflight.Objects != 0 ||
		preflight.Preflight == nil || !preflight.Preflight.Ready || preflight.Preflight.Missing != 1 ||
		preflight.Preflight.Matching != 1 || len(preflight.Preflight.Conflicts) != 0 || objectRequests.Load() != 4 {
		t.Fatalf("invalid prefix preflight report %s after %d requests: %v", out.Bytes(), objectRequests.Load(), err)
	}
	mu.Lock()
	plannedWrites := len(writes)
	mu.Unlock()
	if plannedWrites != 0 {
		t.Fatal("prefix preflight wrote to the destination")
	}

	checkpointPath := filepath.Join(dir, "restore.db")
	restoreArgs := append(slices.Clone(withReceipt), "--preflight", "--checkpoint", checkpointPath)
	for range 2 {
		out.Reset()
		if err := run(t.Context(), restoreArgs, &out); err != nil {
			t.Fatalf("restore selected prefix with checkpoint: %v", err)
		}
		var report recoveryReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Prefix != prefix ||
			report.Objects != 2 || report.Bytes != 8 || report.Preflight == nil || !report.Preflight.Ready {
			t.Fatalf("invalid scoped restore report %s: %v", out.Bytes(), err)
		}
	}
	mu.Lock()
	firstWrites, secondWrites := writes[first], writes[second]
	mu.Unlock()
	if firstWrites != 0 || secondWrites != 1 {
		t.Fatalf("scoped restore replaced or missed a target object: first=%d second=%d", firstWrites, secondWrites)
	}

	priorObjects, priorManifests := objectRequests.Load(), manifestReads.Load()
	for _, next := range []string{"reports/sub/", ""} {
		if err := run(t.Context(), append(slices.Clone(restoreArgs), "--prefix", next), io.Discard); err == nil ||
			!strings.Contains(err.Error(), "different prefix selection") || manifestReads.Load() != priorManifests {
			t.Fatalf("checkpoint accepted prefix %q: %v", next, err)
		}
	}
	for _, tc := range []struct{ flag, value, wantError string }{
		{"--prefix", "missing/", "no snapshot objects match prefix"},
		{"--max-objects", "1", "exceed the restore object or byte limit"},
		{"--max-bytes", "7", "exceed the restore object or byte limit"},
	} {
		if err := run(t.Context(), append(slices.Clone(withReceipt), "--preflight-only", tc.flag, tc.value), io.Discard); err == nil ||
			!strings.Contains(err.Error(), tc.wantError) || objectRequests.Load() != priorObjects {
			t.Fatalf("prefix preflight accepted %s %q or touched objects: %v", tc.flag, tc.value, err)
		}
	}
	invalidManifest.Store(true)
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--snapshot", id, "--preflight-only"), io.Discard); !errors.Is(err, errInvalidSnapshotManifest) ||
		objectRequests.Load() != priorObjects {
		t.Fatalf("prefix selection skipped validation of an excluded entry: %v", err)
	}
}
