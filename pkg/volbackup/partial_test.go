package volbackup_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/volbackup"
)

// Get delays reads too, so a restore over a network is measured.
func (s *slowStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	defer s.wait()()
	return s.StorageBackend.Get(ctx, key)
}

func volumeOf(t *testing.T, chunks int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "volume")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, int64(chunks)*volbackup.ChunkBytes); err != nil {
		t.Fatal(err)
	}
	for i := range chunks {
		writeAt(t, path, int64(i)*volbackup.ChunkBytes+512, randomBytes(t, 1024))
	}
	return path
}

func TestRestoreReadsChunksConcurrently(t *testing.T) {
	const chunks, delay = 32, 20 * time.Millisecond
	ctx, path, store := context.Background(), volumeOf(t, chunks), newStore(t)
	m, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", path, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	slow := &slowStore{StorageBackend: store, delay: delay}
	out := filepath.Join(t.TempDir(), "restored")
	start := time.Now()
	if err := volbackup.Restore(ctx, slow, account, m, out); err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	t.Logf("%d chunks, %s each: %s, peak %d in flight", chunks, delay, took.Round(time.Millisecond), slow.peak)
	if slow.peak < 4 {
		t.Fatalf("restore had only %d reads in flight", slow.peak)
	}
	want, _ := os.ReadFile(path)
	got, _ := os.ReadFile(out)
	if !bytes.Equal(want, got) {
		t.Fatal("restored volume differs")
	}
}

// A volume still loading has holes where its unloaded chunks belong: a
// backup must name the stored chunk there, never a chunk of zeros.
func TestBackupPartialKeepsUnloadedChunks(t *testing.T) {
	ctx, path, store := context.Background(), volumeOf(t, 4), newStore(t)
	want, _ := os.ReadFile(path)
	m, _, err := volbackup.Backup(ctx, store, account, sandbox, "b1", path, nil, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(t.TempDir(), "partial")
	if err := os.WriteFile(partial, make([]byte, len(want)), 0o600); err != nil {
		t.Fatal(err)
	}
	writeAt(t, partial, volbackup.ChunkBytes, want[volbackup.ChunkBytes:2*volbackup.ChunkBytes])
	writeAt(t, partial, volbackup.ChunkBytes+9, []byte("changed"))
	copy(want[volbackup.ChunkBytes+9:], "changed")
	missing := map[int]string{0: m.Chunks[0], 2: m.Chunks[2], 3: m.Chunks[3]}
	m2, st, err := volbackup.BackupPartial(ctx, store, account, sandbox, "b2", partial, nil, nil, missing, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if st.ChunksRead != 1 || st.ChunksUploaded != 1 {
		t.Fatalf("read %d and uploaded %d chunks, want 1 and 1", st.ChunksRead, st.ChunksUploaded)
	}
	out := filepath.Join(t.TempDir(), "restored")
	if err := volbackup.Restore(ctx, store, account, m2, out); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out); !bytes.Equal(want, got) {
		t.Fatal("restored volume differs")
	}
}
