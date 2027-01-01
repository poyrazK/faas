// adr: 20261224185300
package fcvm

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// A disk-only capture pauses the VM and publishes its private drive: it
// never asks Firecracker for a snapshot, whose cost grows with the memory.
func TestDiskOnlyCapturePublishesTheDriveAlone(t *testing.T) {
	const inst = "dc"
	v := NewJailerVMM(shortBase(t), time.Second)
	storeRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(storeRoot, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	store, err := storage.NewLocalStorageBackend(storeRoot)
	if err != nil {
		t.Fatal(err)
	}
	v.storage = store
	var mu sync.Mutex
	var calls []string
	bindTestSocket(t, v.socketPath(inst), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	drive := bytes.Repeat([]byte("session-disk"), 4096)
	if err := os.MkdirAll(v.chrootRoot(inst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v.chrootRoot(inst), layerImageName), drive, 0o600); err != nil {
		t.Fatal(err)
	}
	mem := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace("acct-1"), "", "0b6f5c6e-3b0a-4f43-9a55-2f6c1b9d7e10")
	snap := state.Snapshot{StorageKey: mem}
	info, err := v.SnapshotKeepAlive(t.Context(), Lease{Instance: inst}, SnapshotSpec{StorageKey: mem,
		VMStateStorageKey: state.SnapshotVMStateKey(snap), Storage: store, diskOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.MemBytes != 0 || info.VMStateBytes != 0 || info.StoredBytes <= 0 {
		t.Fatalf("info = %+v", info)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0] != `PATCH /vm {"state":"Paused"}` {
		t.Fatalf("Firecracker calls = %q, want the pause alone", calls)
	}
	rc, err := store.Get(t.Context(), state.SnapshotDriveKey(snap))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	if got, err := io.ReadAll(rc); err != nil || !bytes.Equal(got, drive) {
		t.Fatalf("the published drive differs (%d bytes, %v)", len(got), err)
	}
	for _, key := range []string{mem, state.SnapshotVMStateKey(snap), state.SnapshotBackingKey(snap)} {
		if held, err := store.Exists(t.Context(), key); err != nil || held {
			t.Fatalf("%s exists after a disk-only capture (%v)", key, err)
		}
	}
}
