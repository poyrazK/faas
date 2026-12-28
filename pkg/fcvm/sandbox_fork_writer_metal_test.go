//go:build metal && linux

// adr: 20261227150000 — a running session that writes a named volume is
// forked: each fork restores the source's memory with a private copy of the
// volume as it was at the fork, and neither sees what the other writes later.
// On a node that holds none of the volume it starts before the volume's data
// is there, and reads the right data anyway.
package fcvm

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalSandboxForkOfANamedVolumeWriter(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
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
	clean := []byte(`{"image":"metal-sandbox-fork-writer","findings":{"CRITICAL":0}}`)
	if err := shared.Put(context.Background(), wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second).WithStorage(cache), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)
	// Two volume stores stand for two nodes: the forks' holds nothing.
	node := func(name string) *SandboxVolumes {
		root, err := os.MkdirTemp("/srv/fc", ".sbx-fork-writer-"+name+"-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		return NewSandboxVolumes(root)
	}
	here, there := node("a"), node("b")
	held := newHeldStore(shared)
	held.let() // loads run freely unless the test holds them
	if err := there.EnableLoads(SandboxVolumeLoads{Store: held, Log: slog.Default()}); err != nil {
		t.Fatalf("this kernel should gate volumes: %v", err)
	}
	t.Cleanup(func() { _ = there.loader.gate.Close() })

	ctx := context.Background()
	const account, volumeID, source = "acct-fork-writer", "nv-fork-src", "sbx-fw-source"
	path, _, err := here.Ensure(ctx, account, volumeID, 1)
	if err != nil {
		t.Fatal(err)
	}
	req := SandboxWakeRequest{Instance: source, SandboxID: source, AccountID: account, Plan: api.PlanPro,
		BaseKey: base, LayerKey: sandboxRootLayer(t), VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
		Network: api.SandboxNetworkNone, NamedVolumes: []SandboxNamedVolumeDrive{{Path: path, MountPath: "/data"}}}
	if _, err := m.WakeSandbox(ctx, req); err != nil {
		t.Fatalf("boot the writer: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
	out, code := userExec(t, m, source, source, `head -c 100000000 /dev/urandom > /data/big && sha256sum /data/big | cut -d' ' -f1 > /data/big.sum
echo at-the-fork > /data/note.txt; echo in-memory > /tmp/mem.txt
sync; echo 3 > /proc/sys/vm/drop_caches 2>/dev/null; echo ok`)
	if code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("write the volume: %q exit %d", out, code)
	}
	if err := m.SyncSandbox(ctx, source); err != nil {
		t.Fatal(err)
	}
	// Reads of big must reach the drive, in the forks too.
	if out, code := rootExec(t, m, source, source, `echo 3 > /proc/sys/vm/drop_caches && echo dropped`); code != 0 {
		t.Logf("page cache kept: %q", out)
	}

	version := uuid.NewString()
	begun := time.Now()
	forked, err := m.ForkSandbox(ctx, SandboxFork{Instance: source, SandboxID: source, AccountID: account, CaptureID: uuid.NewString(),
		Volumes: here, NamedVolumes: []SandboxForkVolume{{VolumeID: volumeID, VersionID: version}}})
	if err != nil {
		t.Fatalf("fork the writer: %v", err)
	}
	t.Logf("forked in %d ms", time.Since(begun).Milliseconds())
	if len(forked.Named) != 1 || forked.Named[0].ID != version {
		t.Fatalf("fork's clones = %+v", forked.Named)
	}
	if out, code := userExec(t, m, source, source, `echo later > /data/note.txt && sync && echo ok`); code != 0 || !strings.Contains(out, "ok") {
		t.Fatalf("the source stopped writing after the fork: %q exit %d", out, code)
	}
	if err := m.PublishSandboxCapture(ctx, forked.Snapshot.StorageKey); err != nil {
		t.Fatal(err)
	}
	stored, err := forked.Named[0].Upload(ctx, shared)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("version: %d chunks of data", stored.Manifest.DataChunks())

	for _, name := range []string{"a", "b"} {
		id, private := "sbx-fw-"+name, "nv-fork-"+name
		held.mu.Lock()
		held.all = false
		held.mu.Unlock()
		begun = time.Now()
		volume, err := there.RestoreBackupFrom(ctx, held, account, volumeID, private, version)
		if err != nil {
			t.Fatalf("fork %s volume: %v", name, err)
		}
		placed := time.Since(begun)
		if !there.Loading(account, private) {
			t.Fatal("the volume was restored whole")
		}
		fork := req
		fork.Instance, fork.SandboxID, fork.Snapshot, fork.SessionCapture, fork.ForkedFrom = id, id, forked.Snapshot, true, source
		fork.NamedVolumes = []SandboxNamedVolumeDrive{{Path: volume, MountPath: "/data"}}
		// Downloads start late: the VM boots on a volume without data.
		go func() { time.Sleep(time.Second); held.let() }()
		inst, err := m.WakeSandbox(ctx, fork)
		if err != nil {
			t.Fatalf("fork %s: %v", name, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), id) })
		if inst.Method != WakeRestore {
			t.Fatalf("fork %s booted by %s: %q (%s)", name, inst.Method, inst.RestoreError, inst.RestoreFallbackReason)
		}
		t.Logf("fork %s: volume placed in %d ms, running after %d ms", name, placed.Milliseconds(), time.Since(begun).Milliseconds())
		out, code := userExec(t, m, id, id, fmt.Sprintf(`cat /tmp/mem.txt /data/note.txt
[ "$(sha256sum /data/big | cut -d' ' -f1)" = "$(cat /data/big.sum)" ] && echo intact
echo fork-%s > /data/note.txt && sync && cat /data/note.txt; ls /data`, name))
		for _, want := range []string{"in-memory\n", "at-the-fork\n", "intact\n", "fork-" + name + "\n"} {
			if code != 0 || !strings.Contains(out, want) {
				t.Fatalf("fork %s lacks %q (exit %d):\n%s", name, want, code, out)
			}
		}
		for deadline := time.Now().Add(30 * time.Second); there.Loading(account, private); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("fork %s volume never finished loading", name)
			}
		}
	}
	for id, want := range map[string]string{source: "later", "sbx-fw-a": "fork-a", "sbx-fw-b": "fork-b"} {
		if out, code := userExec(t, m, id, id, `cat /data/note.txt`); code != 0 || strings.TrimSpace(out) != want {
			t.Fatalf("%s reads %q (exit %d), want %s", id, out, code, want)
		}
	}
	// What each leaves is a sound filesystem.
	for _, id := range []string{source, "sbx-fw-a", "sbx-fw-b"} {
		if err := m.SyncSandbox(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := m.Destroy(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	for v, ids := range map[*SandboxVolumes][]string{here: {volumeID}, there: {"nv-fork-a", "nv-fork-b"}} {
		for _, id := range ids {
			p, err := v.Path(account, id)
			if err != nil {
				t.Fatal(err)
			}
			if err := v.ReplayJournal(ctx, account, id); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
			if out, err := exec.CommandContext(ctx, "e2fsck", "-fn", p).CombinedOutput(); err != nil {
				t.Fatalf("%s is damaged: %v\n%s", id, err, out)
			}
		}
	}
}
