//go:build metal

// adr: 20261116182615 §2 — what a browser or docker session gains from a
// warm snapshot, and from one whose capture first read the program's files
// into the guest's page cache. It asserts nothing about the numbers and runs
// only when FAAS_TEST_SANDBOX_BENCH is set.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// dockerFilesPrewarm reads the engine's binaries, and starts nothing.
const dockerFilesPrewarm = `cat /usr/local/bin/dockerd /usr/local/bin/containerd /usr/local/bin/containerd-shim-runc-v2 /usr/local/bin/runc /usr/local/bin/docker > /dev/null`

func TestMetalSandboxPrewarmBench(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_DOCKER_BASE")
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" || kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1, FAAS_TEST_KERNEL and FAAS_TEST_DOCKER_BASE (an agent base with the browser and Docker)")
	}
	n := 8
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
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
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(store).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil).WithCaptureRunner(wire.ExecRunner{})
	m.WithSandboxWebNodeEgress(true)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	machine := func(id string, ramMB int, network string) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox", Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 2, MemSizeMiB: ramMB, CPUMillicores: 2000, Network: network}
	}
	// captureAfter is CaptureSandboxSnapshot with prewarm in place of the
	// shape's own.
	captureAfter := func(req SandboxWakeRequest, name, prewarm string) *Snapshot {
		req.warmCapture = true
		if _, err := m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("%s: capture boot: %v", name, err)
		}
		defer func() { _ = m.Destroy(ctx, req.Instance) }()
		if err := vmm.WaitSandboxReady(ctx, req.Instance, agentRunReadyWindow); err != nil {
			t.Fatal(err)
		}
		if out, code := rootExec(t, m, req.Instance, req.SandboxID, prewarm); code != 0 {
			t.Fatalf("%s: prewarm exit %d: %s", name, code, out)
		}
		key := state.SnapshotCaptureMemKey("sandbox-prewarm-bench", "", name)
		vmstate := state.SnapshotVMStateKey(state.Snapshot{StorageKey: key})
		info, err := m.WarmSnapshot(ctx, req.Instance, SnapshotSpec{StorageKey: key, VMStateStorageKey: vmstate})
		if err != nil {
			t.Fatalf("%s: capture: %v", name, err)
		}
		return &Snapshot{StorageKey: key, VMStateStorageKey: vmstate, FCVersion: os.Getenv("FAAS_TEST_FC_VERSION"), MemBytes: info.MemBytes}
	}
	capture := func(req SandboxWakeRequest, name string) *Snapshot {
		snap, _, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-prewarm-bench", CaptureID: name, Wake: req})
		if err != nil {
			t.Fatalf("%s: capture: %v", name, err)
		}
		return snap
	}
	type variant struct {
		name        string
		snap        *Snapshot
		ready, anon []int64
	}
	bench := func(name string, req func(id string) SandboxWakeRequest, variants []*variant) {
		for i := range n {
			for j := range variants {
				v := variants[(i+j)%len(variants)]
				r := req(fmt.Sprintf("sbx-pw-%s-%d-%d", name, i, (i+j)%len(variants)))
				r.Snapshot = v.snap
				begun := time.Now()
				inst, err := m.WakeSandbox(ctx, r)
				if err != nil {
					t.Fatalf("%s %s: %v", name, v.name, err)
				}
				v.ready = append(v.ready, time.Since(begun).Milliseconds())
				if (v.snap != nil) != (inst.Method == WakeRestore) {
					t.Fatalf("%s %s woke by %s: %q", name, v.name, inst.Method, inst.RestoreError)
				}
				v.anon = append(v.anon, scopeSmapsKB(vmCgroupScope(inst.Lease))["Anonymous"]>>10)
				if err := m.Destroy(ctx, r.Instance); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, v := range variants {
			t.Logf("%-8s %-24s ready p50 %4d ms (min %d, max %d) | anonymous p50 %d MB", name, v.name, benchPct(v.ready, 50), slices.Min(v.ready), slices.Max(v.ready), benchPct(v.anon, 50))
		}
	}

	t.Run("browser", func(t *testing.T) {
		shape := func(id string) SandboxWakeRequest {
			r := machine(id, 2048, api.SandboxNetworkWeb)
			r.Browser = true
			return r
		}
		plain := machine("sbx-pw-bplain", 2048, api.SandboxNetworkWeb)
		bench("browser", shape, []*variant{{name: "cold"}, {name: "plain snapshot", snap: capture(plain, "browser-plain")},
			{name: "browser snapshot", snap: capture(shape("sbx-pw-bwarm"), "browser-warm")}})
	})
	t.Run("docker", func(t *testing.T) {
		shape := func(id string) SandboxWakeRequest {
			r := machine(id, 1024, api.SandboxNetworkRegistries)
			r.Docker = true
			return r
		}
		bench("docker", shape, []*variant{{name: "cold"}, {name: "plain snapshot", snap: capture(machine("sbx-pw-dplain", 1024, api.SandboxNetworkRegistries), "docker-plain")},
			{name: "docker files snapshot", snap: captureAfter(machine("sbx-pw-dwarm", 1024, api.SandboxNetworkRegistries), "docker-warm", dockerFilesPrewarm)}})
	})
}
