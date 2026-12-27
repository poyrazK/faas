package rootfs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
)

// BaseBuildInput is one base-image provisioning run.
//
// imaged startup calls BuildBase once per box lifetime to convert
// ghcr.io/poyrazk/builder-base:latest (or the configured override) into
// /srv/fc/base/builder-base.ext4 — the read-only drive0 used by builder
// microVMs (spec §4.6, two-drive scheme). The OCI image may contain
// guest-init, but the produced drive0 must own the boot contract: Linux
// executes /sbin/init from drive0 before the per-app drive1 overlay can be
// mounted. BuildBase refreshes that binary when GuestInitPath is supplied.
// It never injects app.json or a plan cap.
//
// Like BuildInput, the produced ext4 is published via Storage + StorageKey
// (production) or OutImage (legacy / integration test). Exactly one must
// be set — see Builder.validateOutputTarget for the validation rules.
type BaseBuildInput struct {
	// Layers are ALL layers of the base OCI image, bottom-to-top,
	// gzip-compressed (same wire shape as Builders expect from
	// oci.RegistryClient.PullBlob). Empty when BuildBaseFromStaging
	// is invoked with a pre-populated staging dir (ADR-053 parent-ref
	// path: the staging dir is filled by vmmd's parent materialization RPC
	// + delta layer apply loop, not by BuildBase itself).
	Layers []io.Reader
	// Storage is the artifact backend the produced ext4 is Put into.
	// Mutually exclusive with OutImage.
	Storage storage.StorageBackend
	// StorageKey is the key the produced ext4 is published under, e.g.
	// "base/<runtime>.ext4". Mutually exclusive with OutImage.
	StorageKey string
	// OutImage is the legacy on-disk target, e.g.
	// "/srv/fc/base/builder-base.ext4". Kept for the integration test;
	// production wiring uses Storage + StorageKey.
	OutImage string
	// GuestInitPath is the static PID-1 binary to install as /sbin/init in
	// the produced base artifact. Optional for legacy callers and tests;
	// production imaged supplies the arch-matched guest-init binary.
	GuestInitPath string
	// SetuidPaths are absolute guest paths that get their setuid bit back
	// after the layers are applied. Layer extraction masks every mode to
	// its permission bits (layer.go), which strips setuid from customer and
	// platform images alike; only a platform base names paths here, and
	// each must be a root-owned regular file that only root can write
	// (applyBaseSetuid). The agent base names /usr/bin/sudo
	// (ADR-20261027090013 §10).
	SetuidPaths []string
	// BeforePublish, when set, runs after mkfs and immediately before the
	// finished ext4 is Put under StorageKey (Storage targets only). An error
	// stops the publish, so the stored base keeps its previous bytes. imaged
	// uses it to withdraw the base's scan sidecar only once new bytes are
	// about to land: withdrawing it before the build refused every boot on
	// the base for the whole build (rc.415, bhs-2: ~18 min of sandbox
	// sessions refused while the agent base rebuilt).
	BeforePublish func(ctx context.Context) error
}

// BaseBuildResult reports the produced base image.
type BaseBuildResult struct {
	ImageKey        string // set when Storage + StorageKey was used
	ImagePath       string // set when OutImage was used
	SizeBytes       int64  // staged content, not complete ext4 size
	ArtifactDigest  string
	ArtifactBytes   int64
	GuestInitDigest string // actual injected /sbin/init bytes; empty without injection
}

// MkdirBaseStaging creates a fresh temp dir for a base-image staging
// tree. Exported (ADR-053) so pkg/imaged's parent-ref path can
// pre-create the dir, populate it via vmmd's parent materialization RPC
// + a delta layer apply loop, then hand it to
// BuildBaseFromStaging for mkfs. The dir is NOT auto-removed: callers
// running BuildBaseFromStaging rely on this function's sibling-temp
// pattern (mirrors publishExt4 / publishBaseExt4). Callers that want
// automatic cleanup should defer os.RemoveAll on the returned path.
//
// Staging root: when FAAS_BASE_STAGING_ROOT is set, the staging dir
// is created under that root (MkdirAll'd with 0755 so a fresh
// /dev/shm/faas-base-staging works on a reboot); otherwise the
// default `os.MkdirTemp("", ...)` is used. The cd-controlplane EX44
// ships the env var pointing at /dev/shm/faas-base-staging in
// deploy/systemd/faas-imaged.service — host /tmp is ext4 there and the
// kernel rejects overlay mounts whose upper fs doesn't support
// tmpfile with `overlayfs: upper fs does not support tmpfile`
// (parent-ref overlay mount crash-loop, 2026-08-04 → 2026-08-05;
// every cd-controlplane deploy failed for 24h). Tests stay portable
// on macOS dev units by leaving the env var unset.
func MkdirBaseStaging() (string, error) {
	return mkdirBaseTemp("FAAS_BASE_STAGING_ROOT")
}

func MkdirBaseExtraction() (string, error) {
	return mkdirBaseTemp("FAAS_BASE_EXTRACT_ROOT")
}

func mkdirBaseTemp(envKey string) (string, error) {
	root := os.Getenv(envKey)
	if root == "" {
		return os.MkdirTemp("", "faas-base-*")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("rootfs: staging root %s: %w", root, err)
	}
	return os.MkdirTemp(root, "faas-base-*")
}

// BuildBase assembles a base-image ext4 from the supplied OCI layers.
//
// Differences from Builder.Build (this is the inverse per §4.6):
//
//   - ALL layers are applied (no LayersAboveBase filter). The base is the
//     root, not a delta.
//   - No /etc/faas/app.json is injected (a base has no app).
//   - Guest-init is refreshed as /sbin/init when GuestInitPath is set. This
//     is required because PID 1 executes from drive0 before drive1 mounts.
//   - No plan / app-layer cap (the base is shared, not per-app).
//
// On error the staging dir is removed before returning. The caller owns
// the layer readers and is responsible for closing them — mirroring the
// Builder.Build contract (cmd/imaged closes them above the call).
func (b *Builder) BuildBase(ctx context.Context, in BaseBuildInput) (BaseBuildResult, error) {
	if err := validateBaseOutputTarget(in); err != nil {
		return BaseBuildResult{}, err
	}
	if len(in.Layers) == 0 {
		return BaseBuildResult{}, fmt.Errorf("rootfs: BuildBase: no layers")
	}

	staging, err := MkdirBaseExtraction()
	if err != nil {
		return BaseBuildResult{}, fmt.Errorf("rootfs: staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	for i, layer := range in.Layers {
		if err := ApplyLayerGz(staging, layer); err != nil {
			return BaseBuildResult{}, fmt.Errorf("rootfs: apply base layer %d: %w", i, err)
		}
	}
	if err := injectBaseGuestInit(staging, in.GuestInitPath); err != nil {
		return BaseBuildResult{}, err
	}
	if err := applyBaseSetuid(staging, in.SetuidPaths, 0); err != nil {
		return BaseBuildResult{}, err
	}
	if err := ensureBaseMountpoints(staging); err != nil {
		return BaseBuildResult{}, err
	}

	return b.buildBaseFromStaging(ctx, staging, in)
}

// BuildBaseFromStaging (ADR-053) is the seam used by the parent-ref
// staging path: imaged pre-populates `staging` with the parent's tree
// (materialized by vmmd) + the delta OCI layers, then calls
// BuildBaseFromStaging to mkfs + publish.
//
// `staging` MUST be a path returned by MkdirBaseStaging (or otherwise
// outside the published ext4's directory, to avoid mkfs's -d flag
// copying its own growing output back into itself — see
// publishBaseExt4's sibling-temp pattern, this comment is mirrored
// there).
//
// `in.Storage` / `in.StorageKey` / `in.OutImage` follow the same
// exclusive-or rules as BaseBuildInput. The function does NOT touch
// in.Layers (those are zero in the parent-ref path).
//
// Cleanup of `staging` is the caller's responsibility: BuildBaseFromStaging
// does not RemoveAll it (matches the "caller owns the staging tree"
// contract the parent-ref path needs — imaged cleans up after publishing).
func (b *Builder) BuildBaseFromStaging(ctx context.Context, staging string, in BaseBuildInput) (BaseBuildResult, error) {
	if err := validateBaseOutputTarget(in); err != nil {
		return BaseBuildResult{}, err
	}
	if staging == "" {
		return BaseBuildResult{}, fmt.Errorf("rootfs: BuildBaseFromStaging: empty staging dir")
	}
	if _, err := os.Stat(staging); err != nil {
		return BaseBuildResult{}, fmt.Errorf("rootfs: BuildBaseFromStaging: stat staging: %w", err)
	}
	if err := injectBaseGuestInit(staging, in.GuestInitPath); err != nil {
		return BaseBuildResult{}, err
	}
	if err := applyBaseSetuid(staging, in.SetuidPaths, 0); err != nil {
		return BaseBuildResult{}, err
	}
	if err := ensureBaseMountpoints(staging); err != nil {
		return BaseBuildResult{}, err
	}
	return b.buildBaseFromStaging(ctx, staging, in)
}

// injectBaseGuestInit installs PID 1 in the boot root. It is optional so
// low-level BuildBase tests and legacy callers remain independent of a guest
// binary path.
func injectBaseGuestInit(staging, guestInitPath string) error {
	if guestInitPath == "" {
		return nil
	}
	if err := InjectGuestInit(staging, guestInitPath); err != nil {
		return fmt.Errorf("rootfs: inject base guest-init: %w", err)
	}
	return nil
}

// BuildFullRootfsInput is the per-deployment input for the
// full-rootfs build path (ADR-141 §Decision 1). It mirrors
// BuildInput but consumes the app image's ALL layers (no
// LayersAboveBase) and threads a Resolver through layer-apply
// so named users (distroless / alpine / scratch USER=...) land on
// the image's declared uid rather than uid 0.
type BuildFullRootfsInput struct {
	Layers              []io.Reader
	Manifest            api.AppManifest
	GuestInitPath       string
	Plan                api.Plan
	Storage             storage.StorageBackend
	StorageKey          string
	OutImage            string
	TarballPath         string
	FunctionHandlerPath string
	FunctionRunnerPath  string
	SBOMRun             func(ctx context.Context, dir string) ([]byte, error)
	SBOMStorageKey      string
	// Inspect, when set, reads the image's files, at the paths of the image,
	// before the platform adds its own. An error fails the build. The files
	// are the customer's: open them only through an os.Root.
	Inspect func(dir string) error
	// CommandPATH is the effective non-secret PATH at assembly time. Nil
	// defers bare-command lookup to guest-init when runtime env is unknown.
	// Explicit command paths are always checked, relative to WorkingDir. This value
	// is used only for validation; it is never baked into the artifact.
	CommandPATH *string
	// Resolver is consulted by ApplyLayerGzWithResolver during the
	// per-entry chown path. Commit 5 lays the plumbing; commit 7
	// wires the real image-/etc/passwd parser + merge walk.
	//
	// The commit-7 implementation grows its OWN per-layer resolver
	// from the staging /etc/passwd after each apply (top-most-
	// wins merge), so the supplied `Resolver` field is currently
	// a no-op on the BuildFullRootfs path. It is preserved on
	// the wire so a future caller (per-customer override, ADR-053
	// fourth axis) can layer additional entries on top of the
	// merged map without rewriting the merge walk.
	Resolver Resolver
}

// BuildFullRootfs assembles a self-contained ext4 rootfs from ALL
// of the app image's layers (ADR-141 §Decision 1). It bypasses
// the two-drive shared-base path entirely — every per-app ext4
// carries the image's full rootfs (alpine ~40 MB, distroless ~3 MB,
// scratch ~0 MB), and the produced drive is mounted as drive0+vda
// inside the guest (no drive1 overlay layer).
//
// Reuses the same staging + InjectManifest + InjectGuestInit +
// mkfs + Storage.Put pipeline as Build. The per-entry chown path
// threads a per-layer resolver grown from the staging /etc/passwd
// (commit 7) so named users (`Uname!=""`, `Uid=0` — the distroless /
// alpine shape) land on the image's declared uid rather than uid 0
// inside the guest.
func (b *Builder) BuildFullRootfs(ctx context.Context, in BuildFullRootfsInput) (BuildResult, error) {
	limits, ok := limitsFor(in.Plan)
	if !ok {
		return BuildResult{}, fmt.Errorf("rootfs: unknown plan %q", in.Plan)
	}
	if err := in.Manifest.Validate(); err != nil {
		return BuildResult{}, err
	}
	if err := validateFullRootfsOutputTarget(in); err != nil {
		return BuildResult{}, err
	}

	staging, err := os.MkdirTemp("", "faas-fullrootfs-*")
	if err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: staging dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	// Apply ALL layers with a per-layer resolver that grows after
	// every apply. The order matches ADR-142 §Decision 3: top-most
	// layer wins for any given name (overlay semantics). After each
	// apply, re-parse the staging /etc/passwd (now the merged
	// top-most view); add new entries to the map. Layers N+1 see
	// the merged resolver.
	//
	// The resolver is what preserves named-user chown correctness
	// at apply-time — without it, an image declaring
	// `Uname="node", Uid=0` lands on uid 0 in the guest, which
	// spec §11 forbids.
	passwdEntries := make(map[string]PasswdEntry)
	resolver := in.Resolver
	budgetBytes := limits.LayerExtractionBudgetBytes()
	budget := newExtractionBudget(budgetBytes)
	if len(in.Layers) > 0 {
		// Layer zero may introduce /etc/passwd and files whose tar headers
		// use that layer's named users. Spool it once so it can be applied
		// first to discover the passwd table and then replayed with the
		// resolver. Pull blob readers are generally forward-only, so this
		// cannot rely on io.Seeker.
		layer0, cleanup, err := spoolFullRootfsLayer(in.Layers[0], budgetBytes)
		if err != nil {
			return BuildResult{}, layerApplyError(limits, 0, err)
		}
		defer cleanup()
		// layer0 is a server-owned temporary spool created above; it is not
		// a customer-controlled path.
		f, err := os.Open(layer0) //nolint:forbidigo
		if err != nil {
			return BuildResult{}, fmt.Errorf("rootfs: open layer 0: %w", err)
		}
		// The resolved pass below rewrites the same entries, so the
		// discovery pass has a budget of its own.
		err = applyLayerGzWithResolverBudget(staging, forwardLayerVerification(f, in.Layers[0]), nil, newExtractionBudget(budgetBytes))
		_ = f.Close()
		if err != nil {
			return BuildResult{}, layerApplyError(limits, 0, err)
		}
		entries, perr := parseStagingPasswd(staging)
		if perr != nil {
			return BuildResult{}, fmt.Errorf("rootfs: parse layer 0 /etc/passwd: %w", perr)
		}
		if entries != nil {
			passwdEntries = entries
		}
		resolver = NewPasswdResolver(passwdEntries)
		f, err = os.Open(layer0) //nolint:forbidigo // layer0 is a server-owned temporary spool
		if err != nil {
			return BuildResult{}, fmt.Errorf("rootfs: reopen layer 0: %w", err)
		}
		err = applyLayerGzWithResolverBudget(staging, forwardLayerVerification(f, in.Layers[0]), resolver, budget)
		_ = f.Close()
		if err != nil {
			return BuildResult{}, layerApplyError(limits, 0, err)
		}
	}
	for i := 1; i < len(in.Layers); i++ {
		layer := in.Layers[i]
		if err := applyLayerGzWithResolverBudget(staging, layer, resolver, budget); err != nil {
			return BuildResult{}, layerApplyError(limits, i, err)
		}
		// Re-parse the top-most /etc/passwd after each apply.
		// Last-writer-wins semantics: if layer N+1 ships a
		// `/etc/passwd` that overrides the entry for `root`,
		// the layer N+1 entry replaces layer N's. Same shape as
		// the per-layer tar apply above — the staging file is
		// always the merged top-most view.
		if entries, perr := parseStagingPasswd(staging); perr != nil {
			return BuildResult{}, fmt.Errorf("rootfs: parse layer %d /etc/passwd: %w", i, perr)
		} else if entries == nil {
			// A whiteout can remove /etc/passwd. The merged view then has
			// no named users; retaining an entry from a lower layer would
			// let a later tar header resolve against a file the image no
			// longer contains.
			passwdEntries = make(map[string]PasswdEntry)
		} else {
			// /etc/passwd is a regular file, so a later layer replaces the
			// complete file. Use that top-most view as the resolver table;
			// merging rows from a lower copy would resurrect deleted users.
			passwdEntries = entries
		}
		resolver = NewPasswdResolver(passwdEntries)
	}
	if in.Inspect != nil {
		if err := in.Inspect(staging); err != nil {
			return BuildResult{}, err
		}
	}
	// Mark the published tree after customer layers have been applied. The
	// marker is consumed by guest-init before pivot_root; it is deliberately
	// written here rather than accepted from the image so ordinary two-drive
	// images cannot request the full-rootfs boot mode themselves.
	if err := removeFullRootfsMarker(staging); err != nil {
		return BuildResult{}, err
	}
	if err := writeFullRootfsMarker(staging); err != nil {
		return BuildResult{}, err
	}
	// Full-rootfs deployments may attach sidecar image drives beneath the
	// main root. Reserve the platform-owned mount tree while the image is
	// still in the trusted staging directory so a customer layer cannot turn
	// it into a file or an escaping symlink.
	if err := ensureRuntimeDirectory(staging, strings.TrimPrefix(api.FullRootfsSidecarMountPath, "/")); err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: full-rootfs sidecar mount root: %w", err)
	}
	// Function-deploy path (spec §4.9, M7). Same semantics as Build;
	// the cap is the plan's AppLayerMaxMB — full-rootfs deployments
	// still respect the per-plan storage envelope.
	if in.TarballPath != "" {
		capBytes := int64(limits.AppLayerMaxMB) * 1024 * 1024
		if err := ApplyTarball(staging, in.TarballPath, capBytes); err != nil {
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
	runnerDigest := ""
	if in.FunctionRunnerPath != "" {
		var err error
		runnerDigest, err = injectFunctionRunner(staging, in.FunctionRunnerPath)
		if err != nil {
			return BuildResult{}, err
		}
	}
	if err := InjectGuestInit(staging, in.GuestInitPath); err != nil {
		return BuildResult{}, err
	}
	if err := InjectManifest(staging, in.Manifest); err != nil {
		return BuildResult{}, err
	}

	// buildPasswdTable writes the merged /etc/passwd map (built
	// per-layer above) into a binary /etc/faas/app_passwd table
	// guest-init reads at boot (M-3 commit 8 wires the reader).
	// The map is the source of truth here — the staging
	// /etc/passwd file is also written, mirroring the standard
	// layout for any tooling that expects it. ADR-142 §Decision 3.
	//
	// Cap is the per-plan api.UserUIDOverrideMax[plan] (M-3 commit
	// 9). Unknown plan → 0 cap (no entries written); the metric
	// fires `over_cap` and the build still proceeds. Hobby 16 /
	// Pro 64 / Scale 256.
	if err := writePasswdTable(staging, passwdEntries, api.UserUIDOverrideMax[in.Plan]); err != nil {
		return BuildResult{}, fmt.Errorf("rootfs: build passwd table: %w", err)
	}
	if err := validateFullRootfsLaunch(staging, in.Manifest, in.CommandPATH); err != nil {
		return BuildResult{}, err
	}

	stats, err := InspectStaging(staging)
	if err != nil {
		return BuildResult{}, err
	}
	if sizeMB, err := CheckCapForFullRootfsStaging(limits, stats); err != nil {
		return BuildResult{}, withLayerBreakdown(err, limits, staging, sizeMB, stats.ContentBytes, true)
	}
	// Full-rootfs workloads use the image itself as their writable root.
	// Give them the same total logical capacity promised by
	// ephemeral_disk_max_mb and bake it into the deployment artifact so
	// restore never needs to grow the filesystem in the wake path.
	sizeMB := limits.EphemeralDiskMaxMB()
	// M-3 commit 9 / ADR-141 §Decision 5: per-plan ceiling on
	// the unpacked full-rootfs staging tree size. Hobby 256 MB /
	// Pro 1 GB / Scale 4 GB; unknown plan → no extra cap (the
	// two-drive AppLayerMaxMB check above still applies). The
	// error path returns a stable CodeImageManifestInvalid so
	// the dispatch site can map it via api.SentinelToCode.
	if maxBytes, ok := api.MaxFullRootfsLayerBytes[in.Plan]; ok && maxBytes > 0 {
		if stats.ContentBytes > maxBytes {
			sizeMB, _ := CheckCapForFullRootfsStaging(limits, stats)
			return BuildResult{}, withCeilingBreakdown(api.ErrAppLayerTooLarge(limits, stats.ContentBytes), limits, staging, sizeMB, stats.ContentBytes, maxBytes)
		}
	}

	// ADR-141 §Decision 5: SBOM emission runs on the full-rootfs
	// staging dir, mirroring the two-drive Build path. Best-effort
	// like Build: a syft error or non-JSON output leaves SBOMKey
	// empty and the build still succeeds.
	sbomKey, sbomErr := b.emitFullRootfsSBOM(ctx, in, staging)
	if sbomErr != nil {
		_ = sbomErr
	}

	// Full-rootfs: stageAppUpper is NOT applied (the full rootfs
	// is the produced drive — drive0+vda, not drive1). The guest
	// sees drive0 as root directly; no overlayfs assembly.
	identity, err := b.publishExt4FullRootfs(ctx, in, staging, sizeMB)
	if err != nil {
		if mkfsOutOfSpace(err) {
			// The estimate admitted an image the filesystem could not
			// hold; it is still the image's size, not a platform fault.
			requiredMB := max(sizeMB+1, BlockSizeMB(stats, sizeMB, 0))
			return BuildResult{}, withLayerBreakdown(api.ErrAppLayerTooLarge(limits, int64(requiredMB)*mib), limits, staging, requiredMB, stats.ContentBytes, true)
		}
		return BuildResult{}, err
	}

	res := BuildResult{
		SizeMB:         sizeMB,
		ContentBytes:   stats.ContentBytes,
		ArtifactDigest: identity.Digest,
		ArtifactBytes:  identity.Bytes,
		SBOMKey:        sbomKey,
		RunnerDigest:   runnerDigest,
	}
	if in.OutImage != "" {
		res.ImagePath = in.OutImage
	} else {
		res.ImageKey = in.StorageKey
	}
	return res, nil
}

// spoolFullRootfsLayer copies the compressed layer to a temporary file. The
// copy stops past maxBytes: a compressed layer larger than the extraction
// budget cannot fit it once extracted.
func spoolFullRootfsLayer(r io.Reader, maxBytes int64) (string, func(), error) {
	f, err := os.CreateTemp("", "faas-fullrootfs-layer-*.tar.gz")
	if err != nil {
		return "", func() {}, err
	}
	path := f.Name()
	cleanup := func() { _ = os.Remove(path) }
	n, err := io.Copy(f, io.LimitReader(r, maxBytes+1))
	if err == nil && n > maxBytes {
		err = &ErrLayerExtractionExceedsBudget{EntryBytes: n, LimitBytes: maxBytes}
	}
	if err != nil {
		_ = f.Close()
		cleanup()
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return path, cleanup, nil
}

func writeFullRootfsMarker(staging string) error {
	if _, err := writeStagingFile(staging, api.FullRootfsMarkerPath, []byte(api.FullRootfsMarkerValue), 0o444); err != nil {
		return fmt.Errorf("rootfs: write full-rootfs marker: %w", err)
	}
	return nil
}

func removeFullRootfsMarker(staging string) error {
	path, err := fullRootfsMarkerPath(staging)
	if err != nil {
		return fmt.Errorf("rootfs: resolve full-rootfs marker: %w", err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("rootfs: remove full-rootfs marker: %w", err)
	}
	return nil
}

// fullRootfsMarkerPath applies the same ancestor-symlink containment checks
// used for OCI entries. Marker operations happen after layer extraction, so
// using filepath.Join directly here could follow an image-provided `etc` or
// `faas` symlink into the host filesystem.
func fullRootfsMarkerPath(staging string) (string, error) {
	return resolveEntryPath(staging, strings.TrimPrefix(api.FullRootfsMarkerPath, "/"))
}

// passwdTablePath is the on-disk location of the binary passwd
// table guest-init reads at boot. ADR-142 §Decision 3.
//
// Format (per record, big-endian, contiguous, no padding):
//
//	bytes 0..3   uint32  uid
//	bytes 4..7   uint32  gid
//	byte  8      uint8   name length (0..255)
//	bytes 9..9+N name (UTF-8, no NUL terminator)
//
// Records are sorted ascending by name so guest-init can
// binary-search in O(log N) on every lookup. The file is owned
// by root:root mode 0o644 — readable by the app user inside the
// guest but not writable.
const passwdTablePath = "/etc/faas/app_passwd"

// parseStagingPasswd reads the merged /etc/passwd at the staging
// dir's root after a layer apply. Returns nil + no error when the
// file is missing (an image without /etc/passwd — extremely rare).
// Caller merges the entries into the rolling map (top-most-wins
// semantics: if the file is present, the most recent apply is the
// source of truth).
func parseStagingPasswd(staging string) (map[string]PasswdEntry, error) {
	// The image controls etc/passwd, including whether it is a symlink, so it
	// is resolved inside staging: a link to a host file must not be read.
	f, _, err := openStagingFile(staging, "etc/passwd")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return ParsePasswd(f)
}

// writePasswdTable writes the merged /etc/passwd map to two places:
//  1. /etc/passwd — standard text form, so any tooling inside the
//     guest that expects a real passwd file finds one. The text
//     form is rebuilt from the same map (top-most-wins by name
//     sort order) so the two views are byte-identical for any
//     given name.
//  2. /etc/faas/app_passwd — binary form guest-init reads at boot
//     (commit 8). Sorted by name. Capped at maxEntries; over-cap
//     images increment the over_cap counter so the dashboard
//     tripwires without polluting the success series.
//
// Errors:
//   - directory creation fails → wrapped.
//   - /etc/passwd write fails → wrapped.
//   - binary table write fails → wrapped.
//
// The on-disk format is fixed (see passwdTablePath comment); any
// future widening MUST either be additive (new file alongside)
// or gated on a new migration.
func writePasswdTable(staging string, entries map[string]PasswdEntry, maxEntries int) error {
	if ops != nil {
		if c := ops.PasswdEntries("ok"); c != nil {
			c.Add(float64(len(entries)))
		}
		if len(entries) > maxEntries {
			if c := ops.PasswdEntries("over_cap"); c != nil {
				c.Inc()
			}
		}
	}
	// Build the sorted name list — used for both the text form
	// and the binary form. Top-most-wins is enforced by the
	// caller (entries[k] = v at the merge site).
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sortStrings(names)

	// Keep the image's original /etc/passwd when it supplied one. Rewriting
	// it would discard the gecos, home, shell, and password fields that
	// container tooling may rely on. The synthetic form is only a fallback
	// for callers that provide an entry map without an existing file.
	if len(entries) > 0 {
		textPath, err := stagingEntryPath(staging, "etc/passwd")
		if err != nil {
			return fmt.Errorf("rootfs: resolve /etc/passwd: %w", err)
		}
		if _, err := os.Lstat(textPath); errors.Is(err, os.ErrNotExist) {
			var buf strings.Builder
			for _, n := range names {
				e := entries[n]
				// Standard 7-field colon-separated form. We do not write a
				// password hash; the guest has no shadow file by default.
				fmt.Fprintf(&buf, "%s:x:%d:%d::/home/%s:/sbin/nologin\n",
					e.Name, e.Uid, e.Gid, e.Name)
			}
			if _, err := writeStagingFile(staging, "etc/passwd", []byte(buf.String()), 0o644); err != nil {
				return fmt.Errorf("rootfs: write /etc/passwd: %w", err)
			}
		} else if err != nil {
			return fmt.Errorf("rootfs: inspect /etc/passwd: %w", err)
		}
	}

	// Cap the binary table at maxEntries. Excess entries are
	// silently dropped (the metric fires above so the dashboard
	// sees it). The text file still carries the full set so any
	// guest tooling that reads /etc/passwd sees the real image
	// shape.
	binNames := names
	if maxEntries <= 0 {
		binNames = nil
	} else if len(binNames) > maxEntries {
		binNames = binNames[:maxEntries]
	}

	// Build the binary table: header per record, contiguous.
	var bin bytes.Buffer
	bin.Grow(len(binNames) * (4 + 4 + 1 + 16))
	for _, n := range binNames {
		e := entries[n]
		if len(n) > 255 {
			// Pathological image with a >255-byte user name.
			// Skip silently — the metric counter would have
			// fired above. The text form still carries it.
			continue
		}
		// Keep the guest-side resolver within the same uid/gid policy as
		// tar ownership application. The explicit bounds also make the
		// narrowing conversion to the table's uint32 fields safe on every
		// architecture; out-of-range rows remain available in the image's
		// text /etc/passwd but are not trusted for boot-time lookup.
		if e.Uid < 0 || e.Uid > 65534 || e.Gid < 0 || e.Gid > 65534 {
			continue
		}
		var uidBytes [4]byte
		var gidBytes [4]byte
		binaryBigEndianPutUint32(uidBytes[:], uint32(e.Uid))
		binaryBigEndianPutUint32(gidBytes[:], uint32(e.Gid))
		bin.Write(uidBytes[:])
		bin.Write(gidBytes[:])
		bin.WriteByte(byte(len(n)))
		bin.Write([]byte(n))
	}

	if _, err := writeStagingFile(staging, passwdTablePath, bin.Bytes(), 0o644); err != nil {
		return fmt.Errorf("rootfs: write %s: %w", passwdTablePath, err)
	}
	return nil
}

// sortStrings is a tiny insertion-sort helper that avoids importing
// "sort" into this hot path. The passwd table is ≤ 256 entries so
// O(N²) is fine and saves a package-level dependency.
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		j := i
		for j > 0 && s[j-1] > s[j] {
			s[j-1], s[j] = s[j], s[j-1]
			j--
		}
	}
}

// binaryBigEndianPutUint32 encodes a uint32 big-endian into the
// first 4 bytes of buf. Avoids importing "encoding/binary" —
// keeps the build_base.go self-contained.
func binaryBigEndianPutUint32(buf []byte, v uint32) {
	buf[0] = byte(v >> 24)
	buf[1] = byte(v >> 16)
	buf[2] = byte(v >> 8)
	buf[3] = byte(v)
}

// emitFullRootfsSBOM is the full-rootfs sibling of emitSBOM — same
// best-effort semantics, scopes the SBOM to the full-rootfs
// staging dir.
func (b *Builder) emitFullRootfsSBOM(ctx context.Context, in BuildFullRootfsInput, staging string) (string, error) {
	if in.SBOMRun == nil {
		return "", nil
	}
	if in.Storage == nil || in.SBOMStorageKey == "" {
		return "", nil
	}
	body, _ := in.SBOMRun(ctx, staging) //nolint:nilerr
	if !json.Valid(body) {
		return "", nil
	}
	if err := in.Storage.Put(ctx, in.SBOMStorageKey, bytes.NewReader(body)); err != nil {
		return "", nil //nolint:nilerr
	}
	return in.SBOMStorageKey, nil
}

// publishExt4FullRootfs is the full-rootfs sibling of publishExt4.
// Same mkfs.ext4 + Storage.Put pipeline; no drive1 wrapper, no
// overlayfs staging.
func (b *Builder) publishExt4FullRootfs(ctx context.Context, in BuildFullRootfsInput, staging string, sizeMB int) (ArtifactIdentity, error) {
	if in.OutImage != "" {
		if err := os.MkdirAll(filepath.Dir(in.OutImage), 0o755); err != nil {
			return ArtifactIdentity{}, fmt.Errorf("rootfs: mkdir full-rootfs out dir: %w", err)
		}
		if err := b.run.Run(ctx, FullRootfsMkfsCommand(staging, in.OutImage, sizeMB)); err != nil {
			return ArtifactIdentity{}, fmt.Errorf("rootfs: full-rootfs mkfs: %w", err)
		}
		return artifactIdentityFromPath(ctx, in.OutImage)
	}
	// Keep the mkfs output beside the staging directory. This avoids
	// copying a growing ext4 file into the staging tree when mkfs.ext4
	// walks -d, and mirrors publishExt4's atomic Storage.Put flow.
	tmp, err := os.CreateTemp(filepath.Dir(staging), "faas-fullrootfs-mkfs-*.ext4")
	if err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: create full-rootfs tmp ext4: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ArtifactIdentity{}, fmt.Errorf("rootfs: close full-rootfs tmp ext4: %w", err)
	}
	defer func() { _ = os.Remove(tmpPath) }()
	if err := b.run.Run(ctx, FullRootfsMkfsCommand(staging, tmpPath, sizeMB)); err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: full-rootfs mkfs: %w", err)
	}
	// tmpPath was created in the builder-owned temporary directory above;
	// it is not a customer-controlled path.
	f, err := os.Open(tmpPath) //nolint:forbidigo
	if err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: open full-rootfs mkfs output: %w", err)
	}
	defer func() { _ = f.Close() }()
	identity, err := publishArtifactIdentity(ctx, in.Storage, in.StorageKey, f)
	if err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: publish full-rootfs %q: %w", in.StorageKey, err)
	}
	if err := b.signPublished(ctx, in.StorageKey, identity); err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: sign full-rootfs %q: %w", in.StorageKey, err)
	}
	return identity, nil
}

// validateFullRootfsOutputTarget mirrors validateOutputTarget for
// the full-rootfs BuildFullRootfsInput (Storage + StorageKey
// mutually exclusive with OutImage; SBOMStorageKey requires
// SBOMRun).
func validateFullRootfsOutputTarget(in BuildFullRootfsInput) error {
	if (in.Storage == nil) == (in.OutImage == "") {
		return fmt.Errorf("rootfs: exactly one of Storage or OutImage must be set")
	}
	if in.Storage != nil && in.StorageKey == "" {
		return fmt.Errorf("rootfs: StorageKey required when Storage is set")
	}
	if in.SBOMRun != nil && in.SBOMStorageKey == "" {
		return fmt.Errorf("rootfs: SBOMStorageKey required when SBOMRun is set")
	}
	return nil
}

// ensureBaseMountpoints creates directories that must exist on the read-only
// boot root before guest-init can mount drive1. OCI layers commonly omit empty
// pseudo-filesystem mountpoints, but guest-init runs with the base root
// read-only, so it cannot create them during boot. Keep this list in sync with
// the mounts performed by guest-init before and after pivot_root.
func ensureBaseMountpoints(staging string) error {
	for _, path := range []string{
		"dev",
		"overlay",
		"proc",
		"run",
		"sys",
		"sys/fs/cgroup",
		"tmp",
	} {
		if err := mkdirStaging(staging, path, 0o755); err != nil {
			return fmt.Errorf("rootfs: create base mountpoint %q: %w", path, err)
		}
	}
	return nil
}

// buildBaseFromStaging is the shared tail of BuildBase (apply-all
// path) and BuildBaseFromStaging (ADR-053 parent-ref path): measure,
// mkfs, publish. Extracted so both paths share the same padding +
// signing + storage Put semantics.
//
// Sizing uses BasePaddedSizeMB (small-file-ratio-aware) rather than
// PaddedSizeMB because base images — particularly the Debian 12-slim
// parent (ADR-053) — are dominated by tiny files like
// /usr/share/zoneinfo/*. The 10 % slack PaddedSizeMB adds is far too
// tight for that shape; the previous formula left imaged's
// base-debian-parent staging ENOSPC-failing inside mkfs.ext4 -d (EX44
// run 30656504195, 2026-07-31). inspectBaseStaging walks the tree once;
// the cost is dwarfed by the mkfs that follows.
func (b *Builder) buildBaseFromStaging(ctx context.Context, staging string, in BaseBuildInput) (BaseBuildResult, error) {
	stats, err := inspectBaseStaging(staging)
	if err != nil {
		return BaseBuildResult{}, err
	}
	guestDigest := ""
	if in.GuestInitPath != "" {
		initPath, err := stagingPath(staging, "sbin/init")
		if err != nil {
			return BaseBuildResult{}, err
		}
		guest, err := artifactIdentityFromPath(ctx, initPath)
		if err != nil {
			return BaseBuildResult{}, fmt.Errorf("rootfs: hash injected guest-init: %w", err)
		}
		guestDigest = guest.Digest
	}

	identity, err := b.publishBaseExt4(ctx, in, staging, BasePaddedSizeMB(stats.ContentBytes, stats.SmallRatio))
	if err != nil {
		return BaseBuildResult{}, err
	}

	res := BaseBuildResult{SizeBytes: stats.ContentBytes, ArtifactDigest: identity.Digest, ArtifactBytes: identity.Bytes, GuestInitDigest: guestDigest}
	if in.OutImage != "" {
		res.ImagePath = in.OutImage
	} else {
		res.ImageKey = in.StorageKey
	}
	return res, nil
}

// publishBaseExt4 mirrors Builder.publishExt4 but writes via the base
// path: mkfs into a tmp file, Put under StorageKey. The legacy OutImage
// path mkfs-es directly into OutImage (matches the pre-#96 behaviour).
func (b *Builder) publishBaseExt4(ctx context.Context, in BaseBuildInput, staging string, sizeMB int) (ArtifactIdentity, error) {
	if in.OutImage != "" {
		if err := b.runBaseMkfs(ctx, staging, in.OutImage, sizeMB, in.GuestInitPath != ""); err != nil {
			return ArtifactIdentity{}, fmt.Errorf("rootfs: base mkfs: %w", err)
		}
		return artifactIdentityFromPath(ctx, in.OutImage)
	}
	// mkfs's -d flag populates the new image from `staging`; the output file
	// must therefore live outside that tree and its tmpfs staging budget.
	tmpPath, err := createBaseTemp("faas-base-mkfs-*.ext4")
	if err != nil {
		return ArtifactIdentity{}, err
	}
	defer func() { _ = os.Remove(tmpPath) }()
	if err := b.runBaseMkfs(ctx, staging, tmpPath, sizeMB, in.GuestInitPath != ""); err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: base mkfs: %w", err)
	}
	if in.BeforePublish != nil {
		if err := in.BeforePublish(ctx); err != nil {
			return ArtifactIdentity{}, fmt.Errorf("rootfs: before publishing base %q: %w", in.StorageKey, err)
		}
	}
	return b.publishBaseFile(ctx, in.Storage, in.StorageKey, tmpPath)
}

// createBaseTemp creates an empty scratch file for a base image under
// FAAS_BASE_TMP_ROOT (the host's large ext4 scratch area on production
// nodes) or the system temp dir. The caller removes it.
func createBaseTemp(pattern string) (string, error) {
	tmpRoot := os.Getenv("FAAS_BASE_TMP_ROOT")
	if tmpRoot == "" {
		tmpRoot = os.TempDir()
	}
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		return "", fmt.Errorf("rootfs: create base tmp root: %w", err)
	}
	tmp, err := os.CreateTemp(tmpRoot, pattern)
	if err != nil {
		return "", fmt.Errorf("rootfs: create base tmp ext4: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("rootfs: close base tmp ext4: %w", err)
	}
	return tmpPath, nil
}

// publishBaseFile publishes a finished base image, records its complete
// artifact identity and signs it.
func (b *Builder) publishBaseFile(ctx context.Context, be storage.StorageBackend, key, path string) (ArtifactIdentity, error) {
	// nolint:forbidigo // path is a daemon-internal scratch file from
	// createBaseTemp that the builder just wrote. Not a customer path.
	f, err := os.Open(path)
	if err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: open base image: %w", err)
	}
	defer func() { _ = f.Close() }()
	identity, err := publishArtifactIdentity(ctx, be, key, f)
	if err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: publish base %q: %w", key, err)
	}
	// ADR-038: mirror publishExt4's sign call. The base sig lives
	// at sigs/<StorageKey>.sig — same convention as the app-layer
	// path; schedd's verify side derives the sig key from the
	// layer key the same way (sigs/<layerKey>.sig). imaged's
	// startup restages + signs the base on first run if no sig
	// exists (see pkg/imaged/base_stage.go); app layers re-sign on
	// the next deploy.
	if err := b.signPublished(ctx, key, identity); err != nil {
		return ArtifactIdentity{}, fmt.Errorf("rootfs: sign base %q: %w", key, err)
	}
	return identity, nil
}

const (
	// mkfs.ext4 -d reports block exhaustion from the populate phase rather
	// than returning a machine-readable required size. Base trees can gain
	// many inode- and block-heavy files between runtime refreshes, so retry a
	// bounded number of times with additional room instead of publishing a
	// partial image or crash-looping imaged on a one-shot sizing miss.
	baseMkfsMaxAttempts = 4
	baseMkfsGrowthPct   = 25
	baseMkfsGrowthFloor = 16
)

func (b *Builder) runBaseMkfs(ctx context.Context, staging, outImage string, sizeMB int, pmemReady bool) error {
	if sizeMB < MinLayerMB {
		sizeMB = MinLayerMB
	}
	lastSize := sizeMB
	var lastErr error
	for attempt := 0; attempt < baseMkfsMaxAttempts; attempt++ {
		lastSize = sizeMB
		if err := b.run.Run(ctx, BaseMkfsCommand(staging, outImage, sizeMB, pmemReady)); err == nil {
			return nil
		} else {
			lastErr = err
			if !baseMkfsNeedsMoreSpace(err) || attempt == baseMkfsMaxAttempts-1 {
				break
			}
		}
		growth := sizeMB * baseMkfsGrowthPct / 100
		if growth < baseMkfsGrowthFloor {
			growth = baseMkfsGrowthFloor
		}
		sizeMB += growth
	}
	return fmt.Errorf("mkfs.ext4 -d exhausted base image sizing after %d attempt(s) at %d MiB: %w", baseMkfsMaxAttempts, lastSize, lastErr)
}

func baseMkfsNeedsMoreSpace(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "could not allocate block") ||
		strings.Contains(message, "no space left") ||
		strings.Contains(message, "populating file system")
}

// validateBaseOutputTarget enforces the same exclusive-or rule as
// BuildInput.validateOutputTarget. The two helpers live separately
// because the input structs differ and a single generic helper would
// need a shared interface that adds nothing for the call sites.
func validateBaseOutputTarget(in BaseBuildInput) error {
	hasStorage := in.Storage != nil && in.StorageKey != ""
	hasOut := in.OutImage != ""
	switch {
	case hasStorage && hasOut:
		return errors.New("rootfs: BaseBuildInput has both Storage and OutImage set; pick one")
	case !hasStorage && !hasOut:
		return errors.New("rootfs: BaseBuildInput has neither Storage nor OutImage set")
	case hasStorage && in.StorageKey == "":
		return errors.New("rootfs: BaseBuildInput has Storage but empty StorageKey")
	case hasStorage && in.Storage == nil:
		return errors.New("rootfs: BaseBuildInput has StorageKey but nil Storage")
	}
	return nil
}
