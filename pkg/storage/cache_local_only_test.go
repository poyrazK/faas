// adr: 20261122132055 §2 — a node-first write stays in this node's cache
// only, pinned against eviction, until PublishLocal gives the parent a copy;
// a restarted process finds what is left to upload, and an upload of a key
// deleted meanwhile leaves the parent without it.
package storage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
)

func TestLocalOnlyEntriesStayUntilPublished(t *testing.T) {
	parent := newFakeBackend()
	// An eight-byte budget is less than one block, so eviction takes every
	// unpinned entry it can.
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 8)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const mem = "snap/sandbox-session-acct/captures/c1/v2/mem"
	if err := storage.NodeFirst(cache).Put(ctx, mem, strings.NewReader("memory")); err != nil {
		t.Fatalf("node-first put: %v", err)
	}
	if parent.puts.Load() != 0 || !cache.LocalOnly(mem) {
		t.Fatalf("a node-first put reached the parent (%d puts) or is not local-only", parent.puts.Load())
	}
	// Another write over budget must not evict the only copy.
	if err := cache.Put(ctx, "snap/other/captures/x/v2/mem", strings.NewReader("other")); err != nil {
		t.Fatal(err)
	}
	if got, err := readAll(ctx, cache, mem); err != nil || got != "memory" {
		t.Fatalf("local-only entry after eviction = %q, %v", got, err)
	}
	if keys, err := cache.LocalOnlyKeys("snap/sandbox-session-"); err != nil || len(keys) != 1 || keys[0] != mem {
		t.Fatalf("local-only keys = %v, %v", keys, err)
	}
	// A restarted process finishes the uploads it finds.
	if n, err := storage.PublishLocalPrefix(ctx, cache, "snap/sandbox-session-", time.Hour); err != nil || n != 1 {
		t.Fatalf("publish the prefix = %d, %v", n, err)
	}
	if cache.LocalOnly(mem) {
		t.Fatal("still local-only after its upload")
	}
	if got, err := readAll(ctx, parent, mem); err != nil || got != "memory" {
		t.Fatalf("parent copy = %q, %v", got, err)
	}
	if published, err := cache.PublishLocal(ctx, mem); err != nil || published {
		t.Fatalf("a second publish = %v, %v; want nothing to do", published, err)
	}
	if keys, _ := cache.LocalOnlyKeys(""); len(keys) != 0 {
		t.Fatalf("local-only keys after the upload = %v", keys)
	}
}

// An upload given up on, or one a restart finds past its window, leaves
// the entry to eviction rather than pinned for good, and uploads nothing.
func TestLocalOnlyEntriesPastTheirUploadAreUnpinned(t *testing.T) {
	parent := newFakeBackend()
	root := filepath.Join(t.TempDir(), "cache")
	cache, err := storage.NewLocalCacheBackend(parent, root, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const stale, given = "snap/sandbox-session-acct/captures/c3/v2/mem", "snap/sandbox-session-acct/captures/c4/v2/mem"
	for _, key := range []string{stale, given} {
		if err := cache.PutLocal(ctx, key, strings.NewReader("memory")); err != nil {
			t.Fatal(err)
		}
	}
	if err := storage.UnpinLocal(cache, given); err != nil || cache.LocalOnly(given) {
		t.Fatalf("unpin = %v, still local-only %v", err, cache.LocalOnly(given))
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".local") {
			return os.Chtimes(path, old, old)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := storage.PublishLocalPrefix(ctx, cache, "snap/sandbox-session-", 24*time.Hour); err != nil || n != 0 {
		t.Fatalf("publish past the window = %d, %v", n, err)
	}
	if cache.LocalOnly(stale) || parent.puts.Load() != 0 {
		t.Fatalf("a stale entry is still local-only (%v) or was uploaded (%d puts)", cache.LocalOnly(stale), parent.puts.Load())
	}
	if got, err := readAll(ctx, cache, stale); err != nil || got != "memory" {
		t.Fatalf("an unpinned entry stays cached until evicted: %q, %v", got, err)
	}
}

func TestLocalOnlyDeleteDropsTheMark(t *testing.T) {
	parent := newFakeBackend()
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const key = "snap/sandbox-session-acct/captures/c2/v2/vmstate"
	if err := cache.PutLocal(ctx, key, strings.NewReader("state")); err != nil {
		t.Fatal(err)
	}
	if err := cache.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("delete: %v", err)
	}
	if cache.LocalOnly(key) {
		t.Fatal("a deleted key is still local-only")
	}
	if published, err := cache.PublishLocal(ctx, key); err != nil || published || parent.puts.Load() != 0 {
		t.Fatalf("publish of a deleted key = %v, %v (%d parent puts)", published, err, parent.puts.Load())
	}
}

// A local parent names a path for every key. Until the upload, a local-only
// entry's path is the cache's copy; after it, the parent's.
func TestLocalOnlyEntryLocalPathBeforeAndAfterUpload(t *testing.T) {
	ctx := context.Background()
	parent, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	const drive = "snap/sandbox-session-acct/captures/c1/v2/drive"
	if err := storage.NodeFirst(cache).Put(ctx, drive, strings.NewReader("drive")); err != nil {
		t.Fatal(err)
	}
	path, source, ok, err := cache.LocalPathWithSource(drive)
	if err != nil || !ok || source != storage.LocalPathSourceCache || !strings.HasPrefix(path, cache.Root()) {
		t.Fatalf("before the upload: %q %q %v %v; want the cache's copy", path, source, ok, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "drive" {
		t.Fatalf("before the upload reads %q, %v", data, err)
	}
	if _, err := cache.PublishLocal(ctx, drive); err != nil {
		t.Fatal(err)
	}
	path, source, ok, err = cache.LocalPathWithSource(drive)
	if err != nil || !ok || source != storage.LocalPathSourceBackend || strings.HasPrefix(path, cache.Root()) {
		t.Fatalf("after the upload: %q %q %v %v; want the parent's copy", path, source, ok, err)
	}
}

// adr: 20261204195146 — a developer layer is written node-first through the
// daemon's ordinary backend: only the marked key skips the parent, through a
// prefix router too, and every other write still reaches it.
func TestWithNodeFirstPutWritesOnlyItsKeyLocally(t *testing.T) {
	parent := newFakeBackend()
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	router, err := storage.NewPrefixRouter(map[string]storage.StorageBackend{"apps/": cache}, newFakeBackend())
	if err != nil {
		t.Fatal(err)
	}
	const layer = "apps/dev-app/dep-1.ext4"
	ctx, ok, err := storage.WithNodeFirstPut(context.Background(), router, layer)
	if err != nil || !ok {
		t.Fatalf("WithNodeFirstPut = %v, %v; want ok", ok, err)
	}
	if err := router.Put(ctx, layer, strings.NewReader("layer")); err != nil {
		t.Fatalf("put layer: %v", err)
	}
	if err := router.Put(ctx, "apps/dev-app/sbom.json", strings.NewReader("{}")); err != nil {
		t.Fatalf("put sbom: %v", err)
	}
	if got := parent.puts.Load(); got != 1 {
		t.Fatalf("parent puts = %d, want 1 (the SBOM only)", got)
	}
	if !storage.LocalOnly(router, layer) || storage.LocalOnly(router, "apps/dev-app/sbom.json") {
		t.Fatal("only the marked key should be local-only")
	}
	if got, err := readAll(ctx, router, layer); err != nil || got != "layer" {
		t.Fatalf("read local-only layer = %q, %v", got, err)
	}
	if ok, err := storage.PublishLocal(ctx, router, layer); err != nil || !ok {
		t.Fatalf("PublishLocal = %v, %v", ok, err)
	}
	if got := parent.puts.Load(); got != 2 || storage.LocalOnly(router, layer) {
		t.Fatalf("after upload: parent puts = %d, local-only = %v", got, storage.LocalOnly(router, layer))
	}

	// A key no node cache keeps is written as usual.
	if _, ok, err := storage.WithNodeFirstPut(context.Background(), router, "kernel/vmlinux"); err != nil || ok {
		t.Fatalf("WithNodeFirstPut(uncached) = %v, %v; want not ok", ok, err)
	}
}

// adr: 20261128180407 amendment 4 — a node-only write never reaches the
// parent, and unlike a node-first one it may be evicted.
func TestNodeOnlyEntriesAreNeverUploadedAndMayBeEvicted(t *testing.T) {
	parent := newFakeBackend()
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const mem = "snap/sandbox-preset-n1/captures/c1/v2/mem"
	store, ok := storage.NodeOnly(cache, mem)
	if !ok {
		t.Fatal("a cached key has no node-only store")
	}
	if err := store.Put(ctx, mem, strings.NewReader("memory")); err != nil {
		t.Fatal(err)
	}
	if got, err := readAll(ctx, cache, mem); err != nil || got != "memory" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if _, local, err := cache.LocalPath(mem); err != nil || !local {
		t.Fatalf("local path = %v, %v", local, err)
	}
	if n, err := storage.PublishLocalPrefix(ctx, cache, "snap/", 0); err != nil || n != 0 || parent.puts.Load() != 0 || cache.LocalOnly(mem) {
		t.Fatalf("published %d (%v), parent puts %d, local-only %v; want none", n, err, parent.puts.Load(), cache.LocalOnly(mem))
	}
	if err := cache.EvictLocal(mem); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, mem); !storage.IsNotFound(err) {
		t.Fatalf("read after eviction = %v, want not found", err)
	}
	if _, ok := storage.NodeOnly(parent, mem); ok {
		t.Fatal("a store without a cache offered node-only writes")
	}
}

// A node-only entry over budget is evicted; a node-first one is not
// (TestLocalOnlyEntriesStayUntilPublished).
func TestNodeOnlyEntryYieldsToTheBudget(t *testing.T) {
	cache, err := storage.NewLocalCacheBackend(newFakeBackend(), filepath.Join(t.TempDir(), "cache"), 8)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const mem = "snap/sandbox-preset-n1/captures/c1/v2/mem"
	store, _ := storage.NodeOnly(cache, mem)
	if err := store.Put(ctx, mem, strings.NewReader("memory")); err != nil {
		t.Fatal(err)
	}
	if err := cache.Put(ctx, "snap/other/captures/x/v2/mem", strings.NewReader("other")); err != nil {
		t.Fatal(err)
	}
	if _, local, _ := cache.LocalPath(mem); local {
		t.Fatal("a node-only entry survived eviction over budget")
	}
}

// A cache over a store on this node names that store's path for the key, so a
// node-only entry would never be restored: such a node writes to the store.
func TestNodeOnlyIsNotOfferedOverALocalStore(t *testing.T) {
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(local, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := storage.NodeOnly(cache, "snap/sandbox-preset-n1/captures/c1/v2/mem"); ok {
		t.Fatal("node-only writes offered over a local store")
	}
}

// A new node-only capture outranks what the last sweep ranked: older live
// captures, which the parent also holds, make room for it. Once the sweep
// calls it stale it goes first, and Holds says when it is gone.
func TestNewNodeOnlyCaptureIsKeptOverOlderLiveOnes(t *testing.T) {
	cache, err := storage.NewLocalCacheBackend(newFakeBackend(), filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	const (
		live = "snap/dep/captures/x/v2/mem"
		warm = "snap/sandbox-preset-n1/captures/c1/v2/"
	)
	tiers := map[string]int{live: storage.EvictLast}
	cache.SetEvictionTier(func(key string) int {
		if tier, ok := tiers[key]; ok {
			return tier
		}
		return storage.EvictNormal
	})
	ctx := context.Background()
	big := strings.Repeat("x", 600<<10)
	if err := cache.Put(ctx, live, strings.NewReader(big)); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(storage.CacheFileForKey(cache.Root(), live), old, old); err != nil {
		t.Fatal(err)
	}
	store, _ := storage.NodeOnly(cache, warm+"mem")
	for key, body := range map[string]string{warm + "vmstate": "state", warm + "mem": big} {
		if err := store.Put(ctx, key, strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := cache.EnforceBudget(); err != nil {
		t.Fatal(err)
	}
	if !store.Holds(warm+"mem") || !store.Holds(warm+"vmstate") {
		t.Fatal("the new capture was evicted")
	}
	if _, local, _ := cache.LocalPath(live); local {
		t.Fatal("the older live capture should have made room")
	}
	tiers[warm+"mem"], tiers[warm+"vmstate"] = storage.EvictFirst, storage.EvictFirst
	if err := cache.Put(ctx, live, strings.NewReader(big)); err != nil {
		t.Fatal(err)
	}
	if err := cache.EnforceBudget(); err != nil {
		t.Fatal(err)
	}
	if store.Holds(warm+"mem") || store.Holds(warm+"vmstate") {
		t.Fatal("a retired capture outlived a live one")
	}
}
