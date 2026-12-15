package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRestoreParallelRetriesLostAcknowledgment(t *testing.T) {
	const id, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const lost, peer, queued = "lost", "peer", "queued"
	keys := []string{lost, peer, queued}
	manifest := recoveryFixtureManifest(t, id, data, keys...)
	vaultKeys := make(map[string]string)
	for _, key := range keys {
		vaultKeys[snapshotObjectKey(id, key)] = key
	}
	var mu sync.Mutex
	target := make(map[string]fixtureObject)
	writes, puts := make(map[string]int), make(map[string]int)
	inspected := make(map[string]bool)
	started := make(chan string, len(keys))
	loseAck, peerCanceled := make(chan struct{}), make(chan struct{})
	var interrupt atomic.Bool
	interrupt.Store(true)
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key, found := strings.CutPrefix(r.URL.Path, "/vault/"); found && r.Method == http.MethodGet {
			if key == manifestKey(id) {
				_, _ = w.Write(manifest)
				return
			}
			if vaultKeys[key] != "" {
				w.Header().Set("Content-Type", "text/plain")
				w.Header().Set("X-Amz-Meta-Restore", vaultKeys[key])
				_, _ = io.WriteString(w, data)
				return
			}
		}
		key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
		if !inTarget || !slices.Contains(keys, key) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			inspected[key] = true
			object, exists := target[key]
			mu.Unlock()
			if !exists {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			w.Header().Set("Content-Type", object.headers.Get("Content-Type"))
			w.Header().Set("X-Amz-Meta-Restore", object.headers.Get("X-Amz-Meta-Restore"))
			_, _ = w.Write(object.body)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != data || r.Header.Get("If-None-Match") != "*" ||
				r.Header.Get("X-Amz-Meta-Restore") != key {
				t.Errorf("invalid create-only write for %s: %v", key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			if len(inspected) != len(keys) {
				t.Error("restore started writing before preflight finished")
			}
			puts[key]++
			_, exists := target[key]
			if !exists {
				target[key] = fixtureObject{body: body, headers: r.Header.Clone()}
				writes[key]++
			}
			mu.Unlock()
			if exists {
				writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			if !interrupt.Load() {
				return
			}
			started <- key
			switch key {
			case lost:
				select {
				case <-loseAck:
					writeRecoveryFixtureError(w, http.StatusInternalServerError, "InternalError")
				case <-r.Context().Done():
				}
			case peer:
				<-r.Context().Done()
				close(peerCanceled)
			default:
				t.Error("restore started a queued write during the failed run")
			}
		default:
			t.Errorf("unexpected target method %s", r.Method)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	baseArgs := []string{
		"restore", "--snapshot", id, "--preflight", "--primary-endpoint", primary, "--primary-bucket", "target",
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	for _, workers := range []string{"0", strconv.Itoa(maxSnapshotWorkers + 1)} {
		if err := run(t.Context(), append(slices.Clone(baseArgs), "--workers", workers), io.Discard); err == nil ||
			!strings.Contains(err.Error(), "--workers must be between") {
			t.Fatalf("restore accepted invalid worker count %q: %v", workers, err)
		}
	}
	args := append(slices.Clone(baseArgs), "--workers", "2")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, args, io.Discard) }()
	overlapping := []string{awaitRecoveryEvent(t, started), awaitRecoveryEvent(t, started)}
	slices.Sort(overlapping)
	if !slices.Equal(overlapping, []string{lost, peer}) {
		t.Fatalf("expected both first writes in flight, got %v", overlapping)
	}
	close(loseAck)
	if err := awaitRecoveryEvent(t, done); err == nil || !strings.Contains(err.Error(), "InternalError") {
		t.Fatalf("restore did not report lost acknowledgment: %v", err)
	}
	awaitRecoveryEvent(t, peerCanceled)
	interrupt.Store(false)

	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatalf("retry parallel restore: %v", err)
	}
	var report recoveryReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Objects != len(keys) ||
		report.Bytes != int64(len(keys)*len(data)) || report.Preflight == nil ||
		!report.Preflight.Ready || report.Preflight.Matching != 2 || report.Preflight.Missing != 1 {
		t.Fatalf("unexpected retry report %s: %v", out.Bytes(), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes[lost] != 1 || writes[peer] != 1 || writes[queued] != 1 || puts[lost] != 2 || puts[peer] != 2 || puts[queued] != 1 {
		t.Fatalf("restore retry rewrote or missed an object: writes=%v puts=%v", writes, puts)
	}
}

func TestRestoreParallelWaitsForByteBudget(t *testing.T) {
	const id, large, small = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "large", "small"
	var manifest snapshotManifest
	if err := json.Unmarshal(recoveryFixtureManifest(t, id, "data", large, small), &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Objects[0].Bytes = api.MaxObjectProxiedRequestBytes
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	started, release, smallRead := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vault/" + manifestKey(id):
			_, _ = w.Write(encoded)
		case "/vault/" + snapshotObjectKey(id, large):
			close(started)
			select {
			case <-release:
				writeRecoveryFixtureError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
			case <-r.Context().Done():
			}
		case "/vault/" + snapshotObjectKey(id, small):
			smallRead <- struct{}{}
			w.WriteHeader(http.StatusBadRequest)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{
			"restore", "--snapshot", id, "--workers", "4", "--primary-endpoint", primary, "--primary-bucket", "target",
			"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
		}, io.Discard)
	}()
	awaitRecoveryEvent(t, started)
	select {
	case <-smallRead:
		t.Fatal("restore read another object while the full byte budget was reserved")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := awaitRecoveryEvent(t, done); err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") {
		t.Fatalf("unexpected restore failure: %v", err)
	}
	if len(smallRead) != 0 {
		t.Fatal("restore started another object after a fatal read")
	}
}

func writeRecoveryFixtureError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}
