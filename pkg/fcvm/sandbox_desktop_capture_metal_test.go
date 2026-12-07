//go:build metal

package fcvm

// adr: 20261124075005 §"Capture size", ADR-20261122132055 diff captures —
// how long a running desktop's captures take. A cold-booted desktop with
// Chromium open is forked (a Full capture: it was not restored); the fork is
// restored, used, and forked again, then paused. With
// FAAS_TEST_SANDBOX_DIFF=1 the restored fork's captures are Diff captures
// merged over their parent. Measures only.

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// desktopUse does a little work in a desktop: a click, typing, a scroll.
func desktopUse(t *testing.T, m *Manager, instance, sandboxID string) {
	t.Helper()
	desktopRun(t, m, instance, sandboxID, "click", "640", "400")
	desktopRun(t, m, instance, sandboxID, "type", "--", "'some work after the restore'")
	desktopRun(t, m, instance, sandboxID, "scroll", "down", "3")
	time.Sleep(2 * time.Second)
}

func TestMetalSandboxDesktopCaptureBench(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	staged := os.Getenv("FAAS_TEST_SANDBOX_DESKTOP_BASE")
	if kernel == "" || staged == "" || os.Getenv("FAAS_TEST_DESKTOP_CAPTURE_BENCH") != "1" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_SANDBOX_DESKTOP_BASE and FAAS_TEST_DESKTOP_CAPTURE_BENCH=1")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	base := desktopBase(t, staged, shared, snapRoot)
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 180*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	ctx := context.Background()
	const account = "acct-desktop-capture"
	t.Logf("diff captures %v, free page reporting %v", os.Getenv("FAAS_TEST_SANDBOX_DIFF") == "1", os.Getenv("FAAS_TEST_FREE_PAGE_REPORTING") == "1")

	src := SandboxWakeRequest{Instance: "sbx-desktop-src", SandboxID: "sbx-desktop-src", AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000,
		Network: api.SandboxNetworkNone, StartCmd: "gregale-desktop start --resolution 1280x800", ReadyCmd: "gregale-desktop wait",
		ReadyTimeout: time.Duration(api.SandboxDesktopReadyTimeoutSec) * time.Second}
	if _, err := m.WakeSandbox(ctx, src); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), src.Instance) })
	desktopRun(t, m, src.Instance, src.SandboxID, "launch", "chromium", "--", "about:blank")
	deadline := time.Now().Add(60 * time.Second)
	for !strings.Contains(desktopRun(t, m, src.Instance, src.SandboxID, "windows", "--app", "chromium"), "hromium") {
		if time.Now().After(deadline) {
			t.Fatal("chromium opened no window")
		}
		time.Sleep(500 * time.Millisecond)
	}
	time.Sleep(5 * time.Second)

	// fork captures instance and restores the capture as a new session.
	fork := func(label string, from SandboxWakeRequest, to string) SandboxWakeRequest {
		t.Helper()
		at := time.Now()
		forked, err := m.ForkSandbox(ctx, SandboxFork{Instance: from.Instance, SandboxID: from.SandboxID, AccountID: account, CaptureID: uuid.NewString()})
		if err != nil {
			t.Fatalf("%s capture: %v", label, err)
		}
		captured := time.Since(at)
		next := from
		next.Instance, next.SandboxID = to, to
		next.Snapshot, next.SessionCapture, next.ForkedFrom = forked.Snapshot, true, from.SandboxID
		at = time.Now()
		inst, err := m.WakeSandbox(ctx, next)
		if err != nil {
			t.Fatalf("%s restore: %v", label, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), next.Instance) })
		if inst.Method != WakeRestore {
			t.Fatalf("%s cold-booted", label)
		}
		desktopRun(t, m, next.Instance, next.SandboxID, "wait")
		t.Logf("%s: capture %d ms (%d MB memory), restore to a working desktop %d ms, VM resident %d MB", label,
			captured.Milliseconds(), forked.Info.MemBytes>>20, time.Since(at).Milliseconds(), vmResidentMB(inst))
		return next
	}

	first := fork("fork 1 of the cold-booted desktop", src, "sbx-desktop-f1")
	if err := m.Destroy(ctx, src.Instance); err != nil {
		t.Fatalf("destroy: %v", err)
	}
	desktopUse(t, m, first.Instance, first.SandboxID)
	second := fork("fork 2 of the restored fork", first, "sbx-desktop-f2")
	desktopUse(t, m, second.Instance, second.SandboxID)
	third := fork("fork 3 of the restored fork's fork", second, "sbx-desktop-f3")

	at := time.Now()
	paused, _, err := m.PauseSandbox(ctx, SandboxPause{Instance: third.Instance, SandboxID: third.SandboxID, AccountID: account, CaptureID: uuid.NewString()})
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	t.Logf("pause of fork 3: %d ms (%d MB memory)", time.Since(at).Milliseconds(), paused.Info.MemBytes>>20)
	for _, id := range []string{first.Instance, second.Instance} {
		if err := m.Destroy(ctx, id); err != nil {
			t.Fatalf("destroy %s: %v", id, err)
		}
	}

	// Amendment 6: a desktop started from the warm snapshot tracks dirty
	// pages too, so its first fork is a Diff over the warm image.
	warmSpec := src
	warmSpec.Instance, warmSpec.SandboxID = "sbx-desktop-warm", "sbx-desktop-warm"
	warmSpec.StartCmd, warmSpec.ReadyCmd, warmSpec.ReadyTimeout = "", "", 0
	at = time.Now()
	warmSnap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: storagekey.SandboxSnapshotNamespace(account, false),
		CaptureID: uuid.NewString(), Wake: warmSpec})
	if err != nil {
		t.Fatalf("warm capture: %v", err)
	}
	t.Logf("warm capture: %d ms", time.Since(at).Milliseconds())
	started := src
	started.Instance, started.SandboxID, started.Snapshot = "sbx-desktop-warmstart", "sbx-desktop-warmstart", warmSnap
	at = time.Now()
	inst, err := m.WakeSandbox(ctx, started)
	if err != nil {
		t.Fatalf("warm start: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), started.Instance) })
	if inst.Method != WakeRestore {
		t.Fatal("the warm start cold-booted")
	}
	t.Logf("warm start to a ready desktop: %d ms", time.Since(at).Milliseconds())
	desktopRun(t, m, started.Instance, started.SandboxID, "launch", "chromium", "--", "about:blank")
	deadline = time.Now().Add(60 * time.Second)
	for !strings.Contains(desktopRun(t, m, started.Instance, started.SandboxID, "windows", "--app", "chromium"), "hromium") {
		if time.Now().After(deadline) {
			t.Fatal("chromium opened no window after the warm start")
		}
		time.Sleep(500 * time.Millisecond)
	}
	desktopUse(t, m, started.Instance, started.SandboxID)
	fork("fork of the warm-started desktop", started, "sbx-desktop-wf1")
}
