package imaged

import (
	"sync"
	"time"
)

// securityScanFreeRetries is how many sweeps in a row retry a live rescan that
// could not run before the retries back off. Six sweeps span the renew margin,
// so an enforce app whose evidence is about to expire keeps every retry it had
// before its lease decides.
const securityScanFreeRetries = 6

// rescanBackoff spaces out the retries of live rescans that keep failing to
// run. A deployment Grype cannot scan stayed due and ran a full scan on every
// sweep, 144 a day for each one; after the free retries the gap doubles from
// the sweep cadence up to securityScanMaxRetrySweeps of it (an hour, about 24
// scans a day),
// so a deployment is rescanned within the hour once Grype works again. It is kept in memory: a restart
// retries everything once, which is what a new binary should do.
type rescanBackoff struct {
	mu      sync.Mutex
	entries map[string]rescanFailures
}

type rescanFailures struct {
	count int
	next  time.Time
}

// securityScanMaxRetrySweeps caps a backed-off retry, in sweeps.
const securityScanMaxRetrySweeps = 6

// rescanRetryDelay is how long a deployment waits after its failures-th
// consecutive rescan that could not run.
func rescanRetryDelay(failures int, every time.Duration) time.Duration {
	if failures <= securityScanFreeRetries {
		return 0
	}
	sweep := securityScanCheckEvery(every)
	longest := min(securityScanMaxRetrySweeps*sweep, every)
	delay := sweep
	for i := securityScanFreeRetries; i < failures && delay < longest; i++ {
		delay *= 2
	}
	return min(delay, longest)
}

// waiting reports whether the deployment's next retry is still ahead of now.
func (b *rescanBackoff) waiting(deploymentID string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[deploymentID]
	return ok && now.Before(entry.next)
}

// record notes the outcome of one rescan: a scan that ran clears the
// deployment, one that could not run pushes its next retry out.
func (b *rescanBackoff) record(deploymentID string, ran bool, now time.Time, every time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ran {
		delete(b.entries, deploymentID)
		return
	}
	if b.entries == nil {
		b.entries = map[string]rescanFailures{}
	}
	entry := b.entries[deploymentID]
	entry.count++
	entry.next = now.Add(rescanRetryDelay(entry.count, every))
	b.entries[deploymentID] = entry
}

// keep drops every deployment that is not in live, so a retired deployment
// does not stay in the map.
func (b *rescanBackoff) keep(live map[string]struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.entries {
		if _, ok := live[id]; !ok {
			delete(b.entries, id)
		}
	}
}
