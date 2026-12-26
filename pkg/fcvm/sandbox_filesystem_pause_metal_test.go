//go:build metal

// adr: 20261224185300 — a filesystem pause stores the session's private drive
// alone, and its resume boots that drive cold beside the volume: files on
// both survive, processes and memory do not.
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

func TestMetalSandboxFilesystemPause(t *testing.T) {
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
	clean := []byte(`{"image":"metal-sandbox-filesystem-pause","findings":{"CRITICAL":0}}`)
	if err := store.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(store), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(store)
	volumeRoot, err := os.MkdirTemp("/srv/fc", ".sbx-fs-pause-metal-")
	if err != nil {
		volumeRoot = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(volumeRoot) })
	}
	const account, sandboxID = "acct-fs-pause", "sbx-fs-pause-session"
	volume, _, err := NewSandboxVolumes(volumeRoot).Ensure(ctx, account, sandboxID, 2)
	if err != nil {
		t.Fatal(err)
	}
	req := SandboxWakeRequest{Instance: "sbx-fs-pause-1", SandboxID: sandboxID, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone, Volume: volume}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	// No sync here: the pause's own SyncSandbox has to write these out.
	out, code := userExec(t, m, req.Instance, sandboxID, `echo volume > /workspace/v.txt; echo root > "$HOME/r.txt"; echo shm > /dev/shm/m.txt
(sleep 98765 >/dev/null 2>&1 &) ; echo ok`)
	if code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("prepare (exit %d):\n%s", code, out)
	}

	begun := time.Now()
	if err := m.SyncSandbox(ctx, req.Instance); err != nil {
		t.Fatalf("sync: %v", err)
	}
	paused, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: req.Instance, SandboxID: sandboxID, AccountID: account,
		CaptureID: uuid.NewString(), DiskOnly: true})
	if err != nil || kept || !paused.DiskOnly {
		t.Fatalf("pause: %v (vm kept %v, disk only %v)", err, kept, paused.DiskOnly)
	}
	t.Logf("filesystem pause in %d ms, %d KB stored", time.Since(begun).Milliseconds(), paused.Info.StoredBytes>>10)
	snap := state.Snapshot{StorageKey: paused.Snapshot.StorageKey}
	if held, err := store.Exists(ctx, state.SnapshotDriveKey(snap)); err != nil || !held {
		t.Fatalf("the drive was not stored: %v %v", held, err)
	}
	for _, key := range []string{snap.StorageKey, state.SnapshotVMStateKey(snap), state.SnapshotBackingKey(snap)} {
		if held, err := store.Exists(ctx, key); err != nil || held {
			t.Fatalf("%s was stored by a filesystem pause (%v)", key, err)
		}
	}

	resume := req
	resume.Instance = "sbx-fs-pause-2"
	resume.Snapshot, resume.SessionCapture, resume.DiskOnly = paused.Snapshot, true, true
	begun = time.Now()
	inst, err := m.WakeSandbox(ctx, resume)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), resume.Instance) })
	t.Logf("resumed cold in %d ms", time.Since(begun).Milliseconds())
	if inst.Method == WakeRestore {
		t.Fatal("a filesystem pause restored memory")
	}
	out, code = userExec(t, m, resume.Instance, sandboxID, `cat /workspace/v.txt "$HOME/r.txt"; test -e /dev/shm/m.txt && echo memory-survived
grep -lsx sleep /proc/[0-9]*/comm | sed 's/^/process-survived /'
awk '$2=="/workspace"{print "mount="$1}' /proc/mounts; echo again > "$HOME/w.txt" && echo writable`)
	if code != 0 || !strings.Contains(out, "volume\nroot\n") || !strings.Contains(out, "mount=/dev/vdc") || !strings.Contains(out, "writable") {
		t.Fatalf("the resumed session lost files (exit %d):\n%s", code, out)
	}
	if strings.Contains(out, "survived") {
		t.Fatalf("the resumed session kept memory or a process:\n%s", out)
	}
}
