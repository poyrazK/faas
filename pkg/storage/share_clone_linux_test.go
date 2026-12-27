//go:build linux

package storage

// adr: 956 (amendment 2026-12-27)

import (
	"bytes"
	"context"
	"errors"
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
	for _, replaced := range []bool{false, true} {
		path := filepath.Join(dir, "mem")
		writePages(t, path, randomPages(t, 2))
		clone, err := newShareClone(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := newShareClone(path); !errors.Is(err, errShareBusy) {
			t.Fatalf("second pass on the file: %v, want busy", err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		var next []byte
		if replaced {
			next = writePages(t, path, randomPages(t, 3))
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

// Readers map the cached memory file as a restoring VM does while passes run
// over it, and must never see a byte that is not the file's. With sharing in
// place this finds zeroed pages within seconds on Linux 7.0 with XFS.
func TestSharingUnderMappedReadersNeverShowsZeros(t *testing.T) {
	dir := t.TempDir()
	requireBlockSharing(t, dir)
	cache := newTestCache(t, dir)
	const key = "snap/d/captures/a/v2/mem"
	const pages = 4096
	path, want := shareFixture(t, cache, key, pages)
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	var wrong, reads atomic.Int64
	var wg sync.WaitGroup
	for r := range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				readMapped(ctx, t, path, want, r, &reads, &wrong)
			}
		})
	}
	passes := 0
	for ctx.Err() == nil && wrong.Load() == 0 {
		// A fresh, unshared copy, read once so the page cache holds it in
		// large folios, as after a capture or a fetch.
		cachePut(t, cache, key, want)
		if _, err := os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
		got, err := NewMemoryShareIndex().ShareSnapshotMemory(ctx, cache, key, []string{"apps/app/dep.ext4"})
		if err != nil && ctx.Err() == nil {
			t.Fatal(err)
		}
		if err == nil && got.SharedBytes != int64(len(want)) {
			t.Fatalf("pass shared %d bytes, want %d", got.SharedBytes, len(want))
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

func readMapped(ctx context.Context, t *testing.T, path string, want []byte, seed int, reads, wrong *atomic.Int64) {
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
	for i := 0; i < len(want)/pageSize && ctx.Err() == nil; i++ {
		off := (i*(2*seed+1) + seed*1021) % (len(want) / pageSize) * pageSize
		pg := m[off : off+pageSize]
		pg[0] = want[off] // a guest store: the page is copied and kept
		if !bytes.Equal(pg, want[off:off+pageSize]) {
			wrong.Add(1)
		}
		reads.Add(1)
	}
}
