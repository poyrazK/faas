//go:build metal

// adr: 20261218142233 §5 — a disk-only start boots a fork capture's disk
// cold: what the source wrote to its disk survives; its memory, its
// processes and the fork marker do not, so a published tool version starts
// clean from its source's installed files.
package fcvm

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxDiskOnlyStart(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	snapRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	clean := []byte(`{"image":"metal-sandbox-disk-only","findings":{"CRITICAL":0}}`)
	if err := shared.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	ctx := context.Background()
	const account, source = "acct-disk-only", "sbx-disk-only-source"
	// No workspace volume: the session's disk is its drive1, as for the
	// source session of a tool version.
	req := SandboxWakeRequest{Instance: "sbx-disk-only-src", SandboxID: source, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkRegistries}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	if out, code := userExec(t, m, req.Instance, source, `echo kept-in-memory > /tmp/mem.txt
echo on-the-disk > /workspace/tool.txt; sync
nohup sleep 3600 >/dev/null 2>&1 &
echo started`); code != 0 || !strings.Contains(out, "started") {
		t.Fatalf("prepare: %q exit %d", out, code)
	}
	forked, err := m.ForkSandbox(ctx, SandboxFork{Instance: req.Instance, SandboxID: source, AccountID: account,
		CaptureID: uuid.NewString()})
	if err != nil {
		t.Fatalf("fork capture: %v", err)
	}
	// The clean boot does not wait for the upload: it reads the node's own
	// copy, which the shared store does not hold yet.
	if held, err := shared.Exists(ctx, forked.Snapshot.StorageKey); err != nil || held {
		t.Fatalf("the shared store holds the capture before its upload: %v %v", held, err)
	}

	const id = "sbx-disk-only-clean"
	start := req
	start.Instance, start.SandboxID = "sbx-disk-only-vm", id
	start.Snapshot, start.SessionCapture, start.ForkedFrom, start.DiskOnly = forked.Snapshot, true, source, true
	begun := time.Now()
	inst, err := m.WakeSandbox(ctx, start)
	if err != nil {
		t.Fatalf("disk-only start: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), start.Instance) })
	t.Logf("disk-only start in %d ms", time.Since(begun).Milliseconds())
	if inst.Method != WakeColdBoot {
		t.Fatalf("disk-only start used %s, want a cold boot", inst.Method)
	}
	out, code := userExec(t, m, start.Instance, id, `cat /workspace/tool.txt
test -e /tmp/mem.txt && echo mem=present || echo mem=absent
n=0; for p in /proc/[0-9]*; do tr '\0' ' ' < $p/cmdline 2>/dev/null | grep -q '^sleep 3600' && n=$((n+1)); done; echo "sleepers=$n"
echo "forked=$GREGALE_FORKED_FROM"`)
	for _, want := range []string{"on-the-disk\n", "mem=absent\n", "sleepers=0\n", "forked=\n"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("disk-only session lacks %q (exit %d):\n%s", want, code, out)
		}
	}
	// The upload that follows completes with the clean session running.
	if err := m.PublishSandboxCapture(ctx, forked.Snapshot.StorageKey); err != nil {
		t.Fatalf("upload capture: %v", err)
	}
	if held, err := shared.Exists(ctx, forked.Snapshot.StorageKey); err != nil || !held {
		t.Fatalf("the uploaded capture is not in the shared store: %v %v", held, err)
	}
	// The source runs on, untouched.
	if out, code := userExec(t, m, req.Instance, source, `cat /tmp/mem.txt`); code != 0 || !strings.Contains(out, "kept-in-memory") {
		t.Fatalf("the source lost its memory: %q exit %d", out, code)
	}
	for _, name := range []string{start.Instance, req.Instance} {
		if err := m.Destroy(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
}
