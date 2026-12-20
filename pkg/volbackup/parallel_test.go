package volbackup_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// slowStore answers every existence check and put after a fixed delay, as an
// object store across a network does, and counts the calls in flight.
type slowStore struct {
	storage.StorageBackend
	delay    time.Duration
	inFlight atomic.Int32
	mu       sync.Mutex
	peak     int32
	calls    int
}

func (s *slowStore) wait() func() {
	n := s.inFlight.Add(1)
	s.mu.Lock()
	s.peak = max(s.peak, n)
	s.calls++
	s.mu.Unlock()
	time.Sleep(s.delay)
	return func() { s.inFlight.Add(-1) }
}

func (s *slowStore) Exists(ctx context.Context, key string) (bool, error) {
	defer s.wait()()
	exists, _, err := storage.Exists(ctx, s.StorageBackend, key)
	return exists, err
}

func (s *slowStore) Put(ctx context.Context, key string, r io.Reader) error {
	defer s.wait()()
	return s.StorageBackend.Put(ctx, key, r)
}

// A new volume's filesystem metadata lands in a few dozen chunks spread over
// the device, and each costs the store two round trips. Production pause
// backups of ~25 KB took 0.9-4.7 s one chunk at a time (2026-12-20); the
// chunks now go several at once and the backup still restores byte for byte.
func TestBackupSendsChunksConcurrently(t *testing.T) {
	const chunks, delay = 32, 20 * time.Millisecond
	path := filepath.Join(t.TempDir(), "volume")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(chunks * volbackup.ChunkBytes); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for i := range chunks {
		writeAt(t, path, int64(i)*volbackup.ChunkBytes+512, randomBytes(t, 1024))
	}
	store := &slowStore{StorageBackend: newStore(t), delay: delay}
	start := time.Now()
	m, st, err := volbackup.Backup(context.Background(), store, account, sandbox, "b1", path, nil, nil, time.Now())
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if st.ChunksUploaded != chunks {
		t.Fatalf("uploaded %d chunks, want %d", st.ChunksUploaded, chunks)
	}
	serial := time.Duration(store.calls) * delay
	t.Logf("%d store calls of %s: %s (one at a time: %s), peak %d in flight", store.calls, delay, took.Round(time.Millisecond), serial, store.peak)
	if store.peak < 2 {
		t.Fatalf("peak %d store calls in flight, want several", store.peak)
	}
	if took > serial/2 {
		t.Fatalf("backup took %s, more than half of the %s its calls take one at a time", took, serial)
	}
	out := filepath.Join(t.TempDir(), "restored")
	if err := volbackup.Restore(context.Background(), store.StorageBackend, account, m, out); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(path)
	got, _ := os.ReadFile(out)
	if string(want) != string(got) {
		t.Fatal("restored volume differs from the source")
	}
}

// createOnlyStore refuses a second put of a key, as the granted S3 store
// does, and answers existence checks slowly enough that concurrent workers
// all see a new chunk as missing.
type createOnlyStore struct {
	storage.StorageBackend
	mu   sync.Mutex
	puts map[string]int
}

func (s *createOnlyStore) Exists(ctx context.Context, key string) (bool, error) {
	exists, _, err := storage.Exists(ctx, s.StorageBackend, key)
	time.Sleep(20 * time.Millisecond)
	return exists, err
}

func (s *createOnlyStore) Put(ctx context.Context, key string, r io.Reader) error {
	s.mu.Lock()
	s.puts[key]++
	again := s.puts[key] > 1
	s.mu.Unlock()
	if again {
		return storage.ErrArtifactExists
	}
	return s.StorageBackend.Put(ctx, key, r)
}

// Chunks with the same content are one object, and a create-only store fails
// the second writer of a key: a volume holding a repeated pattern must still
// back up, with that chunk uploaded once.
func TestBackupUploadsIdenticalChunksOnce(t *testing.T) {
	const chunks = 8
	path := filepath.Join(t.TempDir(), "volume")
	pattern := randomBytes(t, 1024)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(chunks * volbackup.ChunkBytes); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for i := range chunks {
		writeAt(t, path, int64(i)*volbackup.ChunkBytes+512, pattern)
	}
	store := &createOnlyStore{StorageBackend: newStore(t), puts: map[string]int{}}
	m, st, err := volbackup.Backup(context.Background(), store, account, sandbox, "b1", path, nil, nil, time.Now())
	if err != nil {
		t.Fatalf("backup of identical chunks: %v", err)
	}
	if st.ChunksUploaded != 1 {
		t.Fatalf("uploaded %d chunks, want the one distinct chunk", st.ChunksUploaded)
	}
	out := filepath.Join(t.TempDir(), "restored")
	if err := volbackup.Restore(context.Background(), store.StorageBackend, account, m, out); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(path)
	got, _ := os.ReadFile(out)
	if string(want) != string(got) {
		t.Fatal("restored volume differs from the source")
	}
}
