package storage

import (
	"os"
	"time"
)

const (
	// cacheBudgetScanMaxAge is how long one full walk of the cache stands in
	// for the next ones. Other processes write to the same cache (vmmd,
	// imaged, schedd and builderd on a compute node), and this process does
	// not see their writes until it walks again.
	cacheBudgetScanMaxAge = time.Minute
	// cacheBudgetScanHeadroomDiv keeps a tenth of the budget between the
	// remembered total and the budget, for what those other processes wrote
	// since the walk.
	cacheBudgetScanHeadroomDiv = 10
)

// cacheBudgetScan is the result of the last full walk that found the cache
// inside its budget, plus what this process installed since.
type cacheBudgetScan struct {
	at        time.Time
	allocated int64
	added     int64
	// clock replaces time.Now in tests.
	clock func() time.Time
}

func (s *cacheBudgetScan) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

// budgetScanCoversLocked reports whether installing key can skip the walk.
// enforceBudgetLocked walked the whole cache on every install: four or more
// syscalls per entry, under c.mu. On a production compute node (19,500
// entries, a disk-sized budget a quarter used, 2026-12-20) that walk was 73%
// of imaged's CPU, spent re-reading two 64-byte base sidecars, and every
// cache fill in vmmd paid it too. A walk that found the cache well inside its
// budget now covers the installs of the next minute: each adds its own size
// to the remembered total, and the walk runs again once that total is within
// a tenth of the budget, the scan is a minute old, or the disk is low. The
// free-space floor is still checked on every install (one statfs). Caller
// holds c.mu.
func (c *LocalCacheBackend) budgetScanCoversLocked(key string) bool {
	s := &c.budgetScan
	if key == "" || s.at.IsZero() || s.now().Sub(s.at) > cacheBudgetScanMaxAge {
		return false
	}
	path, _ := c.cacheFileFor(key)
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	s.added += cacheDiskUsage(info)
	if s.allocated+s.added > c.maxBytes-c.maxBytes/cacheBudgetScanHeadroomDiv {
		return false
	}
	return !c.diskLowLocked()
}

// noteBudgetScanLocked records a walk that found the cache inside its budget.
// Caller holds c.mu.
func (c *LocalCacheBackend) noteBudgetScanLocked(allocated int64) {
	c.budgetScan.at = c.budgetScan.now()
	c.budgetScan.allocated = allocated
	c.budgetScan.added = 0
}

// forgetBudgetScanLocked makes the next install walk the cache. Caller holds
// c.mu.
func (c *LocalCacheBackend) forgetBudgetScanLocked() {
	c.budgetScan.at = time.Time{}
}
