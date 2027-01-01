package imaged

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imagechain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Base stage — imaged startup provisions the shared read-only drive0 used by
// builder microVMs (spec §4.6, two-drive scheme). At runtime, schedd hands
// the path of a staged base ext4 to vmmd when cold-booting a builder; that
// path must exist on disk before the first build is admitted.
//
// The conversion runs once per box lifetime, pinned by digest: when the
// remote OCI image's config digest hasn't changed since the last stage, the
// existing ext4 is trusted as-is. When it has, the layers are re-pulled and
// the ext4 is rewritten atomically (write to <out>.tmp, fsync, rename).

// baseLayoutVersion is part of the digest sidecar value, not the OCI image
// digest. It invalidates bases produced before a boot-contract change (for
// example, when OCI layers omitted the empty /proc and /sys mountpoints).
// Keeping this in the sidecar makes upgrades self-healing even when the
// remote image digest is unchanged and the old artifact is already cached.
const baseLayoutVersion = imagechain.BaseLayoutVersion

const baseSourceRefPrefix = "source-ref="

// BaseStageResult reports what EnsureBaseExt4 did. Skip=true means the
// existing artifact matched the remote digest and was left untouched.
type BaseStageResult struct {
	// OutImage is the host-side path the staged ext4 lives at. Computed
	// from the routed StorageBackend's "snapshot" path so schedd's
	// drive0 lookup can pass it to vmmd verbatim (spec §4.6 two-drive
	// scheme). Empty when the LocalStorageBackend is not the canonical
	// /srv/fc root (a remote driver; callers downstream use the
	// StorageKey instead).
	OutImage string
	// StorageKey is the canonical key the staged ext4 was published
	// under, e.g. "base/runner-node22.ext4". Same value baseStageKey
	// took; reported back so callers don't have to recompute it.
	StorageKey   string
	ConfigDigest string // empty when Skip
	Skipped      bool
	Producer     state.BaseImageProducer `json:"-"` // private immutable evidence, never scan/admission authority
}

// EnsureBaseExt4 guarantees baseKey exists and reflects ref's current
// layers.
//
// ref is the OCI reference to pull the base image from (e.g. ghcr.io/onebox-
// faas/builder-base:latest). When ref's config digest matches the digest
// sidecar at digestKey, the existing artifact is left in place and Skipped
// is true. When ref has changed, the layers are pulled fresh and baseKey
// is republished via Storage.Put; storage.Put's internal temp+rename
// preserves the atomicity the legacy os.Rename provided.
//
// parentRef + parentBaseKey (ADR-053) gate the parent-ref staging
// branch: when parentRef is non-empty, EnsureBaseExt4 asks vmmd
// (the only root component, spec §11) to loopback-mount the parent
// ext4 at parentBaseKey read-only, cp -a's the parent tree into a
// fresh staging dir, applies ONLY the runtime delta OCI layers
// (oci.LayersAboveBase) on top, and hands the staging tree to
// BuildBaseFromStaging. Empty parentRef stays on the legacy "apply
// ALL layers" path (builder-base / go124 / go124-alpine /
// base-debian-parent itself).
//
// outImage is the resolved host path schedd hands to vmmd when cold-
// booting a builder against the local /srv/fc base. For a non-canonical
// storage root (a future remote driver) outImage is empty and schedd
// must read from baseKey via Get instead — handled by the cmd/vmmd
// caller.
//
// Requires the OCI puller to implement oci.ManifestPuller (registry v2
// streaming). Without it, EnsureBaseExt4 returns an error: M6+'s builderd
// only runs with full M6 wiring, and skipping silently would mask a real
// config error.
func (h *Handler) EnsureBaseExt4(
	ctx context.Context,
	ref, baseKey, digestKey, outImage string,
	parentRef, parentBaseKey string, // ADR-053; empty = legacy path
) (BaseStageResult, error) {
	res, err := h.ensureBaseExt4(ctx, ref, baseKey, digestKey, outImage, parentRef, parentBaseKey)
	if err == nil {
		// ADR-567: keep this node's copy aligned with the shared publication.
		h.rememberStagedBase(ref, baseKey, digestKey)
	}
	return res, err
}

func (h *Handler) ensureBaseExt4(
	ctx context.Context,
	ref, baseKey, digestKey, outImage string,
	parentRef, parentBaseKey string,
) (BaseStageResult, error) {
	if ref == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureBaseExt4: empty ref")
	}
	if baseKey == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureBaseExt4: empty baseKey")
	}
	if digestKey == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureBaseExt4: empty digestKey")
	}

	mp, ok := h.oci.(oci.ManifestPuller)
	if !ok {
		return BaseStageResult{}, fmt.Errorf(
			"imaged: EnsureBaseExt4: puller %T does not implement ManifestPuller", h.oci)
	}

	be, err := h.storageFor()
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: storageFor for base stage: %w", err)
	}
	if err := checkBaseGenerationRoute(be, baseKey, ref); err != nil {
		return BaseStageResult{}, err
	}
	guestInitDigest, err := guestInitBinaryDigest(h.guestInitPath)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: hash guest-init %q: %w", h.guestInitPath, err)
	}
	if resolver, ok := h.oci.(oci.ImageResolver); ok {
		return h.ensureVerifiedBaseExt4(ctx, verifiedBaseRequest{ref: ref, key: baseKey, digestKey: digestKey, out: outImage, parentRef: parentRef, parentKey: parentBaseKey, guestDigest: guestInitDigest, be: be, mp: mp}, resolver)
	}
	if reusesBaseOnly(ctx) {
		return BaseStageResult{}, errBaseNeedsBuild
	}

	// Production base refs are immutable manifest digests. Once a staged
	// artifact records that exact source ref, its current layout and
	// guest-init digest, and a successful scan for the same ref, no registry
	// request is needed to prove that an unchanged release can reuse it.
	// This keeps rolling daemon restarts independent of registry latency while
	// preserving the same local artifact and scan validation gates used by the
	// network-backed skip path below. Tag refs deliberately continue through
	// PullManifest because their target can change between restarts.
	if localRes, ok := h.trySkipPinnedBaseLocally(ctx, be, ref, baseKey, digestKey, outImage, guestInitDigest); ok {
		return localRes, nil
	}

	manifest, err := mp.PullManifest(ctx, ref)
	if err != nil {
		// A node may already have a valid, operator-provisioned base but
		// temporarily lack registry access (for example, during a GHCR
		// outage or while credentials are being rotated). Preserve that
		// installed artifact rather than taking the whole daemon down. The
		// fallback is deliberately limited to an artifact that the storage
		// backend can open; a missing base remains fail-closed below.
		if existingErr := h.validateExistingBaseArtifact(ctx, be, baseKey); existingErr == nil {
			// "Preserve the installed artifact" only makes sense when one is
			// installed. With the registry unreachable AND no local image we
			// cannot stage either, so fail closed on the pull error below
			// rather than reporting a base this node does not have.
			if baseSidecarGuestInitCurrent(ctx, be, digestKey, guestInitDigest) &&
				!h.baseSkipDeclined(be, baseKey, outImage, "registry unreachable") {
				h.log.Warn("imaged: base manifest pull failed; using existing on-disk base image",
					"ref", ref, "key", baseKey, "err", err)
				return BaseStageResult{
					OutImage:   outImage,
					StorageKey: baseKey,
					Skipped:    true,
				}, nil
			}
		} else {
			h.log.Warn("imaged: existing base failed content validation; refusing fallback",
				"ref", ref, "key", baseKey, "err", existingErr)
		}
		return BaseStageResult{}, fmt.Errorf("imaged: pull base manifest %s: %w", ref, err)
	}

	// Idempotency: digest sidecar at digestKey records the config digest
	// the staged ext4 was built from. When it matches, trust the
	// existing artifact — re-fetching tens of MB of layers on every daemon
	// restart would be wasteful and would also race the cold-boot path
	// if a build happened to land mid-stage.
	wantDigest := manifest.Config.Digest
	// Idempotency: trust the digest sidecar. When it matches, the base
	// ext4 is the right artifact — we don't re-stream its bytes here.
	// A bare Get-and-close on baseKey would stream 130 MB through the
	// daemon for nothing; the sidecar is the source of truth. A missing
	// base would surface as Get returning ErrNotFound, which the next
	// cold-boot would also surface — no silent corruption.
	var haveSidecar string
	if haveRC, err := be.Get(ctx, digestKey); err == nil {
		haveBytes, rerr := io.ReadAll(haveRC)
		_ = haveRC.Close()
		if rerr == nil {
			haveSidecar = string(haveBytes)
		}
		if rerr == nil && baseDigestSidecarMatches(string(haveBytes), wantDigest, guestInitDigest) {
			if existingErr := h.validateExistingBaseArtifact(ctx, be, baseKey); existingErr == nil &&
				!h.baseSkipDeclined(be, baseKey, outImage, "digest sidecar match") {
				// A digest match proves the ext4 bytes are current, but
				// older imaged versions could have written the scan sidecar
				// from the legacy compatibility path. Refresh a sidecar that
				// does not record the canonical scan source; once refreshed,
				// subsequent restarts keep the cheap idempotent path.
				scanCurrent := h.scanSidecarSourceCurrent(ctx, be, baseKey, outImage, ref)
				if !scanCurrent {
					if scanErr := h.writeScanSidecar(ctx, baseKey, digestKey, ref, outImage); scanErr != nil {
						h.log.Warn("imaged: refresh grype scan sidecar", "key", wire.ScanKeyForBaseKey(baseKey), "err", scanErr)
					}
				}
				// Older sidecars did not record the immutable manifest ref. Add
				// it after the registry-backed config-digest check so later
				// restarts can take the fully local fast path.
				if _, sourceRef, current := parseBaseDigestSidecar(string(haveBytes), guestInitDigest); current && sourceRef != ref {
					if sidecarErr := h.writeBaseDigestSidecar(ctx, be, digestKey, wantDigest, guestInitDigest, ref); sidecarErr != nil {
						h.log.Warn("imaged: refresh base digest sidecar source ref", "key", digestKey, "err", sidecarErr)
					}
				}
				if markErr := markCachedBaseGeneration(ctx, be, baseKey, digestKey, ref); markErr != nil {
					h.log.Warn("imaged: mark cached base generation", "key", baseKey, "err", markErr)
				}
				return BaseStageResult{
					OutImage:     outImage,
					StorageKey:   baseKey,
					ConfigDigest: wantDigest,
					Skipped:      true,
				}, nil
			} else {
				h.log.Warn("imaged: digest sidecar matched but base failed content validation; rebuilding",
					"key", baseKey, "err", existingErr)
			}
		}
	}

	// Only guest-init changed (the common release): swap PID 1 in the
	// staged artifact rather than rebuilding the userland around it.
	if res, ok := h.tryPatchBaseGuestInit(ctx, be, ref, baseKey, digestKey, outImage, wantDigest, guestInitDigest, haveSidecar); ok {
		return res, nil
	}

	// ADR-053: dispatch on parentRef. The parent-ref branch asks
	// vmmd to loopback-mount the parent ext4 read-only, then
	// hands the mountpoint straight to BuildBaseFromStaging
	// (mkfs.ext4 -d <mountpoint>) — honouring §4.6 and avoiding
	// the per-runtime duplication of the parent userland. The
	// delta OCI layers computed by oci.LayersAboveBase are still
	// consumed here to preserve the OCI-chain composability
	// invariant (the parent's DiffIDs must be an exact prefix of
	// the child's). Empty parentRef stays on the legacy "apply
	// ALL layers" path (builder-base / go124 / go124-alpine /
	// base-debian-parent itself).
	if parentRef != "" {
		return h.ensureBaseExt4ParentRef(ctx, mp, manifest, ref, baseKey, digestKey, outImage, parentRef, parentBaseKey, wantDigest, guestInitDigest, be)
	}

	// --- Legacy "apply ALL layers" path ----------------------------
	// Pre-allocate the readers slice + closers so a partial pull on layer N
	// still closes layers 0..N-1. PullBlob streams the gzipped tarball; we
	// hand it to Builder.BuildBase which copies it through ApplyLayerGz.
	//
	// PullBlob takes a repo like "ghcr.io/poyrazk/builder-base" — the
	// host:port + path with no tag/digest suffix. ParseReference splits
	// the ref for us (same parser the registry client uses internally).
	ociRef, err := oci.ParseReference(ref)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: parse base ref %q: %w", ref, err)
	}
	readers := make([]io.Reader, 0, len(manifest.Layers))
	closers := make([]io.ReadCloser, 0, len(manifest.Layers))
	for _, l := range manifest.Layers {
		body, err := mp.PullBlob(ctx, ociRef.Registry+"/"+ociRef.Repository, l.Digest)
		if err != nil {
			for _, c := range closers {
				_ = c.Close()
			}
			return BaseStageResult{}, fmt.Errorf("imaged: pull base layer %s: %w", l.Digest, err)
		}
		readers = append(readers, body)
		closers = append(closers, body)
	}
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	res, err := h.builder.BuildBase(ctx, rootfs.BaseBuildInput{
		Layers:        readers,
		Storage:       be,
		StorageKey:    baseKey,
		GuestInitPath: h.guestInitPath,
		SetuidPaths:   baseSetuidPaths(baseKey),
	})
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: build base ext4: %w", err)
	}
	if err := h.validateBaseArtifact(ctx, be, baseKey); err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: validate base ext4 %q: %w", baseKey, err)
	}
	if err := h.writeBaseContentSidecar(ctx, be, baseKey); err != nil {
		h.log.Warn("imaged: write base content sidecar", "key", baseKey, "err", err)
	}

	if err := h.writeBaseDigestSidecar(ctx, be, digestKey, wantDigest, guestInitDigest, ref); err != nil {
		h.log.Warn("imaged: write base digest sidecar", "err", err)
	}
	if err := h.writeScanSidecar(ctx, baseKey, digestKey, ref, outImage); err != nil {
		h.log.Warn("imaged: write grype scan sidecar",
			"key", wire.ScanKeyForBaseKey(baseKey), "err", err)
	}

	h.log.Info("imaged: staged builder base",
		"ref", ref, "key", res.ImageKey, "size_bytes", res.SizeBytes,
		"digest", wantDigest)

	return BaseStageResult{
		OutImage:     outImage,
		StorageKey:   res.ImageKey,
		ConfigDigest: wantDigest,
	}, nil
}

// writeBaseDigestSidecar writes the per-base config-digest and base layout
// sidecar at digestKey. Extracted from the legacy EnsureBaseExt4
// path so the parent-ref branch can call the same helper
// (ADR-053). The sidecar is the source of truth for the
// "did this base already stage?" check — re-fetching tens of
// MB of layers on every daemon restart would be wasteful.
func (h *Handler) writeBaseDigestSidecar(ctx context.Context, be storage.StorageBackend, digestKey, wantDigest, guestInitDigest, sourceRef string) error {
	value := baseDigestSidecarValueWithSource(wantDigest, guestInitDigest, sourceRef)
	if err := putSharedBaseSidecar(ctx, be, digestKey, []byte(value)); err != nil {
		return fmt.Errorf("imaged: write digest sidecar %q: %w", digestKey, err)
	}
	return nil
}

// sharedBaseSidecarConflictBackoff spaces the writes putSharedBaseSidecar
// makes after a concurrent-write conflict.
var sharedBaseSidecarConflictBackoff = []time.Duration{250 * time.Millisecond, time.Second}

// putSharedBaseSidecar writes a small sidecar (digest, scan, content) of a
// shared runtime base. Builds on several nodes stage one base at the same
// time, and OVH refuses a write while another writer's conditional write of
// the key is in flight (409 OperationAborted, storage.ErrWriteConflict): prod
// hunts r26 and r27 each failed one app of a 3-service Compose deploy, on the
// digest and then the scan sidecar. The refused attempt published nothing,
// so it writes again after a short wait, at most twice.
func putSharedBaseSidecar(ctx context.Context, be storage.StorageBackend, key string, body []byte) error {
	err := be.Put(ctx, key, bytes.NewReader(body))
	for _, wait := range sharedBaseSidecarConflictBackoff {
		if !errors.Is(err, storage.ErrWriteConflict) {
			return err
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		err = be.Put(ctx, key, bytes.NewReader(body))
	}
	return err
}

func baseDigestSidecarValue(configDigest string) string {
	return configDigest + "\n" + baseLayoutVersion
}

func baseDigestSidecarValueWithGuestInit(configDigest, guestInitDigest string) string {
	value := baseDigestSidecarValue(configDigest)
	if guestInitDigest != "" {
		value += "\nguest-init-sha256=" + guestInitDigest
	}
	return value
}

func baseDigestSidecarValueWithSource(configDigest, guestInitDigest, sourceRef string) string {
	value := baseDigestSidecarValueWithGuestInit(configDigest, guestInitDigest)
	if sourceRef != "" {
		value += "\n" + baseSourceRefPrefix + sourceRef
	}
	return value
}

func baseDigestSidecarMatches(have, want, guestInitDigest string) bool {
	configDigest, _, current := parseBaseDigestSidecar(have, guestInitDigest)
	return current && configDigest == want
}

// parseBaseDigestSidecar validates the local parts of the base freshness
// contract without needing the remote manifest. sourceRef is empty for legacy
// sidecars; the local fast path may upgrade those when the persistent scan
// sidecar already binds the artifact to the exact immutable ref.
func parseBaseDigestSidecar(have, guestInitDigest string) (configDigest, sourceRef string, current bool) {
	lines := strings.Split(strings.TrimSpace(have), "\n")
	if len(lines) < 2 || lines[1] != baseLayoutVersion {
		return "", "", false
	}
	parsedDigest, err := oci.ParseReference("local.invalid/base@" + lines[0])
	if err != nil || parsedDigest.Digest != lines[0] {
		return "", "", false
	}

	next := 2
	if guestInitDigest != "" {
		if len(lines) <= next || lines[next] != "guest-init-sha256="+guestInitDigest {
			return "", "", false
		}
		next++
	}
	if len(lines) > next {
		if len(lines) != next+1 || !strings.HasPrefix(lines[next], baseSourceRefPrefix) {
			return "", "", false
		}
		sourceRef = strings.TrimPrefix(lines[next], baseSourceRefPrefix)
		if sourceRef == "" || strings.ContainsAny(sourceRef, "\r\n\x00") {
			return "", "", false
		}
	}
	return lines[0], sourceRef, true
}

func (h *Handler) trySkipPinnedBaseLocally(
	ctx context.Context,
	be storage.StorageBackend,
	ref, baseKey, digestKey, outImage, guestInitDigest string,
) (BaseStageResult, bool) {
	parsedRef, err := oci.ParseReference(ref)
	if err != nil || parsedRef.Digest == "" {
		return BaseStageResult{}, false
	}
	digestRC, err := be.Get(ctx, digestKey)
	if err != nil {
		return BaseStageResult{}, false
	}
	haveBytes, readErr := io.ReadAll(digestRC)
	closeErr := digestRC.Close()
	if readErr != nil || closeErr != nil {
		return BaseStageResult{}, false
	}
	configDigest, sourceRef, current := parseBaseDigestSidecar(string(haveBytes), guestInitDigest)
	if !current || (sourceRef != "" && sourceRef != ref) {
		return BaseStageResult{}, false
	}
	if err := h.validateExistingBaseArtifact(ctx, be, baseKey); err != nil {
		return BaseStageResult{}, false
	}
	// Sidecar evidence can outlive the artifact it describes. Refuse the
	// fully-local fast path when the node has no image to show for it.
	if h.baseSkipDeclined(be, baseKey, outImage, "pinned-ref local evidence") {
		return BaseStageResult{}, false
	}
	if !h.scanSidecarSourceCurrent(ctx, be, baseKey, outImage, ref) {
		return BaseStageResult{}, false
	}
	if sourceRef == "" {
		// A successful persistent scan sidecar already records the exact
		// immutable image ref and canonical local artifact path. Use that
		// evidence to upgrade a legacy digest sidecar without paying one
		// final registry round trip during rollout.
		if sidecarErr := h.writeBaseDigestSidecar(ctx, be, digestKey, configDigest, guestInitDigest, ref); sidecarErr != nil {
			h.log.Warn("imaged: upgrade legacy base digest sidecar source ref", "key", digestKey, "err", sidecarErr)
		}
	}
	if markErr := markCachedBaseGeneration(ctx, be, baseKey, digestKey, ref); markErr != nil {
		h.log.Warn("imaged: mark cached base generation", "key", baseKey, "err", markErr)
	}
	h.log.Info("imaged: reused pinned base from local evidence",
		"ref", ref, "key", baseKey, "digest", configDigest)
	return BaseStageResult{
		OutImage:     outImage,
		StorageKey:   baseKey,
		ConfigDigest: configDigest,
		Skipped:      true,
	}, true
}

func baseSidecarGuestInitCurrent(ctx context.Context, be storage.StorageBackend, digestKey, guestInitDigest string) bool {
	if guestInitDigest == "" {
		return true
	}
	rc, err := be.Get(ctx, digestKey)
	if err != nil {
		return false
	}
	defer func() { _ = rc.Close() }()
	have, err := io.ReadAll(rc)
	if err != nil {
		return false
	}
	wantLine := "guest-init-sha256=" + guestInitDigest
	for _, line := range strings.Split(string(have), "\n") {
		if line == wantLine {
			return true
		}
	}
	return false
}

// guestInitBinaryDigest is part of the base freshness key. The guest-init
// binary is injected as /sbin/init after the OCI layers are applied, so an OCI
// config digest alone cannot prove that an existing ext4 contains the current
// boot contract. Empty paths preserve the low-level test/legacy caller shape;
// production always resolves a non-empty release path.
func guestInitBinaryDigest(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	f, err := os.OpenFile(path, os.O_RDONLY, 0) // #nosec G304 -- path is the daemon's configured guest-init binary.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// ensureBaseExt4ParentRef is the ADR-053 staging path: ask vmmd
// to mount the parent ext4 read-only, bind it under an empty
// overlay upper dir as the lower layer, apply ONLY the runtime
// delta OCI layers (oci.LayersAboveBase) onto the upper dir, then
// run mkfs.ext4 -d against the merged overlay view. The parent
// userland is never copied — the merged overlay is only as large
// as the delta layers (~50 MB for the node/python runtimes vs
// ~280 MB for the full debian userland).
//
// §4.6 honoured: drive0 = parent ext4, drive1 = per-app layer
// (in this branch: a per-runtime delta layer) — the staging-time
// composition is an overlayfs mirror of the runtime-time
// composition that guest-init performs across drive0+drive1.
//
// Pre-conditions:
//   - parentRef is non-empty; parentBaseKey is the staged
//     parent's StorageBackend key (e.g.
//     "base/runner-base-debian-parent-amd64.ext4"). The parent
//     must already be staged via EnsureBases (the loop stages
//     RuntimeDebianParent at index 0 so this precondition holds
//     for every child row that follows).
//   - h.vmmClient is wired (cmd/imaged calls WithVMMClient at
//     startup). Fail loud if nil — the legacy "apply all layers"
//     path stays operational without a client, but the parent-ref
//     path requires vmmd to run the loopback mount.
//
// Failure modes (all surfaced as wrapped errors so cmd/imaged's
// EnsureBases loop can abort cleanly):
//   - parent base not yet staged: vmmClient.MountParentExt4ReadOnly
//     returns vmmdmount.ErrNotFound → wrapped here.
//   - vmmd down or unreachable: dial error.
//   - delta resolution fails (LayersAboveBase reports the parent's
//     DiffIDs aren't a prefix of the runtime's): re-wrap the
//     sentinel so the operator sees the OCI-chain composability
//     invariant failure (the load-bearing ADR-053 invariant —
//     a Dockerfile that drifts to `FROM scratch + COPY` would
//     surface here).
func (h *Handler) ensureBaseExt4ParentRef(
	ctx context.Context,
	mp oci.ManifestPuller,
	manifest oci.Manifest,
	ref, baseKey, digestKey, outImage string,
	parentRef, parentBaseKey, wantDigest, guestInitDigest string,
	be storage.StorageBackend,
) (BaseStageResult, error) {
	if h.vmmClient == nil {
		return BaseStageResult{}, fmt.Errorf(
			"imaged: EnsureBaseExt4 (parent-ref): no VMMClient wired (run WithVMMClient in cmd/imaged; ADR-053)")
	}

	// Pull + parse the runtime config to get DiffIDs. The runtime
	// manifest is already in hand (EnsureBaseExt4 pulled it).
	ociRef, err := oci.ParseReference(ref)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: parse runtime ref %q: %w", ref, err)
	}
	runtimeCfg, err := h.pullConfig(ctx, mp, ociRef.Registry+"/"+ociRef.Repository, manifest.Config.Digest, nil)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: pull runtime config: %w", err)
	}

	// Pull + parse the parent config so we can compute the delta.
	parentManifest, err := mp.PullManifest(ctx, parentRef)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: pull parent manifest %s: %w", parentRef, err)
	}
	parentOCI, err := oci.ParseReference(parentRef)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: parse parent ref %q: %w", parentRef, err)
	}
	parentCfg, err := h.pullConfig(ctx, mp, parentOCI.Registry+"/"+parentOCI.Repository, parentManifest.Config.Digest, nil)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: pull parent config: %w", err)
	}

	// Load-bearing invariant: parent's DiffIDs MUST be an exact
	// prefix of runtime's. If they aren't, the staging-time
	// composition can't apply the delta layers on top of the
	// parent ext4 (LayersAboveBase returns ErrNotPrefix). The
	// failure message names the ADR so an operator chasing a
	// `FROM scratch + COPY` regression sees the root cause in
	// the log. An empty delta IS valid (a child whose DiffIDs
	// exactly equal the parent's would just be the parent) —
	// such a row would be the parent itself and never reaches
	// the parent-ref branch, so we don't need to handle it here.
	delta, err := oci.LayersAboveBase(parentCfg.DiffIDs, runtimeCfg.DiffIDs)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf(
			"imaged: parent-ref delta (ADR-053): %w "+
				"(parent_ref=%s parent_diff_ids=%d runtime_ref=%s runtime_diff_ids=%d)",
			err, parentRef, len(parentCfg.DiffIDs), ref, len(runtimeCfg.DiffIDs))
	}

	// Map runtime DiffIDs → compressed-blob descriptors (same shape
	// as aboveBaseLayers in pkg/imaged/handler.go).
	if len(manifest.Layers) != len(runtimeCfg.DiffIDs) {
		return BaseStageResult{}, fmt.Errorf(
			"imaged: parent-ref layer count mismatch: manifest=%d config=%d",
			len(manifest.Layers), len(runtimeCfg.DiffIDs))
	}

	// Ask vmmd to mount the parent ext4 and copy its contents into a shared
	// ordinary-file staging tree. Mount visibility is scoped to vmmd's service
	// namespace, so returning a mountpoint and asking imaged to read it is not
	// sufficient. vmmd owns the short-lived mount and releases it before this
	// call returns.
	staging, err := rootfs.MkdirBaseStaging()
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: parent-ref staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	if err := h.vmmClient.MaterializeParentExt4(ctx, parentBaseKey, staging); err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: materialize parent ext4 %q: %w", parentBaseKey, err)
	}

	// Apply the delta layers directly to the materialized parent tree. Each
	// layer is streamed via rootfs.ApplyLayerGz
	// directly — the legacy path collects readers into a slice
	// and hands them to BuildBase, but the parent-ref path
	// applies layers in-place (BuildBaseFromStaging doesn't read
	// BaseBuildInput.Layers — see pkg/rootfs/build_base.go).
	closers := make([]io.ReadCloser, 0, len(delta))
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()
	for i := range delta {
		desc := manifest.Layers[len(parentCfg.DiffIDs)+i]
		rc, err := mp.PullBlob(ctx, ociRef.Registry+"/"+ociRef.Repository, desc.Digest)
		if err != nil {
			return BaseStageResult{}, fmt.Errorf("imaged: parent-ref pull blob %s: %w", desc.Digest, err)
		}
		closers = append(closers, rc)
		if err := rootfs.ApplyLayerGz(staging, rc); err != nil {
			return BaseStageResult{}, fmt.Errorf("imaged: parent-ref apply delta layer %s: %w", desc.Digest, err)
		}
	}

	res, err := h.builder.BuildBaseFromStaging(ctx, staging, rootfs.BaseBuildInput{
		Storage:       be,
		StorageKey:    baseKey,
		GuestInitPath: h.guestInitPath,
		SetuidPaths:   baseSetuidPaths(baseKey),
	})
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: parent-ref build base ext4: %w", err)
	}
	if err := h.validateBaseArtifact(ctx, be, baseKey); err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: validate parent-ref base ext4 %q: %w", baseKey, err)
	}
	if err := h.writeBaseContentSidecar(ctx, be, baseKey); err != nil {
		h.log.Warn("imaged: write base content sidecar", "key", baseKey, "err", err)
	}

	if err := h.writeBaseDigestSidecar(ctx, be, digestKey, wantDigest, guestInitDigest, ref); err != nil {
		h.log.Warn("imaged: write base digest sidecar", "err", err)
	}
	if err := h.writeScanSidecar(ctx, baseKey, digestKey, ref, outImage); err != nil {
		h.log.Warn("imaged: write grype scan sidecar",
			"key", wire.ScanKeyForBaseKey(baseKey), "err", err)
	}

	h.log.Info("imaged: staged runtime base (parent-ref)",
		"ref", ref, "parent_ref", parentRef,
		"key", res.ImageKey, "size_bytes", res.SizeBytes,
		"delta_layers", len(delta), "digest", wantDigest)

	return BaseStageResult{
		OutImage:     outImage,
		StorageKey:   res.ImageKey,
		ConfigDigest: wantDigest,
	}, nil
}

func (h *Handler) validateBaseArtifact(ctx context.Context, be storage.StorageBackend, baseKey string) error {
	if h.baseArtifactValidator == nil {
		return nil
	}
	resolver, ok := be.(storage.LocalPathResolver)
	if !ok {
		// Remote backends do not expose a host path. Their content-addressed
		// Get operation and publisher integrity checks remain authoritative;
		// local ext4 inspection is only meaningful on a node filesystem.
		return nil
	}
	path, exists, err := resolver.LocalPath(baseKey)
	if err != nil {
		return fmt.Errorf("resolve local path: %w", err)
	}
	if !exists || path == "" {
		return fmt.Errorf("base artifact %q has no local path", baseKey)
	}
	return h.baseArtifactValidator(ctx, path, requiredBaseArtifactPaths(baseKey))
}

// validateExistingBaseArtifact proves that a staged base still exists before
// taking the digest-sidecar skip path. Prefer LocalPath when the backend can
// expose one: calling Get on a read-through cache materializes the entire ext4
// into the cache, even when its parent already stores the canonical local file.
// Runtime bases are hundreds of MiB, so that redundant copy can dominate every
// imaged restart and evict otherwise useful cache entries.
func (h *Handler) validateExistingBaseArtifact(ctx context.Context, be storage.StorageBackend, baseKey string) error {
	if resolver, ok := be.(storage.LocalPathResolver); ok {
		path, exists, err := resolver.LocalPath(baseKey)
		if err != nil {
			return fmt.Errorf("resolve existing base path: %w", err)
		}
		if exists && path != "" {
			if _, err := os.Stat(path); err != nil {
				return fmt.Errorf("stat existing base %q: %w", baseKey, err)
			}
			if h.baseArtifactValidator == nil {
				return nil
			}
			return h.baseArtifactValidator(ctx, path, requiredBaseArtifactPaths(baseKey))
		}
	}

	rc, err := be.Get(ctx, baseKey)
	if err != nil {
		return err
	}
	if err := rc.Close(); err != nil {
		return fmt.Errorf("close existing base %q: %w", baseKey, err)
	}
	return h.validateBaseArtifact(ctx, be, baseKey)
}

// localBaseImageReady proves that a skip would hand back an artifact the
// consumer can actually open on THIS node.
//
// Every skip path returns BaseStageResult{OutImage: outImage, Skipped: true},
// which asserts a usable base is present. validateExistingBaseArtifact alone
// does not establish that: when the backend is not a LocalPathResolver (or
// resolves no local copy) it falls through to be.Get(baseKey), which proves
// only that the object is *fetchable from the backend* — a remote object store
// answers that happily while the node's filesystem holds nothing.
//
// Observed in production on 2026-09-12: imaged logged "reused pinned base from
// local evidence" and "imaged ready" with
// builder_base_path=/srv/fc/base/builder-base.ext4 and
// builder_base_skipped=true, on a host where neither that path nor the
// canonical base/runner-builder-amd64.ext4 existed anywhere. The base had been
// wiped while the backend's copy and the sidecars survived, so every restart
// re-confirmed evidence for an artifact that was gone, and the next build would
// have failed on a missing drive0.
//
// Resolution order mirrors scanSourceForBase and vmmd's publishedLocalPath: the
// backend's local path for baseKey when it has one, otherwise the legacy
// outImage path. An empty outImage with no resolvable local path means the
// caller consumes the artifact straight from the backend (the shape every
// unit test uses), so there is nothing local to require.
func (h *Handler) localBaseImageReady(be storage.StorageBackend, baseKey, outImage string) error {
	if resolver, ok := be.(storage.LocalPathResolver); ok {
		path, exists, err := resolver.LocalPath(baseKey)
		if err == nil && exists && path != "" {
			// validateExistingBaseArtifact already stats this path.
			return nil
		}
	}
	if outImage == "" {
		return nil
	}
	info, err := os.Stat(outImage)
	if err != nil {
		return fmt.Errorf("stat staged base %q: %w", outImage, err)
	}
	if info.IsDir() {
		return fmt.Errorf("staged base %q is a directory, not an image", outImage)
	}
	if info.Size() == 0 {
		return fmt.Errorf("staged base %q is empty", outImage)
	}
	return nil
}

// baseSkipDeclined logs why a skip was refused and reports whether the caller
// must restage. Keeping it in one place means the "evidence says yes, disk says
// no" case is always visible in the daemon log rather than inferred from a
// later build failure.
func (h *Handler) baseSkipDeclined(be storage.StorageBackend, baseKey, outImage, reason string) bool {
	if err := h.localBaseImageReady(be, baseKey, outImage); err != nil {
		h.log.Warn("imaged: staged base is missing locally; restaging instead of skipping",
			"key", baseKey, "out_image", outImage, "evidence", reason, "err", err)
		return true
	}
	return false
}

// mountOverlayFn / umountOverlayFn (the package-level test seams)
// were removed in DEPLOY-1 (review B2). imaged's parent-ref
// stage now calls h.vmmClient.MountOverlayParent /
// .UmountOverlayParent directly, parallel to the existing
// h.vmmClient.MountParentExt4ReadOnly dispatch. The test seam
// is now the Handler's WithVMMClient setter; tests wire a
// fakeVMMClient (vmmclient.go:265) instead of swapping a
// package var. The pre-DEPLOY-1 closure form layered a
// defaultVMMClient package global on top of WithVMMClient, but
// cmd/imaged never wired the global — production silently
// nil-dereffed. The Handler-scoped form closes that gap
// without any new global state.
//
// Why vmmd RPC, not the previous local unix.Mount(2) syscall:
// before DEPLOY-1, imaged ran with
// AmbientCapabilities=cap_sys_admin and issued
// unix.Mount("overlay", ...) itself. That violated the
// CLAUDE.md invariant "vmmd is the only root component that
// mounts filesystems" — the unit-file edit was a silent
// regression caught only when five days of failed cd-controlplane
// deploys (2026-08-04 → 2026-08-05) traced back to
// AmbientCapabilities=cap_sys_admin + a host /tmp that turned
// out to be ext4 (the kernel's overlayfs tmpfile contract
// rejects ext4 upperdirs with "upper fs does not support
// tmpfile"). DEPLOY-1 erases that path: imaged now sends a
// MountOverlayParent gRPC to vmmd, vmmd issues the syscall,
// and imaged's systemd unit can drop AmbientCapabilities=
// entirely (ADR-075). imaged no longer needs CAP_SYS_ADMIN.

// writeScanSidecar runs a Grype scan of the staged base ext4 and
// writes the per-severity finding counts to the scan sidecar
// (issue #299). The sidecar is keyed by wire.ScanKeyForBaseKey so
// vmmd's bringUpScanCheck can find it at boot. Fail-closed: a scan
// error or nil findings writes a CRITICAL=9999 placeholder so
// vmmd refuses to boot any un-scanned artifact.
//
// `ref` is the OCI ref the base ext4 was pulled from (recorded in
// the sidecar's `image` field for dashboard traceability — a
// customer looking at `vmmd_trivy_image_vulns_total{image=...}`
// needs to see the registry ref, not the local staging path).
// `outImage` is the filesystem path Grype's `dir:` source walks.
// Passing the OCI ref to `dir:` was the original implementation;
// Grype's `dir:` source is filesystem-only and rejected registry
// refs, which tripped the fail-closed branch on every staged
// base (Critical #1 of the PR #385 review). The mapped path
// is recorded in the sidecar's `image` field for dashboard
// traceability.
func (h *Handler) writeScanSidecar(ctx context.Context, baseKey, digestKey, ref, outImage string) error {
	be, err := h.storageFor()
	if err != nil {
		return fmt.Errorf("imaged: writeScanSidecar storageFor: %w", err)
	}
	// Scan the artifact that was actually published under baseKey. The
	// legacy outImage argument still points at /srv/fc/base/builder-base.ext4
	// on current hosts, while the canonical storage key is
	// base/runner-builder-<arch>.ext4. Using outImage in that layout made
	// imaged write a sidecar for the new artifact from an older compatibility
	// file, so vmmd rejected a clean builder with stale CRITICAL findings.
	scanSource, err := scanSourceForBase(be, baseKey, outImage)
	if err != nil {
		return err
	}
	findings, scanErr := h.runGrype(ctx, scanSource)
	scanFailed := scanErr != nil || findings == nil
	if scanFailed {
		h.log.Warn("imaged: grype scan failed; writing fail-closed sidecar",
			"ref", ref, "err", scanErr)
		// CRITICAL=9999 (and the other buckets set to 9999 as well)
		// ensures vmmd's bringUpScanCheck fails closed on every
		// severity, not just CRITICAL. A future admission policy
		// could distinguish "CRITICAL known-bad" from "no scan
		// at all" via the Findings field — for now, both collapse
		// to "refuse to boot".
		findings = &ScanResult{
			SeverityCounts: SeverityCounts{
				Critical: wire.BaseScanFailedCount, High: wire.BaseScanFailedCount, Medium: wire.BaseScanFailedCount,
				Low: wire.BaseScanFailedCount, Unknown: 0,
			},
		}
	}
	fixAvailableFindings := findings.fixAvailableToMap()
	if scanFailed {
		// A scanner failure must remain fail closed under the admission
		// policy as well as in the total counts. The synthetic 9999 values
		// have no Vulnerability rows from which fix availability can be
		// derived, so copy the placeholder counts explicitly.
		fixAvailableFindings = findings.toMap()
	}
	scannedAt := time.Now().UTC()
	scanBlob, err := json.Marshal(struct {
		Image                string         `json:"image"`
		Source               string         `json:"source"`
		Findings             map[string]int `json:"findings"`
		FixAvailableFindings map[string]int `json:"fix_available_findings"`
		ScannedAt            time.Time      `json:"scanned_at"`
		FixableCriticalSince *time.Time     `json:"fixable_critical_since,omitempty"`
	}{
		Image:                ref,
		Source:               scanSource,
		Findings:             findings.toMap(),
		FixAvailableFindings: fixAvailableFindings,
		ScannedAt:            scannedAt,
		FixableCriticalSince: fixableCriticalSince(ctx, be, baseKey, ref, fixAvailableFindings[SeverityCritical], scannedAt),
	})
	if err != nil {
		return fmt.Errorf("imaged: marshal scan sidecar: %w", err)
	}
	scanKey := wire.ScanKeyForBaseKey(baseKey)
	if err := putSharedBaseSidecar(ctx, be, scanKey, scanBlob); err != nil {
		return fmt.Errorf("imaged: write scan sidecar %q: %w", scanKey, err)
	}
	if err := markCachedBaseGeneration(ctx, be, baseKey, digestKey, ref); err != nil {
		return err
	}
	return nil
}

func markCachedBaseGeneration(ctx context.Context, be storage.StorageBackend, baseKey, digestKey, generation string) error {
	// The base marker is the commit record consumed by vmmd. Mark the two
	// sidecars first so observing the base generation also means every local
	// artifact needed to validate it is protected from cache eviction.
	for _, key := range []string{digestKey, wire.ScanKeyForBaseKey(baseKey), baseKey} {
		cache, cacheKey, err := storage.CacheBackendForKey(be, key)
		if err != nil {
			return err
		}
		if cache == nil {
			continue
		}
		err = cache.MarkGeneration(cacheKey, generation)
		if errors.Is(err, os.ErrNotExist) {
			// Another node published this artifact to the shared store and
			// this node never read it (a fresh node joining a fleet whose
			// bucket already holds the base): read it through, which fills
			// the cache, then mark it.
			if fillErr := fillCache(ctx, be, key); fillErr != nil {
				return fmt.Errorf("imaged: mark cached base generation %q: fill cache: %w", key, fillErr)
			}
			err = cache.MarkGeneration(cacheKey, generation)
		}
		if err != nil {
			return fmt.Errorf("imaged: mark cached base generation %q: %w", key, err)
		}
	}
	return nil
}

// fillCache reads key through be so a read-through cache holds it.
func fillCache(ctx context.Context, be storage.StorageBackend, key string) error {
	rc, err := be.Get(ctx, key)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(io.Discard, rc)
	if closeErr := rc.Close(); copyErr == nil {
		copyErr = closeErr
	}
	return copyErr
}

// scanSourceForBase resolves the path Grype should inspect. Local storage
// exposes the canonical path for baseKey; remote storage falls back to the
// compatibility outImage supplied by the caller.
func scanSourceForBase(be storage.StorageBackend, baseKey, outImage string) (string, error) {
	if resolver, ok := be.(storage.LocalPathResolver); ok {
		if localPath, localOK, pathErr := resolver.LocalPath(baseKey); pathErr != nil {
			return "", fmt.Errorf("imaged: resolve scan source %q: %w", baseKey, pathErr)
		} else if localOK {
			return localPath, nil
		}
	}
	return outImage, nil
}

// scanSidecarSourceCurrent identifies sidecars produced by the canonical
// scan path. Sidecars written before the source field was added are treated
// as stale and refreshed once, which repairs existing installations after
// the storage-key migration without rescanning every clean base forever.
// Fail-closed scanner-error placeholders are also stale: once the operator
// repairs the scanner database or binary, the next imaged restart must be
// able to replace CRITICAL=9999 rather than preserving a transient outage as
// a permanent boot refusal.
func (h *Handler) scanSidecarSourceCurrent(ctx context.Context, be storage.StorageBackend, baseKey, outImage, ref string) bool {
	source, err := scanSourceForBase(be, baseKey, outImage)
	if err != nil {
		return false
	}
	rc, err := be.Get(ctx, wire.ScanKeyForBaseKey(baseKey))
	if err != nil {
		return false
	}
	defer func() { _ = rc.Close() }()
	var sidecar struct {
		Image                string         `json:"image"`
		Source               string         `json:"source"`
		Findings             map[string]int `json:"findings"`
		FixAvailableFindings map[string]int `json:"fix_available_findings"`
	}
	if err := json.NewDecoder(rc).Decode(&sidecar); err != nil {
		return false
	}
	if sidecar.Findings[SeverityCritical] >= wire.BaseScanFailedCount {
		return false
	}
	// Sidecars written before the runtime gate matched CI's --only-fixed
	// policy do not carry this field. Refresh them so vmmd never has to
	// guess whether a critical finding is actionable.
	if sidecar.FixAvailableFindings == nil {
		return false
	}
	return sidecar.Image == ref && sidecar.Source != "" && sidecar.Source == source
}

// RuntimeBaseRef pairs a runtime id with its default OCI ref and the
// env-var name an operator may use to override that ref with a digest-
// pinned value. Used by DefaultRuntimeBaseRefs to drive imaged's
// startup auto-stage loop (Tier 1 PR 2, ADR-052).
type RuntimeBaseRef struct {
	// Runtime is the apps.runtime constant the function deploy stores
	// in the database (e.g. "node24"). It is also the base key's path
	// component: storagekey.BaseForArch(runtime, arch) →
	// "base/runner-<runtime>-<arch>.ext4".
	Runtime string
	// Ref is the default OCI ref for the runtime base. The `:latest`
	// default is correct for dev (a fresh box auto-pulls whatever the
	// registry currently serves); production must override via
	// EnvOverride because a deploy keyed to today's `:latest` will
	// silently resolve to tomorrow's image on the next cold-boot.
	Ref string
	// EnvOverride is the operator-facing env-var name (e.g.
	// "FAAS_DEPLOY_BASE_REF_NODE24"). When the env var is set the
	// override MUST be digest-pinned (oci.ParseReference.Digest != "")
	// — a tag-only override aborts imaged's startup loop with a
	// fail-loud error, the same posture the deploy-base-ref gate uses
	// in cmd/imaged/main.go.
	EnvOverride string
	// ParentRef (ADR-053) is the OCI ref of the staging-only parent
	// runtime this row's base composes on top of. Empty for rows on
	// the legacy "apply all layers" path (builder-base, go124,
	// go124-alpine, base-minimal). When set, EnsureBaseExt4 takes
	// the parent-ref branch: ask vmmd to mount the parent ext4,
	// cp -a its tree into a fresh staging dir, apply ONLY the
	// delta OCI layers, and mkfs. The parent runtime's row
	// (ParentRef="") is staged first so children always find a
	// valid parent.
	ParentRef string
}

// DefaultRuntimeBaseRefs is the canonical runtime → OCI-base mapping
// for every supported function runtime. The table is the Tier 1 PR 2
// analog of the older FAAS_BUILDER_BASE_REF knob: a single seeded map
// replaces the per-runtime staging recipe. Adding a new runtime means
// adding a row here, mirroring the matrix pins at
// pkg/imaged/handler_test.go (TestBaseRefFor_Runtimes /
// TestBuildFunctionLayer_Runtimes / TestMissingRunnerFailsLoud).
//
// go124-alpine shares the go124 runner shim but is on a different
// base image (musl vs glibc). It gets its own row because the OCI
// ref is distinct (BaseRefGo124Alpine) and the staged ext4 sits under
// its own key (`base/runner-go124-alpine-<arch>.ext4`), even though
// the build/run path at function-deploy time reuses go124's runner
// binary.
//
// ADR-053: the Debian-backed Node 24 and Python 3.12 rows declare ParentRef:
// BaseRefDebianParent. Node 22 is standalone on Alpine, and Python 3.13 is
// standalone on Wolfi; neither OCI chain can compose over the Debian parent.
// Those full chains use the legacy (parentRef="") path. The shared parent is
// staged first (index 0) so a parent re-stage failure aborts the loop
// before any child is attempted — half-staged fleet is worse
// than refuse. The parent row's ParentRef is "" (legacy path:
// apply ALL its layers, no composition).
var DefaultRuntimeBaseRefs = []RuntimeBaseRef{
	{Runtime: RuntimeDebianParent, Ref: BaseRefDebianParent, EnvOverride: "FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT"},
	// Node22 uses the Alpine/musl image and cannot share the Debian/glibc
	// parent. Keep it on the full-chain path until a musl-specific parent is
	// introduced; this is a deliberate security/runtime-compatibility split.
	{Runtime: RuntimeNode22, Ref: BaseRefNode22, EnvOverride: "FAAS_DEPLOY_BASE_REF_NODE22"},
	{Runtime: RuntimePython312, Ref: BaseRefPython312, EnvOverride: "FAAS_DEPLOY_BASE_REF_PYTHON312", ParentRef: BaseRefDebianParent},
	{Runtime: RuntimeGo124, Ref: BaseRefGo124, EnvOverride: "FAAS_DEPLOY_BASE_REF_GO124"},
	{Runtime: RuntimeGo124Alpine, Ref: BaseRefGo124Alpine, EnvOverride: "FAAS_DEPLOY_BASE_REF_GO124_ALPINE"},
	{Runtime: RuntimeNode24, Ref: BaseRefNode24, EnvOverride: "FAAS_DEPLOY_BASE_REF_NODE24", ParentRef: BaseRefDebianParent},
	{Runtime: RuntimePython313, Ref: BaseRefPython313, EnvOverride: "FAAS_DEPLOY_BASE_REF_PYTHON313"},
}

// EnsureBasesResult reports what EnsureBases did for a single runtime
// row. Used by the imaged-ready log line so the §12 dashboard sees a
// per-runtime summary at startup (skip vs rebuild, observed digest).
type EnsureBasesResult struct {
	Producer state.BaseImageProducer `json:"-"`
	// Runtime is the apps.runtime constant the row belongs to.
	Runtime string
	// Ref is the OCI ref that was actually staged (defaults from the
	// table, overridden via EnvOverride when set).
	Ref string
	// ConfigDigest is the OCI config digest the staged ext4 was built
	// from (empty only when the row was rejected pre-stage, e.g. a
	// non-digest EnvOverride).
	ConfigDigest string
	// Skipped is true when the digest sidecar matched and the
	// existing artifact was left untouched.
	Skipped bool
}

// EnsureBases iterates DefaultRuntimeBaseRefs and stages every runtime
// base at imaged startup, mirroring the builder-base auto-stage that
// pre-dates this PR. The first non-skip, non-EnvOverride-validate
// failure aborts the loop — half-staged fleet is worse than refuse,
// because a partial staging of N-1 runtimes would silently omit one
// runtime on the customer's first wake.
//
// Per-row idempotency and digest-pin handling is identical to the
// builder-base path: the digest sidecar short-circuits rebuilds when
// the OCI ref is unchanged (digest match → Skipped=true), and an
// operator EnvOverride set to a tag-only ref (no `Digest` in
// oci.ParseReference) fails loud before any layer is pulled.
//
// The legacy pre-PR operator recipe ("docker build + mkfs.ext4 + scp
// to /srv/fc/base/runner-<rt>.ext4") is preserved by docs/runtimes/*.md
// for boxes that haven't upgraded imaged yet — the auto-stage path is
// strictly additive.
func (h *Handler) EnsureBases(ctx context.Context, arch string, refs []RuntimeBaseRef, envLookup func(string) string) ([]EnsureBasesResult, error) {
	if arch == "" {
		return nil, errors.New("imaged: EnsureBases: empty arch")
	}
	if len(refs) == 0 {
		return nil, nil
	}
	if envLookup == nil {
		envLookup = os.Getenv
	}
	out := make([]EnsureBasesResult, 0, len(refs))
	// envOverrideByRef maps a parent DefaultRef → the env var name that
	// overrides it. Built once per EnsureBases call so the parent-ref
	// branch (ADR-053) can route through the same env-override path
	// the parent row uses itself, instead of hardcoding the
	// BaseRefDebianParent const. Without this, an operator who sets
	// FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT to a mirror.gcr.io digest
	// would see the parent row honor it (the parent's own loop
	// iteration reads the env var) but every child row's parent
	// lookup still ask for the unreachable ghcr.io/onebox-faas/ const
	// (run 30661487390, 2026-07-31).
	envOverrideByRef := make(map[string]string, len(refs))
	for _, r := range refs {
		if r.EnvOverride != "" {
			envOverrideByRef[r.Ref] = r.EnvOverride
		}
	}
	for _, row := range refs {
		if reusesBaseOnly(ctx) && row.Runtime == RuntimeDebianParent && len(refs) > 1 {
			// refs name the parent only so its children resolve its ref.
			continue
		}
		ref := row.Ref
		if testRef := strings.TrimSpace(envLookup(testDeployBaseRefEnv)); testRef != "" {
			if node := strings.TrimSpace(envLookup("FAAS_NODE_NAME")); node != "" {
				return nil, fmt.Errorf("imaged: %s is test-only and cannot be set on named node %q", testDeployBaseRefEnv, node)
			}
			// The e2e-only override intentionally applies to the whole
			// runtime matrix: the fake registry publishes one fixture ref
			// for every runtime-shaped request. Production never receives
			// this variable and therefore remains per-runtime and pinned.
			ref = testRef
		} else if v := strings.TrimSpace(envLookup(row.EnvOverride)); v != "" {
			// Operator wants this runtime pinned. Reject tag-only
			// overrides before any byte is pulled — a deploy keyed
			// to a today-stable digest would silently resolve to
			// whatever `:v2` or `:latest` the registry serves
			// tomorrow, and a cold-boot in two weeks would rebuild
			// the fleet base against the new bytes. This is the
			// same posture the deploy-base-ref gate uses
			// (cmd/imaged/main.go).
			parsed, perr := oci.ParseReference(v)
			if perr != nil || parsed.Digest == "" {
				return nil, fmt.Errorf("imaged: %s=%q must be a digest-pinned reference (e.g. registry.gregale.dev/img@sha256:...)", row.EnvOverride, v)
			}
			ref = v
		}
		if row.EnvOverride != "" {
			if err := requireProductionBaseDigest(row.EnvOverride, ref, envLookup); err != nil {
				return nil, err
			}
		}
		baseKey := storagekey.BaseForArch(row.Runtime, arch)
		digestKey := storagekey.BaseDigestForArch(row.Runtime, arch)
		outImage := storagekey.BaseForArch(row.Runtime, arch) // LocalStorageBackend joins under FAAS_STORAGE_ROOT
		// ADR-053: when the row declares a parent runtime, pass its
		// resolved OCI ref + StorageBackend key so EnsureBaseExt4
		// can take the parent-ref branch. The parent row's
		// ParentRef is "" (its own loop iteration skips this
		// block) and runs the legacy "apply ALL layers" path —
		// staged first because DefaultRuntimeBaseRefs[0] is the
		// parent.
		//
		// Resolve parentRef through the same env-override path the
		// parent row uses itself (look up the parent's
		// EnvOverride by Ref, then envLookup it). Without this,
		// FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT set on the box is
		// ignored by every child row's parent manifest pull — the
		// child would ask for the const default which is the
		// unreachable ghcr.io/onebox-faas/base-debian-parent:latest.
		parentRef, err := resolveParentRef(row.ParentRef, envOverrideByRef, envLookup)
		if err != nil {
			return nil, err
		}
		parentBaseKey := ""
		if row.ParentRef != "" {
			parentBaseKey = storagekey.BaseForArch(RuntimeDebianParent, arch)
		}
		res, err := h.EnsureBaseExt4(ctx, ref, baseKey, digestKey, outImage, parentRef, parentBaseKey)
		if err != nil {
			return nil, fmt.Errorf("imaged: stage runtime base %s (%s → %s): %w", row.Runtime, ref, baseKey, err)
		}
		out = append(out, EnsureBasesResult{
			Producer:     res.Producer,
			Runtime:      row.Runtime,
			Ref:          ref,
			ConfigDigest: res.ConfigDigest,
			Skipped:      res.Skipped,
		})
	}
	return out, nil
}

// EnsureMinimalBase stages the generic base used by plain OCI apps. It is
// intentionally outside DefaultRuntimeBaseRefs because the runtime matrix
// describes function runtimes and existing callers/tests iterate that matrix.
// The first plain-app deployment therefore gets the same idempotent,
// digest-pinned staging behavior as language runtimes.
func (h *Handler) EnsureMinimalBase(ctx context.Context, arch string, envLookup func(string) string) (BaseStageResult, error) {
	if arch == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureMinimalBase: empty arch")
	}
	if envLookup == nil {
		envLookup = os.Getenv
	}
	ref, err := resolveDeployBaseRef("", envLookup)
	if err != nil {
		return BaseStageResult{}, err
	}
	if err := requireProductionBaseDigest("FAAS_DEPLOY_BASE_REF_MINIMAL", ref, envLookup); err != nil {
		return BaseStageResult{}, err
	}
	// Serialized like runtime bases: two plain-image deployments arriving
	// together each published a producer for the same key, and the first
	// one's scan publication then failed as stale, failing its deploy.
	h.runtimeBaseMu.Lock()
	defer h.runtimeBaseMu.Unlock()
	results, err := h.EnsureBases(ctx, arch, []RuntimeBaseRef{{Runtime: "", Ref: ref}}, envLookup)
	if err != nil {
		return BaseStageResult{}, err
	}
	if len(results) != 1 {
		return BaseStageResult{}, errors.New("imaged: EnsureMinimalBase: staging returned no result")
	}
	result := results[0]
	return BaseStageResult{
		OutImage:     storagekey.BaseForArch("", arch),
		Producer:     result.Producer,
		StorageKey:   storagekey.BaseForArch("", arch),
		ConfigDigest: result.ConfigDigest,
		Skipped:      result.Skipped,
	}, nil
}

// EnsureRuntimeBase stages one runtime (and its shared parent, when the
// runtime uses the parent-ref layout) for a deployment. Runtime bases are
// deliberately lazy: staging all supported runtimes during imaged startup
// makes a new bare-metal node spend its readiness budget and memory building
// runtimes it may never serve. The digest sidecars keep this path idempotent.
func (h *Handler) EnsureRuntimeBase(ctx context.Context, runtime, arch string, envLookup func(string) string) (BaseStageResult, error) {
	if runtime == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureRuntimeBase: empty runtime")
	}
	if arch == "" {
		return BaseStageResult{}, errors.New("imaged: EnsureRuntimeBase: empty arch")
	}
	// binary has no base of its own; it stages go124's (ADR-987).
	runtime = api.FunctionBaseRuntime(runtime)
	var row RuntimeBaseRef
	found := false
	for _, candidate := range DefaultRuntimeBaseRefs {
		if candidate.Runtime == runtime {
			row = candidate
			found = true
			break
		}
	}
	if !found {
		return BaseStageResult{}, fmt.Errorf("imaged: EnsureRuntimeBase: unsupported runtime %q", runtime)
	}

	// A parent-ref runtime must be built after its parent. Keep this call
	// serialized with other deployment-triggered staging so two first-use
	// requests cannot publish the same parent/child pair concurrently.
	h.runtimeBaseMu.Lock()
	defer h.runtimeBaseMu.Unlock()

	refs := []RuntimeBaseRef{row}
	if row.ParentRef != "" {
		for _, candidate := range DefaultRuntimeBaseRefs {
			if candidate.Ref == row.ParentRef {
				refs = append([]RuntimeBaseRef{candidate}, refs...)
				break
			}
		}
		if len(refs) == 1 {
			return BaseStageResult{}, fmt.Errorf("imaged: EnsureRuntimeBase: parent ref %q is not in runtime matrix", row.ParentRef)
		}
	}
	// Only building the runtime reads its parent. Staging the parent for every
	// deploy took it from another release's node in the middle of that node's
	// own build, which then failed as stale: on production-us the parent
	// changed hands eight times in 50 minutes (rc.425, 2026-12-29).
	results, err := h.EnsureBases(withReusedBaseOnly(ctx), arch, refs, envLookup)
	if errors.Is(err, errBaseNeedsBuild) {
		results, err = h.EnsureBases(ctx, arch, refs, envLookup)
	}
	if err != nil {
		return BaseStageResult{}, err
	}
	if len(results) == 0 {
		return BaseStageResult{}, fmt.Errorf("imaged: EnsureRuntimeBase: runtime %q produced no result", runtime)
	}
	last := results[len(results)-1]
	return BaseStageResult{
		StorageKey:   storagekey.BaseForArch(last.Runtime, arch),
		Producer:     last.Producer,
		ConfigDigest: last.ConfigDigest,
		Skipped:      last.Skipped,
	}, nil
}

// envLookup nil-falls-back to os.Getenv; the test seam is a map
// literal (TestEnsureBases_OperatorOverride_*).

// resolveParentRef looks up the operator env-override for the given
// parent DefaultRef. If the parent row's EnvOverride is set in the
// env (and the value is a digest-pinned ref), the override is
// returned; otherwise the input parentRef is returned unchanged.
//
// Why this exists: when a child runtime row declares
// `ParentRef: BaseRefDebianParent`, the parent branch used to
// hardcode the const default — bypassing
// FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT entirely. An operator who set
// that env var to a mirror.gcr.io digest would see the parent row
// honor it (the parent's own loop iteration reads the env var) but
// every child row's parent manifest pull still asked for the
// unreachable ghcr.io/onebox-faas/base-debian-parent:latest. Run
// 30661487390 (2026-07-31) hit this — the writer in
// cd-controlplane.yml seeded FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT
// but imaged still 403'd on the child. The fix routes the parent
// lookup through the same env-override path the parent row uses
// itself, via envOverrideByRef (built once per EnsureBases call).
func resolveParentRef(parentRef string, envOverrideByRef map[string]string, envLookup func(string) string) (string, error) {
	if parentRef == "" {
		return "", nil
	}
	if testRef := strings.TrimSpace(envLookup(testDeployBaseRefEnv)); testRef != "" {
		if node := strings.TrimSpace(envLookup("FAAS_NODE_NAME")); node != "" {
			return "", fmt.Errorf("imaged: %s is test-only and cannot be set on named node %q", testDeployBaseRefEnv, node)
		}
		return testRef, nil
	}
	parentEnv, ok := envOverrideByRef[parentRef]
	if !ok {
		return parentRef, nil
	}
	pv := strings.TrimSpace(envLookup(parentEnv))
	if pv == "" {
		return parentRef, nil
	}
	parsed, perr := oci.ParseReference(pv)
	if perr != nil || parsed.Digest == "" {
		return "", fmt.Errorf("imaged: parent %s=%q must be a digest-pinned reference (e.g. registry.gregale.dev/img@sha256:...)", parentEnv, pv)
	}
	return pv, nil
}
