//go:build metal

// adr: 20261128180407 amendment 3 — a warm sandbox snapshot captured before a
// restart is reported current, and restores, from its recorded keys alone;
// another base or Firecracker version, or deleted objects, make it stale.
package fcvm

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxWarmSnapshotAfterARestart(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	// A manager with storage boots only a scanned base (issue #299).
	scans, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	clean := []byte(`{"image":"warm-restart","findings":{"CRITICAL":0}}`)
	if err := scans.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	version := os.Getenv("FAAS_TEST_FC_VERSION")
	start := func(version string) *Manager {
		store, err := storage.NewLocalStorageBackend(snapRoot)
		if err != nil {
			t.Fatal(err)
		}
		m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, version, slog.Default(), nil)
		m.WithStorage(store)
		return m
	}
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	machine := func(id string) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000, Network: api.SandboxNetworkNone}
	}
	captured, _, err := start(version).CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-preset", CaptureID: "restart", Wake: machine("sbx-keep-capture")})
	if err != nil {
		t.Fatal(err)
	}

	// What schedd's row holds, and nothing else, reaches the new process.
	recorded := &Snapshot{StorageKey: captured.StorageKey, VMStateStorageKey: captured.VMStateStorageKey, FCVersion: captured.FCVersion,
		MemBytes: captured.MemBytes, Networkless: true}
	want := func(m *Manager, baseKey string, want SnapshotBackingVerdict, why string) {
		t.Helper()
		begun := time.Now()
		got, err := m.CheckSnapshotBackingCurrent(ctx, recorded, baseKey)
		t.Logf("%s: %s in %d ms (%v)", why, got, time.Since(begun).Milliseconds(), err)
		if got != want {
			t.Fatalf("%s: %s, want %s", why, got, want)
		}
	}
	m := start(version)
	want(m, base, SnapshotBackingCurrent, "after a restart")
	req := machine("sbx-keep-restore")
	req.Snapshot = recorded
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if inst.Method != WakeRestore {
		t.Fatalf("woke by %s: %q", inst.Method, inst.RestoreError)
	}
	if out, code := userExec(t, m, req.Instance, req.SandboxID, "echo alive"); code != 0 || out != "alive\n" {
		t.Fatalf("the restored session answered %q, exit %d", out, code)
	}

	other := filepath.Join(t.TempDir(), "other-base.ext4")
	if out, err := exec.Command("cp", "--reflink=auto", "--sparse=always", base, other).CombinedOutput(); err != nil {
		t.Fatalf("copy the base: %v: %s", err, out)
	}
	info, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(other, info.Size()+1<<20); err != nil {
		t.Fatal(err)
	}
	want(m, other, SnapshotBackingStale, "with another base")
	want(start("0.0.0"), base, SnapshotBackingStale, "with another Firecracker")
	if err := m.DeleteWarmSnapshot(ctx, recorded.StorageKey, recorded.VMStateStorageKey); err != nil {
		t.Fatal(err)
	}
	want(m, base, SnapshotBackingStale, "with its objects deleted")
}
