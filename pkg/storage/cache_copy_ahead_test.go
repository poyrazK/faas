package storage_test

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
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

// A copy that stops writing holds a read up for the stall bound, then the
// read goes to the store itself; and a copy ends with its caller, so the
// caller's slot covers it.
func TestReadLeavesAStuckCopy(t *testing.T) {
	parent := newSlowStoreParent(map[string]string{captureVMState: "state"})
	cache := copyAheadCache(t, parent)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := storage.CopyAhead(ctx, cache, captureVMState)
		done <- err
	}()
	parent.waitForBodies(t, 1)
	if _, ok := storage.OpenAheadFill(t.Context(), cache, captureVMState, 10*time.Millisecond); ok {
		t.Fatal("a copy that never ended served a read")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled copy = %v", err)
	}
}

// tickingParent hands out a byte every few milliseconds, for longer in all
// than the stall bound the test uses.
type tickingParent struct {
	*slowStoreParent
	body string
}

func (p *tickingParent) Get(context.Context, string) (io.ReadCloser, error) {
	p.gets.Add(1)
	return io.NopCloser(&tickingBody{r: strings.NewReader(p.body)}), nil
}

type tickingBody struct{ r io.Reader }

func (b *tickingBody) Read(p []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return b.r.Read(p[:1])
}

// A slow copy that still moves is waited for, past the stall bound.
func TestReadWaitsForAMovingCopy(t *testing.T) {
	parent := &tickingParent{slowStoreParent: newSlowStoreParent(nil), body: strings.Repeat("x", 50)}
	cache, err := storage.NewLocalCacheBackend(parent, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := storage.CopyAhead(t.Context(), cache, captureVMState)
		done <- err
	}()
	for parent.gets.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	rc, ok := storage.OpenAheadFill(t.Context(), cache, captureVMState, 400*time.Millisecond)
	if !ok {
		t.Fatal("a read gave up on a copy that was moving")
	}
	defer func() { _ = rc.Close() }()
	if b, err := io.ReadAll(rc); err != nil || string(b) != parent.body {
		t.Fatalf("read = %q, %v", b, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
