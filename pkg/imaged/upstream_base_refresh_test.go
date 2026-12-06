package imaged

// adr: 20261205152258 (amendment 1: pull budget and index cache)

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// upstreamHeadResolver also answers tag HEADs, as oci.RegistryClient does.
type upstreamHeadResolver struct {
	*upstreamTestResolver
	heads map[string]string
}

func (r *upstreamHeadResolver) ResolveTagDigest(_ context.Context, ref string) (string, error) {
	return r.heads[ref], nil
}

func TestUpstreamIndexRefreshSkipsUnmovedTags(t *testing.T) {
	ctx := context.Background()
	const ref = "docker.io/library/node:22-alpine"
	node := upstreamTestImage(t, "docker.io/library/node", diffs("alpine", "node22"))
	resolver := &upstreamHeadResolver{
		upstreamTestResolver: &upstreamTestResolver{byRef: map[string]oci.ImageResolution{ref: node}},
		heads:                map[string]string{ref: node.SourceDigest},
	}
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{oci: resolver, storage: be, log: silentLogger()}
	key := storagekey.UpstreamBaseIndexEntry("node22-alpine", strings.TrimPrefix(node.Digest, "sha256:"))

	_ = h.RefreshUpstreamBaseIndex(ctx) // first poll since start: resolves
	first, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil || !slices.Contains(resolver.calls, ref) {
		t.Fatalf("first poll: entry %v, calls %v", err, resolver.calls)
	}

	resolver.calls = nil
	time.Sleep(10 * time.Millisecond)
	_ = h.RefreshUpstreamBaseIndex(ctx)
	if slices.Contains(resolver.calls, ref) {
		t.Fatal("an unmoved tag was resolved again (two Docker Hub pulls)")
	}
	second, err := readUpstreamIndexEntry(ctx, be, key)
	if err != nil || !second.LastSeen.After(first.LastSeen) || !second.FirstSeen.Equal(first.FirstSeen) {
		t.Fatalf("unmoved tag entry = %+v %v, want LastSeen moved", second, err)
	}

	// A restarted process (or another node) knows the tag from storage.
	resolver.calls = nil
	restarted := &Handler{oci: resolver, storage: be, log: silentLogger()}
	_ = restarted.RefreshUpstreamBaseIndex(ctx)
	if slices.Contains(resolver.calls, ref) {
		t.Fatal("a restart resolved an unmoved tag again")
	}

	// The tag moved: resolve it.
	resolver.calls = nil
	resolver.heads[ref] = "sha256:" + strings.Repeat("9", 64)
	_ = h.RefreshUpstreamBaseIndex(ctx)
	if !slices.Contains(resolver.calls, ref) {
		t.Fatal("a moved tag was not resolved")
	}
}

// hookLister runs onList before each storage listing.
type hookLister struct {
	storage.StorageBackend
	onList func()
}

func (l hookLister) List(ctx context.Context, prefix string) ([]string, error) {
	l.onList()
	return l.StorageBackend.(storage.LocalArtifactLister).List(ctx, prefix)
}

func TestUpstreamIndexLoadDoesNotCacheOverARefresh(t *testing.T) {
	ctx := context.Background()
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{log: silentLogger()}
	var lists atomic.Int32
	h.storage = hookLister{StorageBackend: local, onList: func() {
		if lists.Add(1) == 1 {
			// A refresh lands while the first load reads storage.
			h.upstreamIndex.mu.Lock()
			h.upstreamIndex.gen++
			h.upstreamIndex.loadedAt = time.Time{}
			h.upstreamIndex.mu.Unlock()
		}
	}}
	if _, err := h.upstreamIndexEntries(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !h.upstreamIndex.loadedAt.IsZero() {
		t.Fatal("a load that raced a refresh was cached")
	}
	if _, err := h.upstreamIndexEntries(ctx, false); err != nil || lists.Load() != 2 || h.upstreamIndex.loadedAt.IsZero() {
		t.Fatalf("next call: lists=%d cached=%v err=%v, want a fresh cached load", lists.Load(), !h.upstreamIndex.loadedAt.IsZero(), err)
	}
}

func TestUpstreamIndexLoadFromBeforeARefreshIsNotJoined(t *testing.T) {
	ctx := context.Background()
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var lists atomic.Int32
	h := &Handler{log: silentLogger()}
	h.storage = hookLister{StorageBackend: local, onList: func() {
		if lists.Add(1) == 1 {
			<-release // the early read stalls
		}
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.upstreamIndexEntries(ctx, false)
	}()
	for deadline := time.Now().Add(5 * time.Second); lists.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	// A refresh lands; the next caller must read again, not wait for the
	// stalled read that may miss what the refresh wrote.
	h.upstreamIndex.mu.Lock()
	h.upstreamIndex.gen++
	h.upstreamIndex.mu.Unlock()
	if _, err := h.upstreamIndexEntries(ctx, false); err != nil || lists.Load() != 2 {
		t.Fatalf("lists=%d err=%v, want its own read", lists.Load(), err)
	}
	close(release)
	<-done
	if h.upstreamIndex.loading != nil {
		t.Fatal("the stale read left a load marked in flight")
	}
}

func TestUpstreamIndexLoadIsSharedByConcurrentCallers(t *testing.T) {
	ctx := context.Background()
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var lists atomic.Int32
	h := &Handler{log: silentLogger()}
	h.storage = hookLister{StorageBackend: local, onList: func() {
		lists.Add(1)
		<-release
	}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.upstreamIndexEntries(ctx, false); err != nil {
				t.Error(err)
			}
		}()
	}
	// Let every caller arrive, then finish the one load.
	for deadline := time.Now().Add(5 * time.Second); lists.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := lists.Load(); n != 1 {
		t.Fatalf("storage listed %d times, want 1", n)
	}
}
