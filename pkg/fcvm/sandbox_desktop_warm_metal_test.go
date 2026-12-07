//go:build metal

package fcvm

// adr: 20261124075005 §3b, amendment 5 — where a warm desktop restore spends
// its time. Captures the warm desktop with and without dropping the guest's
// page cache after the prewarm, then restores each with only the snapshot
// evicted from the host's page cache (the shared base drive stays in it) or
// with everything cached. Measures only; the main desktop test checks
// behaviour.

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// adviseTree applies advice to every file of at least 64 MB under roots:
// the snapshot's memory file and drive copies.
func adviseTree(t *testing.T, advice int, keep func(string) bool, roots ...string) int64 {
	t.Helper()
	var total int64
	for _, root := range roots {
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || info.Size() < 64<<20 || keep != nil && !keep(path) {
				return nil
			}
			f, err := os.Open(path)
			if err != nil {
				return nil
			}
			defer f.Close()
			if advice == unix.FADV_WILLNEED {
				// WILLNEED is asynchronous; read the file to be sure it is cached.
				buf := make([]byte, 4<<20)
				for {
					if _, err := f.Read(buf); err != nil {
						break
					}
				}
			} else {
				_ = unix.Fdatasync(int(f.Fd()))
				_ = unix.Fadvise(int(f.Fd()), 0, 0, advice)
			}
			total += info.Size()
			return nil
		})
	}
	return total
}

func TestMetalSandboxDesktopWarmRestoreBench(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	staged := os.Getenv("FAAS_TEST_SANDBOX_DESKTOP_BASE")
	if kernel == "" || staged == "" || os.Getenv("FAAS_TEST_DESKTOP_WARM_BENCH") != "1" {
		t.Skip("set FAAS_TEST_KERNEL, FAAS_TEST_SANDBOX_DESKTOP_BASE and FAAS_TEST_DESKTOP_WARM_BENCH=1")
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
	cacheDir := filepath.Join(t.TempDir(), "cache")
	cache, err := storage.NewLocalCacheBackend(shared, cacheDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 180*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	ctx := context.Background()
	const account = "acct-desktop-bench"
	warm := SandboxWakeRequest{Instance: "sbx-desktop-warm", SandboxID: "sbx-desktop-warm", AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000,
		Network: api.SandboxNetworkNone}
	isBase := func(path string) bool { return strings.Contains(path, "/base/") }
	for _, drop := range []bool{false, true} {
		desktopPrewarmDropCaches = drop
		began := time.Now()
		snap, info, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: storagekey.SandboxSnapshotNamespace(account, false),
			CaptureID: uuid.NewString(), Wake: warm})
		desktopPrewarmDropCaches = true
		if err != nil {
			t.Fatalf("warm capture (drop caches %v): %v", drop, err)
		}
		t.Logf("warm capture, drop caches %v: %d ms, %d MB memory", drop, time.Since(began).Milliseconds(), info.MemBytes>>20)
		for i, mode := range []string{"snapshot-evicted", "cached", "snapshot-evicted", "cached"} {
			switch mode {
			case "snapshot-evicted":
				// Only the snapshot leaves the host's cache: the base drive
				// every desktop on a node reads stays in it.
				evicted := adviseTree(t, unix.FADV_DONTNEED, nil, snapRoot, cacheDir, cmp.Or(os.Getenv("FAAS_TEST_JAIL_BASE"), "/srv/fc/jail"))
				t.Logf("run %d: evicted %d MB, then read the %d MB base drive back", i, evicted>>20,
					adviseTree(t, unix.FADV_WILLNEED, isBase, snapRoot, cacheDir)>>20)
			case "cached":
				t.Logf("run %d: read %d MB into the host page cache", i, adviseTree(t, unix.FADV_WILLNEED, nil, snapRoot, cacheDir)>>20)
			}
			s := warm
			s.Instance = fmt.Sprintf("sbx-desktop-bench-%v-%d", drop, i)
			s.SandboxID, s.Snapshot = s.Instance, snap
			s.StartCmd, s.ReadyCmd = "gregale-desktop start --resolution 1280x800", "gregale-desktop wait"
			s.ReadyTimeout = time.Duration(api.SandboxDesktopReadyTimeoutSec) * time.Second
			at := time.Now()
			inst, err := m.WakeSandbox(ctx, s)
			if err != nil {
				t.Fatalf("run %d restore: %v", i, err)
			}
			ready := time.Since(at)
			if inst.Method != WakeRestore {
				t.Fatalf("run %d cold-booted", i)
			}
			mem, _ := userExec(t, m, s.Instance, s.SandboxID, `grep -E '^(MemFree|Cached|AnonPages):' /proc/meminfo | tr -s ' ' | tr '\n' ' '`)
			t.Logf("drop caches %v, run %d (%s): restore to a ready desktop %d ms, VM resident %d MB; guest %s", drop, i, mode,
				ready.Milliseconds(), vmResidentMB(inst), strings.TrimSpace(mem))
			if err := m.Destroy(ctx, s.Instance); err != nil {
				t.Fatalf("destroy: %v", err)
			}
		}
	}
}
