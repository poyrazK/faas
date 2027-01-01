//go:build metal

// adr: 20261205174347 amendment 8 — measures how long a call takes on a
// fully compressed sandbox session, from the thaw to the end of its work,
// with and without reading the compressed memory back in parallel: a browser
// action, a process that reads its whole heap, and a command that needs
// almost nothing. It runs only when FAAS_TEST_SANDBOX_BENCH is set and needs
// memory-only zswap.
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

	// The production read-back, after the freeze's extra passes or not at all.
	type variant struct {
		name       string
		freezeOnly bool
		room       int64
	}
	variants := []variant{
		{name: "freeze only", freezeOnly: true},
		{name: "finished"},
		{name: "finished, read back", room: 1 << 40},
	}
	type result struct{ charge, compressMS, resumeMS, totalMS, warmMS, tookMB int64 }
	for _, workload := range []string{"browser", "heap", "small"} {
		browser := workload == "browser"
		id := "sandbox-thaw-" + workload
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
		if workload == "small" {
			// A command that needs almost none of the compressed memory.
			work = func() { exec("true") }
		}
		time.Sleep((sandboxBalloonStatsIntervalS + 3) * time.Second)
		scope := vmCgroupScope(inst.Lease)
		pid, ok := vmm.InstancePID(id)
		if !ok {
			t.Fatal("no Firecracker pid")
		}
		results := map[variant][]result{}
		run := func(v variant, squeeze bool) (r result) {
			rep, err := m.Freeze(ctx, id, FreezeOptions{Squeeze: squeeze, Reclaim: true, DropCaches: squeeze})
			if err != nil {
				t.Fatalf("freeze: %v", err)
			}
			r.compressMS = rep.Reclaim.Milliseconds()
			for pass := 0; !v.freezeOnly && rep.Unfinished && pass < 12; pass++ {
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
			if err := m.ThawWith(ctx, id, ThawOptions{ReadBackRoom: v.room}); err != nil {
				t.Fatalf("thaw: %v", err)
			}
			r.resumeMS = time.Since(started).Milliseconds()
			work()
			r.totalMS = time.Since(started).Milliseconds()
			left, err := readCgroupInt(scope, "memory.swap.current")
			if err != nil {
				t.Fatal(err)
			}
			r.tookMB = (swapped - left) >> 20
			for m.readingBack.Load() {
				time.Sleep(10 * time.Millisecond)
			}
			// Every round starts with all memory resident.
			if _, err := readBackSwapped(ctx, pid, 4); err != nil {
				t.Fatalf("read back: %v", err)
			}
			started = time.Now()
			work()
			r.warmMS = time.Since(started).Milliseconds()
			return r
		}
		run(variants[1], true) // warm-up: squeeze the balloon once
		for i := range n {
			for j := range variants {
				v := variants[(i+j)%len(variants)]
				r := run(v, false)
				results[v] = append(results[v], r)
				t.Logf("%s, %s: %+v", workload, v.name, r)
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
			t.Logf("SUMMARY %-7s %-24s n=%d | frozen %s MB, compress %s ms | thaw to work done %s ms (warm work alone %s) | taken back by then %s MB", workload, v.name, n,
				col(func(r result) int64 { return r.charge }), col(func(r result) int64 { return r.compressMS }), col(func(r result) int64 { return r.totalMS }),
				col(func(r result) int64 { return r.warmMS }), col(func(r result) int64 { return r.tookMB }))
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}
}
