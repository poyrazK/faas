package imaged

// Developer layers handed off before their upload (ADR-20261204195146). When
// dev_layer_upload_async_enabled is on and a developer environment's layer was
// built on its app's owner node, imaged writes the layer to this node's cache
// only (a local-only entry the cache never evicts), records it as pending on
// this node, hands the deployment off, and uploads the layer in the
// background. schedd boots the deployment only on this node until the upload
// completes. A failed upload is retried with backoff; a restarted imaged
// resumes the uploads pending on its node; a layer whose only copy is gone, or
// whose upload gave up, is marked lost and the developer syncs again.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

type devLayerUploader struct {
	// enabled is dev_layer_upload_async_enabled; nil reads as off.
	enabled *atomic.Bool
	mu      sync.Mutex
	running map[string]bool // deployment ids with an upload in flight
	wg      sync.WaitGroup
	// retryMin, retryMax and giveUp override the api defaults in tests.
	retryMin, retryMax, giveUp time.Duration
}

// WithDevLayerUploadAsync wires dev_layer_upload_async_enabled, which the
// runtime-config watcher keeps current. It decides only new hand-offs:
// uploads already pending always finish.
func (h *Handler) WithDevLayerUploadAsync(enabled *atomic.Bool) *Handler {
	h.devLayerUploads.enabled = enabled
	return h
}

func (u *devLayerUploader) on() bool { return u.enabled != nil && u.enabled.Load() }

// devLayerBuildContext returns the context to build dep's layer under and this
// node's compute_nodes.id when the layer may be handed off before its upload,
// or ctx and "" when it is uploaded first as usual.
func (h *Handler) devLayerBuildContext(ctx context.Context, be storage.StorageBackend, app state.App, dep state.Deployment, key string) (context.Context, string) {
	if !h.devLayerUploads.on() || h.nodeName == "" || app.NodeID == "" || !state.DeveloperPrimeEligible(app, dep) {
		return ctx, ""
	}
	if _, ok := h.store.(state.DeploymentLayerUploadStore); !ok {
		return ctx, ""
	}
	// Only the owner's schedd verifies the layer, from its own node's
	// storage, so a layer built elsewhere is uploaded first.
	node, err := h.store.ComputeNodeByName(ctx, h.nodeName)
	if err != nil || node.ID != app.NodeID {
		return ctx, ""
	}
	nodeFirst, ok, err := storage.WithNodeFirstPut(ctx, be, key)
	if err != nil || !ok {
		return ctx, ""
	}
	return nodeFirst, node.ID
}

// holdDevLayerUpload records a layer the build left local-only as pending on
// nodeID and starts its upload. It reports whether the layer is pending; a
// layer that is not local-only (nodeID empty, or a reused layer) needs
// nothing. When the record cannot be written the layer is uploaded now, so no
// boot ever looks for a layer nobody recorded.
func (h *Handler) holdDevLayerUpload(ctx context.Context, be storage.StorageBackend, deploymentID, nodeID, key string) (bool, error) {
	if nodeID == "" || !storage.LocalOnly(be, key) {
		return false, nil
	}
	uploads, _ := h.store.(state.DeploymentLayerUploadStore)
	if uploads == nil {
		return false, h.publishDevLayerNow(ctx, be, key)
	}
	if err := uploads.MarkDeploymentLayerPending(ctx, deploymentID, nodeID, key); err != nil {
		h.log.Warn("imaged: record pending developer layer failed; uploading it first",
			"deployment", deploymentID, "layer", key, "err", err)
		return false, h.publishDevLayerNow(ctx, be, key)
	}
	h.startDevLayerUpload(ctx, deploymentID, key, time.Now())
	return true, nil
}

// releaseDevLayer unpins a node-first layer that was never recorded pending
// (the build failed after writing it), so it does not hold the node's disk.
func (h *Handler) releaseDevLayer(be storage.StorageBackend, deploymentID, key string) {
	if !storage.LocalOnly(be, key) {
		return
	}
	if err := storage.UnpinLocal(be, key); err != nil {
		h.log.Warn("imaged: unpin unrecorded developer layer", "deployment", deploymentID, "layer", key, "err", err)
	}
}

func (h *Handler) publishDevLayerNow(ctx context.Context, be storage.StorageBackend, key string) error {
	if _, err := storage.PublishLocal(ctx, be, key); err != nil {
		return fmt.Errorf("imaged: upload developer layer %q: %w", key, err)
	}
	return nil
}

// ResumeDevLayerUploads restarts the uploads pending on this node, for a
// restarted imaged. It reports how many it started.
func (h *Handler) ResumeDevLayerUploads(ctx context.Context) (int, error) {
	uploads, ok := h.store.(state.DeploymentLayerUploadStore)
	if !ok || h.nodeName == "" {
		return 0, nil
	}
	node, err := h.store.ComputeNodeByName(ctx, h.nodeName)
	if errors.Is(err, state.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("imaged: resume developer layer uploads: node %q: %w", h.nodeName, err)
	}
	pending, err := uploads.PendingDeploymentLayerUploads(ctx, node.ID)
	if err != nil {
		return 0, fmt.Errorf("imaged: resume developer layer uploads: %w", err)
	}
	for _, rec := range pending {
		h.startDevLayerUpload(ctx, rec.DeploymentID, rec.LayerKey, rec.CreatedAt)
	}
	return len(pending), nil
}

// WaitDevLayerUploads waits for the uploads in flight; tests use it.
func (h *Handler) WaitDevLayerUploads() { h.devLayerUploads.wg.Wait() }

// The upload outlives the request that started it, so it keeps ctx's values
// but not its cancellation.
func (h *Handler) startDevLayerUpload(ctx context.Context, deploymentID, key string, since time.Time) {
	ctx = context.WithoutCancel(ctx)
	u := &h.devLayerUploads
	u.mu.Lock()
	if u.running[deploymentID] {
		u.mu.Unlock()
		return
	}
	if u.running == nil {
		u.running = map[string]bool{}
	}
	u.running[deploymentID] = true
	u.wg.Add(1)
	u.mu.Unlock()
	go func() {
		defer func() {
			u.mu.Lock()
			delete(u.running, deploymentID)
			u.mu.Unlock()
			u.wg.Done()
		}()
		h.uploadDevLayer(ctx, deploymentID, key, since)
	}()
}

func (u *devLayerUploader) limits() (retryMin, retryMax, giveUp time.Duration) {
	retryMin, retryMax, giveUp = api.DevLayerUploadRetryMin, api.DevLayerUploadRetryMax, api.DevLayerUploadGiveUp
	if u.retryMin > 0 {
		retryMin = u.retryMin
	}
	if u.retryMax > 0 {
		retryMax = u.retryMax
	}
	if u.giveUp > 0 {
		giveUp = u.giveUp
	}
	return retryMin, retryMax, giveUp
}

// uploadDevLayer uploads one pending layer until the shared store holds it,
// its only copy is gone, or it gives up.
func (h *Handler) uploadDevLayer(ctx context.Context, deploymentID, key string, since time.Time) {
	uploads, ok := h.store.(state.DeploymentLayerUploadStore)
	if !ok {
		return
	}
	be, err := h.storageFor()
	if err != nil {
		h.log.Error("imaged: developer layer upload: storage", "deployment", deploymentID, "layer", key, "err", err)
		return
	}
	retry, retryMax, giveUp := h.devLayerUploads.limits()
	for n := 1; ; n++ {
		start := time.Now()
		// A stalled transfer must not outlive the give-up deadline.
		attempt := min(api.DevLayerUploadAttemptTimeout, max(time.Until(since.Add(giveUp)), retry))
		attemptCtx, cancel := context.WithTimeout(ctx, attempt)
		done, err := h.publishDevLayerOnce(attemptCtx, be, uploads, deploymentID, key)
		cancel()
		if done {
			h.log.Info("imaged: developer layer uploaded", "deployment", deploymentID, "layer", key,
				"attempt", n, "upload_ms", time.Since(start).Milliseconds(), "pending_ms", time.Since(since).Milliseconds())
			return
		}
		if time.Since(since) >= giveUp {
			h.markDevLayerLost(ctx, be, uploads, deploymentID, key, fmt.Errorf("upload gave up after %s: %w", giveUp, err))
			return
		}
		h.log.Warn("imaged: developer layer upload failed; retrying", "deployment", deploymentID, "layer", key,
			"attempt", n, "retry_in", retry.String(), "err", err)
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		retry = min(retry*2, retryMax)
	}
}

// publishDevLayerOnce makes one attempt. done is true once nothing is left to
// do: the shared store holds the layer and the record is cleared, or the only
// copy is gone and the record says so.
func (h *Handler) publishDevLayerOnce(ctx context.Context, be storage.StorageBackend, uploads state.DeploymentLayerUploadStore, deploymentID, key string) (bool, error) {
	published, err := storage.PublishLocal(ctx, be, key)
	if err != nil {
		return false, err
	}
	if !published {
		// Not local-only: an earlier process uploaded it, or the copy is gone.
		exists, supported, err := storage.Exists(ctx, be, key)
		if err != nil {
			return false, err
		}
		if supported && !exists {
			h.markDevLayerLost(ctx, be, uploads, deploymentID, key, errors.New("the node's copy is gone"))
			return true, nil
		}
	}
	if err := uploads.ClearDeploymentLayerUpload(ctx, deploymentID, key); err != nil {
		return false, err
	}
	if err := h.replicateLayer(ctx, key); err != nil {
		h.log.Warn("imaged: replicate developer layer after upload", "deployment", deploymentID, "layer", key, "err", err)
	}
	return true, nil
}

func (h *Handler) markDevLayerLost(ctx context.Context, be storage.StorageBackend, uploads state.DeploymentLayerUploadStore, deploymentID, key string, cause error) {
	marked, err := uploads.MarkDeploymentLayerLost(ctx, deploymentID, key)
	if err != nil {
		h.log.Error("imaged: mark developer layer lost", "deployment", deploymentID, "layer", key, "err", err)
		return
	}
	if !marked {
		// No pending record for this key: the deployment was deleted, or
		// rebuilt under another key. Nothing to report.
		h.log.Debug("imaged: developer layer upload stopped; no pending record", "deployment", deploymentID, "layer", key, "err", cause)
		h.releaseDevLayer(be, deploymentID, key)
		return
	}
	// The cache may evict what is left; nothing will upload it.
	if err := storage.UnpinLocal(be, key); err != nil {
		h.log.Warn("imaged: unpin lost developer layer", "deployment", deploymentID, "layer", key, "err", err)
	}
	h.log.Error("imaged: developer layer lost before its upload; the developer's next sync rebuilds it",
		"deployment", deploymentID, "layer", key, "err", cause)
}
