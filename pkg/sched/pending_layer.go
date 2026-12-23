package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// pendingLayerPoll is how often a boot waiting for a developer layer's upload
// checks for it.
var pendingLayerPoll = 250 * time.Millisecond

// deploymentLayerUpload reads the deployment's pending-layer record
// (ADR-20261204195146). ok is false when the shared store holds the layer, or
// the store keeps no records.
func (e *Engine) deploymentLayerUpload(ctx context.Context, deploymentID string) (state.DeploymentLayerUpload, bool, error) {
	uploads, isUploads := e.store.(state.DeploymentLayerUploadStore)
	if !isUploads || deploymentID == "" {
		return state.DeploymentLayerUpload{}, false, nil
	}
	rec, err := uploads.DeploymentLayerUpload(ctx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return state.DeploymentLayerUpload{}, false, nil
	}
	if err != nil {
		return state.DeploymentLayerUpload{}, false, fmt.Errorf("sched: pending layer: %w", err)
	}
	return rec, true, nil
}

// withPendingLayerPlacement pins r to the node whose cache holds the only copy
// of the deployment's layer while its upload runs. When this scheduler's node
// is not that node, it cannot verify the layer from its own storage, so the
// boot waits for the upload and places as usual. A lost layer refuses the
// boot. Only a developer environment's deployment can have a pending layer,
// so no other boot reads the record.
func (e *Engine) withPendingLayerPlacement(ctx context.Context, r Request, app state.App, dep state.Deployment) (Request, error) {
	return e.pendingLayerPlacement(ctx, r, app, dep, true)
}

// pinPendingLayer is withPendingLayerPlacement for best-effort boots (warm
// fills, snapshot refreshes, app tasks): it never waits, and refuses with a
// retryable capacity problem where the other would wait.
func (e *Engine) pinPendingLayer(ctx context.Context, r Request, app state.App, dep state.Deployment) (Request, error) {
	return e.pendingLayerPlacement(ctx, r, app, dep, false)
}

func (e *Engine) pendingLayerPlacement(ctx context.Context, r Request, app state.App, dep state.Deployment, wait bool) (Request, error) {
	if !state.DeveloperPrimeEligible(app, dep) {
		return r, nil
	}
	deploymentID := dep.ID
	rec, ok, err := e.deploymentLayerUpload(ctx, deploymentID)
	if err != nil || !ok {
		return r, err
	}
	if rec.State == state.DeploymentLayerLost {
		return r, layerLostProblem(deploymentID)
	}
	if own := e.claimNodeID(); own != "" && rec.NodeID != own {
		if !wait {
			return r, layerUploadingProblem()
		}
		return r, e.awaitLayerUpload(ctx, deploymentID)
	}
	r.PendingLayerNodeID = rec.NodeID
	return r, nil
}

// retryPendingLayerPlacement reports whether a placement refused for capacity
// while pinned to a pending layer's node should be retried unpinned: it waits
// for the upload and clears the pin. A placement that was not pinned, or not
// refused for capacity, is left as it is.
func (e *Engine) retryPendingLayerPlacement(ctx context.Context, r *Request, deploymentID string, placeErr error) (bool, error) {
	if placeErr == nil || r.PendingLayerNodeID == "" || !isCapacityProblem(placeErr) {
		return false, nil
	}
	if err := e.awaitLayerUpload(ctx, deploymentID); err != nil {
		return false, err
	}
	e.log.Info("placement: developer layer uploaded while its node was full; placing anywhere",
		"deployment_id", deploymentID, "node_id", r.PendingLayerNodeID)
	r.PendingLayerNodeID = ""
	return true, nil
}

// awaitLayerUpload waits up to api.DevLayerUploadWait for the shared store to
// hold the deployment's layer. Its callers hold the app lock, so the bound is
// kept under the gateway's wake queue timeout.
func (e *Engine) awaitLayerUpload(ctx context.Context, deploymentID string) error {
	waitCtx, cancel := context.WithTimeout(ctx, api.DevLayerUploadWait)
	defer cancel()
	ticker := time.NewTicker(pendingLayerPoll)
	defer ticker.Stop()
	for {
		rec, ok, err := e.deploymentLayerUpload(waitCtx, deploymentID)
		switch {
		case err != nil && waitCtx.Err() == nil:
			return err
		case err == nil && !ok:
			return nil
		case err == nil && rec.State == state.DeploymentLayerLost:
			return layerLostProblem(deploymentID)
		}
		select {
		case <-waitCtx.Done():
			if ctx.Err() != nil {
				return fmt.Errorf("sched: wait for layer upload of %s: %w", deploymentID, ctx.Err())
			}
			return layerUploadingProblem()
		case <-ticker.C:
		}
	}
}

func layerUploadingProblem() *api.Problem {
	return api.NewProblem(503, api.CodeCapacity,
		"app layer is still uploading",
		"The deployment's app layer is still uploading to shared storage; retry shortly.").
		WithHeader("Retry-After", "5")
}

func layerLostProblem(deploymentID string) *api.Problem {
	return api.NewProblem(409, api.CodeLayerLost,
		"app layer lost before upload",
		fmt.Sprintf("Deployment %s's app layer was lost before it reached shared storage, so it cannot start. Sync again to build a new deployment.", deploymentID))
}
