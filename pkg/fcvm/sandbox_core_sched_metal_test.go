//go:build metal

// adr: 20261205174347 amendment 6 — every thread of a session's Firecracker,
// vCPUs included, holds its account's core scheduling cookie.
package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxCoreScheduling(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	if err := probeCoreSched(); err != nil {
		t.Skip(err)
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	ctx := context.Background()
	layer := sandboxRootLayer(t)
	vmm := newMetalVMM(t, 180*time.Second).WithSandboxCoreScheduling(true)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	seq := 0
	// start boots one session and returns the cookie its threads hold and
	// what destroys it before the test ends.
	start := func(account string) (uint64, func()) {
		t.Helper()
		seq++
		id := fmt.Sprintf("sandbox-core-%d", seq)
		began := time.Now()
		if _, err := m.WakeSandbox(ctx, SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: account, Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 512, CPUMillicores: 2000, Network: api.SandboxNetworkNone}); err != nil {
			t.Fatalf("wake %s: %v", id, err)
		}
		took := time.Since(began)
		destroy := sync.OnceFunc(func() {
			if err := m.Destroy(ctx, id); err != nil {
				t.Errorf("destroy %s: %v", id, err)
			}
		})
		t.Cleanup(destroy)
		if out, code := userExec(t, m, id, id+"-session", "echo up"); code != 0 {
			t.Fatalf("%s: exit %d: %s", id, code, out)
		}
		vmm.mu.Lock()
		pid := vmm.proc[id].Process.Pid
		vmm.mu.Unlock()
		tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
		if err != nil {
			t.Fatal(err)
		}
		var cookie uint64
		for i, task := range tasks {
			tid, err := strconv.Atoi(task.Name())
			if err != nil {
				t.Fatal(err)
			}
			got, err := coreSchedCookie(tid)
			if err != nil {
				t.Fatalf("%s thread %d: %v", id, tid, err)
			}
			if i > 0 && got != cookie {
				t.Fatalf("%s thread %d holds %x, others %x", id, tid, got, cookie)
			}
			cookie = got
		}
		t.Logf("%s (%s): %d threads, cookie %x, wake %d ms", id, account, len(tasks), cookie, took.Milliseconds())
		return cookie, destroy
	}
	a, destroyA1 := start("acct-a")
	a2, _ := start("acct-a")
	b, _ := start("acct-b")
	if a == 0 || b == 0 || a != a2 || a == b {
		t.Fatalf("cookies: a %x and %x, b %x; want one per account", a, a2, b)
	}
	// The group outlives the session that started it.
	destroyA1()
	if a3, _ := start("acct-a"); a3 != a {
		t.Fatalf("a3 holds %x, want %x", a3, a)
	}
	if own, err := coreSchedCookie(os.Getpid()); err != nil || own != 0 {
		t.Fatalf("vmmd's process holds %x, %v, want no cookie", own, err)
	}
}
