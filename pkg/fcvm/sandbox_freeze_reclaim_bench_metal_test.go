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
	"errors"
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
	const work = `set -e
dd if=/dev/urandom of=/workspace/blob bs=1M count=256 2>/dev/null
cat /workspace/blob >/dev/null
node -e 'const b=Buffer.alloc(200<<20,1); process.stdout.write(String(b.length))'`

	seq := 0
	// The modes compared: a plain pause, production's squeeze and reclaim,
	// and a squeeze followed by a reclaim of anonymous memory only, which
	// leaves the host's page cache of the session's drives in place.
	const (
		modePause = iota
		modeReclaim
		modeAnonOnly
	)
	modeNames := []string{"pause only", "squeeze+reclaim", "squeeze+anon"}
	run := func(ramMB int, mode int) freezeBenchRun {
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
		// The squeeze sizes its target from the guest's last balloon
		// report; production freezes after SandboxIdleFreezeSec of idle.
		time.Sleep((sandboxBalloonStatsIntervalS + 3) * time.Second)
		scope := vmCgroupScope(inst.Lease)
		var r freezeBenchRun
		r.beforeMB = sandboxChargeMB(t, scope)
		vmCPU, hostCPU := cgroupCPUms(t, scope), processCPUms(t)
		started := time.Now()
		rep, err := m.Freeze(ctx, id, FreezeOptions{Squeeze: mode != modePause, Reclaim: mode == modeReclaim})
		if err != nil {
			t.Fatalf("freeze: %v", err)
		}
		r.squeezeMS, r.reclaimMS = rep.Squeeze.Took.Milliseconds(), rep.Reclaim.Milliseconds()
		if mode == modeAnonOnly {
			r.reclaimMS = reclaimAnonOnly(t, scope).Milliseconds()
		}
		r.freezeMS = time.Since(started).Milliseconds()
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

	for _, ramMB := range sizes {
		results := map[int][]freezeBenchRun{}
		for range n {
			for mode := range modeNames {
				results[mode] = append(results[mode], run(ramMB, mode))
			}
		}
		t.Logf("%d MB session, %d rounds, median (min–max):", ramMB, n)
		for mode, name := range modeNames {
			rs := results[mode]
			col := func(get func(freezeBenchRun) int64) string {
				vals := make([]int64, 0, len(rs))
				for _, r := range rs {
					vals = append(vals, get(r))
				}
				slices.Sort(vals)
				return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
			}
			t.Logf("  %-16s freeze_ms %s | squeeze_ms %s | reclaim_ms %s | host_cpu_ms %s | vm_cpu_freeze_ms %s",
				name, col(func(r freezeBenchRun) int64 { return r.freezeMS }), col(func(r freezeBenchRun) int64 { return r.squeezeMS }),
				col(func(r freezeBenchRun) int64 { return r.reclaimMS }), col(func(r freezeBenchRun) int64 { return r.hostCPUms }),
				col(func(r freezeBenchRun) int64 { return r.vmFreezeCPUms }))
			t.Logf("  %-16s charge_mb before %s after %s | first_ms %s | node_ms %s | reread_ms %s | vm_cpu_thaw_ms %s",
				name, col(func(r freezeBenchRun) int64 { return r.beforeMB }), col(func(r freezeBenchRun) int64 { return r.afterMB }),
				col(func(r freezeBenchRun) int64 { return r.firstMS }), col(func(r freezeBenchRun) int64 { return r.nodeMS }),
				col(func(r freezeBenchRun) int64 { return r.rereadMS }), col(func(r freezeBenchRun) int64 { return r.vmThawCPUms }))
		}
	}
}

// reclaimAnonOnly moves a frozen VM's anonymous and shmem pages to swap and
// leaves its file pages: memory.reclaim's swappiness=200 takes anonymous
// memory only. It keeps to ReclaimVMMemory's chunks and budget.
func reclaimAnonOnly(t *testing.T, scope string) time.Duration {
	t.Helper()
	stat, err := readCgroupStat(scope)
	if err != nil {
		t.Fatal(err)
	}
	target := stat["anon"] + stat["shmem"]
	started := time.Now()
	deadline := started.Add(reclaimBudget)
	for requested := int64(0); requested < target; {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		n := min(int64(reclaimChunkBytes), target-requested)
		err := writeWithDeadline(scope+"/memory.reclaim", strconv.FormatInt(n, 10)+" swappiness=200", remaining)
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			break
		}
		if err != nil {
			t.Fatalf("anon-only reclaim: %v", err)
		}
		requested += n
	}
	return time.Since(started)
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
	return (stat["anon"] + stat["shmem"] + stat["file_mapped"] + stat["zswap"]) >> 20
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
