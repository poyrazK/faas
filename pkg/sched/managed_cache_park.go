package sched

// Managed caches keep their memory across park (ADR-20261116192126).
//
// Every other app's snapshot is reusable deployment cache: park reuses a
// healthy init capture, or retires a VM that served requests and asks for a
// clean recapture (ADR-20261115113000), so no request state reaches a later
// wake. A managed Valkey cache is the opposite case: its memory IS the
// customer's data, and a wake that restores the deployment's clean init
// capture hands back an empty cache. Native run redis-20261118T060901 showed
// exactly that: SET, park, wake from the primed init capture, GET nil.
//
// So a cache's park always captures the running VM. imaged publishes that
// capture in place of the deployment's live row (isManagedCacheDeployment),
// and the next wake restores it. Nothing here applies to any other app.

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// isManagedCacheHandoff reports whether deploymentID is a managed cache's
// resize/upgrade handoff deployment. Its prime VM holds the data it copied
// from the running cache, and its prime capture is the only way that data
// reaches a later wake: a cold boot of a handoff deployment runs the copy
// again, from the cache's own address, which after cutover is itself, so it
// never opens 6379 (native soak redissoak-20261121T120457). Such a prime
// must not go live without its snapshot; failing it aborts the rollout and
// the running VM keeps serving with its data (ADR-20261116192126: a failed
// handoff keeps the old VM). A lookup error keeps the ordinary rule.
func (e *Engine) isManagedCacheHandoff(ctx context.Context, deploymentID string) bool {
	if deploymentID == "" {
		return false
	}
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return false
	}
	return runsManagedValkey(dep) && api.IsManagedValkeyHandoffCommand(dep.OverrideEntrypoint)
}

// retireRestoredCacheCapture retires every live capture of a managed cache's
// deployment once a VM of it is RUNNING (ADR-20261116192126 amendment 7).
// From then on that VM holds the cache's data and every capture is an older
// copy of it. Kept live, a crash of the VM or a loss of its node would
// restore that copy on the next wake: writes since gone, keys deleted since
// back. Retired, the next wake cold-boots an empty cache, which is what a
// cache-only product promises, and the next park captures the VM again.
//
// It holds however the VM booted. A restored VM makes its capture stale. A
// cold-booted one (no capture for this node's CPU, or a restore that fell
// back, including the node-local fallback that keeps its capture for other
// nodes) serves empty, so a capture another CPU platform keeps
// (ADR-20261024225612 amendment 1) is older still. A restore from a lineage
// parent's capture is no row of the cache's own and is left alone.
//
// The retire runs after the wake answers, off the app lock, so it adds no
// wake latency. It retires only captures created before the VM ran: a park
// that captures meanwhile publishes a newer one, which stays. Retiring is
// best-effort: a failure leaves the rollback for this one wake, never a lost
// running cache.
func (e *Engine) retireRestoredCacheCapture(ctx context.Context, in bootInput) {
	if !in.managedCache || in.branchCapture {
		return
	}
	runningAt := time.Now()
	e.cacheRetires.Add(1)
	go func() {
		defer e.cacheRetires.Done()
		retireCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		e.retireCacheCapturesBefore(retireCtx, in, runningAt)
	}()
}

func (e *Engine) retireCacheCapturesBefore(ctx context.Context, in bootInput, runningAt time.Time) {
	for _, tier := range []string{state.SnapshotTierInit, state.SnapshotTierWarm} {
		rows, err := state.LiveSnapshotsForTier(ctx, e.store, in.depID, tier)
		if err != nil {
			e.log.Warn("sched: list a running managed cache's captures", "app", in.appID, "deployment", in.depID, "err", err)
			continue
		}
		for _, row := range rows {
			if row.CreatedAt.After(runningAt) {
				continue // a park's capture of this VM, published since
			}
			if err := e.store.MarkSnapshotStale(ctx, row.ID); err != nil {
				e.log.Warn("sched: retire a running managed cache's capture", "app", in.appID, "snapshot", row.ID, "err", err)
				continue
			}
			e.log.Info("sched: retired an older capture of a running managed cache", "app", in.appID, "snapshot", row.ID,
				"restored_from", in.haveSnap && row.ID == in.snapID)
		}
	}
}

// WaitCacheCaptureRetires blocks until every capture retire started so far
// has finished. Tests use it to observe settled state.
func (e *Engine) WaitCacheCaptureRetires() { e.cacheRetires.Wait() }

// keepsMemoryAtPark reports whether app is a managed cache, whose park must
// capture its memory instead of reusing or discarding it. A lookup error
// other than not-found keeps the cache rule: capturing an ordinary app once
// is cheaper than losing a cache's data.
func (e *Engine) keepsMemoryAtPark(ctx context.Context, appID string) bool {
	store, ok := e.store.(state.ManagedValkeyStore)
	if !ok || appID == "" {
		return false
	}
	_, err := store.GetManagedValkeyCache(ctx, appID)
	if errors.Is(err, state.ErrNotFound) {
		return false
	}
	if err != nil {
		e.log.Warn("sched: managed cache lookup failed; capturing at park", "app", appID, "err", err)
	}
	return true
}
