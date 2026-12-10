package imaged

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func (h *Handler) deleteLayerArtifact(ctx context.Context, backend storage.StorageBackend, key string) error {
	claim, eligible, err := h.store.ClaimLayerArtifactDeletion(ctx, key)
	if err != nil {
		return fmt.Errorf("claim layer deletion: %w", err)
	}
	if !eligible {
		h.log.Info("imaged: retained referenced layer", "key", key)
		return nil
	}
	if err := backend.Delete(ctx, key); err != nil && !storage.IsNotFound(err) {
		return fmt.Errorf("delete claimed layer: %w", err)
	}
	if err := h.store.CompleteLayerArtifactDeletion(ctx, claim); err != nil {
		return fmt.Errorf("complete layer deletion: %w", err)
	}
	return nil
}

func (h *Handler) deleteDeploymentLayers(ctx context.Context, backend storage.StorageBackend, deployment state.Deployment, appSlug string) error {
	layers, err := h.store.ListDeploymentSidecarLayers(ctx, deployment.ID)
	if err != nil {
		return fmt.Errorf("list deployment layers for deletion: %w", err)
	}
	// The image archive a build kept for the services that read it
	// (ADR-20261209221722) goes with the deployment. Nothing references it
	// once its readers have built, so it skips the layer claim, and a failed
	// delete leaves an orphan rather than holding back the layers.
	if err := backend.Delete(ctx, storagekey.AppBuildImage(appSlug, deployment.ID)); err != nil && !storage.IsNotFound(err) {
		h.log.Warn("imaged: delete kept build image", "deployment", deployment.ID, "err", err)
	}
	keys := map[string]bool{storagekey.AppLayer(appSlug, deployment.ID): true}
	if deployment.RootfsKey != "" {
		keys[deployment.RootfsKey] = true
	}
	for _, layer := range layers {
		keys[layer.StorageKey] = true
	}
	var ordered []string
	for key := range keys {
		if key != "" {
			ordered = append(ordered, key)
		}
	}
	sort.Strings(ordered)
	var failures []error
	for _, key := range ordered {
		if err := h.deleteLayerArtifact(ctx, backend, key); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) retryLayerArtifactDeletions(ctx context.Context) error {
	claims, err := h.store.PendingLayerArtifactDeletions(ctx)
	if err != nil || len(claims) == 0 {
		return err
	}
	backend, err := h.storageFor()
	if err != nil {
		return err
	}
	var failures []error
	for _, claim := range claims {
		if err := h.deleteLayerArtifact(ctx, backend, claim.StorageKey); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// collectReplacedBuiltDeployments deletes the kept image and layers of
// build-only deployments a newer deployment replaced (ADR-20261209221722
// amendment 2). They never snapshot, so the rollback-window GC never reaches
// them. A deployment is retired only once its artifacts are gone, so a failed
// delete is retried on the next tick.
func (h *Handler) collectReplacedBuiltDeployments(ctx context.Context, now time.Time) error {
	st, ok := h.store.(state.BuiltDeploymentStore)
	if !ok {
		return nil
	}
	replaced, err := st.ListReplacedBuiltDeployments(ctx, now.Add(-api.BuildOnlyRetireAfter), api.BuildOnlyRetireBatch)
	if err != nil || len(replaced) == 0 {
		return err
	}
	backend, err := h.storageFor()
	if err != nil {
		return err
	}
	var failures []error
	for _, r := range replaced {
		dep := state.Deployment{ID: r.DeploymentID, RootfsKey: r.RootfsKey}
		if err := h.deleteDeploymentLayers(ctx, backend, dep, r.AppSlug); err != nil {
			failures = append(failures, fmt.Errorf("deployment %s: %w", r.DeploymentID, err))
			continue
		}
		if err := backend.Delete(ctx, storagekey.AppBuildImage(r.AppSlug, r.DeploymentID)); err != nil && !storage.IsNotFound(err) {
			failures = append(failures, fmt.Errorf("deployment %s image: %w", r.DeploymentID, err))
			continue
		}
		if _, err := st.RetireBuiltDeployment(ctx, r.DeploymentID); err != nil {
			failures = append(failures, fmt.Errorf("retire deployment %s: %w", r.DeploymentID, err))
		}
	}
	return errors.Join(failures...)
}
