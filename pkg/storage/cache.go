// cache.go — read-through local cache (ADR-054 §2).
//
// Why this exists. The OCIRegistryStorageBackend serves per-app
// layers and snapshot blobs from a remote registry. A registry
// outage must NOT silently brick every cold boot on every
// compute node (issue #96 review finding). LocalCacheBackend
// wraps any StorageBackend with an LRU on disk rooted at
// FAAS_STORAGE_CACHE_DIR (default /var/lib/faas/cache when
// a remote FAAS_STORAGE_BACKEND; opt-in otherwise) so a shared store
// outage degrades to last-known-good reads when the operator
// opts in via FAAS_STORAGE_CACHE_SERVE_STALE.
//
// Semantics:
//
//   - Put writes through to parent + caches. A parent failure
//     is surfaced verbatim; the cache is updated only after the
//     parent has accepted the blob.
//   - Get reads cache first. On miss, Get fetches from parent
//     and populates the cache. On parent failure, Get returns
//     the wrapped error UNLESS FAAS_STORAGE_CACHE_SERVE_STALE=true,
//     in which case Get serves the last-known-good blob from the
//     cache (Warn-level log + observer notification). A caller can
//     set FAAS_STORAGE_CACHE_REFRESH=true for one controlled read to
//     bypass and replace an existing cache entry; refresh never falls
//     back to stale bytes. The fail-loud default is pinned by
//     TestLocalCacheBackend_ParentFailureSurfaces — single-box
//     operators are not surprised by silent staleness.
//   - Delete evicts from cache + forwards to parent. Best-effort
//     propagation: a parent-side delete that fails is logged and
//     the cache entry is evicted anyway, because stale data is
//     worse than a failed Put.
//   - List implements LocalArtifactLister by reading a sidecar
//     metadata file alongside each cached blob (the storage key
//     + size + mtime). No parent round-trip.
//
// Cache layout:
//
//	<root>/<bucket>/<hex-hash>          // the blob itself
//	<root>/<bucket>/<hex-hash>.meta     // sidecar: storage key
//
// The bucket directory is the first 2 hex chars of the SHA-256
// of the storage key (16-character fan-out = 256 buckets). The
// hash protects against a flat-dir layout where a Put for
// "a/b" collides with a Put for "a" + "b".
//
// The LRU eviction is allocated-byte-budgeted: when the cache exceeds its
// maxBytes disk budget, the oldest entries by mtime are evicted
// until the budget is restored. Sparse snapshot holes consume no disk budget;
// the per-artifact logical-size gate still rejects a single oversized blob.
// Default budget is 8 GiB;
// operators override via FAAS_STORAGE_CACHE_MAX_BYTES.
//
// Out of scope (here, deferred to a follow-up ADR):
//   - TTL-based eviction. ADR-054 §Consequences names this as
//     a v1.1 tightening; not load-bearing for the Tier 1 slice.
//   - On-disk cache compression. The OCI parent may encode its remote snapshot
//     memory layer, but Put and Get keep this cache as the original sparse
//     Firecracker file so local restores never pay decompression latency.
//
// Tier A5 / ADR-066 cross-node pull path. The cache is the
// warm path for cross-node live-instance migration:
//   - Phase 1 of the four-phase commit writes the snapshot
//     blob to the configured StorageBackend on the source
//     vmmd. On a multi-box fleet this is the
//     OCIRegistryStorageBackend (ADR-054); the cache on the
//     source node is populated as a side-effect of the Put.
//   - Phase 3 on the destination vmmd reads the same blob via
//     the destination's StorageBackend. The destination's
//     cache (default /var/lib/faas/cache) is the warm path
//     for the first migration of an instance; subsequent
//     migrations of the same instance hit the local cache
//     and never touch the registry. The cache is therefore
//     the load-bearing piece for Tier A5 wake latency:
//     without it, every cross-node restore round-trips the
//     registry.
//
// Streaming Put/Get. Both directions are file-backed: Get
// materialises a parent response through materializeCache, and Put
// tees into a spool file in the destination bucket. Neither holds a
// blob in memory.
//
// Put was NOT always file-backed. v1 teed into a bytes.Buffer on the
// reasoning that a streaming variant "would only move the buffer
// inside the OCI backend", with a note to revisit "if the snapshot
// blobs grow past the 130 MB fleet target". They did — a Scale park
// writes a 1 GiB mem blob — and the buffer's doubling growth cost
// ~2 GiB of resident memory per capture on vmmd. The premise was
// also wrong: the OCI backend's own bufferAndHash spools to a temp
// FILE, so the bytes.Buffer was the only in-memory copy in the
// chain, not a duplicate of an unavoidable one.

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CacheObserver is the optional notification surface the LocalCacheBackend
// uses to report observable events to its caller. The interface is
// deliberately minimal so pkg/storage does not depend on pkg/wire (or any
// other metrics package). cmd/{imaged,vmmd,schedd}/main.go wire an adapter
// that increments the corresponding Prometheus counter; tests can wire a
// fake observer that records the calls.
//
// OnStaleFallback fires once per Get that served a stale cache hit because
// the parent backend failed and FAAS_STORAGE_CACHE_SERVE_STALE=true.
// Observers must not block; notifyStaleFallback snapshots the observer
// under c.mu and invokes OnStaleFallback OUTSIDE the lock so a slow
// downstream (a remote slog sink, a Prometheus push) does NOT serialise
// concurrent Get calls. A future contributor must NOT 'fix' the call
// site to invoke under the lock — see notifyStaleFallback for the
// lock-then-call pattern.
//
// The interface is nil-safe at the cache: a nil observer no-ops.
type CacheObserver interface {
	OnStaleFallback()
}

// NopCacheObserver is the zero-value observer used when no observer is
// wired. Useful in tests that don't care about the notification.
type NopCacheObserver struct{}

// OnStaleFallback satisfies CacheObserver with a no-op.
func (NopCacheObserver) OnStaleFallback() {}

// LogCacheObserver is the production-default observer: logs a Warn line
// each time a stale fallback fires and calls a downstream CacheObserver
// (typically the metrics adapter wired by cmd/*/main.go). The dual sink
// keeps the §12 dashboard counter working AND gives operators a human-
// readable signal in slog JSON logs.
type LogCacheObserver struct {
	Logger *slog.Logger
	Next   CacheObserver
}

// OnStaleFallback logs the stale-fallback event and forwards to Next
// when set. A nil Logger falls back to slog.Default().
func (o LogCacheObserver) OnStaleFallback() {
	l := o.Logger
	if l == nil {
		l = slog.Default()
	}
	l.Warn("storage cache: serving stale blob on parent failure",
		"policy", "FAAS_STORAGE_CACHE_SERVE_STALE")
	if o.Next != nil {
		o.Next.OnStaleFallback()
	}
}

// FuncCacheObserver adapts a plain func to the CacheObserver interface.
// Useful when wiring a metrics adapter that lives in another package
// (e.g. cmd/*/main.go) without that package importing pkg/storage just
// for one method.
type FuncCacheObserver func()

// OnStaleFallback invokes the underlying func.
func (f FuncCacheObserver) OnStaleFallback() {
	if f == nil {
		return
	}
	f()
}

// DefaultCacheMaxBytes is the byte-budget fallback when
// FAAS_STORAGE_CACHE_MAX_BYTES is unset. 8 GiB keeps the active deployment
// set resident on normal compute nodes; the previous 1 GiB default could hold
// only a few app layers and repeatedly evicted the layer needed by a snapshot
// that had otherwise been prepositioned successfully.
const DefaultCacheMaxBytes int64 = 8 << 30

type deferredDurabilityKey struct{}

// WithDeferredCacheDurability marks ctx so that a LocalCacheBackend cache miss
// hands the fetched bytes to the caller before they are durable. The cache
// fill is fsynced and installed as a cache entry in the background, so the
// entry still appears only once its bytes are on disk. Wake paths use it:
// on a throughput-capped disk the fsync of a fetched snapshot took most of a
// cache-miss restore, while the caller reads the same bytes from the page
// cache either way.
func WithDeferredCacheDurability(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferredDurabilityKey{}, true)
}

// WithDurableCacheFill clears WithDeferredCacheDurability for one call, so a
// cache miss is fsynced and installed as a cache entry before Get returns.
// A caller that resolves the key's local path right after Get relies on it.
func WithDurableCacheFill(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferredDurabilityKey{}, false)
}

func deferredCacheDurability(ctx context.Context) bool {
	deferred, _ := ctx.Value(deferredDurabilityKey{}).(bool)
	return deferred
}

// cacheTouchQueueSize bounds best-effort LRU timestamp work. Cache reads must
// never wait for a metadata write: on a cold or contended filesystem even a
// single Chtimes can take longer than the complete snapshot-restore budget.
// A single worker preserves write ordering and coalesces concurrent touches of
// the same artifact. A full queue drops only an LRU hint; cached bytes and the
// canonical parent remain correct.
const cacheTouchQueueSize = 256

// LocalCacheBackend is the read-through cache ADR-054 §2
// describes. Construct one with NewLocalCacheBackend; pass the
// parent backend (typically OCIRegistryStorageBackend or a
// PrefixRouter) and the cache root directory.
type LocalCacheBackend struct {
	parent   StorageBackend
	root     string
	maxBytes int64
	mu       sync.Mutex
	// budgetScan lets installs skip the budget walk (cache_budget_scan.go).
	budgetScan cacheBudgetScan
	// driveDeltas makes Put upload snapshot drives as deltas against their
	// layer (drive_delta_cache.go).
	driveDeltas atomic.Bool
	// deltaObserver hears delta uploads and rebuilds (delta_observer.go).
	deltaObserver atomic.Pointer[DeltaObserver]
	// memDeltaBases holds, under mu, the base of each local-only pause
	// capture memory written with one, until PublishLocal uploads it as a
	// delta (mem_delta.go). It is not persisted: after a restart the upload
	// sends the whole image.
	memDeltaBases map[string]string
	touchQueue    chan string
	touchPending  sync.Map // cache path -> struct{}
	chtimes       func(string, time.Time, time.Time) error
	// observer is the optional CacheObserver sink. The field is
	// guarded by mu; readers take a copy under lock (see
	// recordStaleFallback) so an operator-set observer is visible
	// to concurrent Get calls without an extra synchronisation
	// barrier on the hot path.
	observer CacheObserver
	// pending maps a key to the temp file of a deferred fill whose bytes a
	// caller already holds but which is not durable or installed yet.
	// Guarded by mu.
	pending   map[string]string
	publishes sync.WaitGroup
	syncFile  func(*os.File) error
	// minFreeBytes is the free space the cache leaves on its filesystem;
	// zero disables the check. diskSpace reports free and total bytes.
	// Both are guarded by mu.
	minFreeBytes int64
	// ownerMinFreeBytes is the floor this cache holds while it is the
	// eviction owner (OwnerMinFreeBytes); zero keeps minFreeBytes.
	ownerMinFreeBytes int64
	diskSpace         func(string) (free, total int64, err error)
	// evictionTier orders eviction (cache_retention.go); nil is plain
	// oldest-first. Guarded by mu.
	evictionTier func(key string) int
	// evictionOwner is set while this process holds the cache's eviction
	// owner lock (cache_owner.go).
	evictionOwner bool
	// nodeOnly holds the eviction groups this process wrote node-only
	// (NodeOnly). They rank as live until the tier function knows them:
	// nothing else holds their bytes. Guarded by mu.
	nodeOnly map[string]struct{}
	// routes maps a generation-routed key to its name in the parent
	// (cache_generation.go, ADR-20261026181418). Guarded by routesMu.
	routesMu sync.RWMutex
	routes   map[string]string
	// fills holds the in-flight background fill of each immutable key
	// (cache_detached_fill.go, ADR-20261121220000). Guarded by fillsMu.
	fillsMu sync.Mutex
	fills   map[string]*detachedFill
	// sharedFetches holds the downloads concurrent misses share
	// (cache_shared_fetch.go). Guarded by fillsMu.
	sharedFetches map[sharedFetchID]*detachedFill
	// detachedFillTimeout bounds one background fill; zero is
	// DefaultDetachedFillTimeout.
	detachedFillTimeout time.Duration
}

// ReclaimFreeBytes evicts the oldest unpinned entries, beyond the byte budget,
// until the cache filesystem has at least n bytes free or nothing evictable is
// left. The standing floor (SetMinFreeBytes) stays as it was. builderd calls
// it before refusing a build drive for space: the floor alone keeps less free
// than one build drive needs (#5709).
func (c *LocalCacheBackend) ReclaimFreeBytes(n int64) error {
	if c == nil || n <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	standing := c.minFreeBytes
	defer func() { c.minFreeBytes = standing }()
	if n > standing {
		c.minFreeBytes = n
	}
	return c.enforceBudgetLocked("")
}

// ReclaimFreeBytes runs (*LocalCacheBackend).ReclaimFreeBytes on the cache
// that holds snapshots under root, the node's largest artifacts. A root
// without a read-through cache reclaims nothing.
func ReclaimFreeBytes(root StorageBackend, n int64) error {
	cache, _, err := CacheBackendForKey(root, "snap/reclaim")
	if err != nil || cache == nil {
		return err
	}
	return cache.ReclaimFreeBytes(n)
}

// SetMinFreeBytes makes the cache evict its oldest entries, beyond its byte
// budget, while its filesystem has less than n bytes free. Daemons set it to
// api.ArtifactCacheMinFreeBytes; zero disables the check.
func (c *LocalCacheBackend) SetMinFreeBytes(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.minFreeBytes = n
}

// SetOwnerMinFreeBytes sets the floor the cache holds while this process is
// its eviction owner (ClaimEvictionOwnership); see OwnerMinFreeBytes.
func (c *LocalCacheBackend) SetOwnerMinFreeBytes(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ownerMinFreeBytes = n
}

// MinFreeBytes reports the free-space floor the cache holds now.
func (c *LocalCacheBackend) MinFreeBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.minFreeBytes
}

// NewLocalCacheBackend wires a LocalCacheBackend rooted at
// root. The parent backend is required (nil returns an error).
// maxBytes <= 0 falls back to DefaultCacheMaxBytes.
//
// root is created with mode 0o770 if missing. The imaged and builderd
// services share the cache through their common faas group, so both the root
// and its fan-out buckets must be group-writable. Setgid is preferred because
// it keeps VMMD-created buckets in the provisioned shared group instead of
// root:root; hardened services that cannot chmod setgid retain the inherited
// faas group and fall back to 0770. Cache blobs contain no
// secrets and are not intended for arbitrary users.
func NewLocalCacheBackend(parent StorageBackend, root string, maxBytes int64) (*LocalCacheBackend, error) {
	if parent == nil {
		return nil, errors.New("storage: cache: nil parent backend")
	}
	if root == "" {
		return nil, errors.New("storage: cache: empty root dir")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	if err := ensureSharedCacheDir(root); err != nil {
		return nil, fmt.Errorf("storage: cache: prepare root %q: %w", root, err)
	}
	cache := &LocalCacheBackend{
		parent:     parent,
		root:       root,
		maxBytes:   maxBytes,
		touchQueue: make(chan string, cacheTouchQueueSize),
		chtimes:    os.Chtimes,
		pending:    map[string]string{},
		syncFile:   (*os.File).Sync,
		diskSpace:  cacheDiskSpace,
	}
	go cache.runCacheTouches()
	return cache, nil
}

// Root returns the on-disk cache root directory. Used by
// cmd/{imaged,vmmd}/main.go to log the resolved path at
// startup.
func (c *LocalCacheBackend) Root() string { return c.root }

// LocalPath preserves the parent's local-file capability through the
// read-through cache. The cache stores a content-addressed copy under its
// own hash paths, but callers that need to inspect a large artifact (for
// example imaged's ext4 Grype scan) must use the canonical parent path so
// they do not scan a stale compatibility file or copy the whole image again.
// Remote parents intentionally return ok=false through this delegation.
func (c *LocalCacheBackend) LocalPath(key string) (string, bool, error) {
	path, _, ok, err := c.LocalPathWithSource(key)
	return path, ok, err
}

// LocalPathWithSource reports whether the parent supplied a backend-local
// file or this wrapper supplied a cache hit. It never calls parent.Get, so a
// cache hit cannot fall through to a remote existence check or blob copy.
func (c *LocalCacheBackend) LocalPathWithSource(key string) (string, LocalPathSource, bool, error) {
	// A local-only entry has no parent copy yet: a local parent would name
	// a path that does not exist until the upload (ADR-20261122132055 §2).
	if c.LocalOnly(key) {
		cacheFile, _ := c.cacheFileFor(key)
		if regularFileExists(cacheFile) {
			c.touchCacheFile(cacheFile)
			return cacheFile, LocalPathSourceCache, true, nil
		}
	}
	if resolver, ok := c.parent.(LocalPathSourceResolver); ok {
		if p, source, local, err := resolver.LocalPathWithSource(key); err == nil && local && !isDriveDeltaPayload(key, p) {
			return p, source, true, nil
		}
	} else if resolver, ok := c.parent.(LocalPathResolver); ok {
		if p, local, err := resolver.LocalPath(key); err == nil && local && !isDriveDeltaPayload(key, p) {
			return p, LocalPathSourceBackend, true, nil
		}
	}
	cacheFile, _ := c.cacheFileFor(key)
	if fi, err := os.Stat(cacheFile); err == nil && !fi.IsDir() && fi.Size() > 0 {
		c.touchCacheFile(cacheFile)
		return cacheFile, LocalPathSourceCache, true, nil
	}
	return "", "", false, nil
}

// Exists implements ExistenceChecker by asking the canonical parent. A cache
// hit is not evidence: a garbage-collected artifact can outlive its canonical
// copy here until eviction.
func (c *LocalCacheBackend) Exists(ctx context.Context, key string) (bool, error) {
	checker, ok := c.parent.(ExistenceChecker)
	if !ok {
		return false, ErrExistenceUnsupported
	}
	return checker.Exists(ctx, c.parentKey(key))
}

// cacheFileFor hashes the storage key into a path-safe
// filename. The hash is hex-encoded SHA-256 (64 lowercase hex
// chars), with the leading 2 chars used as the bucket directory
// so a single flat directory doesn't grow unbounded.
//
// A generation-routed key (RouteGeneration) is kept under its parent name,
// so each generation of a runtime base has its own file and generation
// marker (ADR-20261116190000). A release that pre-stages another generation
// then never replaces the file the serving vmmd boots, and the node need not
// drain for it.
func (c *LocalCacheBackend) cacheFileFor(key string) (path string, metaPath string) {
	full := CacheFileForKey(c.root, c.parentKey(key))
	return full, full + ".meta"
}

// CacheFileForKey returns where a read-through cache rooted at root keeps its
// copy of key. It lets read-only tools (gregalectl doctor) find an artifact
// that a daemon staged through a remote backend without opening that backend.
func CacheFileForKey(root, key string) string {
	sum := sha256.Sum256([]byte(key))
	hex := hex.EncodeToString(sum[:])
	return filepath.Join(root, hex[:2], hex[2:])
}

// ensureSharedCacheDir creates dir with the shared-cache permission contract.
//
// RestrictSUIDSGID=yes blocks chmod(2) calls that include the setgid bit. A
// restricted daemon therefore creates 02750 under the normal 0022 umask and
// cannot complete a chmod to 02770, even when it owns the new directory. Fall
// back to 0770 in that case: the managed cache root already supplies the faas
// group through setgid inheritance, and group write is the load-bearing part
// of the cross-daemon contract. Existing group-writable directories owned by
// another daemon are accepted because their chmod is expected to return
// EPERM. Rollout convergence repairs legacy 02750 shards as root.
func ensureSharedCacheDir(dir string) error {
	return ensureSharedCacheDirWith(dir, os.MkdirAll, os.Chmod, os.Stat)
}

func ensureSharedCacheDirWith(
	dir string,
	mkdirAll func(string, os.FileMode) error,
	chmod func(string, os.FileMode) error,
	stat func(string) (os.FileInfo, error),
) error {
	if err := mkdirAll(dir, 0o770); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	setgidErr := chmod(dir, 0o770|os.ModeSetgid)
	if setgidErr == nil {
		return nil
	}
	info, statErr := stat(dir)
	if statErr == nil && info.Mode().Perm() == 0o770 {
		return nil
	}
	if err := chmod(dir, 0o770); err != nil {
		if statErr != nil {
			return fmt.Errorf("set shared mode: setgid chmod: %w; stat: %w; fallback chmod: %w", setgidErr, statErr, err)
		}
		return fmt.Errorf("set shared mode from %v: setgid chmod: %w; fallback chmod: %w", info.Mode(), setgidErr, err)
	}
	return nil
}

// Put writes the blob to the parent and then mirrors it into
// the cache. The cache update is best-effort: a cache write
// failure is logged + swallowed (the parent has the canonical
// copy; the next Get will repopulate).
//
// Streaming: r is piped to the parent via io.TeeReader whose sink
// is a temp FILE in the destination bucket, so the blob is never
// held in memory. The temp file is renamed into place once the
// parent has accepted the bytes — the same spool-then-rename shape
// materializeCache already uses on the Get path.
//
// This used to tee into a bytes.Buffer. That made the resident cost
// of a Put proportional to the blob, and bytes.Buffer's doubling
// growth made the peak ~2x: on 2026-09-04 a 1 GiB snapshot capture
// drove vmmd's anon from 25 MB to 2.17 GB in 24 s. That is the
// "vmmd RSS 2.1 GB" growth behind the 2026-09-03 OOM (see
// docs/runbooks/FaasComputeNodeStuckInactive.md) — it was never a
// leak, it was this buffer. The bytes hit the same cache file
// either way, so streaming costs no extra disk I/O; it only removes
// the memory spike.
//
// Hard pre-check: an oversized blob (len > maxBytes) is rejected
// before any read. A pathological caller can't fill the cache disk
// by streaming a multi-GiB blob into a smaller-budget cache.
func (c *LocalCacheBackend) Put(ctx context.Context, key string, r io.Reader) error {
	if err := validateKey(key); err != nil {
		return err
	}
	if c.nodeFirstPutFor(ctx, key) {
		return c.PutLocal(ctx, key, r)
	}
	// Hard pre-check spans two cases:
	//   1. Caller already knows the size (e.g. via SizeReader).
	//   2. Caller passes the raw bytes (Put-from-stream).
	// We sniff for a SizeReader first to avoid spooling when
	// the upstream is already introspectable.
	var size int64 = -1
	if sr, ok := r.(interface {
		Size() int64
	}); ok {
		size = sr.Size()
	}
	if size > c.maxBytes {
		return fmt.Errorf("storage: cache: put %q: size %d exceeds maxBytes %d: %w",
			key, size, c.maxBytes, errCacheBlobOversized)
	}

	path, metaPath := c.cacheFileFor(key)
	dir := filepath.Dir(path)
	// Cache population is best-effort by contract: if the spool
	// file cannot be created (cache dir gone, disk full, EROFS),
	// fall through to an uncached parent Put rather than failing a
	// write the parent could have accepted. A broken cache must
	// degrade this backend to a pass-through, never to an outage.
	parentKey := c.parentKey(key)
	tmp, tmpErr := c.spoolFile(dir)
	if tmpErr != nil {
		if source, ok := r.(DriveDeltaSource); ok {
			r = source.File
		}
		if err := c.parent.Put(ctx, parentKey, r); err != nil {
			return fmt.Errorf("storage: cache: put %q: parent: %w", key, err)
		}
		return nil
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	// Spool the whole blob to the temp file FIRST, then hand the
	// parent that file rather than a TeeReader over the caller's
	// stream.
	//
	// Why not tee straight through: the OCI parent cannot upload
	// until it knows the blob's digest (the monolithic-PUT endpoint
	// takes ?digest=sha256:...), so bufferAndHash spools the stream
	// to a temp file of its own before it sends a byte. Teeing
	// therefore did not pipeline anything — it just meant the same
	// bytes were written to disk TWICE per capture, once into this
	// cache spool and once into the parent's. Measured on a
	// production node on 2026-09-04, a 1 GiB capture spent ~52 s of
	// its ~100 s in the parent's redundant copy alone (~20 MB/s on
	// pd-standard), against a 75 s budget — so parks failed by
	// timing out on work that never needed doing.
	//
	// Handing over an *os.File lets the parent hash in place and
	// upload from the same fd. One write, not two.
	// ADR-633: a snapshot drive handed over as a file is cloned rather than
	// copied, so the cache entry keeps sharing the app layer's blocks.
	written, cloned := cloneSpool(tmp, r, key)
	if !cloned {
		var spoolErr error
		written, spoolErr = copyArtifactContext(ctx, tmp, r, key)
		if spoolErr != nil {
			return fmt.Errorf("storage: cache: put %q: spool: %w", key, spoolErr)
		}
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("storage: cache: put %q: fsync spool: %w", key, err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("storage: cache: put %q: rewind spool: %w", key, err)
	}
	if err := c.putParent(ctx, key, parentKey, tmp, r); err != nil {
		return fmt.Errorf("storage: cache: put %q: parent: %w", key, err)
	}

	// Post-parent size check covers the no-SizeReader case: a stream
	// that didn't expose Size can't be pre-checked, so it is measured
	// here from what was actually spooled. The parent holds the
	// canonical copy; we surface the size error but do not install an
	// entry we can't guarantee eviction for.
	if written > c.maxBytes {
		return fmt.Errorf("storage: cache: put %q: streamed size %d exceeds maxBytes %d: %w",
			key, written, c.maxBytes, errCacheBlobOversized)
	}
	if err := tmp.Close(); err != nil {
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	// The parent has accepted this write. An older deferred read must no
	// longer mask it in openCache or replace it when its fsync finishes.
	delete(c.pending, key)
	if err := os.Rename(tmpPath, path); err != nil {
		return nil // spool file is removed by the deferred cleanup
	}
	keep = true
	_ = os.Remove(path + ".generation")
	// The parent holds this write, so it is no longer local-only.
	_ = os.Remove(path + localOnlySuffix)
	_ = os.Chmod(path, 0o644)
	if err := os.WriteFile(metaPath, []byte(c.parentKey(key)), 0o644); err != nil {
		// Sidecar failure is non-fatal but degrades List.
		_ = err
	}
	c.budgetInstallLocked(key)
	return nil
}

// spoolFile creates the Put-path temp file inside the destination
// bucket directory so the install step is a same-filesystem rename.
func (c *LocalCacheBackend) spoolFile(dir string) (*os.File, error) {
	if err := ensureSharedCacheDir(dir); err != nil {
		return nil, fmt.Errorf("storage: cache: prepare bucket %q: %w", dir, err)
	}
	return os.CreateTemp(dir, ".faas-cache-put-*")
}

// errCacheBlobOversized is the typed error Put returns when a
// blob exceeds the cache's maxBytes budget. Surfaced so a
// caller (e.g. a registry client that limits upload size) can
// distinguish "my blob is too big for the cache" from a parent
// failure.
var errCacheBlobOversized = errors.New("storage: cache: blob exceeds maxBytes")

// Get reads from cache first, then falls back to the parent.
// On parent success, the blob is mirrored into the cache before
// being returned. On cache hit, no parent round-trip happens.
//
// On parent failure, Get returns the wrapped error UNLESS
// FAAS_STORAGE_CACHE_SERVE_STALE=true, in which case Get serves the
// last-known-good cached blob (must have been Put earlier — the cache
// only stores blobs the parent has accepted). A caller can set
// FAAS_STORAGE_CACHE_REFRESH=true for one controlled read to bypass
// and replace an existing cache entry; refresh never falls back to
// stale bytes. Cache hits and parent misses are file-backed so large
// OCI layers never become a heap-sized byte slice.
func (c *LocalCacheBackend) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return c.fetch(ctx, key, c.parentKey(key), c.refresh())
}

// GetRange serves a cached interval or asks the parent without filling the cache.
func (c *LocalCacheBackend) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !c.refresh() {
		if cached, ok := c.openCache(key); ok {
			// A resume may arrive at a cold replica. The shared parent must
			// be able to reopen at a nonzero offset.
			resumable := offset == 0 && length > 1 && c.parentCanResume(ctx, key)
			body, err := rangeBody(cached, offset, length)
			if body, ok := body.(*rangeReadCloser); ok {
				body.resumable = resumable
			}
			return body, err
		}
	}
	return GetRange(ctx, c.parent, c.parentKey(key), offset, length)
}

func (c *LocalCacheBackend) parentCanResume(ctx context.Context, key string) bool {
	// Limit the check so an unavailable parent does not prevent a warm read.
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	parentKey := c.parentKey(key)
	switch parent := c.parent.(type) {
	case ByteRangeReader:
		body, err := parent.GetRange(probeCtx, parentKey, 1, 1)
		if err != nil {
			return false
		}
		defer func() { _ = body.Close() }()
		_, wrapped := body.(*rangeReadCloser)
		return !wrapped || RangeCanResume(body)
	case *LocalStorageBackend:
		body, err := GetRange(probeCtx, parent, parentKey, 1, 1)
		if err != nil {
			return false
		}
		defer func() { _ = body.Close() }()
		return RangeCanResume(body)
	default:
		return false
	}
}

// Refresh bypasses an existing local entry, reads the canonical parent, and
// replaces the cache before returning it. Unlike the legacy environment seam,
// this operation is scoped to one call and is safe for a live daemon.
func (c *LocalCacheBackend) Refresh(ctx context.Context, key string) (io.ReadCloser, error) {
	return c.fetch(ctx, key, c.parentKey(key), true)
}

// GetCanonical reads key from the canonical parent and leaves this node's
// cache untouched: it neither serves a cached copy nor installs or replaces
// one. A caller that only inspects a shared publication uses it, so that a
// live daemon on this node keeps reading what it last adopted.
func (c *LocalCacheBackend) GetCanonical(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	rc, err := c.parent.Get(ctx, c.parentKey(key))
	if err != nil {
		return nil, fmt.Errorf("storage: cache: get canonical %q: %w", key, err)
	}
	return rc, nil
}

// fetch serves key from this cache unless refresh is set, and otherwise reads
// the parent's parentKey and installs it as key's entry.
func (c *LocalCacheBackend) fetch(ctx context.Context, key, parentKey string, refresh bool) (io.ReadCloser, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	if !refresh {
		if cached, ok := c.openCache(key); ok {
			return cached, nil
		}
		if detachedFillKey(key) {
			return c.fetchDetached(ctx, key, parentKey)
		}
		if cached, ok := c.openAheadFill(ctx, key, aheadFillStall); ok {
			return cached, nil
		}
		if sharedFetchKey(key) {
			return c.fetchShared(ctx, key, parentKey)
		}
	}
	return c.fetchFromParent(ctx, key, parentKey, refresh)
}

// fetchFromParent reads parentKey under the caller's context and installs it
// as key's entry.
func (c *LocalCacheBackend) fetchFromParent(ctx context.Context, key, parentKey string, refresh bool) (io.ReadCloser, error) {
	rc, err := c.parent.Get(ctx, parentKey)
	if err != nil {
		// A refresh is an explicit integrity operation (used when
		// adopting a newly signed release). Never let the normal
		// stale-fallback policy turn it into another cache hit.
		if !refresh && c.serveStale() {
			if cached, ok := c.openCache(key); ok {
				c.notifyStaleFallback()
				return cached, nil
			}
		}
		return nil, fmt.Errorf("storage: cache: get %q: parent: %w", key, err)
	}
	defer func() { _ = rc.Close() }()
	var src io.Reader = rc
	if isSnapshotDriveKey(key) || isMemDeltaKey(key) {
		drive, cleanup, derr := c.fetchedDrive(ctx, key, rc)
		if derr != nil {
			return nil, fmt.Errorf("storage: cache: get %q: %w", key, derr)
		}
		defer cleanup()
		src = drive
	}
	// A refresh promises an installed entry when it returns, so it never defers.
	cached, err := c.materializeCache(ctx, key, src, !refresh && deferredCacheDurability(ctx))
	if err != nil {
		return nil, fmt.Errorf("storage: cache: get %q: parent read: %w", key, err)
	}
	return cached, nil
}

// CachedGeneration reports which immutable release reference has been
// committed for key in this node's cache. Generation markers are local cache
// metadata; they are never written to the parent backend.
func (c *LocalCacheBackend) CachedGeneration(key string) (string, bool, error) {
	if err := validateKey(key); err != nil {
		return "", false, err
	}
	path, _ := c.cacheFileFor(key)
	b, err := os.ReadFile(path + ".generation")
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("storage: cache: read generation %q: %w", key, err)
	}
	if !regularFileExists(path) && !c.parentLocalArtifactExists(key) {
		return "", false, nil
	}
	generation := strings.TrimSpace(string(b))
	return generation, generation != "", nil
}

// MarkGeneration atomically records that the caller has published or
// refreshed the complete artifact group for key and verified generation.
func (c *LocalCacheBackend) MarkGeneration(key, generation string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	generation = strings.TrimSpace(generation)
	if generation == "" || len(generation) > 2048 || strings.ContainsAny(generation, "\r\n\x00") {
		return fmt.Errorf("storage: cache: invalid generation for %q", key)
	}
	path, _ := c.cacheFileFor(key)
	parentLocal := c.parentLocalArtifactExists(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !regularFileExists(path) && !parentLocal {
		return fmt.Errorf("storage: cache: mark generation %q without cached blob: %w", key, os.ErrNotExist)
	}
	if err := ensureSharedCacheDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("storage: cache: create generation directory %q: %w", key, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".faas-cache-generation-*")
	if err != nil {
		return fmt.Errorf("storage: cache: create generation marker %q: %w", key, err)
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := io.WriteString(tmp, generation+"\n"); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("storage: cache: write generation marker %q: %w", key, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("storage: cache: sync generation marker %q: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("storage: cache: close generation marker %q: %w", key, err)
	}
	if err := os.Rename(tmpPath, path+".generation"); err != nil {
		return fmt.Errorf("storage: cache: install generation marker %q: %w", key, err)
	}
	return nil
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// parentLocalArtifactExists reports whether the wrapped backend already owns
// a canonical local copy. Generation markers for those keys describe that
// parent artifact, so they do not need a duplicate blob in this cache. A
// parent's drive delta is not a copy of the drive: the cache entry is, and
// stays pinned while its generation is marked.
func (c *LocalCacheBackend) parentLocalArtifactExists(key string) bool {
	resolver, ok := c.parent.(LocalPathResolver)
	if !ok {
		return false
	}
	path, local, err := resolver.LocalPath(key)
	return err == nil && local && path != "" && regularFileExists(path) && !isDriveDeltaPayload(key, path)
}

// refresh reports whether the next Get must read the parent and replace the
// local entry. It is intentionally an environment seam rather than a
// permanent cache mode: release adoption sets it only around the explicit
// prewarm verification, while normal daemon reads retain cache-first latency.
func (c *LocalCacheBackend) refresh() bool {
	v := os.Getenv("FAAS_STORAGE_CACHE_REFRESH")
	if v == "" {
		return false
	}
	on, err := strconv.ParseBool(v)
	return err == nil && on
}

// SetObserver wires a CacheObserver onto the cache. The observer
// receives OnStaleFallback notifications when the Get path serves a
// stale blob. A nil observer disables notifications (the zero-value
// default). Observer replacement is allowed; the previous observer
// (if any) is dropped without notification.
//
// The setter mirrors the constructor-injection pattern used elsewhere
// in the codebase (Handler.WithMetrics, DiskDrift.WithStorage). The
// cmd/* main wiring calls SetObserver immediately after
// BackendFromEnv returns, so production builds always have an observer
// when the cache is wrapped.
func (c *LocalCacheBackend) SetObserver(o CacheObserver) {
	c.mu.Lock()
	c.observer = o
	c.mu.Unlock()
}

// serveStale reports whether the cache should serve a last-known-good
// blob when the parent backend fails. The env lookup is done at every
// parent error so operators can toggle the policy without a daemon
// restart — matches the "default-on for oci mode" policy of the storage
// env config (wrapWithCache reads FAAS_STORAGE_BACKEND at startup; this
// hot-path env read is symmetric).
//
// The env lookup is cheap (single os.Getenv on a short string) and the
// call is on the failure path (cold boot with a registry outage), not
// the steady-state hot path.
//
// Truthy parsing: accepts "1", "t", "T", "true", "TRUE", "True" —
// anything strconv.ParseBool accepts as true. Unset, empty, "0",
// "f", "F", "false", "FALSE", "no", "off" all return false. Operators
// reading a 12-factor example that says FAAS_STORAGE_CACHE_SERVE_STALE=1
// or =True get the same behaviour as =true — the safety net is on
// whenever the operator reasonably intends it. Values ParseBool
// rejects (e.g. "yes", "on", "y") fall through to false — those
// spellings are not standard Go env conventions and an operator
// using them can be expected to use "true" or "1" after reading the
// runbook.
func (c *LocalCacheBackend) serveStale() bool {
	v := os.Getenv("FAAS_STORAGE_CACHE_SERVE_STALE")
	if v == "" {
		return false
	}
	on, err := strconv.ParseBool(v)
	if err != nil {
		return false
	}
	return on
}

// notifyStaleFallback snapshots the current observer under the cache
// mutex and calls OnStaleFallback outside the lock. A nil observer
// no-ops. The lock-then-call pattern keeps an observer that panics or
// blocks from holding up concurrent Get calls — the only contention is
// the brief snapshot under c.mu.
//
// Observers must not block. The production observer (LogCacheObserver)
// emits one Warn slog line and forwards to the metrics adapter; both
// are constant-time.
func (c *LocalCacheBackend) notifyStaleFallback() {
	c.mu.Lock()
	o := c.observer
	c.mu.Unlock()
	if o == nil {
		return
	}
	o.OnStaleFallback()
}

// Delete evicts the cache entry + forwards to parent. The
// cache eviction always runs (so a stale cache hit can't mask a
// stale parent); the parent delete is best-effort propagation.
func (c *LocalCacheBackend) Delete(ctx context.Context, key string) error {
	if err := validateKey(key); err != nil {
		return err
	}
	c.evictCache(key)
	if err := c.parent.Delete(ctx, c.parentKey(key)); err != nil {
		return fmt.Errorf("storage: cache: delete %q: parent: %w", key, err)
	}
	return nil
}

// List implements LocalArtifactLister. When the parent exposes List, it is
// authoritative: callers such as imaged and builderd GC must see remote
// objects that have not been fetched into this node's read-through cache.
// Backends without list support retain the historical cache-only fallback so
// wrapping a simple StorageBackend does not make local cache inspection fail.
func (c *LocalCacheBackend) List(ctx context.Context, prefix string) ([]string, error) {
	if prefix != "" {
		if err := validateKey(strings.TrimSuffix(prefix, "/")); err != nil {
			return nil, err
		}
	}
	if parentLister, ok := c.parent.(LocalArtifactLister); ok {
		return parentLister.List(ctx, prefix)
	}
	c.mu.Lock()
	entries, err := c.walkCache()
	c.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("storage: cache: list: %w", err)
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		if prefix != "" && !strings.HasPrefix(e.key, prefix) {
			continue
		}
		keys = append(keys, e.key)
	}
	sort.Strings(keys)
	return keys, nil
}

// ReconcileSnapshotRepositoryIndex forwards durable enumeration maintenance to
// the shared parent. The node-local cache has no repository inventory of its
// own and must not turn cached keys into the remote source of truth.
func (c *LocalCacheBackend) ReconcileSnapshotRepositoryIndex(ctx context.Context, deploymentIDs []string) error {
	if indexer, ok := c.parent.(SnapshotRepositoryIndexer); ok {
		return indexer.ReconcileSnapshotRepositoryIndex(ctx, deploymentIDs)
	}
	return nil
}

// cacheEntry is the metadata the LRU index carries alongside
// the cached blob. The key is the storage key (re-derivable
// from the sidecar file, not the path).
type cacheEntry struct {
	key     string
	path    string
	size    int64
	modTime time.Time
	pinned  bool
}

// openCache opens a cache entry without loading its contents into memory.
// The returned file owns its descriptor and must be closed by the caller.
func (c *LocalCacheBackend) openCache(key string) (io.ReadCloser, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tmpPath, ok := c.pending[key]; ok {
		// A deferred fill of this key is still being made durable: share it
		// instead of fetching the same bytes again.
		if f, err := os.Open(tmpPath); err == nil { //nolint:forbidigo // tmpPath was created by os.CreateTemp in this cache directory.
			return &cacheFillReader{File: f, cache: c, key: key}, true
		}
	}
	path, metaPath := c.cacheFileFor(key)
	if _, err := os.Stat(metaPath); err != nil {
		return nil, false
	}
	f, err := os.Open(path) //nolint:forbidigo // path is derived from the validated cache key under the backend root.
	if err != nil {
		return nil, false
	}
	// Eviction is mtime-driven, so a successful read must advance the access
	// signal. Without this touch the policy was FIFO-by-insertion in practice:
	// a frequently restored app layer was evicted merely because it had been
	// downloaded before an inactive layer.
	c.touchCacheFile(path)
	return &cacheFileReader{File: f, cache: c}, true
}

// touchCacheFile queues the mtime update used by the byte-budget eviction
// pass. It is deliberately non-blocking: cache freshness never affects
// canonical storage correctness, and restore must not wait for filesystem
// metadata I/O. Concurrent reads of one artifact coalesce while its touch is
// queued or running.
func (c *LocalCacheBackend) touchCacheFile(path string) {
	if c == nil || c.touchQueue == nil {
		return
	}
	if _, loaded := c.touchPending.LoadOrStore(path, struct{}{}); loaded {
		return
	}
	select {
	case c.touchQueue <- path:
	default:
		c.touchPending.Delete(path)
	}
}

func (c *LocalCacheBackend) runCacheTouches() {
	for path := range c.touchQueue {
		now := time.Now()
		_ = c.chtimes(path, now, now)
		c.touchPending.Delete(path)
	}
}

// materializeCache streams a parent response into the cache and returns a
// file reader for the resulting blob. It deliberately avoids a byte slice so
// an OCI cache miss remains bounded by the copy buffer, not by layer size.
// With deferDurability the reader is returned as soon as the bytes are
// written; publishDeferred makes them durable and installs the entry.
func (c *LocalCacheBackend) materializeCache(ctx context.Context, key string, src io.Reader, deferDurability bool) (io.ReadCloser, error) {
	path, _ := c.cacheFileFor(key)
	if err := ensureSharedCacheDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("cache prepare directory %q: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".faas-cache-*")
	if err != nil {
		return nil, fmt.Errorf("cache temp %q: %w", filepath.Dir(path), err)
	}
	tmpPath := tmp.Name()
	noteSpool(ctx, tmpPath)
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	// A drive rebuilt from a delta arrives as a clone of its layer; keep
	// sharing the layer's blocks (ADR-633).
	n, cloned := cloneSpool(tmp, src, key)
	if !cloned {
		n, err = copyArtifactContext(ctx, tmp, src, key)
		if err != nil {
			return nil, err
		}
	}
	if deferDurability && n <= c.maxBytes {
		f, err := os.Open(tmpPath) //nolint:forbidigo // tmpPath was created by os.CreateTemp in this cache directory.
		if err != nil {
			return nil, fmt.Errorf("cache reopen %q: %w", tmpPath, err)
		}
		c.mu.Lock()
		c.pending[key] = tmpPath
		c.mu.Unlock()
		keep = true
		c.publishes.Add(1)
		go c.publishDeferred(key, tmp)
		return &cacheFillReader{File: f, cache: c, key: key}, nil
	}
	if err := c.syncFile(tmp); err != nil {
		return nil, fmt.Errorf("cache sync %q: %w", tmpPath, err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("cache close %q: %w", tmpPath, err)
	}

	// A single blob larger than the cache budget is still returned to the
	// caller, but is not retained as a cache entry. Keep the temporary file
	// open through a cleanup wrapper for that case.
	if n > c.maxBytes {
		f, err := os.Open(tmpPath) //nolint:forbidigo // tmpPath was created by os.CreateTemp in this cache directory.
		if err != nil {
			return nil, fmt.Errorf("cache reopen %q: %w", tmpPath, err)
		}
		keep = true
		return &cacheTempReader{File: f, path: tmpPath}, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	// This durable fill supersedes any deferred fill of the same key.
	delete(c.pending, key)
	if err := c.installLocked(key, tmpPath); err != nil {
		return nil, err
	}
	keep = true
	f, err := os.Open(path) //nolint:forbidigo // path is derived from the validated cache key under the backend root.
	if err != nil {
		return nil, fmt.Errorf("cache open %q: %w", path, err)
	}
	return &cacheFileReader{File: f, cache: c}, nil
}

// cacheEntryMode lets every daemon in the cache's group replace an entry.
const cacheEntryMode = 0o664

// installLocked renames a durable fill into place as the entry for key and
// enforces the budget. Caller holds c.mu.
func (c *LocalCacheBackend) installLocked(key, tmpPath string) error {
	path, metaPath := c.cacheFileFor(key)
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("cache install %q: %w", path, err)
	}
	_ = os.Chmod(path, cacheEntryMode)
	_ = os.Remove(path + ".generation")
	// The sidecar names the file's own key: a routed entry's parent name,
	// which resolves to this file in every daemon, routed or not.
	if err := os.WriteFile(metaPath, []byte(c.parentKey(key)), 0o644); err != nil {
		// The blob remains usable; without its sidecar it is simply
		// invisible to List and will be treated as a cache miss later.
		_ = err
	}
	c.budgetInstallLocked(key)
	return nil
}

// publishDeferred makes a deferred fill durable and installs it, unless a
// later fill, refresh or delete of the key has superseded it. A fill that
// fails to sync is dropped: its caller already has the bytes, and the next
// miss fetches the key again.
func (c *LocalCacheBackend) publishDeferred(key string, tmp *os.File) {
	defer c.publishes.Done()
	tmpPath := tmp.Name()
	err := c.syncFile(tmp)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending[key] != tmpPath {
		_ = os.Remove(tmpPath)
		return
	}
	delete(c.pending, key)
	if err == nil {
		err = c.installLocked(key, tmpPath)
	}
	if err != nil {
		_ = os.Remove(tmpPath)
		slog.Default().Warn("storage cache: deferred fill not cached", "key", key, "err", err)
	}
}

// cacheFillReader is a deferred fill handed to its caller. Its file is the
// temp file until publishDeferred installs it, and the cache entry after.
type cacheFillReader struct {
	*os.File
	cache *LocalCacheBackend
	key   string
}

func (r *cacheFillReader) LinkTo(path string) error {
	r.cache.mu.Lock()
	defer r.cache.mu.Unlock()
	name := r.Name()
	if _, err := os.Lstat(name); err != nil {
		name, _ = r.cache.cacheFileFor(r.key)
	}
	// linkCacheFile refuses the link if name is no longer this file.
	return linkCacheFile(r.File, name, path)
}

// WaitDeferred blocks until every deferred fill started so far is installed
// or dropped.
func (c *LocalCacheBackend) WaitDeferred() {
	c.publishes.Wait()
}

// cacheFileReader can retain its opened inode without another full copy.
// Serialize the link with this backend's eviction/refresh, then verify inode
// identity because other daemons also share and can replace the cache path.
type cacheFileReader struct {
	*os.File
	cache *LocalCacheBackend
}

func (r *cacheFileReader) LinkTo(path string) error {
	r.cache.mu.Lock()
	defer r.cache.mu.Unlock()
	return linkOpenCacheFile(r.File, path)
}

func linkOpenCacheFile(file *os.File, path string) error {
	return linkCacheFile(file, file.Name(), path)
}

// linkCacheFile links name to path and verifies that the link is the opened
// file, so a replaced or evicted name is never retained in its place.
func linkCacheFile(file *os.File, name, path string) error {
	opened, err := file.Stat()
	if err != nil {
		return fmt.Errorf("cache stat opened file: %w", err)
	}
	if !opened.Mode().IsRegular() {
		return fmt.Errorf("cache link: opened file is not regular")
	}
	if err := os.Link(name, path); err != nil {
		return fmt.Errorf("cache retain opened file: %w", err)
	}
	linked, err := os.Lstat(path)
	if err != nil || !os.SameFile(opened, linked) {
		_ = os.Remove(path)
		if err != nil {
			return fmt.Errorf("cache stat retained file: %w", err)
		}
		return fmt.Errorf("cache retain opened file: cache path was replaced")
	}
	return nil
}

// cacheTempReader removes an oversized, non-cached materialization when the
// caller closes it.
type cacheTempReader struct {
	*os.File
	path string
}

func (r *cacheTempReader) LinkTo(path string) error {
	return linkOpenCacheFile(r.File, path)
}

func (r *cacheTempReader) Close() error {
	err := r.File.Close()
	if removeErr := os.Remove(r.path); err == nil {
		err = removeErr
	}
	return err
}

// evictCache removes a single entry + sidecar. Best-effort:
// a missing entry is not an error.
func (c *LocalCacheBackend) evictCache(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// A deferred fill of a deleted key must not be installed afterwards.
	delete(c.pending, key)
	delete(c.memDeltaBases, key)
	delete(c.nodeOnly, cacheEvictionGroup(key))
	path, metaPath := c.cacheFileFor(key)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = err
	}
	if err := os.Remove(metaPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = err
	}
	if err := os.Remove(path + ".generation"); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = err
	}
	_ = os.Remove(path + localOnlySuffix)
	_ = os.Remove(shareClonePath(path))
}

// enforceBudgetLocked walks the cache directory, sums allocated filesystem
// bytes, and evicts the oldest unpinned entries by mtime until the total drops
// under maxBytes. A generation marker means imaged has verified the complete
// runtime-base artifact group for an immutable release. Those remote artifacts
// stay resident so an unrelated snapshot write cannot turn the next daemon
// restart into a multi-gigabyte registry download. Generation-marked entries
// backed by a canonical local parent remain evictable because the parent is
// already the local fast path. The same oldest-first eviction also runs while
// the cache filesystem has less than minFreeBytes free, so a large budget
// cannot fill the disk that builder drives and capture staging share; that
// eviction spares protect, the entry just installed. Caller holds c.mu.
func (c *LocalCacheBackend) enforceBudgetLocked(protect string) error {
	entries, err := c.walkCache()
	if err != nil {
		return err
	}
	at := c.budgetScan.now()
	allocated := allocatedBytes(entries)
	if allocated <= c.maxBytes && !c.diskLowLocked() {
		// Per-file allocation never undercounts shared blocks, so a cache
		// under budget by that measure needs no extent scan.
		c.noteBudgetScanLocked(at, allocated, 0)
		return nil
	}
	// ADR-633: count blocks shared between entries (a snapshot drive and
	// its app layer) once.
	footprint := newCacheFootprint(entries)
	c.evictLocked(entries, footprint, protect, false)
	c.noteBudgetScanLocked(at, footprint.total(), 0)
	return nil
}

func allocatedBytes(entries []cacheEntry) int64 {
	var n int64
	for _, e := range entries {
		n += e.size
	}
	return n
}

// evictLocked removes entries until the cache is within its budget and above
// its free-space floor. unlocked says the walk was made without c.mu: a group
// read, written or removed since then stays. Caller holds c.mu.
func (c *LocalCacheBackend) evictLocked(entries []cacheEntry, footprint *cacheFootprint, protect string, unlocked bool) {
	// Entries carry their sidecar's key, which is a routed key's parent name.
	protect = c.parentKey(protect)
	// Sort by eviction tier, then oldest-first; evict until budget restored
	// (ADR-20261114182830: entries nothing references go first, live
	// snapshot captures last).
	//
	// A snapshot capture's files (mem, vmstate, drive, backing) are one
	// eviction unit, aged by the newest of them: a restore reads them by
	// different paths and refreshes their mtimes unevenly, and oldest-first
	// over single files took a capture's 14 KB vmstate while keeping its
	// 1 GiB memory file. That freed nothing, yet left the capture unusable,
	// so fan-out retired the replica and the next wake fetched the whole
	// snapshot again (production-us, 2026-11-15: 38 of 46 retired replicas
	// on one node had their memory file but not their vmstate).
	// While another process owns eviction (vmmd on a compute node), this
	// one leaves the snapshot captures and app layers it cannot rank alone.
	deferred := c.deferToOwnerLocked()
	groups := make(map[string]evictionGroup, len(entries))
	for _, e := range entries {
		g := cacheEvictionGroup(e.key)
		cur, seen := groups[g]
		tier := c.tierLocked(e.key)
		if !seen || tier > cur.tier {
			cur.tier = tier
		}
		if !seen || e.modTime.After(cur.newest) {
			cur.newest = e.modTime
		}
		cur.pinned = cur.pinned || e.pinned || (deferred && ownerProtectedKey(e.key))
		cur.protected = cur.protected || e.key == protect
		groups[g] = cur
	}
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		i, j := order[x], order[y]
		gi, gj := cacheEvictionGroup(entries[i].key), cacheEvictionGroup(entries[j].key)
		a, b := groups[gi], groups[gj]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if !a.newest.Equal(b.newest) {
			return a.newest.Before(b.newest)
		}
		if gi != gj {
			return gi < gj
		}
		return entries[i].modTime.Before(entries[j].modTime)
	})
	// Low disk evicts only the shortfall measured here. The filesystem's own
	// free count lags the removals (XFS frees unlinked blocks in the
	// background, and reflink-shared blocks not at all), so evicting until
	// statfs agrees overshot: one 1 GiB build preflight evicted ~25 GB,
	// live snapshots included (2026-11-13, ADR-20261115140000).
	shortfall := c.diskShortfallLocked()
	start := footprint.total()
	current := ""
	for at, i := range order {
		e := entries[i]
		group := cacheEvictionGroup(e.key)
		g := groups[group]
		if group != current {
			// Budget is checked between groups only: a capture that
			// started going goes whole.
			withinBudget := footprint.total() <= c.maxBytes
			if withinBudget && (shortfall <= 0 || start-footprint.total() >= shortfall || !c.diskLowLocked()) {
				break
			}
			current = group
			g.skip = g.pinned || (withinBudget && g.protected) || (unlocked && groupChanged(entries, order[at:], group))
			groups[group] = g
		}
		if g.skip {
			// Low disk alone never evicts the entry being installed (or
			// the rest of its capture): that would only refetch it on the
			// next miss. A pinned member keeps its whole capture, and so
			// does one used since the walk.
			continue
		}
		if err := os.Remove(e.path); err == nil {
			footprint.drop(i)
		}
		delete(c.nodeOnly, group)
		metaPath := e.path + ".meta"
		if err := os.Remove(metaPath); err == nil {
			_ = err
		}
		if !c.parentLocalArtifactExists(e.key) {
			_ = os.Remove(e.path + ".generation")
		}
		_ = os.Remove(shareClonePath(e.path))
	}
}

// groupChanged reports whether a member of group, whose entries lead order,
// was read, replaced or removed since the walk that listed it.
func groupChanged(entries []cacheEntry, order []int, group string) bool {
	for _, i := range order {
		e := entries[i]
		if cacheEvictionGroup(e.key) != group {
			return false
		}
		if info, err := os.Stat(e.path); err != nil || !info.ModTime().Equal(e.modTime) {
			return true
		}
	}
	return false
}

// diskShortfallLocked is how many bytes the cache filesystem lacks to reach
// minFreeBytes now; zero when it has enough or cannot say. Caller holds c.mu.
func (c *LocalCacheBackend) diskShortfallLocked() int64 {
	if c.minFreeBytes <= 0 {
		return 0
	}
	free, total, err := c.diskSpace(c.root)
	if err != nil || total <= 0 || free >= c.minFreeBytes {
		return 0
	}
	return c.minFreeBytes - free
}

// evictionGroup is the eviction state of one capture (or one plain entry).
type evictionGroup struct {
	tier      int
	newest    time.Time
	pinned    bool
	protected bool
	skip      bool
}

// cacheEvictionGroup is the eviction unit of key: the capture directory for
// the files of one snapshot capture (snap/<deployment>/captures/<id>/v2/... or
// the legacy snap/<deployment>/captures/<id>/...), the key itself otherwise.
// It mirrors state.SnapshotCapturePrefix, which storage cannot import.
func cacheEvictionGroup(key string) string {
	parts := strings.Split(key, "/")
	if len(parts) < 5 || parts[0] != "snap" || parts[2] != "captures" || parts[1] == "" || parts[3] == "" {
		return key
	}
	switch {
	case len(parts) == 6 && parts[4] == "v2":
		return strings.Join(parts[:5], "/") + "/"
	case len(parts) == 5:
		return strings.Join(parts[:4], "/") + "/"
	}
	return key
}

// diskLowLocked reports whether the cache filesystem has less free space than
// minFreeBytes. A filesystem that cannot report its space is never low.
// Caller holds c.mu.
func (c *LocalCacheBackend) diskLowLocked() bool {
	if c.minFreeBytes <= 0 {
		return false
	}
	free, total, err := c.diskSpace(c.root)
	if err != nil || total <= 0 {
		return false
	}
	return free < c.minFreeBytes
}

// walkCache walks the cache directory and returns
// one cacheEntry per cached blob (skipping the .meta sidecars).
// The original storage key is read from the sidecar. It needs no
// lock: other processes write the same directory, so an entry may vanish or
// appear during any walk.
func (c *LocalCacheBackend) walkCache() ([]cacheEntry, error) {
	var out []cacheEntry
	buckets, err := os.ReadDir(c.root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	for _, b := range buckets {
		if !b.IsDir() || len(b.Name()) != 2 {
			continue
		}
		files, err := os.ReadDir(filepath.Join(c.root, b.Name()))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			if strings.HasSuffix(f.Name(), ".meta") || strings.HasSuffix(f.Name(), ".generation") || strings.HasSuffix(f.Name(), localOnlySuffix) {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			path := filepath.Join(c.root, b.Name(), f.Name())
			metaPath := path + ".meta"
			metaBytes, err := os.ReadFile(metaPath)
			if err != nil {
				// No sidecar → skip. The blob exists but
				// the original storage key is unknowable.
				continue
			}
			_, generationErr := os.Stat(path + ".generation")
			// A local-only entry (cache_local_only.go) has no other copy.
			_, localErr := os.Stat(path + localOnlySuffix)
			out = append(out, cacheEntry{
				key:     string(metaBytes),
				path:    path,
				size:    cacheDiskUsage(info),
				modTime: info.ModTime(),
				pinned:  generationErr == nil && !c.parentLocalArtifactExists(string(metaBytes)) || localErr == nil,
			})
		}
	}
	return out, nil
}
