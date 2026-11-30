//go:build metal

// adr: 20261124075005 rollout step 4, amendment 2 — the sandbox desktop
// base boots as drive0 under the platform sandbox layer in a Firecracker
// session VM, runs agentd's start and ready commands, answers
// gregale-desktop actions as the session's user, and keeps its desktop
// running across a fork capture and restore. §3b: the shared warm desktop
// snapshot, prewarmed and stopped before its capture, restores and runs the
// session's commands to a working desktop. It logs the numbers the ADR
// records: cold boot to ready, the VM's resident memory idle and with
// Chromium open, the capture's memory size, the restore to a working screen
// and the warm snapshot's capture and restore to ready.
//
//	FAAS_TEST_SANDBOX_DESKTOP_BASE  the sandbox-desktop image staged as a
//	                                drive0 (guest-init as /sbin/init), as
//	                                imaged stages FAAS_SANDBOX_DESKTOP_BASE_REF
//	FAAS_TEST_DRIVE_DELTA=1         the node cache publishes drives as deltas
//	                                (FAAS_STORAGE_DRIVE_DELTA)
//	FAAS_TEST_DESKTOP_DROP_CACHES=1 drop the guest's clean page cache
//	                                before the fork capture
package fcvm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// desktopBase places the staged desktop drive0 in the shared store at the
// desktop base's key, where an agent-pool imaged stages it, with a clean
// scan sidecar for vmmd's admission gate (ADR-20261124075005 amendment 2).
func desktopBase(t *testing.T, staged string, shared storage.StorageBackend, root string) string {
	t.Helper()
	key := storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	published := filepath.Join(root, key)
	if err := os.MkdirAll(filepath.Dir(published), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "--reflink=auto", "--sparse=always", staged, published).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	clean := []byte(`{"image":"metal-sandbox-desktop","findings":{"CRITICAL":0}}`)
	if err := shared.Put(context.Background(), wire.ScanKeyForBaseKey(key), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	return key
}

func desktopRun(t *testing.T, m *Manager, instance, sandboxID string, args ...string) string {
	t.Helper()
	out, code := userExec(t, m, instance, sandboxID, "/usr/local/bin/gregale-desktop "+strings.Join(args, " "))
	if code != 0 {
		t.Fatalf("gregale-desktop %s: exit %d: %s", strings.Join(args, " "), code, out)
	}
	return out
}

// desktopScreenshot takes a PNG and checks it is one with more than a bare
// root window on it.
func desktopScreenshot(t *testing.T, m *Manager, instance, sandboxID string) int {
	t.Helper()
	png, err := base64.StdEncoding.DecodeString(strings.TrimSpace(desktopRun(t, m, instance, sandboxID, "screenshot", "--base64")))
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) || len(png) < 4096 {
		t.Fatalf("screenshot: %d bytes, %v", len(png), err)
	}
	return len(png)
}

// logStoredObjects logs every object of at least 1 MB the shared store
// holds under prefix, with its logical and allocated size: what a capture
// sends to the parent store.
func logStoredObjects(t *testing.T, root, prefix, label string) {
	t.Helper()
	_ = filepath.Walk(filepath.Join(root, prefix), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || info.Size() < 1<<20 {
			return nil
		}
		var allocated int64
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			allocated = st.Blocks * 512
		}
		rel, _ := filepath.Rel(root, path)
		t.Logf("%s stored %s: %d MB logical, %d MB allocated", label, rel, info.Size()>>20, allocated>>20)
		return nil
	})
}

// desktopActions runs gregale_desktop's actions the way vmmd does
// (ADR-20261124075005 amendment 4): one gregale-desktop act task per action,
// argv only, with the screenshot written into the workspace as a JPEG.
func desktopActions(t *testing.T, m *Manager, instance, sandboxID string) {
	t.Helper()
	ctx := context.Background()
	for _, inner := range [][]string{
		nil, // desktop_screenshot
		{"key", "--", "ctrl+End"},
		{"type", "--", " typed by an action; $(not a shell)"},
		{"scroll", "down", "2", "--at", "640", "400"},
		{"windows"},
	} {
		id := uuid.NewString()
		path := "/workspace/.gregale-screenshot-" + id + ".jpg"
		argv := []string{"gregale-desktop", "act", "--settle-ms", "200", "--screenshot", path}
		if inner != nil {
			argv = append(append(argv, "--"), inner...)
		}
		began := time.Now()
		res, err := m.RunSandboxTask(ctx, instance, sandboxID, argv, 30*time.Second, int64(api.SandboxTaskOutputMaxBytes))
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("act %v: exit %d, %v: %s", inner, res.ExitCode, err, res.Output)
		}
		took := time.Since(began)
		// The JPEG's magic, its size and its mode, read as the session's user
		// reads its workspace.
		out, code := userExec(t, m, instance, sandboxID, "head -c 3 "+path+" | od -An -tx1 | tr -d ' \\n'; echo; stat -c '%s %a' "+path+"; rm -f "+path)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if code != 0 || len(lines) != 2 || lines[0] != "ffd8ff" {
			t.Fatalf("act %v: screenshot %q (exit %d)", inner, out, code)
		}
		var size int
		var mode string
		if _, err := fmt.Sscan(lines[1], &size, &mode); err != nil || size < 2048 || size > api.SandboxScreenshotMaxBytes || mode != "600" {
			t.Fatalf("act %v: screenshot is %q", inner, lines[1])
		}
		t.Logf("act %v: %d ms, screenshot %d bytes, output %q", inner, took.Milliseconds(), size, strings.TrimSpace(string(res.Output)))
	}
	if !strings.Contains(desktopRun(t, m, instance, sandboxID, "window"), "Mousepad") {
		t.Fatal("mousepad lost focus to the actions")
	}
}

func vmResidentMB(inst *Instance) int64 {
	cur, err := readCgroupInt(vmCgroupScope(inst.Lease), "memory.current")
	if err != nil {
		return -1
	}
	return cur >> 20
}

func TestMetalSandboxDesktop(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	staged := os.Getenv("FAAS_TEST_SANDBOX_DESKTOP_BASE")
	if kernel == "" || staged == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_SANDBOX_DESKTOP_BASE (the sandbox-desktop image staged as a drive0)")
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
	cache.SetDriveDeltas(os.Getenv("FAAS_TEST_DRIVE_DELTA") == "1")
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 180*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	ctx := context.Background()
	const account, source = "acct-desktop", "sbx-desktop-1"
	// agentd's commands for a 1280x800 desktop (pkg/agentd desktopCommands).
	req := SandboxWakeRequest{Instance: "sbx-desktop", SandboxID: source, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000,
		Network: api.SandboxNetworkNone, StartCmd: "gregale-desktop start --resolution 1280x800", ReadyCmd: "gregale-desktop wait",
		ReadyTimeout: time.Duration(api.SandboxDesktopReadyTimeoutSec) * time.Second}
	begun := time.Now()
	inst, err := m.WakeSandbox(ctx, req)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	t.Logf("desktop cold boot to ready: %d ms", time.Since(begun).Milliseconds())
	// Where the time went, in guest seconds since boot: when the X socket,
	// each helper's log and the start command's log first appeared.
	breakdown, _ := userExec(t, m, req.Instance, source, `up=$(cut -d' ' -f1 /proc/uptime); boot=$(awk -v n="$(date +%s.%N)" -v u="$up" 'BEGIN{printf "%.3f", n-u}')
for f in /tmp/gregale-start.log /tmp/.X11-unix/X0 /tmp/gregale-desktop/*.log; do
  [ -e "$f" ] && echo "$f $(stat -c %.3W "$f") $(stat -c %.3Y "$f")"; done | awk -v b="$boot" '{w=($2>0?$2:$3); printf "%-40s created +%.2fs  last write +%.2fs\n", $1, w-b, $3-b}'
echo "uptime at check ${up}s"`)
	t.Logf("boot breakdown:\n%s", breakdown)

	if got := strings.TrimSpace(desktopRun(t, m, req.Instance, source, "size")); got != "1280x800" {
		t.Fatalf("size = %q", got)
	}
	shot := desktopScreenshot(t, m, req.Instance, source)
	shotAt := time.Now()
	desktopScreenshot(t, m, req.Instance, source)
	t.Logf("screenshot round trip through exec: %d ms", time.Since(shotAt).Milliseconds())
	clickAt := time.Now()
	desktopRun(t, m, req.Instance, source, "click", "640", "400")
	t.Logf("click round trip through exec: %d ms", time.Since(clickAt).Milliseconds())
	time.Sleep(3 * time.Second)
	t.Logf("idle desktop: VM resident %d MB, screenshot %d bytes", vmResidentMB(inst), shot)

	acted := time.Now()
	desktopRun(t, m, req.Instance, source, "move", "100", "200")
	if got := strings.TrimSpace(desktopRun(t, m, req.Instance, source, "cursor")); got != "100 200" {
		t.Fatalf("cursor = %q", got)
	}
	t.Logf("move + cursor round trip: %d ms", time.Since(acted).Milliseconds())
	desktopRun(t, m, req.Instance, source, "launch", "mousepad")
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(desktopRun(t, m, req.Instance, source, "windows", "--app", "mousepad"), "ousepad") {
		if time.Now().After(deadline) {
			t.Fatal("mousepad opened no window")
		}
		time.Sleep(250 * time.Millisecond)
	}
	time.Sleep(time.Second)
	desktopRun(t, m, req.Instance, source, "type", "--", "'hello from a microVM'")
	if !strings.Contains(desktopRun(t, m, req.Instance, source, "window"), "Mousepad") {
		t.Fatal("mousepad is not focused after typing")
	}
	desktopActions(t, m, req.Instance, source)
	desktopRun(t, m, req.Instance, source, "launch", "chromium", "--", "about:blank")
	deadline = time.Now().Add(60 * time.Second)
	for !strings.Contains(desktopRun(t, m, req.Instance, source, "windows", "--app", "chromium"), "hromium") {
		if time.Now().After(deadline) {
			t.Fatal("chromium opened no window")
		}
		time.Sleep(500 * time.Millisecond)
	}
	time.Sleep(5 * time.Second)
	t.Logf("with Chromium and Mousepad open: VM resident %d MB", vmResidentMB(inst))

	if os.Getenv("FAAS_TEST_DESKTOP_DROP_CACHES") == "1" {
		dropped := time.Now()
		out, code := rootExec(t, m, req.Instance, source, "sync; echo 1 > /proc/sys/vm/drop_caches; grep -E '^(MemFree|Cached):' /proc/meminfo")
		if code != 0 {
			t.Fatalf("drop caches: exit %d %s", code, out)
		}
		t.Logf("dropped the guest's page cache in %d ms:\n%s", time.Since(dropped).Milliseconds(), out)
		time.Sleep(2 * time.Second) // free page reporting hands the pages back
	}
	captured := time.Now()
	forked, err := m.ForkSandbox(ctx, SandboxFork{Instance: req.Instance, SandboxID: source, AccountID: account, CaptureID: uuid.NewString()})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	t.Logf("capture: %d ms, %d MB memory", time.Since(captured).Milliseconds(), forked.Info.MemBytes>>20)
	logStoredObjects(t, snapRoot, "snap", "fork capture")

	fork := req
	fork.Instance, fork.SandboxID = "sbx-desktop-fork", "sbx-desktop-2"
	fork.Snapshot, fork.SessionCapture, fork.ForkedFrom = forked.Snapshot, true, source
	restored := time.Now()
	finst, err := m.WakeSandbox(ctx, fork)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), fork.Instance) })
	if finst.Method != WakeRestore {
		t.Fatalf("the fork cold-booted (%v); want a restore of the capture", finst.Method)
	}
	// The desktop was running when it was captured: nothing starts it again.
	desktopRun(t, m, fork.Instance, fork.SandboxID, "wait")
	t.Logf("restore to a working desktop: %d ms", time.Since(restored).Milliseconds())
	if !strings.Contains(desktopRun(t, m, fork.Instance, fork.SandboxID, "windows"), "Mousepad") {
		t.Fatal("the restored desktop lost mousepad's window")
	}
	desktopScreenshot(t, m, fork.Instance, fork.SandboxID)
	desktopRun(t, m, fork.Instance, fork.SandboxID, "click", "640", "400")
	time.Sleep(3 * time.Second)
	t.Logf("restored desktop: VM resident %d MB", vmResidentMB(finst))
	for _, id := range []string{req.Instance, fork.Instance} {
		if err := m.Destroy(ctx, id); err != nil {
			t.Fatalf("destroy %s: %v", id, err)
		}
	}

	// §3b: the warm snapshot of the shared preset slot — booted, prewarmed with
	// Chromium, everything stopped, then captured — restores and runs the
	// session's own commands at the session's own screen.
	warm := req
	warm.Instance, warm.SandboxID = "sbx-desktop-warm", "sbx-desktop-warm"
	warm.StartCmd, warm.ReadyCmd, warm.ReadyTimeout = "", "", 0
	warmAt := time.Now()
	snap, info, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: storagekey.SandboxSnapshotNamespace(account, false),
		CaptureID: uuid.NewString(), Wake: warm})
	if err != nil {
		t.Fatalf("warm capture: %v", err)
	}
	t.Logf("warm capture (boot, prewarm, snapshot): %d ms, %d MB memory", time.Since(warmAt).Milliseconds(), info.MemBytes>>20)
	session := req
	session.Instance, session.SandboxID, session.Snapshot = "sbx-desktop-session", "sbx-desktop-3", snap
	session.StartCmd = "gregale-desktop start --resolution 1024x768"
	restoredAt := time.Now()
	sinst, err := m.WakeSandbox(ctx, session)
	if err != nil {
		t.Fatalf("warm restore: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), session.Instance) })
	if sinst.Method != WakeRestore {
		t.Fatalf("the session cold-booted (%v); want a restore of the warm snapshot", sinst.Method)
	}
	t.Logf("warm restore to a ready desktop: %d ms", time.Since(restoredAt).Milliseconds())
	if got := strings.TrimSpace(desktopRun(t, m, session.Instance, session.SandboxID, "size")); got != "1024x768" {
		t.Fatalf("restored size = %q", got)
	}
	desktopScreenshot(t, m, session.Instance, session.SandboxID)
	launchedAt := time.Now()
	desktopRun(t, m, session.Instance, session.SandboxID, "launch", "chromium", "--", "about:blank")
	deadline = time.Now().Add(60 * time.Second)
	for !strings.Contains(desktopRun(t, m, session.Instance, session.SandboxID, "windows", "--app", "chromium"), "hromium") {
		if time.Now().After(deadline) {
			t.Fatal("chromium opened no window after the warm restore")
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("chromium window after the warm restore: %d ms", time.Since(launchedAt).Milliseconds())
	time.Sleep(3 * time.Second)
	t.Logf("warm-restored desktop: VM resident %d MB", vmResidentMB(sinst))
}
