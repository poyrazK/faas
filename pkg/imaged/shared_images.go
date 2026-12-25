package imaged

// adr: 20261225133000. One prepared copy of a public image for every account.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/storage"
)

// sharedImageCollectBatch bounds the copies one GC tick deletes.
const sharedImageCollectBatch = 100

// WithSharedImagesRelease wires the shared_sandbox_images platform flag
// (ADR-20261225133000). Unset, or false for an account, each account prepares
// its own copy of a public image.
func (h *Handler) WithSharedImagesRelease(released func(platformflags.Subject) bool) *Handler {
	h.sharedImagesReleased = released
	return h
}

// sharedImageStoreFor returns the store of shared copies when job may use
// one: a runner job of a released account whose image is pulled without a
// credential. Only such a pull proves the image is public, and a customer's
// saved Job builds its own command into the rootfs.
func (h *Handler) sharedImageStoreFor(job state.Job, acct state.Account, auth *oci.BasicAuth) (state.SharedImageLayerStore, bool) {
	if job.Kind != state.JobKindImageRun || auth != nil || h.sharedImagesReleased == nil ||
		!h.sharedImagesReleased(platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}) {
		return nil, false
	}
	return optional.As[state.SharedImageLayerStore](h.store)
}

// materializeSharedImage points the claimed runner job at the shared copy of
// resolvedRef, preparing the copy first when no account has. The caller has
// just resolved the digest from the registry without a credential, so this
// account could pull the same bytes itself.
func (h *Handler) materializeSharedImage(ctx context.Context, images state.JobImageMaterializationStore, shared state.SharedImageLayerStore, mp oci.ManifestPuller, job state.Job, owner string, plan api.Plan, resolvedRef string) error {
	id, err := h.sharedImageIdentity(resolvedRef, plan)
	if err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, err.Error())
	}
	if err := h.ensureJobBootBase(ctx); err != nil {
		return h.failJobMaterialization(ctx, images, job, owner, err.Error())
	}
	pull := h.sharedImagePuller(mp, resolvedRef)
	for attempt := 0; ; attempt++ {
		layer, built, err := h.ensureSharedImage(ctx, shared, mp, id, pull, false)
		if err != nil {
			return h.failJobMaterialization(ctx, images, job, owner, err.Error())
		}
		_, err = shared.JobPublishSharedImage(ctx, job.ID, job.ImageRef, owner, job.ImageMaterializationAttempts, layer)
		if errors.Is(err, state.ErrLayerArtifactRetired) && attempt == 0 {
			continue // collected since it was found; the next pass prepares a new one
		}
		if err != nil {
			return fmt.Errorf("imaged: publish job %s shared image: %w", job.ID, err)
		}
		if err := h.cleanupSupersededJobArtifacts(ctx, job.ID, layer.StorageKey); err != nil {
			h.log.Warn("imaged: cleanup superseded job materialization artifacts", "job", job.ID, "keep_key", layer.StorageKey, "err", err)
		}
		h.log.Info("imaged: job uses shared image", "job", job.ID, "digest", id.Digest, "key", layer.StorageKey, "built", built)
		return nil
	}
}

func (h *Handler) sharedImageIdentity(resolvedRef string, plan api.Plan) (state.SharedImageIdentity, error) {
	ref, err := oci.ParseReference(resolvedRef)
	if err != nil {
		return state.SharedImageIdentity{}, err
	}
	if ref.Digest == "" {
		return state.SharedImageIdentity{}, fmt.Errorf("shared image reference %q names no digest", resolvedRef)
	}
	guestInit, err := guestInitBinaryDigest(h.guestInitPath)
	if err != nil {
		return state.SharedImageIdentity{}, fmt.Errorf("hash guest-init: %w", err)
	}
	if guestInit == "" {
		guestInit = "none"
	}
	return state.SharedImageIdentity{Repository: ref.Registry + "/" + ref.Repository, Digest: ref.Digest, Plan: plan,
		Format: api.SharedImageFormat, GuestInitDigest: guestInit}, nil
}

// sharedImagePuller reads the image's manifest and config at most once,
// however many plans it is prepared for: Docker Hub counts each manifest GET
// as a pull. Shared copies are always pulled anonymously.
func (h *Handler) sharedImagePuller(mp oci.ManifestPuller, resolvedRef string) func(context.Context) (imageRootfsSource, error) {
	var src *imageRootfsSource
	return func(ctx context.Context) (imageRootfsSource, error) {
		if src == nil {
			pulled, err := h.pullImageRootfsSource(ctx, mp, resolvedRef, nil)
			if err != nil {
				return imageRootfsSource{}, err
			}
			src = &pulled
		}
		return *src, nil
	}
}

// ensureSharedImage returns the shared copy of id, building it when there is
// none. With current set, a copy holding another guest-init does not count.
func (h *Handler) ensureSharedImage(ctx context.Context, shared state.SharedImageLayerStore, mp oci.ManifestPuller, id state.SharedImageIdentity,
	pull func(context.Context) (imageRootfsSource, error), current bool) (layer state.SharedImageLayer, built bool, err error) {
	started, outcome := time.Now(), "hit"
	defer func() {
		if h.ops != nil {
			if err != nil {
				outcome = "error"
			}
			h.ops.ObserveCode("shared_image", outcome, time.Since(started))
		}
	}()
	release, err := h.sharedImageBuilds.lock(ctx, id)
	if err != nil {
		return layer, false, err
	}
	defer release()
	layer, err = h.findStoredSharedImage(ctx, shared, id)
	if err == nil && (!current || layer.GuestInitDigest == id.GuestInitDigest) {
		return layer, false, nil
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return layer, false, fmt.Errorf("find shared image: %w", err)
	}
	outcome = "built"
	layer, err = h.buildSharedImage(ctx, shared, mp, id, pull)
	return layer, err == nil, err
}

// findStoredSharedImage finds a copy whose artifact is still stored. Every
// account would be handed a copy that storage lost, so it is forgotten and
// the next one tried. When storage cannot say, the copy counts as stored.
func (h *Handler) findStoredSharedImage(ctx context.Context, shared state.SharedImageLayerStore, id state.SharedImageIdentity) (state.SharedImageLayer, error) {
	for {
		layer, err := shared.SharedImageLayerFind(ctx, id)
		if err != nil {
			return layer, err
		}
		be, err := h.storageFor()
		if err != nil {
			return layer, fmt.Errorf("storage backend: %w", err)
		}
		found, supported, err := storage.Exists(ctx, be, layer.StorageKey)
		if err != nil || !supported || found {
			return layer, nil //nolint:nilerr // an unanswered probe is not evidence the copy is gone
		}
		h.log.Warn("imaged: shared image is missing from storage; preparing it again", "key", layer.StorageKey, "digest", id.Digest)
		if err := shared.SharedImageLayerForget(ctx, layer.StorageKey); err != nil {
			return layer, err
		}
	}
}

func (h *Handler) buildSharedImage(ctx context.Context, shared state.SharedImageLayerStore, mp oci.ManifestPuller, id state.SharedImageIdentity,
	pull func(context.Context) (imageRootfsSource, error)) (state.SharedImageLayer, error) {
	src, err := pull(ctx)
	if err != nil {
		return state.SharedImageLayer{}, err
	}
	be, err := h.storageFor()
	if err != nil {
		return state.SharedImageLayer{}, fmt.Errorf("storage backend: %w", err)
	}
	layer, err := shared.SharedImageLayerReserve(ctx, id, h.nodeName)
	if err != nil {
		return state.SharedImageLayer{}, err
	}
	if err := h.buildImageRootfs(ctx, mp, be, src, nil, id.Plan, layer.StorageKey); err != nil {
		h.discardSharedImage(ctx, shared, layer.StorageKey)
		return state.SharedImageLayer{}, err
	}
	layer.Entrypoint, layer.Cmd = src.config.Entrypoint, src.config.Cmd
	err = shared.SharedImageLayerPublish(ctx, layer)
	if err == nil {
		return layer, nil
	}
	// On any other error the publication may have committed; the collector
	// decides about a copy nobody uses.
	if errors.Is(err, state.ErrConflict) {
		h.discardSharedImage(ctx, shared, layer.StorageKey)
		return shared.SharedImageLayerFind(ctx, id) // another node was first
	}
	return state.SharedImageLayer{}, err
}

// discardSharedImage gives up a reservation and deletes whatever was stored
// for it. What it cannot finish, CollectSharedImages does.
func (h *Handler) discardSharedImage(ctx context.Context, shared state.SharedImageLayerStore, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	be, err := h.storageFor()
	if err == nil {
		err = shared.SharedImageLayerDiscard(ctx, key)
	}
	if err == nil {
		err = h.deleteLayerArtifact(ctx, be, key)
	}
	if err != nil {
		h.log.Warn("imaged: discard shared image", "key", key, "err", err)
	}
}

// CollectSharedImages deletes shared copies no runner job, unfinished run or
// open sandbox names, once they were idle for api.SharedImageIdleRetention,
// and abandoned builds. It runs with the flag off too.
func (h *Handler) CollectSharedImages(ctx context.Context) error {
	shared, ok := optional.As[state.SharedImageLayerStore](h.store)
	if !ok {
		return nil
	}
	keys, err := shared.UnusedSharedImageLayers(ctx, sharedImageCollectBatch)
	if err != nil {
		return fmt.Errorf("imaged: list unused shared images: %w", err)
	}
	if len(keys) == 0 {
		return nil
	}
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	var failures []error
	for _, key := range keys {
		if err := h.deleteLayerArtifact(ctx, be, key); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", key, err))
		}
	}
	return errors.Join(failures...)
}

// RunPopularImages prepares api.PopularSandboxImages while enabled reports
// true, until ctx ends.
func (h *Handler) RunPopularImages(ctx context.Context, enabled func() bool) {
	if enabled == nil {
		return
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var last time.Time
	failed := map[string]time.Time{}
	for {
		if enabled() && time.Since(last) >= api.PopularSandboxImageCheck {
			last = time.Now()
			if err := h.PreparePopularImages(ctx, failed); err != nil && ctx.Err() == nil {
				h.log.Warn("imaged: prepare popular sandbox images", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// PreparePopularImages marks every popular image's current copies used and
// prepares the first image that lacks one. It pulls one image per call,
// because customers' anonymous pulls share the node's Docker Hub limit. failed
// remembers images to leave alone for api.PopularSandboxImageRetry.
func (h *Handler) PreparePopularImages(ctx context.Context, failed map[string]time.Time) error {
	shared, ok := optional.As[state.SharedImageLayerStore](h.store)
	if !ok {
		return nil
	}
	mp, ok := h.oci.(oci.ManifestPuller)
	if !ok {
		return fmt.Errorf("OCI puller %T does not implement ManifestPuller", h.oci)
	}
	release, locked, err := shared.TryAcquirePopularImageLock(ctx)
	if err != nil || !locked {
		return err
	}
	defer release(context.WithoutCancel(ctx))
	var failures []error
	pulled := false
	for _, image := range api.PopularSandboxImages {
		if ctx.Err() != nil {
			break
		}
		if time.Since(failed[image.Ref]) < api.PopularSandboxImageRetry {
			continue
		}
		digest, err := h.tagDigest(ctx, image.Ref)
		if err != nil {
			// Nothing was pulled and the registry may be back in an hour.
			failures = append(failures, fmt.Errorf("resolve %s: %w", image.Ref, err))
			continue
		}
		built, err := h.preparePopularImage(ctx, shared, mp, image, digest, !pulled)
		pulled = pulled || built
		if err != nil {
			failed[image.Ref] = time.Now()
			failures = append(failures, fmt.Errorf("%s: %w", image.Ref, err))
			pulled = true
		}
	}
	return errors.Join(failures...)
}

// preparePopularImage touches image's current copies and, when mayPull,
// builds the missing ones. It reports whether it built any.
func (h *Handler) preparePopularImage(ctx context.Context, shared state.SharedImageLayerStore, mp oci.ManifestPuller, image api.PopularSandboxImage, digest string, mayPull bool) (bool, error) {
	ref, err := oci.ParseReference(image.Ref)
	if err != nil {
		return false, err
	}
	resolvedRef := (oci.Reference{Registry: ref.Registry, Repository: ref.Repository, Digest: digest}).String()
	pull := h.sharedImagePuller(mp, resolvedRef)
	built := false
	for _, plan := range image.Plans() {
		id, err := h.sharedImageIdentity(resolvedRef, plan)
		if err != nil {
			return built, err
		}
		if !mayPull {
			if layer, err := shared.SharedImageLayerFind(ctx, id); err == nil {
				_ = shared.SharedImageLayerTouch(ctx, layer.StorageKey) // gone means it needs preparing, a later pass's work
			}
			continue
		}
		layer, isNew, err := h.ensureSharedImage(ctx, shared, mp, id, pull, true)
		if err != nil {
			return built, fmt.Errorf("plan %s: %w", plan, err)
		}
		built = built || isNew
		if isNew {
			h.log.Info("imaged: prepared popular sandbox image", "image", image.Ref, "plan", string(plan), "digest", digest, "key", layer.StorageKey)
			continue
		}
		if err := shared.SharedImageLayerTouch(ctx, layer.StorageKey); err != nil && !errors.Is(err, state.ErrNotFound) {
			return built, err
		}
	}
	return built, nil
}

// tagDigest resolves a public tag with one HEAD where the puller can.
func (h *Handler) tagDigest(ctx context.Context, ref string) (string, error) {
	if heads, ok := h.oci.(oci.TagDigestResolver); ok {
		return heads.ResolveTagDigest(ctx, ref)
	}
	return pullDigestWithAuth(ctx, h.oci, ref, nil)
}

// sharedImageBuilds is one lock per shared copy: accounts that ask for the
// same image at once wait for one download instead of starting their own.
type sharedImageBuilds struct {
	mu   sync.Mutex
	busy map[state.SharedImageIdentity]chan struct{}
}

func (b *sharedImageBuilds) lock(ctx context.Context, id state.SharedImageIdentity) (func(), error) {
	for {
		b.mu.Lock()
		wait, held := b.busy[id]
		if !held {
			if b.busy == nil {
				b.busy = make(map[state.SharedImageIdentity]chan struct{})
			}
			done := make(chan struct{})
			b.busy[id] = done
			b.mu.Unlock()
			return func() {
				b.mu.Lock()
				delete(b.busy, id)
				b.mu.Unlock()
				close(done)
			}, nil
		}
		b.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
