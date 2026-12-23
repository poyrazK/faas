package fcvm

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

// remoteStore is a shared store: it has no path on this node.
type remoteStore struct{}

func (remoteStore) Put(_ context.Context, _ string, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

func (remoteStore) Get(context.Context, string) (io.ReadCloser, error) {
	return nil, storage.ErrNotFound
}

func (remoteStore) Delete(context.Context, string) error { return nil }

// adr: 20261128180407 amendment 4 — a capture the node's cache could not keep
// is a failed capture, not one the next session finds missing.
func TestNodeHoldsCapture(t *testing.T) {
	memKey := state.SnapshotCaptureMemKey("sandbox-preset-n1", "", "c1")
	snap := state.Snapshot{StorageKey: memKey}
	for _, tc := range []struct {
		name   string
		budget int64
		keeps  bool
	}{{"with room", 1 << 20, true}, {"over budget", 8, false}} {
		t.Run(tc.name, func(t *testing.T) {
			cache, err := storage.NewLocalCacheBackend(remoteStore{}, filepath.Join(t.TempDir(), "cache"), tc.budget)
			if err != nil {
				t.Fatal(err)
			}
			store, ok := storage.NodeOnly(cache, memKey)
			if !ok {
				t.Fatal("no node-only store over a shared one")
			}
			for _, key := range []string{state.SnapshotVMStateKey(snap), memKey, state.SnapshotDriveKey(snap)} {
				if err := store.Put(context.Background(), key, strings.NewReader("bytes")); err != nil {
					t.Fatal(err)
				}
			}
			if err := nodeHoldsCapture(store, memKey); (err == nil) != tc.keeps {
				t.Fatalf("nodeHoldsCapture = %v, want kept %v", err, tc.keeps)
			}
		})
	}
}
