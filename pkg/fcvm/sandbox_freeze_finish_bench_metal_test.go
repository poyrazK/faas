//go:build metal

// adr: 20261205174347 amendment 7 — measures what is left of a heavy sandbox
// session when its freeze stops at the reclaim budget, and what more
// compression passes over the frozen guest free: memory, time and host CPU
// per pass, and how long the first calls take after the thaw. It compares
// production's freeze with the same freeze finished by CompressFrozen. It
// runs only when FAAS_TEST_SANDBOX_BENCH is set; the host needs memory-only
// zswap.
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

// freezeFinishPage is a page with a JavaScript heap and DOM of a heavy web
// app: records of mixed text, a long table and a painted canvas.
const freezeFinishPage = `mkdir -p /tmp/site && cat > /tmp/site/index.html <<'HTML'
<html><head><title>loading</title></head><body><canvas id=c width=1600 height=1200></canvas><table id=t></table><script>
const word = () => Math.random().toString(36).slice(2, 10);
window.records = Array.from({length: 450000}, (_, i) => ({id: i, name: 'user ' + word(), mail: word() + '@example.com', tags: [word(), word()], note: 'order ' + i + ' shipped to ' + word()}));
document.getElementById('t').innerHTML = window.records.slice(0, 20000).map(r => '<tr><td>' + r.id + '</td><td>' + r.name + '</td><td>' + r.note + '</td></tr>').join('');
const g = document.getElementById('c').getContext('2d');
for (let i = 0; i < 4000; i++) { g.fillStyle = 'hsl(' + Math.random() * 360 + ',70%,50%)'; g.fillRect(Math.random() * 1600, Math.random() * 1200, 40, 40); }
document.title = 'ready';
</script></body></html>
HTML
setsid nohup python3 -m http.server --bind 127.0.0.1 --directory /tmp/site 8772 >/dev/null 2>&1 < /dev/null &
for i in $(seq 50); do wget -qO /dev/null http://127.0.0.1:8772/ && exit 0; sleep 0.2; done; exit 1`

// freezeFinishProcess leaves a Node process holding about 700 MB: records of
// mixed text and 100 MB of random bytes, which do not compress.
const freezeFinishProcess = `cat > /tmp/heavy.js <<'JS'
const crypto = require('crypto');
const word = () => Math.random().toString(36).slice(2, 10);
const keep = [crypto.randomBytes(100 << 20)];
while (process.memoryUsage().rss < 700 << 20) {
  for (let i = 0; i < 20000; i++) keep.push({id: i, name: 'user ' + word(), mail: word() + '@example.com', tags: [word(), word()]});
}
require('http').createServer((q, r) => { let n = 0; for (let i = 1; i < keep.length; i += 7) n += keep[i].id; r.end('sum ' + n); }).listen(8773, '127.0.0.1');
JS
setsid nohup node --max-old-space-size=1500 /tmp/heavy.js >/tmp/heavy.log 2>&1 < /dev/null &
for i in $(seq 200); do wget -qO- http://127.0.0.1:8773/ && exit 0; sleep 0.2; done; cat /tmp/heavy.log; exit 1`

func TestMetalSandboxFreezeFinishBench(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" || kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1, FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE to measure finishing a freeze")
	}
	n := 3
	if v, err := strconv.Atoi(os.Getenv("FAAS_TEST_SANDBOX_BENCH_N")); err == nil && v > 0 {
		n = v
	}
	if mb, err := strconv.ParseInt(os.Getenv("FAAS_TEST_SANDBOX_BENCH_CHUNK_MB"), 10, 64); err == nil && mb > 0 {
		saved := reclaimChunkBytes
		reclaimChunkBytes = mb << 20
		t.Cleanup(func() { reclaimChunkBytes = saved })
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	if !frozenSwapReady(ParentCgroupFor(api.PlanPro)) {
		t.Skip("no memory-only swap on this host")
	}
	vmm := newMetalVMM(t, 180*time.Second).WithFreePageReporting(true).WithSandboxBalloonSqueeze(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithSandboxWebNodeEgress(true)
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	const maxPasses = 6

	type result struct{ before, frozen, after, passes, passMS, cpuMS, waitMS, thawMS, workMS, againMS int64 }
	seq := 0
	// FAAS_TEST_SANDBOX_BENCH_INTERRUPT=1 measures only that: a call that
	// arrives while the frozen guest is reclaimed.
	interrupt := os.Getenv("FAAS_TEST_SANDBOX_BENCH_INTERRUPT") == "1"
	run := func(browser, finish bool) (r result) {
		seq++
		id := fmt.Sprintf("sandbox-fin-%d", seq)
		req := SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 2, MemSizeMiB: 2048, CPUMillicores: 2000, Network: api.SandboxNetworkNone, Browser: browser}
		if browser {
			req.Network = api.SandboxNetworkWeb
		}
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake: %v", err)
		}
		defer func() {
			if err := m.Destroy(ctx, id); err != nil {
				t.Errorf("destroy: %v", err)
			}
		}()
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
		// work is the session's next real call: it reads much of its heap.
		work := func() { exec(`wget -qO- http://127.0.0.1:8773/`) }
		if browser {
			exec(freezeFinishPage)
			act("navigate", "--timeout", "60", "--", "http://127.0.0.1:8772/")
			work = func() { act("snapshot") }
			work()
		} else {
			exec(freezeFinishProcess)
		}
		time.Sleep((sandboxBalloonStatsIntervalS + 3) * time.Second)
		scope := vmCgroupScope(inst.Lease)
		r.before = sandboxChargeMB(t, scope)
		rep, err := m.Freeze(ctx, id, FreezeOptions{Squeeze: true, Reclaim: true, DropCaches: true})
		if err != nil {
			t.Fatalf("freeze: %v", err)
		}
		r.frozen = sandboxChargeMB(t, scope)
		trail := fmt.Sprintf("before %d MB, freeze %d ms -> %d MB", r.before, rep.Reclaim.Milliseconds(), r.frozen)
		for finish && rep.Unfinished && r.passes < maxPasses {
			cpu := processCPUms(t)
			var frozen bool
			if rep, frozen, err = m.CompressFrozen(ctx, id); err != nil || !frozen {
				t.Fatalf("compress: frozen %v, err %v", frozen, err)
			}
			r.passes++
			r.cpuMS += processCPUms(t) - cpu
			r.passMS += rep.Reclaim.Milliseconds()
			trail += fmt.Sprintf(" | pass %d %d ms -> %d MB", r.passes, rep.Reclaim.Milliseconds(), sandboxChargeMB(t, scope))
		}
		r.after = sandboxChargeMB(t, scope)
		if interrupt {
			// Freeze again and let a call arrive in the middle of the reclaim.
			if err := m.Thaw(ctx, id); err != nil {
				t.Fatalf("thaw: %v", err)
			}
			work()
			done := make(chan error, 1)
			go func() {
				_, err := m.Freeze(ctx, id, FreezeOptions{Reclaim: true})
				done <- err
			}()
			time.Sleep(500 * time.Millisecond)
			began := time.Now()
			if frozen, err := m.AwaitFrozen(ctx, id); err != nil || !frozen {
				t.Fatalf("await: frozen %v, err %v", frozen, err)
			}
			r.waitMS = time.Since(began).Milliseconds()
			if err := <-done; err != nil {
				t.Fatalf("freeze: %v", err)
			}
			trail += fmt.Sprintf(" | a call 500 ms into a reclaim waited %d ms", r.waitMS)
		}
		stat, _ := readCgroupStat(scope)
		t.Logf("browser=%v finish=%v: %s | left: anon %d zswap %d zswapped %d file %d MB", browser, finish, trail, stat["anon"]>>20, stat["zswap"]>>20, stat["zswapped"]>>20, stat["file"]>>20)
		started := time.Now()
		if err := m.Thaw(ctx, id); err != nil {
			t.Fatalf("thaw: %v", err)
		}
		exec("id -u")
		r.thawMS = time.Since(started).Milliseconds()
		work()
		r.workMS = time.Since(started).Milliseconds() - r.thawMS
		started = time.Now()
		work()
		r.againMS = time.Since(started).Milliseconds()
		return r
	}

	for _, browser := range []bool{true, false} {
		results := map[bool][]result{}
		for i := range n {
			for j := range 2 {
				finish := (i+j)%2 == 1
				results[finish] = append(results[finish], run(browser, finish))
			}
		}
		for _, finish := range []bool{false, true} {
			col := func(get func(result) int64) string {
				var vals []int64
				for _, r := range results[finish] {
					vals = append(vals, get(r))
				}
				slices.Sort(vals)
				return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
			}
			t.Logf("SUMMARY browser=%-5v finish=%-5v n=%d | charge MB before %s frozen %s after %s | passes %s, %s ms, cpu %s ms | call mid-reclaim waited %s ms | first call %s ms, work %s ms, again %s ms", browser, finish, n,
				col(func(r result) int64 { return r.before }), col(func(r result) int64 { return r.frozen }), col(func(r result) int64 { return r.after }),
				col(func(r result) int64 { return r.passes }), col(func(r result) int64 { return r.passMS }), col(func(r result) int64 { return r.cpuMS }),
				col(func(r result) int64 { return r.waitMS }), col(func(r result) int64 { return r.thawMS }), col(func(r result) int64 { return r.workMS }), col(func(r result) int64 { return r.againMS }))
		}
	}
}
