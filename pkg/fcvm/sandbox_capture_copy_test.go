package fcvm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// captureStore is a shared store that holds some keys.
type captureStore map[string][]byte

func (captureStore) Put(context.Context, string, io.Reader) error { return nil }
func (captureStore) Delete(context.Context, string) error         { return nil }

func (s captureStore) Get(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := s[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// adr: 20261218142233 §8 — a copy brings every object of a capture to the
// node once, and refuses keys that are not the account's session captures.
func TestCopySandboxCapture(t *testing.T) {
	mem := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace("acct-1"), "", "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10")
	snap := state.Snapshot{StorageKey: mem}
	shared := captureStore{}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotDriveKey(snap)} {
		shared[key] = []byte("bytes of " + key)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{storage: cache}
	// The capture has no backing identity, which is not an error.
	if n, err := m.CopySandboxCapture(t.Context(), "acct-1", mem); err != nil || n != 3 {
		t.Fatalf("copy = %d, %v, want 3 objects", n, err)
	}
	if n, err := m.CopySandboxCapture(t.Context(), "acct-1", mem); err != nil || n != 0 {
		t.Fatalf("copy again = %d, %v, want none", n, err)
	}
	delete(shared, state.SnapshotVMStateKey(snap))
	bare, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Manager{storage: bare}).CopySandboxCapture(t.Context(), "acct-1", mem); !storage.IsNotFound(err) {
		t.Fatalf("an incomplete capture = %v", err)
	}
	for _, key := range []string{"", "base/agent.ext4", state.SnapshotVMStateKey(snap), "snap/dep/captures/c/v2/mem"} {
		if _, err := m.CopySandboxCapture(t.Context(), "acct-1", key); !errors.Is(err, ErrNotSandboxCapture) {
			t.Errorf("key %q = %v", key, err)
		}
	}
	if _, err := m.CopySandboxCapture(t.Context(), "acct-2", mem); !errors.Is(err, ErrNotSandboxCapture) {
		t.Errorf("another account's capture = %v", err)
	}
}
