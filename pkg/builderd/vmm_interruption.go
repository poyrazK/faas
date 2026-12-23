package builderd

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// buildVMMInterruptionRetryDelay is a variable so tests need not wait.
var buildVMMInterruptionRetryDelay = api.BuildVMMInterruptionRetryDelay

// vmmdWentAway reports whether a builder VM call failed because builderd
// lost vmmd: a stopping vmmd closes the connection with GOAWAY, a crashed
// one resets it, and either surfaces as codes.Unavailable. The builder VM
// stops with vmmd, so the build reported no result of its own.
func vmmdWentAway(err error) bool {
	return err != nil && status.Code(err) == codes.Unavailable
}

// requeueAfterVMMInterruption returns a build whose vmmd went away to the
// queue, the way a builderd restart does (requeueClaimAfterCancellation).
// Before this, a release that restarted vmmd while a build ran failed that
// build as build_infrastructure_failed and mailed the customer a failure the
// platform caused (rc.410 rollout, 2026-12-17).
//
// It waits BuildVMMInterruptionRetryDelay first, so the retry finds vmmd
// back, then stops a builder VM that vmmd kept across its restart before the
// build runs again under the same instance name. Once vmmd first went away
// under the build BuildVMMInterruptionMaxWait ago, the build is not requeued
// again: a vmmd that stays down, or a build that keeps taking vmmd down,
// fails the build as before. Time the build spent queued before that does
// not count. It reports whether the claim is back in the queue, or no longer
// this worker's to fail.
func (b *Builderd) requeueAfterVMMInterruption(ctx context.Context, claim state.Build, stage string, cause error) bool {
	first := b.vmmInterruptions.firstAt(claim.ID, time.Now())
	if since := time.Since(first); since >= api.BuildVMMInterruptionMaxWait {
		b.vmmInterruptions.forget(claim.ID)
		b.log.Warn("builderd: vmmd went away and the build is past its retry bound; failing the build",
			"build", claim.ID, "deployment", claim.DeploymentID, "stage", stage,
			"since_first_interruption", since.Round(time.Second), "err", cause)
		return false
	}
	b.log.Warn("builderd: vmmd went away during the build; returning it to the queue",
		"build", claim.ID, "deployment", claim.DeploymentID, "stage", stage, "err", cause)
	timer := time.NewTimer(buildVMMInterruptionRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		// The worker's cancellation path requeues the claim.
		return true
	case <-timer.C:
	}
	cancelCtx, cancelVM := context.WithTimeout(ctx, activeVMCancelTimeout)
	cancelErr := b.vm.Cancel(cancelCtx, claim.ID)
	cancelVM()
	if cancelErr != nil && status.Code(cancelErr) != codes.NotFound {
		b.log.Warn("builderd: stop the builder VM vmmd lost", "build", claim.ID, "err", cancelErr)
	}
	if err := b.requeueInterruptedClaim(ctx, claim, requeueVMMUnavailable); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// A cancellation or a newer claim owns the row now.
			return true
		}
		b.log.Warn("builderd: requeue build after vmmd went away", "build", claim.ID, "err", err)
		return false
	}
	b.log.Info("builderd: requeued build after vmmd went away", "build", claim.ID, "stage", stage)
	return true
}

// vmmInterruptionTracker remembers when vmmd first went away under each
// build this builderd ran, so the retry bound starts there and not at
// enqueue. It is in memory only: another node's builderd, or this one after a
// restart, starts a new window, and the deployment watchdog's queued-build
// bound (DeploymentQueuedBuildTimeoutSeconds) still ends a build that never
// gets past a vmmd that went away. The zero value is ready to use.
type vmmInterruptionTracker struct {
	mu    sync.Mutex
	first map[string]time.Time
}

// firstAt records that vmmd went away under buildID at now and returns when
// it first did. A build's entry stays until its bound trips; entries older
// than twice the bound belong to builds long finished and are dropped.
func (t *vmmInterruptionTracker) firstAt(buildID string, now time.Time) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	if at, ok := t.first[buildID]; ok {
		return at
	}
	if t.first == nil {
		t.first = make(map[string]time.Time)
	}
	for id, at := range t.first {
		if now.Sub(at) >= 2*api.BuildVMMInterruptionMaxWait {
			delete(t.first, id)
		}
	}
	t.first[buildID] = now
	return now
}

// forget drops buildID's entry once its bound tripped and the build fails.
func (t *vmmInterruptionTracker) forget(buildID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.first, buildID)
}
