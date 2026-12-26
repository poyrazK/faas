//go:build metal

// adr: 20261209094558 §1.4 — a pause capture whose memory cannot restore cold
// boots on its drive, and a guest sync before the pause makes that drive
// whole: its grown filesystem mounts and the last files written are there.
// It syncs and pauses through the manager; that vmmd syncs before it pauses
// is TestPauseSyncsTheGuest's.
package fcvm

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxPauseColdBootsOnItsDrive(t *testing.T) {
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
	clean := []byte(`{"image":"metal-sandbox-pause-cold","findings":{"CRITICAL":0}}`)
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
	const account, id = "acct-pause-cold", "sbx-pause-cold"
	req := SandboxWakeRequest{Instance: "sbx-pause-cold-vm", SandboxID: id, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	// The guest does not sync, so only SyncSandbox below writes this out.
	if out, code := userExec(t, m, req.Instance, id, `echo last-write > /workspace/last.txt`); code != 0 {
		t.Fatalf("prepare: %q exit %d", out, code)
	}
	// FAAS_TEST_SANDBOX_PAUSE_UNSYNCED=1 leaves out the sync, to show the
	// drive a pause saved without it.
	if os.Getenv("FAAS_TEST_SANDBOX_PAUSE_UNSYNCED") != "1" {
		begun := time.Now()
		if err := m.SyncSandbox(ctx, req.Instance); err != nil {
			t.Fatalf("sync: %v", err)
		}
		t.Logf("synced in %d ms", time.Since(begun).Milliseconds())
	}
	paused, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: req.Instance, SandboxID: id, AccountID: account, CaptureID: uuid.NewString()})
	if err != nil || kept {
		t.Fatalf("pause: %v (vm kept %v)", err, kept)
	}
	// Another Firecracker's memory never restores (ADR-005).
	snap := *paused.Snapshot
	snap.FCVersion = "0.0.1"
	resume := req
	resume.Snapshot, resume.SessionCapture = &snap, true
	inst, err := m.WakeSandbox(ctx, resume)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if inst.Method != WakeColdBoot {
		t.Fatalf("resumed by %s, want a cold boot", inst.Method)
	}
	if out, code := userExec(t, m, req.Instance, id, `cat /workspace/last.txt`); code != 0 || out != "last-write\n" {
		t.Fatalf("the last write before the pause is lost: %q exit %d", out, code)
	}
	if err := m.Destroy(ctx, req.Instance); err != nil {
		t.Fatal(err)
	}
}
