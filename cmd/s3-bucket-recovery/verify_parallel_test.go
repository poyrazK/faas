package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifySnapshotParallelCLI(t *testing.T) {
	const id, body = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const corrupt, missing, healthy = "corrupt", "missing", "healthy"
	manifest := recoveryFixtureManifest(t, id, body, corrupt, missing, healthy)
	objectKeys := map[string]string{
		snapshotObjectKey(id, corrupt): corrupt, snapshotObjectKey(id, missing): missing, snapshotObjectKey(id, healthy): healthy,
	}
	started := make(chan string, len(objectKeys))
	releaseCorrupt, releaseMissing := make(chan struct{}), make(chan struct{})
	var parallel atomic.Bool
	var active, requests atomic.Int32
	endpoint := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		key := strings.TrimPrefix(r.URL.Path, "/vault/")
		if key == manifestKey(id) {
			_, _ = w.Write(manifest)
			return
		}
		object := objectKeys[key]
		if parallel.Load() {
			count := active.Add(1)
			defer active.Add(-1)
			if count > 2 {
				t.Errorf("two workers started %d concurrent object reads", count)
			}
			started <- object
			var release <-chan struct{}
			switch object {
			case corrupt:
				release = releaseCorrupt
			case missing:
				release = releaseMissing
			}
			if release != nil {
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
		}
		switch object {
		case corrupt:
			_, _ = io.WriteString(w, "oops")
		case missing:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
		case healthy:
			_, _ = io.WriteString(w, body)
		default:
			t.Errorf("unexpected object request %q", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	args := []string{"verify-snapshot", "--snapshot", id, "--vault-endpoint", endpoint,
		"--vault-region", "us-east-1", "--vault-bucket", "vault"}
	for _, workers := range []string{"0", strconv.Itoa(maxSnapshotWorkers + 1)} {
		err := run(t.Context(), append(slices.Clone(args), "--workers", workers), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "--workers must be between") || requests.Load() != 0 {
			t.Fatalf("invalid worker count %q reached verification: %v", workers, err)
		}
	}
	var serialOut bytes.Buffer
	serialErr := run(t.Context(), args, &serialOut)
	if serialErr == nil {
		t.Fatal("serial verification accepted corrupt and missing objects")
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	var parallelOut bytes.Buffer
	parallel.Store(true)
	go func() {
		done <- run(ctx, append(slices.Clone(args), "--workers", "2"), &parallelOut)
	}()
	first := []string{awaitRecoveryEvent(t, started), awaitRecoveryEvent(t, started)}
	slices.Sort(first)
	if !slices.Equal(first, []string{corrupt, missing}) || active.Load() != 2 {
		t.Fatalf("expected two overlapping reads of the first objects, got %v (%d active)", first, active.Load())
	}
	close(releaseMissing)
	if next := awaitRecoveryEvent(t, started); next != healthy {
		t.Fatalf("worker did not advance while the first object was blocked: %q", next)
	}
	close(releaseCorrupt)
	if err := awaitRecoveryEvent(t, done); err == nil || err.Error() != serialErr.Error() {
		t.Fatalf("parallel verification returned %v, serial returned %v", err, serialErr)
	}
	want := []snapshotVerificationIssue{{Key: corrupt, Reason: "sha256_mismatch"}, {Key: missing, Reason: "missing"}}
	for _, output := range []*bytes.Buffer{&serialOut, &parallelOut} {
		var report snapshotVerificationReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Verified ||
			report.ExpectedObjects != 3 || report.ExpectedBytes != 3*int64(len(body)) ||
			report.Objects != 1 || report.Bytes != int64(len(body)) || !slices.Equal(report.Issues, want) {
			t.Fatalf("unexpected verification report %s: %v", output.Bytes(), err)
		}
	}
}

func TestVerifySnapshotStopsParallelReads(t *testing.T) {
	const id, body = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const first, second, queued = "first", "second", "queued"
	manifest := recoveryFixtureManifest(t, id, body, first, second, queued)
	for _, fatal := range []bool{false, true} {
		name := "caller cancels"
		if fatal {
			name = "fatal read cancels peer"
		}
		t.Run(name, func(t *testing.T) {
			started, canceled := make(chan string, 2), make(chan string, 2)
			failRead := make(chan struct{})
			endpoint := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := strings.TrimPrefix(r.URL.Path, "/vault/")
				if key == manifestKey(id) {
					_, _ = w.Write(manifest)
					return
				}
				if key != snapshotObjectKey(id, first) && key != snapshotObjectKey(id, second) {
					t.Errorf("unexpected request for an unscheduled object %q", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				started <- key
				if fatal && key == snapshotObjectKey(id, first) {
					select {
					case <-failRead:
						w.Header().Set("Content-Type", "application/xml")
						w.WriteHeader(http.StatusServiceUnavailable)
						_, _ = io.WriteString(w, "<Error><Code>ServiceUnavailable</Code></Error>")
						return
					case <-r.Context().Done():
					}
				} else {
					<-r.Context().Done()
				}
				canceled <- key
			}))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			var out bytes.Buffer
			go func() {
				done <- run(ctx, []string{"verify-snapshot", "--snapshot", id, "--workers", "2",
					"--vault-endpoint", endpoint, "--vault-region", "us-east-1", "--vault-bucket", "vault"}, &out)
			}()
			awaitRecoveryEvent(t, started)
			awaitRecoveryEvent(t, started)
			if fatal {
				close(failRead)
			} else {
				cancel()
			}
			err := awaitRecoveryEvent(t, done)
			if fatal {
				if err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") ||
					awaitRecoveryEvent(t, canceled) != snapshotObjectKey(id, second) {
					t.Fatalf("fatal read did not cancel its peer: %v", err)
				}
			} else {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("verification did not return cancellation: %v", err)
				}
				awaitRecoveryEvent(t, canceled)
				awaitRecoveryEvent(t, canceled)
			}
			var report snapshotVerificationReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Verified || report.Objects != 0 {
				t.Fatalf("unexpected interrupted verification report %s: %v", out.Bytes(), err)
			}
			if fatal && !slices.Equal(report.Issues, []snapshotVerificationIssue{{Key: first, Reason: "read_error"}}) {
				t.Fatalf("fatal read masked by canceled peers: %s", out.Bytes())
			}
		})
	}
}

func recoveryFixtureManifest(t *testing.T, id, body string, keys ...string) []byte {
	t.Helper()
	now := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest := snapshotManifest{ID: id, Version: snapshotVersionBytesOnly, StartedAt: now, FinishedAt: now}
	for _, key := range keys {
		manifest.Objects = append(manifest.Objects, snapshotEntry{Key: key, Bytes: int64(len(body)), SHA256: digest([]byte(body))})
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func awaitRecoveryEvent[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for recovery to advance")
		var zero T
		return zero
	}
}
