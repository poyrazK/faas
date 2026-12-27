package sched

import "time"

// SetNow replaces the cache's clock.
func (c *RuntimeSnapshotVerificationCache) SetNow(now func() time.Time) { c.now = now }
