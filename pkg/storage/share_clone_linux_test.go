//go:build linux

package storage

// adr: 956 (amendment 2026-12-27)

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// shareFixture caches a layer and a memory file that is one long run of the
// layer's blocks, and returns the memory file's path and bytes.
func shareFixture(t *testing.T, cache *LocalCacheBackend, key string, pages int) (string, []byte) {
	t.Helper()
	layer := randomPages(t, pages)
	cachePut(t, cache, "apps/app/dep.ext4", layer)
	cachePut(t, cache, key, layer)
	path, ok, err := cache.LocalPath(key)
	if err != nil || !ok {
		t.Fatalf("%s is not cached: %v", key, err)
	}
	return path, layer
}

// A pass must not touch the file a restoring VM has open: it swaps in a clone
// and leaves the opened file with its blocks, bytes and page cache.
func TestSharingReplacesTheFileInsteadOfChangingIt(t *testing.T) {
	for name, run := range map[string]struct {
		key   string
		share func(*testing.T, *LocalCacheBackend, string) int64
	}{
		"memory": {"snap/d/captures/a/v2/mem", func(t *testing.T, cache *LocalCacheBackend, key string) int64 {
			got, err := NewMemoryShareIndex().ShareSnapshotMemory(t.Context(), cache, key, []string{"apps/app/dep.ext4"})
			if err != nil {
				t.Fatal(err)
			}
			return got.SharedBytes
		}},
		"drive": {"snap/d/captures/a/v2/drive", func(t *testing.T, cache *LocalCacheBackend, key string) int64 {
			got, err := ShareUnchangedBlocks(t.Context(), cache, key, "apps/app/dep.ext4")
			if err != nil {
				t.Fatal(err)
			}
			return got
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			requireBlockSharing(t, dir)
			cache := newTestCache(t, dir)
			path, want := shareFixture(t, cache, run.key, 4*minRunPages)
			when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			if err := os.Chtimes(path, when, when); err != nil {
				t.Fatal(err)
			}
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			opened, err := os.Open(path) //nolint:forbidigo // test fixture under t.TempDir.
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = opened.Close() }()
			if got := run.share(t, cache, run.key); got != int64(len(want)) {
				t.Fatalf("shared %d bytes, want %d", got, len(want))
			}
			after, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if os.SameFile(before, after) {
				t.Fatal("the pass shared blocks of the file a reader has open")
			}
			if after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("mode %v mtime %v, want %v %v", after.Mode(), after.ModTime(), before.Mode(), before.ModTime())
			}
			if got := sharedExtentBytes(t, path); got != int64(len(want)) {
				t.Fatalf("FIEMAP reports %d shared bytes, want %d", got, len(want))
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("cached bytes changed (err=%v)", err)
			}
			held := make([]byte, len(want))
			if _, err := opened.ReadAt(held, 0); err != nil || !bytes.Equal(held, want) {
				t.Fatalf("opened file's bytes changed (err=%v)", err)
			}
			if _, err := os.Lstat(shareClonePath(path)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("clone left behind: %v", err)
			}
		})
	}
}

// An entry evicted or replaced during a pass stays evicted or replaced.
func TestShareCloneDoesNotUndoEvictionOrReplacement(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	for _, replaced := range []bool{false, true} {
		path := filepath.Join(dir, "mem")
		writePages(t, path, randomPages(t, 2))
		clone, err := newShareClone(cache, path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := newShareClone(cache, path); !errors.Is(err, errShareBusy) {
			t.Fatalf("second pass on the file: %v, want busy", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		var next []byte
		if replaced {
			next = writePages(t, path, randomPages(t, 3))
		}
		if clone.markOriginal(memorySharedWithPeers) || replaced && memorySharedLevel(path) != 0 {
			t.Fatal("marked a file the pass never read")
		}
		if published, err := clone.publish(); err != nil || published {
			t.Fatalf("replaced=%v: published=%v err=%v, want neither", replaced, published, err)
		}
		clone.discard()
		got, err := os.ReadFile(path)
		if replaced && (err != nil || !bytes.Equal(got, next)) {
			t.Fatalf("replacement lost (err=%v)", err)
		}
		if !replaced && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("evicted entry came back (err=%v)", err)
		}
		if _, err := os.Lstat(shareClonePath(path)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clone left behind: %v", err)
		}
		_ = os.Remove(path)
	}
}

// A clone a crash left behind shares every block with the original. The next
// pass must still find the pages worth sharing with other memory files.
func TestShareAfterACrashedPass(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	run := randomPages(t, minRunPages)
	const a, b = "snap/d/captures/a/v2/mem", "snap/d/captures/b/v2/mem"
	cachePut(t, cache, a, run)
	cachePut(t, cache, b, run)
	x := NewMemoryShareIndex()
	if _, err := x.ShareSnapshotMemory(t.Context(), cache, a, nil); err != nil {
		t.Fatal(err)
	}
	path, _, _ := cache.LocalPath(b)
	crashed, err := newShareClone(cache, path)
	if err != nil {
		t.Fatal(err)
	}
	shareClones.Delete(crashed.target) // the process is gone, its clone is not
	got, err := x.ShareSnapshotMemory(t.Context(), cache, b, nil)
	if err != nil || got.PeerSharedBytes != int64(len(run)) {
		t.Fatalf("pass after a crash = %+v, %v; want the run shared with a", got, err)
	}
}

// The eviction owner removes what a crashed pass left, but not a clone in use.
func TestEvictionOwnerRemovesStaleShareClones(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	const stale, active = "snap/d/captures/a/v2/mem", "snap/d/captures/b/v2/mem"
	cachePut(t, cache, stale, randomPages(t, 1))
	cachePut(t, cache, active, randomPages(t, 1))
	stalePath, _, _ := cache.LocalPath(stale)
	writePages(t, shareClonePath(stalePath), randomPages(t, 1))
	activePath, _, _ := cache.LocalPath(active)
	clone, err := newShareClone(cache, activePath)
	if err != nil {
		t.Fatal(err)
	}
	defer clone.discard()
	release, err := cache.ClaimEvictionOwnership()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := os.Lstat(shareClonePath(stalePath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale clone kept: %v", err)
	}
	for _, path := range []string{stalePath, activePath, clone.path} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		}
	}
}

// A restore that opened the entry before a swap still retains the bytes it
// opened, without the caller copying the file.
func TestRetainOpenedFileAcrossASwap(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	const key = "snap/d/captures/a/v2/mem"
	_, want := shareFixture(t, cache, key, 2*minRunPages)
	opened, err := cache.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	if got, err := NewMemoryShareIndex().ShareSnapshotMemory(t.Context(), cache, key, []string{"apps/app/dep.ext4"}); err != nil || got.SharedBytes == 0 {
		t.Fatalf("pass = %+v, %v; want blocks shared", got, err)
	}
	kept := filepath.Join(dir, "kept")
	if err := opened.(LocalFileLinker).LinkTo(kept); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(kept); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("retained bytes differ (err=%v)", err)
	}
}

// A local parent serves the artifact itself; a pass must leave that file be.
func TestSharingLeavesALocalParentsFile(t *testing.T) {
	dir := t.TempDir()
	parent, err := NewLocalStorageBackend(filepath.Join(dir, "parent"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := NewLocalCacheBackend(parent, filepath.Join(dir, "cache"), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	const key = "snap/d/captures/a/v2/mem"
	path, _ := shareFixture(t, cache, key, 2*minRunPages)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := NewMemoryShareIndex().ShareSnapshotMemory(t.Context(), cache, key, []string{"apps/app/dep.ext4"})
	if err != nil || !got.Skipped {
		t.Fatalf("memory pass = %+v, %v; want skipped", got, err)
	}
	if shared, err := ShareUnchangedBlocks(t.Context(), cache, key, "apps/app/dep.ext4"); err != nil || shared != 0 {
		t.Fatalf("drive pass shared %d, %v; want nothing", shared, err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Fatalf("the artifact was replaced (err=%v)", err)
	}
}

// Readers map the cached memory file as a restoring VM does while passes run
// over it, and must never see a byte that is not the file's. The kernel zeroes
// part of a cached large folio when a shared range starts or ends inside it,
// so the file's runs are separated by pages no image holds. With sharing in
// place this fails within seconds on Linux 7.0 with XFS.
func TestSharingUnderMappedReadersNeverShowsZeros(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	const key = "snap/d/captures/a/v2/mem"
	const run, runs = 2*minRunPages + 1, 64
	layer := randomPages(t, run*runs)
	cachePut(t, cache, "apps/app/dep.ext4", layer)
	want := append([]byte{}, layer...)
	for i := range runs {
		copy(page(want, i*run), randomPages(t, 1))
	}
	cachePut(t, cache, key, want)
	path, _, _ := cache.LocalPath(key)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	var wrong, reads atomic.Int64
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for ctx.Err() == nil {
				readMapped(ctx, t, path, want, &reads, &wrong)
			}
		})
	}
	passes := 0
	for ctx.Err() == nil && wrong.Load() == 0 {
		// A fresh, unshared copy, read once so the page cache holds it in
		// large folios, as after a capture or a fetch.
		cachePut(t, cache, key, want)
		dropAndRead(t, path)
		got, err := NewMemoryShareIndex().ShareSnapshotMemory(ctx, cache, key, []string{"apps/app/dep.ext4"})
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if got.SharedBytes != (run-1)*runs*pageSize {
			t.Fatalf("pass shared %d bytes, want %d", got.SharedBytes, (run-1)*runs*pageSize)
		}
		passes++
	}
	stop()
	wg.Wait()
	t.Logf("%d passes, %d page reads, %d wrong", passes, reads.Load(), wrong.Load())
	if wrong.Load() != 0 {
		t.Fatalf("%d of %d page reads saw bytes that are not the file's", wrong.Load(), reads.Load())
	}
}

func dropAndRead(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path) //nolint:forbidigo // test fixture under t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Sync(); err != nil {
		t.Fatal(err)
	}
	_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
	_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_SEQUENTIAL)
	if _, err := io.Copy(io.Discard, struct{ io.Reader }{f}); err != nil {
		t.Fatal(err)
	}
}

// readMapped faults the file's pages in again and again through one private
// mapping. It reopens the path every few passes over the file, as each new
// restore does.
func readMapped(ctx context.Context, t *testing.T, path string, want []byte, reads, wrong *atomic.Int64) {
	f, err := os.Open(path) //nolint:forbidigo // test fixture under t.TempDir.
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = f.Close() }()
	m, err := unix.Mmap(int(f.Fd()), 0, len(want), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = unix.Munmap(m) }()
	pages := len(want) / pageSize
	for i := 0; i < 4*pages && ctx.Err() == nil; i++ {
		off := rand.IntN(pages) * pageSize
		pg := m[off : off+pageSize]
		_ = unix.Madvise(pg, unix.MADV_DONTNEED)
		if i%4 == 0 {
			pg[0] = want[off] // a guest store: the page is copied and kept
		}
		if !bytes.Equal(pg, want[off:off+pageSize]) {
			wrong.Add(1)
		}
		reads.Add(1)
	}
}
