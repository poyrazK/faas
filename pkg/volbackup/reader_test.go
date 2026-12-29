package volbackup_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// adr: 20261228053000

// stored backs an image up as id and returns its bytes: data, a hole, and a
// last chunk that is not a whole one.
func stored(t *testing.T, store storage.StorageBackend, id string, seed uint64) []byte {
	t.Helper()
	data := make([]byte, 3*volbackup.ChunkBytes+12345)
	r := rand.New(rand.NewPCG(seed, 2))
	for i := range data {
		if i < volbackup.ChunkBytes || i >= 2*volbackup.ChunkBytes {
			data[i] = byte(r.Uint32())
		}
	}
	p := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := volbackup.Backup(context.Background(), store, account, sandbox, id, p, nil, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	return data
}

// countingStore counts the chunks read.
type countingStore struct {
	storage.StorageBackend
	mu   sync.Mutex
	gets int
}

func (s *countingStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if strings.Contains(key, "/chunks/") {
		s.mu.Lock()
		s.gets++
		s.mu.Unlock()
	}
	return s.StorageBackend.Get(ctx, key)
}

func TestVolumeReadsAStoredBackup(t *testing.T) {
	ctx := context.Background()
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := stored(t, local, "v1", 1)
	store := &countingStore{StorageBackend: local}
	cache := volbackup.NewChunkCache(2)
	v, err := volbackup.OpenVolume(ctx, store, cache, account, sandbox, "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	const chunk = volbackup.ChunkBytes
	for _, r := range [][2]int{{0, 1}, {chunk - 3, 7}, {chunk + 5, 100}, {2*chunk - 1, 2}, {3*chunk + 12000, 345}, {0, len(want)}, {len(want), 0}} {
		got := bytes.Repeat([]byte{0xff}, r[1])
		if err := v.ReadAt(ctx, got, int64(r[0])); err != nil || !bytes.Equal(got, want[r[0]:r[0]+r[1]]) {
			t.Fatalf("%d bytes at %d: wrong (%v)", r[1], r[0], err)
		}
	}
	for _, r := range [][2]int{{-1, 1}, {len(want), 1}, {len(want) - 1, 2}, {1 << 40, 1}} {
		if err := v.ReadAt(ctx, make([]byte, r[1]), int64(r[0])); err == nil {
			t.Fatalf("%d bytes at %d were read", r[1], r[0])
		}
	}

	// The two last read are kept, for another reader too.
	_ = v.ReadAt(ctx, make([]byte, 1), 2*chunk)
	_ = v.ReadAt(ctx, make([]byte, 1), 3*chunk)
	other, err := volbackup.OpenVolume(ctx, store, cache, account, sandbox, "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	before := store.gets
	for range 10 {
		if err := other.ReadAt(ctx, make([]byte, 100), 3*chunk-50); err != nil {
			t.Fatal(err)
		}
	}
	if store.gets != before {
		t.Fatalf("%d reads of the store for chunks in the cache", store.gets-before)
	}
	if err := other.ReadAt(ctx, make([]byte, 1), 0); err != nil || store.gets != before+1 {
		t.Fatalf("the oldest chunk: %d reads, %v", store.gets-before, err)
	}
	if _, err := volbackup.OpenVolume(ctx, store, cache, account, sandbox, "v9"); !storage.IsNotFound(err) {
		t.Fatalf("an unknown version: %v", err)
	}
}

// A rolled-back manifest is later than the newest one even when a node's
// clock ran ahead: a node keeps a copy whose backup is not older.
func TestRollbackManifest(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := stored(t, store, "v1", 1)
	stored(t, store, "v2", 2)
	latest, err := volbackup.ReadManifest(ctx, store, account, sandbox, "v2")
	if err != nil {
		t.Fatal(err)
	}
	for id, now := range map[string]time.Time{"v3": latest.CreatedAt.Add(-time.Hour), "v4": latest.CreatedAt.Add(time.Hour)} {
		m, err := volbackup.RollbackManifest(ctx, store, account, sandbox, "v1", "v2", id, now, now)
		if err != nil || m.ID != id || !m.CreatedAt.After(latest.CreatedAt) || m.CreatedAt.Before(now) {
			t.Fatalf("%s = %+v, %v", id, m, err)
		}
		v, err := volbackup.OpenVolume(ctx, store, volbackup.NewChunkCache(1), account, sandbox, id)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(want))
		if err := v.ReadAt(ctx, got, 0); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s is not the first version (%v)", id, err)
		}
		v.Close()
	}
}

// A rollback is how a volume with a damaged newest backup is saved: the time
// comes from when that one was stored. Only the wanted backup must be sound.
func TestRollbackManifestOverADamagedOne(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stored(t, store, "v1", 1)
	if err := store.Put(ctx, volbackup.ManifestKey(account, sandbox, "bad"), strings.NewReader("{")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, latest := range []string{"bad", "gone"} {
		m, err := volbackup.RollbackManifest(ctx, store, account, sandbox, "v1", latest, "v3", now.Add(time.Hour), now)
		if err != nil || !m.CreatedAt.After(now.Add(time.Hour)) {
			t.Fatalf("over %s = %+v, %v", latest, m, err)
		}
		if _, err := volbackup.RollbackManifest(ctx, store, account, sandbox, latest, "v1", "v4", now, now); !errors.Is(err, volbackup.ErrUnreadable) {
			t.Fatalf("to %s: %v", latest, err)
		}
	}
}
