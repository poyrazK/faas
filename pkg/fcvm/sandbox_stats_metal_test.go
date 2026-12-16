//go:build metal

// adr: 20261214155209 §2 — every source vmmd's live-stats sampler reads for a
// session VM answers on a real one: the CPU cgroup leaf cgroupstats samples
// (in the sandbox slice when the node uses it, else the plan's sub-slice or
// the flat tenant slice), the root-side veth the network poller reads
// (SnapshotLive), the VM's private memory, and the guest's fs_usage for
// /workspace. The counters grow when the guest works.
package fcvm

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

// sandboxStatsParent is the cgroup a live session VM was launched under. It
// must be one cgroupstats.Reader enumerates and samples (that package cannot
// be imported here: it imports this one).
func sandboxStatsParent(t *testing.T, m *Manager, instance string) string {
	t.Helper()
	m.mu.Lock()
	inst := m.live[instance]
	m.mu.Unlock()
	if inst == nil {
		t.Fatalf("%s is not live", instance)
	}
	parent := tenantCgroupParent(inst.Lease)
	switch parent {
	case SandboxCgroupParent, CgroupMountRoot, ParentCgroupFor(inst.Lease.Plan), LegacyParentCgroupFor(inst.Lease.Plan):
	default:
		t.Fatalf("%s runs under %s, which cgroupstats never reads", instance, parent)
	}
	entries, err := os.ReadDir(filepath.Join(cgroupRoot, parent))
	if err != nil {
		t.Fatalf("the session's parent cgroup: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() == PerInstanceScope(instance) {
			return parent
		}
	}
	t.Fatalf("%s is not a leaf of %s", instance, parent)
	return ""
}

// sandboxCPUUsageUsec reads usage_usec from the cpu.stat that
// cgroupstats.Reader.Sample reads for a session VM.
func sandboxCPUUsageUsec(t *testing.T, parent, instance string) uint64 {
	t.Helper()
	path := filepath.Join(cgroupRoot, parent, PerInstanceScope(instance), "cpu.stat")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the session's cpu.stat: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			if err != nil {
				t.Fatalf("usage_usec %q: %v", v, err)
			}
			return n
		}
	}
	t.Fatalf("%s has no usage_usec:\n%s", path, b)
	return 0
}

func sandboxVethBytes(t *testing.T, m *Manager, instance string) (sent, received uint64) {
	t.Helper()
	veth := m.SnapshotLive()[instance]
	if veth == "" {
		t.Fatalf("SnapshotLive has no veth for %s: the network poller never reads it", instance)
	}
	rx, err := netns.ReadVethRXBytesForPoll(veth)
	if err != nil {
		t.Fatalf("veth %s rx_bytes: %v", veth, err)
	}
	tx, err := netns.ReadVethTXBytesForPoll(veth)
	if err != nil {
		t.Fatalf("veth %s tx_bytes: %v", veth, err)
	}
	// The root side's rx is what the guest sent, its tx what it received.
	return rx, tx
}

func TestMetalSandboxStatsSources(t *testing.T) {
	m, base := newWebMetalManager(t)
	ctx := context.Background()
	req := webMetalWake(t, base, "sbx-stats")
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("wake: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })

	parent := sandboxStatsParent(t, m, req.Instance)
	t.Logf("session cgroup parent %s", parent)

	cpu0 := sandboxCPUUsageUsec(t, parent, req.Instance)
	sent0, recv0 := sandboxVethBytes(t, m, req.Instance)
	mem0, err := m.SandboxPrivateBytes(req.Instance)
	if err != nil || mem0 <= 0 {
		t.Fatalf("private memory = %d, %v", mem0, err)
	}
	fsCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	disk0, err := m.SandboxFsUsage(fsCtx, req.Instance, req.SandboxID)
	cancel()
	if err != nil || disk0.TotalBytes == 0 || disk0.UsedBytes > disk0.TotalBytes {
		t.Fatalf("fs_usage = %+v, %v", disk0, err)
	}

	// Work: a second of CPU, 64 MiB written to /workspace, and connection
	// attempts out of the guest (refused or not, they cross the veth).
	script := `python3 -c 'import time
t = time.time()
while time.time() - t < 1: pass' && dd if=/dev/urandom of=/workspace/stats.bin bs=1M count=64 status=none && sync && ` +
		sandboxWebProbe + "1.1.1.1:443 1.0.0.1:443"
	if out, code := rootExec(t, m, req.Instance, req.SandboxID, script); code != 0 {
		t.Fatalf("work exit %d:\n%s", code, out)
	}

	cpu1 := sandboxCPUUsageUsec(t, parent, req.Instance)
	sent1, recv1 := sandboxVethBytes(t, m, req.Instance)
	mem1, err := m.SandboxPrivateBytes(req.Instance)
	if err != nil {
		t.Fatal(err)
	}
	fsCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
	disk1, err := m.SandboxFsUsage(fsCtx, req.Instance, req.SandboxID)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cpu %d→%d usec, sent %d→%d B, received %d→%d B, private %d→%d B, workspace %d→%d of %d B",
		cpu0, cpu1, sent0, sent1, recv0, recv1, mem0, mem1, disk0.UsedBytes, disk1.UsedBytes, disk1.TotalBytes)
	if cpu1-cpu0 < 500_000 {
		t.Errorf("cpu grew %d usec over a 1 s busy loop", cpu1-cpu0)
	}
	if sent1 <= sent0 {
		t.Errorf("the guest's connection attempts did not count as sent bytes (%d→%d)", sent0, sent1)
	}
	if disk1.UsedBytes < disk0.UsedBytes+48<<20 {
		t.Errorf("workspace used %d→%d after writing 64 MiB", disk0.UsedBytes, disk1.UsedBytes)
	}
}
