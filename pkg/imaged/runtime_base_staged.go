package imaged

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state"
)

// stagedRuntimeBaseKey carries, through one image preparation attempt, the
// runner base the attempt's layer build already staged.
type stagedRuntimeBaseKey struct{}

// stagedRuntimeBase is the runner base an attempt staged: its runtime, and
// the producers its key and its parent's key held when the staging finished.
type stagedRuntimeBase struct {
	runtime          string
	key              string
	producerID       string
	parentProducerID string
}

// withStagedRuntimeBase starts an image preparation attempt's record of the
// runner base its layer build staged. The record lives only in this context:
// an attempt resumed after a crash or restart does not rebuild the layer, has
// no record, and stages the base as before.
func withStagedRuntimeBase(ctx context.Context) context.Context {
	return context.WithValue(ctx, stagedRuntimeBaseKey{}, &stagedRuntimeBase{})
}

// noteStagedRuntimeBase records that this attempt's layer build staged the
// runner base runtime (result) and joined it before the deployment was
// stamped with it. A result without a producer records nothing.
func (h *Handler) noteStagedRuntimeBase(ctx context.Context, runtime string, result BaseStageResult) {
	r, ok := ctx.Value(stagedRuntimeBaseKey{}).(*stagedRuntimeBase)
	if !ok || r == nil || runtime == "" || result.StorageKey == "" || result.Producer.ID == "" {
		return
	}
	*r = stagedRuntimeBase{
		runtime:          runtime,
		key:              result.StorageKey,
		producerID:       result.Producer.ID,
		parentProducerID: result.Producer.Input.ParentProducerID,
	}
}

// runtimeBaseStagedThisAttempt reports whether this attempt's layer build
// already staged runtime and the base is unchanged since: its key, and its
// parent's key, still name the producers the staging finished with. The scan
// step then skips staging it a second time: a reused base costs about
// 0.4–0.7 s each to finish, and a Node layer's node24 base plus its parent
// put about 1 s on every source deploy's critical path (prod, 2026-12-20).
//
// During a rollout another release's node can publish a different producer
// for the same key between the layer build and the scan step. Staging again
// is what refuses that with errRuntimeBaseStale (runtime_base_retry.go), so
// any change, or any failure to read the producers, stages as before.
func (h *Handler) runtimeBaseStagedThisAttempt(ctx context.Context, runtime string) bool {
	r, ok := ctx.Value(stagedRuntimeBaseKey{}).(*stagedRuntimeBase)
	if !ok || r == nil || runtime == "" || r.runtime != runtime || r.producerID == "" {
		return false
	}
	store, ok := h.store.(state.BaseImageProducerStore)
	if !ok {
		return false
	}
	current, err := store.GetCurrentBaseImageProducer(ctx, r.key)
	if err != nil || current.ID != r.producerID || current.Input.ParentProducerID != r.parentProducerID {
		return false
	}
	if r.parentProducerID == "" {
		return true
	}
	parent, err := store.GetBaseImageProducerByID(ctx, r.parentProducerID)
	if err != nil || parent.Input.Artifact.StorageKey == "" {
		return false
	}
	currentParent, err := store.GetCurrentBaseImageProducer(ctx, parent.Input.Artifact.StorageKey)
	return err == nil && currentParent.ID == r.parentProducerID
}
