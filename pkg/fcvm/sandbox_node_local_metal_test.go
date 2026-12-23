//go:build metal

// adr: 20261128180407 amendment 4 — a warm sandbox capture reaches no shared
// store, a restarted vmmd restores it from the node's cache, and a session
// whose snapshot the cache evicted cold-boots.
package fcvm

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// discardS3 accepts uploads over loopback and keeps only their size, so an
// upload measured against it costs what the node spends, not the network.
type discardS3 struct{ snapBytes atomic.Int64 }

func (s *discardS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n, _ := io.Copy(io.Discard, r.Body)
	reply := func(root string) {
		w.Header().Set("Content-Type", "application/xml")
		_ = xml.NewEncoder(w).Encode(struct {
			XMLName  xml.Name
			UploadId string
		}{xml.Name{Local: root}, "1"})
	}
	switch q := r.URL.Query(); {
	case r.Method == http.MethodPost && q.Has("uploads"):
		reply("InitiateMultipartUploadResult")
	case r.Method == http.MethodPost && q.Has("uploadId"):
		reply("CompleteMultipartUploadResult")
	case r.Method == http.MethodPut:
		if strings.Contains(r.URL.Path, "/snap/") {
			s.snapBytes.Add(n)
		}
		w.Header().Set("ETag", `"x"`)
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
	}
}

// uncachedStore hides the node cache in front of the store, which gives a
// capture the upload every warm snapshot had before amendment 4.
type uncachedStore struct{ storage.StorageBackend }

func TestMetalSandboxWarmSnapshotStaysOnItsNode(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	t.Setenv("FAAS_STORAGE_BACKEND", "s3")
	remote := &discardS3{}
	srv := httptest.NewServer(remote)
	defer srv.Close()
	s3, err := storage.NewS3StorageBackend(storage.S3Config{Bucket: "warm-test", Endpoint: srv.URL, Region: "bhs",
		AccessKeyID: "AK", SecretAccessKey: "SK", PathStyle: true}, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cacheRoot := filepath.Join(t.TempDir(), "cache")
	start := func(wrap func(storage.StorageBackend) storage.StorageBackend) (*Manager, *storage.LocalCacheBackend) {
		cache, err := storage.NewLocalCacheBackend(s3, cacheRoot, 64<<30)
		if err != nil {
			t.Fatal(err)
		}
		// A manager with storage boots only a scanned base (issue #299).
		clean := []byte(`{"image":"node-local","findings":{"CRITICAL":0}}`)
		if err := cache.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
			t.Fatal(err)
		}
		store := wrap(cache)
		m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
		m.WithStorage(store)
		return m, cache
	}
	cached := func(s storage.StorageBackend) storage.StorageBackend { return s }
	uploaded := func(s storage.StorageBackend) storage.StorageBackend { return uncachedStore{s} }
	layer := sandboxRootLayer(t)
	machine := func(id string) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkNone}
	}
	capture := func(m *Manager, id string) (*Snapshot, time.Duration) {
		t.Helper()
		begun := time.Now()
		snap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-preset", CaptureID: id, Wake: machine("sbx-" + id)})
		if err != nil {
			t.Fatalf("capture %s: %v", id, err)
		}
		return snap, time.Since(begun)
	}

	m, _ := start(cached)
	snap, _ := capture(m, "local")
	if n := remote.snapBytes.Load(); n != 0 {
		t.Fatalf("a warm capture uploaded %d bytes", n)
	}
	// Another process, with only what schedd recorded.
	m, cache := start(cached)
	if got, err := m.CheckSnapshotBackingCurrent(ctx, snap, base); got != SnapshotBackingCurrent {
		t.Fatalf("after a restart: %s (%v)", got, err)
	}
	wake := func(id string, want WakeMethod) {
		t.Helper()
		req := machine(id)
		req.Snapshot = snap
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake %s: %v", id, err)
		}
		defer func() { _ = m.Destroy(context.Background(), id) }()
		if inst.Method != want {
			t.Fatalf("%s woke by %s, want %s: %q", id, inst.Method, want, inst.RestoreError)
		}
		if out, code := userExec(t, m, id, req.SandboxID, "echo alive"); code != 0 || out != "alive\n" {
			t.Fatalf("%s answered %q, exit %d", id, out, code)
		}
	}
	wake("sbx-local-restore", WakeRestore)
	c := state.Snapshot{StorageKey: snap.StorageKey}
	for _, key := range []string{snap.StorageKey, snap.VMStateStorageKey, state.SnapshotDriveKey(c), state.SnapshotBackingKey(c)} {
		if err := cache.EvictLocal(key); err != nil {
			t.Fatal(err)
		}
	}
	wake("sbx-local-evicted", WakeColdBoot)
	if got, _ := m.CheckSnapshotBackingCurrent(ctx, snap, base); got != SnapshotBackingStale {
		t.Fatalf("an evicted snapshot is %s, want stale", got)
	}
	if err := m.DeleteWarmSnapshot(ctx, snap.StorageKey, snap.VMStateStorageKey); err != nil {
		t.Fatalf("delete an evicted snapshot: %v", err)
	}

	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		return
	}
	const rounds = 5
	times := map[string][]time.Duration{}
	for i := range rounds {
		for _, arm := range []struct {
			name string
			wrap func(storage.StorageBackend) storage.StorageBackend
		}{{"uploaded", uploaded}, {"node-local", cached}} {
			before := remote.snapBytes.Load()
			m, _ := start(arm.wrap)
			s, took := capture(m, fmt.Sprintf("%s-%d", arm.name, i))
			times[arm.name] = append(times[arm.name], took)
			t.Logf("%s capture %d: %d ms, %d MB uploaded", arm.name, i, took.Milliseconds(), (remote.snapBytes.Load()-before)>>20)
			if err := m.DeleteWarmSnapshot(ctx, s.StorageKey, s.VMStateStorageKey); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, d := range times {
		slices.Sort(d)
		t.Logf("%s: capture p50 %d ms (n=%d)", name, d[len(d)/2].Milliseconds(), len(d))
	}
}
