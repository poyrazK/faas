package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sharedTestKey = "snap/sandbox-session-a/captures/b/v2/mem"

// gatedParent serves every Get only once gate is closed.
type gatedParent struct {
	*LocalStorageBackend
	gate chan struct{}
	gets atomic.Int64
	fail atomic.Int64
}

func (p *gatedParent) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	p.gets.Add(1)
	select {
	case <-p.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if p.fail.Add(-1) >= 0 {
		return nil, errors.New("store unavailable")
	}
	return p.LocalStorageBackend.Get(ctx, key)
}

func gatedCache(t *testing.T) (*LocalCacheBackend, *gatedParent) {
	t.Helper()
	cache, local := budgetScanCache(t, 1<<30)
	parent := &gatedParent{LocalStorageBackend: local, gate: make(chan struct{})}
	cache.parent = parent
	t.Cleanup(cache.WaitDeferred)
	return cache, parent
}

func waitGets(t *testing.T, p *gatedParent, n int64) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); p.gets.Load() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d parent reads, want %d", p.gets.Load(), n)
		}
	}
}

func TestSharedFetchBurst(t *testing.T) {
	plain := context.Background()
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		key      string
		missing  bool
		fail     int64
		wantGets int64
		wantErrs int64
	}{
		{name: "durable readers share one download", ctx: plain, key: sharedTestKey, wantGets: 1},
		{name: "restores share one download", ctx: WithDeferredCacheDurability(plain), key: sharedTestKey, wantGets: 1},
		{name: "a missing object is asked for once", ctx: plain, key: sharedTestKey, missing: true, wantGets: 1, wantErrs: 13},
		{name: "a failed download fails only its caller", ctx: plain, key: sharedTestKey, fail: 1, wantGets: 13, wantErrs: 1},
		{name: "a mutable key is read by each caller", ctx: plain, key: "base/digest", wantGets: 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache, parent := gatedCache(t)
			want := bytes.Repeat([]byte("page"), 4096)
			if !tc.missing {
				if err := parent.Put(plain, tc.key, bytes.NewReader(want)); err != nil {
					t.Fatal(err)
				}
			}
			parent.fail.Store(tc.fail)
			var wg sync.WaitGroup
			var errs atomic.Int64
			for range 13 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					rc, err := cache.Get(tc.ctx, tc.key)
					if err != nil {
						errs.Add(1)
						if tc.missing && !errors.Is(err, ErrNotFound) {
							t.Errorf("error %v, want not found", err)
						}
						return
					}
					defer func() { _ = rc.Close() }()
					if got, err := io.ReadAll(rc); err != nil || !bytes.Equal(got, want) {
						t.Errorf("read %d bytes, err %v", len(got), err)
					}
				}()
			}
			waitGets(t, parent, 1)
			time.Sleep(50 * time.Millisecond) // let the others join.
			close(parent.gate)
			wg.Wait()
			if got := parent.gets.Load(); got != tc.wantGets {
				t.Errorf("%d parent reads, want %d", got, tc.wantGets)
			}
			if got := errs.Load(); got != tc.wantErrs {
				t.Errorf("%d callers failed, want %d", got, tc.wantErrs)
			}
			if len(cache.sharedFetches) != 0 {
				t.Errorf("%d downloads left registered", len(cache.sharedFetches))
			}
		})
	}
}

// A caller that gives up hands the download to one that still waits.
func TestSharedFetchLeaderGivesUp(t *testing.T) {
	cache, parent := gatedCache(t)
	if err := parent.Put(context.Background(), sharedTestKey, bytes.NewReader([]byte("mem"))); err != nil {
		t.Fatal(err)
	}
	leaderCtx, cancel := context.WithCancel(context.Background())
	leader, follower := make(chan error, 1), make(chan error, 1)
	get := func(ctx context.Context, done chan error) {
		rc, err := cache.Get(ctx, sharedTestKey)
		if err == nil {
			err = rc.Close()
		}
		done <- err
	}
	go get(leaderCtx, leader)
	waitGets(t, parent, 1)
	go get(context.Background(), follower)
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-leader; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader: %v", err)
	}
	waitGets(t, parent, 2)
	close(parent.gate)
	if err := <-follower; err != nil {
		t.Fatalf("follower: %v", err)
	}
}

// Past the budget by per-file sizes, a pass reads every file's extents. Reads
// and installs go on meanwhile, and what they used stays cached.
func TestBudgetPassDoesNotBlockTheCache(t *testing.T) {
	ctx := context.Background()
	const size = 64 << 10
	cache, _ := budgetScanCache(t, 1<<30)
	put := func(key string) {
		t.Helper()
		if err := cache.Put(ctx, key, bytes.NewReader(make([]byte, size))); err != nil {
			t.Fatal(err)
		}
	}
	keys := []string{"old", "used", "new"}
	for i, key := range keys {
		put(key)
		path, _ := cache.cacheFileFor(key)
		stamp := time.Unix(1_700_000_000+int64(i), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	scanning, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	fakeExtents(t, func(string) ([]physicalExtent, error) {
		once.Do(func() { close(scanning); <-release })
		return nil, errExtentsUnsupported
	})
	// Room for one entry of the four, with a low disk so little below its
	// floor that an install leaves it to a background pass.
	low := cache.maxBytes/cacheBudgetOverrunDiv - 1
	cache.minFreeBytes = 100 << 30
	cache.diskSpace = func(string) (int64, int64, error) { return 100<<30 - min(low, 2*size), 1 << 40, nil }

	installed := make(chan struct{})
	go func() { defer close(installed); put("trigger") }()
	<-scanning
	read := make(chan error, 1)
	go func() {
		rc, err := cache.Get(ctx, "old")
		if err == nil {
			err = rc.Close()
		}
		read <- err
	}()
	for name, done := range map[string]func() bool{
		"install": func() bool { <-installed; return true },
		"read":    func() bool { return <-read == nil },
	} {
		ok := make(chan bool, 1)
		go func() { ok <- done() }()
		select {
		case fine := <-ok:
			if !fine {
				t.Errorf("%s failed", name)
			}
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatalf("%s waited for the scan", name)
		}
	}
	// The read's touch is queued; the pass must see it.
	path, _ := cache.cacheFileFor("old")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(time.Unix(1_750_000_000, 0)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the read did not refresh its entry")
		}
	}
	close(release)
	cache.WaitDeferred()
	for key, want := range map[string]bool{"old": true, "used": false, "new": false, "trigger": true} {
		path, _ := cache.cacheFileFor(key)
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s cached = %v, want %v", key, err == nil, want)
		}
	}
}
