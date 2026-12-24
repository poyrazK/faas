//go:build metal

// adr: 20261205174347 amendment 8 — measures how long a call takes on a
// fully compressed sandbox session, from the thaw to the end of its work,
// with and without reading the compressed memory back in parallel. A
// browser action needs little of it and should leave the rest compressed. It runs
// only when FAAS_TEST_SANDBOX_BENCH is set and needs memory-only zswap.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxThawBench(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" || kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1, FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE to measure the thaw")
	}
	n := 3
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	if !frozenSwapReady(ParentCgroupFor(api.PlanPro)) {
		t.Skip("no memory-only swap on this host")
	}
	vmm := newMetalVMM(t, 180*time.Second).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.New(slog.DiscardHandler), nil)
	m.WithSandboxWebNodeEgress(true)
	ctx := context.Background()
	layer := sandboxRootLayer(t)

	variants := []bool{false, true}
	type result struct{ charge, compressMS, resumeMS, totalMS, warmMS, leftMB int64 }
	for _, browser := range []bool{true, false} {
		id := fmt.Sprintf("sandbox-thaw-%v", browser)
		req := SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000, Network: api.SandboxNetworkNone, Browser: browser}
		if browser {
			req.Network = api.SandboxNetworkWeb
		}
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake: %v", err)
		}
		exec := func(script string) {
			if out, code := userExec(t, m, id, req.SandboxID, script); code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
		}
		act := func(args ...string) {
			res, err := m.RunSandboxTask(ctx, id, req.SandboxID, append([]string{"gregale-browser", "act"}, args...), 60*time.Second, 1<<20)
			if err != nil || res.ExitCode != 0 || res.TimedOut {
				t.Fatalf("act %v: %+v, err %v", args, res, err)
			}
		}
		work := func() { exec(`wget -qO- http://127.0.0.1:8773/`) }
		if browser {
			exec(freezeFinishPage)
			act("navigate", "--timeout", "60", "--", "http://127.0.0.1:8772/")
			work = func() { act("snapshot") }
		} else {
			exec(freezeFinishProcess)
		}
		work()
		time.Sleep((sandboxBalloonStatsIntervalS + 3) * time.Second)
		scope := vmCgroupScope(inst.Lease)
		results := map[bool][]result{}
		run := func(readBack, squeeze bool) (r result) {
			rep, err := m.Freeze(ctx, id, FreezeOptions{Squeeze: squeeze, Reclaim: true, DropCaches: squeeze})
			if err != nil {
				t.Fatalf("freeze: %v", err)
			}
			r.compressMS = rep.Reclaim.Milliseconds()
			for pass := 0; rep.Unfinished && pass < 12; pass++ {
				if rep, _, err = m.CompressFrozen(ctx, id); err != nil {
					t.Fatalf("compress: %v", err)
				}
				r.compressMS += rep.Reclaim.Milliseconds()
			}
			r.charge = sandboxChargeMB(t, scope)
			swapped, err := readCgroupInt(scope, "memory.swap.current")
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			if err := m.ThawWith(ctx, id, ThawOptions{ReadBack: readBack}); err != nil {
				t.Fatalf("thaw: %v", err)
			}
			r.resumeMS = time.Since(started).Milliseconds()
			work()
			r.totalMS = time.Since(started).Milliseconds()
			time.Sleep(readBackTimeout / 2)
			left, err := readCgroupInt(scope, "memory.swap.current")
			if err != nil {
				t.Fatal(err)
			}
			if r.leftMB = left >> 20; readBack && !browser && left > swapped*3/4 {
				t.Errorf("%d of %d MB still compressed after the read-back", r.leftMB, swapped>>20)
			}
			started = time.Now()
			work()
			r.warmMS = time.Since(started).Milliseconds()
			return r
		}
		run(variants[0], true) // warm-up: squeeze the balloon once
		for i := range n {
			for j := range variants {
				v := variants[(i+j)%len(variants)]
				r := run(v, false)
				results[v] = append(results[v], r)
				t.Logf("browser=%v read back=%v: %+v", browser, v, r)
			}
		}
		for _, v := range variants {
			col := func(get func(result) int64) string {
				var vals []int64
				for _, r := range results[v] {
					vals = append(vals, get(r))
				}
				slices.Sort(vals)
				return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
			}
			t.Logf("SUMMARY browser=%-5v read back=%-5v n=%d | frozen %s MB, compress %s ms | thaw to work done %s ms (warm work alone %s) | still compressed 1 s later %s MB", browser, v, n,
				col(func(r result) int64 { return r.charge }), col(func(r result) int64 { return r.compressMS }), col(func(r result) int64 { return r.totalMS }),
				col(func(r result) int64 { return r.warmMS }), col(func(r result) int64 { return r.leftMB }))
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}
}
