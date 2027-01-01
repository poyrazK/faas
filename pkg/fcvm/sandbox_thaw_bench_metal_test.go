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
	"regexp"
	"runtime"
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

	setHost := func(path, value string) {
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatalf("%s = %s: %v", path, value, err)
		}
	}
	const compressorPath, clusterPath = "/sys/module/zswap/parameters/compressor", "/proc/sys/vm/page-cluster"
	t.Cleanup(func() { setHost(compressorPath, "zstd"); setHost(clusterPath, "3"); reclaimKeepBytes = 0 })
	// readBack: "" none, "watch" once the call needs much, "now" at the thaw.
	type variant struct {
		name, compressor, cluster, readBack string
		keepMB                              int64
		freezeOnly                          bool
	}
	variants := []variant{
		{name: "freeze only (today)", compressor: "zstd", cluster: "3", freezeOnly: true},
		{name: "zstd", compressor: "zstd", cluster: "3"},
		{name: "zstd single-page faults", compressor: "zstd", cluster: "0"},
		{name: "zstd read back now", compressor: "zstd", cluster: "3", readBack: "now"},
		{name: "zstd read back watch", compressor: "zstd", cluster: "3", readBack: "watch"},
		{name: "zstd keep 250", compressor: "zstd", cluster: "3", keepMB: 250},
		{name: "lz4", compressor: "lz4", cluster: "3"},
		{name: "lz4 read back now", compressor: "lz4", cluster: "3", readBack: "now"},
		{name: "lz4 keep 250", compressor: "lz4", cluster: "3", keepMB: 250},
		{name: "zstd keep 250 read back now", compressor: "zstd", cluster: "3", keepMB: 250, readBack: "now"},
		{name: "lz4 keep 250 read back now", compressor: "lz4", cluster: "3", keepMB: 250, readBack: "now"},
		{name: "lz4 keep 400 read back now", compressor: "lz4", cluster: "3", keepMB: 400, readBack: "now"},
	}
	// Measure only the variants whose name matches.
	warmUp := variants[1]
	if only := os.Getenv("FAAS_TEST_SANDBOX_BENCH_ONLY"); only != "" {
		re := regexp.MustCompile(only)
		variants = slices.DeleteFunc(variants, func(v variant) bool { return !re.MatchString(v.name) })
	}
	type result struct{ charge, compressMS, resumeMS, totalMS, warmMS, tookMB int64 }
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
		pid, ok := vmm.InstancePID(id)
		if !ok {
			t.Fatal("no Firecracker pid")
		}
		results := map[variant][]result{}
		run := func(v variant, squeeze bool) (r result) {
			setHost(compressorPath, v.compressor)
			setHost(clusterPath, v.cluster)
			reclaimKeepBytes = v.keepMB << 20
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
			read := make(chan struct{})
			go func() {
				defer close(read)
				if v.readBack == "now" {
					if _, err := readBackSwapped(ctx, pid, readBackWorkers(runtime.NumCPU())); err != nil {
						t.Errorf("read back: %v", err)
					}
				}
			}()
			if err := m.ThawWith(ctx, id, ThawOptions{ReadBack: v.readBack == "watch"}); err != nil {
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
			<-read
			time.Sleep(200 * time.Millisecond)
			// The next round starts with nothing in this compressor's pool.
			if _, err := readBackSwapped(ctx, pid, readBackWorkers(runtime.NumCPU())); err != nil {
				t.Fatalf("read back: %v", err)
			}
			started = time.Now()
			work()
			r.warmMS = time.Since(started).Milliseconds()
			return r
		}
		run(warmUp, true) // warm-up: squeeze the balloon once
		for i := range n {
			for j := range variants {
				v := variants[(i+j)%len(variants)]
				r := run(v, false)
				results[v] = append(results[v], r)
				t.Logf("browser=%v %s: %+v", browser, v.name, r)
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
			t.Logf("SUMMARY browser=%-5v %-24s n=%d | frozen %s MB, compress %s ms | thaw to work done %s ms (warm work alone %s) | taken back by then %s MB", browser, v.name, n,
				col(func(r result) int64 { return r.charge }), col(func(r result) int64 { return r.compressMS }), col(func(r result) int64 { return r.totalMS }),
				col(func(r result) int64 { return r.warmMS }), col(func(r result) int64 { return r.tookMB }))
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}
}
