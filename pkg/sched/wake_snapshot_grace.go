package sched

// Snapshot grace for the platform wake SLO. When a deployment's snapshot on a
// node stops being usable (a release changed its backing, a restore failed, a
// cache eviction, a park that queued a clean recapture), its wakes cold-boot
// until the platform makes the snapshot again. The first
// api.PlatformWakeSnapshotGrace of that stretch is the platform remaking its
// cache, not a regression: the wake response carries snapshot_grace and the
// gateway keeps the wake out of gateway_platform_wake_latency_seconds. A cold
// boot after the grace counts, so a snapshot that never comes back shows.
//
// The stretch is in memory and per scheduler, keyed by deployment and node:
// the owning scheduler serves every wake of an app. It ends when a wake
// restores or the refresher captures the snapshot again, or after
// snapshotGraceStretchGap without a cold boot. A restart forgets it, so the
// next cold boot opens a new grace; one minute per restart at most.

import (
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// snapshotGraceStretchGap ends a stretch that saw no cold boot for this
	// long, for a snapshot made again by a path that does not end it (a park
	// that captures with snapshot_clean_recapture off).
	snapshotGraceStretchGap = time.Hour
	// snapshotGraceMaxTracked bounds the stretches kept. Past it, ended
	// stretches are dropped when a new one opens.
	snapshotGraceMaxTracked = 4096
)

// snapshotGraceTracker remembers when each deployment's wakes on a node
// started cold-booting for want of a usable snapshot.
type snapshotGraceTracker struct {
	mu        sync.Mutex
	stretches map[string]snapshotGraceStretch
}

// snapshotGraceStretch is one run of cold boots awaiting a snapshot: when
// the first one happened and when the latest did.
type snapshotGraceStretch struct{ since, last time.Time }

func snapshotGraceKey(deploymentID, nodeID string) string { return deploymentID + "\x00" + nodeID }

// coldBootAwaitsSnapshot reports whether a wake cold-booted because its
// snapshot was missing or unusable, which the platform repairs by capturing
// it again. A cold boot the app's own configuration requires (a worker or
// job mode, an ephemeral secret, a secret policy) never gets a snapshot, and
// a failed snapshot lookup is a platform fault: neither earns the grace.
func coldBootAwaitsSnapshot(coldReason string, out *WakeOutcome) bool {
	if out == nil || out.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		return false
	}
	if out.RequestedMethod == vmmdpb.WakeMethod_WAKE_RESTORE {
		// vmmd could not restore the snapshot it was given and fell back
		// (ADR-005); schedd retires that snapshot.
		return true
	}
	switch coldReason {
	case ColdReasonNoSnapshot, ColdReasonSnapshotsStale, ColdReasonStale,
		ColdReasonFCVersion, ColdReasonBaseImage, ColdReasonNoDrive,
		ColdReasonRAM, ColdReasonCPUIncompatible:
		return true
	default:
		return false
	}
}

// observe records one wake of deploymentID on nodeID and reports whether it
// is inside the grace. A restore ends the stretch; a cold boot awaiting its
// snapshot opens one, or is inside the grace while the stretch is younger
// than api.PlatformWakeSnapshotGrace. Other cold boots leave it alone.
func (t *snapshotGraceTracker) observe(deploymentID, nodeID string, awaitsSnapshot, restored bool, now time.Time) bool {
	if deploymentID == "" || nodeID == "" || (!awaitsSnapshot && !restored) {
		return false
	}
	if restored {
		t.end(deploymentID, nodeID)
		return false
	}
	key := snapshotGraceKey(deploymentID, nodeID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.stretches[key]
	if ok && now.Sub(st.last) <= snapshotGraceStretchGap {
		st.last = now
		t.stretches[key] = st
		return now.Sub(st.since) < api.PlatformWakeSnapshotGrace
	}
	if t.stretches == nil {
		t.stretches = map[string]snapshotGraceStretch{}
	}
	if len(t.stretches) >= snapshotGraceMaxTracked {
		for k, old := range t.stretches {
			if now.Sub(old.last) > snapshotGraceStretchGap {
				delete(t.stretches, k)
			}
		}
	}
	t.stretches[key] = snapshotGraceStretch{since: now, last: now}
	return true
}

// end closes deploymentID's stretch on nodeID: a wake restored there, or the
// refresher captured the snapshot again.
func (t *snapshotGraceTracker) end(deploymentID, nodeID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.stretches, snapshotGraceKey(deploymentID, nodeID))
}
