//go:build metal

package fcvm

// adr: 956 — a VM restores from a memory file whose pages share image blocks,
// and from one that shares runs with another memory file (amendment 2026-10-31).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// TestMetalWakeAfterMemorySharing parks a real guest, shares its memory
// file's pages with the base and layer blocks they copied, and restores from
// the shared file. Every wake must be a snapshot restore, and sharing must not
// change a byte of the memory file. Run with TMPDIR on XFS (reflink=1): the
// memory file and the images must share one filesystem that can share blocks.
func TestMetalWakeAfterMemorySharing(t *testing.T) {
	work := t.TempDir()
	kernel, base, layer := memoryShareMetalImages(t, work)
	fcVersion, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatalf("detect firecracker version: %v", err)
	}
	snapshotRoot := filepath.Join(work, "store")
	if err := os.MkdirAll(filepath.Join(snapshotRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapshotRoot)
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 30*time.Second).WithStorage(store)
	m := NewManager(wire.ExecRunner{}, vmm,
		Paths{Kernel: kernel}, fcVersion, nil, nil)
	withCgroupRootAt(t, "/sys/fs/cgroup")

	ctx := context.Background()
	const instance = "memshare"
	snap := &Snapshot{
		FCVersion:         fcVersion,
		StorageKey:        "snap/memshare/mem",
		VMStateStorageKey: "snap/memshare/vmstate",
		VMStatePath:       filepath.Join(work, "vmstate"),
	}
	spec := SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}
	if _, err := m.ColdBoot(ctx, ColdBootRequest{
		Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128,
	}); err != nil {
		t.Fatalf("cold boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	if _, err := m.Park(ctx, instance, spec); err != nil {
		t.Fatalf("park: %v", err)
	}
	memPath, ok, err := store.LocalPath(snap.StorageKey)
	if err != nil || !ok {
		t.Fatalf("resolve memory file: ok=%v err=%v", ok, err)
	}
	size, allocated := fileSizes(t, memPath)
	// Production's jail is tmpfs, so publication crosses filesystems and must
	// leave zero pages as holes. On a host whose jail shares the store's
	// filesystem it is a rename, which keeps Firecracker's full-size file.
	if fileDevice(t, vmm.chrootBase) == fileDevice(t, memPath) {
		t.Logf("jail %s is on the store's filesystem: density not checked (set FAAS_TEST_JAIL_BASE to a tmpfs)", vmm.chrootBase)
	} else if allocated >= size*9/10 {
		t.Fatalf("published memory is dense: %d of %d bytes allocated", allocated, size)
	}
	t.Logf("published memory: %d bytes logical, %d allocated", size, allocated)

	const cycles = 10
	for i := range cycles {
		before := fileDigest(t, memPath)
		shared, err := storage.ShareMemoryWithImages(ctx, memPath, []string{layer, base})
		if errors.Is(err, storage.ErrBlockSharingUnsupported) {
			t.Skipf("TMPDIR %s cannot share blocks; run on XFS with reflink=1", os.TempDir())
		}
		if err != nil {
			t.Fatalf("cycle %d: share memory: %v", i, err)
		}
		if shared == 0 {
			t.Fatalf("cycle %d: no memory page shared with the base or layer", i)
		}
		if after := fileDigest(t, memPath); after != before {
			t.Fatalf("cycle %d: sharing changed the memory file", i)
		}
		inst, err := m.Wake(ctx, WakeRequest{
			Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128, Snapshot: snap,
		})
		if err != nil {
			t.Fatalf("cycle %d: wake from shared memory: %v", i, err)
		}
		if inst.Method != WakeRestore {
			t.Fatalf("cycle %d: woke by %s, want a snapshot restore", i, inst.Method)
		}
		t.Logf("cycle %d: restored from memory sharing %d bytes with its images", i, shared)
		if _, err := m.Park(ctx, instance, spec); err != nil {
			t.Fatalf("cycle %d: park: %v", i, err)
		}
	}
	if m.LeasedCount() != 0 {
		t.Errorf("leaked leases: %d", m.LeasedCount())
	}
}

// TestMetalWakeAfterMemoryPeerSharing covers the ADR-956 amendment of
// 2026-10-31: a memory file shares runs with another memory file on the node.
// Two guests boot from the same images and park. The second's memory file is
// shared with its images, then with the first's memory file, as snapshothipd
// does. Both must then restore from the shared files, and sharing must not
// change a byte of either. Restore times before and after sharing are logged,
// cold (page cache dropped) and warm, as evidence for the restore budget.
// Run with TMPDIR on XFS (reflink=1).
func TestMetalWakeAfterMemoryPeerSharing(t *testing.T) {
	work := t.TempDir()
	kernel, base, layer := memoryShareMetalImages(t, work)
	fcVersion, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatalf("detect firecracker version: %v", err)
	}
	snapshotRoot := filepath.Join(work, "store")
	if err := os.MkdirAll(filepath.Join(snapshotRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapshotRoot)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 30*time.Second).WithStorage(store),
		Paths{Kernel: kernel}, fcVersion, nil, nil)
	withCgroupRootAt(t, "/sys/fs/cgroup")
	ctx := context.Background()

	type guest struct {
		instance string
		snap     *Snapshot
		mem      string
	}
	park := func(instance string) guest {
		snap := &Snapshot{
			FCVersion:         fcVersion,
			StorageKey:        "snap/" + instance + "/mem",
			VMStateStorageKey: "snap/" + instance + "/vmstate",
			VMStatePath:       filepath.Join(work, instance+".vmstate"),
		}
		spec := SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}
		if _, err := m.ColdBoot(ctx, ColdBootRequest{
			Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128,
		}); err != nil {
			t.Fatalf("%s: cold boot: %v", instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
		if _, err := m.Park(ctx, instance, spec); err != nil {
			t.Fatalf("%s: park: %v", instance, err)
		}
		mem, ok, err := store.LocalPath(snap.StorageKey)
		if err != nil || !ok {
			t.Fatalf("%s: resolve memory file: ok=%v err=%v", instance, ok, err)
		}
		return guest{instance: instance, snap: snap, mem: mem}
	}
	// wake restores g from its parked capture and stops it again without a
	// new capture, so every wake reads the same memory file, as repeated
	// wakes of a parked app do.
	wake := func(g guest, cold bool) time.Duration {
		if cold {
			dropPageCache(t)
		}
		start := time.Now()
		inst, err := m.Wake(ctx, WakeRequest{
			Instance: g.instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128, Snapshot: g.snap,
		})
		took := time.Since(start)
		if err != nil {
			t.Fatalf("%s: wake: %v", g.instance, err)
		}
		if inst.Method != WakeRestore {
			t.Fatalf("%s: woke by %s, want a snapshot restore", g.instance, inst.Method)
		}
		if err := m.Destroy(ctx, g.instance); err != nil {
			t.Fatalf("%s: destroy after wake: %v", g.instance, err)
		}
		return took
	}
	// FAAS_MEMORY_SHARE_BENCH_CYCLES raises the restores per measurement for
	// a timing comparison; the default keeps the test short.
	cycles := 5
	if raw := os.Getenv("FAAS_MEMORY_SHARE_BENCH_CYCLES"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			t.Fatalf("FAAS_MEMORY_SHARE_BENCH_CYCLES=%q: want a positive integer", raw)
		}
		cycles = n
	}
	// extents logs how many extents the memory file has: every shared range
	// is one, and a restore reads the file in that layout.
	extents := func(label, path string) {
		out, err := exec.Command("filefrag", path).CombinedOutput()
		if err != nil {
			t.Logf("%s: filefrag unavailable: %v", label, err)
			return
		}
		t.Logf("%s: %s", label, strings.TrimSpace(string(out)))
	}
	measure := func(label string, g guest) {
		for _, cold := range []bool{true, false} {
			var took []time.Duration
			for range cycles {
				took = append(took, wake(g, cold))
			}
			slices.Sort(took)
			kind := "warm"
			if cold {
				kind = "cold"
			}
			t.Logf("%s, %s page cache: wake p50 %s, min %s, max %s over %d restores",
				label, kind, took[len(took)/2].Round(time.Millisecond), took[0].Round(time.Millisecond),
				took[len(took)-1].Round(time.Millisecond), cycles)
		}
	}

	a := park("peer-a")
	b := park("peer-b")
	extents("unshared", b.mem)
	measure("unshared", b)

	digestA, digestB := fileDigest(t, a.mem), fileDigest(t, b.mem)
	imageShared, err := storage.ShareMemoryWithImages(ctx, b.mem, []string{layer, base})
	if errors.Is(err, storage.ErrBlockSharingUnsupported) {
		t.Skipf("TMPDIR %s cannot share blocks; run on XFS with reflink=1", os.TempDir())
	}
	if err != nil {
		t.Fatalf("share memory with images: %v", err)
	}
	extents("shared with images", b.mem)
	measure("shared with images", b)
	peerShared, err := storage.ShareMemoryWithPeers(ctx, b.mem, []string{a.mem})
	if err != nil {
		t.Fatalf("share memory with the other memory file: %v", err)
	}
	if peerShared == 0 {
		t.Fatal("no memory run shared with the other guest's memory file")
	}
	if fileDigest(t, a.mem) != digestA || fileDigest(t, b.mem) != digestB {
		t.Fatal("sharing changed a memory file")
	}
	size, allocated := fileSizes(t, b.mem)
	t.Logf("memory file: %d bytes logical, %d allocated; %d shared with images, %d with the other memory file",
		size, allocated, imageShared, peerShared)

	extents("shared with images and peer", b.mem)
	measure("shared with images and peer", b)
	// The file that holds the shared blocks restores too.
	wake(a, true)
	if fileDigest(t, a.mem) != digestA || fileDigest(t, b.mem) != digestB {
		t.Fatal("a restore changed a shared memory file")
	}
	if m.LeasedCount() != 0 {
		t.Errorf("leaked leases: %d", m.LeasedCount())
	}
}

// memoryShareMetalImages returns the kernel and copies of the base and layer
// in dir: the operator's FAAS_TEST_* fixtures when set, otherwise the
// self-contained v6 fixture built from this checkout, so the memory-sharing
// tests run from a plain `make test-metal` on any acceptance host. The images
// must sit on the same filesystem as the memory files for blocks to be shared.
func memoryShareMetalImages(t *testing.T, dir string) (kernel, base, layer string) {
	t.Helper()
	kernel = os.Getenv("FAAS_TEST_KERNEL")
	if kernel == "" {
		kernel = "/srv/fc/base/vmlinux-6.1.134"
	}
	if _, err := os.Stat(kernel); err != nil {
		t.Skipf("kernel %s unavailable: %v (set FAAS_TEST_KERNEL)", kernel, err)
	}
	base, layer = filepath.Join(dir, "base.ext4"), filepath.Join(dir, "layer.ext4")
	if b, l := os.Getenv("FAAS_TEST_BASE_ROOTFS"), os.Getenv("FAAS_TEST_LAYER_ROOTFS"); b != "" && l != "" {
		return kernel, copyMetalFixture(t, b, base), copyMetalFixture(t, l, layer)
	}
	if err := buildV6BaseExt4(base, repoRoot(t)); err != nil {
		t.Fatalf("build base fixture: %v", err)
	}
	if err := buildV6LayerExt4Size(layer, 64); err != nil {
		t.Fatalf("build layer fixture: %v", err)
	}
	return kernel, base, layer
}

func copyMetalFixture(t *testing.T, src, dst string) string {
	t.Helper()
	in, err := os.Open(src) //nolint:forbidigo // operator-supplied metal fixture.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:forbidigo // test-owned temp path.
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

func fileSizes(t *testing.T, path string) (size, allocated int64) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size(), info.Sys().(*syscall.Stat_t).Blocks * 512
}

func fileDevice(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(info.Sys().(*syscall.Stat_t).Dev) //nolint:unconvert // Dev's width differs by architecture.
}

func fileDigest(t *testing.T, path string) [32]byte {
	t.Helper()
	f, err := os.Open(path) //nolint:forbidigo // test-owned snapshot file.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// pathlessStore hides that a store's files are local, so the node cache serves
// its own copy, as over production's object store.
type pathlessStore struct{ storage.StorageBackend }

// TestMetalWakeWhileMemoryIsShared restores a guest again and again while
// passes keep swapping the cached memory file under it (ADR-956, amendment
// 2026-12-27). Every wake must be a snapshot restore. Run with TMPDIR on XFS.
func TestMetalWakeWhileMemoryIsShared(t *testing.T) {
	// Publish as with production's object store: a new file renamed over the
	// cache entry. Any other store kind rewrites the entry in place when the
	// jail is on another filesystem, which production never does.
	t.Setenv("FAAS_STORAGE_BACKEND", "s3")
	work := t.TempDir()
	kernel, base, layer := memoryShareMetalImages(t, work)
	fcVersion, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatalf("detect firecracker version: %v", err)
	}
	store, err := storage.NewLocalStorageBackend(filepath.Join(work, "store"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(pathlessStore{store}, filepath.Join(work, "cache"), 4<<30)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 30*time.Second).WithStorage(cache),
		Paths{Kernel: kernel}, fcVersion, nil, nil)
	withCgroupRootAt(t, "/sys/fs/cgroup")
	ctx := t.Context()
	const instance, layerKey = "memswap", "apps/memswap/dep.ext4"
	snap := &Snapshot{
		FCVersion: fcVersion, StorageKey: "snap/memswap/mem", VMStateStorageKey: "snap/memswap/vmstate",
		VMStatePath: filepath.Join(work, "vmstate"),
	}
	spec := SnapshotSpec{VMStatePath: snap.VMStatePath, StorageKey: snap.StorageKey, VMStateStorageKey: snap.VMStateStorageKey}
	if _, err := m.ColdBoot(ctx, ColdBootRequest{
		Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128,
	}); err != nil {
		t.Fatalf("cold boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
	if _, err := m.Park(ctx, instance, spec); err != nil {
		t.Fatalf("park: %v", err)
	}
	memPath := storage.CacheFileForKey(cache.Root(), snap.StorageKey)
	// Later captures keep most of the first one's memory, so an image that
	// holds the first gives every pass something to share.
	first, err := os.Open(memPath)
	if err != nil {
		t.Fatal(err)
	}
	err = cache.Put(ctx, layerKey, first)
	_ = first.Close()
	if err != nil {
		t.Fatal(err)
	}
	stop, stopped, passes, swaps := make(chan struct{}), make(chan struct{}), 0, 0
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = unix.Removexattr(memPath, "user.faas.memory-shared")
			got, err := storage.NewMemoryShareIndex().ShareSnapshotMemory(ctx, cache, snap.StorageKey, []string{layerKey})
			if err != nil {
				t.Errorf("pass: %v", err)
				return
			}
			passes++
			if got.SharedBytes > 0 && !got.Skipped {
				swaps++
			}
		}
	}()
	for i := range 25 {
		inst, err := m.Wake(ctx, WakeRequest{
			Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer, VcpuCount: 2, MemSizeMiB: 128, Snapshot: snap,
		})
		if err != nil {
			t.Errorf("wake %d: %v", i, err)
			break
		}
		if inst.Method != WakeRestore {
			t.Errorf("wake %d was a %s, want a snapshot restore", i, inst.Method)
		}
		if _, err := m.Park(ctx, instance, spec); err != nil {
			t.Errorf("park %d: %v", i, err)
			break
		}
	}
	close(stop)
	<-stopped
	t.Logf("%d passes, %d swaps during the wakes", passes, swaps)
	if swaps == 0 {
		t.Fatal("no pass swapped the memory file; is TMPDIR on XFS with reflink=1?")
	}
}

// TestMetalBindWhileMemoryIsShared binds a cached file again and again while
// passes keep swapping it (ADR-956, amendment 2026-12-27). A bind opens the
// file and then mounts it by name, and both must be the same file.
func TestMetalBindWhileMemoryIsShared(t *testing.T) {
	v, _, _, root := metalAssetFixture(t)
	store, err := storage.NewLocalStorageBackend(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(pathlessStore{store}, filepath.Join(root, "cache"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	const memKey, layerKey = "snap/bindswap/mem", "apps/bindswap/dep.ext4"
	content := make([]byte, 256<<10)
	for i := range content {
		content[i] = byte(i>>12) + 1
	}
	for _, key := range []string{memKey, layerKey} {
		if err := cache.Put(t.Context(), key, bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
	}
	source, jail := storage.CacheFileForKey(cache.Root(), memKey), filepath.Join(root, "jail")
	if err := os.Mkdir(jail, 0o700); err != nil {
		t.Fatal(err)
	}
	stop, stopped, swaps := make(chan struct{}), make(chan struct{}), 0
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = unix.Removexattr(source, "user.faas.memory-shared")
			got, err := storage.NewMemoryShareIndex().ShareSnapshotMemory(t.Context(), cache, memKey, []string{layerKey})
			if err != nil {
				t.Errorf("pass: %v", err)
				return
			}
			if got.SharedBytes > 0 {
				swaps++
			}
		}
	}()
	binds := 0
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); binds++ {
		if _, err := v.bindImage(jail, source, "image", idLive, 0o044, true); err != nil {
			t.Errorf("bind %d: %v", binds, err)
			break
		}
		if err := v.unmountBindMounts(idLive); err != nil {
			t.Errorf("unmount %d: %v", binds, err)
			break
		}
	}
	close(stop)
	<-stopped
	t.Logf("%d binds during %d swaps", binds, swaps)
	if swaps == 0 {
		t.Fatal("no pass swapped the file; is TMPDIR on XFS with reflink=1?")
	}
}
