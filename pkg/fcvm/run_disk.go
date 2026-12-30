package fcvm

import "sync"

// runDiskReservations counts the disk promised to code runs (ADR-171
// amendment 15). Their drives are sparse, so the free space a new drive is
// checked against does not show what live Runs may still write; many Runs
// admitted together could then fill the node. A Run counts at its full size
// until it ends, also for what it has already written.
type runDiskReservations struct {
	mu   sync.Mutex
	runs map[string]*runDisk
}

type runDisk struct {
	bytes int64
	// waking keeps the reservation while the Run's VM is not live yet.
	waking bool
}

// reserve counts bytes for instance from now on. The returned func ends the
// wake: from then on the reservation lasts as long as the instance is live.
func (r *runDiskReservations) reserve(instance string, bytes int64) func() {
	if bytes <= 0 {
		return func() {}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[string]*runDisk{}
	}
	disk := &runDisk{bytes: bytes, waking: true}
	r.runs[instance] = disk
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		disk.waking = false
	}
}

// total drops the Runs that ended and sums the rest.
func (r *runDiskReservations) total(live func(string) bool) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var sum int64
	for instance, disk := range r.runs {
		if !disk.waking && !live(instance) {
			delete(r.runs, instance)
			continue
		}
		sum += disk.bytes
	}
	return sum
}

// reservedRunDisk is the disk promised to code runs on this node.
func (m *Manager) reservedRunDisk() int64 {
	return m.runDisks.total(func(instance string) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.live[instance] != nil
	})
}

// countRunDisk makes the free-disk floor keep room for live code runs.
func (v *JailerVMM) countRunDisk(reserved func() int64) { v.sandboxMinFreeDisk.reserved = reserved }
