//go:build metal

// adr: 20261205174347 §6 and §7 — sessions restored from one warm snapshot
// share its clean pages: each holds at most 60% of the private memory of a
// cold-booted session. The two sets run one after the other, never together.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm/leakcheck"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// The §6 gate: a restored session's private memory is at most
// sandboxWarmPrivateMaxPct of a cold one's, and at least
// sandboxWarmSharedMinPct of the difference is mapped as Shared_Clean, so the
// saving is the snapshot's shared pages and not pages swapped out, unmapped
// or copied per jail.
const (
	sandboxWarmPrivateMaxPct = 60
	sandboxWarmSharedMinPct  = 80
)

// warmDensitySample is what one live session costs the host.
type warmDensitySample struct{ private, sharedClean, charge []int64 }

func TestMetalSandboxWarmSnapshotSharing(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" || kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1, FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	n := 20
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_DENSITY_VMS")); err == nil && v > 1 {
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
	vmm := newMetalVMM(t, 180*time.Second).WithStorage(store).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	machine := func(id string) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-density", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, Network: api.SandboxNetworkRegistries}
	}

	// run starts n live sessions and samples them twice: after their first
	// command, and after each has started node and written 16 MB.
	run := func(name string, snap *Snapshot, want WakeMethod) (idle, worked warmDensitySample) {
		var reqs []SandboxWakeRequest
		var scopes []string
		var ready []int64
		seen := map[string]string{}
		for i := range n {
			req := machine(fmt.Sprintf("sbx-%s-%d", name, i))
			req.Snapshot = snap
			begun := time.Now()
			inst, err := m.WakeSandbox(ctx, req)
			if err != nil {
				t.Fatalf("%s: wake: %v", req.Instance, err)
			}
			ready = append(ready, time.Since(begun).Milliseconds())
			t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
			if inst.Method != want {
				t.Fatalf("%s woke by %s, want %s: %q (%s)", req.Instance, inst.Method, want, inst.RestoreError, inst.RestoreFallbackReason)
			}
			out, code := userExec(t, m, req.Instance, req.SandboxID, `head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n'`)
			if code != 0 || len(out) != 32 {
				t.Fatalf("%s: random bytes %q exit %d", req.Instance, out, code)
			}
			// Invariant 5: nothing of a session's identity repeats.
			for _, id := range []string{"rand " + out, "ip " + inst.Lease.HostIP.String(), "netns " + inst.Net.Netns, fmt.Sprintf("uid %d", inst.Lease.UID)} {
				if other, dup := seen[id]; dup {
					t.Fatalf("%s and %s share %s", req.Instance, other, id)
				}
				seen[id] = req.Instance
			}
			reqs, scopes = append(reqs, req), append(scopes, vmCgroupScope(inst.Lease))
		}
		sample := func() (s warmDensitySample) {
			time.Sleep(3 * time.Second)
			for _, scope := range scopes {
				kb := scopeSmapsKB(scope)
				if kb["Rss"] == 0 {
					t.Fatalf("no smaps for %s", scope)
				}
				charge, ok := leakcheck.StatCharge(filepath.Join(scope, "memory.stat"))
				if !ok {
					t.Fatalf("no memory.stat charge for %s", scope)
				}
				s.private = append(s.private, (kb["Private_Clean"]+kb["Private_Dirty"])>>10)
				s.sharedClean = append(s.sharedClean, kb["Shared_Clean"]>>10)
				s.charge = append(s.charge, charge>>20)
			}
			return s
		}
		idle = sample()
		for _, req := range reqs {
			out, code := userExec(t, m, req.Instance, req.SandboxID, `node -e 'console.log(1)' && head -c 16777216 /dev/urandom > /workspace/data && echo ok`)
			if code != 0 || !strings.Contains(out, "ok") {
				t.Fatalf("%s: work: %q exit %d", req.Instance, out, code)
			}
		}
		worked = sample()
		for _, req := range reqs {
			if err := m.Destroy(ctx, req.Instance); err != nil {
				t.Fatalf("%s: destroy: %v", req.Instance, err)
			}
		}
		t.Logf("%s: %d live sessions, ready p50 %d ms p95 %d ms", name, n, benchPct(ready, 50), benchPct(ready, 95))
		return idle, worked
	}

	coldIdle, coldWorked := run("cold", nil, WakeColdBoot)
	snap, info, err := m.CaptureSandboxSnapshot(ctx, SandboxCapture{Namespace: "sandbox-preset-density", CaptureID: "density", Wake: machine("sbx-density-capture")})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	t.Logf("snapshot memory file %d MB", info.MemBytes>>20)
	warmIdle, warmWorked := run("warm", snap, WakeRestore)

	line := func(name string, s warmDensitySample) {
		t.Logf("%-12s private p50 %d MB (max %d) | shared clean p50 %d MB | cgroup charge p50 %d MB (max %d)", name,
			benchPct(s.private, 50), slices.Max(s.private), benchPct(s.sharedClean, 50), benchPct(s.charge, 50), slices.Max(s.charge))
	}
	line("cold idle", coldIdle)
	line("warm idle", warmIdle)
	line("cold worked", coldWorked)
	line("warm worked", warmWorked)
	for _, c := range []struct {
		name       string
		cold, warm warmDensitySample
	}{{"idle", coldIdle, warmIdle}, {"worked", coldWorked, warmWorked}} {
		cold, warm := benchPct(c.cold.private, 50), benchPct(c.warm.private, 50)
		t.Logf("%s: a restored session's private memory is %d%% of a cold one's", c.name, warm*100/max(cold, 1))
		if warm*100 > cold*sandboxWarmPrivateMaxPct {
			t.Errorf("%s: restored sessions hold %d MB private against %d MB cold, above %d%%", c.name, warm, cold, sandboxWarmPrivateMaxPct)
		}
		if shared := benchPct(c.warm.sharedClean, 50); shared*100 < (cold-warm)*sandboxWarmSharedMinPct {
			t.Errorf("%s: restored sessions map %d MB Shared_Clean, under %d%% of the %d MB they save", c.name, shared, sandboxWarmSharedMinPct, cold-warm)
		}
	}
}
