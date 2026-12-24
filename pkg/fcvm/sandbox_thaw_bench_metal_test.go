//go:build metal

// adr: 20261205174347 amendment 7 — measures how long a call takes on a
// fully compressed sandbox session, from the thaw to the end of its work,
// with each zswap compressor and with and without reading the compressed
// memory back in parallel. It runs only when FAAS_TEST_SANDBOX_BENCH is set,
// needs memory-only zswap, and switches the host's compressor.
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

const zswapCompressorPath = "/sys/module/zswap/parameters/compressor"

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
	before, err := os.ReadFile(zswapCompressorPath)
	if err != nil {
		t.Fatal(err)
	}
	setCompressor := func(name string) {
		if err := os.WriteFile(zswapCompressorPath, []byte(name), 0o644); err != nil {
			t.Fatalf("compressor %s: %v", name, err)
		}
	}
	t.Cleanup(func() { setCompressor(strings.TrimSpace(string(before))) })
	vmm := newMetalVMM(t, 180*time.Second).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.New(slog.DiscardHandler), nil)
	m.WithSandboxWebNodeEgress(true)
	ctx := context.Background()
	layer := sandboxRootLayer(t)

	type variant struct {
		compressor string
		workers    int
		keepMB     int64
	}
	variants := []variant{{"zstd", 0, 0}, {"lz4", 4, 0}, {"zstd", 0, 250}, {"lz4", 0, 250}, {"lz4", 4, 250}, {"lz4", 0, 400}}
	t.Cleanup(func() { reclaimKeepBytes = 0 })
	type result struct{ charge, compressMS, resumeMS, totalMS, warmMS, readMS, readMB int64 }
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
		pid, ok := vmm.InstancePID(id)
		if !ok {
			t.Fatal("no Firecracker pid")
		}
		scope := vmCgroupScope(inst.Lease)
		results := map[variant][]result{}
		run := func(v variant, squeeze bool) (r result) {
			setCompressor(v.compressor)
			reclaimKeepBytes = v.keepMB << 20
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
			started := time.Now()
			read := make(chan struct{})
			go func() {
				defer close(read)
				if v.workers > 0 {
					bytes, err := readBackSwapped(ctx, pid, v.workers)
					if err != nil {
						t.Errorf("read back: %v", err)
					}
					r.readMS, r.readMB = time.Since(started).Milliseconds(), bytes>>20
				}
			}()
			if err := m.Thaw(ctx, id); err != nil {
				t.Fatalf("thaw: %v", err)
			}
			r.resumeMS = time.Since(started).Milliseconds()
			work()
			r.totalMS = time.Since(started).Milliseconds()
			<-read
			if v.workers > 0 && r.readMB == 0 {
				t.Fatal("read back nothing from a compressed guest")
			}
			// The next round starts with nothing left in this compressor's pool.
			if _, err := readBackSwapped(ctx, pid, 4); err != nil {
				t.Fatalf("read back: %v", err)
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
				t.Logf("browser=%v %s workers=%d keep=%d: %+v", browser, v.compressor, v.workers, v.keepMB, r)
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
			t.Logf("SUMMARY browser=%-5v %-4s workers=%d keep=%-3d n=%d | frozen %s MB, compress %s ms | thaw to work done %s ms (warm work alone %s) | read back %s MB in %s ms", browser, v.compressor, v.workers, v.keepMB, n,
				col(func(r result) int64 { return r.charge }), col(func(r result) int64 { return r.compressMS }), col(func(r result) int64 { return r.totalMS }),
				col(func(r result) int64 { return r.warmMS }), col(func(r result) int64 { return r.readMB }), col(func(r result) int64 { return r.readMS }))
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
	}
}
