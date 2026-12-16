//go:build metal

// adr: 192
// spec: §6.3

package fcvm

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

// TestMetalRestoreTimingBench measures the per-phase cost of a real snapshot
// restore on a native KVM host using the legacy jail device path. For the
// journaled device path use TestMetalNativeJailDeviceHandoff.
// It is the reusable harness behind the §6.3
// wake budget: the acceptance gate (scripts/ops/wake_performance_gate.py)
// needs a whole control plane, which is exactly what a bare acceptance node
// does not have, so before this there was no way to attribute vmmd's own
// restore window on hardware.
//
// The measurement is the JailerVMM.Restore breakdown, captured from the
// "restore timing breakdown" Debug record rather than by changing the
// production signature — Restore deliberately returns only an error, and a
// benchmark is not a reason to widen it.
//
// Opt-in: set FAAS_RESTORE_BENCH_CYCLES=N. Unset, the test skips, so the
// metal gate's cost is unchanged. Each cycle is a full park→restore, so the
// snapshot is re-read from disk every time; the page cache stays warm across
// cycles, which is the steady-state a production wake sees on a node that is
// already serving.
//
//	FAAS_RESTORE_BENCH_CYCLES=30 make test-metal PKGS=./pkg/fcvm \
//	  RUN_REGEX=TestMetalRestoreTimingBench RUN_ARGS=-v
//
// FAAS_RESTORE_BENCH_JSON=<path> additionally writes one JSON object per
// cycle so two commits can be diffed offline.
func TestMetalRestoreTimingBench(t *testing.T) {
	cycles := benchCycles(t)
	// Guest RAM is the variable the fault-bound phases scale with, so it must
	// be settable: every earlier run used 128 MiB while the production app
	// measured at 130 ms resume_hook is 1024 MB, and comparing the two
	// without saying so overstates how good the platform looks.
	memMiB := benchMemMiB(t)
	vcpus := benchVCPUs(t)

	// Self-contained fixture: the harness must run from a plain
	// `make test-metal` on any designated acceptance host, not only from
	// inside run-native-metal-smoke.sh (which builds its own guest and
	// exports FAAS_TEST_BASE_ROOTFS / FAAS_TEST_LAYER_ROOTFS). Only the
	// kernel is taken from the host, defaulting to the same path the smoke
	// script defaults to.
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	if kernel == "" {
		kernel = "/srv/fc/base/vmlinux-6.1.134"
	}
	if _, err := os.Stat(kernel); err != nil {
		t.Skipf("kernel %s unavailable: %v (set FAAS_TEST_KERNEL)", kernel, err)
	}
	// Fixture placement is load-bearing for the measurement, not a detail.
	// reflinkCloneTemp creates drive1's clone NEXT TO ITS SOURCE, so a layer
	// on the test's default tmpdir cannot FICLONE and silently degrades to a
	// full copy — a first run measured stage_writable at 189 ms for a 64 MB
	// layer purely from that. Production layers live on the XFS reflink
	// volume, so the fixture must too or the number is fiction.
	dir := benchFixtureDir(t)
	base := filepath.Join(dir, "bench-base.ext4")
	layer := filepath.Join(dir, "bench-layer.ext4")
	// FAAS_RESTORE_BENCH_PMEM_DIR ("auto" or a directory on the base's
	// reflink mount) boots and restores the base as the account's pmem copy,
	// as production does by default (ADR-908). It needs Firecracker 1.16+, a
	// guest kernel with VIRTIO_PMEM and DAX, and a reflink filesystem.
	pmemDir := os.Getenv("FAAS_RESTORE_BENCH_PMEM_DIR")
	buildBase := func() error { return buildV6BaseExt4(base, repoRoot(t)) }
	if pmemDir != "" {
		buildBase = func() error { return buildV6BaseExt4With(base, repoRoot(t), 8080, PmemBaseLabel, "-b", "4096") }
	}
	if err := buildBase(); err != nil {
		t.Fatalf("build base fixture: %v", err)
	}
	// Production pads every app layer to its plan cap (Scale: 2 GiB) and the
	// reflink clone's cost follows the image, so the size must be settable.
	if err := buildV6LayerExt4Size(layer, benchLayerMiB(t)); err != nil {
		t.Fatalf("build layer fixture: %v", err)
	}

	fcVersion, err := DetectFirecrackerVersion(context.Background())
	if err != nil {
		t.Fatalf("detect firecracker version: %v", err)
	}
	snapshotRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(snapshotRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(snapshotRoot)
	if err != nil {
		t.Fatal(err)
	}

	capture := newRestoreBreakdownCapture(t)
	defer capture.restore()

	// FAAS_RESTORE_BENCH_CACHE_MISS=1 restores through an empty node cache
	// every cycle. That is a wake on a node that does not hold the snapshot:
	// the memory and vmstate are fetched from the canonical store into the
	// node cache before the restore can load them.
	var backend storage.StorageBackend = store
	var nodeCache *storage.LocalCacheBackend
	cacheMiss := os.Getenv("FAAS_RESTORE_BENCH_CACHE_MISS") == "1"
	if cacheMiss {
		// Production keeps the node cache on the filesystem of vmmd's
		// TMPDIR, so a fetched fill is hard-linked into place rather than
		// copied; FAAS_RESTORE_BENCH_CACHE_DIR puts it there.
		cacheDir := os.Getenv("FAAS_RESTORE_BENCH_CACHE_DIR")
		if cacheDir == "" {
			cacheDir = filepath.Join(dir, "node-cache")
		}
		nodeCache, err = storage.NewLocalCacheBackend(remoteOnlyStore{store}, cacheDir, 64<<30)
		if err != nil {
			t.Fatal(err)
		}
		backend = nodeCache
		t.Log("restoring through an empty node cache every cycle")
	}

	vmm := newMetalVMM(t, 30*time.Second).WithStorage(backend)
	account := ""
	if pmemDir != "" {
		if !PmemBaseSupported(fcVersion) {
			t.Skipf("Firecracker %s has no virtio-pmem", fcVersion)
		}
		if bits, ok := pmemHostSupported(); !ok {
			t.Skipf("host has %d physical address bits; pmem needs %d", bits, PmemMinPhysAddrBits)
		}
		vmm.WithPmemBase(pmemDir)
		account = "restore-bench"
		t.Logf("pmem base: %s", pmemDir)
	}
	stageBenchMountHelper(t, vmm)
	// Warnings reach stderr so a restore that fell back to a cold boot says why.
	warnings := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, fcVersion, warnings, nil)
	attachBenchResourceJournal(t, m)
	if n := benchPreparedNetworks(t); n > 0 {
		if err := m.EnablePreparedNetworks(context.Background(), n); err != nil {
			t.Fatalf("enable prepared networks: %v", err)
		}
		t.Cleanup(func() { _ = m.ClosePreparedNetworks() })
		t.Logf("prepared wake networks: %d", n)
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cycles+4)*time.Minute)
	defer cancel()

	const instance = "restore-bench"
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })

	snapDir := t.TempDir()
	snap := &Snapshot{
		FCVersion:         fcVersion,
		StorageKey:        "snap/restore-bench/mem",
		VMStateStorageKey: "snap/restore-bench/vmstate",
		VMStatePath:       filepath.Join(snapDir, "vmstate"),
	}
	spec := SnapshotSpec{
		VMStatePath:       snap.VMStatePath,
		StorageKey:        snap.StorageKey,
		VMStateStorageKey: snap.VMStateStorageKey,
	}

	// Prime once: a cold boot produces the first snapshot. Everything measured
	// below is a restore of that same machine state, which is what a customer
	// wake does after the idle reaper has parked the app.
	if _, err := m.ColdBoot(ctx, ColdBootRequest{
		Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer,
		VcpuCount: vcpus, MemSizeMiB: memMiB, AccountID: account,
	}); err != nil {
		t.Fatalf("prime cold boot: %v", err)
	}
	if _, err := m.Park(ctx, instance, spec); err != nil {
		t.Fatalf("prime park: %v", err)
	}

	// FAAS_RESTORE_BENCH_ENV_KEYS adds plaintext app env, which is the second
	// pre-boot writer alongside the service-discovery resolver. That is the
	// whole point of the ADR-192 A/B: before ADR-192 each writer took its own
	// loop mount of drive1, after it they share one. With the default of 0 the
	// harness measures the single-writer (resolver only) shape.
	apiEnv := benchAPIEnvEntries(t)
	t.Logf("guest: %d MiB, %d vCPU", memMiB, vcpus)
	t.Logf("pre-boot writers this run: resolver + %d api env keys", len(apiEnv))

	// FAAS_RESTORE_BENCH_TOUCH_BASE=1 bumps the base's mtime before every
	// wake, as the node cache's LRU touch does on every read in production
	// (storage.LocalCacheBackend.touchCacheFile).
	touchBase := os.Getenv("FAAS_RESTORE_BENCH_TOUCH_BASE") == "1"
	dropCaches := os.Getenv("FAAS_RESTORE_BENCH_DROP_CACHES") == "1"
	if dropCaches {
		t.Log("dropping page cache before every restore: faults will be served from disk")
	}

	capture.reset()
	wall := make([]int64, 0, cycles)
	for i := 0; i < cycles; i++ {
		// An idle acceptance node keeps the snapshot hot in page cache, so
		// every restore faults from RAM. A production node does not: node-2
		// writes 150-190 GiB of snapshots a day, which evicts exactly these
		// pages. That is the leading explanation for resume_hook being
		// ~130 ms in production against ~33 ms here, and it is why guest RAM
		// alone changed nothing (128 MiB and 1024 MiB both measured ~33 ms --
		// configured RAM is not working set).
		//
		// Dropping the cache makes this harness model the contended node
		// rather than the quiet one, and discriminates the two candidate
		// fixes: if resume_hook moves, the cost is fault I/O and prefetch
		// helps; if it does not, the cost is fault COUNT and only hugepages
		// or UFFD can help.
		if cacheMiss {
			evictFromNodeCache(t, nodeCache, snap.StorageKey, snap.VMStateStorageKey)
		}
		if dropCaches {
			dropPageCache(t)
		}
		if touchBase {
			now := time.Now()
			if err := os.Chtimes(base, now, now); err != nil {
				t.Fatalf("touch base: %v", err)
			}
		}
		started := time.Now()
		out, err := m.Wake(ctx, WakeRequest{
			Instance: instance, Plan: "pro", BaseKey: base, LayerKey: layer,
			VcpuCount: vcpus, MemSizeMiB: memMiB, Snapshot: snap,
			APIEnvEntries: apiEnv, AccountID: account,
		})
		if err != nil {
			t.Fatalf("cycle %d: wake: %v", i, err)
		}
		if out.Method != WakeRestore {
			t.Fatalf("cycle %d: method = %s, want restore (the benchmark must not silently measure cold boots)", i, out.Method)
		}
		wall = append(wall, time.Since(started).Milliseconds())
		if _, err := m.Park(ctx, instance, spec); err != nil {
			t.Fatalf("cycle %d: park: %v", i, err)
		}
	}

	rows := capture.rows()
	if len(rows) != cycles {
		t.Fatalf("captured %d restore breakdowns, want %d — the Debug record or its message changed", len(rows), cycles)
	}
	// The resource journal option does not enable native process recovery.
	// Confirm the actual device path before reporting or exporting results.
	for i, ms := range wall {
		native, hasNative := rows[i]["jail_device_native"]
		networkless, hasNetworkless := rows[i]["jail_device_networkless"]
		if !hasNative || !hasNetworkless || native != 0 || networkless != 0 {
			t.Fatalf("cycle %d: expected a labeled legacy networked restore, got %v", i, rows[i])
		}
		rows[i]["wall_ms"] = ms
	}
	t.Log("jail_device_native=false jail_device_networkless=false (legacy networked restore)")

	if pmemDir != "" {
		logPmemCopies(t, vmm, base)
	}
	reportRestoreTiming(t, rows)
	if path := os.Getenv("FAAS_RESTORE_BENCH_JSON"); path != "" {
		writeRestoreTimingJSON(t, path, rows)
	}
}

// remoteOnlyStore hides the local store's paths, so the node cache in front
// of it has to fetch, as it does from the remote store in production.
type remoteOnlyStore struct{ storage.StorageBackend }

// evictFromNodeCache removes keys from the bench's node cache only, never from
// the canonical store, so the next restore of them misses. A cache that
// installs fills in the background is drained first, or a fill installed
// after this would turn the next miss into a hit.
func evictFromNodeCache(t *testing.T, cache *storage.LocalCacheBackend, keys ...string) {
	t.Helper()
	if deferred, ok := any(cache).(interface{ WaitDeferred() }); ok {
		deferred.WaitDeferred()
	}
	for _, key := range keys {
		path := storage.CacheFileForKey(cache.Root(), key)
		for _, p := range []string{path, path + ".meta", path + ".generation"} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				t.Fatalf("evict %s from node cache: %v", key, err)
			}
		}
	}
}

func benchCycles(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_CYCLES")
	if raw == "" {
		t.Skip("set FAAS_RESTORE_BENCH_CYCLES=N to run the restore timing harness")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 500 {
		t.Fatalf("FAAS_RESTORE_BENCH_CYCLES=%q must be an integer in [1,500]", raw)
	}
	return n
}

// restoreBreakdownCapture swaps the default slog logger for one that records
// every "restore timing breakdown" record at Debug. Restore emits the phases
// there for operators; reusing that record keeps the benchmark honest — it
// measures exactly what production logs, with no separate instrumentation to
// drift out of sync.
type restoreBreakdownCapture struct {
	mu       sync.Mutex
	captured []map[string]int64
	// resume holds the latest "resume hook timing" record (host connect/ack
	// plus the guest's own stages, ADR-022 amendment) until the restore's
	// breakdown record arrives and absorbs it. Restores run one at a time.
	resume map[string]int64
	prev   *slog.Logger
}

func newRestoreBreakdownCapture(t *testing.T) *restoreBreakdownCapture {
	t.Helper()
	c := &restoreBreakdownCapture{prev: slog.Default()}
	slog.SetDefault(slog.New(&restoreBreakdownHandler{sink: c}))
	return c
}

func (c *restoreBreakdownCapture) restore() { slog.SetDefault(c.prev) }

func (c *restoreBreakdownCapture) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.captured = nil
}

func (c *restoreBreakdownCapture) rows() []map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]int64(nil), c.captured...)
}

func (c *restoreBreakdownCapture) add(row map[string]int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.resume {
		row[k] = v
	}
	c.resume = nil
	c.captured = append(c.captured, row)
}

func (c *restoreBreakdownCapture) addResume(row map[string]int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resume = row
}

type restoreBreakdownHandler struct {
	sink  *restoreBreakdownCapture
	attrs []slog.Attr
}

// Enabled reports Debug so the breakdown record is produced at all; the
// default handler level would drop it.
func (h *restoreBreakdownHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *restoreBreakdownHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &restoreBreakdownHandler{sink: h.sink, attrs: append(append([]slog.Attr(nil), h.attrs...), attrs...)}
}

func (h *restoreBreakdownHandler) WithGroup(string) slog.Handler { return h }

func (h *restoreBreakdownHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "resume hook timing" {
		row := map[string]int64{}
		r.Attrs(func(a slog.Attr) bool {
			if v, ok := attrMillis(a); ok {
				row[a.Key] = v
			}
			return true
		})
		h.sink.addResume(row)
		return nil
	}
	if r.Message != "restore timing breakdown" {
		// Keep warnings visible: a restore that silently fell back to a cold
		// boot is otherwise reported only as the wrong wake method.
		if r.Level >= slog.LevelWarn {
			r.AddAttrs(h.attrs...)
			return h.sink.prev.Handler().Handle(ctx, r)
		}
		return nil
	}
	row := map[string]int64{}
	r.Attrs(func(a slog.Attr) bool {
		if v, ok := attrMillis(a); ok {
			row[a.Key] = v
		}
		return true
	})
	if len(row) > 0 {
		h.sink.add(row)
	}
	return nil
}

func attrMillis(a slog.Attr) (int64, bool) {
	switch a.Value.Kind() {
	case slog.KindInt64:
		return a.Value.Int64(), true
	case slog.KindUint64:
		return int64(a.Value.Uint64()), true
	case slog.KindBool:
		if a.Value.Bool() {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

// restoreTimingPhases is the report order: the wall clock first, then the
// phases that compose it, largest contributors of the 2026-09 production
// sample first so a regression is visible at the top of the table.
var restoreTimingPhases = []string{
	"wall_ms",
	"total_ms",
	"stage_pre_boot_files_ms",
	"pre_boot_prepare_us",
	"pre_boot_mount_ms",
	"pre_boot_check_us",
	"pre_boot_write_us",
	"pre_boot_unmount_ms",
	"pre_boot_files_total",
	"pre_boot_files_written",
	"resume_hook_ms",
	"connect_ms",
	"connect_wait_us",
	"write_ms",
	"ack_ms",
	"post_ack_us",
	"guest_total_us",
	"guest_outside_us",
	"guest_userspace_reseed_us",
	"guest_reseed_slowest_us",
	"guest_reseed_clients",
	"guest_read_us",
	"guest_entropy_us",
	"guest_hwrng_us",
	"guest_clock_us",
	"guest_uuid_marker_us",
	"guest_profiles_us",
	"guest_after_restore_us",
	"stage_snapshot_ms",
	"load_snapshot_ms",
	"wait_ready_ms",
	"bind_tun_ms",
	"tun_wait_mntns_ms",
	"tun_wait_chroot_ms",
	"tun_setup_jail_ms",
	"tun_setup_jail_work_us",
	"cgroup_fence_ms",
	"start_jailer_ms",
	"network_wait_ms",
	"chroot_ms",
	"helper_ms",
	"materialize_mem_ms",
	"materialize_vmstate_ms",
	"mem_state_resolve_ms",
	"resolve_images_ms",
	"stage_drives_ms",
	"stage_writable_ms",
	"journal_sync_ms",
	"journal_lock_wait_ms",
	"journal_commits",
	"restore_gate_wait_ms",
}

func reportRestoreTiming(t *testing.T, rows []map[string]int64) {
	t.Helper()
	t.Logf("restore timing over %d park→restore cycles (nearest-rank percentiles; units in field suffix, files_* are counts)", len(rows))
	t.Logf("%-26s %6s %6s %6s %6s %6s %6s", "phase (ms unless noted)", "min", "p50", "p90", "p95", "max", "mean")
	for _, phase := range restoreTimingPhases {
		vals := make([]int64, 0, len(rows))
		for _, r := range rows {
			if v, ok := r[phase]; ok {
				vals = append(vals, v)
			}
		}
		if len(vals) == 0 {
			continue
		}
		sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
		var sum int64
		for _, v := range vals {
			sum += v
		}
		// Label sub-millisecond work and file counts explicitly.
		label := phase
		if strings.HasSuffix(phase, "_us") {
			label = phase + " (µs)"
		} else if strings.HasPrefix(phase, "pre_boot_files_") || strings.HasSuffix(phase, "_clients") {
			label = phase + " (count)"
		}
		t.Logf("%-26s %6d %6d %6d %6d %6d %6.1f",
			label, vals[0], nearestRank(vals, 50), nearestRank(vals, 90),
			nearestRank(vals, 95), vals[len(vals)-1], float64(sum)/float64(len(vals)))
	}
}

// nearestRank matches the percentile convention the rc.98 acceptance evidence
// used, so a run here is directly comparable to docs/ops/evidence.
func nearestRank(sorted []int64, pct int) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := (pct*len(sorted) + 99) / 100
	if idx < 1 {
		idx = 1
	}
	if idx > len(sorted) {
		idx = len(sorted)
	}
	return sorted[idx-1]
}

func writeRestoreTimingJSON(t *testing.T, path string, rows []map[string]int64) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	for i, r := range rows {
		out := map[string]any{"cycle": i}
		for k, v := range r {
			out[k] = v
		}
		if err := enc.Encode(out); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	t.Logf("per-cycle rows written to %s", path)
}

// benchFixtureDir returns a directory on the production Firecracker volume so
// the drive1 reflink clone behaves as it does in production. Falls back to the
// ordinary tmpdir with a loud log line rather than skipping — a number with a
// stated caveat beats no number — but the fallback is NOT comparable to the
// production restore path.
func benchFixtureDir(t *testing.T) string {
	t.Helper()
	root := os.Getenv("FAAS_RESTORE_BENCH_FIXTURE_DIR")
	if root == "" {
		root = filepath.Join(filepath.Dir(JailChrootBase), "acceptance")
	}
	dir := filepath.Join(root, fmt.Sprintf("restore-bench-%d", os.Getpid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Logf("WARNING: fixture dir %s unavailable (%v); falling back to tmpdir — "+
			"stage_writable_ms will measure a full copy, not a reflink clone", dir, err)
		return t.TempDir()
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// stageBenchMountHelper reproduces production's mount-helper placement.
// newMetalVMM points mountHelperPath at the vmmd that `make test-metal`
// builds under the system tmpdir; stageMountHelper then hardlinks it into the
// tmpfs jail, gets EXDEV across filesystems, and copies the whole ~79 MB
// binary on EVERY restore — 231 ms of the first run's 519 ms total. Production
// never pays that: ensureMountHelper caches the binary under chrootBase, so
// the per-restore link is same-filesystem. Copy it there once, up front.
func stageBenchMountHelper(t *testing.T, v *JailerVMM) {
	t.Helper()
	src := v.mountHelperPath
	if src == "" {
		return
	}
	// Mirror production's helper SELECTION, not just its placement.
	// newMetalVMM pins mountHelperPath to the vmmd that `make test-metal`
	// builds, so ensureMountHelper returns early and resolveMountHelper --
	// which prefers the sibling vmmd-jail-helper -- never runs. Production
	// therefore execs a ~1.6 MB helper per restore while the harness execed
	// a ~79 MB vmmd, and Go runtime + package init of that binary measured
	// ~22 ms against ~3 ms: the whole of tun_setup_jail_ms, invented by the
	// fixture. The Makefile already builds the helper next to the vmmd.
	if sibling := filepath.Join(filepath.Dir(src), "vmmd-jail-helper"); sibling != src {
		if info, statErr := os.Stat(sibling); statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			src = sibling
		} else {
			t.Logf("WARNING: %s absent; execing the full vmmd per restore, so "+
				"tun_setup_jail_ms will overstate production by ~20 ms", sibling)
		}
	}
	if err := os.MkdirAll(v.chrootBase, 0o700); err != nil {
		t.Fatalf("create chroot base %s: %v", v.chrootBase, err)
	}
	dst := filepath.Join(v.chrootBase, ".faas-bench-mount-helper")
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("stage bench mount helper: %v", err)
	}
	if err := os.Chmod(dst, 0o755); err != nil {
		t.Fatalf("chmod bench mount helper: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(dst) })
	v.mountHelperPath = dst
}

// logPmemCopies reports how many account copies of base exist: one when
// wakes reuse the account's copy, one per wake when every wake clones.
func logPmemCopies(t *testing.T, v *JailerVMM, base string) {
	t.Helper()
	dir, err := v.pmemBase.copyDir(base)
	if err == nil {
		var copies []string
		copies, err = filepath.Glob(filepath.Join(dir, "*", "*.ext4"))
		t.Logf("pmem copies in %s: %d", dir, len(copies))
	}
	if err != nil {
		t.Logf("pmem copies: %v", err)
	}
}

// attachBenchResourceJournal attaches the ADR-473 resource journal that
// production vmmd always runs with, so its commits land in the measured
// phases. production-us spends most of chroot, stage_drives and
// stage_snapshot in those commits (~60 fsyncs per restore on the root
// disk), and a harness without the journal reports none of it.
// FAAS_RESTORE_BENCH_JOURNAL_DIR names a directory on the filesystem to
// measure; unset keeps the journal off, as before.
func attachBenchResourceJournal(t *testing.T, m *Manager) {
	t.Helper()
	root := os.Getenv("FAAS_RESTORE_BENCH_JOURNAL_DIR")
	if root == "" {
		return
	}
	j, err := OpenResourceJournal(filepath.Join(root, fmt.Sprintf("restore-bench-journal-%d", os.Getpid())))
	if err != nil {
		t.Fatalf("open resource journal: %v", err)
	}
	if err := m.WithResourceJournal(j); err != nil {
		_ = j.Close()
		t.Fatalf("attach resource journal: %v", err)
	}
	t.Cleanup(func() { _ = j.Close() })
	t.Logf("resource journal: %s", root)
}

// benchPreparedNetworks reads FAAS_RESTORE_BENCH_PREPARED_NETWORKS, the
// ADR-149 cache size vmmd uses in production. Unset or 0 restores through
// ordinary network setup, as the harness always did.
func benchPreparedNetworks(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_PREPARED_NETWORKS")
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > api.MaxPreparedNetworkCacheSize {
		t.Fatalf("FAAS_RESTORE_BENCH_PREPARED_NETWORKS=%q must be an integer in [0,%d]", raw, api.MaxPreparedNetworkCacheSize)
	}
	return n
}

// benchAPIEnvEntries synthesises N plaintext env rows. Values are padded to a
// realistic size so the write itself is not free, but the cost under test is
// the loop mount, not the bytes.
func benchAPIEnvEntries(t *testing.T) []APIEnvEntry {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_ENV_KEYS")
	if raw == "" {
		return nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > 256 {
		t.Fatalf("FAAS_RESTORE_BENCH_ENV_KEYS=%q must be an integer in [0,256]", raw)
	}
	out := make([]APIEnvEntry, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, APIEnvEntry{
			Key:   fmt.Sprintf("BENCH_KEY_%03d", i),
			Value: strings.Repeat("v", 64),
		})
	}
	return out
}

// benchMemMiB sizes the guest. Default 128 MiB keeps earlier runs comparable;
// set FAAS_RESTORE_BENCH_MEM_MIB=1024 to match a production app when the
// question is about the page-fault-bound phases.
// benchLayerMiB sizes drive1. FAAS_RESTORE_BENCH_LAYER_MIB=2048 matches a
// Scale-plan production layer; the default keeps earlier runs comparable.
func benchLayerMiB(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_LAYER_MIB")
	if raw == "" {
		return 64
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 16 || n > 4096 {
		t.Fatalf("FAAS_RESTORE_BENCH_LAYER_MIB=%q must be an integer in [16,4096]", raw)
	}
	return n
}

// benchVCPUs sets the guest's vCPU count. FAAS_RESTORE_BENCH_VCPUS defaults to
// 2, the Free/Hobby/Pro topology, so earlier runs stay comparable.
func benchVCPUs(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_VCPUS")
	if raw == "" {
		return 2
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 8 {
		t.Fatalf("FAAS_RESTORE_BENCH_VCPUS=%q must be an integer in [1,8]", raw)
	}
	return n
}

func benchMemMiB(t *testing.T) int {
	t.Helper()
	raw := os.Getenv("FAAS_RESTORE_BENCH_MEM_MIB")
	if raw == "" {
		return 128
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 64 || n > 4096 {
		t.Fatalf("FAAS_RESTORE_BENCH_MEM_MIB=%q must be an integer in [64,4096]", raw)
	}
	return n
}

// dropPageCache evicts clean page cache so the next restore faults from disk.
// Requires root, which test-metal already has. Fails the test rather than
// silently measuring a warm cache and reporting it as a cold one.
func dropPageCache(t *testing.T) {
	t.Helper()
	if err := exec.Command("sync").Run(); err != nil {
		t.Fatalf("sync before drop_caches: %v", err)
	}
	if err := os.WriteFile("/proc/sys/vm/drop_caches", []byte("3\n"), 0o200); err != nil {
		t.Fatalf("drop_caches (needs root): %v", err)
	}
}
