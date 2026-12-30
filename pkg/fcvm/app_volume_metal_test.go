//go:build metal

package fcvm

// adr: 20261228093500 §2–§3 — an app's VM mounts the volume versions its
// deployment reads before the app starts, from a node copy that outlives it.
// Its snapshot restores with the same version, as several VMs at once and on a
// node that has to download the copy first. A version that is gone fails the
// wake and leaves nothing behind.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// storeAppVolumeVersion stores a version of a volume holding note.txt.
func storeAppVolumeVersion(t *testing.T, store storage.StorageBackend, dir, account, volume, version, note string) {
	t.Helper()
	ctx := context.Background()
	volumes := NewSandboxVolumes(filepath.Join(dir, "writer-"+version))
	path, _, err := volumes.Ensure(ctx, account, volume, 1)
	if err != nil {
		t.Fatal(err)
	}
	seed := t.TempDir()
	if err := os.WriteFile(filepath.Join(seed, "note.txt"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfs.ext4", "-q", "-F", "-d", seed, path).CombinedOutput(); err != nil {
		t.Fatalf("fill the volume: %v: %s", err, out)
	}
	if _, err := volumes.Backup(ctx, store, account, volume, version); err != nil {
		t.Fatalf("store the version: %v", err)
	}
}

// roomyDisk is a host with space: a full test box is not what these test.
func roomyDisk(string) (size, free int64, err error) { return 100 << 30, 90 << 30, nil }

// appVolumeNote reads a file of an app's volume through the app.
func appVolumeNote(t *testing.T, inst *Instance, path string) string {
	t.Helper()
	url := "http://" + inst.Lease.HostIP.String() + ":8080" + path
	if _, err := firstResponse(url, 30*time.Second); err != nil { // it closes the body
		t.Fatalf("read %s through the app: %v", path, err)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("read %s through the app: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("read %s through the app: status %d, %v", path, resp.StatusCode, err)
	}
	return string(body)
}

func TestMetalAppVolumes(t *testing.T) {
	work, err := os.MkdirTemp("/srv/fc", ".app-volumes-metal-")
	if err != nil {
		work = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(work) })
	}
	kernel, base, layer := memoryShareMetalImages(t, work)
	fcVersion, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	ctx := context.Background()
	shared, err := storage.NewLocalStorageBackend(filepath.Join(work, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if err := shared.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader([]byte(`{"image":"metal-app-volumes","findings":{"CRITICAL":0}}`))); err != nil {
		t.Fatal(err)
	}
	account, volume, first, second := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	storeAppVolumeVersion(t, shared, work, account, volume, first, "one")
	storeAppVolumeVersion(t, shared, work, account, volume, second, "two")

	node := func(name string) (*Manager, *VolumeReadCache) {
		t.Helper()
		cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(work, name, "cache"), 0)
		if err != nil {
			t.Fatal(err)
		}
		reads := NewVolumeReadCache(filepath.Join(work, name, "volume-reads"), 8<<30, NewSandboxVolumes(filepath.Join(work, name, "volumes")))
		reads.disk = roomyDisk
		m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 60*time.Second).WithStorage(cache), Paths{Kernel: kernel}, fcVersion, nil, nil)
		m.WithStorage(cache)
		return m.WithVolumeReads(reads), reads
	}
	m, reads := node("node-a")
	request := func(instance, version string, snap *Snapshot) WakeRequest {
		return WakeRequest{Instance: instance, AccountID: account, Plan: api.PlanPro, BaseKey: base, LayerKey: layer,
			VcpuCount: 1, MemSizeMiB: 128, Snapshot: snap,
			ReadVolumes: []ReadVolume{{VolumeID: volume, VersionID: version, MountPath: "/models"}}}
	}
	wake := func(m *Manager, instance, version string, snap *Snapshot, method WakeMethod, note string) {
		t.Helper()
		start := time.Now()
		inst, err := m.Wake(ctx, request(instance, version, snap))
		if err != nil {
			t.Fatalf("wake %s: %v", instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
		t.Logf("%s: %s in %s", instance, inst.Method, time.Since(start).Round(time.Millisecond))
		if inst.Method != method {
			t.Fatalf("%s woke by %s, want %s", instance, inst.Method, method)
		}
		if got := appVolumeNote(t, inst, "/models/note.txt"); got != note {
			t.Fatalf("%s reads %q, want %q", instance, got, note)
		}
	}

	wake(m, "appvol-first", first, nil, WakeColdBoot, "one")
	copyPath, err := reads.path(account, first)
	if err != nil {
		t.Fatal(err)
	}
	before := fileDigest(t, copyPath)
	snap := &Snapshot{FCVersion: fcVersion, StorageKey: "snap/app-volumes/mem", VMStateStorageKey: "snap/app-volumes/vmstate",
		VMStatePath: filepath.Join(work, "vmstate")}
	if _, err := m.Park(ctx, "appvol-first", SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey,
		VMStateStorageKey: snap.VMStateStorageKey, Storage: shared}); err != nil {
		t.Fatalf("park: %v", err)
	}
	// A parked app holds no read, and the node keeps the copy for its wake.
	if len(reads.readers) != 0 || !reads.Has(account, first) {
		t.Fatalf("after the park: readers %v, copy kept %v", reads.readers, reads.Has(account, first))
	}

	// Two VMs from one snapshot, beside a deployment on newer data.
	wake(m, "appvol-a", first, snap, WakeRestore, "one")
	wake(m, "appvol-b", first, snap, WakeRestore, "one")
	wake(m, "appvol-new", second, nil, WakeColdBoot, "two")
	if n := len(reads.readers[copyPath]); n != 2 {
		t.Fatalf("%d VMs counted as reading the first version, want 2", n)
	}
	if fileDigest(t, copyPath) != before {
		t.Fatal("a VM changed the node's copy")
	}

	// A node that never had the version downloads it and restores.
	other, otherReads := node("node-b")
	if otherReads.Has(account, first) {
		t.Fatal("the second node starts with the copy")
	}
	wake(other, "appvol-other", first, snap, WakeRestore, "one")

	if _, err := other.Wake(ctx, request("appvol-gone", uuid.NewString(), nil)); err == nil {
		t.Fatal("a VM booted without its volume version")
	}
	for _, id := range []string{"appvol-a", "appvol-b", "appvol-new"} {
		if err := m.Destroy(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := other.Destroy(ctx, "appvol-other"); err != nil {
		t.Fatal(err)
	}
	if m.LeasedCount() != 0 || other.LeasedCount() != 0 || len(reads.readers) != 0 || len(otherReads.readers) != 0 {
		t.Fatalf("left: leases %d and %d, readers %v and %v", m.LeasedCount(), other.LeasedCount(), reads.readers, otherReads.readers)
	}
}
