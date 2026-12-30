package imaged

// adr: 435

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

type verifiedBaseRequest struct {
	ref, key, digestKey, out, parentRef, parentKey, guestDigest string
	be                                                          storage.StorageBackend
	mp                                                          oci.ManifestPuller
}
type verifiedBaseBuild struct {
	prepared        preparedContainerWorkload
	result          rootfs.BaseBuildResult
	parent          state.BaseImageProducer
	materialization *imagechain.ParentMaterialization
}

func baseGuestDigest(raw string) string {
	if raw == "" {
		return ""
	}
	return "sha256:" + raw
}

// keepsProducerGuestInit reports whether this imaged uses a base producer as
// it stands although another release's guest-init may be built into it. Every
// release has its own guest-init, so while two releases serve, each rebuilt
// the other's base on its next stage and republished it as current: on
// production-us (rc.312 rollout, 2026-10-31) runner-base-debian-parent swapped
// ten times in 75 minutes, and every swap failed the scans and snapshot boots
// in flight, including fsn-3's pre-stage. A serving imaged keeps a producer
// that another release published after this imaged started: that release is
// newer, and it is taking over. The release pre-stage always ships its own
// guest-init, so a release or a rollback still replaces every base it stages
// (ADR-20261026181418, amendment 2026-10-31).
func (h *Handler) keepsProducerGuestInit(p state.BaseImageProducer, guestDigest string) bool {
	if p.Input.GuestInitDigest == baseGuestDigest(guestDigest) {
		return true
	}
	return !h.releasePrestage && !h.servingSince.IsZero() && p.PublishedAt.After(h.servingSince)
}

func (h *Handler) ensureVerifiedBaseExt4(ctx context.Context, r verifiedBaseRequest, resolver oci.ImageResolver) (BaseStageResult, error) {
	store, ok := h.store.(state.BaseImageProducerStore)
	if !ok {
		return BaseStageResult{}, fmt.Errorf("imaged: base producer store unavailable")
	}
	if cached, ok, err := h.reuseVerifiedBase(ctx, r, store, r.ref); err != nil || ok {
		return cached, err
	}
	if reusesBaseOnly(ctx) {
		return BaseStageResult{}, errBaseNeedsBuild
	}
	resolved, err := resolver.ResolveImage(ctx, r.ref, nil)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: resolve base image: %w", err)
	}
	if _, err := imagechain.Validate(resolved.Evidence, resolved.SourceDigest, resolved.Digest); err != nil {
		return BaseStageResult{}, err
	}
	if cached, ok, err := h.reuseVerifiedBase(ctx, r, store, resolved.SourceReference); err != nil || ok {
		return cached, err
	}
	if err := h.checkBaseProvenance(ctx, resolved); err != nil {
		return BaseStageResult{}, err
	}
	build := verifiedBaseBuild{prepared: preparedContainerWorkload{ImageResolution: resolved}}
	if r.parentRef == "" {
		build, err = h.buildVerifiedBase(ctx, r, build)
	} else {
		build, err = h.buildVerifiedChildBase(ctx, r, store, build)
	}
	if err != nil {
		return BaseStageResult{}, err
	}
	producer, err := h.publishVerifiedBase(ctx, r, store, build)
	if err != nil {
		return BaseStageResult{}, err
	}
	image, err := imagechain.Validate(resolved.Evidence, resolved.SourceDigest, resolved.Digest)
	if err != nil {
		return BaseStageResult{}, err
	}
	result, err := h.finishVerifiedBase(ctx, r, producer, image.Config.Digest, false)
	if errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		// Another node built the same base concurrently and its producer
		// superseded this one before the scan was published: a phased prepare
		// stages every node at once (rc.314 failed fsn-2 twice). Adopt the
		// publication that won, as a stage that started later would.
		if cached, ok, reuseErr := h.reuseVerifiedBase(ctx, r, store, resolved.SourceReference); reuseErr == nil && ok {
			return cached, nil
		}
	}
	return result, err
}

// reuseVerifiedBase finishes staging from the current producer when it is the
// base r asks for. When another release's image is current instead, it uses
// the base this release published earlier and makes it current again: during a
// rollout with new base images each release used to rebuild its own base after
// the other's deploys, for 30-100 s each time, and every rebuild made the
// other release do the same (ADR-20261026181418, amendment 2026-12-29).
func (h *Handler) reuseVerifiedBase(ctx context.Context, r verifiedBaseRequest, store state.BaseImageProducerStore, source string) (BaseStageResult, bool, error) {
	producer, err := store.GetCurrentBaseImageProducer(ctx, r.key)
	if errors.Is(err, state.ErrNotFound) {
		return BaseStageResult{}, false, nil
	}
	if err != nil {
		return BaseStageResult{}, false, err
	}
	var replaced state.BaseImageProducer
	if producer.Input.SourceReference != source {
		replaced = producer
		producer, err = store.LatestBaseImageProducer(ctx, r.key, source, baseGuestDigest(r.guestDigest))
		if errors.Is(err, state.ErrNotFound) {
			return BaseStageResult{}, false, nil
		}
		if err != nil {
			return BaseStageResult{}, false, err
		}
	}
	in := producer.Input
	if in.LayoutVersion != baseLayoutVersion || !h.keepsProducerGuestInit(producer, r.guestDigest) {
		return BaseStageResult{}, false, nil
	}
	if !baseCacheParentMatches(ctx, store, in, r) {
		return BaseStageResult{}, false, nil
	}
	started := time.Now()
	if !h.verifiedBaseArtifactReusable(ctx, r, in.Artifact) {
		return BaseStageResult{}, false, nil
	}
	if replaced.ID != "" {
		if err := h.selectVerifiedBase(ctx, r, store, producer, replaced); err != nil {
			return BaseStageResult{}, false, err
		}
	}
	checked := time.Now()
	image, err := imagechain.Validate(in.ImageChain, in.SourceDigest, in.SelectedDigest)
	if err != nil {
		return BaseStageResult{}, false, err
	}
	result, err := h.finishVerifiedBase(ctx, r, producer, image.Config.Digest, true)
	if err == nil && h.log != nil {
		// ADR-595 amendment 2026-11-17: what a reuse still costs once the
		// cache file's hash is remembered.
		h.log.Info("imaged: reused verified base", "key", r.key,
			"check_ms", checked.Sub(started).Milliseconds(), "finish_ms", time.Since(checked).Milliseconds())
	}
	return result, err == nil, err
}

// selectVerifiedBase makes producer, whose bytes this node's cache holds, the
// current one of its key again. A new producer is only recorded after its
// bytes were published, and a build whose record was refused leaves its bytes
// behind, so the shared copy is checked first and replaced when it differs.
//
// replaced was the current producer when this one was chosen. Checking the
// shared copy can take a while, so the store refuses the selection as stale
// when another node changed the base in between.
func (h *Handler) selectVerifiedBase(ctx context.Context, r verifiedBaseRequest, store state.BaseImageProducerStore, producer, replaced state.BaseImageProducer) error {
	republished, err := h.restoreSharedBase(ctx, r, producer.Input.Artifact)
	if err != nil {
		// This release's base is still replaced, as after a lost race, so the
		// deploy or start tries again later instead of failing on one storage
		// error.
		return fmt.Errorf("imaged: restore the shared copy of base %q: %w: %w", r.key, state.ErrApplicationStandardRuntimeStale, err)
	}
	if err := waitWhileEvidenceBusy(ctx, func() error {
		_, err := store.SelectBaseImageProducer(ctx, producer.ID, replaced.ID)
		return err
	}); err != nil {
		return fmt.Errorf("imaged: select published base %q: %w", r.key, err)
	}
	if h.log != nil {
		h.log.Info("imaged: this release's published base is current again", "key", r.key, "producer", producer.ID,
			"source", producer.Input.SourceReference, "replaced_source", replaced.Input.SourceReference, "republished", republished)
	}
	return nil
}

// restoreSharedBase reports whether it had to publish this node's verified
// copy of artifact, because the shared one was missing or held other bytes. A
// failed read proves neither, and publishing starts by refusing cold boots on
// the base, so it is returned instead.
func (h *Handler) restoreSharedBase(ctx context.Context, r verifiedBaseRequest, artifact imagechain.BaseArtifact) (bool, error) {
	shared, err := storage.GetCanonical(ctx, r.be, artifact.StorageKey)
	if err == nil {
		err = verifyBaseArtifactBytes(ctx, shared, artifact)
	}
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, errBaseBytesDiffer) {
		return false, err
	}
	cached, err := r.be.Get(ctx, artifact.StorageKey)
	if err != nil {
		return false, err
	}
	defer func() { _ = cached.Close() }()
	// As for a build: no earlier verdict may vouch for the bytes until the
	// producer's own scan is written again.
	if err := r.invalidateScan(ctx); err != nil {
		return false, err
	}
	if err := r.be.Put(ctx, artifact.StorageKey, cached); err != nil {
		return false, err
	}
	if err := h.checkCachedBaseArtifact(ctx, r.be, artifact); err != nil {
		return false, err
	}
	return true, h.writeBaseContentSidecar(ctx, r.be, r.key)
}

// errBaseNeedsBuild answers a reuse-only staging (withReusedBaseOnly) of a
// base that has to be built.
var errBaseNeedsBuild = errors.New("imaged: runtime base needs a build")

type reusedBaseOnlyKey struct{}

// withReusedBaseOnly makes base staging return errBaseNeedsBuild where it
// would build.
func withReusedBaseOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, reusedBaseOnlyKey{}, true)
}

func reusesBaseOnly(ctx context.Context) bool {
	only, _ := ctx.Value(reusedBaseOnlyKey{}).(bool)
	return only
}

// Invalid or missing cache bytes require a verified rebuild before reuse.
// ext4 builds are not byte-reproducible, so a node's cached copy can be its
// own earlier build while the current producer records another node's bytes.
// Adopt the canonical publication first: rebuilding would supersede the shared
// producer, the other node would then do the same, and every swap stales
// in-flight scan publications and every snapshot on that base (H10-101).
func (h *Handler) verifiedBaseArtifactReusable(ctx context.Context, r verifiedBaseRequest, artifact imagechain.BaseArtifact) bool {
	if h.checkCachedBaseArtifact(ctx, r.be, artifact) != nil {
		if !refreshCachedBase(ctx, r.be, artifact.StorageKey) || h.checkCachedBaseArtifact(ctx, r.be, artifact) != nil {
			return false
		}
	}
	return h.validateBaseArtifact(ctx, r.be, r.key) == nil
}

// refreshCachedBase replaces this node's cached copy of key with the canonical
// parent object. It reports false when key is not cache-backed or the refresh
// fails; the caller then rebuilds as before.
func refreshCachedBase(ctx context.Context, be storage.StorageBackend, key string) bool {
	cache, rel, err := storage.CacheBackendForKey(be, key)
	if err != nil || cache == nil {
		return false
	}
	rc, err := cache.Refresh(ctx, rel)
	if err != nil {
		return false
	}
	return rc.Close() == nil
}

func baseCacheParentMatches(ctx context.Context, store state.BaseImageProducerStore, in state.BaseImageProducerInput, r verifiedBaseRequest) bool {
	if r.parentRef == "" {
		return in.ParentProducerID == ""
	}
	if in.ParentProducerID == "" {
		return false
	}
	parent, err := store.GetBaseImageProducerByID(ctx, in.ParentProducerID)
	return err == nil && parent.InputHash == in.ParentInputHash && parent.Input.SourceReference == r.parentRef && parent.Input.Artifact.StorageKey == r.parentKey
}

func checkStoredBaseArtifact(ctx context.Context, be storage.StorageBackend, expected imagechain.BaseArtifact) error {
	if !expected.Valid() {
		return fmt.Errorf("imaged: invalid complete base identity")
	}
	rc, err := be.Get(ctx, expected.StorageKey)
	if err != nil {
		return err
	}
	return verifyBaseArtifactBytes(ctx, rc, expected)
}

func pullVerifiedBaseLayers(ctx context.Context, r verifiedBaseRequest, prepared preparedContainerWorkload, start int) ([]io.ReadCloser, error) {
	image, err := imagechain.Validate(prepared.Evidence, prepared.SourceDigest, prepared.Digest)
	if err != nil {
		return nil, err
	}
	if start < 0 || start > len(image.Layers) {
		return nil, fmt.Errorf("imaged: invalid base suffix")
	}
	readers := make([]io.ReadCloser, 0, len(image.Layers)-start)
	for _, desc := range image.Layers[start:] {
		rc, err := r.mp.PullBlob(ctx, repoWithHost(prepared.Reference), desc.Digest)
		if err != nil {
			closeContainerLayers(readers)
			return nil, err
		}
		readers = append(readers, rc)
	}
	verified, err := wrapContainerLayerReaders(ctx, prepared, readers, start)
	if err != nil {
		closeContainerLayers(readers)
		return nil, err
	}
	return verified, nil
}

func (h *Handler) buildVerifiedBase(ctx context.Context, r verifiedBaseRequest, build verifiedBaseBuild) (verifiedBaseBuild, error) {
	readers, err := pullVerifiedBaseLayers(ctx, r, build.prepared, 0)
	if err != nil {
		return build, err
	}
	defer closeContainerLayers(readers)
	build.result, err = h.builder.BuildBase(ctx, rootfs.BaseBuildInput{Layers: layersAsReaders(readers), Storage: r.be, StorageKey: r.key, GuestInitPath: h.guestInitPath, SetuidPaths: baseSetuidPaths(r.key), BeforePublish: r.invalidateScan})
	if err != nil {
		return build, err
	}
	build.prepared, err = consumedContainerLayers(build.prepared, layersAsReaders(readers), 0)
	return build, err
}

// parentSourceMatches reports whether a parent producer was staged from ref.
// The producer records the resolved source reference, repository@digest. A
// digest-pinned ref, which named production nodes require, must name that
// digest. A tag ref (dev, CI and test nodes) never equals it, and every child
// base (node24, python312) failed to stage there; it matches on the
// repository, and the child's layer chain must still extend the parent's
// (ADR-20261029103512).
func parentSourceMatches(recorded, ref string) bool {
	if recorded == ref {
		return true
	}
	got, err := oci.ParseReference(recorded)
	want, wantErr := oci.ParseReference(ref)
	if err != nil || wantErr != nil || got.Registry != want.Registry || got.Repository != want.Repository {
		return false
	}
	return want.Digest == "" || want.Digest == got.Digest
}

func (h *Handler) buildVerifiedChildBase(ctx context.Context, r verifiedBaseRequest, store state.BaseImageProducerStore, build verifiedBaseBuild) (verifiedBaseBuild, error) {
	parent, err := store.GetCurrentBaseImageProducer(ctx, r.parentKey)
	if err != nil {
		return build, err
	}
	if !parentSourceMatches(parent.Input.SourceReference, r.parentRef) || parent.Input.LayoutVersion != baseLayoutVersion || !h.keepsProducerGuestInit(parent, r.guestDigest) {
		// The parent was staged just before its child, so another node's
		// release has published its own parent in between.
		return build, fmt.Errorf("imaged: selected parent producer does not match base intent: %w", state.ErrApplicationStandardRuntimeStale)
	}
	base, err := imagechain.Validate(parent.Input.ImageChain, parent.Input.SourceDigest, parent.Input.SelectedDigest)
	if err != nil {
		return build, err
	}
	child, err := imagechain.Validate(build.prepared.Evidence, build.prepared.SourceDigest, build.prepared.Digest)
	if err != nil {
		return build, err
	}
	if _, err := oci.LayersAboveBase(base.DiffIDs, child.DiffIDs); err != nil {
		return build, err
	}
	owner, ok := h.vmmClient.(VerifiedParentMaterializer)
	if !ok {
		return build, fmt.Errorf("imaged: verified parent materialization unavailable")
	}
	staging, err := rootfs.MkdirBaseStaging()
	if err != nil {
		return build, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	expected := imagechain.ParentMaterialization{Artifact: parent.Input.Artifact, TargetDir: staging}
	actual, err := owner.MaterializeVerifiedParentExt4(ctx, expected)
	if err != nil {
		return build, staleParentError(ctx, store, parent, err)
	}
	if actual != expected || ctx.Err() != nil {
		return build, fmt.Errorf("imaged: parent materialization binding mismatch")
	}
	build.parent, build.materialization = parent, &actual
	return h.applyVerifiedBaseDelta(ctx, r, build, staging, len(base.DiffIDs))
}

// staleParentError marks err as a stale runtime base when another node has
// replaced parent since it was selected: vmmd then finds the other node's
// bytes under the parent's key and refuses them.
func staleParentError(ctx context.Context, store state.BaseImageProducerStore, parent state.BaseImageProducer, err error) error {
	current, lookupErr := store.GetCurrentBaseImageProducer(ctx, parent.Input.Artifact.StorageKey)
	if lookupErr != nil || current.ID == parent.ID {
		return err
	}
	return fmt.Errorf("imaged: materialize superseded parent: %w: %w", state.ErrApplicationStandardRuntimeStale, err)
}

func (h *Handler) applyVerifiedBaseDelta(ctx context.Context, r verifiedBaseRequest, build verifiedBaseBuild, staging string, start int) (verifiedBaseBuild, error) {
	readers, err := pullVerifiedBaseLayers(ctx, r, build.prepared, start)
	if err != nil {
		return build, err
	}
	defer closeContainerLayers(readers)
	for _, reader := range readers {
		if err := rootfs.ApplyLayerGz(staging, reader); err != nil {
			return build, err
		}
	}
	build.prepared, err = consumedContainerLayers(build.prepared, layersAsReaders(readers), start)
	if err != nil {
		return build, err
	}
	build.result, err = h.builder.BuildBaseFromStaging(ctx, staging, rootfs.BaseBuildInput{Storage: r.be, StorageKey: r.key, GuestInitPath: h.guestInitPath, SetuidPaths: baseSetuidPaths(r.key), BeforePublish: r.invalidateScan})
	return build, err
}

func (h *Handler) publishVerifiedBase(ctx context.Context, r verifiedBaseRequest, store state.BaseImageProducerStore, build verifiedBaseBuild) (state.BaseImageProducer, error) {
	result, prepared := build.result, build.prepared
	artifact := imagechain.BaseArtifact{StorageKey: r.key, Digest: result.ArtifactDigest, Bytes: result.ArtifactBytes}
	if result.ImageKey != r.key || result.GuestInitDigest != baseGuestDigest(r.guestDigest) {
		return state.BaseImageProducer{}, fmt.Errorf("imaged: base conversion binding mismatch")
	}
	if err := h.checkCachedBaseArtifact(ctx, r.be, artifact); err != nil {
		return state.BaseImageProducer{}, err
	}
	if err := h.validateBaseArtifact(ctx, r.be, r.key); err != nil {
		return state.BaseImageProducer{}, err
	}
	producer, err := store.PublishBaseImageProducer(ctx, state.BaseImageProducerInput{ID: uuid.NewString(), Artifact: artifact, SourceReference: prepared.SourceReference, SourceDigest: prepared.SourceDigest, SelectedDigest: prepared.Digest, ImageChain: prepared.Evidence, LayoutVersion: baseLayoutVersion, GuestInitDigest: result.GuestInitDigest, ContentBytes: result.SizeBytes, LayerStart: prepared.LayerStart, Layers: prepared.Layers, ParentProducerID: build.parent.ID, ParentInputHash: build.parent.InputHash, ParentMaterialization: build.materialization})
	if err != nil {
		return state.BaseImageProducer{}, err
	}
	// ADR-567: record the published bytes like every other staging path, so
	// other nodes' convergence adopts them instead of declining a stale
	// sidecar and keeping their own build (H10-101).
	if err := h.writeBaseContentSidecar(ctx, r.be, r.key); err != nil {
		return state.BaseImageProducer{}, err
	}
	return producer, nil
}

func (h *Handler) finishVerifiedBase(ctx context.Context, r verifiedBaseRequest, producer state.BaseImageProducer, configDigest string, skipped bool) (BaseStageResult, error) {
	if skipped {
		// ADR-20261026181418: the reuse was verified from this node's cache,
		// which says nothing about the generation's shared key.
		if err := h.publishReusedBase(ctx, r.be, r.key); err != nil {
			return BaseStageResult{}, err
		}
	}
	// The guest-init built into the producer's bytes, which a kept producer
	// of a newer release does not share with this imaged.
	guestDigest := strings.TrimPrefix(producer.Input.GuestInitDigest, "sha256:")
	if err := h.writeBaseDigestSidecar(ctx, r.be, r.digestKey, configDigest, guestDigest, producer.Input.SourceReference); err != nil {
		return BaseStageResult{}, err
	}
	if err := h.writeProducedBaseScanSidecar(ctx, r, producer); err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: publish produced shared-base scan: %w", err)
	}
	// The cache generation is the immutable release ref, as on every other
	// staging path: vmmd compares it with the configured runtime base. The
	// multi-line digest sidecar value is not a valid generation, so marking
	// with it failed the first stage of every new base and stopped the
	// rc.266 rollout on fsn-2 (hunt #10, H10-91).
	if err := markCachedBaseGeneration(ctx, r.be, r.key, r.digestKey, r.ref); err != nil {
		return BaseStageResult{}, err
	}
	return BaseStageResult{OutImage: r.out, StorageKey: r.key, ConfigDigest: configDigest, Skipped: skipped, Producer: producer}, nil
}

// invalidateScanBeforeRebuild replaces the base's shared scan sidecar with a
// fail-closed refusal immediately before the build overwrites the base
// object, so the old result never vouches for new bytes. The build calls it
// (BaseBuildInput.BeforePublish) after mkfs, right before the Put: until
// then the stored base still holds the bytes the old result scanned, so
// boots on it go on while the new base builds (rc.415 refused every sandbox
// session on bhs-2 for the ~17 min agent-base build). It used to run at
// the start of every staging attempt: a reuse, an unchanged resolve failure
// or a deferred child base (H10-95) then left the refusal on bytes that had
// not changed, and every cold boot on that base returned 503 until a later
// stage rewrote it (H10-103).
//
// The refusal names no generation. The scan sidecar is the commit marker
// vmmd's ensureBaseGeneration reads before it pulls the base and digest
// sidecar: one that named the new ref while the shared base still held the
// previous bytes let a node on the new release commit those old bytes as the
// new generation, and keep booting them once the scan completed. Only
// finishVerifiedBase names the generation, after the base and its digest
// sidecar are published (ADR-20261024191249).
func invalidateScanBeforeRebuild(ctx context.Context, r verifiedBaseRequest) error {
	return writeProducedBaseScanCompatibility(ctx, r.be, r.key, uncommittedBaseScanImage, r.out, state.BaseImageScan{})
}

// invalidateScan is invalidateScanBeforeRebuild as a BeforePublish hook.
func (r verifiedBaseRequest) invalidateScan(ctx context.Context) error {
	return invalidateScanBeforeRebuild(ctx, r)
}

// uncommittedBaseScanImage is the image a rebuild's fail-closed scan sidecar
// names: no configured generation matches it.
const uncommittedBaseScanImage = ""
