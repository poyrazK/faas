package storage

import "time"

// DeltaObserver hears about delta uploads and rebuilds (drive deltas,
// ADR-20261115213230; pause capture memory deltas, ADR-20261122132055 memory
// delta amendment). pkg/storage has no Prometheus dependency: the daemon
// that owns the cache turns these into metrics. Either func may be nil.
type DeltaObserver struct {
	// CaptureUpload is called once per pause capture memory upload to the
	// parent: sent is the bytes uploaded, delta whether they were a delta.
	CaptureUpload func(sent int64, delta bool)
	// Rebuild is called once per delta a fetch rebuilt (kind "mem" or
	// "drive"), with the time it took, bases fetched included, and whether
	// it failed.
	Rebuild func(kind string, took time.Duration, failed bool)
}

// SetDeltaObserver wires o; the zero DeltaObserver turns it off.
func (c *LocalCacheBackend) SetDeltaObserver(o DeltaObserver) {
	c.deltaObserver.Store(&o)
}

func (c *LocalCacheBackend) observeCaptureUpload(key string, sent int64, delta bool) {
	if o := c.deltaObserver.Load(); o != nil && o.CaptureUpload != nil && isMemDeltaKey(key) {
		o.CaptureUpload(sent, delta)
	}
}

func (c *LocalCacheBackend) observeRebuild(key string, took time.Duration, failed bool) {
	o := c.deltaObserver.Load()
	if o == nil || o.Rebuild == nil {
		return
	}
	kind := "drive"
	if isMemDeltaKey(key) {
		kind = "mem"
	}
	o.Rebuild(kind, took, failed)
}
