package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRestoreDestinationPrefixCLI(t *testing.T) {
	const id, data, live = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data", "live"
	const prefix, destinationPrefix = "reports/", "recovery/run-123/"
	const first, second = prefix + "a.csv", prefix + "sub/b.csv"
	const mappedFirst, mappedSecond = destinationPrefix + "a.csv", destinationPrefix + "sub/b.csv"
	manifest := recoveryFixtureManifest(t, id, data, first, second, "reports-old/archive.csv")
	var mu sync.Mutex
	target := map[string]string{first: live, second: live, mappedFirst: "oops"}
	var manifestReads, objectRequests, writes atomic.Int32
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vault/"+manifestKey(id) && r.Method == http.MethodGet {
			manifestReads.Add(1)
			_, _ = w.Write(manifest)
			return
		}
		objectRequests.Add(1)
		if r.Method == http.MethodGet && (r.URL.Path == "/vault/"+snapshotObjectKey(id, first) ||
			r.URL.Path == "/vault/"+snapshotObjectKey(id, second)) {
			_, _ = io.WriteString(w, data)
			return
		}
		key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
		if !inTarget || key != mappedFirst && key != mappedSecond {
			t.Errorf("restore accessed an unexpected key: %s %s", r.Method, r.URL.Path)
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
			writes.Add(1)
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
		default:
			t.Errorf("unexpected restore method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	args := []string{
		"restore", "--snapshot", id, "--prefix", prefix, "--destination-prefix", destinationPrefix, "--workers", "2",
		"--primary-endpoint", primary, "--primary-bucket", "target", "--vault-endpoint", vault,
		"--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	var out bytes.Buffer
	err := run(t.Context(), append(slices.Clone(args), "--preflight"), &out)
	if err == nil || !strings.Contains(err.Error(), mappedFirst) || writes.Load() != 0 {
		t.Fatalf("mapped conflict did not block all writes: %v (writes=%d)", err, writes.Load())
	}
	var conflict recoveryReport
	if err := json.Unmarshal(out.Bytes(), &conflict); err != nil || conflict.DestinationPrefix != destinationPrefix ||
		conflict.Preflight == nil || conflict.Preflight.Ready || conflict.Preflight.Missing != 1 ||
		!slices.Equal(conflict.Preflight.Conflicts, []string{mappedFirst}) {
		t.Fatalf("unexpected mapped conflict report %s: %v", out.Bytes(), err)
	}

	mu.Lock()
	delete(target, mappedFirst)
	mu.Unlock()
	out.Reset()
	if err := run(t.Context(), append(slices.Clone(args), "--preflight-only"), &out); err != nil {
		t.Fatalf("mapped preflight-only: %v", err)
	}
	var planned recoveryReport
	if err := json.Unmarshal(out.Bytes(), &planned); err != nil || planned.DestinationPrefix != destinationPrefix ||
		planned.Preflight == nil || !planned.Preflight.Ready || planned.Preflight.Missing != 2 || writes.Load() != 0 {
		t.Fatalf("unexpected mapped preflight-only report %s: %v", out.Bytes(), err)
	}
	checkpoint := filepath.Join(t.TempDir(), "restore.db")
	restoreArgs := append(slices.Clone(args), "--preflight", "--checkpoint", checkpoint)
	out.Reset()
	if err := run(t.Context(), restoreArgs, &out); err != nil {
		t.Fatalf("restore into the mapped keys: %v", err)
	}
	var restored recoveryReport
	if err := json.Unmarshal(out.Bytes(), &restored); err != nil || restored.DestinationPrefix != destinationPrefix ||
		restored.Objects != 2 || restored.Bytes != 2*int64(len(data)) {
		t.Fatalf("unexpected mapped restore report %s: %v", out.Bytes(), err)
	}
	mu.Lock()
	correctTarget := len(target) == 4 && target[first] == live && target[second] == live &&
		target[mappedFirst] == data && target[mappedSecond] == data
	mu.Unlock()
	if !correctTarget || writes.Load() != 2 {
		t.Fatalf("restore changed the wrong keys or wrote the wrong number of objects: writes=%d", writes.Load())
	}

	priorObjects, priorManifests := objectRequests.Load(), manifestReads.Load()
	if err := run(t.Context(), append(slices.Clone(restoreArgs), "--destination-prefix", "recovery/other/"), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "different destination prefix") || manifestReads.Load() != priorManifests {
		t.Fatalf("checkpoint accepted a different destination prefix: %v", err)
	}
	for _, invalid := range []string{"recovery/../", strings.Repeat("x", 1024)} {
		if err := run(t.Context(), append(slices.Clone(args), "--destination-prefix", invalid), io.Discard); err == nil ||
			!strings.Contains(err.Error(), "invalid mapped destination key") || objectRequests.Load() != priorObjects {
			t.Fatalf("restore accepted an invalid mapped key or touched objects: %v", err)
		}
	}
}
