package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

func budgetScanCache(t testing.TB, maxBytes int64) (*LocalCacheBackend, *LocalStorageBackend) {
	t.Helper()
	parent, err := NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cache, err := NewLocalCacheBackend(parent, t.TempDir(), maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	return cache, parent
}

func cachedKeys(t *testing.T, c *LocalCacheBackend) int {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	entries, err := c.snapshotCacheLocked()
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// An install into a cache a recent walk found well inside its budget skips
// the walk; the walk comes back when the remembered total nears the budget,
// when the scan is old, and for a caller that names no key.
func TestBudgetScanCoversInstalls(t *testing.T) {
	ctx := context.Background()
	const budget = 1 << 20
	cache, _ := budgetScanCache(t, budget)
	now := time.Unix(1_800_000_000, 0)
	cache.budgetScan.clock = func() time.Time { return now }
	put := func(key string, size int) {
		t.Helper()
		if err := cache.Put(ctx, key, bytes.NewReader(make([]byte, size))); err != nil {
			t.Fatal(err)
		}
	}
	put("a", 4096)
	first := cache.budgetScan.at
	if first.IsZero() {
		t.Fatal("the first install did not record its walk")
	}
	now = now.Add(time.Second)
	put("b", 4096)
	if !cache.budgetScan.at.Equal(first) || cache.budgetScan.added == 0 {
		t.Fatalf("second install walked again (at %v, added %d)", cache.budgetScan.at, cache.budgetScan.added)
	}
	now = now.Add(cacheBudgetScanMaxAge + time.Second)
	put("c", 4096)
	if !cache.budgetScan.at.Equal(now) {
		t.Fatal("an install after the scan aged out did not walk")
	}
	// Filling past the budget must still evict at once.
	for i := range 40 {
		now = now.Add(time.Millisecond)
		put(fmt.Sprintf("fill-%d", i), 64<<10)
	}
	cache.mu.Lock()
	entries, err := cache.snapshotCacheLocked()
	cache.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var allocated int64
	for _, e := range entries {
		allocated += e.size
	}
	if allocated > budget {
		t.Fatalf("cache holds %d bytes, over its %d budget: the skipped walk hid an overrun", allocated, budget)
	}
	if n := cachedKeys(t, cache); n >= 43 {
		t.Fatalf("no entry was evicted (%d cached)", n)
	}
}

// A low disk is seen on the install that follows it, scan or no scan.
func TestBudgetScanStillSeesLowDisk(t *testing.T) {
	ctx := context.Background()
	cache, _ := budgetScanCache(t, 1<<30)
	free := int64(10 << 30)
	cache.minFreeBytes = 1 << 30
	cache.diskSpace = func(string) (int64, int64, error) { return free, 100 << 30, nil }
	for _, key := range []string{"a", "b"} {
		if err := cache.Put(ctx, key, bytes.NewReader(make([]byte, 4096))); err != nil {
			t.Fatal(err)
		}
	}
	free = 1 << 20
	if cache.budgetScanCoversLocked("b") {
		t.Fatal("a scan covered an install on a low disk")
	}
}

// BenchmarkCacheInstall is one small install into a cache of 20,000 entries,
// the size of a production compute node's (FAAS_TEST_CACHE_BENCH_ENTRIES
// overrides). walk=every is the cost before the remembered scan.
func BenchmarkCacheInstall(b *testing.B) {
	entries := 20000
	if v := os.Getenv("FAAS_TEST_CACHE_BENCH_ENTRIES"); v != "" {
		if _, err := fmt.Sscan(v, &entries); err != nil {
			b.Fatal(err)
		}
	}
	for _, mode := range []string{"walk=every", "walk=remembered"} {
		b.Run(mode, func(b *testing.B) {
			ctx := context.Background()
			cache, parent := budgetScanCache(b, 1<<40)
			for i := range entries {
				if err := cache.Put(ctx, fmt.Sprintf("seed/%d", i), bytes.NewReader([]byte("x"))); err != nil {
					b.Fatal(err)
				}
			}
			if err := parent.Put(ctx, "base/digest", bytes.NewReader(make([]byte, 64))); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for b.Loop() {
				if mode == "walk=every" {
					cache.mu.Lock()
					cache.forgetBudgetScanLocked()
					cache.mu.Unlock()
				}
				rc, err := cache.Refresh(ctx, "base/digest")
				if err != nil {
					b.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, rc)
				_ = rc.Close()
			}
		})
	}
}
