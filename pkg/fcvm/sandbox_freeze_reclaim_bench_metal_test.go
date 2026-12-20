//go:build metal

// adr: 20261205174347 §5 — measures what the idle freeze's squeeze and
// compression cost and return for a sandbox session that did work: the
// freeze's duration and CPU, the memory the host holds afterwards, and how
// long the first commands take after the thaw. It compares a plain pause with
// the squeeze and reclaim, and with a reclaim of anonymous memory only,
// interleaved round by round on the same host, and
// asserts nothing about the numbers. It runs only when
// FAAS_TEST_SANDBOX_BENCH is set; the host needs memory-only zswap
// (frozenSwapReady) for the reclaim to compress anything.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// freezeBenchRun is one session's freeze and thaw.
type freezeBenchRun struct {
	freezeMS, squeezeMS, reclaimMS int64
	// hostCPUms is the CPU the freeze cost outside the guest: the test
	// process's own, which is where memory.reclaim's work is charged.
	hostCPUms int64
	// vmCPUms is the VM cgroup's CPU across the freeze (the guest filling
	// and emptying its balloon) and across the thaw and the commands.
	vmFreezeCPUms, vmThawCPUms int64
	beforeMB, afterMB          int64
	firstMS, nodeMS, rereadMS  int64
}

func TestMetalSandboxFreezeReclaimBench(t *testing.T) {
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1 to measure the sandbox freeze")
	}
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	n := 5
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
	}
	sizes := []int{1024, 2048}
	if raw := os.Getenv("FAAS_TEST_SANDBOX_BENCH_RAM_MB"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 512 {
			t.Fatalf("FAAS_TEST_SANDBOX_BENCH_RAM_MB=%q", raw)
		}
		sizes = []int{v}
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	vmm := newMetalVMM(t, 180*time.Second).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	t.Logf("host memory-only swap ready: %v", frozenSwapReady(ParentCgroupFor(api.PlanPro)))

	// The work a session did before it went idle: a 256 MB file written and
	// read back (page cache the guest no longer needs) and a Node process
	// that touched 200 MB and exited (free guest memory the host still
	// backs).
	work := `set -e
dd if=/dev/urandom of=/workspace/blob bs=1M count=256 2>/dev/null
cat /workspace/blob >/dev/null
node -e 'const b=Buffer.alloc(200<<20,1); process.stdout.write(String(b.length))'`
	// FAAS_TEST_SANDBOX_BENCH_WORK=cache-last runs the Node process first, so
	// the memory the session leaves behind is the file's incompressible page
	// cache and not pages Node filled with one byte, which the host's
	// compressed swap stores for nothing. A session measured on bhs-3 on
	// 2026-12-20 that only cached a 100 MB file froze to 150 MB.
	//
	// "light" only caches a 100 MB file and "none" does nothing: sessions
	// whose free memory covers the squeeze's whole target, so the balloon
	// never presses the guest to drop its page cache.
	switch os.Getenv("FAAS_TEST_SANDBOX_BENCH_WORK") {
	case "cache-last":
		work = `set -e
node -e 'const b=Buffer.alloc(200<<20,1); process.stdout.write(String(b.length))'
dd if=/dev/urandom of=/workspace/blob bs=1M count=256 2>/dev/null
cat /workspace/blob >/dev/null`
	case "light":
		work = `set -e
dd if=/dev/urandom of=/workspace/blob bs=1M count=100 2>/dev/null
cat /workspace/blob >/dev/null`
	case "none":
		work = `touch /workspace/blob`
	}
	// FAAS_TEST_SANDBOX_BENCH_DROP_CACHES=1 compares production's freeze
	// with one that first drops the guest's clean page cache.
	compareDrop := os.Getenv("FAAS_TEST_SANDBOX_BENCH_DROP_CACHES") == "1"
	dropCaches := false
	guestMemoryLogged := false
	swapOutsAtStart := hostSwapOuts()

	seq := 0
	// The modes compared: a plain pause; production's squeeze and reclaim;
	// and a plain pause compressed later where it sits, which is what a
	// session frozen below the reclaim watermark gets once the node rises
	// above it (ADR-20261205174347 amendment 3). Its reclaim_ms is that later
	// compression and its "after" charge is the charge after it.
	//
	// A squeeze followed by a reclaim of anonymous memory only
	// (memory.reclaim swappiness=200), to keep the host's page cache of the
	// session's drives, was measured here on 2026-12-20 and was no faster:
	// 986 ms (714–3115) at 1 GB, 2653 ms (2000–3055) at 2 GB.
	//
	// Reading the swapped memory back at the thaw (through /proc/pid/mem,
	// before the guest resumes or behind it) was measured here on 2026-12-20
	// and made the first call slower, 171–204 ms against 113 ms, so the
	// wait after a thaw is not the host's swap-in. A larger squeeze headroom
	// (FAAS_TEST_SANDBOX_BENCH_HEADROOMS) did not shorten it either: 121,
	// 114 and 105 ms at 64, 128 and 256 MiB.
	const (
		modePause = iota
		modeReclaim
		modeLater
	)
	modeNames := []string{"pause only", "squeeze+reclaim", "pause, compress later"}
	// FAAS_TEST_SANDBOX_BENCH_MODES picks modes by number ("0,1").
	picked := map[int]bool{}
	for _, f := range strings.Split(os.Getenv("FAAS_TEST_SANDBOX_BENCH_MODES"), ",") {
		if v, err := strconv.Atoi(strings.TrimSpace(f)); err == nil {
			picked[v] = true
		}
	}
	run := func(ramMB int, mode int) (r freezeBenchRun) {
		t.Helper()
		seq++
		// The squeeze reads balloon statistics, which only a sandbox session
		// VM (an instance named sandbox-…) boots with.
		id := fmt.Sprintf("sandbox-frz-%d", seq)
		req := SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: ramMB, CPUMillicores: 2000, Network: api.SandboxNetworkNone}
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake: %v", err)
		}
		defer func() {
			if err := m.Destroy(ctx, id); err != nil {
				t.Errorf("destroy: %v", err)
			}
		}()
		if out, code := userExec(t, m, id, req.SandboxID, work); code != 0 {
			t.Fatalf("workload exit %d:\n%s", code, out)
		}
		if !guestMemoryLogged {
			guestMemoryLogged = true
			out, _ := userExec(t, m, id, req.SandboxID, `grep -E '^(MemTotal|MemFree|MemAvailable|Cached|Shmem|Unevictable|AnonPages|Slab|KernelStack|PageTables):' /proc/meminfo | tr -s ' ' | tr '\n' ';'; echo; df -m 2>/dev/null | awk '$1=="tmpfs"||$1=="none"||$1=="rootfs"||$1=="overlay"{print $1,$3"MB",$6}' | tr '\n' ';'`)
			t.Logf("guest memory before the freeze: %s", strings.TrimSpace(out))
		}
		// The squeeze sizes its target from the guest's last balloon
		// report; production freezes after SandboxIdleFreezeSec of idle.
		time.Sleep((sandboxBalloonStatsIntervalS + 3) * time.Second)
		scope := vmCgroupScope(inst.Lease)
		r.beforeMB = sandboxChargeMB(t, scope)
		if dropCaches {
			if out, code := rootExec(t, m, id, req.SandboxID, "sync && echo 1 > /proc/sys/vm/drop_caches"); code != 0 {
				t.Fatalf("drop caches exit %d:\n%s", code, out)
			}
		}
		vmCPU, hostCPU := cgroupCPUms(t, scope), processCPUms(t)
		started := time.Now()
		reclaim := mode == modeReclaim
		rep, err := m.Freeze(ctx, id, FreezeOptions{Squeeze: reclaim, Reclaim: reclaim})
		if err != nil {
			t.Fatalf("freeze: %v", err)
		}
		r.squeezeMS, r.reclaimMS = rep.Squeeze.Took.Milliseconds(), rep.Reclaim.Milliseconds()
		if seq <= 2 {
			stat, _ := readCgroupStat(scope)
			swap, _ := os.ReadFile(scope + "/memory.swap.current")
			t.Logf("frozen %s: squeeze target %d reached %d MiB | anon %d zswap %d zswapped %d file %d MB | swap.current %s bytes | host pswpout since start %d pages",
				id, rep.Squeeze.TargetMiB, rep.Squeeze.ReachedMiB, stat["anon"]>>20, stat["zswap"]>>20, stat["zswapped"]>>20, stat["file"]>>20,
				strings.TrimSpace(string(swap)), hostSwapOuts()-swapOutsAtStart)
			cur, _ := os.ReadFile(scope + "/memory.current")
			zcur, _ := os.ReadFile(scope + "/memory.zswap.current")
			var parts []string
			for k, v := range stat {
				if v>>20 > 0 {
					parts = append(parts, fmt.Sprintf("%s=%d", k, v>>20))
				}
			}
			slices.Sort(parts)
			t.Logf("frozen %s: memory.current %s zswap.current %s | stat MB: %s", id, strings.TrimSpace(string(cur)), strings.TrimSpace(string(zcur)), strings.Join(parts, " "))
		}
		r.freezeMS = time.Since(started).Milliseconds()
		if mode == modeLater {
			time.Sleep(2 * time.Second)
			if unchanged := sandboxChargeMB(t, scope); unchanged < r.beforeMB/2 {
				t.Errorf("a plain pause took the charge from %d to %d MB", r.beforeMB, unchanged)
			}
			later, frozen, err := m.CompressFrozen(ctx, id)
			if err != nil || !frozen {
				t.Fatalf("compress frozen: frozen %v, err %v", frozen, err)
			}
			r.reclaimMS = later.Reclaim.Milliseconds()
		}
		r.hostCPUms, r.vmFreezeCPUms = processCPUms(t)-hostCPU, cgroupCPUms(t, scope)-vmCPU
		time.Sleep(2 * time.Second)
		r.afterMB = sandboxChargeMB(t, scope)
		vmCPU = cgroupCPUms(t, scope)
		started = time.Now()
		if err := m.Thaw(ctx, id); err != nil {
			t.Fatalf("thaw: %v", err)
		}
		timed := func(script string) int64 {
			began := time.Now()
			if out, code := userExec(t, m, id, req.SandboxID, script); code != 0 {
				t.Fatalf("%q exit %d:\n%s", script, code, out)
			}
			return time.Since(began).Milliseconds()
		}
		if out, code := userExec(t, m, id, req.SandboxID, "id -u"); code != 0 {
			t.Fatalf("first command exit %d: %s", code, out)
		}
		r.firstMS = time.Since(started).Milliseconds()
		r.nodeMS = timed(`node -e 'process.stdout.write("ok")'`)
		r.rereadMS = timed("cat /workspace/blob >/dev/null")
		r.vmThawCPUms = cgroupCPUms(t, scope) - vmCPU
		return r
	}

	// FAAS_TEST_SANDBOX_BENCH_HEADROOMS ("64,128,256") runs production's
	// freeze once per squeeze headroom instead of the modes: how much of its
	// page cache the guest keeps against what the frozen session weighs.
	var headrooms []int
	for _, f := range strings.Split(os.Getenv("FAAS_TEST_SANDBOX_BENCH_HEADROOMS"), ",") {
		if v, err := strconv.Atoi(strings.TrimSpace(f)); err == nil && v > 0 {
			headrooms = append(headrooms, v)
		}
	}
	if len(headrooms) > 0 {
		modeNames = nil
		for _, h := range headrooms {
			modeNames = append(modeNames, fmt.Sprintf("headroom %d MiB", h))
		}
		defer func(prev int) { squeezeHeadroomMiB = prev }(squeezeHeadroomMiB)
	}
	if compareDrop {
		modeNames = []string{"squeeze+reclaim", "drop caches, same"}
	}
	for _, ramMB := range sizes {
		results := map[int][]freezeBenchRun{}
		for range n {
			for mode := range modeNames {
				if compareDrop {
					dropCaches = mode == 1
					results[mode] = append(results[mode], run(ramMB, modeReclaim))
					continue
				}
				if len(headrooms) > 0 {
					squeezeHeadroomMiB = headrooms[mode]
					results[mode] = append(results[mode], run(ramMB, modeReclaim))
					continue
				}
				if len(picked) == 0 || picked[mode] {
					results[mode] = append(results[mode], run(ramMB, mode))
				}
			}
		}
		t.Logf("%d MB session, %d rounds, median (min–max):", ramMB, n)
		for mode, name := range modeNames {
			rs := results[mode]
			if len(rs) == 0 {
				continue
			}
			col := func(get func(freezeBenchRun) int64) string {
				vals := make([]int64, 0, len(rs))
				for _, r := range rs {
					vals = append(vals, get(r))
				}
				slices.Sort(vals)
				return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
			}
			t.Logf("  %-22s freeze_ms %s | squeeze_ms %s | reclaim_ms %s | host_cpu_ms %s | vm_cpu_freeze_ms %s",
				name, col(func(r freezeBenchRun) int64 { return r.freezeMS }), col(func(r freezeBenchRun) int64 { return r.squeezeMS }),
				col(func(r freezeBenchRun) int64 { return r.reclaimMS }), col(func(r freezeBenchRun) int64 { return r.hostCPUms }),
				col(func(r freezeBenchRun) int64 { return r.vmFreezeCPUms }))
			t.Logf("  %-22s charge_mb before %s after %s | first_ms %s | node_ms %s | reread_ms %s | vm_cpu_thaw_ms %s",
				name, col(func(r freezeBenchRun) int64 { return r.beforeMB }), col(func(r freezeBenchRun) int64 { return r.afterMB }),
				col(func(r freezeBenchRun) int64 { return r.firstMS }), col(func(r freezeBenchRun) int64 { return r.nodeMS }),
				col(func(r freezeBenchRun) int64 { return r.rereadMS }), col(func(r freezeBenchRun) int64 { return r.vmThawCPUms }))
		}
	}
}

// sandboxChargeMB is the memory schedd charges a session for
// (ADR-20261205174347 §4): anonymous, shmem and mapped file pages plus the
// compressed pool.
func sandboxChargeMB(t *testing.T, scope string) int64 {
	t.Helper()
	stat, err := readCgroupStat(scope)
	if err != nil {
		t.Fatalf("read memory.stat: %v", err)
	}
	return (max(stat["anon"]+stat["shmem"], stat["active_anon"]+stat["inactive_anon"]) + stat["file_mapped"] + stat["zswap"]) >> 20
}

func cgroupCPUms(t *testing.T, scope string) int64 {
	t.Helper()
	raw, err := os.ReadFile(scope + "/cpu.stat")
	if err != nil {
		t.Fatalf("read cpu.stat: %v", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "usage_usec" {
			usec, _ := strconv.ParseInt(f[1], 10, 64)
			return usec / 1000
		}
	}
	t.Fatalf("cpu.stat of %s has no usage_usec", scope)
	return 0
}

func processCPUms(t *testing.T) int64 {
	t.Helper()
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		t.Fatal(err)
	}
	return (ru.Utime.Nano() + ru.Stime.Nano()) / int64(time.Millisecond)
}

// hostSwapOuts is the host's count of pages written to a swap device, which
// pages held in compressed swap never are.
func hostSwapOuts() int64 {
	raw, _ := os.ReadFile("/proc/vmstat")
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "pswpout" {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n
		}
	}
	return 0
}
