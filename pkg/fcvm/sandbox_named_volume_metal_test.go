//go:build metal

// adr: 20261209094558 §1–§2 — a named volume's writer attaches the volume's
// node copy read-write as an extra drive and guest-init mounts it where the
// boot argument says; a version is a clone of the running volume taken after
// a guest sync, so it holds what the writer wrote before it and nothing
// after; a reader attaches the version, materialised and journal-replayed,
// read-only, so Firecracker refuses its writes; and a checkpoint of a reader
// restores, as many times as it is started, into sessions with the reader's
// memory and processes and the same read-only version. A restore that
// would carry a writer's drive is refused.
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

func TestMetalSandboxNamedVolumeAndCheckpoint(t *testing.T) {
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
	clean := []byte(`{"image":"metal-sandbox-named-volume","findings":{"CRITICAL":0}}`)
	if err := shared.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	// Volumes live on the node's /srv/fc (XFS, reflinks) as in production.
	volumeRoot, err := os.MkdirTemp("/srv/fc", ".sbx-named-volume-metal-")
	if err != nil {
		volumeRoot = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(volumeRoot) })
	}
	volumes := NewSandboxVolumes(volumeRoot)
	ctx := context.Background()
	const account, volumeID = "acct-named-volume", "nv-data"

	// The writer: the volume's node copy, read-write at /data.
	writerPath, _, err := volumes.Ensure(ctx, account, volumeID, 1)
	if err != nil {
		t.Fatal(err)
	}
	writer := SandboxWakeRequest{Instance: "sbx-nv-writer", SandboxID: "sbx-nv-writer", AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network:      api.SandboxNetworkNone,
		NamedVolumes: []SandboxNamedVolumeDrive{{Path: writerPath, MountPath: "/data"}}}
	inst, err := m.WakeSandbox(ctx, writer)
	if err != nil {
		t.Fatalf("boot the writer: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), writer.Instance) })
	if inst.Method == WakeRestore {
		t.Fatal("a session writing a named volume restored a snapshot")
	}
	out, code := userExec(t, m, writer.Instance, writer.SandboxID, `echo one > /data/note.txt
awk '$2=="/data"{print "mount="$1" opts="$4}' /proc/mounts`)
	if code != 0 || !strings.Contains(out, "mount=/dev/vd") || !strings.Contains(out, "opts=rw") {
		t.Fatalf("the writer's /data is not its read-write volume (exit %d):\n%s", code, out)
	}

	// A version asked of the running writer: sync, then a clone. No sync
	// here would leave note.txt in the guest's page cache.
	begun := time.Now()
	if err := m.SyncSandbox(ctx, writer.Instance); err != nil {
		t.Fatalf("sync: %v", err)
	}
	t.Logf("guest synced in %d ms", time.Since(begun).Milliseconds())
	begun = time.Now()
	first, err := volumes.Backup(ctx, shared, account, volumeID, "ver-1")
	if err != nil {
		t.Fatalf("version 1: %v", err)
	}
	t.Logf("version 1 in %d ms: read %d chunks, uploaded %d (%d KB)", time.Since(begun).Milliseconds(),
		first.Stats.ChunksRead, first.Stats.ChunksUploaded, first.Stats.BytesUploaded>>10)
	if out, code := userExec(t, m, writer.Instance, writer.SandboxID, `echo two > /data/note.txt && echo ok`); code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("the writer stopped writing after the version: %q exit %d", out, code)
	}

	// A reader: the version materialised as vmmd does, read-only.
	const readKey = "nvr-ver-1"
	begun = time.Now()
	if _, err := volumes.RestoreBackupFrom(ctx, shared, account, volumeID, readKey, "ver-1"); err != nil {
		t.Fatalf("materialise version 1: %v", err)
	}
	if err := volumes.ReplayJournal(ctx, account, readKey); err != nil {
		t.Fatalf("replay version 1's journal: %v", err)
	}
	readPath, err := volumes.Path(account, readKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("version 1 materialised in %d ms", time.Since(begun).Milliseconds())
	readers := []SandboxNamedVolumeDrive{{Path: readPath, ReadOnly: true, MountPath: "/data"}}
	reader := SandboxWakeRequest{Instance: "sbx-nv-reader", SandboxID: "sbx-nv-reader", AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone, NamedVolumes: readers}
	if _, err := m.WakeSandbox(ctx, reader); err != nil {
		t.Fatalf("boot the reader: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), reader.Instance) })
	out, code = userExec(t, m, reader.Instance, reader.SandboxID, `cat /data/note.txt
awk '$2=="/data"{print "opts="$4}' /proc/mounts
echo kept-in-memory > /tmp/mem.txt
nohup sleep 3600 >/dev/null 2>&1 &
echo started`)
	if code != 0 || !strings.Contains(out, "one\n") || !strings.Contains(out, "opts=ro") || !strings.Contains(out, "started") {
		t.Fatalf("the reader does not hold version 1 read-only (exit %d):\n%s", code, out)
	}
	if out, code := rootExec(t, m, reader.Instance, reader.SandboxID, `echo three > /data/note.txt || echo refused
mount -o remount,rw /data 2>/dev/null && echo remounted; touch /data/x 2>/dev/null && echo wrote
echo checked`); code != 0 || !strings.Contains(out, "refused") || !strings.Contains(out, "checked") || strings.Contains(out, "wrote") {
		t.Fatalf("root wrote to a read-only version (exit %d):\n%s", code, out)
	}

	// The checkpoint: a capture of the reader, published, then the reader ends.
	begun = time.Now()
	captured, err := m.ForkSandbox(ctx, SandboxFork{Instance: reader.Instance, SandboxID: reader.SandboxID, AccountID: account, CaptureID: uuid.NewString()})
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if err := m.PublishSandboxCapture(ctx, captured.Snapshot.StorageKey); err != nil {
		t.Fatalf("upload the checkpoint: %v", err)
	}
	t.Logf("checkpoint captured and uploaded in %d ms, %d MB memory", time.Since(begun).Milliseconds(), captured.Info.MemBytes>>20)
	if err := m.Destroy(ctx, reader.Instance); err != nil {
		t.Fatal(err)
	}

	// A start that would carry a writer's drive is refused.
	bad := reader
	bad.Instance, bad.SandboxID = "sbx-nv-bad", "sbx-nv-bad"
	bad.Snapshot, bad.SessionCapture, bad.ForkedFrom = captured.Snapshot, true, reader.SandboxID
	bad.NamedVolumes = []SandboxNamedVolumeDrive{{Path: writerPath, MountPath: "/data"}}
	if _, err := m.WakeSandbox(ctx, bad); err == nil {
		_ = m.Destroy(ctx, bad.Instance)
		t.Fatal("a checkpoint restored with a read-write named volume")
	}

	// Two sessions from the checkpoint: restored, each its own identity,
	// each with the reader's memory, process and version.
	ips := map[string]string{}
	for _, name := range []string{"a", "b"} {
		start := reader
		start.Instance, start.SandboxID = "sbx-nv-start-"+name, "sbx-nv-start-"+name
		start.Snapshot, start.SessionCapture, start.ForkedFrom = captured.Snapshot, true, reader.SandboxID
		begun = time.Now()
		got, err := m.WakeSandbox(ctx, start)
		if err != nil {
			t.Fatalf("start %s: %v", name, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), start.Instance) })
		if got.Method != WakeRestore {
			t.Fatalf("start %s booted by %s: %q (%s)", name, got.Method, got.RestoreError, got.RestoreFallbackReason)
		}
		t.Logf("start %s restored in %d ms", name, time.Since(begun).Milliseconds())
		if other, dup := ips[got.Lease.HostIP.String()]; dup {
			t.Fatalf("start %s shares host IP %s with %s", name, got.Lease.HostIP, other)
		}
		ips[got.Lease.HostIP.String()] = start.Instance
		out, code := userExec(t, m, start.Instance, start.SandboxID, `cat /tmp/mem.txt /data/note.txt
n=0; for p in /proc/[0-9]*; do tr '\0' ' ' < $p/cmdline 2>/dev/null | grep -q '^sleep 3600' && n=$((n+1)); done; echo "sleepers=$n"
touch /data/x 2>/dev/null && echo wrote
echo checked`)
		for _, want := range []string{"kept-in-memory\n", "one\n", "sleepers=1\n", "checked\n"} {
			if code != 0 || !strings.Contains(out, want) {
				t.Fatalf("start %s lacks %q (exit %d):\n%s", name, want, code, out)
			}
		}
		if strings.Contains(out, "wrote") {
			t.Fatalf("start %s wrote to its read-only version:\n%s", name, out)
		}
	}

	// The writer's final version holds its later write, and backs up only
	// what changed since version 1.
	if err := m.SyncSandbox(ctx, writer.Instance); err != nil {
		t.Fatalf("final sync: %v", err)
	}
	if err := m.Destroy(ctx, writer.Instance); err != nil {
		t.Fatal(err)
	}
	final, err := volumes.Backup(ctx, shared, account, volumeID, "ver-2")
	if err != nil {
		t.Fatalf("final version: %v", err)
	}
	t.Logf("final version read %d chunks, uploaded %d", final.Stats.ChunksRead, final.Stats.ChunksUploaded)
	if final.Stats.ChunksUploaded >= first.Stats.ChunksUploaded && first.Stats.ChunksUploaded > 0 {
		t.Errorf("the final version uploaded %d chunks, version 1 %d: not incremental", final.Stats.ChunksUploaded, first.Stats.ChunksUploaded)
	}
	const finalKey = "nvr-ver-2"
	if _, err := volumes.RestoreBackupFrom(ctx, shared, account, volumeID, finalKey, "ver-2"); err != nil {
		t.Fatalf("materialise the final version: %v", err)
	}
	if err := volumes.ReplayJournal(ctx, account, finalKey); err != nil {
		t.Fatalf("replay the final version's journal: %v", err)
	}
	finalPath, err := volumes.Path(account, finalKey)
	if err != nil {
		t.Fatal(err)
	}
	next := reader
	next.Instance, next.SandboxID = "sbx-nv-next", "sbx-nv-next"
	next.NamedVolumes = []SandboxNamedVolumeDrive{{Path: finalPath, ReadOnly: true, MountPath: "/data"}}
	if _, err := m.WakeSandbox(ctx, next); err != nil {
		t.Fatalf("boot a reader of the final version: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), next.Instance) })
	if out, code := userExec(t, m, next.Instance, next.SandboxID, `cat /data/note.txt`); code != 0 || strings.TrimSpace(out) != "two" {
		t.Fatalf("the final version reads %q (exit %d), want two", out, code)
	}
	for _, id := range []string{"sbx-nv-start-a", "sbx-nv-start-b", next.Instance} {
		if err := m.Destroy(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{volumeID, readKey, finalKey} {
		if err := volumes.Remove(account, key); err != nil {
			t.Fatal(err)
		}
	}
}
