package storage

import (
	"log/slog"
	"os"
	"time"
)

// Installs and the byte budget.
//
// Every install used to walk the whole cache under c.mu, which every open of
// a cached file needs. A remembered walk covered the installs of the next
// minute, but not within a tenth of the budget: there each install walked
// again, and read every file's extents once per-file sizes passed the budget.
// With both production nodes past that point (713 and 706 of 760 GiB,
// 2026-12-31), one 200-byte sidecar held the lock for about a second and a
// burst of sandbox starts queued behind it for up to 14 s.
//
// An install now only adds its size to the remembered total. When that is
// old, or the cache is a little over a limit, one background pass walks
// without the lock and takes it just to evict. An install blocks for a pass
// only before the first walk, or once a limit is overrun by more than
// 1/cacheBudgetOverrunDiv of the budget.

const (
	// cacheBudgetScanMaxAge is how long one full walk of the cache stands in
	// for the next ones. Other processes write to the same cache (vmmd,
	// imaged, schedd and builderd on a compute node), and this process does
	// not see their writes until it walks again.
	cacheBudgetScanMaxAge = time.Minute
	// cacheBudgetOverrunDiv bounds what background passes may lag behind.
	cacheBudgetOverrunDiv = 100
)

// cacheBudgetScan is the result of the last full walk, after its evictions,
// plus what this process installed since.
type cacheBudgetScan struct {
	at        time.Time
	allocated int64
	added     int64
	// running is set while a background pass is in flight.
	running bool
	// clock replaces time.Now in tests.
	clock func() time.Time
}

func (s *cacheBudgetScan) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// budgetInstallLocked holds the budget after installing key. Caller holds
// c.mu.
func (c *LocalCacheBackend) budgetInstallLocked(key string) {
	s := &c.budgetScan
	path, _ := c.cacheFileFor(key)
	if info, err := os.Stat(path); err == nil {
		s.added += cacheDiskUsage(info)
	}
	if c.budgetScanCoversLocked() {
		return
	}
	overrun := c.maxBytes / cacheBudgetOverrunDiv
	if s.at.IsZero() || s.allocated+s.added > c.maxBytes+overrun || c.diskShortfallLocked() > overrun {
		_ = c.enforceBudgetLocked(key)
		return
	}
	if s.running {
		return
	}
	s.running = true
	at, added := s.now(), s.added
	c.publishes.Add(1)
	go func() {
		defer c.publishes.Done()
		err := c.budgetPass(at, added, key)
		c.mu.Lock()
		s.running = false
		c.mu.Unlock()
		if err != nil {
			slog.Default().Warn("storage cache: budget pass failed", "err", err)
		}
	}()
}

// budgetScanCoversLocked reports whether the last walk still answers for the
// cache: it is recent, what was installed since fits, and the disk is not
// low (one statfs). Caller holds c.mu.
func (c *LocalCacheBackend) budgetScanCoversLocked() bool {
	s := &c.budgetScan
	return !s.at.IsZero() && s.now().Sub(s.at) <= cacheBudgetScanMaxAge &&
		s.allocated+s.added <= c.maxBytes && !c.diskLowLocked()
}

// budgetPass is enforceBudgetLocked with the walk and the extent reads done
// before c.mu is taken. at and added are the time and the remembered installs
// when it began: what is installed while it walks may be missing from the
// walk, so it stays counted on top. Caller does not hold c.mu.
func (c *LocalCacheBackend) budgetPass(at time.Time, added int64, protect string) error {
	entries, err := c.walkCache()
	if err != nil {
		return err
	}
	used := allocatedBytes(entries)
	c.mu.Lock()
	within := used <= c.maxBytes && !c.diskLowLocked()
	if within {
		c.noteBudgetScanLocked(at, used, max(0, c.budgetScan.added-added))
	}
	c.mu.Unlock()
	if within {
		return nil
	}
	footprint := newCacheFootprint(entries)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictLocked(entries, footprint, protect, true)
	c.noteBudgetScanLocked(at, footprint.total(), max(0, c.budgetScan.added-added))
	return nil
}

// noteBudgetScanLocked records a walk made at at. Caller holds c.mu.
func (c *LocalCacheBackend) noteBudgetScanLocked(at time.Time, allocated, added int64) {
	c.budgetScan.at = at
	c.budgetScan.allocated = allocated
	c.budgetScan.added = added
}

// forgetBudgetScanLocked makes the next install walk the cache. Caller holds
// c.mu.
func (c *LocalCacheBackend) forgetBudgetScanLocked() {
	c.budgetScan.at = time.Time{}
}
