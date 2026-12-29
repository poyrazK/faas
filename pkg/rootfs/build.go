package rootfs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/tarball"
)

// Builder turns the OCI layers that sit above a base image into a bootable per-app
// ext4 layer (drive1, spec §4.6): apply layers into a staging tree, inject
// guest-init as /sbin/init and the app.json contract, enforce the plan cap, then
// mkfs from the staging directory. Everything except the final unprivileged mkfs
// runs in pure Go and is unit-tested.
//
// The produced ext4 is published through a StorageBackend (issue #96, ADR-025
// axis 2). Two ways are supported:
//
//   - Storage + StorageKey set: the builder mkfs-es into a tmp file, then Put's
//     the bytes into storage under StorageKey. The tmp file is removed before
//     returning. This is the production path (the storage backend resolves to
//     /srv/fc + /var/lib/faas/apps via LocalStorageBackend + PrefixRouter).
//   - OutImage set (legacy): the builder mkfs-es directly into OutImage. Kept
//     for the integration test (build_integration_test.go) which exercises a
//     real mkfs against an on-disk tmpfile; the production imaged path never
//     reaches here.
//
// Exactly one of {Storage, OutImage} must be set. The Builder refuses to
// silently pick a default — the legacy path's silent fallback would hide the
// production wiring (a misconfigured cmd/imaged would write into CWD).

// Runner executes the mkfs command. Injected so Build is testable without
// e2fsprogs; ExecRunner-style impls live alongside vmmd's on the real host.
type Runner interface {
	Run(ctx context.Context, argv []string) error
}

// Signer signs a published artifact. Wired via WithSigner (nil-safe;
// nil = no signing — unit tests + the legacy OutImage path). The
// production wiring is *cosign.LocalSigner from cmd/imaged; ADR-038
// §Decision names this as the platform's build-attestation seam.
//
// Sign is called once per publishExt4 / publishBaseExt4 after the
// Storage.Put succeeds. The signer owns the storage backend and the
// sig-key derivation — pkg/rootfs only supplies the canonical
// layerKey + sigKey pair.
//
// Per-key contract: the signer MUST be safe to call from many
// goroutines (imaged builds layers concurrently per spec §4.6
// per-app layer write path).
type Signer interface {
	Sign(ctx context.Context, layerKey, sigKey string) error
}

// Builder assembles app layers.
type Builder struct {
	run Runner
	// signer is optional; nil = no signing (legacy / tests).
	// Wired via WithSigner at cmd/imaged startup; never nil-checked
	// inline (signer == nil short-circuits in publishExt4 +
	// publishBaseExt4).
	signer Signer
}

// NewBuilder wires a Builder with the command runner used for mkfs.
func NewBuilder(run Runner) *Builder {
	return &Builder{run: run}
}

// WithSigner attaches the build-attestation signer. Called from
// cmd/imaged after loading /etc/faas/secrets/sign.key (fail-loud
// at startup per ADR-038 §Consequences). Passing nil clears the
// signer (unit tests + the legacy OutImage path that never
// publishes to Storage).
func (b *Builder) WithSigner(s Signer) *Builder {
	b.signer = s
	return b
}

// BuildInput is one app-layer build.
type BuildInput struct {
	// Phase, when set, is called as each step of Build ends with the step's
	// name (extract, stage, sbom, mkfs, publish, sign) so the caller can
	// time them. It must not block.
	Phase func(name string)
	// BeforeSign, when set, runs after the layer is published and before it
	// is signed, and may block. signd signs a storage key once, so anything
	// that can still ask for this layer to be built again belongs here: its
	// error leaves the key unsigned (ErrHeldBeforeSign).
	BeforeSign func(ctx context.Context) error
	// Layers are the above-base OCI layers for main, or all OCI layers for
	// an independent sidecar, bottom-to-top and gzip-compressed.
	Layers []io.Reader
	// Manifest is the /etc/faas/app.json contract to inject.
	Manifest api.AppManifest
	// WorkloadName and WorkloadManifest optionally add a workload-specific
	// contract under /etc/faas/workloads/<name>/workload.json. This is used
	// for sidecar images: their effective OCI entrypoint and image-default
	// environment travel with the immutable sidecar layer; deployment overrides
	// remain sealed until vmmd opens them for an instance.
	WorkloadName     string
	WorkloadManifest *api.AppManifest
	// GuestInitPath is the guest-init binary injected as /sbin/init.
	GuestInitPath string
	// Plan sets the app-layer cap.
	Plan api.Plan
	// Storage is the artifact backend the produced ext4 is Put into.
	// Required when StorageKey is set; mutually exclusive with OutImage.
	Storage storage.StorageBackend
	// StorageKey is the key the produced ext4 is published under, e.g.
	// "apps/<slug>/<deploymentID>.ext4". Required when Storage is set;
	// mutually exclusive with OutImage.
	StorageKey string
	// OutImage is the legacy on-disk target. The integration test
	// (TestBuildRealMkfs) uses it; production wiring uses
	// Storage + StorageKey. Kept for one release per the ADR-025
	// deprecation window.
	OutImage string
	// TarballPath, when set, is the customer's source tarball applied
	// into /app during layer assembly. Used by the function-deploy path
	// (spec §4.9, M7). Empty skips the tarball application step.
	TarballPath string
	// FunctionHandlerPath, when set, is the handler path named by the
	// injected function manifest (for example /app/node22.js). Function
	// source archives conventionally contain handler.js at their project
	// root; the builder creates the runtime-specific alias when needed.
	// Empty preserves the plain tarball/image behavior.
	FunctionHandlerPath string
	// FunctionHandlerSourcePath, when set, names an already-materialized
	// handler inside the applied OCI layers. It is copied to
	// FunctionHandlerPath before the runtime-specific adapter is applied.
	// This is the source-build path: builderd's OCI export already contains
	// the dependency tree, so imaged must not unpack the original source
	// tarball a second time and discard that build output.
	FunctionHandlerSourcePath string
	// FunctionRunnerPath, when set, is copied into the layer at
	// /usr/local/bin/faas-runner so the guest can exec it. Wired from
	// cmd/imaged's config; empty skips the runner injection.
	FunctionRunnerPath string
	// SBOMRun, when set, runs after publishExt4 against the staging
	// directory (still alive — the cleanup defer has not fired yet)
	// to produce a CycloneDX SBOM (issue #299 / ADR-038 Phase 3).
	// The returned bytes are validated for JSON-shape and Put under
	// SBOMStorageKey. Nil = no SBOM emission (legacy / unit tests).
	// Production wires the syft subprocess via imaged's WithSyftRun
	// seam; tests inject a stub returning canned CycloneDX bytes.
	//
	// Best-effort: a syft error or non-JSON output leaves SBOMKey
	// empty and the build still succeeds. The build_provenance row
	// builderd writes immediately after carries an empty
	// sbom_storage_key in that case (observability metadata only;
	// schema §4.2 lets the deployment succeed without a
	// provenance row).
	SBOMRun func(ctx context.Context, dir string) ([]byte, error)
	// SBOMStorageKey is the storage key the SBOM is Put under. When
	// SBOMRun is non-nil, SBOMKey MUST be set (validated by
	// validateOutputTarget's sibling check). When SBOMRun is nil,
	// SBOMStorageKey is ignored.
	SBOMStorageKey string
	// FullRootfs, when true, routes the build through BuildFullRootfs
	// instead of the two-drive path (ADR-141 §Decision 1). The
	// caller supplies the deployment's `FullRootfsOverride` /
	// `FullRootfsAllowAuto` decision (state.Deployment widens in
	// commit 6); commit 5 lays the flag wiring only. Default
	// false preserves today's two-drive behaviour for every
	// existing caller.
	FullRootfs bool
	// CommandPATH is consulted only by the full-rootfs launch check. See
	// BuildFullRootfsInput.CommandPATH; shared-base layering is unchanged.
	CommandPATH *string
}

// BuildResult reports the produced layer.
type BuildResult struct {
	// ImageKey is the storage key the ext4 was published under, when
	// Storage was used. Empty when the legacy OutImage path produced
	// the file.
	ImageKey string
	// ImagePath is the on-disk path the ext4 was written to, when
	// OutImage was used. Empty when Storage published the file.
	ImagePath      string
	SizeMB         int
	ContentBytes   int64
	ArtifactDigest string
	ArtifactBytes  int64
	// SBOMKey is the storage key the CycloneDX SBOM was published
	// under (issue #299 / ADR-038 Phase 3). Empty when the build
	// did not configure SBOMRun + SBOMStorageKey, or when the
	// emission failed (best-effort: the build still succeeds).
	SBOMKey string
	// RunnerDigest is the canonical sha256 digest of the exact function
	// runner bytes copied to /usr/local/bin/faas-runner. Empty when no
	// function runner was injected.
	RunnerDigest string
	// GuestInitDigest covers the exact bytes injected into this app layer.
	GuestInitDigest string
}

// Build runs the pipeline. It stages into a temp dir that is always removed.
func (b *Builder) Build(ctx context.Context, in BuildInput) (BuildResult, error) {
	// ADR-141 §Decision 1: when FullRootfs is true, Build forwards
	// to BuildFullRootfs. The two paths share Validate() +
	// validateOutputTarget + the InjectManifest / InjectGuestInit /
	// mkfs helpers; the only divergence is the layer-application
	// loop (full-rootfs applies ALL layers, no LayersAboveBase) and
	// the absence of the /upper staging step (full-rootfs images
	// become drive0+vda in the guest, not drive1).
	if in.FullRootfs {
		if in.BeforeSign != nil {
			return BuildResult{}, errors.New("rootfs: full-rootfs builds do not support BeforeSign")
		}
		return b.BuildFullRootfs(ctx, BuildFullRootfsInput{
			Layers:              in.Layers,
			Manifest:            in.Manifest,
			GuestInitPath:       in.GuestInitPath,
			Plan:                in.Plan,
			Storage:             in.Storage,
			StorageKey:          in.StorageKey,
			OutImage:            in.OutImage,
			TarballPath:         in.TarballPath,
			FunctionHandlerPath: in.FunctionHandlerPath,
			FunctionRunnerPath:  in.FunctionRunnerPath,
			SBOMRun:             in.SBOMRun,
			SBOMStorageKey:      in.SBOMStorageKey,
			CommandPATH:         in.CommandPATH,
		})
	}
	limits, ok := limitsFor(in.Plan)
	if !ok {
		return BuildResult{}, fmt.Errorf("rootfs: unknown plan %q", in.Plan)
	}
	if err := in.Manifest.Validate(); err != nil {
		return BuildResult{}, err
	}
	if err := validateOutputTarget(in); err != nil {
		return BuildResult{}, err
	}

	staging, err := os.MkdirTemp("", "faas-layer-*")
	if err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	budget := newExtractionBudget(limits.LayerExtractionBudgetBytes())
	opaqueRoot := false
	for i, layer := range in.Layers {
		// The main workload overlays the shared base: its artifact becomes
		// overlayfs' upper directory after stageAppUpper, so OCI whiteouts stay
		// overlayfs markers that can hide paths supplied by the base drive. A
		// sidecar consumes all OCI layers as an independent root. Both filter
		// image entries below /dev, /proc, /sys, and /tmp, which the shared base
		// owns, before they can become mounted staging paths.
		if err := applyLayerGzForBuild(staging, layer, in.WorkloadManifest != nil, &opaqueRoot, budget); err != nil {
			return BuildResult{}, layerApplyError(limits, i, err)
		}
	}

	// A customer image must not be able to smuggle the full-rootfs marker
	// into the optimized two-drive artifact and make guest-init bypass the
	// shared base. Only BuildFullRootfs writes the marker after all layers
	// have been applied.
	if err := removeFullRootfsMarker(staging); err != nil {
		return BuildResult{}, err
	}
	// Function-deploy path (spec §4.9, M7). When TarballPath is set the
	// customer's source tarball is unpacked at /app; when
	// FunctionRunnerPath is set the runner shim is injected at
	// /usr/local/bin/faas-runner. Both default to no-op for the plain
	// image path so existing callers don't change.
	if in.TarballPath != "" {
		// Issue #197 B3.7: cap the function tarball's cumulative unpacked
		// size at the plan's app-layer cap. The apid-side upload cap
		// (SourceTarballMaxMB) guards the on-disk tarball size; this cap
		// guards the post-unpack size so a small gzipped tarball can't
		// expand past the plan limit.
		capBytes := int64(limits.AppLayerMaxMB) * 1024 * 1024
		if err := ApplyTarball(staging, in.TarballPath, capBytes); err != nil {
			// Promote the sentinel to the plan-scoped RFC 7807 Problem
			// so the customer-facing deploy failure carries the limit +
			// observed value + docs URL instead of a generic "function
			// tarball exceeds cap" string. The post-unpack observed size
			// is `Written + Entry` — the total that would have been
			// written had we not aborted (matches the message at the
			// ErrTarballExceedsCap site). Mirrors CheckCap's
			// api.ErrAppLayerTooLarge return at size.go:74 so callers
			// see the same Problem shape for both cap violations.
			var capErr *ErrTarballExceedsCap
			if errors.As(err, &capErr) {
				return BuildResult{}, api.ErrAppLayerTooLarge(limits, capErr.WrittenBytes+capErr.EntryBytes)
			}
			return BuildResult{}, err
		}
		if in.FunctionHandlerPath != "" {
			if err := NormalizeFunctionHandler(staging, in.FunctionHandlerPath); err != nil {
				return BuildResult{}, err
			}
		}
	}
	if in.FunctionHandlerSourcePath != "" {
		if in.FunctionHandlerPath == "" {
			return BuildResult{}, errors.New("rootfs: function handler source requires a target path")
		}
		if err := NormalizeFunctionHandlerFrom(staging, in.FunctionHandlerSourcePath, in.FunctionHandlerPath); err != nil {
			return BuildResult{}, err
		}
	}
	runnerDigest := ""
	if in.FunctionRunnerPath != "" {
		var err error
		runnerDigest, err = injectFunctionRunner(staging, in.FunctionRunnerPath)
		if err != nil {
			return BuildResult{}, err
		}
	}
	in.phase("extract")
	guestInitDigest, err := injectGuestInitWithDigest(staging, in.GuestInitPath)
	if err != nil {
		return BuildResult{}, err
	}
	if err := InjectManifest(staging, in.Manifest); err != nil {
		return BuildResult{}, err
	}
	// The optimized two-drive path still has to carry the image's user
	// database into the guest. guest-init resolves a named OCI USER from this
	// bounded table after the overlay has been assembled. Without it, names
	// such as distroless' "nonroot" silently fall back to uid 1000 even when
	// the image declares uid 65532, which can make its 0700 working directory
	// inaccessible before exec.
	passwdEntries, err := parseStagingPasswd(staging)
	if err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: parse optimized /etc/passwd: %w", err)
	}
	if passwdEntries == nil {
		passwdEntries = make(map[string]PasswdEntry)
	}
	if err := writePasswdTable(staging, passwdEntries, api.UserUIDOverrideMax[in.Plan]); err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: build optimized passwd table: %w", err)
	}
	if in.WorkloadManifest != nil {
		if in.WorkloadName == "" {
			return BuildResult{}, errors.New("rootfs: workload manifest requires a workload name")
		}
		if err := in.WorkloadManifest.ValidatePlan(in.Plan); err != nil {
			return BuildResult{}, fmt.Errorf("rootfs: workload manifest: %w", err)
		}
		if err := InjectWorkloadManifest(staging, in.WorkloadName, *in.WorkloadManifest); err != nil {
			return BuildResult{}, err
		}
		// Sidecar images are mounted as independent roots when their main
		// deployment uses full-rootfs. Keep the standard container mount
		// points in the immutable sidecar tree so guest-init can attach
		// /proc, /sys, /dev, and /tmp after chrooting the workload.
		if err := ensureWorkloadMountpoints(staging); err != nil {
			return BuildResult{}, err
		}
	}

	stats, err := InspectStaging(staging)
	if err != nil {
		return BuildResult{}, err
	}
	if sizeMB, err := CheckCapForStaging(limits, stats); err != nil {
		// *api.Problem naming cap + observed size, with what fills the layer.
		return BuildResult{}, withLayerBreakdown(err, limits, staging, sizeMB, stats.ContentBytes, false)
	}
	in.phase("stage")
	// The public ephemeral_disk_max_mb contract is the logical capacity of
	// drive1, including immutable app content and ext4 metadata. Build the
	// filesystem at that stable plan capacity so a fresh guest has useful
	// writable headroom. Keeping the size in the deployment artifact also
	// avoids resize2fs work on every cold or snapshot wake.
	sizeMB := limits.EphemeralDiskMaxMB()

	// drive1 is mounted at /overlay by guest-init and its /upper directory
	// is used as overlayfs' writable layer. The ext4 artifact therefore must
	// carry the assembled app tree under /upper; Linux cannot see drive1's
	// files until guest-init mounts it, so a root-level app.json would be
	// invisible after the overlay is assembled.
	if err := stageAppUpper(staging, opaqueRoot); err != nil {
		return BuildResult{}, err
	}

	// Issue #299 / ADR-038 Phase 3: the SBOM enumerates the files of the
	// produced layer, which stageAppUpper has moved, unchanged, below
	// staging/upper. syft scans that tree while mkfs and publish read the
	// same files (both only read them), and the staging cleanup waits for
	// it; on prod the SBOM was 1–3 s of every deploy ahead of publish
	// (2026-11-29). emitSBOM is best-effort: a syft error or non-JSON
	// output leaves SBOMKey empty and the build still succeeds. The
	// build_provenance row builderd writes immediately after carries an
	// empty sbom_storage_key in that case (schema §4.2 lets the
	// deployment succeed without a provenance row), and apid's
	// getBuildSbom answers 503 build_sbom_unavailable.
	sbomCtx, cancelSBOM := context.WithCancel(ctx)
	sbomDone := make(chan struct{})
	var sbomKey string
	go func() {
		defer close(sbomDone)
		sbomKey, _ = b.emitSBOM(sbomCtx, in, filepath.Join(staging, "upper"))
	}()
	// Registered after the staging cleanup, so it runs first: syft never
	// reads a tree that is being removed.
	defer func() {
		cancelSBOM()
		<-sbomDone
	}()

	sizeMB, identity, err := b.publishExt4(ctx, in, staging, sizeMB, limits)
	if err != nil {
		return BuildResult{}, err
	}
	<-sbomDone
	// sbom_ms is now only the wait left after publish and sign.
	in.phase("sbom")

	res := BuildResult{
		SizeMB:          sizeMB,
		ContentBytes:    stats.ContentBytes,
		ArtifactDigest:  identity.Digest,
		ArtifactBytes:   identity.Bytes,
		SBOMKey:         sbomKey,
		RunnerDigest:    runnerDigest,
		GuestInitDigest: guestInitDigest,
	}
	if in.OutImage != "" {
		res.ImagePath = in.OutImage
	} else {
		res.ImageKey = in.StorageKey
	}
	return res, nil
}

// stageAppUpper moves the completed per-app tree below the /upper directory
// consumed by guest-init's overlay assembly. It preserves a customer image's
// own top-level "upper" path by treating it as normal app content at
// /upper/upper inside the artifact.
func stageAppUpper(staging string, opaqueRoots ...bool) error {
	entries, err := os.ReadDir(staging)
	if err != nil {
		return fmt.Errorf("rootfs: read app staging: %w", err)
	}
	upper, err := os.MkdirTemp(staging, ".faas-upper-wrapper-")
	if err != nil {
		return fmt.Errorf("rootfs: create app upper wrapper: %w", err)
	}
	if err := chmodImageDirectory(upper, 0o755); err != nil {
		return fmt.Errorf("rootfs: set app upper wrapper mode: %w", err)
	}
	if len(opaqueRoots) > 0 && opaqueRoots[0] {
		// Set metadata while the wrapper is empty; clearing it later would
		// discard the application content we are about to move.
		if err := applyOverlayOpaque(upper); err != nil {
			return fmt.Errorf("rootfs: preserve root opacity: %w", err)
		}
	}
	for _, entry := range entries {
		if err := os.Rename(filepath.Join(staging, entry.Name()), filepath.Join(upper, entry.Name())); err != nil {
			return fmt.Errorf("rootfs: move app entry into upper: %w", err)
		}
	}
	return os.Rename(upper, filepath.Join(staging, "upper"))
}

// ensureWorkloadMountpoints creates the mount targets needed by a sidecar
// that runs from its own root. The directories are created before stageAppUpper
// moves the assembled image below /upper, so the sidecar ext4 remains
// read-only while guest-init attaches the shared guest pseudo-filesystems.
func ensureWorkloadMountpoints(staging string) error {
	for _, rel := range []string{"dev", "proc", "sys", "tmp"} {
		if err := ensureRuntimeDirectory(staging, rel); err != nil {
			return fmt.Errorf("rootfs: sidecar mountpoint %q: %w", rel, err)
		}
	}
	return nil
}

// ensureRuntimeDirectory creates a path beneath staging while resolving any
// existing ancestor symlinks with the same containment rules as OCI layer
// extraction. The final target must resolve to a directory; a customer image
// cannot turn a platform mountpoint into a regular file or an escape path.
func ensureRuntimeDirectory(staging, rel string) error {
	joined, err := safeJoin(staging, rel)
	if err != nil {
		return err
	}
	// The final mountpoint must be a real directory. Check the lexical path
	// before resolveWithin follows ancestor symlinks; otherwise a final image
	// symlink (for example /tmp -> /var/tmp) would look like an ordinary target
	// and could not be safely overmounted after the artifact is mounted.
	if info, statErr := os.Lstat(joined); statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path exists but is a symlink")
		}
		if !info.IsDir() {
			return fmt.Errorf("path exists but is not a directory")
		}
		return nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	path, err := resolveWithin(staging, rel)
	if err != nil {
		return err
	}
	if info, statErr := os.Lstat(path); statErr == nil {
		if !info.IsDir() {
			return fmt.Errorf("path exists but is not a directory")
		}
		return nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	return mkdirImageDirectories(path, 0o755)
}

// publishExt4 mkfs-es the staging tree into a temp file (or directly into
// OutImage in the legacy path) and then either renames into OutImage or
// streams into the storage backend. The tmp-file indirection keeps mkfs
// happy (it insists on a path, not stdout) and lets us atomically publish
// to the storage backend via Put.
//
// The temp file is removed before returning; the caller sees no scratch
// left behind even on error.
func (b *Builder) publishExt4(ctx context.Context, in BuildInput, staging string, sizeMB int, limits api.Limits) (int, ArtifactIdentity, error) {
	if in.OutImage != "" {
		// Legacy path. Mkfs writes directly to OutImage; the caller's
		// filesystem already provides atomicity (or it doesn't, and we
		// honour that — pre-#96 production). Kept for the integration
		// test.
		if err := os.MkdirAll(filepath.Dir(in.OutImage), 0o755); err != nil {
			return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: mkdir out dir: %w", err)
		}
		sizeMB, err := b.runAppMkfs(ctx, staging, in.OutImage, sizeMB, limits)
		if err != nil {
			return 0, ArtifactIdentity{}, err
		}
		identity, err := artifactIdentityFromPath(ctx, in.OutImage)
		return sizeMB, identity, err
	}
	// Storage path. Mkfs into a sibling temp file, then Put the bytes
	// under StorageKey and remove the temp.
	tmp, err := os.CreateTemp(filepath.Dir(staging), "faas-mkfs-*.ext4")
	if err != nil {
		return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: create tmp ext4: %w", err)
	}
	tmpPath := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpPath)
	}()
	if err := tmp.Close(); err != nil {
		return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: close tmp ext4: %w", err)
	}
	sizeMB, err = b.runAppMkfs(ctx, staging, tmpPath, sizeMB, limits)
	if err != nil {
		return 0, ArtifactIdentity{}, err
	}
	in.phase("mkfs")
	// nolint:forbidigo // tmpPath is from os.MkdirTemp at the top of
	// this function — a daemon-internal scratch file the builder just
	// wrote via MkfsCommand. Not a customer path.
	f, err := os.Open(tmpPath)
	if err != nil {
		return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: open mkfs output: %w", err)
	}
	closed = true // release the open file before Put; storage Put closes the file via defer elsewhere
	defer func() { _ = f.Close() }()
	identity, err := publishArtifactIdentity(ctx, in.Storage, in.StorageKey, f)
	if err != nil {
		return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: publish %q: %w", in.StorageKey, err)
	}
	in.phase("publish")
	if err := runBeforeSign(ctx, in.BeforeSign, in.StorageKey); err != nil {
		return 0, ArtifactIdentity{}, err
	}
	// ADR-038: sign the published ext4 so schedd's cold-boot verify
	// (pkg/cosign.LocalVerifier) can detect tampering. Signing
	// failure is build-fatal — an unsigned layer cannot be cold-
	// booted; the verify side rejects with code=sig_invalid. We
	// don't surface a softer fallback (e.g. skip signing and let
	// the customer hit 503 on first wake) because the gap from
	// "no signature written" to "schedd accepted the unsigned
	// layer" is the compromise path the sig is meant to close.
	if err := b.signPublished(ctx, in.StorageKey, identity); err != nil {
		return 0, ArtifactIdentity{}, fmt.Errorf("rootfs: sign %q: %w", in.StorageKey, err)
	}
	in.phase("sign")
	return sizeMB, identity, nil
}

// phase reports the end of a Build step to the caller's Phase hook.
func (in BuildInput) phase(name string) {
	if in.Phase != nil {
		in.Phase(name)
	}
}

// ErrHeldBeforeSign marks a layer that was published but left unsigned,
// because the caller's BeforeSign failed. The layer can be built again.
var ErrHeldBeforeSign = errors.New("rootfs: layer left unsigned")

func runBeforeSign(ctx context.Context, before func(context.Context) error, key string) error {
	if before == nil {
		return nil
	}
	if err := before(ctx); err != nil {
		return fmt.Errorf("%w: %q: %w", ErrHeldBeforeSign, key, err)
	}
	return nil
}

// digestSigner is a Signer that can sign a layer whose SHA-256 the caller
// computed while publishing it, instead of reading the stored layer back to
// hash it again. *cosign.LocalSigner and *signd.Client implement it.
type digestSigner interface {
	SignDigest(ctx context.Context, layerKey, sigKey, digestHex string, bytes int64) error
}

// signPublished signs the artifact just published under key, whose identity
// publishArtifactIdentity computed from the bytes it streamed to storage. A
// signer that takes a digest signs that one; any other reads the stored
// layer back. Hashing a 1-2 GB layer a second time was about a quarter of
// imaged's CPU per deploy (2026-11-11). A nil signer signs nothing.
func (b *Builder) signPublished(ctx context.Context, key string, identity ArtifactIdentity) error {
	if b.signer == nil {
		return nil
	}
	sigKey := "sigs/" + key + ".sig"
	if ds, ok := b.signer.(digestSigner); ok {
		if digestHex, found := strings.CutPrefix(identity.Digest, "sha256:"); found && identity.Bytes > 0 {
			return ds.SignDigest(ctx, key, sigKey, digestHex, identity.Bytes)
		}
	}
	return b.signer.Sign(ctx, key, sigKey)
}

// emitSBOM runs the injected SBOM subprocess against the staging
// directory and Persists the CycloneDX JSON to Storage under
// SBOMStorageKey (issue #299 / ADR-038 Phase 3). The build is
// best-effort: a syft error, empty output, or non-JSON output
// leaves SBOMKey empty and the build still succeeds (the build
// itself is the load-bearing artefact; the SBOM is observational).
//
// The staging dir is the only artefact that contains the customer's
// source tree at this point — the cleanup defer at the top of Build
// has not yet fired. Running syft on the produced ext4 instead
// would require rootfs to parse ext4 in-process to enumerate the
// files syft understands, which would duplicate syft's own
// extraction logic. The staging-dir approach is also what the
// issue-spec recommends: it picks up /etc/faas/app.json, the
// function runner binary, and the customer's source tarball
// directly without an extra mkfs round-trip.
func (b *Builder) emitSBOM(ctx context.Context, in BuildInput, staging string) (string, error) {
	if in.SBOMRun == nil {
		return "", nil
	}
	if in.Storage == nil || in.SBOMStorageKey == "" {
		// Caller wired SBOMRun but not the storage side. Fail soft
		// rather than aborting the build — the SBOM is observational.
		return "", nil
	}
	// SBOM emission is best-effort: a failed syft run, an empty
	// payload, an invalid JSON document, or a transient storage write
	// failure must NOT regress the build (the ext4 itself is the
	// load-bearing artefact; the SBOM is observational). The errors
	// on the two non-returned paths are swallowed with an explicit
	// nolint annotation so future readers don't mistake the swallow
	// for a missed return.
	blob, _ := in.SBOMRun(ctx, staging) //nolint:nilerr
	if len(blob) == 0 {
		return "", nil
	}
	if !json.Valid(blob) {
		return "", nil
	}
	if putErr := in.Storage.Put(ctx, in.SBOMStorageKey, bytes.NewReader(blob)); putErr != nil {
		//nolint:nilerr
		return "", nil
	}
	return in.SBOMStorageKey, nil
}

// validateOutputTarget enforces the rule that exactly one of {Storage +
// StorageKey, OutImage} is set. Without this guard a misconfigured caller
// would silently fall back to OutImage="" and write into the cwd, or
// silently drop the produced ext4 on Storage="" + StorageKey="x".
func validateOutputTarget(in BuildInput) error {
	hasStorage := in.Storage != nil && in.StorageKey != ""
	hasOut := in.OutImage != ""
	switch {
	case hasStorage && hasOut:
		return errors.New("rootfs: BuildInput has both Storage and OutImage set; pick one")
	case !hasStorage && !hasOut:
		return errors.New("rootfs: BuildInput has neither Storage nor OutImage set")
	case hasStorage && in.StorageKey == "":
		return errors.New("rootfs: BuildInput has Storage but empty StorageKey")
	case hasStorage && in.Storage == nil:
		return errors.New("rootfs: BuildInput has StorageKey but nil Storage")
	}
	return nil
}

// InjectManifest writes the app.json contract to /etc/faas/app.json in staging.
func InjectManifest(staging string, m api.AppManifest) error {
	var buf bytes.Buffer
	if err := api.WriteManifest(&buf, m); err != nil {
		return err
	}
	if _, err := writeStagingFile(staging, api.AppManifestPath, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("rootfs: write manifest: %w", err)
	}
	return injectConfigFiles(staging, m.ConfigFiles)
}

// injectConfigFiles writes the manifest's Compose configs at their targets
// (ADR-20261206120000), replacing a file the image holds there, as Compose's
// mount would hide it. Snapshots of the layer carry them, so a changed config
// is a new layer.
func injectConfigFiles(staging string, files []api.ConfigFile) error {
	if err := api.ValidateConfigFiles(files); err != nil {
		return fmt.Errorf("rootfs: %w", err)
	}
	for _, file := range files {
		if file.Environment != "" {
			// guest-init writes it from the variable at start
			// (ADR-20261213183620).
			continue
		}
		if _, err := writeStagingFile(staging, file.Target, file.Content, os.FileMode(file.EffectiveMode())); err != nil {
			return fmt.Errorf("rootfs: write config %s: %w", file.Target, err)
		}
	}
	return nil
}

// InjectWorkloadManifest writes the effective runtime contract for one
// workload into its immutable layer. The name is validated before it is used
// in a filesystem path so a malformed wire value cannot escape the staging
// tree. The guest reads this file after overlay assembly and uses it only for
// the matching sidecar; the deployment roster remains the source of memory,
// port, and essential-policy metadata.
func InjectWorkloadManifest(staging, workloadName string, m api.AppManifest) error {
	if err := validateWorkloadManifestName(workloadName); err != nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return fmt.Errorf("rootfs: workload manifest: %w", err)
	}
	var buf bytes.Buffer
	if err := api.WriteManifest(&buf, m); err != nil {
		return err
	}
	guestPath := filepath.Join(api.SidecarWorkloadManifestPath, workloadName, "workload.json")
	if _, err := writeStagingFile(staging, guestPath, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("rootfs: write workload manifest: %w", err)
	}
	return nil
}

func validateWorkloadManifestName(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || len(name) > 63 {
		return fmt.Errorf("rootfs: invalid workload manifest name %q", name)
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Errorf("rootfs: invalid workload manifest name %q", name)
		}
	}
	first := name[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return fmt.Errorf("rootfs: invalid workload manifest name %q", name)
	}
	return nil
}

// InjectGuestInit copies the guest-init binary into staging as /sbin/init (PID 1,
// spec §4.8), executable.
func InjectGuestInit(staging, guestInitPath string) error {
	_, err := injectGuestInitWithDigest(staging, guestInitPath)
	return err
}

func injectGuestInitWithDigest(staging, guestInitPath string) (string, error) {
	if guestInitPath == "" {
		return "", fmt.Errorf("rootfs: empty guest-init path")
	}
	data, err := os.ReadFile(guestInitPath)
	if err != nil {
		return "", fmt.Errorf("rootfs: read guest-init: %w", err)
	}
	// OCI base images commonly ship /sbin/init as a symlink (for example
	// Alpine points it at /bin/busybox). writeStagingFile replaces the link
	// instead of writing through it, and resolves an image-provided sbin
	// link inside staging.
	if _, err := writeStagingFile(staging, "sbin/init", data, 0o755); err != nil {
		return "", fmt.Errorf("rootfs: write guest-init: %w", err)
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data)), nil
}

// ApplyTarball unpacks a customer source tarball at /app. Archives produced
// by the CLI contain one project-root directory (for example
// function-node/handler.js); that transport wrapper is stripped so the guest
// sees the source at /app/handler.js. A flat archive remains flat.
// Path-escape protection reuses the ApplyLayerGz allowlist so a malicious
// tarball can't escape /app.
//
// capBytes is the cumulative unpacked-size cap (issue #197 B3.7). The
// apid-side upload cap (SourceTarballMaxMB) guards the ON-DISK tarball
// size, but a gzipped tarball can expand dramatically when unpacked
// (the customer uploads node_modules and the layer blows past the
// drive1 cap). Pass 0 to skip the cap (legacy callers + tests).
//
// Returns ErrTarballExceedsCap (errors.As-detectable) when the
// cumulative unpacked bytes exceed capBytes. The cap is enforced
// after each entry so a 10 GB tarball is rejected without writing the
// full 10 GB to disk — the per-entry io.CopyN in applyEntry is the
// inner bound, this is the outer bound. The cap is on DECLARED tar
// header sizes, not actual streamed bytes: a malicious tarball
// declaring hdr.Size=1 with a 1 GB body would only consume the
// declared 1 byte toward the cap (the io.CopyN is the inner
// streamer-side guard). Build() above promotes the sentinel to
// api.ErrAppLayerTooLarge(*Problem) with the plan in context;
// direct callers (e.g. unit tests) can errors.As against
// *ErrTarballExceedsCap to inspect WrittenBytes / EntryBytes.
//
//nolint:forbidigo // tarballPath is the apid-spooled path under spoolRoot() that already passed apid's validateTarballShape (in cmd/apid/deploy_inputs.go) — bytes are validated before builderd opens them; symlink-attack on the open itself is impossible because apid wrote the file via os.Create above with a fresh random id. The "customer" framing in the doc comment refers to the *contents* of the tarball (handler code), not the file path on disk.
func ApplyTarball(staging, tarballPath string, capBytes int64) error {
	prefix, err := tarball.RootPrefix(tarballPath)
	if err != nil {
		return fmt.Errorf("rootfs: inspect tarball: %w", err)
	}
	f, err := os.Open(tarballPath)
	if err != nil {
		return fmt.Errorf("rootfs: open tarball: %w", err)
	}
	defer func() { _ = f.Close() }()
	// An earlier layer may have made /app a symlink; resolve it inside
	// staging so the tarball cannot be unpacked through it onto the host.
	appDir, err := stagingPath(staging, "app")
	if err != nil {
		return err
	}
	if err := mkdirImageDirectories(appDir, 0o755); err != nil {
		return err
	}
	return applyTarballWithCap(appDir, f, capBytes, prefix)
}

// ErrTarballExceedsCap is the sentinel returned by ApplyTarball when a
// function tarball's cumulative unpacked bytes exceed the cap. Callers
// can errors.As against it to translate to the plan-scoped
// api.ErrAppLayerTooLarge Problem.
//
// The cap is on DECLARED tar header sizes (issue #197 B3.7); a
// tarball whose entries lie about hdr.Size would under-report toward
// the cap but still be bounded by the per-entry io.CopyN inner
// guard. See ApplyTarball's doc for the full story.
type ErrTarballExceedsCap struct {
	WrittenBytes int64
	EntryBytes   int64
	CapBytes     int64
}

func (e *ErrTarballExceedsCap) Error() string {
	return fmt.Sprintf("function tarball exceeds cap: %d bytes written, %d declared in next entry, %d cap", e.WrittenBytes, e.EntryBytes, e.CapBytes)
}

// Is implements errors.Is so callers can promote with errors.Is(err, &ErrTarballExceedsCap{}).
func (e *ErrTarballExceedsCap) Is(target error) bool {
	_, ok := target.(*ErrTarballExceedsCap)
	return ok
}

// layerApplyError wraps a failure to apply image layer i. Exceeding the
// extraction budget is reported as the plan's app-layer Problem so the
// customer sees the limit and the observed size, as for the final cap.
func layerApplyError(limits api.Limits, i int, err error) error {
	var budgetErr *ErrLayerExtractionExceedsBudget
	if errors.As(err, &budgetErr) {
		return api.ErrAppLayerTooLarge(limits, budgetErr.UsedBytes+budgetErr.EntryBytes)
	}
	var entriesErr *ErrLayerExtractionTooManyEntries
	if errors.As(err, &entriesErr) {
		return api.ErrAppLayerTooManyEntries(limits, entriesErr.LimitEntries)
	}
	return fmt.Errorf("rootfs: apply layer %d: %w", i, err)
}

// applyTarballWithCap is the cap-aware variant of ApplyTarball. It
// streams the tar, accumulates each entry's declared Size into
// `written`, and bails with *ErrTarballExceedsCap once the running
// total overshoots capBytes. Symlinks and char devices contribute 0
// bytes (no file system allocation); the cap is on the on-disk size
// post-unpack, which is what the AppLayerMaxMB limit already
// constrains.
func applyTarballWithCap(dst string, r io.Reader, capBytes int64, prefix string) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("rootfs: gzip: %w", err)
	}
	defer func() { _ = zr.Close() }()
	tr := tar.NewReader(zr)
	var written int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("rootfs: read tar: %w", err)
		}
		// Symlinks / char devices / fifos / hardlinks don't allocate
		// on-disk bytes for the consumer's quota. Cap is on the
		// post-unpack size, which is what AppLayerMaxMB enforces.
		if hdr.Typeflag == tar.TypeReg {
			if capBytes > 0 && written+hdr.Size > capBytes {
				return &ErrTarballExceedsCap{
					WrittenBytes: written,
					EntryBytes:   hdr.Size,
					CapBytes:     capBytes,
				}
			}
			written += hdr.Size
		}
		archiveName := tarball.TrimLeadingDotSlash(hdr.Name)
		if prefix != "" {
			archiveName = strings.TrimSuffix(archiveName, "/")
			if archiveName == prefix {
				// The archive's wrapper directory is transport metadata,
				// not customer content.
				continue
			}
			if strings.HasPrefix(archiveName, prefix+"/") {
				archiveName = strings.TrimPrefix(archiveName, prefix+"/")
			}
		}
		// Keep every staging filesystem operation inside the positive
		// archive-name validation branch. resolveEntryPath then adds
		// containment and ancestor-symlink protection.
		if !hasParentComponent(archiveName) {
			hdr.Name = archiveName
			// resolveEntryPath rejects absolute names and clamps ancestor
			// symlinks inside the staging root before applyEntry can create
			// or replace an entry.
			target, err := resolveEntryPath(dst, archiveName)
			if err != nil {
				return err
			}
			if err := applyEntry(dst, target, hdr, tr, nil); err != nil {
				return err
			}
			continue
		}
		return fmt.Errorf("rootfs: archive entry %q contains traversal marker", hdr.Name)
	}
}

// NormalizeFunctionHandler makes the source filename agree with the runtime
// runner's manifest path. The public function contract asks customers for an
// exported handler(event, ctx) or a Fetch API export ({ fetch }), while the
// low-level runner consumes the §4.9 stdin/stdout envelope. For exported
// Node/Python handlers, generate a small protocol adapter at the manifest path
// and keep the customer's source filename intact. Protocol-style handlers
// remain supported for compatibility and are still aliased exactly as before.
func NormalizeFunctionHandler(staging, handlerPath string) error {
	clean := filepath.ToSlash(filepath.Clean(handlerPath))
	if !strings.HasPrefix(clean, "/app/") || clean == "/app/" {
		return fmt.Errorf("rootfs: invalid function handler path %q", handlerPath)
	}
	// Every path below is a guest path; the staging helpers resolve it
	// inside staging, so image symlinks under /app cannot reach the host.
	target := clean
	if _, info, err := lstatStaging(staging, target); err == nil {
		if info.IsDir() {
			// Only Python's target is the customer's own file (handler.py is
			// both source and manifest path). Node's target is the runner's
			// node22.js, which the customer never wrote, so naming it in a
			// customer-facing problem would point at the wrong file.
			if filepath.Ext(target) == ".py" {
				return api.ErrFunctionHandlerNotFound(target)
			}
			return fmt.Errorf("rootfs: function handler path %q is a directory", handlerPath)
		}
		// Python functions use /app/handler.py as both the public source
		// name and the runner's manifest path. Wrap only the documented
		// handler(event, ctx) shape; an existing protocol script is left
		// untouched.
		if filepath.Ext(target) == ".py" {
			data, _, readErr := readStagingFile(staging, target)
			if readErr != nil {
				return fmt.Errorf("rootfs: read python function source %q: %w", target, readErr)
			}
			if isPythonFunctionSource(string(data)) {
				return wrapPythonFunctionHandler(staging, target)
			}
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rootfs: stat function handler %q: %w", handlerPath, err)
	}
	if filepath.Ext(target) != ".js" && filepath.Ext(target) != ".py" && clean != "/app/handler" {
		return fmt.Errorf("rootfs: function handler %q not found", handlerPath)
	}
	sourceName := "handler.js"
	if filepath.Ext(target) == ".py" {
		sourceName = "handler.py"
	} else if clean == "/app/handler" {
		// Railpack's Go plan emits the compiled function binary as
		// /app/server. The Go runner keeps the stable function contract
		// /app/handler, so source-build OCI layers are normalized here.
		sourceName = "server"
	}
	source := filepath.Join(filepath.Dir(target), sourceName)
	if source == target {
		// Python's handler.py is both the source and the manifest path, so
		// the stat above already found no customer file there.
		if customerHandlerFile(target) {
			return api.ErrFunctionHandlerNotFound(target)
		}
		return fmt.Errorf("rootfs: function handler %q not found", handlerPath)
	}
	if _, sourceInfo, err := lstatStaging(staging, source); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if customerHandlerFile(source) {
				return api.ErrFunctionHandlerNotFound(source)
			}
			return fmt.Errorf("rootfs: function handler %q not found", handlerPath)
		}
		return fmt.Errorf("rootfs: stat function source %q: %w", source, err)
	} else if sourceInfo.IsDir() {
		if customerHandlerFile(source) {
			return api.ErrFunctionHandlerNotFound(source)
		}
		return fmt.Errorf("rootfs: function source %q is a directory", source)
	}
	if clean == "/app/handler" {
		// Go's source-build artifact is already the executable; avoid reading
		// the binary into memory just to apply the stable handler alias.
		if err := renameStagingEntry(staging, source, target); err != nil {
			return fmt.Errorf("rootfs: alias function handler %s as %s: %w", source, target, err)
		}
		return nil
	}
	data, _, err := readStagingFile(staging, source)
	if err != nil {
		return fmt.Errorf("rootfs: read function source %q: %w", source, err)
	}
	if filepath.Ext(target) == ".js" && isNodeFunctionSource(string(data)) {
		if _, err := writeStagingFile(staging, target, []byte(nodeFunctionAdapter), 0o644); err != nil {
			return fmt.Errorf("rootfs: write node function adapter %s: %w", target, err)
		}
		return nil
	}
	if err := renameStagingEntry(staging, source, target); err != nil {
		return fmt.Errorf("rootfs: alias function handler %s as %s: %w", source, target, err)
	}
	return nil
}

// customerHandlerFile reports whether a function handler path names a file
// the customer writes: a Node (.js, .mjs) or Python (.py) handler, the
// extensions api.FunctionHandlerFile accepts. A Go or binary function's
// handler is /app/server, the build's own output, so a miss there is not the
// customer's and keeps deploy_failed rather than the customer-caused
// function_handler_not_found.
func customerHandlerFile(handlerPath string) bool {
	switch filepath.Ext(handlerPath) {
	case ".js", ".mjs", ".py":
		return true
	}
	return false
}

// NormalizeFunctionHandlerFrom makes an already-built handler agree with the
// runtime runner's manifest path. Unlike NormalizeFunctionHandler, the source
// and its dependencies have already been applied from an OCI build artifact;
// only the handler entrypoint needs to be copied/aliased. Keeping this path
// separate prevents a source tarball from overwriting the dependency-complete
// Railpack output.
func NormalizeFunctionHandlerFrom(staging, sourcePath, handlerPath string) error {
	sourceClean, err := cleanFunctionPath(sourcePath, "source")
	if err != nil {
		return err
	}
	targetClean, err := cleanFunctionPath(handlerPath, "target")
	if err != nil {
		return err
	}
	// sourceClean and targetClean are guest paths; the staging helpers
	// resolve them inside staging, so image symlinks cannot reach the host.
	_, info, err := lstatStaging(staging, sourceClean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if customerHandlerFile(sourceClean) {
				// The customer's source decides this, so it carries a
				// stable code imaged keeps, not a raw rootfs error under
				// deploy_failed. The detail names the cleaned guest path
				// the build actually looked at.
				return api.ErrFunctionHandlerNotFound(sourceClean)
			}
			return fmt.Errorf("rootfs: function handler source %q not found", sourcePath)
		}
		return fmt.Errorf("rootfs: stat function handler source %q: %w", sourcePath, err)
	}
	if info.IsDir() {
		if customerHandlerFile(sourceClean) {
			return api.ErrFunctionHandlerNotFound(sourceClean)
		}
		return fmt.Errorf("rootfs: function handler source %q is a directory", sourcePath)
	}
	if sourceClean == targetClean {
		return normalizeExistingFunctionHandler(staging, targetClean)
	}
	data, _, err := readStagingFile(staging, sourceClean)
	if err != nil {
		return fmt.Errorf("rootfs: read function handler source %q: %w", sourcePath, err)
	}
	// The adapter imports the customer's file where it lives, so a handler in
	// a shared source tree keeps its relative imports (ADR-985).
	handlerRel, err := filepath.Rel(filepath.Dir(targetClean), sourceClean)
	if err != nil {
		return fmt.Errorf("rootfs: locate function handler source %q: %w", sourcePath, err)
	}
	handlerRel = filepath.ToSlash(handlerRel)
	if filepath.Ext(targetClean) == ".js" && isNodeFunctionSource(string(data)) {
		if _, err := writeStagingFile(staging, targetClean, []byte(nodeFunctionAdapterFor(handlerRel)), 0o644); err != nil {
			return fmt.Errorf("rootfs: write node function adapter %s: %w", targetClean, err)
		}
		return nil
	}
	if filepath.Ext(targetClean) == ".py" && isPythonFunctionSource(string(data)) {
		if _, err := writeStagingFile(staging, targetClean, []byte(pythonFunctionAdapterFor(handlerRel)), 0o644); err != nil {
			return fmt.Errorf("rootfs: write python function adapter %s: %w", targetClean, err)
		}
		return nil
	}
	if _, err := writeStagingFile(staging, targetClean, data, info.Mode().Perm()); err != nil {
		return fmt.Errorf("rootfs: write function handler target %q: %w", handlerPath, err)
	}
	return normalizeExistingFunctionHandler(staging, targetClean)
}

func cleanFunctionPath(path, label string) (string, error) {
	clean := filepath.ToSlash(filepath.Clean(path))
	if !strings.HasPrefix(clean, "/app/") || clean == "/app/" {
		return "", fmt.Errorf("rootfs: invalid function handler %s path %q", label, path)
	}
	return clean, nil
}

func normalizeExistingFunctionHandler(staging, handlerPath string) error {
	_, info, err := lstatStaging(staging, handlerPath)
	if err != nil {
		return fmt.Errorf("rootfs: stat function handler %q: %w", handlerPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("rootfs: function handler path %q is a directory", handlerPath)
	}
	if filepath.Ext(handlerPath) != ".py" {
		return nil
	}
	data, _, err := readStagingFile(staging, handlerPath)
	if err != nil {
		return fmt.Errorf("rootfs: read python function source %q: %w", handlerPath, err)
	}
	if isPythonFunctionSource(string(data)) {
		return wrapPythonFunctionHandler(staging, handlerPath)
	}
	return nil
}

func isNodeFunctionSource(source string) bool {
	if !strings.Contains(source, "export") {
		return false
	}
	// The legacy public shape exports handler(event, ctx). The Fetch API
	// shape exports an object with fetch(request, env, ctx). Both are
	// explicit function contracts, so either marker warrants the adapter.
	return strings.Contains(source, "handler") || strings.Contains(source, "fetch")
}

func isPythonFunctionSource(source string) bool {
	return strings.Contains(source, "def handler(") || strings.Contains(source, "async def handler(")
}

// wrapPythonFunctionHandler moves the guest file target aside to
// .faas-handler.py and writes the adapter in its place.
func wrapPythonFunctionHandler(staging, target string) error {
	impl := filepath.Join(filepath.Dir(target), ".faas-handler.py")
	implPath, err := stagingEntryPath(staging, impl)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(implPath); err == nil {
		return fmt.Errorf("rootfs: python function implementation %q already exists", impl)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rootfs: stat python function implementation %q: %w", impl, err)
	}
	if err := renameStagingEntry(staging, target, impl); err != nil {
		return fmt.Errorf("rootfs: preserve python function source: %w", err)
	}
	if _, err := writeStagingFile(staging, target, []byte(pythonFunctionAdapter), 0o644); err != nil {
		_ = renameStagingEntry(staging, impl, target)
		return fmt.Errorf("rootfs: write python function adapter %s: %w", target, err)
	}
	return nil
}

// InjectFunctionRunner copies the function runner binary at
// /usr/local/bin/faas-runner so guest-init can exec it (spec §4.9).
// Empty path = no-op (image deploys don't need it).
func InjectFunctionRunner(staging, runnerPath string) error {
	_, err := injectFunctionRunner(staging, runnerPath)
	return err
}

// injectFunctionRunner copies the runner and returns the digest of the exact
// bytes written. Keeping hashing beside the copy prevents provenance from
// drifting if the source file changes between a separate hash and injection.
func injectFunctionRunner(staging, runnerPath string) (string, error) {
	data, err := os.ReadFile(runnerPath)
	if err != nil {
		return "", fmt.Errorf("rootfs: read function runner: %w", err)
	}
	sum := sha256.Sum256(data)
	if _, err := writeStagingFile(staging, "usr/local/bin/faas-runner", data, 0o755); err != nil {
		return "", fmt.Errorf("rootfs: write function runner: %w", err)
	}
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// limitsFor resolves the plan limits a build enforces (app-layer cap,
// tarball cap). Package-level so tests can shrink the cap to a few MiB and
// exercise the violation paths without writing hundreds of megabytes to
// disk; production always resolves through api.LimitsFor.
var limitsFor = api.LimitsFor
