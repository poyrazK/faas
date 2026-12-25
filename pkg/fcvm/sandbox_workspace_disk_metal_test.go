//go:build metal

// adr: 20261027090013 rollout item 18 (amendment "workspace disk") — an
// ephemeral session's drive1 grows to its plan's workspace after a cold boot
// and after a warm restore (Firecracker rescans the drive, guest-init grows
// ext4 online), a warm capture keeps the layer's size, and a node below the
// free-disk floor refuses the session for capacity.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxWorkspaceDisk(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(store)
	if err := vmm.SetSandboxMinFreeDiskGB(0); err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	// As vmmd wires them.
	m.WithLivenessSink(func(_ context.Context, instance, reason string) {
		t.Errorf("a session VM was reported to schedd: %s %s", instance, reason)
	})
	vmm.WithProcessExitAttemptSink(m.ProcessExitedAttempt)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	machine := func(instance string, plan api.Plan) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: instance, SandboxID: instance + "-session", AccountID: "acct-sandbox", Plan: plan,
			BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, Network: api.SandboxNetworkNone}
	}
	wake := func(t *testing.T, req SandboxWakeRequest, method WakeMethod) {
		t.Helper()
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake %s: %v", req.Instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		if inst.Method != method {
			t.Fatalf("%s woke by %s, want %s: %q (%s)", req.Instance, inst.Method, method, inst.RestoreError, inst.RestoreFallbackReason)
		}
	}
	// workspaceBytes is /workspace's filesystem size as the guest sees it.
	workspaceBytes := func(t *testing.T, instance string) int64 {
		t.Helper()
		out, code := userExec(t, m, instance, instance+"-session",
			`python3 -c 'import os; s = os.statvfs("/workspace"); print(s.f_blocks * s.f_frsize)'`)
		var size int64
		if _, err := fmt.Sscan(strings.TrimSpace(out), &size); code != 0 || err != nil {
			t.Fatalf("%s: df %q exit %d", instance, out, code)
		}
		return size
	}
	// near reports a filesystem of roughly mb: ext4 keeps a few percent for
	// its journal and metadata.
	near := func(size int64, mb int) bool {
		want := int64(mb) << 20
		return size > want*90/100 && size <= want
	}

	t.Run("a cold-booted session has its plan's workspace and can fill past 512 MB", func(t *testing.T) {
		req := machine("sbx-disk-cold", api.PlanPro)
		wake(t, req, WakeColdBoot)
		size := workspaceBytes(t, req.Instance)
		if !near(size, api.SandboxWorkspaceMaxMB[api.PlanPro.PlanIndex()]) {
			t.Fatalf("pro workspace = %d bytes, want about %d MB", size, api.SandboxWorkspaceMaxMB[api.PlanPro.PlanIndex()])
		}
		scope := filepath.Join(cgroupRoot, tenantCgroupParent(Lease{Plan: api.PlanPro, Instance: req.Instance}), PerInstanceScope(req.Instance))
		if high, ok := readMemoryHigh(scope); !ok || high >= int64(api.AppVMMemoryMaxMB(1024))<<20 {
			t.Fatalf("memory.high = %d (set %v), want below memory.max", high, ok)
		}
		out, code, err := tryExec(m, req.Instance, req.Instance+"-session", "user",
			"dd if=/dev/zero of=/workspace/big bs=1M count=1536 conv=fsync status=none && du -m /workspace/big | cut -f1")
		// du rounds up and counts the file's extent blocks, so 1536 MB of
		// data reads as 1536 or 1537.
		var mb int
		if _, serr := fmt.Sscan(strings.TrimSpace(out), &mb); err != nil || code != 0 || serr != nil || mb < 1536 {
			diag, _, derr := tryExec(m, req.Instance, req.Instance+"-session", "root",
				"df -k /workspace /; ls -la /workspace; dmesg | tail -40")
			t.Fatalf("writing 1.5 GB: %q exit %d err %v\nafter:\n%s (diag err %v)", out, code, err, diag, derr)
		}
	})

	// adr: 20261116191801 amendment "headroom scales with RAM" — memory.high
	// must throttle a large VM's disk writes before memory.max kills it. A
	// full guest whose writes a slow disk leaves under writeback is what the
	// kernel killed on prod; at the old fixed 24 MB this dies within 10 s.
	t.Run("a full 2 GB session writing to a slow disk lives", func(t *testing.T) {
		req := machine("sbx-disk-2gb", api.PlanPro)
		req.MemSizeMiB, req.VcpuCount, req.CPUMillicores = 2048, 2, 2000
		wake(t, req, WakeColdBoot)
		scope := filepath.Join(cgroupRoot, tenantCgroupParent(Lease{Plan: api.PlanPro, Instance: req.Instance}), PerInstanceScope(req.Instance))
		slowScopeWrites(t, scope, snapRoot, 30<<20)
		out, code, err := tryExec(m, req.Instance, req.Instance+"-session", "root",
			`python3 -c 'import time; b = bytearray(1638 << 20); time.sleep(110)' & sleep 6; cd /workspace; pids=; `+
				`for i in 1 2 3 4; do dd if=/dev/zero of=f$i bs=4M count=100 status=none & pids="$pids $!"; done; wait $pids; sync; echo written`)
		peak, _ := os.ReadFile(filepath.Join(scope, "memory.peak"))     //nolint:forbidigo // the test's own cgroup scope
		events, _ := os.ReadFile(filepath.Join(scope, "memory.events")) //nolint:forbidigo // the test's own cgroup scope
		t.Logf("memory.peak %s of %d, events %q", strings.TrimSpace(string(peak)), api.AppVMMemoryMaxMB(2048)<<20, events)
		if err != nil || code != 0 || !strings.Contains(out, "written") {
			t.Fatalf("writing 1.6 GB: %q exit %d err %v", out, code, err)
		}
	})

	t.Run("a session whose VM process dies is told so at once", func(t *testing.T) {
		req := machine("sbx-disk-killed", api.PlanPro)
		wake(t, req, WakeColdBoot)
		ended := m.SandboxVMEnded(req.Instance)
		scope := filepath.Join(cgroupRoot, tenantCgroupParent(Lease{Plan: api.PlanPro, Instance: req.Instance}), PerInstanceScope(req.Instance))
		select {
		case <-ended:
			t.Fatal("a running VM reads as ended")
		default:
		}
		// As the kernel's OOM kill does: every process of the scope.
		if err := os.WriteFile(filepath.Join(scope, "cgroup.kill"), []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatal("the exit of the VM process was not reported within 5 s")
		}
	})

	t.Run("a cold-booted template's start command has the whole workspace", func(t *testing.T) {
		// 700 MB does not fit the 512 MB layer: the ready command passes
		// only if guest-init grew the filesystem before the start command.
		req := machine("sbx-disk-template", api.PlanHobby)
		req.LayerKey = sandboxLayerWithManifest(t, `{"kind":"sandbox","version":2,`+
			`"start_cmd":"dd if=/dev/zero of=/workspace/model bs=1M count=700 conv=fsync status=none && touch /workspace/started",`+
			`"ready_cmd":"test -e /workspace/started","ready_timeout_ms":120000}`)
		req.ReadyTimeout = 150 * time.Second
		wake(t, req, WakeColdBoot)
		if size := workspaceBytes(t, req.Instance); !near(size, api.SandboxWorkspaceMaxMB[api.PlanHobby.PlanIndex()]) {
			t.Fatalf("template workspace = %d bytes", size)
		}
	})

	t.Run("one warm capture keeps 512 MB and each restore grows to its own plan", func(t *testing.T) {
		snap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-disk-metal", CaptureID: "capture-1",
			Wake: machine("sbx-disk-capture", api.PlanPro)})
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		for _, plan := range []api.Plan{api.PlanHobby, api.PlanScale} {
			req := machine("sbx-disk-"+string(plan), plan)
			req.Snapshot = snap
			begun := time.Now()
			wake(t, req, WakeRestore)
			size := workspaceBytes(t, req.Instance)
			mb := api.SandboxWorkspaceMaxMB[plan.PlanIndex()]
			if !near(size, mb) {
				t.Fatalf("%s restore: workspace = %d bytes, want about %d MB (did the rescan or the resize fail?)", plan, size, mb)
			}
			t.Logf("%s: restored with a %d MB workspace in %d ms", plan, size>>20, time.Since(begun).Milliseconds())
		}
	})

	t.Run("a node below the free-disk floor refuses the session for capacity", func(t *testing.T) {
		if err := vmm.SetSandboxMinFreeDiskGB(api.SandboxNodeMinFreeDiskGBMax); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = vmm.SetSandboxMinFreeDiskGB(0) })
		req := machine("sbx-disk-floor", api.PlanHobby)
		_, err := m.WakeSandbox(ctx, req)
		_ = m.Destroy(context.Background(), req.Instance)
		if !errors.Is(err, ErrSandboxDiskLow) {
			t.Fatalf("wake below the floor = %v, want ErrSandboxDiskLow", err)
		}
		if m.LiveCount() != 0 {
			t.Fatalf("a refused session left %d VMs", m.LiveCount())
		}
	})
}

// tryExec runs script in the session as user and returns an error instead of
// failing the test, so a failure can still be diagnosed.
func tryExec(m *Manager, instance, sandboxID, user, script string) (string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	conn, err := m.DialSandboxSession(ctx, instance, sandboxID)
	if err != nil {
		return "", -1, err
	}
	defer func() { _ = conn.Close() }()
	var out strings.Builder
	var result sandboxproto.ExecResult
	req := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", script}, RunAs: user,
		TimeoutMillis: 120_000, MaxOutputBytes: 1 << 20}
	err = sandboxproto.Do(ctx, conn, req, func(_ uint32, body []byte) error {
		out.Write(body)
		return nil
	}, &result)
	return out.String(), result.ExitCode, err
}

// slowScopeWrites limits a scope's writes to the disk holding path, so the
// VM's page cache stays under writeback. Where the io controller cannot be
// enabled or the disk is a partition, the test runs at full speed.
func slowScopeWrites(t *testing.T, scope, path string, bytesPerSec int) {
	t.Helper()
	var parents []string
	for dir := filepath.Dir(scope); dir != filepath.Dir(cgroupRoot); dir = filepath.Dir(dir) {
		parents = append(parents, filepath.Join(dir, "cgroup.subtree_control"))
	}
	// Outermost first: a parent enables io before its child can.
	for _, control := range slices.Backward(parents) {
		now, err := os.ReadFile(control) //nolint:forbidigo // the host's cgroup tree
		if err != nil || slices.Contains(strings.Fields(string(now)), "io") {
			continue
		}
		if err := os.WriteFile(control, []byte("+io"), 0o644); err == nil {
			t.Cleanup(func() { _ = os.WriteFile(control, []byte("-io"), 0o644) })
		}
	}
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	limit := fmt.Sprintf("%d:%d wbps=%d", unix.Major(st.Dev), unix.Minor(st.Dev), bytesPerSec)
	if err := os.WriteFile(filepath.Join(scope, "io.max"), []byte(limit), 0o644); err != nil {
		t.Logf("writes run at full speed: %v", err)
	}
}
