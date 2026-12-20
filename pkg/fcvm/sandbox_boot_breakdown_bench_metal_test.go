//go:build metal

// adr: 20261128180407 amendment 1 — splits a cold sandbox start into the
// host's share and the guest's: how long WakeSandbox took, how long the
// guest kernel had been up when the session answered its first command, the
// kernel's log with guest-init's stage marks, and the kernel's slow
// initcalls. It boots at two listener poll steps to compare them. It asserts
// nothing; it runs only when FAAS_TEST_SANDBOX_BENCH is set.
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

	const probe = `cut -d' ' -f1 /proc/uptime`
	// Each round boots once per listener poll step, in alternating order, so
	// the host's load of the moment falls on both.
	steps := []time.Duration{executionDialStep, 5 * time.Millisecond}
	wakeMS := map[time.Duration][]int64{}
	guestUpMS := map[time.Duration][]int64{}
	var kernelLog string
	defer func(prev time.Duration) { sandboxListenStep = prev }(sandboxListenStep)
	boot := func(id string) (woke time.Duration, guestUp int64, req SandboxWakeRequest) {
		req = SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkNone}
		began := time.Now()
		if _, err := m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("wake: %v", err)
		}
		woke = time.Since(began)
		out, code := rootExec(t, m, id, req.SandboxID, probe)
		answered := time.Since(began)
		up, err := strconv.ParseFloat(strings.TrimSpace(out), 64)
		if code != 0 || err != nil {
			t.Fatalf("probe exit %d: %q", code, out)
		}
		// The guest's uptime when WakeSandbox returned: its uptime at the
		// probe, less the probe's own round trip.
		return woke, int64(up*1000) - (answered - woke).Milliseconds(), req
	}
	for i := range n {
		for j := range steps {
			step := steps[(i+j)%len(steps)]
			sandboxListenStep = step
			id := fmt.Sprintf("sandbox-boot-%d-%d", i, step.Milliseconds())
			woke, guestUp, req := boot(id)
			wakeMS[step] = append(wakeMS[step], woke.Milliseconds())
			guestUpMS[step] = append(guestUpMS[step], guestUp)
			if kernelLog == "" {
				kernelLog, _ = rootExec(t, m, id, req.SandboxID, "dmesg | grep -E 'guest-init:|EXT4-fs|Run /sbin/init|Freeing unused kernel image \\(initmem|clk: Disabling|virtio_blk.*blocks|Linux version'")
			}
			if err := m.Destroy(ctx, id); err != nil {
				t.Errorf("destroy: %v", err)
			}
		}
	}
	// One more boot with the kernel timing its own initcalls: the ones that
	// took 1 ms or more, slowest first, and their sum.
	sandboxListenStep = executionDialStep
	defer func(prev string) { guestTimerProfile = prev }(guestTimerProfile)
	guestTimerProfile += "initcall_debug log_buf_len=4M "
	_, _, req := boot("sandbox-boot-initcalls")
	initcalls, _ := rootExec(t, m, req.Instance, req.SandboxID,
		`dmesg | sed -n 's/.*initcall \([^ ]*\) returned .* after \([0-9]*\) usecs.*/\2 \1/p' | sort -rn | awk '{s+=$1} $1>=1000{print} END{print s" total_usecs"}'`)
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Errorf("destroy: %v", err)
	}
	col := func(vals []int64) string {
		vals = slices.Clone(vals)
		slices.Sort(vals)
		return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
	}
	t.Logf("cold sandbox start, %d boots per listener poll step, median (min–max) ms:", n)
	for _, step := range steps {
		t.Logf("  poll step %-5s WakeSandbox on the host %s | guest uptime when it returned %s", step, col(wakeMS[step]), col(guestUpMS[step]))
	}
	t.Logf("guest kernel log (first boot):\n%s", kernelLog)
	t.Logf("kernel initcalls of 1 ms or more (usecs, name) and the sum of all:\n%s", initcalls)
}
