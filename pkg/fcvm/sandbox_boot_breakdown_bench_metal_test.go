//go:build metal

// adr: 20261128180407 amendment 1 — splits a cold sandbox start into the
// host's share and the guest's: how long WakeSandbox took, how long the
// guest kernel had been up when the session answered its first command, the
// kernel's log with guest-init's stage marks, and the kernel's slow
// initcalls. It boots with and without extra kernel arguments to compare them. It asserts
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
	// Each round boots once per variant, in alternating order, so the host's
	// load of the moment falls on both: the production kernel arguments, and
	// those plus FAAS_TEST_SANDBOX_BENCH_ARGS (default "max_loop=0").
	//
	// Measured 2026-12-20 on the test host, 30 boots each: max_loop=0 took
	// 8 ms off the kernel's own boot (146 against 154 ms to guest-init) but
	// the session was ready no sooner (279 against 284 ms, spread 258-401),
	// and waiting for the listener with a 25 ms dial and a 5 ms pause instead
	// of 200 ms and 20 ms changed nothing either (566 against 575 ms). Neither
	// was adopted.
	extra := "max_loop=0"
	if v := os.Getenv("FAAS_TEST_SANDBOX_BENCH_ARGS"); v != "" {
		extra = v
	}
	type variant struct{ name, args string }
	variants := []variant{{"baseline", ""}, {extra, extra}}
	wakeMS := map[string][]int64{}
	guestUpMS := map[string][]int64{}
	initMS := map[string][]int64{}
	// Each baseline boot's kernel-log milestones, in guest uptime ms: when
	// the kernel ran guest-init, each of guest-init's stage marks, and the
	// workspace filesystem's online resize.
	stageMS := map[string][]int64{}
	var stageOrder []string
	var kernelLog, loopCheck string
	baseProfile := guestTimerProfile
	defer func() { guestTimerProfile = baseProfile }()
	boot := func(id, args string) (woke time.Duration, guestUp int64, req SandboxWakeRequest) {
		guestTimerProfile = baseProfile
		if args != "" {
			guestTimerProfile += args + " "
		}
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
		for j := range variants {
			v := variants[(i+j)%len(variants)]
			id := fmt.Sprintf("sandbox-boot-%d-%d", i, (i+j)%len(variants))
			woke, guestUp, req := boot(id, v.args)
			wakeMS[v.name] = append(wakeMS[v.name], woke.Milliseconds())
			guestUpMS[v.name] = append(guestUpMS[v.name], guestUp)
			// When the kernel started guest-init and when guest-init was
			// ready, from the kernel's own log.
			if out, _ := rootExec(t, m, id, req.SandboxID, `dmesg | sed -n 's/^\[ *\([0-9.]*\)\] guest-init: stage sandbox-ready.*/\1/p'`); out != "" {
				if sec, err := strconv.ParseFloat(strings.TrimSpace(out), 64); err == nil {
					initMS[v.name] = append(initMS[v.name], int64(sec*1000))
				}
			}
			if v.name == "baseline" {
				out, _ := rootExec(t, m, id, req.SandboxID, `dmesg | sed -n -e 's/^\[ *\([0-9.]*\)\] Run \/sbin\/init.*/\1 run-init/p' -e 's/^\[ *\([0-9.]*\)\] guest-init: stage \([a-z0-9-]*\).*/\1 \2/p' -e 's/^\[ *\([0-9.]*\)\] EXT4-fs (vdb): resizing filesystem from \([0-9]*\) to \([0-9]*\) .*/\1 resize-\2-\3/p' -e 's/^\[ *\([0-9.]*\)\] EXT4-fs (vdb): resized filesystem.*/\1 resized/p'`)
				for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
					at, name, ok := strings.Cut(line, " ")
					sec, err := strconv.ParseFloat(at, 64)
					if !ok || err != nil {
						continue
					}
					if strings.HasPrefix(name, "resize-") {
						name = "resize-start"
					}
					if _, seen := stageMS[name]; !seen {
						stageOrder = append(stageOrder, name)
					}
					stageMS[name] = append(stageMS[name], int64(sec*1000))
				}
			}
			if v.name == "baseline" && kernelLog == "" {
				kernelLog, _ = rootExec(t, m, id, req.SandboxID, "dmesg | grep -E 'guest-init:|EXT4-fs|Run /sbin/init|Freeing unused kernel image \\(initmem|clk: Disabling|virtio_blk.*blocks|Linux version|vsock'")
			}
			if v.args != "" && loopCheck == "" {
				// Loop devices must still come on demand.
				loopCheck, _ = rootExec(t, m, id, req.SandboxID, `echo "loop devices at boot: $(ls /dev/loop[0-9]* 2>/dev/null | wc -l)"; ls -l /dev/loop-control; truncate -s 8M /tmp/l.img; dev=$(losetup -f) && losetup "$dev" /tmp/l.img && echo "attached $dev: $(losetup -a)" && losetup -d "$dev" && echo detached; echo "exit $?"`)
			}
			if err := m.Destroy(ctx, id); err != nil {
				t.Errorf("destroy: %v", err)
			}
		}
	}
	// One more boot with the kernel timing its own initcalls: the ones that
	// took 1 ms or more, slowest first, and their sum.
	_, _, req := boot("sandbox-boot-initcalls", "initcall_debug log_buf_len=4M")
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
	t.Logf("cold sandbox start, %d boots per variant, median (min–max) ms:", n)
	for _, v := range variants {
		t.Logf("  %-22s WakeSandbox on the host %s | guest uptime when it returned %s | guest uptime at sandbox-ready %s", v.name, col(wakeMS[v.name]), col(guestUpMS[v.name]), col(initMS[v.name]))
	}
	t.Logf("baseline boots, guest uptime at each milestone, median (min–max) ms:")
	for _, name := range stageOrder {
		t.Logf("  %-22s %s (n=%d)", name, col(stageMS[name]), len(stageMS[name]))
	}
	t.Logf("guest kernel log (first baseline boot):\n%s", kernelLog)
	t.Logf("loop devices with %q:\n%s", extra, loopCheck)
	t.Logf("kernel initcalls of 1 ms or more (usecs, name) and the sum of all:\n%s", initcalls)
}
