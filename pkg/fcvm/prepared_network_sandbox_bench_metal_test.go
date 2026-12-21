//go:build metal

// adr: 149 — amendment 2026-12-21: compares registries-mode sandbox cold
// starts that build their namespace inline with ones that claim a prepared
// network. It runs only when FAAS_TEST_SANDBOX_BENCH is set and asserts
// only that prepared starts claimed a spare and that both kinds answer.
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

func TestMetalSandboxPreparedNetworkBench(t *testing.T) {
	if os.Getenv("FAAS_TEST_SANDBOX_BENCH") == "" {
		t.Skip("set FAAS_TEST_SANDBOX_BENCH=1 to measure sandbox starts with prepared networks")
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
	if err := m.EnablePreparedNetworks(ctx, 2); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.ClosePreparedNetworks(); err != nil {
			t.Error(err)
		}
	})
	p := m.preparedNetworks
	layer := sandboxRootLayer(t)
	spare := func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, e := range p.ready {
			if e.policy.sandboxNetwork == api.SandboxNetworkRegistries {
				return true
			}
		}
		return false
	}
	wakeMS := map[string][]int64{}
	for i := range 2*n + 1 {
		// Round 0 only makes registries the pool's target; then the
		// variants alternate so the host's load falls on both.
		prepared := i%2 == 1
		m.SetPreparedSandboxNetworks(i == 0 || prepared)
		if prepared {
			deadline := time.Now().Add(30 * time.Second)
			for !spare() {
				if time.Now().After(deadline) {
					t.Fatal("no registries spare was prepared")
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		id := fmt.Sprintf("sandbox-prepnet-%d", i)
		req := SandboxWakeRequest{Instance: id, SandboxID: id + "-session", AccountID: "acct-sandbox-bench", Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 1024, CPUMillicores: 2000, Network: api.SandboxNetworkRegistries}
		before := p.claimsForTest()
		began := time.Now()
		if _, err := m.WakeSandbox(ctx, req); err != nil {
			t.Fatalf("wake %s: %v", id, err)
		}
		woke := time.Since(began)
		hit := p.claimsForTest() > before
		if prepared && !hit {
			t.Fatalf("%s did not claim the prepared registries spare", id)
		}
		if !prepared && hit {
			t.Fatalf("%s claimed a spare with the switch off", id)
		}
		if out, code := rootExec(t, m, id, req.SandboxID, "grep -c 10.0.0.2 /proc/net/fib_trie"); code != 0 {
			t.Fatalf("%s guest has no network address: %q", id, out)
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Errorf("destroy: %v", err)
		}
		if i == 0 {
			continue
		}
		name := "inline"
		if prepared {
			name = "prepared"
		}
		wakeMS[name] = append(wakeMS[name], woke.Milliseconds())
	}
	col := func(vals []int64) string {
		vals = slices.Clone(vals)
		slices.Sort(vals)
		return fmt.Sprintf("%d (%d–%d)", vals[len(vals)/2], vals[0], vals[len(vals)-1])
	}
	t.Logf("registries sandbox cold start, WakeSandbox on the host, %d each, median (min–max) ms:", n)
	for _, name := range []string{"inline", "prepared"} {
		t.Logf("  %-9s %s", name, col(wakeMS[name]))
	}
}

func (p *preparedNetworkPool) claimsForTest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.claimed
}
