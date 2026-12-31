package fcvm

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/storage"
)

// adr: 20261228093500 §3 — a version stays on the node after its last reader;
// only whole copies are ever visible; copies in use are never evicted.

// readCache is a cache holding maxChunks 4 MiB chunks over a volume with one
// stored version per name in versions, each one chunk of data.
func readCache(t *testing.T, maxChunks int64, versions ...string) (*VolumeReadCache, *gatedCacheStore) {
	t.Helper()
	v, store, _, write := volumeFixture(t)
	for i, id := range versions {
		write(int64(i)*(8<<20), "data of "+id)
		if _, err := v.Backup(context.Background(), store, backupAccount, backupSandbox, id); err != nil {
			t.Fatal(err)
		}
	}
	s := &gatedCacheStore{StorageBackend: store}
	c := NewVolumeReadCache(t.TempDir(), maxChunks*(4<<20)*int64(len(versions)), v)
	c.disk = func(string) (int64, int64, error) { return 100 << 30, 90 << 30, nil }
	clock := time.Now().Add(-time.Hour)
	c.now = func() time.Time { clock = clock.Add(time.Second); return clock }
	return c, s
}

// gatedCacheStore counts manifest and chunk reads, and holds them while gate is set.
type gatedCacheStore struct {
	storage.StorageBackend
	mu    sync.Mutex
	reads int
	gate  chan struct{}
	fail  error
}

func (s *gatedCacheStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	s.reads++
	gate, fail := s.gate, s.fail
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if fail != nil {
		return nil, fail
	}
	return s.StorageBackend.Get(ctx, key)
}

func (s *gatedCacheStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func TestVolumeReadCacheKeepsACopyAfterItsLastReader(t *testing.T) {
	c, store := readCache(t, 4, "v1")
	ctx := context.Background()
	path, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-1")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b[:10]) != "data of v1" {
		t.Fatalf("copy = %q, %v", b[:10], err)
	}
	c.Release("vm-1")
	before := store.count()
	if again, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-2"); err != nil || again != path {
		t.Fatalf("second wake = %q, %v", again, err)
	}
	if store.count() != before {
		t.Fatal("the second wake read the store")
	}
	if !c.Has(backupAccount, "v1") || c.Has(backupAccount, "v2") {
		t.Fatal("Has is wrong")
	}
}

func TestVolumeReadCacheDownloadsOnceAndOutlivesTheWake(t *testing.T) {
	c, store := readCache(t, 4, "v1")
	store.gate = make(chan struct{})
	short, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Acquire(short, store, backupAccount, backupSandbox, "v1", "vm-1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wake past its deadline = %v", err)
	}
	if len(c.readers) != 0 {
		t.Fatalf("the wake that gave up still reads: %v", c.readers)
	}
	var wg sync.WaitGroup
	for _, vm := range []string{"vm-2", "vm-3"} {
		wg.Go(func() {
			if _, err := c.Acquire(context.Background(), store, backupAccount, backupSandbox, "v1", vm); err != nil {
				t.Error(err)
			}
		})
	}
	close(store.gate)
	wg.Wait()
	// One manifest and one chunk: the first wake's download served all.
	if n := store.count(); n != 2 {
		t.Fatalf("store reads = %d, want 2", n)
	}
}

func TestVolumeReadCacheEvictsOnlyIdleCopiesOldestFirst(t *testing.T) {
	c, store := readCache(t, 1, "v1", "v2", "v3", "v4")
	// The versions hold 1, 2, 3 and 4 chunks.
	c.maxBytes = 6 * (4 << 20)
	ctx := context.Background()
	acquire := func(version, vm string) error {
		_, err := c.Acquire(ctx, store, backupAccount, backupSandbox, version, vm)
		return err
	}
	for i, version := range []string{"v1", "v2", "v3"} {
		if err := acquire(version, "vm-"+version); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if err := acquire("v4", "vm-4"); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("no room beside copies in use = %v", err)
	}
	c.Release("vm-v2")
	c.Release("vm-v3")
	if err := acquire("v4", "vm-4"); err != nil {
		t.Fatal(err)
	}
	if !c.Has(backupAccount, "v1") {
		t.Fatal("evicted a copy in use")
	}
	if c.Has(backupAccount, "v2") {
		t.Fatal("kept the least recently used copy")
	}
}

func TestVolumeReadCacheNeverShowsAPartialCopy(t *testing.T) {
	c, store := readCache(t, 4, "v1")
	ctx := context.Background()
	c.check = func(context.Context, string) error { return errors.New("bad filesystem") }
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-1"); err == nil {
		t.Fatal("a copy that fails its check was served")
	}
	if c.Has(backupAccount, "v1") || len(c.readers) != 0 || len(c.reserved) != 0 {
		t.Fatalf("left behind: readers %v, reserved %v", c.readers, c.reserved)
	}
	path, _ := c.path(backupAccount, "v1")
	for _, name := range []string{path + ".part", path + ".part.restore"} {
		if err := os.WriteFile(name, []byte("half"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := c.RemovePartial(); err != nil || n != 2 {
		t.Fatalf("RemovePartial = %d, %v", n, err)
	}
}

func TestVolumeReadCacheAdoptedReadersAreKept(t *testing.T) {
	c, store := readCache(t, 1, "v1", "v2")
	ctx := context.Background()
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-1"); err != nil {
		t.Fatal(err)
	}
	// The next process has the files and nothing else.
	next := NewVolumeReadCache(c.root, c.maxBytes, NewSandboxVolumes(t.TempDir()))
	next.check = c.check
	copyPath, err := next.path(backupAccount, "v1")
	if err != nil {
		t.Fatal(err)
	}
	next.proc = t.TempDir()
	if err := os.MkdirAll(filepath.Join(next.proc, "42", "fd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(copyPath, filepath.Join(next.proc, "42", "fd", "9")); err != nil {
		t.Fatal(err)
	}
	if err := next.AdoptProcess("vm-1", 42); err != nil {
		t.Fatal(err)
	}
	if _, err := next.Acquire(ctx, store, backupAccount, backupSandbox, "v2", "vm-2"); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("the adopted VM's copy could be evicted: %v", err)
	}
	for _, id := range []string{"../x", "", "a/b"} {
		if _, err := next.Acquire(ctx, store, backupAccount, backupSandbox, id, "vm"); err == nil {
			t.Fatalf("version %q was taken", id)
		}
	}
}

// The cache leaves a tenth of the disk free, whatever its own limit.
func TestVolumeReadCacheLeavesDiskSpace(t *testing.T) {
	c, store := readCache(t, 4, "v1", "v2")
	ctx := context.Background()
	const chunk = 4 << 20
	c.disk = func(string) (int64, int64, error) { return 100 * chunk, 11 * chunk, nil }
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v2", "vm-2"); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("a copy took the disk's last space: %v", err)
	}
	c.Release("vm-1")
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v2", "vm-2"); err != nil || c.Has(backupAccount, "v1") {
		t.Fatalf("the idle copy was not dropped for it: %v", err)
	}
}

// What a running download wrote is gone from the free space already, so its
// reservation is not counted against the space twice.
func TestVolumeReadCacheCountsARunningDownloadOnce(t *testing.T) {
	c, store := readCache(t, 4, "v1")
	ctx := context.Background()
	const chunk = 4 << 20
	download := filepath.Join(c.root, "account", "large.ext4")
	if err := os.MkdirAll(filepath.Dir(download), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(download+volumeReadCachePart, make([]byte, 8*chunk), 0o600); err != nil {
		t.Fatal(err)
	}
	c.maxBytes = 1000 * chunk
	c.reserved[download] = 10 * chunk
	// 10 are kept free, 2 are left to download and v1 takes one.
	free := int64(13 * chunk)
	c.disk = func(string) (int64, int64, error) { return 100 * chunk, free, nil }
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-1"); err != nil {
		t.Fatalf("no room beside a running download: %v", err)
	}
	c.Release("vm-1")
	path, _ := c.path(backupAccount, "v1")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	free = 12 * chunk
	if _, err := c.Acquire(ctx, store, backupAccount, backupSandbox, "v1", "vm-2"); !errors.Is(err, ErrVolumeReadCacheFull) {
		t.Fatalf("the download's own space was given away: %v", err)
	}
}
