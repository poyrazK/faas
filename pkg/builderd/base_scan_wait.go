package builderd

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/state"
)

// buildBaseScanRetryDelay is a variable so tests need not wait.
var buildBaseScanRetryDelay = api.BuildBaseScanRetryDelay

// buildBaseScanWaitLine tells the customer once why the build has not started.
const buildBaseScanWaitLine = "Gregale is updating its builder and checking the new version for vulnerabilities. This build starts when the check finishes; you don't need to redeploy.\n"

// builderBaseAwaitsScan reports whether vmmd refused a builder VM because the
// builder base's scan record is imaged's fail-closed placeholder. imaged
// writes it right before it replaces the base and keeps it until the new
// bytes are scanned, so the refusal comes before any VM starts and usually
// clears by itself. A finished scan with a fixable CRITICAL carries another
// title and fails the build as before.
func builderBaseAwaitsScan(err error) bool {
	if err == nil {
		return false
	}
	problem, ok := grpcerr.FromStatus(err)
	return ok && problem.Code == api.CodeScanCritical && problem.Title == api.ScanCriticalTitleScanUnavailable
}

// requeueForBaseScan returns a build to the queue while the builder base has
// no finished scan. The rc.420 rollout replaced the builder base on bhs-3 and
// failed two customer builds as build_infrastructure_failed in the 5 minutes
// before its scan was recorded (2026-12-23).
//
// The gate stays closed: nothing boots until vmmd accepts the base. Once
// vmmd first refused the build BuildBaseScanMaxWait ago it is not requeued
// again and fails as before, so a scan that really failed cannot hold a
// deployment in "building". The window is per builderd process, like
// vmmInterruptions. It reports whether the claim is back in the queue, or no
// longer this worker's to fail.
func (b *Builderd) requeueForBaseScan(ctx context.Context, claim state.Build, cause error) bool {
	now := time.Now()
	first := b.baseScanWaits.firstAt(claim.ID, now)
	if since := now.Sub(first); since >= api.BuildBaseScanMaxWait {
		b.baseScanWaits.forget(claim.ID)
		b.log.Warn("builderd: the builder base has no finished scan within the wait bound; failing the build",
			"build", claim.ID, "deployment", claim.DeploymentID, "since_first_refusal", since.Round(time.Second), "err", cause)
		return false
	}
	b.log.Warn("builderd: the builder base has no finished scan; returning the build to the queue",
		"build", claim.ID, "deployment", claim.DeploymentID, "err", cause)
	if first.Equal(now) {
		b.emitBuildLog(ctx, claim.ID, buildBaseScanWaitLine)
	}
	timer := time.NewTimer(buildBaseScanRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		// The worker's cancellation path requeues the claim.
		return true
	case <-timer.C:
	}
	if err := b.requeueClaim(ctx, claim, requeueBaseScan); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// A cancellation or a newer claim owns the row now.
			return true
		}
		b.log.Warn("builderd: requeue build while the builder base is scanned", "build", claim.ID, "err", err)
		return false
	}
	return true
}
