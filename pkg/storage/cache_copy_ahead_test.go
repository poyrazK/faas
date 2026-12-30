package storage_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
)

const captureVMState = "snap/sandbox-session-acct/captures/c1/v2/vmstate"

func copyAheadCache(t *testing.T, parent *slowStoreParent) *storage.LocalCacheBackend {
	t.Helper()
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return cache
}

// adr: 20261218142233 §8 — a read that arrives while a copy runs waits for
// it, and a key the node holds is not fetched again.
func TestCopyAheadIsSharedWithReads(t *testing.T) {
	parent := newSlowStoreParent(map[string]string{captureVMState: "state"})
	cache := copyAheadCache(t, parent)
	type answer struct {
		fetched bool
		err     error
	}
	copied := make(chan answer, 1)
	go func() {
		did, err := storage.CopyAhead(t.Context(), cache, captureVMState)
		copied <- answer{did, err}
	}()
	parent.waitForBodies(t, 1)
	reads := []chan getResult{asyncGet(t.Context(), cache, captureVMState), asyncGet(t.Context(), cache, captureVMState)}
	time.Sleep(20 * time.Millisecond) // let the reads reach the copy
	close(parent.gate)
	if a := <-copied; a.err != nil || !a.fetched {
		t.Fatalf("copy = %+v", a)
	}
	for _, r := range reads {
		if got := <-r; got.err != nil || got.body != "state" {
			t.Fatalf("read = %+v", got)
		}
	}
	if did, err := storage.CopyAhead(t.Context(), cache, captureVMState); err != nil || did {
		t.Fatalf("a second copy = %v, %v, want nothing fetched", did, err)
	}
	if n := parent.gets.Load(); n != 1 {
		t.Fatalf("parent reads = %d, want 1", n)
	}
}

// A copy that fails costs a waiting read nothing but the wait: the read
// fetches the key itself. A missing key is reported as such.
func TestReadOutlivesAFailedCopy(t *testing.T) {
	parent := newSlowStoreParent(map[string]string{captureVMState: "state"})
	close(parent.gate)
	parent.fails.Store(1)
	cache := copyAheadCache(t, parent)
	if _, err := storage.CopyAhead(t.Context(), cache, captureVMState); err == nil {
		t.Fatal("the store refused the copy but it succeeded")
	}
	if got := <-asyncGet(t.Context(), cache, captureVMState); got.err != nil || got.body != "state" {
		t.Fatalf("read after a failed copy = %+v", got)
	}
	if _, err := storage.CopyAhead(t.Context(), cache, "snap/sandbox-session-acct/captures/c1/v2/none"); !storage.IsNotFound(err) {
		t.Fatalf("a missing key = %v", err)
	}
}

// A stuck copy holds a read up for its bound, then the read goes to the
// store itself.
func TestReadLeavesAStuckCopy(t *testing.T) {
	parent := newSlowStoreParent(map[string]string{captureVMState: "state"})
	cache := copyAheadCache(t, parent)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, _ = storage.CopyAhead(ctx, cache, captureVMState) }()
	parent.waitForBodies(t, 1)
	if _, ok := storage.OpenAheadFill(ctx, cache, captureVMState, 10*time.Millisecond); ok {
		t.Fatal("a copy that never ended served a read")
	}
	close(parent.gate)
	cache.WaitDeferred()
}
