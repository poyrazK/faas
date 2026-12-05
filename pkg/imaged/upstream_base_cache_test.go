package imaged

// adr: 20261205152258

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// GC removes an upstream base from the shared store but leaves its producer
// row; a node that still caches the base must not reuse it unpublished, or
// other nodes find no drive0. Staging evicts the cached copy so the base is
// rebuilt and republished, and keeps it while the shared copy is there.
func TestForgetCollectedUpstreamBaseEvictsAnUnpublishedCache(t *testing.T) {
	ctx := context.Background()
	parent, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(parent, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	runtime := api.UpstreamBaseRuntime("node22-alpine", "sha256:"+strings.Repeat("ab", 32))
	key, digestKey := storagekey.BaseForArch(runtime, "amd64"), storagekey.BaseDigestForArch(runtime, "amd64")
	for _, k := range []string{key, digestKey} {
		if err := cache.Put(ctx, k, bytes.NewReader([]byte("x"))); err != nil {
			t.Fatal(err)
		}
	}
	cached := func() map[string]bool {
		entries, err := cache.LocalEntries()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, e := range entries {
			out[e.Key] = true
		}
		return out
	}
	h := &Handler{storage: cache, log: silentLogger()}
	if err := h.forgetCollectedUpstreamBase(ctx, key, digestKey); err != nil {
		t.Fatal(err)
	}
	if got := cached(); !got[key] || !got[digestKey] {
		t.Fatalf("a published base was evicted: %v", got)
	}
	for _, k := range []string{key, digestKey} {
		if err := parent.Delete(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.forgetCollectedUpstreamBase(ctx, key, digestKey); err != nil {
		t.Fatal(err)
	}
	if got := cached(); got[key] || got[digestKey] {
		t.Fatalf("a collected base stayed cached: %v", got)
	}
}
