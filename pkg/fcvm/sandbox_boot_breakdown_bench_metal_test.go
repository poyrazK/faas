//go:build metal

// adr: 20261128180407 amendment 1 — splits a cold sandbox start into the
// host's share and the guest's: how long WakeSandbox took, how long the
// guest kernel had been up when the session answered its first command, when
// the kernel handed over to guest-init, and the kernel's own log around
// that. It asserts nothing; it runs only when FAAS_TEST_SANDBOX_BENCH is set.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxBootBreakdownBench(t *testing.T) {
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1 to measure the sandbox boot")
	}
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	n := 8
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	vmm := newMetalVMM(t, 180*time.Second).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	layer := sandboxRootLayer(t)

	// One line: the guest's uptime now, PID 1's start in clock ticks since
	// boot (field 22 of /proc/1/stat), and the tick rate.
	const probe = `echo "$(cut -d' ' -f1 /proc/uptime) $(cut -d' ' -f22 /proc/1/stat) $(getconf CLK_TCK)"`
	var wakeMS, guestUpMS, initStartMS []int64
	var kernelLog string
	for i := range n {
		id := fmt.Sprintf("sandbox-boot-%d", i)
		req := SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkNone}
		began := time.Now()
		if _, err := m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("wake: %v", err)
		}
		woke := time.Since(began)
		out, code := rootExec(t, m, id, req.SandboxID, probe)
		answered := time.Since(began)
		f := strings.Fields(out)
		if code != 0 || len(f) != 3 {
			t.Fatalf("probe exit %d: %q", code, out)
		}
		up, _ := strconv.ParseFloat(f[0], 64)
		ticks, _ := strconv.ParseFloat(f[1], 64)
		hz, _ := strconv.ParseFloat(f[2], 64)
		wakeMS = append(wakeMS, woke.Milliseconds())
		// The guest's uptime when WakeSandbox returned: its uptime at the
		// probe, less the probe's own round trip.
		guestUpMS = append(guestUpMS, int64(up*1000)-(answered-woke).Milliseconds())
		initStartMS = append(initStartMS, int64(ticks/hz*1000))
		if i == 0 {
			kernelLog, _ = rootExec(t, m, id, req.SandboxID, "dmesg | grep -E 'guest-init:|EXT4-fs|Run /sbin/init|Freeing unused kernel image \\(initmem|clk: Disabling|virtio_blk.*blocks|Linux version'")
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}
	col := func(vals []int64) string {
		vals = slices.Clone(vals)
		slices.Sort(vals)
		return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
	}
	t.Logf("cold sandbox start, %d boots, median (min–max) ms:", n)
	t.Logf("  WakeSandbox on the host        %s", col(wakeMS))
	t.Logf("  guest uptime when it returned  %s", col(guestUpMS))
	t.Logf("  kernel up to guest-init start  %s", col(initStartMS))
	t.Logf("guest kernel log (first boot):\n%s", kernelLog)
}
