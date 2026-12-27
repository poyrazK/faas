//go:build metal

// adr: 20261227155200 — an exit snapshot stores an ephemeral session's
// private drive alone as the session closes, and any number of later sessions
// boot it cold: everything on the disk is there, memory and processes are not,
// and no two of them share what they write.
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
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxExitSnapshot(t *testing.T) {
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
	store, err := storage.NewLocalStorageBackend(snapRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clean := []byte(`{"image":"metal-sandbox-exit-snapshot","findings":{"CRITICAL":0}}`)
	if err := store.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(store)
	const account, source = "acct-exit-snap", "sbx-exit-snap-source"
	// No volume: an ephemeral session's /workspace is on its private drive.
	req := SandboxWakeRequest{Instance: "sbx-exit-snap-src", SandboxID: source, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	// No sync here: the close's own SyncSandbox has to write these out.
	out, code := userExec(t, m, req.Instance, source, `echo work > /workspace/w.txt; echo installed > "$HOME/tool.txt"; echo shm > /dev/shm/m.txt
(sleep 98765 >/dev/null 2>&1 &) ; echo ok`)
	if code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("prepare (exit %d):\n%s", code, out)
	}

	begun := time.Now()
	if err := m.SyncSandbox(ctx, req.Instance); err != nil {
		t.Fatalf("sync: %v", err)
	}
	saved, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: req.Instance, SandboxID: source, AccountID: account,
		CaptureID: uuid.NewString(), DiskOnly: true})
	if err != nil || kept || !saved.DiskOnly {
		t.Fatalf("exit capture: %v (vm kept %v, disk only %v)", err, kept, saved.DiskOnly)
	}
	t.Logf("exit capture in %d ms", time.Since(begun).Milliseconds())
	snap := state.Snapshot{StorageKey: saved.Snapshot.StorageKey}
	if held, err := store.Exists(ctx, state.SnapshotDriveKey(snap)); err != nil || !held {
		t.Fatalf("the drive was not stored: %v %v", held, err)
	}
	for _, key := range []string{snap.StorageKey, state.SnapshotVMStateKey(snap)} {
		if held, err := store.Exists(ctx, key); err != nil || held {
			t.Fatalf("%s was stored by an exit snapshot (%v)", key, err)
		}
	}

	// Two sessions from it run at once, each on its own copy.
	for _, n := range []string{"1", "2"} {
		start := req
		start.Instance, start.SandboxID = "sbx-exit-snap-vm"+n, "sbx-exit-snap-next"+n
		start.Snapshot, start.SessionCapture, start.ForkedFrom, start.DiskOnly = saved.Snapshot, true, source, true
		inst, err := m.WakeSandbox(ctx, start)
		if err != nil {
			t.Fatalf("start %s from the exit snapshot: %v", n, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), start.Instance) })
		if inst.Method != WakeColdBoot {
			t.Fatalf("start %s used %s, want a cold boot", n, inst.Method)
		}
		out, code := userExec(t, m, start.Instance, start.SandboxID, `cat /workspace/w.txt "$HOME/tool.txt"
test -e /dev/shm/m.txt && echo memory-survived
grep -lsx sleep /proc/[0-9]*/comm | sed 's/^/process-survived /'
test -e /workspace/mine.txt && echo shared-write
echo mine > /workspace/mine.txt && echo writable`)
		if code != 0 || !strings.Contains(out, "work\ninstalled\n") || !strings.Contains(out, "writable") {
			t.Fatalf("session %s lost files (exit %d):\n%s", n, code, out)
		}
		if strings.Contains(out, "survived") || strings.Contains(out, "shared-write") {
			t.Fatalf("session %s kept memory, a process or another session's write:\n%s", n, out)
		}
	}
}
