package imaged

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// errManagedValkeyImage refuses any image but the platform Valkey images
// (api.ManagedValkeyImages()) on a managed cache app (ADR-20261116192126).
var errManagedValkeyImage = errors.New("a Redis-compatible cache runs only the platform Valkey images")

// managedValkeyImageCheck fails a deployment of a managed cache app whose
// image is not one of api.ManagedValkeyImages(). Apps that are not caches, and stores
// without the managed-cache surface, pass.
func (h *Handler) managedValkeyImageCheck(ctx context.Context, app state.App, ref string) error {
	store, ok := h.store.(state.ManagedValkeyStore)
	if !ok {
		return nil
	}
	_, err := store.GetManagedValkeyCache(ctx, app.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("imaged: look up managed cache for app %s: %w", app.ID, err)
	case !api.IsManagedValkeyImage(ref):
		return fmt.Errorf("%w: got %s; resize or recreate the cache with `gregale redis` instead of deploying to it", errManagedValkeyImage, ref)
	}
	return nil
}

// isManagedCacheDeployment reports whether deploymentID belongs to a managed
// cache. A cache's park captures its memory, and that capture must replace
// the deployment's live row: keeping the older row, as for every other app,
// would wake the cache with old or no data (ADR-20261116192126).
func (h *Handler) isManagedCacheDeployment(ctx context.Context, deploymentID string) bool {
	store, ok := h.store.(state.ManagedValkeyStore)
	if !ok {
		return false
	}
	dep, err := h.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return false
	}
	_, err = store.GetManagedValkeyCache(ctx, dep.AppID)
	return err == nil
}

// retireOtherManagedCacheCaptures retires every live capture of a managed
// cache's deployment except the one just published (ADR-20261116192126
// amendment 7). Live rows are kept per CPU platform and per tier, so an older
// capture from another platform would otherwise outlive this one, and a wake
// on that platform would bring back keys deleted since. A failed retire is
// logged: the newest capture is already live.
func (h *Handler) retireOtherManagedCacheCaptures(ctx context.Context, kept state.Snapshot) {
	for _, tier := range []string{state.SnapshotTierInit, state.SnapshotTierWarm} {
		rows, err := state.LiveSnapshotsForTier(ctx, h.store, kept.DeploymentID, tier)
		if err != nil {
			h.log.Warn("imaged: list managed cache captures", "deployment", kept.DeploymentID, "tier", tier, "err", err)
			continue
		}
		for _, row := range rows {
			if row.ID == kept.ID {
				continue
			}
			if err := h.store.MarkSnapshotStale(ctx, row.ID); err != nil {
				h.log.Warn("imaged: retire older managed cache capture", "deployment", kept.DeploymentID, "snapshot", row.ID, "err", err)
				continue
			}
			h.log.Info("imaged: retired an older managed cache capture", "deployment", kept.DeploymentID,
				"snapshot", row.ID, "platform", row.CPUPlatform(), "kept", kept.ID)
		}
	}
}

// publishManagedCacheCapture settles a managed cache's live captures once
// published, its newest, is live (ADR-20261116192126 amendment 7). A live VM
// of the deployment other than the capture's source means the capture
// published late, after that newer VM began: the VM holds newer data, so the
// capture itself is retired. Otherwise every other capture is retired. A
// capture with no source instance cannot be compared and keeps the
// newest-wins rule.
func (h *Handler) publishManagedCacheCapture(ctx context.Context, published state.Snapshot, sourceInstanceID string) {
	if sourceInstanceID != "" && h.newerManagedCacheVM(ctx, published.DeploymentID, sourceInstanceID) {
		if err := h.store.MarkSnapshotStale(ctx, published.ID); err != nil {
			h.log.Warn("imaged: retire a superseded managed cache capture", "deployment", published.DeploymentID, "snapshot", published.ID, "err", err)
			return
		}
		h.log.Info("imaged: retired a managed cache capture a newer VM superseded", "deployment", published.DeploymentID,
			"snapshot", published.ID, "source_instance", sourceInstanceID)
		return
	}
	h.retireOtherManagedCacheCaptures(ctx, published)
}

// newerManagedCacheVM reports whether a live instance of deploymentID other
// than the capture's source exists. A lookup error reports none, keeping the
// newest-wins rule.
func (h *Handler) newerManagedCacheVM(ctx context.Context, deploymentID, sourceInstanceID string) bool {
	dep, err := h.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return false
	}
	instances, err := state.ListLiveInstancesForApp(ctx, h.store, dep.AppID)
	if err != nil {
		h.log.Warn("imaged: list a managed cache's instances", "deployment", deploymentID, "err", err)
		return false
	}
	for _, ins := range instances {
		if ins.DeploymentID == deploymentID && ins.ID != sourceInstanceID && state.IsLive(ins.State) {
			return true
		}
	}
	return false
}
