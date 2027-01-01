// Package imaged — deploy-pipeline orchestrator. imaged owns the OCI→rootfs
// conversion and snapshot writes (spec §4.6, ADR-003, ADR-005). It is the
// only writer to the `snapshots` table; apid writes deployment rows, imaged
// advances them through `pending → building → imaging → snapshotting → live`
// via pg_notify + state.Store updates.
package imaged

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/abusescan"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/buildcache"
	"github.com/onebox-faas/faas/pkg/buildexport"
	"github.com/onebox-faas/faas/pkg/cosign"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/registryproxy"
	"github.com/onebox-faas/faas/pkg/rehearsalcommand"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/whycopy"
	"github.com/onebox-faas/faas/pkg/wire"
)

const defaultHealthzPath = "/healthz"

// Notifier is the minimal interface imaged needs from pkg/db. The real
// implementation is db.Notify (postgres LISTEN/NOTIFY); tests inject a fake.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
}

// ArtifactReplicator is an optional handoff for split-box deployments that
// still use the local storage backend. It runs after imaged has published and
// signed an app-layer ext4 and before snapshot_prime is emitted, so schedd can
// verify the same layer on the control-plane host without racing an
// eventually-consistent file copy. OCI-backed deployments do not need this
// hook: the shared registry is already the authoritative artifact store.
type ArtifactReplicator interface {
	Replicate(ctx context.Context, layerKey string) error
}

// LayerBuilder is the slice of rootfs.Builder that imaged uses. Defining it
// here keeps the production *rootfs.Builder seamless while letting tests
// substitute a fake without dragging in a host mkfs binary.
type LayerBuilder interface {
	Build(ctx context.Context, in rootfs.BuildInput) (rootfs.BuildResult, error)
	// BuildBase handles the M6 base-image path (spec §4.6 two-drive):
	// assemble ALL layers of a shared read-only base into /srv/fc/base/*.ext4
	// so cold-boot can pass it as drive0. The base pipeline is the inverse
	// of Build: no app manifest injection, no plan cap, every layer applied.
	BuildBase(ctx context.Context, in rootfs.BaseBuildInput) (rootfs.BaseBuildResult, error)
	// BuildBaseFromStaging (ADR-053) mkfs-es an already-populated
	// staging dir into the canonical base ext4. The imaged
	// parent-ref branch cp -a's the parent's tree into a fresh
	// MkdirBaseStaging dir, applies ONLY the runtime delta OCI
	// layers via ApplyLayerGz, and hands the dir here — mkfs +
	// publish, no layer apply inside Build.
	BuildBaseFromStaging(ctx context.Context, staging string, in rootfs.BaseBuildInput) (rootfs.BaseBuildResult, error)
	// BuildFullRootfs (ADR-141 §Decision 1)
	// assembles a self-contained ext4 rootfs from ALL of the app
	// image's layers — bypasses the two-drive shared-base path
	// entirely. Used by imaged.buildFullRootfsLayer when the app
	// image is NOT built FROM one of our runner-* bases.
	BuildFullRootfs(ctx context.Context, in rootfs.BuildFullRootfsInput) (rootfs.BuildResult, error)
}

// Handler is the imaged orchestrator. It owns the transition walk that
// advances a deployment row through the build pipeline until a snapshot row
// exists, at which point schedd picks it up on the next reaper tick.
type Handler struct {
	executionEnvironmentsEnabled bool
	validatorArtifactCheck       func(context.Context, string, string) error
	store                        state.Store
	notif                        Notifier
	oci                          oci.Puller
	builder                      LayerBuilder
	// layerDigests remembers the digest of each layer this process just
	// published, so the deploy scan does not hash the same bytes again.
	layerDigests *publishedLayerDigests
	// verifiedBases remembers the base artifacts this process verified
	// from its node cache (ADR-595 amendment 2026-11-17).
	verifiedBases *verifiedBaseFiles
	// runtimeBaseRetries defers a preparation whose runtime-base staging
	// lost to another node's base to the recovery loop; nil defers nothing.
	runtimeBaseRetries *runtimeBaseRetries
	// startupBaseRetry bounds how long this start stages a base again after
	// another node changed it; nil retries nothing.
	startupBaseRetry *startupBaseRetry
	// deferredScans runs the deploy scan after the snapshot handoff when
	// the app does not gate on it (ADR-075 amendment 2026-11-17); nil
	// scans every deploy before the handoff.
	deferredScans *deferredScans
	// layerReuse is the app layer reuse index (ADR-20261112170911); nil
	// turns reuse off.
	layerReuse       *layerReuseIndex
	layerReuseMetric *prometheus.CounterVec
	guestInitDigests fileDigests
	log              *slog.Logger
	// sandboxBaseRetryFirst is the first wait before a failed optional
	// sandbox base staging is retried; zero is the package default.
	sandboxBaseRetryFirst time.Duration
	// profilingOnDemand stamps dormant guest collectors into manifests for
	// plans that include profiling (ADR-1155, FAAS_PROFILING_ON_DEMAND).
	profilingOnDemand bool
	// continuousProfiling lets an app's profiling.enabled reach its guest
	// (ADR-819, FAAS_PROFILING_ENABLED).
	continuousProfiling bool
	// profileCapturesReleased decides the profile-captures capability for a
	// deployment's account (ADR-20261023115741); nil releases it.
	issueCaptureReleased    func(platformflags.Subject) bool
	profileCapturesReleased func(platformflags.Subject) bool
	// postgresPoolSizingReleased decides the postgres_pool_sizing flag for a
	// deployment's account (ADR-20261104141122); nil releases it to none.
	postgresPoolSizingReleased func(platformflags.Subject) bool
	// upstreamBasesReleased decides the upstream_shared_bases flag for a
	// deployment's account (ADR-20261205152258); nil releases it to none.
	upstreamBasesReleased func(platformflags.Subject) bool
	// sharedImagesReleased decides the shared_sandbox_images flag for an
	// account (ADR-20261225133000); nil releases it to none.
	sharedImagesReleased func(platformflags.Subject) bool
	// sharedImageBuilds serializes this process's work on one shared copy.
	sharedImageBuilds sharedImageBuilds
	// upstreamIndex caches the shared index of upstream base digests.
	upstreamIndex upstreamIndexState
	// upstreamRegistry is the TestUpstreamBaseRegistryEnv override ("" in
	// production).
	upstreamRegistry string
	// hostingSmoke is optional in single-box and offline deployments. When
	// configured, it must pass before the deployment is promoted to live.
	hostingSmoke func(context.Context, state.App, state.Deployment) (apihostingreceipt.SmokeResult, error)
	// hostingSmokeRequired is enabled by the public-beta compute deployment.
	// It keeps the safety invariant in the handler rather than relying only on
	// cmd/imaged wiring: a misconfigured verifier fails the candidate closed.
	hostingSmokeRequired bool
	// hostingVerificationNow permits deterministic recovery/restart tests.
	// Nil uses the process clock; the persisted deadline remains authoritative.
	hostingVerificationNow func() time.Time
	dependencyGateNow      func() time.Time
	agentTests             AgentTestStore
	// githubSourceRefVerifier is queried immediately before a source-ref branch
	// deployment switches traffic. Nil fails closed for branch-backed rows.
	githubSourceRefVerifier GitHubSourceRefVerifier
	// releasePhaseEnabled turns a pinned deployment release command into an
	// internal app task after the immutable rootfs is published and before any
	// serving VM is booted. It is an exact opt-in while app-task dispatch is
	// still dark-launched in schedd.
	releasePhaseEnabled bool
	// releasePaused reports the break-glass release pause (ADR
	// 20261022140000). An approved release held before its release command
	// does not resume while it is on (ADR-20261020085706 amendment 13). Nil
	// is never paused.
	releasePaused func() bool
	// rehearsalCommandsEnabled mirrors apid's FAAS_REHEARSAL_COMMAND_EXECUTION
	// gate for the release commands imaged pins in contained rehearsals.
	rehearsalCommandsEnabled bool
	// deferLegacyParentBases lets the rolling pre-stage skip child bases the
	// serving vmmd cannot materialize; the post-switch imaged stages them.
	deferLegacyParentBases bool
	// releasePrestage marks the release-bound pre-stage one-shot: it always
	// rebuilds a base whose producer has another guest-init. servingSince is
	// when this imaged started; a serving imaged keeps a producer another
	// release published after it (ADR-20261026181418, amendment 2026-10-31).
	releasePrestage bool
	servingSince    time.Time
	// nodeName is the compute_node identity of this imaged process. A
	// snapshot_boot notification is fleet-wide, while the builder's OCI
	// export is local to the node that produced it. Named multi-box daemons
	// therefore handle only notifications addressed to their own node.
	// Empty preserves the legacy single-box behaviour.
	nodeName string
	// devLayerUploads uploads developer layers handed off before their
	// upload (ADR-20261204195146, dev_layer_upload_async_enabled).
	devLayerUploads devLayerUploader
	// jobMaterializationLeaseOverride lets tests exercise lease renewal on a
	// short clock. Production uses the package's conservative default lease.
	jobMaterializationLeaseOverride time.Duration

	// guestInitPath is the absolute path to the static guest-init binary
	// injected as /sbin/init in every per-app ext4 (spec §4.8). Wired from
	// cmd/imaged so tests can point at a temp file.
	guestInitPath string
	// appsRoot is the directory under which per-app layer-{deployment}.ext4
	// files are written. Defaults to FAAS_APPS_ROOT or /var/lib/faas/apps.
	appsRoot string
	// functionRunnerNode22Path is the absolute path to the static
	// guest/runners/node22/faas-runner binary injected into node22 function
	// layers. Empty in tests; cmd/imaged wires this from FAAS_FUNCTION_RUNNER_NODE22.
	functionRunnerNode22Path string
	// functionRunnerPython312Path mirrors functionRunnerNode22Path for the
	// python312 runtime (FAAS_FUNCTION_RUNNER_PYTHON312).
	functionRunnerPython312Path string
	// functionRunnerGo124Path mirrors functionRunnerNode22Path for the
	// go124 runtime (FAAS_FUNCTION_RUNNER_GO124). The runner binary
	// itself is a static Go executable; the customer's compiled handler
	// (also a static Go binary, built by Railpack) lives at /app/handler
	// in the layer and is exec'd per request by the runner.
	functionRunnerGo124Path string
	// functionRunnerGo124AlpinePath mirrors functionRunnerGo124Path for
	// the go124-alpine runtime (FAAS_FUNCTION_RUNNER_GO124_ALPINE). The
	// runner binary at the wired path is the SAME static Go executable
	// as go124 — the only difference is the base image's libc
	// (alpine/musl vs bookworm/glibc). The function layer's argv is
	// identical to go124.
	functionRunnerGo124AlpinePath string
	// functionRunnerNode24Path mirrors functionRunnerNode22Path for the
	// node24 runtime (FAAS_FUNCTION_RUNNER_NODE24). Same `node`
	// interpreter as node22; the underlying version is bound by the OCI
	// base image (images/runner-node24.Dockerfile, PR 2 of Tier 1), not
	// by the runner binary. The handler path is /app/node24.js.
	functionRunnerNode24Path string
	// functionRunnerPython313Path mirrors functionRunnerPython312Path
	// for the python313 runtime (FAAS_FUNCTION_RUNNER_PYTHON313).
	// Handler path stays /app/handler.py (version-neutral on the wire).
	functionRunnerPython313Path string
	// deployBaseRefOverride replaces the per-runtime base ref during
	// aboveBaseLayers. See WithDeployBaseRef — test-only seam.
	deployBaseRefOverride string
	// storage is the artifact backend where per-app ext4 layers,
	// snapshot blobs, base images, and kernel artifacts live (issue
	// #96 / ADR-025 axis 2). Optional; when nil the handler falls back
	// to a per-app LocalStorageBackend rooted at appsRoot so legacy
	// callers keep working without rewiring New(...).
	storage storage.StorageBackend
	// replicator is the optional split-box local-artifact handoff. It is
	// deliberately separate from StorageBackend: a local backend has no
	// cross-host visibility, while an OCI backend already provides it.
	replicator ArtifactReplicator
	// ops holds the per-daemon Prometheus registry (this PR). Wired
	// via WithOpsMetrics; nil = observation no-op (unit tests).
	// Records imaged_op_duration_seconds / imaged_ops_total at the
	// OCI pull sites inside aboveBaseLayers + the legacy
	// PullLayers path, plus imaged_oci_pull_duration_seconds
	// per-pull op{manifest,config,blob,above_base}.
	ops                *wire.OpsMetrics
	handoffMetrics     *buildImageHandoffMetrics
	preparationMetrics *imagePreparationProgressMetrics
	postCaptureMetrics *postCaptureMetrics
	// audit (issue #470 / PR C / ADR-074) is the imaged-side
	// audit-log seam used to emit app.warm_snapshot_stale from the
	// MarkFCSnapshotsStale path. Wired via WithAudit; nil opts
	// out (unit-test parity with cmd/schedd/cmd/apid's audit
	// seam). Subject shape = &app.AccountID for account-scoped
	// audit listing per ADR-074 §3.2.
	audit *audit.Auditor
	// grypeRun is the supply-chain scan runner used at base-stage
	// time to write the Grype scan sidecar (issue #299 / ADR-075
	// PR-2). Wired via WithGrypeRun; nil = default to a subprocess
	// invocation (grype dir:<outImage> -o json) — production default.
	// Tests inject a stub returning canned findings so the sidecar
	// write is hermetic and doesn't require Grype on PATH. Fail-closed
	// at the sidecar-write site (CRITICAL=9999 placeholder) when
	// the runner returns an error or nil findings. The return type
	// is *ScanResult (PR-2 refactor) — the pre-PR-2 map[string]int
	// is the typed struct's SeverityCounts field; the base-ext4
	// sidecar write at base_stage.go::writeScanSidecar reads the
	// counts off the struct to build the legacy sidecar JSON.
	grypeRun func(ctx context.Context, dir string) (*ScanResult, error)
	// baseProvenance checks a platform base digest's SLSA provenance before
	// ensureVerifiedBaseExt4 builds it (ADR-20261029155852); nil checks none.
	baseProvenance *BaseProvenanceVerifier
	// lastDeployScanner is the scanner and database the last per-deploy
	// Grype run used; a redeploy of an unchanged artifact reuses a result
	// only from that same scanner (scan_reuse.go).
	lastDeployScanner scannerMemo
	// lchown sets ownership in platform layer staging trees; nil is
	// os.Lchown. Tests inject one because they run without CAP_CHOWN.
	lchown func(path string, uid, gid int) error

	// runtimeGrypeRun scans the native composed directory without treating a
	// customer file named rootfs.ext4 as a nested image.
	runtimeGrypeRun func(context.Context, string) (*ScanResult, error)
	// scannerIdentityProbe reads the installed scanner and vulnerability
	// database without scanning (ADR-20261028102540). Nil disables scan
	// reuse, so every renewal scans.
	scannerIdentityProbe func(context.Context) (installedScanner, error)
	scannerIdentityCache scannerIdentityCache
	// scannerInstallStamp describes the installed scanner binary and
	// database files; while it is unchanged a probed identity is kept past
	// api.ScannerIdentityCacheTTL. Nil keeps the one-minute cache.
	scannerInstallStamp func() string
	// scannerDBUpdater refreshes the vulnerability database outside any scan.
	scannerDBUpdater func(context.Context) error
	// Active entries live only for a job; restart reconstructs work from durable
	// producer selections and scan leases. Storage/native fences remain authoritative.
	runtimeScanMu     sync.Mutex
	runtimeScanActive map[string]struct{}
	runtimeScanParent string // private portable fixture seam; production uses vmmd staging

	// syftRun is the post-build SBOM generator used to populate
	// build_provenance.sbom_storage_key (issue #299 / ADR-038
	// Phase 3). Wired via WithSyftRun; nil = default to a
	// subprocess invocation (`syft dir:<outDir> -o cyclonedx-json`)
	// — production default. Tests inject a stub returning canned
	// CycloneDX JSON so the storage write is hermetic and doesn't
	// require syft on PATH. Best-effort: a syft error writes no
	// SBOM and leaves sbom_storage_key empty; the build itself
	// still succeeds (the SBOM is observational, not a deployment
	// precondition — schema §4.2).
	syftRun func(ctx context.Context, dir string) ([]byte, error)
	// secretScanRun is the post-build secretscan walker used at the
	// end of buildImageLayer / buildSidecarLayers to detect secrets
	// baked into the assembled image (PR-A, closes the v2 source-tree
	// gap for OCI image bytes — Dockerfile ENV, --build-arg, COPY'd
	// .env files all slip past cmd/apid source-tree scanning but
	// land baked into the image). Wired via WithSecretScanRun; nil
	// = default to a filepath.WalkDir + secretscan.ScanFile walker
	// (mirrors cmd/apid::scanExtractedTreeSecrets). Tests inject a
	// stub returning canned findings so the deploy-fail path is
	// hermetic and doesn't require secretscan.ScanFile to actually
	// match. Loud-fail posture: a finding stamps the audit row via
	// state.Store.UpsertDeploymentSecretFindings and the deploy
	// transitions to state.DeployFailed with errImageSecretDetected.
	// The grype CVE path (runDeployScan above) is best-effort by
	// design (ADR-075 AC #4); the secret path is intentionally NOT
	// — secrets are a security boundary, not metadata.
	secretScanRun func(ctx context.Context, dir, layer string) ([]secretscan.Finding, error)
	// abuseScanRun is the ADR-368 abuse signature scan over the same
	// staged app layer. nil = abusescan.ScanTree. Tests inject a stub.
	abuseScanRun func(ctx context.Context, dir string) ([]abusescan.Finding, abusescan.Stats, error)
	// vmmClient (ADR-053) is the imaged-side gRPC client to vmmd
	// used by the parent-ref staging branch of EnsureBaseExt4. vmmd
	// owns the loopback mount; imaged is not root (User=faas-imaged
	// + NoNewPrivileges=yes per spec §11) and cannot mount on its
	// own. Wired via WithVMMClient at daemon startup. Nil-safe:
	// the legacy "apply all layers" path stays operational without
	// a client wired; only the parent-ref branch fails loud.
	// Interface (not concrete *VMMClient) so tests can inject a
	// fakeVMMClient (defined in vmmclient.go) without dialing.
	vmmClient VMMClientIface
	// nativeSnapshotRoot is vmmd's private tree for native runtime
	// snapshots (ADR 20261022184951 amendment 1). imaged reads it to learn
	// which objects vmmd must remove; "" keeps every delete on the backend.
	nativeSnapshotRoot string
	// runtimeBaseMu serializes on-demand runtime-base staging. Multiple
	// deployments can arrive together after a cold start; without this
	// guard they could concurrently rebuild the same ext4 and race the
	// StorageBackend publication.
	runtimeBaseMu sync.Mutex
	// runtimeReleaseLocks serializes staging of one immutable runtime release
	// input (ADR-736), apart from runtimeBaseMu: a release is staged under a
	// private key and shares nothing with the mutable bases.
	runtimeReleaseLocks runtimeReleaseLocks
	// upstreamBaseMu serializes upstream base staging with upstream base GC
	// (ADR-20261205152258), apart from runtimeBaseMu so a customer's base
	// pull never delays platform runtime-base staging.
	upstreamBaseMu sync.Mutex
	// runtimeBaseStagingEnabled is true only for the production daemon. The
	// in-memory handler constructors used by unit tests intentionally keep
	// the build pipeline hermetic and do not need shared ext4 staging.
	runtimeBaseStagingEnabled bool
	// baseArtifactValidator checks the contents of an ext4 artifact before
	// imaged trusts a digest sidecar or publishes a freshly built base. It is
	// injected so tests remain hermetic; cmd/imaged wires the debugfs-backed
	// production validator.
	baseArtifactValidator func(context.Context, string, []string) error
	// secretboxIdentity (issue #461 / ADR-062) is the host age
	// identity used to TRANSIENTLY unseal per-app private-registry
	// Basic Auth passwords during the pull path. The plaintext
	// password lives only inside one call frame and is GC'd on
	// return — NEVER attached to a Deployment, audit payload, log
	// line, or returned error. Wired via WithSecretboxIdentity at
	// daemon startup from FAAS_HOST_AGE_IDENTITY_PATH (the same
	// path apid loads for MFA unseal). Nil-safe: with no identity
	// wired, the registry credential lookup is skipped and pulls
	// stay anonymous (matches the Free plan / no-credential case).
	secretboxIdentity   *agekey.Identity
	secretboxIdentities []*agekey.Identity
	// registryIdentities, when set, open private-registry passwords in
	// place of the secretbox identities: the build seal-domain identity
	// first, then the fleet and host identities (ADR 20261022111812).
	registryIdentities []*agekey.Identity
	// registryProxy, when set, pulls private images through the control
	// plane's secretd (ADR-20261110210000 slice 3j-2): this node never
	// opens an app's registry password.
	registryProxy *registryproxy.Proxy
	// baseConvergence (ADR-567) tracks the bases this daemon staged so the
	// convergence loop can keep each local copy byte-identical to the
	// shared publication.
	baseConvergence baseConvergenceState
}

// New returns a Handler. The OCI puller is injected so tests can substitute
// an in-process fake; the builder is the same *rootfs.Builder wired through
// cmd/imaged (or a fake for tests). guestInitPath and appsRoot are required:
// guest-init must exist at the path (Builder.Build asserts it), and appsRoot
// must be writable for the production path.
func New(store state.Store, notif Notifier, puller oci.Puller, b LayerBuilder,
	guestInitPath, appsRoot string, log *slog.Logger) *Handler {
	if puller == nil {
		puller = oci.DefaultPuller{}
	}
	return &Handler{
		store: store, notif: notif, oci: puller, builder: b, layerDigests: &publishedLayerDigests{}, verifiedBases: &verifiedBaseFiles{},
		guestInitPath: guestInitPath, appsRoot: appsRoot, log: log, servingSince: time.Now().UTC(),
		runtimeBaseRetries: newRuntimeBaseRetries(), startupBaseRetry: newStartupBaseRetry(),
	}
}

// WithFunctionRunnerNode22 returns the handler with the node22 runner binary
// path set. Wired from cmd/imaged when the function runner has been compiled
// (Makefile target `guest-runners`).
// errTrustedPublishersUnavailable wraps a failure to read an app's trusted
// publishers. It is not a verdict on the image: the deploy fails as a
// transient verify error and the live-image sweep skips the app instead of
// quarantining it.
var errTrustedPublishersUnavailable = errors.New("imaged: trusted publishers unavailable")

// trustedPublishers reads the app's trusted publishers from
// app_trusted_signers on every verify (ADR-058 amendment, hunt #9 H9-51).
// apid writes that table on the control plane while imaged runs on compute
// nodes, so the on-disk mirror this replaced never reached imaged and every
// require_signed deploy failed. A key that does not parse fails the check
// closed rather than being skipped, so a corrupt row cannot silently shrink
// the trust set.
func (h *Handler) trustedPublishers(ctx context.Context, appID string) ([]cosign.TrustedPublisher, error) {
	if h == nil || h.store == nil {
		return nil, fmt.Errorf("%w: no store", errTrustedPublishersUnavailable)
	}
	rows, err := h.store.ListAppTrustedSignersForApp(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errTrustedPublishersUnavailable, err)
	}
	pubs := make([]cosign.TrustedPublisher, 0, len(rows))
	for _, row := range rows {
		key, err := cosign.ParsePublicKeyDER(row.CosignPublicKey)
		if err != nil {
			return nil, fmt.Errorf("%w: signer %q: %w", errTrustedPublishersUnavailable, row.SignerName, err)
		}
		pubs = append(pubs, cosign.TrustedPublisher{Name: row.SignerName, PublicKey: key})
	}
	return pubs, nil
}

// checkImageSignature revalidates against the current stored publisher keys.
// Live revalidation resolves the app's repository-scoped credentials separately
// from the deploy gate, which already holds them for image resolution.
func (h *Handler) checkImageSignature(ctx context.Context, app state.App, ref string) (string, error) {
	publishers, err := h.imageSignaturePublishers(ctx, app)
	if err != nil {
		return "", err
	}
	if len(publishers) == 0 {
		return "", fmt.Errorf("%w: require_signed=true but no trusted publishers configured", cosign.ErrSignatureInvalid)
	}
	r, err := oci.ParseReference(ref)
	if err != nil {
		return "", err
	}
	auth, err := h.resolveRegistryAuth(ctx, app, r.APIHost())
	if err != nil {
		return "", err
	}
	if auth != nil {
		defer func() { auth.Password = "" }()
	}
	proof, err := h.checkImageSignatureProof(ctx, app, ref, auth)
	return proof.PublisherName, err
}

func (h *Handler) checkImageSignatureProof(ctx context.Context, app state.App, ref string, auth *oci.BasicAuth) (cosign.ImageSignatureProof, error) {
	pubs, err := h.imageSignaturePublishers(ctx, app)
	if err != nil {
		return cosign.ImageSignatureProof{}, err
	}
	return cosign.VerifyImageSignatureAttachments(ctx, &ociImageSignaturePuller{oci: h.oci, auth: auth}, ref, pubs)
}

func (h *Handler) imageSignaturePublishers(ctx context.Context, app state.App) ([]cosign.TrustedPublisher, error) {
	return h.trustedPublishers(ctx, app.ID)
}

// verifyImageSignature authenticates the exact resolved source before build
// reads. Only a missing attachment is classified as missing; registry failures
// remain failures. The signed source may be an index whose verified child is
// selected by the resolver (ADR-435).
//
// The caller fails the deployment with the returned error. A missing or
// untrusted signature returns a typed problem, so the deployment carries
// deploy_signature_invalid with a fix instead of deploy_failed and raw cosign
// text; a registry or database blip is retried a few times before it fails a
// deploy that is otherwise fine (deploy-path review P6).
func (h *Handler) verifyImageSignature(ctx context.Context, app state.App, dep state.Deployment, ref, expectedDigest string, auth *oci.BasicAuth) (cosign.ImageSignatureProof, error) {
	var (
		proof cosign.ImageSignatureProof
		err   error
	)
	for attempt := 0; ; attempt++ {
		proof, err = h.checkImageSignatureProof(ctx, app, ref, auth)
		if err == nil || !transientSignatureError(err) || attempt >= len(externalVerifyRetryDelays) || ctx.Err() != nil {
			break
		}
		if h.log != nil {
			h.log.Warn("imaged: image signature verification failed transiently; retrying", "deployment", dep.ID, "attempt", attempt+1, "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(externalVerifyRetryDelays[attempt]):
		}
	}
	if err == nil && proof.SubjectDigest != expectedDigest {
		err = fmt.Errorf("%w: verified subject differs from selected source", cosign.ErrSignatureInvalid)
	}
	if err == nil {
		return proof, nil
	}
	switch {
	case errors.Is(err, cosign.ErrSignatureMissing):
		h.emitSignatureAudit(ctx, "app.signature_missing", app, dep, ref, "")
		return cosign.ImageSignatureProof{}, errors.Join(signatureProblem(app.Slug, ref, false), err)
	case errors.Is(err, cosign.ErrSignatureInvalid):
		h.emitSignatureAudit(ctx, "app.signature_invalid", app, dep, ref, "")
		return cosign.ImageSignatureProof{}, errors.Join(signatureProblem(app.Slug, ref, true), err)
	case errors.Is(err, errTrustedPublishersUnavailable):
		return cosign.ImageSignatureProof{}, fmt.Errorf("signature_verify: trusted publisher list unavailable: %w", err)
	default:
		h.emitSignatureAudit(ctx, "app.signature_invalid", app, dep, ref, "")
		return cosign.ImageSignatureProof{}, fmt.Errorf("signature_verify: registry error: %w", err)
	}
}

// externalVerifyRetryDelays are the waits between attempts when a go-live
// check against an outside service (the image registry, the trusted-publisher
// read, GitHub's branch head) fails for a reason that says nothing about the
// deployment itself.
var externalVerifyRetryDelays = []time.Duration{time.Second, 3 * time.Second, 9 * time.Second}

// transientSignatureError reports a verification failure that says nothing
// about the image: the registry or the trusted-publisher read failed.
func transientSignatureError(err error) bool {
	return !errors.Is(err, cosign.ErrSignatureMissing) && !errors.Is(err, cosign.ErrSignatureInvalid) &&
		!errors.Is(err, context.Canceled)
}

// signatureProblem is the customer-facing refusal of an unsigned or
// untrusted image.
func signatureProblem(slug, ref string, untrusted bool) *api.Problem {
	if untrusted {
		return api.ErrDeploySignatureInvalid("image " + ref + " is signed, but by no trusted publisher of " + slug).
			WithHint("List the app's trusted publishers with `gregale trusted-publishers list --app " + slug + "`, then sign the image with one of their keys or add the publisher that signed it.")
	}
	return api.ErrDeploySignatureInvalid("image " + ref + " has no signature, and " + slug + " requires signed images").
		WithHint("Sign the image digest with a trusted publisher's key (for example `cosign sign --key <key> " + ref + "`) and deploy again; list the publishers with `gregale trusted-publishers list --app " + slug + "`.")
}

// emitSignatureAudit fires the audit row for verify failures. Mirrors
// the audit.emit shape used by apid (data.app_id + data.deployment_id
// + data.ref + data.signer). signer is empty on missing/invalid.
//
// imaged-side audit events travel via pg_notify('audit_event') —
// pkg/audit (apid-side) subscribes and writes the rows. The durable
// outbox is the recovery path when that notification is missed; the
// notification remains the low-latency fast path.
type signatureAuditPayload struct {
	OutboxID     int64  `json:"outbox_id,omitempty"`
	Kind         string `json:"kind"`
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	Ref          string `json:"ref"`
	Signer       string `json:"signer"`
}

type signatureAuditData struct {
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	Ref          string `json:"ref"`
	Signer       string `json:"signer"`
}

func (h *Handler) emitSignatureAudit(ctx context.Context, kind string, app state.App, dep state.Deployment, ref, signer string) {
	h.log.Warn(kind, "app", app.Slug, "deployment", dep.ID, "ref", ref, "signer", signer)
	base := signatureAuditPayload{
		Kind:         kind,
		AppID:        app.ID,
		DeploymentID: dep.ID,
		Ref:          ref,
		Signer:       signer,
	}
	data, err := json.Marshal(signatureAuditData{
		AppID:        app.ID,
		DeploymentID: dep.ID,
		Ref:          ref,
		Signer:       signer,
	})
	if err != nil {
		h.log.Error("imaged: marshal signature audit", "kind", kind, "deployment", dep.ID, "err", err)
		return
	}
	if outbox, ok := h.store.(state.AuditEventOutboxStore); ok {
		dedupeKey := "imaged.signature." + kind + "." + dep.ID
		if dep.ID == "" {
			dedupeKey = "imaged.signature." + kind + "." + app.ID + "." + ref
		}
		// "apid" preserves the existing events.actor attribution: apid
		// remains the audit writer even though imaged owns the observation.
		// The subject is the owning account, which the audit log is
		// queried by (hunt #9 H9-53); the app ID is in data.
		subject := &app.AccountID
		if app.AccountID == "" {
			subject = nil
		}
		outboxID, enqueueErr := outbox.EnqueueAuditEvent(ctx, "apid", kind, subject, data, dedupeKey)
		if enqueueErr == nil {
			base.OutboxID = outboxID
			payload, marshalErr := json.Marshal(base)
			if marshalErr != nil {
				// base only contains scalar fields, so this is a
				// programmer error; the durable row is still safe
				// for the apid replay loop.
				h.log.Error("imaged: marshal signature audit notification", "kind", kind, "deployment", dep.ID, "err", marshalErr)
				return
			}
			if h.notif != nil {
				_ = h.notif.Notify(ctx, "audit_event", string(payload))
			}
			return
		}
		h.log.Warn("imaged: enqueue durable signature audit failed; using notification fallback",
			"kind", kind, "deployment", dep.ID, "err", enqueueErr)
	}
	if h.notif != nil {
		_ = h.notif.Notify(ctx, "audit_event", string(data))
	}
}

func (h *Handler) WithFunctionRunnerNode22(p string) *Handler {
	h.functionRunnerNode22Path = p
	return h
}

// WithProfilingOnDemand enables dormant on-demand profile collectors in new
// deployments (ADR-1155). Existing deployments gain them on their next deploy.
func (h *Handler) WithProfilingOnDemand(enabled bool) *Handler {
	h.profilingOnDemand = enabled
	return h
}

// WithContinuousProfiling lets apps that set profiling.enabled run continuous
// guest collectors in new deployments (ADR-819). Without it imaged turns the
// setting off in the guest manifest, so no profiling code runs in a guest
// unless an installation flag allows it: apid refuses the setting on most
// paths, but deploys from a source ref copy it from gregale.yaml as is.
func (h *Handler) WithContinuousProfiling(enabled bool) *Handler {
	h.continuousProfiling = enabled
	return h
}

// WithPostgresPoolSizingRelease installs the per-account decision of the
// postgres_pool_sizing platform flag (ADR-20261104141122).
func (h *Handler) WithPostgresPoolSizingRelease(released func(platformflags.Subject) bool) *Handler {
	h.postgresPoolSizingReleased = released
	return h
}

// WithProfileCapturesRelease installs the per-account decision of the
// profile-captures capability: a preview released to selected accounts, so
// collectors reach only their deployments (ADR-20261023115741).
func (h *Handler) WithProfileCapturesRelease(released func(platformflags.Subject) bool) *Handler {
	h.profileCapturesReleased = released
	return h
}

// stampProfiling applies the installation's profiling flags to the guest
// manifest. Dormant on-demand collectors are stamped when the account's plan
// includes profiling and on-demand captures are released to the account; the
// control plane enforces both again at capture time. Unreleased accounts'
// runtimes keep no collector preload. The rest of the app's profiling
// settings stay, as pprof_port also serves on-demand captures.
func (h *Handler) stampProfiling(manifest api.AppManifest, app state.App, acct state.Account) api.AppManifest {
	limits, ok := api.LimitsFor(acct.Plan)
	released := h.profileCapturesReleased == nil || h.profileCapturesReleased(platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: app.OrgID})
	// guest-init's profile bridge binds its port before the app starts: an
	// app listening there keeps its port and runs without collectors.
	bridgeFree := manifest.EffectivePort() != api.ProfileBridgePort()
	manifest.ProfilingOnDemand = h.profilingOnDemand && ok && limits.Profiling.Enabled && released && bridgeFree
	if manifest.Profiling != nil && (manifest.Profiling.Enabled && (!h.continuousProfiling || !bridgeFree) || manifest.Profiling.AutomaticCaptures != nil) {
		cfg := *manifest.Profiling
		cfg.Enabled = cfg.Enabled && h.continuousProfiling && bridgeFree
		// Automatic captures are the control plane's decision; the guest
		// manifest stays what guests of every release understand.
		cfg.AutomaticCaptures = nil
		manifest.Profiling = &cfg
	}
	return manifest
}

// WithIssueCaptureRelease installs the per-account decision of the
// issue_auto_capture platform flag (ADR-20261223211542). Without it no guest
// gets the capture hooks.
func (h *Handler) WithIssueCaptureRelease(released func(platformflags.Subject) bool) *Handler {
	h.issueCaptureReleased = released
	return h
}

// stampIssueCapture leaves issue_capture in the guest manifest only when the
// account's plan has Issues and the feature is released to it, so no other
// guest loads a capture hook.
func (h *Handler) stampIssueCapture(manifest api.AppManifest, app state.App, acct state.Account) api.AppManifest {
	subject := platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: app.OrgID}
	if manifest.IssueCapture != api.IssueCaptureAuto || !acct.Plan.IssueLimits().Enabled ||
		h.issueCaptureReleased == nil || !h.issueCaptureReleased(subject) {
		manifest.IssueCapture = ""
	}
	return manifest
}

// WithNodeName pins the handler to a compute node identity for split-box
// event routing. cmd/imaged wires this from FAAS_NODE_NAME, which is also
// the identity used by builderd when it emits snapshot_boot.
func (h *Handler) WithNodeName(name string) *Handler {
	h.nodeName = strings.TrimSpace(name)
	return h
}

// WithHostingSmoke installs the post-readiness public HTTP verifier.
func (h *Handler) WithHostingSmoke(fn func(context.Context, state.App, state.Deployment) (apihostingreceipt.SmokeResult, error)) *Handler {
	h.hostingSmoke = fn
	return h
}

// WithHostingSmokeRequired makes an absent hosting verifier a deployment
// failure. Single-box and offline handlers keep the legacy optional behavior;
// public-beta compute nodes enable this alongside WithHostingSmoke.
func (h *Handler) WithHostingSmokeRequired(required bool) *Handler {
	h.hostingSmokeRequired = required
	return h
}

// WithRehearsalCommandsEnabled lets a contained rehearsal's release command run
// as a pinned contained command (ADR-20261020150000). Disabled, such a
// deployment fails closed with an actionable reason instead of stalling.
func (h *Handler) WithRehearsalCommandsEnabled(enabled bool) *Handler {
	h.rehearsalCommandsEnabled = enabled
	return h
}

// WithReleasePhaseEnabled enables the ADR-230 pre-boot release gate. Operators
// must enable FAAS_APP_TASK_DISPATCH on schedd at the same time; keeping this
// opt-in prevents a partially rolled-out fleet from queueing tasks forever.
func (h *Handler) WithReleasePhaseEnabled(enabled bool) *Handler {
	h.releasePhaseEnabled = enabled
	return h
}

// WithReleasePause follows the break-glass release pause (ADR
// 20261022140000) for releases resuming after approval.
func (h *Handler) WithReleasePause(paused func() bool) *Handler {
	h.releasePaused = paused
	return h
}

func (h *Handler) releasePauseOn() bool {
	return h.releasePaused != nil && h.releasePaused()
}

// WithLegacyParentDeferral is for the rolling pre-stage only. A child base
// whose parent the serving (previous-release) vmmd cannot materialize is left
// for the serving imaged, which stages it against the new vmmd before ready.
func (h *Handler) WithLegacyParentDeferral(enabled bool) *Handler {
	h.deferLegacyParentBases = enabled
	return h
}

// WithReleasePrestage marks the release-bound pre-stage one-shot, which
// stages every base with its own release's guest-init.
func (h *Handler) WithReleasePrestage(enabled bool) *Handler {
	h.releasePrestage = enabled
	return h
}

// WithFunctionRunnerPython312 mirrors WithFunctionRunnerNode22 for python312.
func (h *Handler) WithFunctionRunnerPython312(p string) *Handler {
	h.functionRunnerPython312Path = p
	return h
}

// WithFunctionRunnerGo124 mirrors WithFunctionRunnerNode22 for go124.
// The runner binary at the wired path is the static Go executable built
// from guest/runners/go124; cmd/imaged passes the path through
// FAAS_FUNCTION_RUNNER_GO124. Empty in unit tests.
func (h *Handler) WithFunctionRunnerGo124(p string) *Handler {
	h.functionRunnerGo124Path = p
	return h
}

// WithFunctionRunnerGo124Alpine mirrors WithFunctionRunnerGo124 for the
// go124-alpine runtime. The runner binary is identical; only the base
// image's libc differs. Wired from cmd/imaged via
// FAAS_FUNCTION_RUNNER_GO124_ALPINE.
func (h *Handler) WithFunctionRunnerGo124Alpine(p string) *Handler {
	h.functionRunnerGo124AlpinePath = p
	return h
}

// WithFunctionRunnerNode24 mirrors WithFunctionRunnerNode22 for the
// node24 runtime. Wired from cmd/imaged via FAAS_FUNCTION_RUNNER_NODE24.
// The runner binary is built from guest/runners/node24 and is identical
// in shape to the node22 shim; only --runtime and --handler defaults
// differ (TestNode24RunnerHandlerDefault pins the /app/node24.js path).
func (h *Handler) WithFunctionRunnerNode24(p string) *Handler {
	h.functionRunnerNode24Path = p
	return h
}

// WithFunctionRunnerPython313 mirrors WithFunctionRunnerPython312 for
// the python313 runtime. Wired from cmd/imaged via
// FAAS_FUNCTION_RUNNER_PYTHON313. Handler path stays /app/handler.py
// (TestPython313RunnerHandlerDefault pins it).
func (h *Handler) WithFunctionRunnerPython313(p string) *Handler {
	h.functionRunnerPython313Path = p
	return h
}

// deployBaseRefOverride, when set, replaces the ghcr.io base ref used by
// aboveBaseLayers at deploy time. Only the test harness sets this (it
// redirects the base manifest fetch to the local FakeRegistry); production
// leaves it empty and the runtime→base mapping in pkg/imaged/base.go is
// authoritative. M6 closed the door on per-runtime override because the
// spec's base economics are a fleet-wide contract — overriding per-deploy
// would silently fork drive0 across tenants.
func (h *Handler) WithDeployBaseRef(ref string) *Handler {
	h.deployBaseRefOverride = ref
	return h
}

// WithStorage wires the artifact backend the handler publishes per-app
// layers and base images to. Issue #96 / ADR-025 axis 2 — replaces the
// direct appsRoot/<slug>/<depID>.ext4 write path in imaged with a
// StorageBackend.Put under key "apps/<slug>/<depID>.ext4". Production
// wiring lives in cmd/imaged (PrefixRouter composing apps- and fc-roots);
// tests build a per-test LocalStorageBackend so assertions on the
// published key stay hermetic. Calling WithStorage(nil) clears the
// override and falls back to the appsRoot-derived default.
func (h *Handler) WithStorage(s storage.StorageBackend) *Handler {
	h.storage = s
	return h
}

// WithRuntimeBaseStaging enables the production on-demand runtime-base
// staging hook. It is separate from WithStorage so tests that use a local
// backend do not unexpectedly invoke mkfs or registry pulls.
func (h *Handler) WithRuntimeBaseStaging() *Handler {
	h.runtimeBaseStagingEnabled = true
	return h
}

// WithBaseArtifactValidator installs the production base-rootfs contract
// check. A nil validator preserves the lightweight unit-test path.
func (h *Handler) WithBaseArtifactValidator(fn func(context.Context, string, []string) error) *Handler {
	h.baseArtifactValidator = fn
	return h
}

// WithValidatorArtifactCheck installs immutable validator-artifact readiness
// before a deployment is published live.
func (h *Handler) WithValidatorArtifactCheck(check func(context.Context, string, string) error) *Handler {
	h.validatorArtifactCheck = check
	return h
}

// WithArtifactReplicator installs the optional split-box local artifact
// handoff. The hook is called only after the layer and its signature have
// both been written, and before the scheduler notification is sent.
func (h *Handler) WithArtifactReplicator(r ArtifactReplicator) *Handler {
	h.replicator = r
	return h
}

func (h *Handler) replicateLayer(ctx context.Context, layerKey string) error {
	if h.replicator == nil {
		return nil
	}
	if layerKey == "" {
		return errors.New("imaged: artifact replication: empty layer key")
	}
	if err := h.replicator.Replicate(ctx, layerKey); err != nil {
		return fmt.Errorf("imaged: replicate layer %q: %w", layerKey, err)
	}
	return nil
}

// WithOpsMetrics attaches the daemon-wide Prometheus registry. The
// OCI-pull observer reads from it inside aboveBaseLayers +
// PullLayers. Nil-safe (Observe* is no-op on a nil receiver).
// Mirrors pkg/builderd/builderd.go's WithOpsMetrics (PR #124,
// ADR-030) and cmd/apid/server.go's WithOpsMetrics (this PR).
// Wire before Loop.Run; one handler owns handoff diagnostics per registry.
func (h *Handler) WithOpsMetrics(ops *wire.OpsMetrics) *Handler {
	if h.ops == ops {
		return h
	}
	if h.handoffMetrics != nil && h.ops != nil && h.ops.Registry() != nil {
		h.ops.Registry().Unregister(h.handoffMetrics)
	}
	if h.preparationMetrics != nil && h.ops != nil && h.ops.Registry() != nil {
		h.ops.Registry().Unregister(h.preparationMetrics)
	}
	if h.postCaptureMetrics != nil && h.ops != nil && h.ops.Registry() != nil {
		h.ops.Registry().Unregister(h.postCaptureMetrics)
	}
	if h.layerReuseMetric != nil && h.ops != nil && h.ops.Registry() != nil {
		h.ops.Registry().Unregister(h.layerReuseMetric)
	}
	h.ops = ops
	h.handoffMetrics = nil
	h.preparationMetrics = nil
	h.postCaptureMetrics = nil
	h.layerReuseMetric = nil
	if ops != nil && ops.Registry() != nil {
		h.handoffMetrics = newBuildImageHandoffMetrics(ops.Registry())
		h.preparationMetrics = newImagePreparationProgressMetrics(ops.Registry())
		h.postCaptureMetrics = newPostCaptureMetrics(ops.Registry())
		h.layerReuseMetric = newLayerReuseMetric(ops.Registry())
	}
	return h
}

// WithAudit (issue #470 / PR C / ADR-074) attaches the daemon-
// wide audit seam. cmd/imaged wires the same audit.New(store,
// log, ops, "imaged") instance Loop uses. nil opts out (no row
// written; pre-PR-C fixtures keep their existing behaviour).
// Currently emits app.warm_snapshot_stale from
// MarkFCSnapshotsStale.
func (h *Handler) WithAudit(a *audit.Auditor) *Handler {
	h.audit = a
	return h
}

// WithGrypeRun replaces the default Grype subprocess invocation
// (issue #299 / ADR-075 PR-2). Default is nil, which falls back
// to the production runner that shells out to `grype dir:<dir>
// -o json` and parses the typed ScanResult. Tests inject a stub
// returning canned findings so the sidecar write is hermetic.
// Mirrors the `LayerBuilder` interface injection pattern — same
// Handler-Builder seam, same With* fluent setter shape.
func (h *Handler) WithGrypeRun(fn func(ctx context.Context, dir string) (*ScanResult, error)) *Handler {
	h.grypeRun = fn
	return h
}

// WithBaseProvenance wires the platform base provenance check
// (ADR-20261029155852).
func (h *Handler) WithBaseProvenance(v *BaseProvenanceVerifier) *Handler {
	h.baseProvenance = v
	return h
}

// WithSyftRun injects the post-build SBOM generator (issue #299 /
// ADR-038 Phase 3). Mirrors WithGrypeRun's fluent setter shape.
// Tests wire a stub returning canned CycloneDX bytes; production
// leaves the field nil so the default subprocess runner in
// pkg/imaged/sbom.go fires.
func (h *Handler) WithSyftRun(fn func(ctx context.Context, dir string) ([]byte, error)) *Handler {
	h.syftRun = fn
	return h
}

// WithSecretScanRun injects the post-build secretscan walker
// (PR-A, imaged-layer secret scan). Mirrors WithGrypeRun's
// fluent setter shape. Tests wire a stub returning canned
// secretscan.Finding slices so the deploy-fail path is hermetic.
// Production leaves the field nil so the default walker in
// pkg/imaged/secretscan.go::runDeployLayerSecretScan fires —
// which uses the same pkg/secretscan.IsTextFile + ScanFile
// engine as the cmd/apid source-tree path so the two paths
// agree on patterns, providers, and severities.
//
// The "layer" argument on the callback is the per-walk source
// label ("app" | "sidecar-<slug>") that gets stamped onto every
// finding in the audit row — the API surface needs the label
// to know whether a finding is in the main image or in a
// sidecar (different blast radius).
func (h *Handler) WithSecretScanRun(fn func(ctx context.Context, dir, layer string) ([]secretscan.Finding, error)) *Handler {
	h.secretScanRun = fn
	return h
}

// WithAbuseScanRun injects the ADR-368 abuse signature scanner.
func (h *Handler) WithAbuseScanRun(fn func(ctx context.Context, dir string) ([]abusescan.Finding, abusescan.Stats, error)) *Handler {
	h.abuseScanRun = fn
	return h
}

func (h *Handler) runAbuseScan(ctx context.Context, dir string) ([]abusescan.Finding, abusescan.Stats, error) {
	if h.abuseScanRun != nil {
		return h.abuseScanRun(ctx, dir)
	}
	return abusescan.ScanTree(ctx, dir)
}

// runSecretScan dispatches to the wired secretScanRun callback
// when present, else falls back to the package-level default
// walker. Mirrors runGrype above (handler.go:579-584). The
// "layer" argument is the per-walk source label forwarded into
// the runner so the audit row can attribute findings to the
// right image segment.
func (h *Handler) runSecretScan(ctx context.Context, dir, layer string) ([]secretscan.Finding, error) {
	if h.secretScanRun != nil {
		return h.secretScanRun(ctx, dir, layer)
	}
	return runDeployLayerSecretScan(ctx, dir, layer)
}

// WithVMMClient wires the vmmd gRPC client used by the
// ADR-053 parent-ref staging branch of EnsureBaseExt4. The
// client is nil-safe: the legacy "apply all layers" path
// (RuntimeGo124, RuntimeGo124Alpine, RuntimeDebianParent
// itself, builder-base) stays operational without a client
// wired; only the parent-ref branch (RuntimeNode22/24 +
// RuntimePython312/313) fails loud when the client is nil
// and the parent ext4 isn't staged.
//
// Production cmd/imaged constructs the client against
// FAAS_VMM_SOCK (default unix:///run/faas/vmmd.sock,
// ADR-015) and calls this once at startup. The client is
// reused across staging cycles; cmd/imaged also calls
// h.vmmClient.Close() on SIGTERM so the dial doesn't leak.
func (h *Handler) WithVMMClient(c VMMClientIface) *Handler {
	h.vmmClient = c
	return h
}

// WithSecretboxIdentity wires the host age identity used to
// unseal per-app private-registry Basic Auth passwords in the
// pull path (issue #461 / ADR-062). Mirrors the apid
// FAAS_HOST_AGE_IDENTITY_PATH loading — same file, same key,
// same in-process lifetime.
//
// The identity is the SAME *agekey.Identity vmmd uses for
// seal/unseal across the box. imaged does NOT load the
// recipient; that's apid-only. The identity is required only
// when an app has a private-registry credential stored; nil =
// anonymous pulls for every app (matches Free plan + no-cred
// Hobby paths). Unit tests pass nil — the registry credential
// path is exercised by a separate hermetic test file
// (handler_auth_test.go).
func (h *Handler) WithSecretboxIdentity(ident *agekey.Identity) *Handler {
	h.secretboxIdentity = ident
	if ident != nil {
		h.secretboxIdentities = []*agekey.Identity{ident}
	}
	return h
}

// WithRegistryIdentities sets the identities that open private-registry
// passwords. Crash captures keep the secretbox identities.
func (h *Handler) WithRegistryIdentities(identities []*agekey.Identity) *Handler {
	h.registryIdentities = identities
	return h
}

// WithRegistryProxy pulls apps' private images through secretd instead of
// opening their registry passwords here (ADR-20261110210000 slice 3j-2).
func (h *Handler) WithRegistryProxy(p *registryproxy.Proxy) *Handler {
	h.registryProxy = p
	return h
}

// registryCredentialIdentities returns the identities that open a
// private-registry password; nil leaves pulls anonymous.
func (h *Handler) registryCredentialIdentities() []*agekey.Identity {
	switch {
	case len(h.registryIdentities) > 0:
		return h.registryIdentities
	case len(h.secretboxIdentities) > 0:
		return h.secretboxIdentities
	case h.secretboxIdentity != nil:
		return []*agekey.Identity{h.secretboxIdentity}
	}
	return nil
}

// WithSecretboxIdentities wires the fleet-first identity set while retaining
// host identities for legacy ciphertext migration.
func (h *Handler) WithSecretboxIdentities(identities []*agekey.Identity) *Handler {
	h.secretboxIdentities = identities
	if len(identities) > 0 {
		h.secretboxIdentity = identities[0]
	}
	return h
}

// CloseVMMClient closes the vmmd gRPC client wired at startup.
// Exposed (rather than a method on VMMClient only) so cmd/imaged
// can call h.CloseVMMClient() on SIGTERM without exposing the
// unexported vmmClient field. Idempotent on a nil receiver.
func (h *Handler) CloseVMMClient() error {
	if h == nil || h.vmmClient == nil {
		return nil
	}
	return h.vmmClient.Close()
}

// runGrype dispatches to the injected grypeRun or falls back to
// the default subprocess runner (issue #299 / ADR-075 PR-2).
// The default shells out to `grype dir:<dir> -o json` and parses
// the matches[].vulnerability.severity counts into a typed
// ScanResult. Errors and nil results are surfaced to the caller
// (the sidecar-write site fail-closed with a CRITICAL=9999
// placeholder). Production wires the default; tests wire a stub
// via WithGrypeRun.
func (h *Handler) runGrype(ctx context.Context, dir string) (*ScanResult, error) {
	var (
		result *ScanResult
		err    error
	)
	if h.grypeRun != nil {
		result, err = h.grypeRun(ctx, dir)
	} else {
		result, err = defaultGrypeRun(ctx, dir)
	}
	if err == nil && result != nil {
		// A real scan may have updated the database; reuse decisions must not
		// compare against an identity read before it.
		h.scannerIdentityCache.observe(result.ScannerVersion, result.ScannerDBVersion, result.ScannerDBBuiltAt, time.Now())
	}
	return result, err
}

// runDeployScan runs the per-deploy grype scan and stamps the
// result on the deployment row (issue #464 / ADR-075 / PR-3).
// The scan reads the per-app layer ext4 (appsRoot/<slug>/<depID>.ext4)
// and writes scan_result + scan_status + scanned_at via
// state.Store.UpsertDeploymentScanResult. The method is
// best-effort for off/warn apps. For security_policy=enforce,
// every scan uncertainty and every high/critical/unknown result is
// returned to the caller so the deployment fails before snapshotting.
//
// Runs synchronously in the deploy-complete path (post
// SetDeploymentRootfs, pre snapshotting transition). Grype's
// ~1-3s per-layer cost is acceptable here because the build
// path already spends seconds-to-minutes in
// aboveBaseLayers + the snapshot prime; the scan is one more
// step in a pipeline that's already gated by build cold-boot.
//
// On a retry-exhausted grype failure, status='failed' is stamped
// with the error in scan_result's Error field. Off/warn deployments
// continue; enforce deployments are marked failed by the caller.
//
// stageScanExt4 resolves the scan-source ext4 for the per-deploy
// grype scan. The grype subprocess takes `grype dir:<path>` where
// `<path>` may be a file or directory (it accepts both); the
// helper returns a path + cleanup func that the caller defers.
//
// Routing (ADR-054 acceptance closure, Tier 1 Phase 3):
//
//   - LocalStorageBackend: return the canonical appsRoot path
//     unchanged. Single-box behaviour preserved 1:1; the bytes
//     are read off `/var/lib/faas/apps/<slug>/<depID>.ext4`.
//   - Anything else (PrefixRouter, OCI registry, etc.): stage the
//     blob to a tempdir under h.appsRoot (or os.TempDir() if the
//     appsRoot isn't writable) and return that path. The caller
//     MUST defer the returned cleanup func to remove the staged
//     file. The LocalCacheBackend wrapper on top of the OCI
//     registry gives the second + third scan of the same layer
//     a free cache hit — staging is not a re-fetch.
//
// Returns ("", noop, err) on a path-traversal slug (the
// appsRootPath guard rejects bad slugs) or a Get error from the
// backend. The grype runner is NOT called in that case; the
// caller stamps scan_status='failed' with the error string.
func (h *Handler) stageScanExt4(ctx context.Context, be storage.StorageBackend, app state.App, dep state.Deployment) (string, func(), error) {
	layerSlug, layerID := scanLayer(app.Slug, dep)
	// Local backend short-circuit. The legacy appsRootPath stays
	// because SetDeploymentRootfs (handler.go:1334+1380+1697)
	// stamps it onto the deployment row as a diagnostic column.
	if _, isLocal := be.(*storage.LocalStorageBackend); isLocal {
		p := h.appsRootPath(layerSlug, layerID)
		if p == "" {
			return "", func() {}, errors.New("slug/path-traversal guard rejected")
		}
		return p, func() {}, nil
	}

	// Remote backend (OCI registry, hybrid router, …). Stage
	// the ext4 bytes to a local tempdir so grype dir:<path> can
	// scan a filesystem path regardless of where the canonical
	// bytes live.
	appsKey := storagekey.AppLayer(layerSlug, layerID)
	rc, err := be.Get(ctx, appsKey)
	if err != nil {
		return "", func() {}, fmt.Errorf("imaged: scan stage backend.Get(%q): %w", appsKey, err)
	}
	defer func() { _ = rc.Close() }()

	// MkdirTemp roots under h.appsRoot (the daemon's writable
	// scratch area) when possible; falls back to os.TempDir()
	// if the appsRoot doesn't exist or isn't writable. The
	// tempdir itself becomes the grype source — grype
	// dir:<tempdir> walks all files under it, of which there
	// is exactly one (the staged ext4).
	stageRoot := h.appsRoot
	if stageRoot == "" {
		stageRoot = os.TempDir()
	}
	stageDir, mkErr := os.MkdirTemp(stageRoot, "imaged-scan-")
	if mkErr != nil {
		// appsRoot wasn't writable; fall back to os.TempDir()
		// to avoid taking the scan path down with the daemon.
		stageDir, mkErr = os.MkdirTemp(os.TempDir(), "imaged-scan-")
		if mkErr != nil {
			return "", func() {}, fmt.Errorf("imaged: scan stage MkdirTemp: %w", mkErr)
		}
	}
	stagedPath := filepath.Join(stageDir, "rootfs.ext4")
	out, openErr := os.OpenFile(stagedPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if openErr != nil {
		_ = os.RemoveAll(stageDir)
		return "", func() {}, fmt.Errorf("imaged: scan stage OpenFile(%q): %w", stagedPath, openErr)
	}
	if _, copyErr := io.Copy(out, rc); copyErr != nil {
		_ = out.Close()
		_ = os.RemoveAll(stageDir)
		return "", func() {}, fmt.Errorf("imaged: scan stage io.Copy: %w", copyErr)
	}
	if syncErr := out.Sync(); syncErr != nil {
		_ = out.Close()
		_ = os.RemoveAll(stageDir)
		return "", func() {}, fmt.Errorf("imaged: scan stage Sync: %w", syncErr)
	}
	if closeErr := out.Close(); closeErr != nil {
		_ = os.RemoveAll(stageDir)
		return "", func() {}, fmt.Errorf("imaged: scan stage Close: %w", closeErr)
	}
	cleanup := func() { _ = os.RemoveAll(stageDir) }
	return stageDir, cleanup, nil
}

// scanLayer names the layer that holds this deployment's rootfs: the slug and
// deployment ID in its rootfs_key, as wakes read it. A promoted deployment
// reuses its source's artifact (rootfs_key apps/<slug>/<source-id>.ext4);
// keying the scan by the new ID read a missing object, so every promotion
// skipped its scan (hunt #10). The key also keeps the slug the app had when
// the layer was written: a rename moves no objects, so rebuilding the key from
// the current slug failed every scan of a deployment built before the rename,
// and the live rescan parked enforce apps (bug hunt 2026-10-28 B31). Anything
// other than a well-formed apps/ key falls back to the current slug and the
// deployment's ID.
func scanLayer(slug string, dep state.Deployment) (string, string) {
	if rest, ok := strings.CutPrefix(dep.RootfsKey, "apps/"); ok {
		if keySlug, file, ok := strings.Cut(rest, "/"); ok && isSlugSafe(keySlug) && strings.HasSuffix(file, ".ext4") {
			if id := strings.TrimSuffix(file, ".ext4"); isDeploymentIDSafe(id) {
				return keySlug, id
			}
		}
	}
	return slug, dep.ID
}

// liveRescanKey marks a scan that re-checks a live deployment's evidence
// rather than admitting a new deployment.
type liveRescanKey struct{}

// stampScanFailure records a scan that could not run. A live rescan of a
// deployment with complete evidence leaves that evidence in place: the failed
// stamp replaced it, and the evidence lease then parked the enforce app
// within a minute although its image and findings had not changed (bug hunt
// 2026-10-28 H84). New deployments still record the failure.
func (h *Handler) stampScanFailure(ctx context.Context, dep state.Deployment, result []byte) {
	if ctx.Value(liveRescanKey{}) != nil && dep.ScanStatus == "complete" {
		return
	}
	if err := h.store.UpsertDeploymentScanResult(ctx, dep.ID, result, "failed"); err != nil {
		h.log.Warn("imaged: stamp scan_status=failed", "deployment", dep.ID, "err", err)
	}
}

// Marshal contract: *ScanResult + Error field are plain Go
// types (ints, string) so json.Marshal can't fail at runtime.
// A future field that breaks this invariant (e.g. a chan)
// surfaces as an immediate panic in tests.
//
// Scan source: ADR-054 acceptance closure (Tier 1 Phase 3)
// routes the scan through the wired StorageBackend. Under
// `FAAS_STORAGE_BACKEND=oci`, the layer ext4 lives in the
// registry, not on local disk — the helper `stageScanExt4`
// materializes the bytes to a tempdir so the grype subprocess
// has a filesystem path to scan. The legacy appsRootPath is
// preserved as the SetDeploymentRootfs DB column, untouched.
func (h *Handler) runDeployScan(ctx context.Context, app state.App, dep state.Deployment) error {
	if handled, err := h.routeProducedDeploymentScan(ctx, app, dep); handled {
		return err
	}
	if h.store == nil || h.log == nil {
		// Defensive: tests that build a Handler without wiring
		// store/log skip the scan entirely (no row to write, no
		// log channel). Production wires both at line 87+195
		// of cmd/imaged/main.go, so the nil branches are
		// unreachable in prod.
		return verifiedScanFailure(app.SecurityPolicy, "scan handler is not wired")
	}
	start := time.Now()
	ctx, timing := withScanTiming(ctx)
	be, err := h.storageFor()
	if err != nil {
		// storageFor only errors when h.appsRoot is empty /
		// contains NUL bytes and no WithStorage was wired. The
		// defensive branch is unreachable in production (the
		// daemon wires WithStorage at cmd/imaged/main.go:239).
		h.log.Warn("imaged: per-deploy scan skipped, storageFor",
			"deployment", dep.ID, "app", app.Slug, "err", err)
		failedResult := &ScanResult{ImageDigest: dep.ImageDigest, Error: "storageFor: " + err.Error()}
		b, mErr := json.Marshal(failedResult)
		if mErr != nil {
			return verifiedScanFailure(app.SecurityPolicy, "marshal failed scan result: "+mErr.Error())
		}
		h.stampScanFailure(ctx, dep, b)
		h.ops.ObserveDeployScanDuration(app.Slug, "skipped", time.Since(start))
		h.ops.ObserveDeployScanTotal(app.Slug, "skipped")
		return verifiedScanFailure(app.SecurityPolicy, "scan staging failed: "+err.Error())
	}
	scanDir, cleanup, err := h.stageScanExt4(ctx, be, app, dep)
	if err != nil {
		// Defensive: path-traversal guard, Get error, or
		// MkdirTemp failure. Stamp scan_status='failed' with
		// the reason so the dashboard renders the failure
		// distinctly from a grype runner error (AC #4 of
		// ADR-075: don't block the deploy).
		h.log.Warn("imaged: per-deploy scan skipped, stage",
			"deployment", dep.ID, "app", app.Slug, "err", err)
		failedResult := &ScanResult{ImageDigest: dep.ImageDigest, Error: err.Error()}
		b, mErr := json.Marshal(failedResult)
		if mErr != nil {
			return verifiedScanFailure(app.SecurityPolicy, "marshal failed scan result: "+mErr.Error())
		}
		h.stampScanFailure(ctx, dep, b)
		h.ops.ObserveDeployScanDuration(app.Slug, "skipped", time.Since(start))
		h.ops.ObserveDeployScanTotal(app.Slug, "skipped")
		return verifiedScanFailure(app.SecurityPolicy, "scan staging failed: "+err.Error())
	}
	defer cleanup()
	markScanPhase(ctx, "stage")
	// Grype runs while the artifact is hashed rather than after it: each took
	// about 7 s on production and the deploy waited for both in turn
	// (deploy-path review P15). The hash still decides reuse, which cancels
	// the scan; the stop runs before cleanup removes the staged artifact.
	scan := h.startDeployGrype(ctx, scanDir)
	defer scan.stop()
	artifactDigest, artifactErr := h.scanArtifactDigest(be, storagekey.AppLayer(scanLayer(app.Slug, dep)), scanDir)
	markScanPhase(ctx, "digest")
	if artifactErr != nil {
		h.log.Warn("imaged: hash scan artifact", "deployment", dep.ID, "app", app.Slug, "err", artifactErr)
		if app.SecurityPolicy == api.AppSecurityPolicyEnforce {
			return verifiedScanFailure(app.SecurityPolicy, "hash scan artifact failed: "+artifactErr.Error())
		}
	}
	var result *ScanResult
	if artifactErr == nil {
		result = h.reusableDeployScan(ctx, app, dep, artifactDigest)
	}
	if result != nil {
		scan.stop()
		markScanPhase(ctx, "reuse")
	} else {
		result, err = scan.wait()
		h.lastDeployScanner.record(result, err, time.Now())
		markScanPhase(ctx, "scan_wait")
	}
	if err != nil {
		// Fail the scan, not the deploy. Log the grype error
		// so the operator sees the underlying cause.
		h.log.Warn("imaged: per-deploy grype scan failed",
			"deployment", dep.ID, "app", app.Slug, "err", err)
		failedResult := &ScanResult{ImageDigest: dep.ImageDigest, ArtifactDigest: artifactDigest, Error: err.Error()}
		b, mErr := json.Marshal(failedResult)
		if mErr != nil {
			h.log.Warn("imaged: marshal failed scan result",
				"deployment", dep.ID, "err", mErr)
			return verifiedScanFailure(app.SecurityPolicy, "marshal failed scan result: "+mErr.Error())
		}
		h.stampScanFailure(ctx, dep, b)
		// ADR-075: surface the failure as a metric increment so
		// the §12 dashboard panel can render a 5-min red rate.
		// Duration histogram is observed on the failed branch too
		// — the 5-min SLA bucket catches stuck scans even when
		// the grype runner returns quickly.
		h.ops.ObserveDeployScanDuration(app.Slug, "failed", time.Since(start))
		h.ops.ObserveDeployScanTotal(app.Slug, "failed")
		return verifiedScanFailure(app.SecurityPolicy, "grype scan failed: "+err.Error())
	}
	if result == nil {
		return verifiedScanFailure(app.SecurityPolicy, "grype returned an empty scan result")
	}
	if app.SecurityPolicy == api.AppSecurityPolicyEnforce {
		artifactDigestAfter, hashErr := digestScanArtifact(scanDir)
		if hashErr != nil {
			return verifiedScanFailure(app.SecurityPolicy, "re-hash scan artifact failed: "+hashErr.Error())
		}
		if artifactDigest != artifactDigestAfter {
			return verifiedScanFailure(app.SecurityPolicy, "scan artifact changed while scanning")
		}
	}
	// The deployment reference is the identity carried through the existing
	// scan API. Persist it in the evidence payload so enforce mode can reject
	// stale or cross-deployment results instead of trusting severity counts.
	result.ImageDigest = dep.ImageDigest
	result.ArtifactDigest = artifactDigest
	if result.ReusedFrom == "" {
		// A reused result keeps the time its scan ran.
		result.ScannedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	b, mErr := json.Marshal(result)
	if mErr != nil {
		h.log.Warn("imaged: marshal scan result",
			"deployment", dep.ID, "err", mErr)
		return verifiedScanFailure(app.SecurityPolicy, "marshal scan result failed: "+mErr.Error())
	}
	if err := h.store.UpsertDeploymentScanResult(ctx, dep.ID, b, "complete"); err != nil {
		h.log.Warn("imaged: stamp scan_status=complete",
			"deployment", dep.ID, "err", err)
		return verifiedScanFailure(app.SecurityPolicy, "persist complete scan failed: "+err.Error())
	}
	// ADR-075: stamped-clean. Record wall-clock duration +
	// per-severity counts so the §12 dashboard panel can graph
	// the fleet-deploy scan latency over a 5-min window.
	h.ops.ObserveDeployScanDuration(app.Slug, "complete", time.Since(start))
	h.ops.ObserveDeployScanTotal(app.Slug, "complete")
	for sev, n := range map[string]int{
		"CRITICAL": result.SeverityCounts.Critical,
		"HIGH":     result.SeverityCounts.High,
		"MEDIUM":   result.SeverityCounts.Medium,
		"LOW":      result.SeverityCounts.Low,
		"UNKNOWN":  result.SeverityCounts.Unknown,
	} {
		h.ops.ObserveDeployScanVulns(app.Slug, sev, n)
	}
	markScanPhase(ctx, "record")
	h.log.Info("imaged: per-deploy scan stamped", append([]any{
		"deployment", dep.ID, "app", app.Slug,
		"critical", result.SeverityCounts.Critical, "high", result.SeverityCounts.High,
		"medium", result.SeverityCounts.Medium, "low", result.SeverityCounts.Low, "unknown", result.SeverityCounts.Unknown,
		"reused_from", result.ReusedFrom, "deferred", deferredScan(ctx),
	}, append(timing.attrs(), scan.phaseAttrs()...)...)...)
	return checkVerifiedScanGate(app.SecurityPolicy, dep, "complete", result)
}

// errImageSecretDetected is the typed sentinel runDeployLayerSecretScan
// returns to markDeployFailed on a finding. Mirrors the
// errStatefulViolation style in pkg/imaged/base.go (G13 closure) —
// markDeployFailed lifts the sentinel to the wire-stable code
// "image_secret_detected" via the error_code column. ADR-075 ships
// the same pattern for grype-side failures; this is the secret-side
// analog. Free-text column (migration 00021), no schema widening
// required.
var errImageSecretDetected = errors.New("imaged: secret-shaped values detected in image layer")

// errImageAbuseDetected fails a deploy whose image carries abuse tooling
// matched by a blocking ADR-368 rule (miners, mass scanners, flood tools, phishing kits).
var errImageAbuseDetected = errors.New("imaged: abuse tooling detected in image")

// handleAbuseFindings records ADR-368 abuse scan findings and fails the
// deploy when any of them blocks. Every finding is audited and counted;
// flag-only findings leave the deploy running for operator review.
func (h *Handler) handleAbuseFindings(ctx context.Context, app state.App, dep state.Deployment, findings []abusescan.Finding) error {
	if len(findings) == 0 {
		return nil
	}
	blocking := abusescan.Blocking(findings)
	if h.ops != nil {
		for _, f := range findings {
			h.ops.AbuseScanFinding(string(f.Category), string(f.Action)).Inc()
		}
	}
	if payload, err := json.Marshal(map[string]any{
		"app": app.ID, "account": app.AccountID, "deployment": dep.ID, "image_digest": dep.ImageDigest,
		"blocking": blocking, "findings": findings,
	}); err == nil {
		subject := dep.ID
		if auditErr := h.store.AppendEvent(ctx, "imaged", "deployment.abuse_scan", &subject, payload); auditErr != nil {
			h.log.Warn("imaged: abuse scan audit write failed", "deployment", dep.ID, "err", auditErr)
		}
	}
	h.log.Warn("imaged: abuse scan findings", "deployment", dep.ID, "app", app.Slug, "account", app.AccountID,
		"blocking", blocking, "findings", findings)
	if !blocking {
		return nil
	}
	rules := make([]string, 0, len(findings))
	for _, f := range findings {
		if f.Action == abusescan.ActionBlock {
			rules = append(rules, f.RuleID+" in "+f.Path)
		}
	}
	detail := fmt.Errorf("%w: %s", errImageAbuseDetected, strings.Join(rules, ", "))
	if markErr := h.markDeployFailed(ctx, dep.ID, detail, "abuse tooling detected"); markErr != nil {
		h.log.Warn("imaged: mark deploy failed on abuse scan", "deployment", dep.ID, "app", app.Slug, "err", markErr)
	}
	return errImageAbuseDetected
}

// runDeployLayerSecretScan runs the post-build secretscan walker
// against the per-deploy ext4 for ONE layer and returns the typed
// findings WITHOUT writing the audit row or failing the deploy.
// The caller (handleDeployment) accumulates findings across the
// main "app" layer + each "sidecar-<slug>" layer and stamps the
// audit row once at the end — otherwise each layer scan overwrites
// the row and a multi-sidecar deploy with findings-in-sidecar-A
// only would lose them when sidecar-B's clean walk stamps a
// fresh "complete, 0 findings" row.
//
// Mirrors runDeployScan structurally (same stageScanExt4 helper,
// same observation log line) but the posture is loud-fail: a
// single finding fails the deploy with errImageSecretDetected.
// The grype CVE path is best-effort by design (ADR-075 AC #4 —
// don't block deploys on supply-chain metadata); the secret path
// is intentionally NOT — secrets are a security boundary, not
// metadata.
//
// `layer` is the per-walk source label ("app" for the main image,
// "sidecar-<slug>" for each sidecar). It's stamped into every
// SecretFinding.Layer in the audit row so the dashboard can render
// which ext4 the finding came from.
//
// Returns findings (possibly nil for a clean walk) and a walk-level
// error. A walk-level error is non-fatal for the scan itself —
// the caller logs and continues; secrets are a security scan, not
// a deploy precondition. Storage/stage failures also return
// non-fatal errors. The CALLER decides how to react to a hit:
//
//	findings, walkErr := h.runDeployLayerSecretScan(...)
//	if walkErr != nil { /* log + skip */ }
//	if len(findings) > 0 { /* accumulate + fail */ }
//
// Failure modes:
//
//   - storageFor error or stageScanExt4 error: log WARN, return
//     (nil, err). Matches runDeployScan — if we can't even stage
//     the ext4, the build itself is already in trouble, and we
//     don't want to mask the root cause with a noise secret-scan
//     failure. The build error path will surface downstream.
//   - runSecretScan returns walk-level error: log WARN + return
//     (nil, err). Best-effort matches cmd/apid::scanExtractedTreeSecrets.
//   - runSecretScan returns findings (possibly empty): return the
//     findings slice; the caller accumulates + stamps once.
//     (best-effort on the write itself, but the deploy MUST fail),
//     then markDeployFailed with errImageSecretDetected. Returns
//     true so the caller short-circuits the snapshotting transition.
//
// The markDeployFailed path is what guards the security boundary;
// even if the audit-row write fails (DB blip, schema drift), the
// deploy fails loudly so the customer's next attempt sees a clean
// state.
func (h *Handler) runDeployLayerSecretScan(ctx context.Context, app state.App, dep state.Deployment, layer string) ([]secretscan.Finding, error) {
	findings, _, err := h.runDeployLayerScans(ctx, app, dep, layer, false)
	return findings, err
}

// runDeployLayerScans stages the app layer once and runs the secret scan and,
// when withAbuse is set, the ADR-368 abuse signature scan over it. An abuse
// walk error is logged and leaves the abuse findings empty: like the secret
// walk, only pattern-level findings fail a deploy.
func (h *Handler) runDeployLayerScans(ctx context.Context, app state.App, dep state.Deployment, layer string, withAbuse bool) ([]secretscan.Finding, []abusescan.Finding, error) {
	if h.store == nil || h.log == nil {
		// Defensive: tests that build a Handler without wiring
		// store/log skip the scan entirely (no row to write, no
		// log channel). Production wires both at cmd/imaged wiring
		// so the nil branches are unreachable in prod.
		return nil, nil, nil
	}
	start := time.Now()
	be, err := h.storageFor()
	if err != nil {
		h.log.Warn("imaged: layer secret scan skipped, storageFor",
			"deployment", dep.ID, "app", app.Slug, "layer", layer, "err", err)
		return nil, nil, err
	}
	scanDir, cleanup, err := h.stageScanExt4(ctx, be, app, dep)
	if err != nil {
		h.log.Warn("imaged: layer secret scan skipped, stage",
			"deployment", dep.ID, "app", app.Slug, "layer", layer, "err", err)
		return nil, nil, err
	}
	defer cleanup()
	var abuse []abusescan.Finding
	if withAbuse {
		abuseStart := time.Now()
		found, stats, abuseErr := h.runAbuseScan(ctx, scanDir)
		if abuseErr != nil {
			h.log.Warn("imaged: abuse scan walk failed", "deployment", dep.ID, "app", app.Slug, "err", abuseErr)
		} else {
			abuse = found
			h.log.Info("imaged: abuse scan", "deployment", dep.ID, "app", app.Slug, "files", stats.Files,
				"bytes", stats.Bytes, "skipped", stats.Skipped, "truncated", stats.Truncated,
				"findings", len(found), "elapsed", time.Since(abuseStart))
		}
	}
	findings, walkErr := h.runSecretScan(ctx, scanDir, layer)
	if walkErr != nil {
		// Walk-level error: log + return. The build itself is
		// unaffected — secrets are a security scan, not a deploy
		// precondition. (Loud-fail posture is for PATTERN-LEVEL
		// findings, not walk errors. cmd/apid::scanExtractedTreeSecrets
		// makes the same distinction.)
		h.log.Warn("imaged: layer secret scan walk failed",
			"deployment", dep.ID, "app", app.Slug, "layer", layer,
			"err", walkErr, "elapsed", time.Since(start))
		return nil, abuse, walkErr
	}
	if len(findings) == 0 {
		h.log.Info("imaged: layer secret scan clean",
			"deployment", dep.ID, "app", app.Slug, "layer", layer,
			"elapsed", time.Since(start))
	}
	return findings, abuse, nil
}

// storageFor returns the wired StorageBackend, building a default
// per-appsRoot LocalStorageBackend on first use. The lazy-default keeps
// existing callers — every test that never calls WithStorage — running
// against the legacy path without a churn. production calls WithStorage
// in cmd/imaged so the default is never exercised in prod.
//
// Issue #197 B3.8: previously panicked on a bad appsRoot (empty path /
// NUL bytes). Tests can now reach this code path when a Handler is
// constructed without WithStorage AND appsRoot is empty — return the
// error instead of panicking. Production wiring (cmd/imaged calls
// WithStorage unconditionally) is unaffected.
func (h *Handler) storageFor() (storage.StorageBackend, error) {
	if h.storage != nil {
		return h.storage, nil
	}
	// Safe-by-default: NewLocalStorageBackend only errors on empty root or
	// NUL bytes in the path (appsRoot is supplied by cmd/imaged and tests
	// use t.TempDir()). Returning the error lets callers degrade to a
	// logged WARN instead of taking the daemon down mid-deploy.
	be, err := storage.NewLocalStorageBackend(h.appsRoot)
	if err != nil {
		return nil, fmt.Errorf("imaged: storageFor default backend: %w", err)
	}
	h.storage = be
	return be, nil
}

// setDeploymentRootfs publishes an app layer while preserving compatibility
// with older narrow Store test doubles. Production stores expose the active
// CAS variant so cancellation/supersede cannot race a late layer completion.
func (h *Handler) setDeploymentRootfs(ctx context.Context, id, path, key string, bytes int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if captureImagePublication(ctx, id, path, key, bytes) {
		return nil
	}
	if fenced, ok := h.store.(state.ActiveDeploymentRootfsStore); ok {
		return fenced.SetDeploymentRootfsIfActive(ctx, id, path, key, bytes)
	}
	return h.store.SetDeploymentRootfs(ctx, id, path, key, bytes)
}

// appsRootPath returns the on-disk legacy path the legacy code path
// stamped into deployments.rootfs_path. Used to keep the SetDeploymentRootfs
// row contract identical to pre-#96 even when the new Storage path is
// used to write the ext4.
//
// Defensive path-traversal guard (issue #464 / ADR-075 review
// finding): a slug that contains `..` or starts with `/` would
// resolve outside appsRoot after filepath.Join's Clean pass;
// grype dir:<escaped> would then scan a file outside the intended
// per-app tree. Apid's slug validator (cmd/apid/handlers.go:389)
// already enforces `^[a-z0-9]([a-z0-9-]{1,38})[a-z0-9]$` so the
// vector is unreachable in the production write path. The
// guard here is defense-in-depth: a row created by a future
// admin SQL path (or a corrupt DB) cannot escape the tree.
//
// Returns "" when the slug is malformed or the resolved path
// escapes appsRoot. Callers MUST check the "" return — the
// grype-runner or ext4-write path that consumes the result
// skips the operation on empty.
func (h *Handler) appsRootPath(slug, deploymentID string) string {
	// Sanity-check the slug. Mirrors cmd/apid/handlers.go:389's
	// slugRe. A future widening of the apid pattern must widen
	// this check in lockstep, or the layers diverge — the
	// isSlugSafe / safeDeploymentID predicates are the single
	// machine-checkable seam.
	if !isSlugSafe(slug) || !isDeploymentIDSafe(deploymentID) {
		return ""
	}
	cleaned := filepath.Join(h.appsRoot, slug, deploymentID+".ext4")
	// Belt-and-braces: even with the slug regex, a stale
	// appsRoot containing a trailing slash or symlink could
	// let the join resolve outside. absPrefix pins the
	// resolved prefix to the canonical appsRoot.
	absRoot, err := filepath.Abs(h.appsRoot)
	if err != nil {
		return ""
	}
	absJoined, err := filepath.Abs(cleaned)
	if err != nil {
		return ""
	}
	if !strings.HasPrefix(absJoined, absRoot+string(filepath.Separator)) &&
		absJoined != absRoot {
		return ""
	}
	return cleaned
}

// isSlugSafe mirrors cmd/apid/handlers.go:389's slugRe without
// importing the regex package (the slug is a hot-path field on
// every deploy). Hand-rolled to keep pkg/imaged dep-light.
func isSlugSafe(slug string) bool {
	if len(slug) < 3 || len(slug) > 40 {
		return false
	}
	for i, r := range slug {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		case i == 0 && r >= 'a' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// isDeploymentIDSafe is a defensive check on the deployment
// identifier. The column is a UUID (or short hash) emitted by
// apid — the constraint here is that it must not contain a
// path separator or `..` so the filepath.Join above pins the
// result under appsRoot.
func isDeploymentIDSafe(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if r == '/' || r == '\\' || r == 0 || r == '.' {
			return false
		}
	}
	return true
}

// HandleNotification dispatches a single pg_notify payload. The returned
// error lets durable notification consumers leave failed work replayable.
// Advisory listeners may log and ignore the error, while the durable replay
// worker passes it through to its retry path.
func (h *Handler) HandleNotification(ctx context.Context, n db.Notification) error {
	return settleEarlyDependencyStop(h.handleNotification(ctx, n))
}

func (h *Handler) handleNotification(ctx context.Context, n db.Notification) error {
	switch n.Channel {
	case db.NotifyDeploymentChanged, db.NotifyEnvironmentWorkloadImage:
		var p deploymentChangedPayload
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			return fmt.Errorf("decode %s payload: %w", n.Channel, err)
		}
		if n.Channel == db.NotifyEnvironmentWorkloadImage {
			dep, err := h.store.DeploymentByID(ctx, p.To)
			if err != nil {
				return err
			}
			if !dep.EnvironmentWorkloadHeld() || dep.AppID != p.AppID || dep.Kind != state.DeploymentKindImage || p.Kind != "image" {
				return state.ErrInvalidArgument
			}
		}
		// This event exists only to refresh gateway routing before the public
		// smoke. Re-entering the image pipeline would create a self-notify loop.
		if p.Kind == "candidate_route" {
			return nil
		}
		if err := h.handleDeployment(ctx, p); err != nil {
			return fmt.Errorf("handle deployment %s: %w", p.To, err)
		}
		// Retain the superseded deployment's app layer and snapshot material
		// together. The bounded GC window decides when both can be discarded;
		// deleting drive1 at supersede time would make the retained snapshot
		// unusable and turn an otherwise-fast rollback into a cold boot.
		if p.Status == string(state.DeploySuperseded) && p.To != "" {
			h.log.Debug("imaged: superseded deployment retained for rollback window",
				"deployment", p.To)
		}
		return nil
	// PR-B: NotifyBuildQueued arm removed (builderd owns the channel now).
	case db.NotifySnapshotBoot:
		var p snapshotBootPayload
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			return fmt.Errorf("decode snapshot_boot payload: %w", err)
		}
		if !handlesSnapshotBoot(h.nodeName, p.NodeID) {
			h.log.Debug("imaged: ignoring snapshot_boot for sibling node",
				"owner_node", p.NodeID, "local_node", h.nodeName,
				"deployment", p.DeploymentID)
			return db.ErrNotificationNotOwned
		}
		if err := h.handleSnapshotBoot(ctx, p); err != nil {
			return fmt.Errorf("handle snapshot boot %s: %w", p.DeploymentID, err)
		}
		return nil
	case db.NotifySnapshotWritten:
		var p snapshotWrittenPayload
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			return fmt.Errorf("decode snapshot_written payload: %w", err)
		}
		if err := h.handleSnapshotWritten(ctx, p); err != nil {
			if errors.Is(err, state.ErrMCPTaskCompatibilityGate) {
				return nil
			}
			return fmt.Errorf("handle snapshot written %s: %w", p.DeploymentID, err)
		}
		return nil
	case db.NotifyDeploymentReady:
		var p deploymentReadyPayload
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			return fmt.Errorf("decode deployment_ready payload: %w", err)
		}
		if err := h.handleDeploymentReady(ctx, p); err != nil {
			if errors.Is(err, state.ErrMCPTaskCompatibilityGate) {
				return nil
			}
			return fmt.Errorf("handle deployment ready %s: %w", p.DeploymentID, err)
		}
		return nil
	case db.NotifyAppTaskChanged:
		p, err := db.ParseAppTaskChangedPayload(n.Payload)
		if err != nil {
			return err
		}
		if err := h.handleAppTaskChanged(ctx, p); err != nil {
			return fmt.Errorf("handle app task changed %s: %w", p.TaskID, err)
		}
		return nil
	case db.NotifyAppChanged:
		p, err := db.ParseAppChangedPayload(n.Payload)
		if err != nil {
			if h.ops != nil {
				h.ops.ObserveNotificationPayloadRejected(db.NotifyAppChanged, "imaged")
			}
			return fmt.Errorf("decode app_changed payload: %w", err)
		}
		// F5: app soft-delete triggers the full filesystem scrub.
		if p.Kind == "deleted" && p.AppID != "" {
			if err := h.cleanupAppFiles(ctx, p.AppID); err != nil {
				return fmt.Errorf("cleanup app %s: %w", p.AppID, err)
			}
		}
		return nil
	case db.NotifyJobChanged:
		var p jobChangedPayload
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			return fmt.Errorf("decode job_changed payload: %w", err)
		}
		if p.JobID == "" {
			return nil
		}
		if p.Kind == "deleted" {
			if err := h.deleteJobArtifact(ctx, p.JobID); err != nil {
				return fmt.Errorf("cleanup job %s: %w", p.JobID, err)
			}
			return nil
		}
		return h.MaterializeJob(ctx, p.JobID)
	case "trusted_signer_changed":
		// Issue #472 / ADR-058: apid emits this on every CRUD op on
		// app_trusted_signers. Every verify reads the table, so there is
		// no cache to refresh; Loop.HandleNotification revalidates live
		// signed images after this returns.
		return nil
	case "audit_event":
		// audit_event is an imaged → apid handoff. New producers
		// persist it in audit_event_outbox and apid consumes the
		// notification; this imaged-side subscription is retained
		// for channel compatibility and intentionally does not
		// re-process the event.
		return nil
	}
	return nil
}

// deploymentChangedPayload is the JSON shape apid emits on `deployment_changed`.
type deploymentChangedPayload struct {
	AppID       string `json:"app_id"`
	From        string `json:"from"`
	To          string `json:"to"`
	Kind        string `json:"kind"`
	ImageDigest string `json:"image_digest,omitempty"`
	// Status is the post-transition deployment status (e.g. "live",
	// "superseded"). imaged uses it to detect supersede for F5 cleanup.
	Status string `json:"status,omitempty"`
}

type jobChangedPayload struct {
	Kind  string `json:"kind"`
	JobID string `json:"job_id"`
}

// deleteJobArtifact removes all ext4 artifacts owned by a soft-deleted job.
// Job deletion is guarded by the state layer against live task instances, so
// no running VM can still be using these keys. Missing objects are harmless.
func (h *Handler) deleteJobArtifact(ctx context.Context, jobID string) error {
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	if err := h.deleteJobArtifactKey(ctx, be, storagekey.JobLayer(jobID)); err != nil {
		return err
	}
	if lister, ok := be.(storage.LocalArtifactLister); ok {
		keys, err := lister.List(ctx, "jobs/")
		if err != nil {
			return err
		}
		for _, key := range keys {
			if foundJobID, valid := jobArtifactJobID(key); !valid || foundJobID != jobID {
				continue
			}
			if err := h.deleteJobArtifactKey(ctx, be, key); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *Handler) deleteJobArtifactKey(ctx context.Context, be storage.StorageBackend, key string) error {
	if jobID, ok := storagekey.JobLayerJobID(key); ok && key != storagekey.JobLayer(jobID) {
		return h.deleteLayerArtifact(ctx, be, key)
	}
	if retention, ok := h.store.(state.OperationJobImageRetentionStore); ok {
		retained, err := retention.OperationJobImageRetained(ctx, key)
		if err != nil {
			return fmt.Errorf("check operation retention for %s: %w", key, err)
		}
		if retained {
			return nil
		}
	}
	if err := be.Delete(ctx, key); err != nil && !storage.IsNotFound(err) {
		return err
	}
	return nil
}

func imageManifestHealthcheckRequired(check *api.AppManifestHealthcheck) bool {
	return check != nil && len(check.Test) > 0 && check.Test[0] != "NONE"
}

// cleanupSupersededJobArtifacts removes build attempts other than the key
// atomically published in the job row. Callers invoke it only after the row
// is ready; job image updates are blocked while runs have queued or claimed
// tasks, so no task can still be using the prior image.
func (h *Handler) cleanupSupersededJobArtifacts(ctx context.Context, jobID, keepKey string) error {
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	lister, ok := be.(storage.LocalArtifactLister)
	if !ok {
		return nil
	}
	keys, err := lister.List(ctx, "jobs/")
	if err != nil {
		return err
	}
	var cleanupErrs []error
	for _, key := range keys {
		foundJobID, valid := jobArtifactJobID(key)
		if !valid || foundJobID != jobID || key == keepKey {
			continue
		}
		if err := h.deleteJobArtifactKey(ctx, be, key); err != nil {
			cleanupErrs = append(cleanupErrs, fmt.Errorf("delete %s: %w", key, err))
		}
	}
	return errors.Join(cleanupErrs...)
}

// ReconcileDeletedJobArtifacts removes orphaned attempts for deleted jobs and
// superseded attempts for ready jobs. Pending jobs are left alone because a
// worker may currently be writing an unpublished per-attempt key. This sweep
// repairs missed notifications and failed best-effort cleanup.
//
// Only backends that can enumerate keys participate. Remote backends own
// their catalog garbage collection.
func (h *Handler) ReconcileDeletedJobArtifacts(ctx context.Context) error {
	if h == nil || h.store == nil {
		return nil
	}
	be, err := h.storageFor()
	if err != nil {
		return err
	}
	lister, ok := be.(storage.LocalArtifactLister)
	if !ok {
		return nil
	}
	keys, err := lister.List(ctx, "jobs/")
	if err != nil {
		return err
	}
	var reconcileErrs []error
	for _, key := range keys {
		jobID, valid := jobArtifactJobID(key)
		if !valid {
			continue
		}
		job, err := h.store.JobGetByID(ctx, jobID)
		if err == nil {
			// A terminal materialization cannot dispatch tasks and has no
			// published image to retain.
			if job.ImageMaterializationStatus != "failed" &&
				(job.ImageMaterializationStatus != "ready" || job.ImageStorageKey == "" || job.ImageStorageKey == key) {
				continue
			}
		} else if !errors.Is(err, state.ErrNotFound) {
			reconcileErrs = append(reconcileErrs, fmt.Errorf("job %s lookup: %w", jobID, err))
			continue
		}
		if err := h.deleteJobArtifactKey(ctx, be, key); err != nil {
			reconcileErrs = append(reconcileErrs, fmt.Errorf("job %s artifact delete: %w", jobID, err))
		}
	}
	return errors.Join(reconcileErrs...)
}

func jobArtifactJobID(key string) (string, bool) {
	const prefix = "jobs/"
	const suffix = ".ext4"
	if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
		return "", false
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix), "/")
	if len(parts) == 1 {
		stem := parts[0]
		if _, err := uuid.Parse(stem); err == nil && storagekey.JobLayer(stem) == key {
			return stem, true
		}
		attempt := strings.Split(stem, "__")
		if len(attempt) != 2 {
			return "", false
		}
		if _, err := uuid.Parse(attempt[0]); err != nil {
			return "", false
		}
		if _, err := uuid.Parse(attempt[1]); err != nil {
			return "", false
		}
		return attempt[0], storagekey.JobLayerAttempt(attempt[0], attempt[1]) == key
	}
	return "", false
}

// PR-B: buildQueuedPayload and (*Handler).handleBuildQueued were
// removed. imaged is no longer subscribed to db.NotifyBuildQueued
// (builderd owns the queue via the durable worker + LISTEN fast path,
// see ADR-031). The build → OCI-image conversion happens in the
// snapshot_boot handler below, which fires AFTER builderd stamps
// rootfs_path onto the deployment row.

// snapshotWrittenPayload is the JSON shape schedd emits on `snapshot_written`
// after a Prime/Park writes the blob via vmmd (ADR-018, see pkg/db.NotifyChannels).
// imaged is the sole writer to the snapshots table, so it records the row.
type snapshotWrittenPayload struct {
	DeploymentID                    string `json:"deployment_id"`
	SourceInstanceID                string `json:"source_instance_id,omitempty"`
	ApplicationStandardCaptureToken string `json:"application_standard_capture_token,omitempty"`
	// The source row's started_at can advance after this notification is
	// emitted, so imaged must compare the captured value to the config stamp.
	SourceStartedAt time.Time `json:"source_started_at,omitempty"`
	NodeID          string    `json:"node_id,omitempty"`
	VMStatePath     string    `json:"vmstate_path"`
	// StorageKey is the canonical StorageBackend key (issue #96,
	// ADR-025 axis 2). schedd populates it on the snapshot_written
	// payload; imaged copies it onto the snapshots row so Wake can
	// read it back without recomputing the canonical form.
	StorageKey       string `json:"storage_key"`
	MemBytes         int64  `json:"mem_bytes"`
	VMStateBytes     int64  `json:"vmstate_bytes"`
	StoredBytes      int64  `json:"stored_bytes"`
	FCVersion        string `json:"fc_version"`
	BaseImageVersion string `json:"base_image_version,omitempty"`
	// CPUTemplate and CPUModel are the capturing node's CPU identity
	// (ADR-20261024225612); absent on payloads from an older schedd or an
	// unregistered node, which leaves a legacy row.
	CPUTemplate string `json:"cpu_template,omitempty"`
	CPUModel    string `json:"cpu_model,omitempty"`
	// Tier (issue #470 / PR #470-FU-B) is the snapshot tier this
	// row belongs to: "init" (taken right after guest-init binds
	// :8080; restore pays framework warmup) or "warm" (taken
	// after N successful requests meet warm_snapshot_min_ms,
	// when the framework is hot). Empty falls back to "init"
	// (the legacy pre-#470 default) so the CHECK constraint and
	// the existing memory tier-untagged writes stay valid.
	// schedd sources this from its vmmd_grpc.PauseAndSnapshot
	// call (PR #470-FU-A wires the tier through); until that
	// lands, this field is empty and the row is recorded as
	// init per the DB column default.
	Tier string `json:"tier,omitempty"`
	// Capture-time gates travel with the durable notification. A delayed
	// publication must not describe today's app settings as the capture's.
	WarmMinRequests *int   `json:"warm_min_requests,omitempty"`
	WarmMinMs       *int   `json:"warm_min_ms,omitempty"`
	RequestCount    *int64 `json:"request_count,omitempty"`
	ReadyToParkMs   *int64 `json:"framework_ready_to_park_ms,omitempty"`
	// SealedKey and SealedCaptureID describe a snapshot vmmd sealed at the
	// source (ADR-20261110210000 slice 3d-3): its capture key, sealed to the
	// capture recipient, and the capture id it is bound to. Both or neither.
	SealedKey       []byte `json:"sealed_key,omitempty"`
	SealedCaptureID string `json:"sealed_capture_id,omitempty"`
}

// deploymentReadyPayload is the non-snapshot sibling of
// snapshotWrittenPayload. Worker deploys carry the RUNNING instance that
// proved startup; job deploys are artifact-only and deliberately carry no
// instance because executing the job entrypoint belongs to invocation time.
type deploymentReadyPayload struct {
	DeploymentID  string `json:"deployment_id"`
	ExecutionMode string `json:"execution_mode"`
	InstanceID    string `json:"instance_id,omitempty"`
	// NoSnapshotReason is an explicit, closed reason for modes that normally
	// activate from an init snapshot. Ephemeral secrets are the only request /
	// service path allowed to activate without publishing VM state.
	NoSnapshotReason string `json:"no_snapshot_reason,omitempty"`
}

// snapshotBootPayload is the JSON shape builderd emits on `snapshot_boot`
// after a build VM has produced an OCI image tarball and stamped it on
// deployments.rootfs_path (see pkg/builderd/builderd.go::ProcessOne). Every
// compute imaged daemon receives the fleet-wide notification, but only the
// daemon whose node_id matches the builder converts the local OCI tarball
// into a per-app ext4 (drive1) and re-emits NotifySnapshotPrime so schedd can
// cold-boot + snapshot (F4). The payload is intentionally minimal so the
// channel stays narrow.
type snapshotBootPayload struct {
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	NodeID       string `json:"node_id,omitempty"`
}

// handlesSnapshotBoot is the split-box ownership gate. The event publisher
// and consumer both use the registered compute_node name. Empty values are
// accepted for the legacy one-box shape; once both sides are named, a
// notification can only be consumed by its owner. A named daemon also
// accepts an unlabelled event during a rolling upgrade, because older
// builderd versions did not include node_id yet.
func handlesSnapshotBoot(localNode, ownerNode string) bool {
	return db.NotificationMatchesNode(localNode, ownerNode)
}

// handleDeploymentLegacy advances narrow stores without checkpoint support
// up to the point where a snapshot
// is needed. Two paths:
//
//   - kind=image + app.Type=app    → pull OCI digest, build app-layer ext4.
//   - kind=image + app.Type=function → apply customer's source tarball +
//     copy the function-runner binary
//     into the layer; the manifest
//     points at the runner.
//
// Both paths share the same imaging→snapshotting→live handshake via
// snapshot_prime (ADR-018). Tarball/dockerfile deployments start via
// build_queued and skip this function.
func (h *Handler) handleDeploymentLegacy(ctx context.Context, p deploymentChangedPayload) (err error) {
	if p.Kind != string(state.DeploymentKindImage) {
		// Tarball/dockerfile deployments start via build_queued; apid also
		// fires deployment_changed as a hint, but imaged reads the
		// build_queued stream for those.
		return nil
	}
	dep, err := h.store.DeploymentByID(ctx, p.To)
	if err != nil {
		return fmt.Errorf("imaged: load deployment: %w", err)
	}
	// Retry/idempotency guard: pg_notify may redeliver; once we've transitioned
	// past `pending` we don't redo the build (the state machine CHECK in
	// UpdateDeploymentStatus would refuse the transition anyway, but a clean
	// early return here avoids loading the deployment row twice).
	if dep.Status != state.DeployPending {
		return nil
	}
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return fmt.Errorf("imaged: load app: %w", err)
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return err
	}
	acct, err := state.AppResourceAccount(ctx, h.store, app)
	if err != nil {
		return fmt.Errorf("imaged: load account: %w", err)
	}

	if err := h.transitionWithStage(ctx, dep.ID, state.StageSourceDownload, state.StageDependencyRestore, state.DeployBuilding, "", hostingFlowForApp(app)); err != nil {
		return err
	}
	// Issue #195 B1.5: every error path from here forward MUST land
	// the deployment row in a terminal-good state. The inner
	// buildImageLayer/buildFunctionLayer paths call markDeployFailed
	// on their own failures; the defer catches the windows they
	// miss (transition failures between DeployBuilding and the
	// build, notif.Notify failures after a successful build, and
	// any unknown-kind dispatch). The defer installs AFTER the
	// status guard so a pg_notify redelivery that bails at
	// dep.Status != DeployPending never fires a spurious mark.
	defer h.markFailedOnUnhandledError(ctx, dep.ID, &err)

	// Branch on app type. Functions take a different path: the customer
	// uploads a source tarball; the runner binary lives in the layer
	// alongside it; the manifest points at the runner so guest-init execs
	// the right interpreter on wake. Apps use the OCI image path.
	switch app.Type {
	case state.AppTypeFunction:
		// The deployment handler owns the source-build stage boundary.
		// Keeping it here means function and container builds enter the
		// imaging pipeline through the same dependency_restore →
		// security_scan transition, while snapshot_boot can resume from
		// its already-open image_build stage without replaying it.
		if err := h.transitionWithStage(ctx, dep.ID, state.StageDependencyRestore, state.StageSecurityScan, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
			return err
		}
		if err := h.buildFunctionLayer(ctx, app, dep, acct, nil); err != nil {
			return err
		}
	default:
		// PR-A imaged-layer secret scan orchestration lives
		// inside buildImageLayer (it needs the layer-findings
		// accumulator across both the main layer and each
		// sidecar so the audit row is stamped ONCE at the end).
		// Function deploys are out of scope — they don't go
		// through buildImageLayer; the runner tarball is
		// scanned at apid source-tree time.
		if err := h.buildImageLayer(ctx, app, dep, acct); err != nil {
			return err
		}
	}

	// Per-deploy grype scan (issue #464 / ADR-075 / PR-3).
	// Runs AFTER the per-app ext4 layer is built + published
	// (buildImageLayer/buildFunctionLayer both stamped
	// SetDeploymentRootfs above) and BEFORE the
	// pending→snapshotting transition. The scan is
	// Deployments without private history retain the legacy scan posture.
	// Retained producer paths require current composed evidence; enforce
	// policy also rejects blocking findings before this transition.
	if scanErr := h.runDeployScan(ctx, app, dep); scanErr != nil {
		_ = h.markDeployFailed(ctx, dep.ID, scanErr, "verified image scan gate")
		return scanErr
	}
	// Runtime bases are staged on demand so a fresh bare-metal node can
	// become ready without building every supported runtime at startup.
	if err := h.ensureDeploymentRuntimeBase(ctx, app); err != nil {
		return err
	}

	// ADR-117 PR-A review fix (F1): close the security_scan stage
	// and open image_build. The 3 transition sites that previously
	// went dep_restore → image_build now go dep_restore →
	// security_scan; this is the seam that closes security_scan
	// only after runDeployScan has produced an enforceable result.
	if err := h.transitionWithStage(ctx, dep.ID, state.StageSecurityScan, state.StageImageBuild, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
		return err
	}

	if err := h.transitionWithStage(ctx, dep.ID, state.StageImageBuild, state.StageSnapshotPrepare, state.DeploySnapshotting, "", hostingFlowForApp(app)); err != nil {
		return err
	}
	// Hand off to schedd only after any pinned release command succeeds. This
	// is deliberately before the first serving VM boots: workers cannot consume
	// jobs and request processes cannot observe traffic before migrations run.
	return h.handoffSnapshotPrime(ctx, app, dep)
}

// handoffSnapshotPrime admits the unique release task when the gate is enabled,
// then either waits for its durable terminal notification or emits the existing
// schedd handoff. Release intent fails closed when the gate is disabled so a
// deployment cannot silently skip its declared command. Deployments without
// release intent keep the historical zero-query fast path.
func (h *Handler) handoffSnapshotPrime(ctx context.Context, app state.App, dep state.Deployment) error {
	if dep.EnvironmentWorkloadHeld() {
		// Artifact assembly does not authorize a customer process, release
		// command, queue consumer or serving deployment to execute.
		return nil
	}
	// A pull request's build into its environment branch waits for the
	// branch's data: its release command and workloads read the branch's
	// binding URLs. The release approval sweep resumes one with a release
	// command, and the branch data reconciler primes one without.
	if held, err := h.holdForEnvironmentBranchData(ctx, dep); err != nil || held {
		return err
	}
	if len(dep.ReleaseCommand) > 0 {
		if !h.releasePhaseEnabled {
			return h.failReleasePhaseUnavailable(ctx, dep)
		}
		// ADR-20261020085706 amendment 13: a release a newer revision
		// overtook never runs its release command.
		if superseded, err := h.supersedeOutpacedRelease(ctx, dep); err != nil || superseded {
			return err
		}
		// ADR-20261020085706 amendment 12: a release its app's approvals
		// gate runs its release command only once approved.
		if held, err := h.holdReleaseCommandForApproval(ctx, app, dep); err != nil || held {
			return err
		}
		// ADR-20261022140000 amendment 2: no release command starts during
		// the break-glass pause, whenever its release was created.
		if held, err := h.holdReleaseCommandForPause(ctx, dep); err != nil || held {
			return err
		}
		// ADR-1448 amendment 1: no release command after one whose effect
		// on the database is unknown, until a person checks it.
		if closed, err := h.failAfterUncertainRelease(ctx, app, dep); err != nil || closed {
			return err
		}
		task, err := h.ensureReleaseTask(ctx, app, dep)
		if errors.Is(err, errReleaseDeploymentClosed) || errors.Is(err, errReleaseApprovalWait) ||
			errors.Is(err, state.ErrPassingSandboxSuiteRequired) || errors.Is(err, state.ErrReleaseApprovalPolicyChanged) {
			return nil
		}
		if err != nil {
			return err
		}
		h.retireOutpacedReleases(ctx, dep)
		wait, err := h.applyReleaseTaskOutcome(ctx, dep, task)
		if err != nil || wait || state.HostedTaskRehearsalMigrationRelease(task) {
			return err
		}
	}
	return h.notifySnapshotPrime(ctx, app.ID, dep.ID)
}

func (h *Handler) failReleasePhaseUnavailable(ctx context.Context, dep state.Deployment) error {
	detail := "deployment declares a release command, but release-phase execution is disabled; enable FAAS_RELEASE_PHASE_ENABLED=1 on imaged together with FAAS_APP_TASK_DISPATCH=1 on schedd, or remove the release declaration"
	failed, err := h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeReleasePhaseUnavailable, detail)
	if err != nil {
		return fmt.Errorf("imaged: fail deployment with unavailable release phase: %w", err)
	}
	h.log.Warn("imaged: release command cannot run; failing candidate", "deployment_id", dep.ID)
	h.notifyDeploymentState(ctx, failed.AppID, failed.ID, state.DeployFailed)
	return nil
}

func (h *Handler) ensureReleaseTask(ctx context.Context, app state.App, dep state.Deployment) (state.AppTask, error) {
	task, err := h.store.ReleaseAppTaskByDeployment(ctx, dep.ID)
	if err == nil {
		return task, nil
	}
	if !errors.Is(err, state.ErrNotFound) {
		return state.AppTask{}, fmt.Errorf("imaged: load deployment release task: %w", err)
	}
	current, err := h.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		return state.AppTask{}, fmt.Errorf("imaged: read release before admission: %w", err)
	}
	wait, err := approval.LoadReleaseCommandWait(ctx, h.store, app, current, time.Now())
	if err != nil {
		return state.AppTask{}, err
	}
	if wait.Waits && wait.Status.State != api.ReleaseApprovalStateApproved {
		return state.AppTask{}, errReleaseApprovalWait
	}
	params := state.CreateAppTaskParams{
		AccountID: app.AccountID, AppID: app.ID, DeploymentID: dep.ID,
		Kind: state.AppTaskKindRelease, Command: append([]string(nil), dep.ReleaseCommand...),
		CommandShell: dep.ReleaseCommandShell,
	}
	if wait.Waits {
		params.ReleaseApprovalPolicyUpdatedAt = &wait.Policy.UpdatedAt
	}
	contained, err := h.prepareContainedRelease(ctx, app, dep, &params)
	if err != nil {
		return state.AppTask{}, err
	}
	task, err = h.store.CreateAppTask(ctx, params)
	if contained && err != nil && !errors.Is(err, state.ErrConflict) && state.IsScenarioCommandAdmissionRefused(err) {
		return state.AppTask{}, h.failContainedRelease(ctx, dep, "the rehearsal run refused the release command: "+err.Error())
	}
	if errors.Is(err, state.ErrConflict) {
		// A duplicate snapshot/build notification can race another imaged
		// process. The partial unique index is the admission fence; re-read the
		// winner rather than treating the replay as a deployment failure.
		task, err = h.store.ReleaseAppTaskByDeployment(ctx, dep.ID)
	}
	if err != nil {
		return state.AppTask{}, fmt.Errorf("imaged: create deployment release task: %w", err)
	}
	h.log.Info("imaged: release task admitted", "deployment_id", dep.ID, "task_id", task.ID)
	return task, nil
}

// errReleaseDeploymentClosed reports that release admission already failed the
// deployment durably; there is nothing left to wait for or prime.
var errReleaseDeploymentClosed = errors.New("imaged: release admission closed the deployment")

var errReleaseApprovalWait = errors.New("imaged: release approval is still required")

// prepareContainedRelease pins the release of an app enrolled in a contained
// rehearsal as that run's contained command (ADR-20261020150000): it executes
// in a fenced command VM against the run's isolated fixtures, with a durable
// receipt, instead of being refused by containment admission.
func (h *Handler) prepareContainedRelease(ctx context.Context, app state.App, dep state.Deployment, params *state.CreateAppTaskParams) (bool, error) {
	policies, ok := h.store.(interface {
		ScenarioRehearsalNetworkRun(context.Context, string) (string, error)
	})
	if !ok {
		return false, nil
	}
	runID, err := policies.ScenarioRehearsalNetworkRun(ctx, app.ID)
	if err != nil {
		return false, fmt.Errorf("imaged: read rehearsal containment for release: %w", err)
	}
	if runID == "" {
		return false, nil
	}
	if !h.rehearsalCommandsEnabled {
		return true, h.failContainedRelease(ctx, dep, "release commands in contained rehearsals require FAAS_REHEARSAL_COMMAND_EXECUTION=1 on imaged and apid")
	}
	envelope, err := rehearsalcommand.ContainedRelease(runID, dep.ID, dep.ReleaseCommand, dep.ReleaseCommandShell)
	if err != nil {
		return true, h.failContainedRelease(ctx, dep, "the release command cannot be pinned as a contained rehearsal command: "+err.Error())
	}
	params.Command, params.CommandShell, params.MaxOutputBytes = envelope, false, rehearsalcommand.MaxReceiptBytes
	return true, nil
}

func (h *Handler) failContainedRelease(ctx context.Context, dep state.Deployment, detail string) error {
	failed, err := h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeReleasePhaseUnavailable, detail)
	if err != nil {
		return fmt.Errorf("imaged: fail contained rehearsal release: %w", err)
	}
	h.log.Warn("imaged: contained rehearsal release cannot run; failing candidate", "deployment_id", dep.ID, "reason", detail)
	h.notifyDeploymentState(ctx, failed.AppID, failed.ID, state.DeployFailed)
	return errReleaseDeploymentClosed
}

// applyReleaseTaskOutcome returns wait=true when deployment priming must not
// proceed. Terminal failures close the deployment here, leaving its current
// same-scope predecessor untouched and routable.
func (h *Handler) applyReleaseTaskOutcome(ctx context.Context, dep state.Deployment, task state.AppTask) (bool, error) {
	switch task.Status {
	case state.AppTaskQueued, state.AppTaskRestoring, state.AppTaskRunning:
		h.log.Debug("imaged: deployment waiting for release task",
			"deployment_id", dep.ID, "task_id", task.ID, "status", task.Status)
		return true, nil
	case state.AppTaskSucceeded:
		return false, nil
	case state.AppTaskFailed, state.AppTaskTimedOut, state.AppTaskCancelled:
		detail := fmt.Sprintf("release task %s ended with status %s", task.ID, task.Status)
		if task.FailureCode != nil && *task.FailureCode != "" {
			detail += ": " + *task.FailureCode
		}
		if task.FailureMessage != nil && *task.FailureMessage != "" {
			detail += ": " + *task.FailureMessage
		}
		// Hunt 32 H32-12: the failure named neither the exit code nor where
		// the output is. The output itself stays out of the deployment error,
		// which reaches notifications; the task receipt keeps it.
		if task.ExitCode != nil {
			// The path named a literal {slug} (prod 2026-11-19); name the app.
			appRef := dep.AppID
			if app, appErr := h.store.AppByID(ctx, dep.AppID); appErr == nil && app.Slug != "" {
				appRef = app.Slug
			}
			detail += fmt.Sprintf(" (exit code %d; the task's captured output is in its receipt, GET /v1/apps/%s/tasks/%s)", *task.ExitCode, appRef, task.ID)
		}
		var err error
		if task.Status == state.AppTaskFailed && task.FailureCode != nil && releaseTaskInfrastructureFailure(*task.FailureCode) {
			// The platform could not run or observe the command; the
			// customer's command is not what failed.
			explained := whycopy.Decorate(&api.Problem{Code: api.CodeReleaseInfrastructure}, api.CodeReleaseInfrastructure, *task.FailureCode)
			_, err = h.store.SetDeploymentFailedEx(ctx, dep.ID, api.CodeReleaseInfrastructure, detail, explained.Hint, explained.Why, explained.Fix, nil)
		} else {
			_, err = h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeReleaseCommandFailed, detail)
		}
		if err != nil {
			return true, fmt.Errorf("imaged: fail deployment after release task: %w", err)
		}
		h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
		return true, nil
	default:
		return true, fmt.Errorf("imaged: release task %s has unsupported status %q", task.ID, task.Status)
	}
}

func (h *Handler) notifySnapshotPrime(ctx context.Context, appID, deploymentID string) error {
	primePayload, err := json.Marshal(map[string]string{"app_id": appID, "deployment_id": deploymentID})
	if err != nil {
		return fmt.Errorf("imaged: marshal snapshot_prime: %w", err)
	}
	if err := h.notif.Notify(ctx, db.NotifySnapshotPrime, string(primePayload)); err != nil {
		return fmt.Errorf("imaged: notify snapshot_prime: %w", err)
	}
	return nil
}

// handleAppTaskChanged consumes the durable terminal handoff emitted in the
// same transaction as a release task completion. The database row, not the
// notification status, is authoritative so replay and out-of-order delivery
// are harmless.
func (h *Handler) handleAppTaskChanged(ctx context.Context, payload db.AppTaskChangedPayload) error {
	if payload.Kind != string(state.AppTaskKindRelease) {
		return nil
	}
	task, err := h.store.AppTaskByID(ctx, payload.AccountID, payload.AppID, payload.TaskID)
	if errors.Is(err, state.ErrNotFound) {
		// App hard-deletion can cascade the task before an old outbox row is
		// replayed. There is no deployment left to resume in that case.
		return nil
	}
	if err != nil {
		return fmt.Errorf("imaged: load changed release task: %w", err)
	}
	if task.Kind != state.AppTaskKindRelease || task.DeploymentID != payload.DeploymentID {
		return fmt.Errorf("imaged: release task notification identity mismatch")
	}
	dep, err := h.store.DeploymentByID(ctx, task.DeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("imaged: load release-gated deployment: %w", err)
	}
	if dep.Status == state.DeployLive || dep.Status == state.DeploySuperseded ||
		dep.Status == state.DeployFailed || dep.Status == state.DeployCancelled {
		return nil
	}
	if dep.Status != state.DeploySnapshotting {
		return fmt.Errorf("imaged: release-gated deployment %s is in %q", dep.ID, dep.Status)
	}
	wait, err := h.applyReleaseTaskOutcome(ctx, dep, task)
	if err != nil || wait || state.HostedTaskRehearsalMigrationRelease(task) {
		return err
	}
	return h.notifySnapshotPrime(ctx, dep.AppID, dep.ID)
}

// buildImageLayer is the app-deploy path (app.Type == AppTypeApp):
// pull the OCI image, build the app-layer ext4, stamp
// SetDeploymentRootfs. PullImageConfig runs first as a cheap fail-fast
// (review issue #6 — a no-Cmd image shouldn't trigger dozens of MB of
// layer pulls); PullLayers streams the blobs only after validation
// succeeds. The per-deploy Handler override wins over the image's Cmd,
// per the deploy contract.
//
// resolveRegistryAuth looks up a per-app private-registry Basic Auth
// credential keyed by the OCI ref's host, transiently unseals the
// password via the wired secretbox identity, and returns the
// *oci.BasicAuth the puller should carry on its realm request. The
// plaintext lives only inside this call frame and is GC'd on return —
// NEVER attached to dep, audit, log, or the returned error.
//
// Three return paths:
//   - (nil, nil): no credential stored for this host → anonymous pull
//     (Free-plan / Hobby-without-private / public-registry case).
//   - (auth, nil): credential found + unsealed successfully → puller
//     threads `auth` into PullXxxWithAuth.
//   - (nil, err): non-ErrNotFound lookup failure, or unseal failure →
//     caller fails the deployment loudly (a sealed blob we can't open
//     is a configuration error, not a soft miss).
//
// Issue #461 / ADR-062: keyed by (accountID, appID, host) — the
// (accountID, appID) tuple is the IDOR-safe guard the apid handlers
// already enforce, and the host comes from the OCI ref (NOT the
// customer-supplied deployment image_ref). Pulling the host from the
// parsed ref ensures a customer can never accidentally widen the
// credential to a different registry by manipulating a request body.
func (h *Handler) resolveRegistryAuth(ctx context.Context, app state.App, host string) (*oci.BasicAuth, error) {
	if h.registryProxy != nil {
		return h.proxiedRegistryAuth(ctx, app, host)
	}
	identities := h.registryCredentialIdentities()
	if len(identities) == 0 {
		return nil, nil
	}
	if host == "" {
		return nil, nil
	}
	// The app's own credential, else its project's (ADR-20261205140000).
	cred, _, err := state.RegistryCredentialForApp(ctx, h.store, app, host)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("imaged: lookup registry credential for %s: %w",
			logsanitize.Field(host), err)
	}
	// OpenBytes returns (namespace, plaintext, err); the
	// namespace is the literal "registry_creds" we sealed
	// under at PUT time (mirrors handlers_secrets.go's
	// app_secret namespace check). A namespace mismatch
	// means the envelope was sealed for a different
	// secretbox slot — refuse rather than passing through.
	ns, plaintext, err := secretbox.OpenBytesMulti(identities, cred.PasswordEncrypted)
	if err != nil {
		// Don't echo the unseal error verbatim — it can include
		// corrupted-byte markers that aid an attacker probing the
		// seal format. Replace with a fixed-shape message.
		return nil, fmt.Errorf("imaged: open registry credential for %s: %w",
			logsanitize.Field(host), err)
	}
	if ns != "registry_creds" {
		return nil, fmt.Errorf("imaged: open registry credential for %s: namespace=%q",
			logsanitize.Field(host), ns)
	}
	return &oci.BasicAuth{
		Username: cred.Username,
		Password: string(plaintext),
	}, nil
}

// markRegistryCredentialUsed records that the credential for host
// was used to successfully authenticate a pull (issue #461 /
// ADR-062). The update is best-effort — a non-fatal warn log on
// failure. The schema's last_used_at is observed metadata
// (operator dashboards), NOT a deployment precondition, so a
// transient update failure must not abort an otherwise-successful
// build. Returns immediately on nil appAuth (anonymous pull).
//
// Callers MUST invoke this AFTER a successful authenticated pull
// and never on error paths — the contract per ADR-062 §Decision 8
// is "LastUsedAt updated only after a successful authenticated
// pull".
//
// Failure channel: every failed MarkAppRegistryCredentialUsed
// increments the daemon-wide
// imaged_registry_credential_mark_used_failures_total counter
// (ADR-062 / issue #461) so operators can detect a lagging
// last_used_at — non-fatal here would otherwise be silent. h.ops
// is nil-checked for unit-test paths that don't wire metrics.
func (h *Handler) markRegistryCredentialUsed(ctx context.Context, app state.App, host string, appAuth *oci.BasicAuth) {
	if appAuth == nil || host == "" {
		return
	}
	// A pull uses the app's credential when it has one, else its
	// project's (ADR-20261205140000): no app row means the project's
	// row pulled.
	err := h.store.MarkAppRegistryCredentialUsed(ctx, app.AccountID, app.ID, host)
	if errors.Is(err, state.ErrNotFound) {
		err = state.MarkRegistryCredentialUsed(ctx, h.store, app, host, state.RegistryCredentialProject)
	}
	if err != nil {
		// Warn, never fail. The deployment already succeeded.
		h.log.Warn("imaged: mark registry credential used failed",
			"registry", logsanitize.Field(host),
			"err", err.Error())
		if c := h.ops.RegistryCredentialMarkUsedFailures(); c != nil {
			c.Inc()
		}
	}
}

// ref is the full OCI reference (`host/repo@sha256:...`) apid stored into
// dep.ImageDigest. We use the full ref (not just the bare digest) for every
// OCI call so the puller dials the right registry — a bare digest resolves
// to docker.io/library/sha256:... and dials the wrong host for non-Docker
// deploys (issue #53 / M5 acceptance on Lima).
func (h *Handler) buildImageLayer(ctx context.Context, app state.App, dep state.Deployment, acct state.Account) error {
	var frozenErr error
	app, frozenErr = state.AppForDeploymentRuntime(app, dep)
	if frozenErr != nil {
		return frozenErr
	}
	ref := dep.ImageDigest
	ctx = withImageProgress(ctx, h.store, dep.ID, "app image")
	imageProgressf(ctx, "preparing %s", ref)

	// Issue #461 / ADR-062: resolve the per-app private-registry Basic
	// Auth credential (if any) keyed by the OCI ref's host. The plaintext
	// password lives only inside this call frame. We capture the host
	// here so both the M5 fallback (legacy PullDigest/PullLayers) and the
	// M6 two-drive (aboveBaseLayers) branches can thread it through. A
	// lookup or unseal failure here fails the deployment loudly — a
	// credential we can't open is a configuration error, not a soft miss.
	//
	// refHost is the parsed registry host ("ghcr.io",
	// "registry.gregale.dev", ...) used as the credential key.
	// Empty string means anonymous — either the ref failed to
	// parse (StatefulDenyListMatch below will reject anyway) or
	// the registry host is empty (docker.io default).
	var appAuth *oci.BasicAuth
	refHost := ""
	if parsedRef, parseErr := oci.ParseReference(ref); parseErr == nil {
		refHost = parsedRef.APIHost()
		appAuth, parseErr = h.resolveRegistryAuth(ctx, app, refHost)
		if parseErr != nil {
			_ = h.markDeployFailed(ctx, dep.ID, parseErr, "imaged: resolve registry auth")
			return parseErr
		}
	}
	defer func() {
		// Zero the plaintext on the way out so the GC can
		// reclaim it even if the runtime kept a reference to
		// the struct's backing memory. Best-effort — Go does
		// not guarantee zeroization, but it's the most we can
		// do at the language boundary without unsafe.
		if appAuth != nil {
			appAuth.Password = ""
		}
	}()

	// Wave 0 / year-one stateless-only: refuse well-known stateful
	// base images before we burn the PullDigest round-trip. The check
	// runs first because PullDigest is the expensive part of the
	// build (registry dial + manifest GET); a stateful base is going
	// to fail anyway, just later.
	if hint, denied := StatefulDenyListMatch(ref); denied {
		err := fmt.Errorf("%w: %s — %s", errStatefulViolation, ref, hint)
		_ = h.markDeployFailed(ctx, dep.ID, err, "stateful base image denied")
		return err
	}
	if err := h.managedValkeyImageCheck(ctx, app, ref); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "managed cache image denied")
		return err
	}

	// Resolve before verification so a tag names the same immutable source
	// throughout verification and platform selection. Offline pullers retain
	// the existing verification/pull sequence.
	prepared, err := h.prepareContainerWorkloadImage(ctx, app, dep, "", dep.ImageDigest, appAuth)
	if err != nil {
		return err
	}
	ref, digest := prepared.Reference, prepared.Digest
	// Keep scan and source metadata aligned with the immutable platform child.
	dep.ImageDigest = prepared.Reference
	// Issue #461 / ADR-062: best-effort mark credential used on
	// successful authenticated pull. Best-effort so a transient
	// mark-used failure cannot abort an otherwise-successful
	// build; non-fatal warn log inside markRegistryCredentialUsed.
	h.markRegistryCredentialUsed(ctx, app, refHost, appAuth)

	// ADR-117: Building→Imaging closes the dependency_restore stage
	// and opens the security_scan stage. The runDeployScan call
	// below (handler.go:1353) closes security_scan and opens
	// image_build in turn. Caller at handleDeploySourceChanged
	// (handler.go:1305) and handleSnapshotBoot (handler.go:2305)
	// have already advanced to `dependency_restore`.
	if err := h.transitionWithStage(ctx, dep.ID, state.StageDependencyRestore, state.StageSecurityScan, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
		return err
	}

	imageCfg, err := pullImageConfigWithAuth(ctx, h.oci, ref, appAuth)
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "oci pull config")
		return fmt.Errorf("imaged: pull image config: %w", err)
	}

	manifest, err := manifestFromImageConfigWithDeployment(imageCfg, app, dep)
	if err != nil {
		// Image declares neither Entrypoint nor Cmd — oci.ManifestFromConfig
		// already wrapped it with ErrImageManifestInvalid; mark the deploy
		// failed so the row reflects the rejection and the customer sees
		// the canonical error code at the API surface (ADR-136 §Decision 5).
		_ = h.markDeployFailed(ctx, dep.ID, err, "image declares no entrypoint/cmd")
		return err
	}
	if dep.Handler != "" {
		manifest.Entrypoint = []string{dep.Handler}
	}
	// PR-B (issue #460 / ADR-053): layer the deployment's six persisted
	// override columns onto the OCI-derived manifest before validation. The
	// helper is a pure function; an error here means a jsonb column failed
	// to decode (i.e. the row was tampered with or a migration replayed an
	// old shape). Mirror the manifest.Validate() error path: deploy failed
	// + wrap.
	manifest, err = applyOverrides(manifest, dep)
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "manifest overrides: decode failed")
		return fmt.Errorf("imaged: apply overrides: %w", err)
	}
	manifest = h.stampPostgresPool(h.stampIssueCapture(h.stampProfiling(applyAppLifecycle(manifest, app), app, acct), app, acct), app, acct)
	manifest, err = state.ApplyDeploymentRuntime(manifest, dep)
	if err != nil {
		return fmt.Errorf("imaged: scoped runtime: %w", err)
	}
	if err := manifest.Validate(); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "manifest invalid")
		return fmt.Errorf("imaged: validate manifest: %w", err)
	}
	if err := checkCompanionPorts(manifest, dep); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "workload ports")
		return fmt.Errorf("imaged: workload ports: %w", err)
	}
	if err := h.store.SetDeploymentSecretReloadSignal(ctx, dep.ID, manifest.SecretReloadSignal); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "persist secret reload support")
		return fmt.Errorf("imaged: persist secret reload support: %w", err)
	}
	if err := h.store.SetDeploymentBeforeCheckpointHook(ctx, dep.ID, manifest.BeforeCheckpoint != nil); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "persist before_checkpoint hook")
		return fmt.Errorf("imaged: persist before_checkpoint hook: %w", err)
	}
	profile := frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "unknown"}
	if len(dep.InferredProfile) != 0 {
		if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
			return fmt.Errorf("imaged: decode image runtime profile: %w", err)
		}
	}
	if profile.Version == "" {
		profile.Version = frameworkprofile.Version
	}
	if profile.Framework == "" {
		profile.Framework = "unknown"
	}
	profileChanged := false
	if isDirectOCIImage(app, dep) && dep.OverridePort == 0 && manifest.Port != 0 && profile.Port != manifest.Port {
		// The image config may advertise a single non-8080 TCP port. The
		// guest manifest already has that port, but schedd reads the durable
		// deployment row to configure vmmd's host:8080 -> guest:<port> DNAT.
		// Without this handoff, the guest can listen successfully while every
		// first-boot readiness probe targets the wrong guest port.
		profile.Port = manifest.Port
		profileChanged = true
	}
	requiredHealthcheck := imageManifestHealthcheckRequired(manifest.Healthcheck)
	if profile.ImageHealthcheckRequired != requiredHealthcheck {
		profile.ImageHealthcheckRequired = requiredHealthcheck
		profileChanged = true
	}
	if profileChanged {
		runtimeProfile, marshalErr := json.Marshal(profile)
		if marshalErr != nil {
			return fmt.Errorf("imaged: encode image runtime profile: %w", marshalErr)
		}
		if err := h.store.SetDeploymentRuntimeProfile(ctx, dep.ID, runtimeProfile); err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "persist image runtime profile")
			return fmt.Errorf("imaged: persist image runtime profile: %w", err)
		}
	}

	// M6 wired-up build path: when the puller implements oci.ManifestPuller
	// we honor the two-drive scheme (spec §4.6) — pull the app + base
	// manifests, compute LayersAboveBase, and stream ONLY the above-base
	// layer blobs through rootfs.Builder. Without this, every per-app
	// ext4 would re-include base layers and break the 130 MB fleet-snapshot
	// economics (CLAUDE.md "load-bearing — DO NOT fix"). The M5 fallback
	// below streams all layers via oci.PullLayers for fakes that don't
	// implement ManifestPuller.
	appsKey := storagekey.AppLayer(app.Slug, dep.ID)
	be, err := h.storageFor()
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "imaged: storageFor")
		return fmt.Errorf("imaged: storageFor: %w", err)
	}
	if mp, ok := h.oci.(oci.ManifestPuller); ok {
		// Issue #461 / ADR-062: thread the customer's per-app
		// registry credential through the M6 two-drive path.
		// aboveBaseLayers dispatches app manifest + app blobs
		// with `appAuth`, and base manifest + base blobs with
		// nil (the base is always public
		// ghcr.io/onebox-faas/...). Production RegistryClient
		// satisfies AuthManifestPuller so both paths carry the
		// correct auth shape.
		var above aboveBaseStream
		var diffs []string
		fullRootfsDispatched := dep.FullRootfsOverride != nil && *dep.FullRootfsOverride
		reuseKey, layerReused := "", false
		if !fullRootfsDispatched {
			var reuseErr error
			reuseKey, layerReused, reuseErr = h.reuseRegistryAppLayer(ctx, app, dep, acct, prepared, manifest, be, appsKey)
			if reuseErr != nil {
				h.markLayerFailed(ctx, dep.ID, reuseErr, "stamp reused rootfs")
				return reuseErr
			}
		}
		if layerReused {
			// The recorded layer was republished, stamped and replicated:
			// nothing below reads the image's layers.
		} else if fullRootfsDispatched {
			// An explicit full-rootfs image is self-contained. Pulling the
			// shared runtime base first would make this path depend on an
			// unrelated registry and turn an unreachable base into a deploy
			// failure, even though BuildFullRootfs never consumes it.
			if err := h.dispatchFullRootfs(ctx, app, dep, acct, manifest, appAuth, prepared); err != nil {
				_ = h.markDeployFailed(ctx, dep.ID, err, "imaged: full-rootfs dispatch")
				return err
			}
		} else {
			above, diffs, err = h.aboveBaseLayersVerified(ctx, mp, ref, app.Runtime, "", manifest, appAuth, prepared)
		}
		// ADR-20261205152258: an image built FROM an indexed upstream base
		// (node:22-alpine, python:3.12-slim, ...) keeps only its own layers,
		// over that base as drive0, instead of a full rootfs. Any failure
		// falls back to the full-rootfs path below, as before.
		upstreamRuntime := ""
		if errors.Is(err, oci.ErrLayersNotAboveBase) && dep.FullRootfsOverride == nil {
			if match, ok := h.upstreamBaseFor(ctx, app, dep, acct, prepared); ok {
				// Record the base first: schedd boots runtime_base as drive0,
				// and upstream base GC keeps every base a deployment records,
				// so a base reused from an earlier stage cannot be collected
				// mid-conversion. A fallback clears it again.
				upErr := h.stampUpstreamRuntimeBase(ctx, dep, match.Runtime)
				if upErr == nil {
					var upAbove aboveBaseStream
					var upDiffs []string
					upAbove, upDiffs, upErr = h.upstreamAboveBase(ctx, mp, ref, match, manifest, appAuth, prepared)
					if upErr == nil {
						above, diffs, err, upstreamRuntime = upAbove, upDiffs, nil, match.Runtime
						// The reuse key splits over the app's own base; a layer
						// over an upstream base must not be recorded under it.
						reuseKey = ""
					} else if clearErr := h.stampUpstreamRuntimeBase(ctx, dep, ""); clearErr != nil {
						_ = h.markDeployFailed(ctx, dep.ID, clearErr, "clear upstream base")
						return clearErr
					}
				}
				if upErr != nil {
					h.log.Warn("imaged: upstream base unavailable; using full rootfs",
						"app", app.Slug, "deployment", dep.ID, "base", match.Runtime, "err", upErr)
				}
			}
		}
		// An earlier attempt that died between recording an upstream base and
		// its fallback leaves runtime_base set; this attempt (reused layer,
		// full rootfs, flag now off) must not boot over it.
		if upstreamRuntime == "" && api.IsUpstreamBaseRuntime(dep.RuntimeBase) {
			if clearErr := h.stampUpstreamRuntimeBase(ctx, dep, ""); clearErr != nil {
				_ = h.markDeployFailed(ctx, dep.ID, clearErr, "clear stale upstream base")
				return clearErr
			}
		}
		if err != nil {
			// ADR-141 §Decision 3 + §Decision 2: when the app image is
			// not built FROM our runner-* base, dispatch on the
			// tri-state FullRootfsAllowAuto / FullRootfsOverride
			// fields (commit 6 widens state.Deployment). The
			// typed sentinel is the ONLY signal the dispatch
			// consults — never a string match — so future wrapping
			// (telemetry, retries) cannot bypass the gate.
			//
			if errors.Is(err, oci.ErrLayersNotAboveBase) {
				// Conversion must use the already resolved child. Keep the
				// stored customer reference for intent and scan attribution.
				fullErr := h.dispatchFullRootfs(ctx, app, dep, acct, manifest, appAuth, prepared)
				if fullErr != nil {
					_ = h.markDeployFailed(ctx, dep.ID, fullErr, "imaged: full-rootfs dispatch")
					return fullErr
				}
				// The common sidecar build and layer scan below must still run
				// after the main full-rootfs artifact is published.
				fullRootfsDispatched = true
			} else {
				// aboveBaseLayers can surface any of the three puller-side
				// sentinels (image-not-found on app manifest 404, invalid
				// platform/manifest metadata, egress-denial on a private
				// registry) so it goes through markDeployFailed too. Non-pull
				// failures (e.g. base mismatch) get code "" — the message
				// preserves the upstream string.
				_ = h.markDeployFailed(ctx, dep.ID, err, "imaged: above-base")
				return err
			}
		}
		// dispatchFullRootfs already published the complete main image;
		// otherwise build the above-base delta through the two-drive path.
		if !fullRootfsDispatched && !layerReused {
			// Issue #461 / ADR-062: mark credential used after a successful
			// above-base resolution — every authenticated pull above this
			// line was either app manifest, app config, or app blob.
			h.markRegistryCredentialUsed(ctx, app, refHost, appAuth)
			defer func() {
				for _, c := range above.closers {
					_ = c.Close()
				}
			}()
			result, err := h.buildAppLayer(ctx, rootfs.BuildInput{
				Layers:        above.readers,
				Manifest:      manifest,
				GuestInitPath: h.guestInitPath,
				Plan:          acct.Plan,
				Storage:       be,
				StorageKey:    appsKey,
				// Issue #299 / ADR-038 Phase 3: SBOM emission runs
				// inside Builder.Build on the staging dir (the only
				// artefact that contains the customer's source tree at
				// that point). SBOMKey is stamped onto the
				// build_provenance row after a successful build — see
				// updateBuildProvenanceSBOM below.
				SBOMRun:        h.syftRun,
				SBOMStorageKey: h.sbomStorageKeyForDeployment(ctx, dep.ID),
			})
			if err != nil {
				err = attributeAppImage(err, dep)
				_ = h.markDeployFailed(ctx, dep.ID, err, "build app layer")
				return fmt.Errorf("imaged: build app layer: %w", err)
			}
			// Stamp the SBOM storage key onto build_provenance.sbom_storage_key
			// (issue #299 / ADR-038 Phase 3). Best-effort: an error here
			// is logged at WARN and the build still succeeds (the SBOM
			// is observational metadata, schema §4.2).
			h.updateBuildProvenanceSBOM(ctx, dep.ID, result.SBOMKey)
			prepared, err = consumedContainerLayers(prepared, above.readers, above.start)
			if err != nil {
				_ = h.markDeployFailed(ctx, dep.ID, err, "verify consumed app layers")
				return err
			}
			prepared.BaseProducer = above.baseProducer
			if err := h.publishContainerRootfs(ctx, app, dep, prepared, "", "app-layer", appsKey, result); err != nil {
				_ = h.markDeployFailed(ctx, dep.ID, err, "stamp rootfs")
				return fmt.Errorf("imaged: stamp rootfs: %w", err)
			}
			if err := h.replicateLayer(ctx, appsKey); err != nil {
				_ = h.markDeployFailed(ctx, dep.ID, err, "replicate app layer")
				return err
			}
			if reuseKey != "" {
				// The two-drive build embeds the manifest as given.
				h.recordAppLayer(reuseKey, app, dep, result, &layerManifests{input: manifest, final: manifest}, true)
			}
			h.log.Info("imaged: build app layer (two-drive)",
				"app", app.Slug, "digest", digest, "key", result.ImageKey,
				"bytes", result.ContentBytes, "above_diff_ids", len(diffs), "upstream_base", upstreamRuntime)
		}
	} else {
		// M5 fallback: stream all layers as-is. Used by fakes that only
		// implement oci.Puller — the existing unit tests exercise this
		// branch. Observed under op="blob" so the §12 dashboard sees
		// one series per legacy fallback's stream (it's pull-then-
		// decode-and-stitch in the legacy path; for the dashboard it's
		// just a slower blob pull).
		start := time.Now()
		pulled, err := pullLayersWithAuth(ctx, h.oci, ref, appAuth)
		h.ops.ObserveImagedOCIPull("blob", pullResult(err), time.Since(start))
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "oci pull layers")
			return fmt.Errorf("imaged: pull layers: %w", err)
		}
		// Issue #461 / ADR-062: mark credential used after a
		// successful M5 fallback layer pull.
		h.markRegistryCredentialUsed(ctx, app, refHost, appAuth)
		layerClosers := pulled.Layers
		defer func() {
			for _, r := range layerClosers {
				_ = r.Close()
			}
		}()
		pulled.Layers, err = wrapContainerLayerReaders(ctx, prepared, pulled.Layers, 0)
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "verify app image chain")
			return err
		}
		result, err := h.buildAppLayer(ctx, rootfs.BuildInput{
			Layers:        layersAsReaders(pulled.Layers),
			Manifest:      manifest,
			GuestInitPath: h.guestInitPath,
			Plan:          acct.Plan,
			Storage:       be,
			StorageKey:    appsKey,
			// Issue #299 / ADR-038 Phase 3: see the two-drive
			// branch above for the SBOM-populator contract.
			SBOMRun:        h.syftRun,
			SBOMStorageKey: h.sbomStorageKeyForDeployment(ctx, dep.ID),
		})
		if err != nil {
			err = attributeAppImage(err, dep)
			_ = h.markDeployFailed(ctx, dep.ID, err, "build app layer")
			return fmt.Errorf("imaged: build app layer: %w", err)
		}
		h.updateBuildProvenanceSBOM(ctx, dep.ID, result.SBOMKey)
		prepared, err = consumedContainerLayers(prepared, layersAsReaders(pulled.Layers), 0)
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "verify consumed app layers")
			return err
		}
		if err := h.publishContainerRootfs(ctx, app, dep, prepared, "", "app-layer", appsKey, result); err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "stamp rootfs")
			return fmt.Errorf("imaged: stamp rootfs: %w", err)
		}
		if err := h.replicateLayer(ctx, appsKey); err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "replicate app layer")
			return err
		}
		h.log.Info("imaged: build app layer (m5 fallback)", "app", app.Slug, "digest", digest, "key", result.ImageKey, "bytes", result.ContentBytes)
	}
	// Issue #463 / ADR-069 / PR-B: after the main app's drive1
	// is built and stamped, build + stamp one ext4 per sidecar
	// the deployment carries. Per-sidecar ext4 lives at
	// apps/<slug>/<depID>-<sidecarName>.ext4 (sibling of the
	// main layer key); the per-workload row in
	// deployment_sidecar_layers (migration 00119) is the
	// vmmd-readable handle. Sidecar builds are best-effort in
	// the sense that ONE sidecar failing fails the whole
	// deploy — a partial sidecar set is worse than a clean
	// failure because vmmd expects every name in the jsonb
	// contract surface to have a row.
	imageProgressf(ctx, "published")
	scFindings, err := h.buildSidecarLayers(ctx, app, dep, acct)
	if err != nil {
		return err
	}
	// Per-deploy secret-can-on-image scan (PR-A, imaged-layer
	// secret scan). Runs AFTER buildSidecarLayers has stamped
	// SetDeploymentSidecarLayer for every sidecar (i.e. every
	// per-app ext4 is on disk) and BEFORE the grype CVE scan
	// + the pending→snapshotting transition. Loud-fail
	// posture: a single finding fails the deploy with
	// errImageSecretDetected + stamps the audit row via
	// state.Store.UpsertDeploymentSecretFindings ONCE at the
	// end with all main+sidecar findings accumulated.
	// Function deploys are out of scope — buildFunctionLayer
	// is the only path that doesn't run this scan.
	mainFindings, abuseFindings, walkErr := h.runDeployLayerScans(ctx, app, dep, "app", true)
	if walkErr != nil {
		h.log.Warn("imaged: layer secret scan walk failed (main, non-fatal)",
			"deployment", dep.ID, "app", app.Slug, "err", walkErr)
	}
	if err := h.handleAbuseFindings(ctx, app, dep, abuseFindings); err != nil {
		return err
	}
	allFindings := append(mainFindings, scFindings...)
	if len(allFindings) == 0 {
		return nil
	}
	scannedAt := time.Now().UTC()
	upsertDeploymentSecretFindings(ctx, h.store, dep.ID,
		allFindings, layerSecretScanStatusCompleteWithRedactions,
		dep.ImageDigest, scannedAt, h.log)
	// Every finding is recorded for `gregale deployment ID
	// --show-secret-scan`; only credential formats fail the deploy
	// (ADR-20261026152731). Heuristic findings stay advisory.
	if len(secretscan.Blocking(allFindings)) == 0 {
		h.log.Info("imaged: layer secret scan advisory findings",
			"deployment", dep.ID, "app", app.Slug, "findings", len(allFindings))
		return nil
	}
	if markErr := h.markDeployFailed(ctx, dep.ID, errImageSecretDetected, "image-layer secret detected"); markErr != nil {
		h.log.Warn("imaged: mark deploy failed on layer secret",
			"deployment", dep.ID, "app", app.Slug, "err", markErr)
	}
	return errImageSecretDetected
}

// buildSidecarLayers handles the per-sidecar image build for
// issue #463 / ADR-069 / PR-B. For each sidecar in the
// deployment's sidecars jsonb:
//
//  1. Decode the api.Sidecar typed shape (validation already
//     happened at the apid handler boundary — pkg/api ↔ pkg/state
//     cycle avoidance per pkg-api-cannot-import-pkg-state memory).
//  2. Pull the sidecar's OCI ref (same puller path as the main
//     image, per-sidecar Auth credential).
//  3. Compute diff_ids above the same base the main image uses
//     (the per-app base digest, captured by imaged during base
//     staging — pkg/imaged/base_stage.go).
//  4. Build the sidecar ext4 via rootfs.Builder, same Builder
//     call as the main path. ADR-040's verbatim-Linkname +
//     clamp-on-traversal invariant lives in rootfs.ApplyLayerGz
//     so the sidecar layers inherit it for free.
//  5. Upsert the per-workload row via
//     SetDeploymentSidecarLayer.
//
// Stateless denylist re-check: pkg/statefuldenylist.Match
// re-validates each sidecar image before pull — the API gate
// ran at apid time, but a malicious or buggy CI script that
// edits the row directly must still trip the deny list at the
// store boundary.
//
// Returns nil when the deployment carries zero sidecars (the
// common case today); the api.Sidecar parse and the per-sidecar
// pullers only run when there's actual work to do.
func (h *Handler) buildSidecarLayers(ctx context.Context, app state.App, dep state.Deployment, acct state.Account) ([]secretscan.Finding, error) {
	findings := []secretscan.Finding{}
	if len(dep.Sidecars) == 0 || string(dep.Sidecars) == "null" {
		return findings, nil
	}
	var sidecars api.Sidecars
	if err := json.Unmarshal(dep.Sidecars, &sidecars); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "decode sidecars")
		return findings, fmt.Errorf("imaged: decode sidecars: %w", err)
	}
	if len(sidecars) == 0 {
		return findings, nil
	}
	for _, sc := range sidecars {
		if sc.Name == "" {
			_ = h.transitionFailure(ctx, dep.ID, "sidecar: missing name")
			return findings, fmt.Errorf("imaged: sidecar missing name")
		}
		// Re-validate the deny list at the storage boundary.
		// The API gate already rejected stateful image refs;
		// this catches any post-hoc mutation.
		if hint, denied := StatefulDenyListMatch(sc.Image); denied {
			msg := fmt.Sprintf("sidecar %q image refused: stateful pattern; %s", sc.Name, hint)
			_ = h.transitionFailure(ctx, dep.ID, msg)
			return findings, fmt.Errorf("imaged: %s", msg)
		}
		layerKey := storagekey.AppSidecarLayer(app.Slug, dep.ID, sc.Name)
		// Per-sidecar pull path. We use the same h.oci
		// ManifestPuller as the main image; per-sidecar
		// auth may differ (a sidecar image can sit on a
		// separate private registry than the main image),
		// but for PR-B the simplest correct shape is one
		// auth per ref — resolve via the same path as the
		// main image, keyed on the sidecar ref's host.
		var auth *oci.BasicAuth
		if parsedRef, parseErr := oci.ParseReference(sc.Image); parseErr == nil {
			auth, parseErr = h.resolveRegistryAuth(ctx, app, parsedRef.APIHost())
			if parseErr != nil {
				_ = h.markDeployFailed(ctx, dep.ID, parseErr, "sidecar registry auth")
				return findings, fmt.Errorf("imaged: sidecar %q registry auth: %w", sc.Name, parseErr)
			}
		}
		if auth != nil {
			defer func() { auth.Password = "" }()
		}
		selected, err := h.prepareContainerWorkloadImage(ctx, app, dep, sc.Name, sc.Image, auth)
		if err != nil {
			return findings, fmt.Errorf("imaged: sidecar %q image admission: %w", sc.Name, err)
		}
		// Sidecar pull: use the M5 stream path (pullLayersWithAuth)
		// rather than the two-drive base-diff path. Sidecars are
		// treated as opaque layer streams — the customer uploads
		// the full image and the build ext4s everything above the
		// rootfs's empty lower dir. This mirrors the M5 fallback
		// in buildImageLayer and keeps the sidecar semantics
		// independent of the main image's runtime selection.
		scCtx := withImageProgress(ctx, h.store, dep.ID, companionWorkload(sc.Name))
		// An unsigned companion image converted before for the same
		// contract is republished without pulling its layers.
		companionReuseKey := ""
		if contract, contractErr := h.sidecarWorkloadManifest(sc, selected.Config); contractErr == nil {
			companionReuseKey = h.companionLayerReuseKey(app, acct, selected, sc.Name, contract)
			if companionReuseKey != "" {
				if reuseBE, beErr := h.storageFor(); beErr == nil {
					result, ok, err := h.reuseAppLayer(scCtx, companionReuseKey, app, dep, rootfs.BuildInput{Manifest: api.SidecarBuildManifest(), Storage: reuseBE, StorageKey: layerKey})
					if err != nil {
						h.markLayerFailed(ctx, dep.ID, err, fmt.Sprintf("sidecar %q layer", sc.Name))
						return findings, fmt.Errorf("imaged: sidecar %q layer: %w", sc.Name, err)
					}
					if ok {
						scFindings, err := h.finishCompanionLayer(scCtx, app, dep, selected, sc, contract, layerKey, result)
						findings = append(findings, scFindings...)
						if err != nil {
							return findings, err
						}
						continue
					}
				}
			}
		}
		imageProgressf(scCtx, "pulling %s", selected.Reference)
		start := time.Now()
		pulled, err := pullLayersWithAuth(ctx, h.oci, selected.Reference, auth)
		h.ops.ObserveImagedOCIPull("sidecar_blob", pullResult(err), time.Since(start))
		if err == nil {
			imageProgressf(scCtx, "pulled %d layers in %s", len(pulled.Layers), progressElapsed(start))
		}
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, fmt.Sprintf("sidecar %q pull", sc.Name))
			return findings, fmt.Errorf("imaged: sidecar %q pull: %w", sc.Name, err)
		}
		layerClosers := pulled.Layers
		defer func() {
			for _, r := range layerClosers {
				_ = r.Close()
			}
		}()
		pulled.Layers, err = wrapContainerLayerReaders(ctx, selected, pulled.Layers, 0)
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "verify sidecar image chain")
			return findings, err
		}
		be, err := h.storageFor()
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "sidecar storage init")
			return findings, fmt.Errorf("imaged: sidecar storage init: %w", err)
		}
		// Build the sidecar's effective runtime contract into its
		// immutable layer. The wake wire carries scheduling metadata
		// only; command and per-sidecar env must be available before
		// guest-init starts, including on a cold boot where there is
		// no opportunity for a late host-side write.
		workloadManifest, err := h.sidecarWorkloadManifest(sc, pulled.Config)
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, fmt.Sprintf("sidecar %q manifest", sc.Name))
			return findings, fmt.Errorf("imaged: sidecar %q manifest: %w", sc.Name, err)
		}
		result, err := h.buildAppLayer(scCtx, rootfs.BuildInput{
			Layers:           layersAsReaders(pulled.Layers),
			Manifest:         api.SidecarBuildManifest(),
			WorkloadName:     sc.Name,
			WorkloadManifest: &workloadManifest,
			GuestInitPath:    h.guestInitPath,
			Plan:             acct.Plan,
			Storage:          be,
			StorageKey:       layerKey,
		})
		if err != nil {
			image := sc.Image
			if selected.Digest != "" {
				image = selected.Reference
			}
			err = attributeCompanion(err, sc.Name, image)
			_ = h.markDeployFailed(ctx, dep.ID, err, "")
			return findings, fmt.Errorf("imaged: %w", err)
		}
		selected, err = consumedContainerLayers(selected, layersAsReaders(pulled.Layers), 0)
		if err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "verify consumed sidecar layers")
			return findings, err
		}
		scFindings, err := h.finishCompanionLayer(scCtx, app, dep, selected, sc, workloadManifest, layerKey, result)
		findings = append(findings, scFindings...)
		if err != nil {
			return findings, err
		}
		if companionReuseKey != "" {
			sidecarManifest := api.SidecarBuildManifest()
			h.recordAppLayer(companionReuseKey, app, dep, result, &layerManifests{input: sidecarManifest, final: sidecarManifest}, true)
		}
		h.log.Info("imaged: build sidecar layer",
			"app", app.Slug, "sidecar", sc.Name, "kind", sc.Type,
			"key", layerKey, "bytes", result.ContentBytes,
			"layers", len(pulled.Layers))
	}
	return findings, nil
}

// finishCompanionLayer stamps a built or reused companion layer, persists its
// secret reload support, replicates it and runs its secret scan. It marks the
// deployment failed on any error.
func (h *Handler) finishCompanionLayer(ctx context.Context, app state.App, dep state.Deployment, selected preparedContainerWorkload, sc api.Sidecar, workloadManifest api.AppManifest, layerKey string, result rootfs.BuildResult) ([]secretscan.Finding, error) {
	if err := h.publishContainerRootfs(ctx, app, dep, selected, sc.Name, "sidecar-layer", layerKey, result); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, fmt.Sprintf("sidecar %q stamp", sc.Name))
		return nil, fmt.Errorf("imaged: sidecar %q stamp: %w", sc.Name, err)
	}
	if sc.Type == api.SidecarTypeSidecar {
		if err := h.store.SetDeploymentSidecarSecretReloadSignal(ctx, dep.ID, sc.Name, workloadManifest.SecretReloadSignal); err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, fmt.Sprintf("sidecar %q secret reload metadata", sc.Name))
			return nil, fmt.Errorf("imaged: persist sidecar %q secret reload support: %w", sc.Name, err)
		}
	}
	if err := h.replicateLayer(ctx, layerKey); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "replicate sidecar layer")
		return nil, err
	}
	imageProgressf(ctx, "published")
	// Per-sidecar secret-can-on-image scan (PR-A). Mirrors the main-image
	// scan — same engine, same loud-fail posture. The "layer" label is
	// "sidecar-<slug>" so the dashboard can attribute findings to the right
	// sidecar. Findings ACCUMULATE in the caller and handleDeployment stamps
	// the audit row ONCE at the end — otherwise each sidecar's clean walk
	// would overwrite the prior sidecar's findings
	// (UpsertDeploymentSecretFindings is an overwrite-not-append). The first
	// failure for any sidecar short-circuits the rest of the sidecar loop (a
	// partial sidecar set is worse than a clean failure).
	if scFindings, _ := h.runDeployLayerSecretScan(ctx, app, dep, "sidecar-"+sc.Name); len(scFindings) > 0 {
		return scFindings, errImageSecretDetected
	}
	return nil, nil
}

// sidecarWorkloadManifest projects the OCI image config plus the deployment's
// command/port overrides into the contract guest-init consumes. Entrypoint
// follows OCI semantics: a supplied sidecar Cmd replaces the image Cmd while
// retaining the image Entrypoint. Sidecar env remains sealed in the deployment
// record and is opened by vmmd only for the per-instance writable layer at
// wake; it is never persisted in the shared immutable sidecar image.
func (h *Handler) sidecarWorkloadManifest(sc api.Sidecar, cfg oci.ImageConfig) (api.AppManifest, error) {
	entrypoint := append([]string(nil), cfg.Entrypoint...)
	cmd := append([]string(nil), cfg.Cmd...)
	if len(sc.Cmd) > 0 {
		cmd = append([]string(nil), sc.Cmd...)
	}
	if len(entrypoint) == 0 {
		entrypoint = cmd
		cmd = nil
	}
	if len(entrypoint) == 0 && len(cmd) == 0 {
		// Preserve the established sidecar image convention for old
		// images that rely on the injected start.sh. New images should
		// declare an OCI Entrypoint/Cmd; the fallback remains useful for
		// the existing sidecar fixtures and operator-built images.
		entrypoint = []string{"/usr/local/bin/start.sh"}
	}

	manifest, err := oci.ManifestFromConfig(oci.Config{
		Env:                   cloneEnvMap(cfg.Env),
		Entrypoint:            entrypoint,
		Cmd:                   cmd,
		WorkingDir:            cfg.WorkingDir,
		User:                  oci.ImageProcessUser(cfg.User),
		ExposedPorts:          cfg.ExposedPorts,
		Healthcheck:           cfg.Healthcheck,
		StopSignal:            cfg.StopSignal,
		StopGracePeriodS:      cfg.StopGracePeriodS,
		SecretReloadSignal:    cfg.SecretReloadSignal,
		SecretReloadReadiness: cfg.SecretReloadReadiness,
	})
	if err != nil {
		return api.AppManifest{}, err
	}
	if sc.Port != 0 {
		// The legacy single-port override remains authoritative for the
		// sidecar's serving endpoint. Preserve the new protocol-aware shape
		// by projecting it as one TCP listener.
		manifest.Port = sc.Port
		manifest.Ports = []api.WorkloadPort{{
			Name:     fmt.Sprintf("tcp-%d", sc.Port),
			Port:     sc.Port,
			Protocol: api.WorkloadPortTCP,
		}}
	}
	return manifest, nil
}

// buildFunctionLayer assembles a function deploy's app-layer ext4:
//
//  1. Apply the customer's source tarball at /app.
//  2. Copy the function runner binary at /usr/local/bin/faas-runner.
//  3. Stamp /etc/faas/app.json with the §4.9 manifest pointing at the
//     runner.
//
// The runner binary is injected from a per-runtime path the daemon config
// provides (cmd/imaged wires both env-driven). Fails loud when the matching
// path is empty — silent omission meant production function deploys were
// shipping a layer without /usr/local/bin/faas-runner (M8 readiness).
func (h *Handler) buildFunctionLayer(ctx context.Context, app state.App, dep state.Deployment, acct state.Account, source *sourceBuildRootfsBinding) error {
	var frozenErr error
	app, frozenErr = state.AppForDeploymentRuntime(app, dep)
	if frozenErr != nil {
		return frozenErr
	}
	// Stage ownership lives in handleDeployment (for direct image/function
	// deploys) and handleSnapshotBoot (for builderd handoffs). Direct unit
	// callers and legacy producers may still enter here before that boundary,
	// so retain a guarded compatibility transition. Reloading the row is
	// essential: handleSnapshotBoot advances a stale local copy to image_build
	// immediately before calling this method.
	current := dep
	if loaded, loadErr := h.store.DeploymentByID(ctx, dep.ID); loadErr == nil {
		current = loaded
	}
	if current.Status != state.DeployImaging {
		if err := h.transitionWithStage(ctx, dep.ID, state.StageDependencyRestore, state.StageSecurityScan, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
			return err
		}
	}
	runtime := app.Runtime
	if runtime == "" {
		// Fall back to the per-deploy handler field when the app row
		// doesn't carry the runtime — keeps older clients working.
		runtime = dep.Handler
	}
	if runtime != RuntimeNode22 && runtime != RuntimePython312 && runtime != RuntimeGo124 && runtime != RuntimeGo124Alpine && runtime != RuntimeNode24 && runtime != RuntimePython313 && runtime != RuntimeBinary {
		_ = h.transitionFailure(ctx, dep.ID, "unsupported runtime: "+runtime)
		return fmt.Errorf("imaged: unsupported function runtime %q", runtime)
	}
	// Fail loud when the runner binary isn't wired. This is the gap that
	// shipped in M6: the runner binary was never plumbed from cmd/imaged,
	// so a node22 or python312 deploy would silently leave the ext4
	// without /usr/local/bin/faas-runner and FAILED on first wake.
	runnerPath := h.runnerPathFor(runtime)
	if runnerPath == "" {
		msg := fmt.Sprintf("function runner binary not configured for runtime %q (set FAAS_FUNCTION_RUNNER_%s on the imaged unit)", runtime, runtimeToEnvSuffix(runtime))
		_ = h.transitionFailure(ctx, dep.ID, msg)
		return fmt.Errorf("imaged: %s", msg)
	}
	// Per-runtime handler path. The baseline is `/app/node22.js` —
	// matches the node22 runner's `--handler` default at
	// guest/runners/node22/main.go so the round-trip works without an
	// override. python312 and go124 override because their handlers
	// ship under different filenames: `/app/handler.py` for python
	// (the .py suffix matters), `/app/handler` for the Go static
	// binary (Railpack's --plan go emits CGO_ENABLED=0). The go124
	// branch is also a tripwire: an unknown runtime that ever slips
	// past the allow-list above would silently produce
	// `/app/node22.js` and the runner would exec the wrong file on
	// first wake. Pin: TestBuildFunctionLayer_Runtimes in
	// handler_test.go asserts every runtime's argv verbatim.
	manifest := api.AppManifest{
		Port:    api.DefaultAppPort,
		Healthz: defaultHealthzPath,
		Entrypoint: []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/node22.js",
		},
	}
	if runtime == RuntimePython312 {
		manifest.Env = map[string]string{"PYTHONPATH": "/app/.venv/lib/python3.12/site-packages"}
	}
	if runtime == RuntimePython313 {
		manifest.Env = map[string]string{"PYTHONPATH": "/app/.venv/lib/python3.13/site-packages"}
	}
	// node22 has no explicit override here — its `/app/node22.js`
	// matches the default above. Adding `case RuntimeNode22 { ... }`
	// for symmetry would silently diverge from the runner default.
	if runtime == RuntimePython312 {
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/handler.py",
		}
	}
	if runtime == RuntimeNode24 {
		// Versioned node handler path. The runner's `--handler` default
		// (guest/runners/node24/main.go:54) is `/app/node24.js`, pinned
		// by TestNode24RunnerHandlerDefault; the manifest mirrors it
		// verbatim so the round-trip works without an override.
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/node24.js",
		}
	}
	if runtime == RuntimePython313 {
		// Version-neutral Python handler. Like python312, the handler
		// filename carries no version — the version is bound by the
		// OCI base (images/runner-python313.Dockerfile). Pinned by
		// TestPython313RunnerHandlerDefault.
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/handler.py",
		}
	}
	if runtime == RuntimeGo124 {
		// The customer's handler is a static Go binary (Railpack's go
		// plan emits CGO_ENABLED=0 by default), so the runner execs
		// the file directly with no interpreter argument. The path
		// `/app/handler` is independent of the node22 baseline above
		// and pinned by
		// guest/runners/go124/main_test.go::TestGoRunnerHandlerDefault
		// so a default-flag drift surfaces at unit-test time, not
		// on first wake.
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/handler",
		}
	}
	if runtime == RuntimeGo124Alpine {
		// Same argv as go124 (glibc): the runner shim is identical
		// (guest/runners/go124/main.go), only the base image's libc
		// differs (musl vs glibc). CGO_ENABLED=0 (Railpack's default)
		// produces a fully-static binary that runs on both bases.
		// Customers with cgo bindings must rebuild against
		// `FROM golang:1.24-alpine AS build` in their Dockerfile —
		// the libc mismatch surfaces as `exec format error` on first
		// wake (see docs/runtimes/go124.md failure-mode table).
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/handler",
		}
	}
	if runtime == RuntimeBinary {
		// ADR-987: the go124 runner execs any static executable that
		// speaks the §4.9 envelope protocol; the executable named by the
		// function's Dockerfile image was extracted to /app/handler.
		manifest.Entrypoint = []string{
			"/usr/local/bin/faas-runner",
			"--runtime", runtime,
			"--handler", "/app/handler",
		}
	}
	// PR-B (issue #460 / ADR-053): same seam as buildImageLayer (handler.go:546).
	// Function deploys build their manifest inline (no OCI pull), so the
	// "OCI base" is the runtime-default argv from the switch above;
	// overrides layer on top. snapshot-boot fans out through here, so this
	// one insertion covers both routes.
	manifest, err := applyOverrides(manifest, dep)
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "manifest overrides: decode failed")
		return fmt.Errorf("imaged: apply overrides: %w", err)
	}
	manifest = applyFunctionInputSchema(applyFunctionCallables(applyFunctionConcurrency(h.stampPostgresPool(h.stampIssueCapture(h.stampProfiling(applyAppLifecycle(manifest, app), app, acct), app, acct), app, acct), app), app), app)
	manifest = applyFunctionWorkflow(manifest, app, dep)
	manifest, err = state.ApplyDeploymentRuntime(manifest, dep)
	if err != nil {
		return fmt.Errorf("imaged: scoped runtime: %w", err)
	}
	if err := manifest.Validate(); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "manifest invalid")
		return fmt.Errorf("imaged: validate manifest: %w", err)
	}
	if err := h.store.SetDeploymentSecretReloadSignal(ctx, dep.ID, manifest.SecretReloadSignal); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "persist secret reload support")
		return fmt.Errorf("imaged: persist secret reload support: %w", err)
	}
	if err := h.store.SetDeploymentBeforeCheckpointHook(ctx, dep.ID, manifest.BeforeCheckpoint != nil); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "persist before_checkpoint hook")
		return fmt.Errorf("imaged: persist before_checkpoint hook: %w", err)
	}
	// Source builds arrive with a builderd-produced local OCI archive in
	// dep.RootfsPath. Keep the original source tarball for the customer
	// handler and overlay the built OCI layers first so dependencies and the
	// compiled Go /app/server artifact are present during function assembly.
	// Direct image deployments have no source-build OCI handoff and retain the
	// legacy raw-tarball path.
	var builtLayers []io.Reader
	var cleanupBuiltLayers func()
	if (runtime == RuntimeGo124 || runtime == RuntimeGo124Alpine || runtime == RuntimeBinary) &&
		dep.RootfsPath != "" && dep.RootfsPath != dep.SourcePath && dep.Kind != state.DeploymentKindImage {
		_, layers, cleanup, loadErr := loadLocalOCIArchiveContext(ctx, dep.RootfsPath)
		if loadErr != nil {
			_ = h.markDeployFailed(ctx, dep.ID, loadErr, "load source build artifact")
			return fmt.Errorf("imaged: load source build artifact: %w", loadErr)
		}
		builtLayers = layersAsReaders(layers)
		cleanupBuiltLayers = cleanup
		defer cleanupBuiltLayers()
	}

	appsKey := storagekey.AppLayer(app.Slug, dep.ID)
	be, err := h.storageFor()
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "storageFor")
		return fmt.Errorf("imaged: storageFor: %w", err)
	}
	buildInput := rootfs.BuildInput{
		Layers:              builtLayers,
		Manifest:            manifest,
		GuestInitPath:       h.guestInitPath,
		Plan:                acct.Plan,
		Storage:             be,
		StorageKey:          appsKey,
		FunctionHandlerPath: manifest.Entrypoint[len(manifest.Entrypoint)-1],
		FunctionRunnerPath:  runnerPath,
		// Issue #299 / ADR-038 Phase 3: SBOM emission runs inside
		// Builder.Build on the final staging tree.
		SBOMRun:        h.syftRun,
		SBOMStorageKey: h.sbomStorageKeyForDeployment(ctx, dep.ID),
	}
	var pinnedRelease *state.RuntimeRelease
	if h.runtimeBaseStagingEnabled {
		release, pinErr := h.prepareFunctionRuntimeRelease(ctx, app, dep, runtime, appsKey)
		if pinErr != nil {
			_ = h.markDeployFailed(ctx, dep.ID, pinErr, "pin function runtime")
			return fmt.Errorf("imaged: pin function runtime: %w", pinErr)
		}
		pinnedRelease = release
		if release != nil {
			if err := h.replicateRuntimeRelease(ctx, *release); err != nil {
				_ = h.markDeployFailed(ctx, dep.ID, err, "replicate function runtime")
				return err
			}
		}
		// Production source builds consume builderd's dependency-complete
		// OCI export. Re-applying dep.SourcePath here would silently throw
		// away Railpack's installed dependencies and, for Go, leave the
		// runner looking for /app/handler while Railpack emits /app/server.
		recordedRef := ""
		if pinnedRelease != nil {
			recordedRef = pinnedRelease.SourceRef
		}
		layers, sourcePath, cleanup, artifactErr := h.functionBuildArtifactWithImage(ctx, runtime, dep.RootfsPath, recordedRef, app.Manifest.FunctionImage)
		if artifactErr != nil {
			_ = h.markDeployFailed(ctx, dep.ID, artifactErr, "select function build artifact")
			return fmt.Errorf("imaged: select function build artifact: %w", artifactErr)
		}
		defer cleanup()
		handlerSource, handlerErr := functionHandlerSourcePath(runtime, dep.Handler, sourcePath)
		if handlerErr != nil {
			_ = h.markDeployFailed(ctx, dep.ID, handlerErr, "select function handler file")
			return fmt.Errorf("imaged: select function handler file: %w", handlerErr)
		}
		buildInput.Layers = layers
		buildInput.FunctionHandlerSourcePath = handlerSource
	} else {
		// Keep the hermetic legacy/test seam. Production handlers always
		// enable runtime-base staging and therefore take the artifact path.
		buildInput.Layers = builtLayers
		buildInput.TarballPath = dep.SourcePath
	}
	result, err := h.buildOrReuseAppLayer(ctx, layerKeys{resume: h.functionLayerResumeKey(app, dep, runtime, buildInput)}, app, dep, buildInput, nil)
	if err != nil {
		h.markLayerFailed(ctx, dep.ID, err, "build function layer")
		return fmt.Errorf("imaged: build function layer: %w", err)
	}
	// A function artifact without the runner digest cannot produce complete
	// provenance. The production rootfs builder computes this from the exact
	// bytes it injects; fail closed if a builder ever omits it.
	if result.RunnerDigest == "" {
		const msg = "function runner digest missing from rootfs build"
		_ = h.transitionFailure(ctx, dep.ID, msg)
		return fmt.Errorf("imaged: %s", msg)
	}
	h.updateBuildProvenanceRunnerDigest(ctx, dep.ID, result.RunnerDigest)
	h.updateBuildProvenanceSBOM(ctx, dep.ID, result.SBOMKey)
	if err := h.publishSourceRootfs(ctx, app, dep, appsKey, result, source); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "stamp rootfs")
		return fmt.Errorf("imaged: stamp rootfs: %w", err)
	}
	if pinnedRelease != nil {
		if err := h.store.(state.RuntimeReleaseStore).BindDeploymentRuntimeRelease(ctx, dep.ID, appsKey, pinnedRelease.ID); err != nil {
			_ = h.markDeployFailed(ctx, dep.ID, err, "bind function runtime")
			return err
		}
	}
	if err := h.replicateLayer(ctx, appsKey); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "replicate app layer")
		return err
	}
	return nil
}

// functionLayerResumeKey is a function layer's layerResumeKey, or "" when its
// inputs cannot be identified. The layer holds this release's runner and
// guest-init, which must match the runtime release the deployment is pinned
// to, so an imaged with others builds the layer again.
func (h *Handler) functionLayerResumeKey(app state.App, dep state.Deployment, runtime string, in rootfs.BuildInput) string {
	if h.layerReuse == nil {
		return ""
	}
	guestInit, initErr := h.guestInitDigests.digest(in.GuestInitPath)
	runner, runnerErr := h.guestInitDigests.digest(in.FunctionRunnerPath)
	if err := errors.Join(initErr, runnerErr); err != nil {
		h.log.Warn("imaged: function layer retry key", "app", app.Slug, "err", err)
		return ""
	}
	return h.layerResumeKey(app, layerReuseInputs{kind: "function", accountID: app.AccountID, imageDigest: dep.ID, runtime: runtime,
		startCommand: runner + " " + dep.Handler, manifest: in.Manifest, guestInitDigest: guestInit, plan: in.Plan}, in.StorageKey)
}

// runnerPathFor returns the wired static-binary path for the runtime, or ""
// when nothing was wired. Empty string is the fail-loud signal — callers
// must transition the deployment to failed before building.
func (h *Handler) runnerPathFor(runtime string) string {
	// binary shares the go124 runner (ADR-987).
	runtime = api.FunctionBaseRuntime(runtime)
	switch runtime {
	case RuntimeNode22:
		return h.functionRunnerNode22Path
	case RuntimePython312:
		return h.functionRunnerPython312Path
	case RuntimeGo124:
		return h.functionRunnerGo124Path
	case RuntimeGo124Alpine:
		return h.functionRunnerGo124AlpinePath
	case RuntimeNode24:
		return h.functionRunnerNode24Path
	case RuntimePython313:
		return h.functionRunnerPython313Path
	}
	return ""
}

// runtimeToEnvSuffix maps a runtime identifier to its env-var suffix so the
// fail-loud error message names the operator-facing knob (e.g. NODE22 for
// FAAS_FUNCTION_RUNNER_NODE22).
func runtimeToEnvSuffix(runtime string) string {
	runtime = api.FunctionBaseRuntime(runtime)
	switch runtime {
	case RuntimeNode22:
		return "NODE22"
	case RuntimePython312:
		return "PYTHON312"
	case RuntimeGo124:
		return "GO124"
	case RuntimeGo124Alpine:
		return "GO124_ALPINE"
	case RuntimeNode24:
		return "NODE24"
	case RuntimePython313:
		return "PYTHON313"
	}
	return runtime
}

// manifestFromImageConfig maps an OCI ImageConfig to an api.AppManifest.
// Per ADR-136 §Decision 1-4, the conversion honours the full OCI image-
// config shape: Entrypoint+Cmd combined per OCI semantics, User preserved
// (numeric-only today; named-user resolution lands in M-3), Healthcheck /
// StopSignal / StopGracePeriod surfaced onto the manifest. The function
// delegates the shape derivation to oci.ManifestFromConfig so the registry
// path (handler) and the local-OCI build path (local_oci.go) share the
// exact same projection + the same ErrImageManifestInvalid failure mode.
//
// ADR-051 Phase 4 (characterization boot): the App path must default
// Port + Healthz and inject PORT into Env so the in-guest probe
// (guest/init/{characterize,portnorm}_linux.go) sees a known listening
// port and the app listens on the selected serving port. Without these
// defaults, the port normalization ladder in portnorm_linux.go must fall
// through to the userspace forwarder on every first wake, which the architecture
// avoids (ADR-051 §"Consequences"). Customer-pinned values in
// cfg.Port / cfg.Env["PORT"] survive this seeding (last-write-wins
// is the customer's call).
func manifestFromImageConfig(cfg oci.ImageConfig) (api.AppManifest, error) {
	manifest, err := oci.ManifestFromConfig(oci.Config{
		Env:                   cloneEnvMap(cfg.Env),
		Entrypoint:            append([]string(nil), cfg.Entrypoint...),
		Cmd:                   append([]string(nil), cfg.Cmd...),
		WorkingDir:            cfg.WorkingDir,
		User:                  oci.ImageProcessUser(cfg.User),
		ExposedPorts:          cfg.ExposedPorts,
		Healthcheck:           cfg.Healthcheck,
		StopSignal:            cfg.StopSignal,
		SecretReloadSignal:    cfg.SecretReloadSignal,
		SecretReloadReadiness: cfg.SecretReloadReadiness,
		StopGracePeriodS:      cfg.StopGracePeriodS,
	})
	if err != nil {
		return api.AppManifest{}, err
	}
	// Containerised-defaults overlay (ADR-051 Phase 4) — applied
	// AFTER oci.ManifestFromConfig so the default seed wins on the
	// fields the customer didn't pin (Healthz, Env["PORT"]) and
	// doesn't overwrite Customer-supplied OCI values (env flattening
	// has already turned `Env` into a map by this point, so PORT
	// can be checked with `_, set := manifest.Env["PORT"]`).
	applyContainerDefaults(&manifest)
	return manifest, nil
}

// applyContainerDefaults seeds the platform-default Healthz path
// (ADR-051 §"Consequences") and the effective PORT env var when the
// customer didn't pin them. Lives here so both the registry pull
// path (manifestFromImageConfig) and the local OCI build path
// (buildLocalOCIAppLayer in local_oci.go) share the exact same
// seeding rule — the F8 fixup consolidates what was duplicated.
func applyContainerDefaults(m *api.AppManifest) {
	applyContainerHealthDefault(m)
	applyContainerEnvDefaults(m)
}

func applyContainerHealthDefault(m *api.AppManifest) {
	if m.Healthz == "" {
		m.Healthz = defaultHealthzPath
	}
}

func applyContainerEnvDefaults(m *api.AppManifest) {
	if m.Env == nil {
		m.Env = make(map[string]string, 1)
	}
	if _, set := m.Env["PORT"]; !set {
		m.Env["PORT"] = strconv.Itoa(m.EffectivePort())
	}
}

// cloneEnvMap returns a defensive copy of the env map. The caller
// (manifestFromImageConfig, handleDeployment) may apply per-deploy
// overrides without mutating the shared ImageConfig the puller
// returned. Renamed from cloneEnv at the F8 fixup — "Env" was too
// generic once oci.Config.Env became a map (no slice to clone from).
func cloneEnvMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// layersAsReaders returns a fresh []io.Reader borrowing each ReadCloser's
// Read side. The rootfs.Builder consumes via Read; the defer in the caller
// still owns the Close side. Treating the same ReadCloser as both a Reader
// (to Builder) and a Closer (in defer) is the streaming idiom Builder.Build
// already expects — BuildInput.Layers is []io.Reader.
func layersAsReaders(rcs []io.ReadCloser) []io.Reader {
	out := make([]io.Reader, len(rcs))
	for i, rc := range rcs {
		out[i] = rc
	}
	return out
}

// handleSnapshotWritten records the snapshot row schedd's Prime/Park produced,
// then enters the shared deployment activation path. imaged remains the sole
// writer to both snapshots and the deployment live transition.
func (h *Handler) handleSnapshotWritten(ctx context.Context, p snapshotWrittenPayload) error {
	return h.handleDeploymentActivation(ctx, p, nil)
}

// handleDeploymentReady activates worker/job deployments and the explicitly
// authorized ephemeral-secret path without inventing a snapshot. Workers prove
// readiness with a matching RUNNING instance; jobs are artifact-only at deploy
// time so user code runs exactly once per invocation.
func (h *Handler) handleDeploymentReady(ctx context.Context, p deploymentReadyPayload) error {
	return h.handleDeploymentActivation(ctx, snapshotWrittenPayload{}, &p)
}

func hasEphemeralSecretForDeployment(ctx context.Context, store state.Store, app state.App, dep state.Deployment) (bool, error) {
	values, err := store.RuntimeAppValuesForDeployment(ctx, app.AccountID, app.ID, dep.ID)
	if err != nil {
		return false, err
	}
	if values.AccountID != app.AccountID || values.AppID != app.ID || values.DeploymentID != dep.ID {
		return false, state.ErrConflict
	}
	for _, secret := range values.Secrets {
		if secret.SecretClass == state.SecretClassEphemeral {
			return true, nil
		}
	}
	return false, nil
}

// noSnapshotProofLost handles a deployment_ready whose STOPPED-instance proof
// no longer holds. Before its hosting smoke began, that is the proof's own
// error, as always. Once the smoke began (ADR-20261219120000), retries come
// only by redelivery, and each re-checks the proof: a proof lost meanwhile
// would leave the deployment snapshotting for good, its verification
// deadline never read. It fails the deployment instead, as an unavailable
// verification; a redeploy proves a fresh instance.
func (h *Handler) noSnapshotProofLost(ctx context.Context, dep state.Deployment, proofErr error) error {
	if !state.DeploymentHostingVerificationPending(dep) {
		return proofErr
	}
	detail := "hosting verification unavailable: the deployment's readiness proof no longer holds; redeploy to verify a fresh instance (" + proofErr.Error() + ")"
	if _, err := h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeDeploymentVerificationUnavailable, detail); err != nil {
		if errors.Is(err, state.ErrDeploymentActivationStale) {
			return nil
		}
		return fmt.Errorf("imaged: fail deployment whose readiness proof was lost: %w", err)
	}
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
	return nil
}

func (h *Handler) rejectEphemeralSnapshot(ctx context.Context, candidate snapshotWrittenPayload, stored state.Snapshot, policyErr error) error {
	// If this notification already inserted its candidate row, make that row
	// unusable before removing its objects. For an older conflicting row, stale
	// it and leave physical cleanup to the normal retention job.
	rowSafe := stored.ID == ""
	if stored.ID != "" {
		if err := h.store.MarkSnapshotStale(ctx, stored.ID); err == nil {
			rowSafe = true
		} else {
			h.log.Error("imaged: stale snapshot after ephemeral-policy race", "snapshot_id", stored.ID, "err", err)
		}
		if stored.StorageKey == candidate.StorageKey {
			if _, err := h.store.DeleteSnapshotsByID(ctx, []string{stored.ID}); err == nil {
				rowSafe = true
			} else {
				h.log.Error("imaged: delete ephemeral snapshot row", "snapshot_id", stored.ID, "err", err)
			}
		}
	}
	if state.IsSnapshotCaptureKey(candidate.StorageKey) {
		h.deleteSnapshotPair(ctx, state.Snapshot{StorageKey: candidate.StorageKey})
	}
	if !rowSafe {
		if policyErr != nil {
			return fmt.Errorf("imaged: ephemeral-secret snapshot cleanup could not make row %s unusable: %w", stored.ID, policyErr)
		}
		return fmt.Errorf("imaged: ephemeral-secret snapshot cleanup could not make row %s unusable", stored.ID)
	}
	if policyErr != nil {
		return fmt.Errorf("imaged: recheck snapshot retention policy: %w", policyErr)
	}
	return fmt.Errorf("imaged: refusing snapshot publication for deployment %s with ephemeral secrets", candidate.DeploymentID)
}

// handleDeploymentActivation is the common post-readiness deployment gate.
// snapshot is populated for request/service flows; ready is populated for the
// non-snapshot worker/job flows. Exactly one input must be present.
func (h *Handler) handleDeploymentActivation(ctx context.Context, snapshot snapshotWrittenPayload, ready *deploymentReadyPayload) (err error) {
	input, phase := "snapshot", "evidence"
	if ready != nil {
		input = "ready"
	}
	defer func() { h.postCaptureMetrics.observeAttempt(ctx, input, phase, err) }()
	deploymentID := snapshot.DeploymentID
	if ready != nil {
		deploymentID = ready.DeploymentID
	}
	if deploymentID == "" {
		return errors.New("imaged: deployment activation missing deployment_id")
	}
	locker, ok := h.store.(state.DeploymentActivationLocker)
	if !ok {
		if h.nodeName != "" {
			return errors.New("imaged: deployment activation requires a fleet-wide store lock")
		}
	} else {
		release, lockErr := locker.AcquireDeploymentActivationLock(ctx, deploymentID)
		if lockErr != nil {
			return fmt.Errorf("imaged: acquire deployment activation lock: %w", lockErr)
		}
		defer release(ctx)
	}
	dep, err := h.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return fmt.Errorf("imaged: load deployment: %w", err)
	}
	if ready == nil && (dep.Status == state.DeployFailed || dep.Status == state.DeployCancelled) {
		// Failed/cancelled attempts cannot publish or read runtime values. Ack
		// their outbox redelivery before policy lookup, preserving referenced
		// artifacts while discarding an unused modern capture.
		h.log.Info("imaged: snapshot publication skipped for inactive deployment", "deployment_id", dep.ID, "status", dep.Status)
		return h.discardStaleSnapshotCapture(ctx, state.Snapshot{DeploymentID: dep.ID, StorageKey: snapshot.StorageKey, Tier: snapshot.Tier})
	}
	if ready == nil && dep.DeletedAt != nil {
		// A deleted stage cannot resolve runtime policy from its replacement.
		// Discard this unreferenced capture before attempting that lookup.
		if err := h.discardStaleSnapshotCapture(ctx, state.Snapshot{DeploymentID: dep.ID, StorageKey: snapshot.StorageKey, Tier: snapshot.Tier}); err != nil {
			return err
		}
		return fmt.Errorf("imaged: snapshot deployment was deleted: %w", state.ErrNotFound)
	}
	if dep.EnvironmentWorkloadHeld() {
		return fmt.Errorf("imaged: %w: environment workload graph is not qualified", state.ErrInvalidArgument)
	}
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return fmt.Errorf("imaged: load app for deployment activation: %w", err)
	}
	if dep.Status != state.DeployLive && !dep.Status.IsTerminal() {
		valuesStore, ok := h.store.(state.RuntimeAppValuesStore)
		if !ok {
			return errors.New("imaged: deployment activation requires runtime configuration values")
		}
		values, err := valuesStore.RuntimeAppValuesForDeployment(ctx, app.AccountID, dep.AppID, dep.ID)
		if err != nil {
			return fmt.Errorf("imaged: load snapshot activation inputs: %w", err)
		}
		ctx, err = state.WithDeploymentActivationAttempt(ctx, dep, values)
		if err != nil {
			return fmt.Errorf("imaged: bind snapshot activation attempt: %w", err)
		}
	}

	// noSnapshotHTTP marks a deployment_ready activation of a request or
	// service deployment with no snapshot (ephemeral secrets, or a failed
	// prime capture): it is verified like a snapshot candidate.
	noSnapshotHTTP := false
	if ready != nil {
		if dep.Status.IsTerminal() && len(dep.APIHostingReceipt) > 0 {
			// ADR-20261219120000: its hosting smoke already failed it and
			// recorded why. A redelivery has nothing left to decide; erroring
			// would only redeliver it again until the retry cap.
			h.log.Info("imaged: deployment_ready skipped for a deployment its hosting smoke failed",
				"deployment_id", dep.ID, "status", dep.Status)
			return nil
		}
		if dep.Status != state.DeploySnapshotting && dep.Status != state.DeployLive {
			return fmt.Errorf("imaged: deployment_ready cannot activate deployment in %q", dep.Status)
		}
		mode := app.Manifest.ExecutionMode
		if mode == "" {
			mode = api.ExecutionModeRequest
		}
		if ready.ExecutionMode != mode {
			return fmt.Errorf("imaged: deployment_ready mode mismatch: payload=%q app=%q", ready.ExecutionMode, mode)
		}
		switch ready.NoSnapshotReason {
		case "rehearsal_cold_start":
			if err := h.validateColdStartActivation(ctx, app, dep, *ready); err != nil {
				return err
			}
		case state.EnvironmentBranchActivationReason:
			if err := h.validateEnvironmentBranchActivation(ctx, dep, *ready, mode); err != nil {
				return err
			}
		case state.DeveloperPrimeActivationReason:
			if dep.Status == state.DeployLive {
				return nil
			}
			ctx, err = h.developerPrimeActivation(ctx, app, dep, *ready, mode)
			if err != nil {
				return err
			}
		default:
			switch mode {
			case api.ExecutionModeWorker:
				if ready.NoSnapshotReason != "" {
					return errors.New("imaged: worker deployment_ready must not carry no_snapshot_reason")
				}
				if ready.InstanceID == "" {
					return errors.New("imaged: worker deployment_ready missing instance_id")
				}
				if dep.Status == state.DeployLive {
					return nil
				}
				ins, instanceErr := h.store.InstanceByID(ctx, ready.InstanceID)
				if instanceErr != nil {
					return fmt.Errorf("imaged: load ready worker instance: %w", instanceErr)
				}
				if ins.AppID != dep.AppID || ins.DeploymentID != dep.ID ||
					ins.Mode != string(state.InstanceModeWorker) || ins.State != string(state.StateRunning) {
					return fmt.Errorf("imaged: worker readiness proof does not match a running worker instance")
				}
				ctx, err = state.WithWorkerDeploymentActivation(ctx, dep, ins.ID)
				if err != nil {
					return err
				}
			case api.ExecutionModeJob:
				if ready.NoSnapshotReason != "" {
					return errors.New("imaged: job deployment_ready must not carry no_snapshot_reason")
				}
				if ready.InstanceID != "" {
					return errors.New("imaged: job deployment_ready must not carry instance_id")
				}
				if dep.Status == state.DeployLive {
					return nil
				}
			case api.ExecutionModeRequest, api.ExecutionModeService:
				// Both reasons prove a healthy boot with a STOPPED instance:
				// one retired before capture for its ephemeral secrets, one
				// whose capture failed (deploy-path review P13, ADR-005).
				if ready.NoSnapshotReason != "ephemeral_secret" && ready.NoSnapshotReason != state.SnapshotPrimeCaptureFailedReason {
					return fmt.Errorf("imaged: %s deployment_ready requires snapshot activation unless an authorized ephemeral-secret or failed-capture proof is supplied", mode)
				}
				if ready.InstanceID == "" {
					return fmt.Errorf("imaged: %s ephemeral-secret readiness missing instance_id", mode)
				}
				if dep.Status == state.DeployLive {
					return nil
				}
				ins, instanceErr := h.store.InstanceByID(ctx, ready.InstanceID)
				if instanceErr != nil {
					return h.noSnapshotProofLost(ctx, dep, fmt.Errorf("imaged: load ready ephemeral-secret instance: %w", instanceErr))
				}
				wantMode := state.InstanceModeNormal
				if mode == api.ExecutionModeService {
					wantMode = state.InstanceModeService
				}
				if ins.AppID != dep.AppID || ins.DeploymentID != dep.ID ||
					ins.Mode != string(wantMode) || ins.State != string(state.StateStopped) {
					return h.noSnapshotProofLost(ctx, dep, fmt.Errorf("imaged: ephemeral-secret readiness proof does not match a stopped %s instance", mode))
				}
				ctx, err = state.WithEphemeralDeploymentActivation(ctx, dep, ins)
				if err != nil {
					return err
				}
				// ADR-20261219120000: a public request or service deployment
				// that goes live without a snapshot gets the same public hosting
				// smoke and receipt as a snapshot candidate. The gateway cold
				// boots its one deployment-scoped instance for the probe.
				noSnapshotHTTP = true
			default:
				return fmt.Errorf("imaged: execution mode %q requires snapshot activation unless authorized ephemeral-secret readiness is supplied", mode)
			}
		}
	}

	if ready == nil {
		if err := h.verifyStandardSnapshotWritten(ctx, app, dep, snapshot); err != nil {
			return err
		}
		// The scheduler checks this before capture, but secrets may be
		// reclassified while vmmd is writing or publishing the artifact. Keep
		// imaged's sole snapshot-row writer as the final fail-closed fence.
		ephemeral, secretErr := hasEphemeralSecretForDeployment(ctx, h.store, app, dep)
		if secretErr != nil {
			h.ops.RecordSnapshotPublication(snapshot.Tier, wire.SnapshotPublicationPolicyError)
			return h.rejectEphemeralSnapshot(ctx, snapshot, state.Snapshot{}, secretErr)
		}
		if ephemeral {
			h.ops.RecordSnapshotPublication(snapshot.Tier, wire.SnapshotPublicationRejectedEphemeral)
			return h.rejectEphemeralSnapshot(ctx, snapshot, state.Snapshot{}, nil)
		}

		// Firecracker restore requires the memory artifact to match the VM's
		// configured RAM exactly. An app update can race a snapshot notification,
		// so validate again at the sole snapshot-row writer rather than relying
		// only on schedd's pre-capture check. Zero is retained for legacy writers
		// that did not report mem_bytes.
		sidecarRAMs, ramErr := h.store.DeploymentSidecarRAMs(ctx, dep.ID)
		if ramErr != nil {
			h.ops.RecordSnapshotPublication(snapshot.Tier, wire.SnapshotPublicationPolicyError)
			return fmt.Errorf("imaged: load companion RAM for deployment %s: %w", dep.ID, ramErr)
		}
		expectedRAMMB := api.BillableRAMMBWithSidecars(app.RAMMB, sidecarRAMs) - api.PerVMOverheadMB
		expectedMemBytes := int64(expectedRAMMB) << 20
		if snapshot.MemBytes > 0 && expectedRAMMB > 0 && snapshot.MemBytes != expectedMemBytes {
			h.ops.RecordSnapshotPublication(snapshot.Tier, wire.SnapshotPublicationRejectedRAM)
			if state.IsSnapshotCaptureKey(snapshot.StorageKey) {
				h.deleteSnapshotPair(ctx, state.Snapshot{StorageKey: snapshot.StorageKey})
			}
			return fmt.Errorf("imaged: snapshot RAM mismatch: deployment %s has %d bytes, app requires %d",
				snapshot.DeploymentID, snapshot.MemBytes, expectedMemBytes)
		}

		snap := state.Snapshot{
			DeploymentID:                    snapshot.DeploymentID,
			FCVersion:                       snapshot.FCVersion,        // pins Firecracker restore compatibility (ADR-005)
			BaseImageVersion:                snapshot.BaseImageVersion, // pins H2C runner/base compatibility
			CPUTemplate:                     snapshot.CPUTemplate,      // pins CPU restore compatibility (ADR-20261024225612)
			CPUModel:                        snapshot.CPUModel,
			StorageKey:                      snapshot.StorageKey, // see snapshotWrittenPayload.StorageKey
			MemBytes:                        snapshot.MemBytes,
			DiskBytes:                       snapshot.VMStateBytes,
			StoredBytes:                     snapshot.StoredBytes,
			ApplicationStandardCaptureToken: snapshot.ApplicationStandardCaptureToken,
			// ADR-20261110210000 slice 3d-3: a snapshot sealed at the source.
			SealedKey:       snapshot.SealedKey,
			SealedCaptureID: snapshot.SealedCaptureID,
			// Tier (issue #470 / PR #470-FU-B). Empty payload falls
			// back to "init" (the DB column default and the legacy
			// pre-#470 behaviour); warm-tier rows are only ever
			// written by schedd's captureWarmSnapshot path
			// (PR #470-FU-A), which is the only flow that knows the
			// framework-ready signal has actually fired.
			Tier: snapshot.Tier,
		}
		stored, createErr := h.store.PublishSnapshotIfRuntimeFresh(ctx, snap, snapshot.SourceInstanceID, snapshot.SourceStartedAt)
		created := createErr == nil
		if errors.Is(createErr, state.ErrSnapshotRuntimeStale) || errors.Is(createErr, state.ErrDeploymentActivationStale) {
			h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationStaleConfig)
			h.log.Info("imaged: discarded stale snapshot capture", "deployment", snapshot.DeploymentID,
				"source_instance", snapshot.SourceInstanceID, "tier", snap.Tier)
			return h.discardStaleSnapshotCapture(ctx, snap)
		}
		if createErr != nil {
			if !errors.Is(createErr, state.ErrConflict) {
				h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationWriteError)
				return fmt.Errorf("imaged: create snapshot: %w", createErr)
			}
			// The conflicting row is this capture's CPU platform's live row
			// (ADR-20261024225612 amendment 1): other platforms keep theirs.
			stored, createErr = liveSnapshotOnPlatform(ctx, h.store, snapshot.DeploymentID, snap.Tier, snap.CPUPlatform())
			if createErr != nil {
				h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationWriteError)
				return fmt.Errorf("imaged: load existing snapshot: %w", createErr)
			}
			// A live row without its writable drive (a legacy capture) can
			// never be restored. Keeping it and discarding this capture would
			// leave the deployment cold-booting on every wake, so retire it
			// and publish the new capture instead.
			//
			// The same holds for a live row of another Firecracker version
			// (ADR-1344 §6): no fleet-wide sweep retires it any more, and
			// the node that just captured cannot restore it, so the newer
			// capture replaces it.
			unrestorable := state.SnapshotDriveKey(stored) == ""
			otherFC := snap.FCVersion != "" && stored.FCVersion != snap.FCVersion
			// A managed cache's capture holds its data, so the newest one
			// always replaces the live row (ADR-20261116192126).
			cacheCapture := h.isManagedCacheDeployment(ctx, snapshot.DeploymentID)
			if cacheCapture && !unrestorable && !otherFC && state.SnapshotDriveKey(snap) != "" {
				// Swap in one transaction: a wake between a retire and a
				// separate publish found no row and cold-booted the cache
				// empty (native run redis-20261118T230904).
				replaced := stored.ID
				stored, createErr = h.store.PublishSnapshotIfRuntimeFresh(state.WithReplacedSnapshot(ctx, replaced), snap, snapshot.SourceInstanceID, snapshot.SourceStartedAt)
				if errors.Is(createErr, state.ErrSnapshotRuntimeStale) || errors.Is(createErr, state.ErrDeploymentActivationStale) {
					h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationStaleConfig)
					h.log.Info("imaged: discarded stale managed cache capture", "deployment", snapshot.DeploymentID,
						"source_instance", snapshot.SourceInstanceID, "tier", snap.Tier)
					return h.discardStaleSnapshotCapture(ctx, snap)
				} else if createErr != nil {
					h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationWriteError)
					return fmt.Errorf("imaged: replace managed cache snapshot %s: %w", replaced, createErr)
				}
				h.log.Info("imaged: managed cache capture replaced the live snapshot",
					"deployment", snapshot.DeploymentID, "tier", snap.Tier, "replaced", replaced, "snapshot", stored.ID)
				created = true
			} else if (unrestorable || otherFC) && state.SnapshotDriveKey(snap) != "" {
				if markErr := h.store.MarkSnapshotStale(ctx, stored.ID); markErr != nil {
					h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationWriteError)
					return fmt.Errorf("imaged: retire unrestorable snapshot %s: %w", stored.ID, markErr)
				}
				h.log.Info("imaged: retired unrestorable snapshot for a new capture",
					"deployment", snapshot.DeploymentID, "tier", snap.Tier, "retired", stored.ID,
					"missing_drive", unrestorable, "retired_fc_version", stored.FCVersion,
					"capture_fc_version", snap.FCVersion)
				retired := stored.ID
				if stored, createErr = h.store.PublishSnapshotIfRuntimeFresh(ctx, snap, snapshot.SourceInstanceID, snapshot.SourceStartedAt); errors.Is(createErr, state.ErrSnapshotRuntimeStale) || errors.Is(createErr, state.ErrDeploymentActivationStale) {
					h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationStaleConfig)
					h.log.Info("imaged: discarded stale snapshot capture after retirement", "deployment", snapshot.DeploymentID,
						"source_instance", snapshot.SourceInstanceID, "tier", snap.Tier)
					return h.discardStaleSnapshotCapture(ctx, snap)
				} else if createErr != nil {
					h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationWriteError)
					return fmt.Errorf("imaged: create snapshot after retiring %s: %w", retired, createErr)
				}
				created = true
			}
		}
		// Close the reclassification race around publication. If an
		// ephemeral class write landed after the precheck, its app-wide stale
		// update may have run before this candidate row existed. Re-read after
		// publication and retire either this row or a conflicting old row.
		ephemeral, policyErr := hasEphemeralSecretForDeployment(ctx, h.store, app, dep)
		if policyErr != nil || ephemeral {
			if policyErr != nil {
				h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationPolicyError)
			} else {
				h.ops.RecordSnapshotPublication(snap.Tier, wire.SnapshotPublicationRejectedEphemeral)
			}
			return h.rejectEphemeralSnapshot(ctx, snapshot, stored, policyErr)
		}
		if created {
			h.ops.RecordSnapshotPublication(stored.Tier, wire.SnapshotPublicationPublished)
			if stored.StorageKey == snapshot.StorageKey && h.isManagedCacheDeployment(ctx, snapshot.DeploymentID) {
				h.publishManagedCacheCapture(ctx, stored, snapshot.SourceInstanceID)
			}
		} else {
			h.ops.RecordSnapshotPublication(stored.Tier, wire.SnapshotPublicationDuplicate)
		}
		if stored.StorageKey != snapshot.StorageKey && state.IsSnapshotCaptureKey(snapshot.StorageKey) {
			// A second capture can finish before the first notification is read.
			// Keep the already-published pair and discard only this unused one.
			h.log.Info("imaged: discarded capture; deployment already has a live snapshot",
				"deployment", snapshot.DeploymentID, "tier", snap.Tier, "kept", stored.ID)
			h.deleteSnapshotPair(ctx, state.Snapshot{StorageKey: snapshot.StorageKey})
		}
		if snapshot.NodeID != "" && stored.StorageKey == snapshot.StorageKey {
			if origins, ok := h.store.(state.SnapshotOriginStore); ok {
				if originErr := origins.RecordSnapshotOrigin(ctx, stored.ID, snapshot.NodeID); originErr != nil {
					// Origin metadata improves locality but is not the blob's
					// source of truth. Keep the deployment live if an older
					// compute_nodes row or a transient DB issue blocks it.
					h.log.Warn("imaged: record snapshot origin failed", "snapshot_id", stored.ID, "node_id", snapshot.NodeID, "err", originErr)
				}
			}
		}

		// Warm snapshots are a scale-in optimization for a deployment that is
		// already serving. Recording the artifact is the entire state
		// transition: promotion, public smoke, rollout stages, and traffic were
		// completed by the original init snapshot. Re-entering those gates here
		// lets an ordinary idle park demote a healthy deployment long after its
		// release. The early return is also multi-subscriber safe because
		// PublishSnapshotIfRuntimeFresh collapses duplicate publications above.
		if stored.Tier == state.SnapshotTierWarm {
			if created && h.audit != nil {
				h.audit.Emit(ctx, "app.warm_snapshot_promoted", &app.AccountID, map[string]any{
					"app_id":                     app.ID,
					"deployment_id":              dep.ID,
					"snapshot_id":                stored.ID,
					"warm_min_requests":          snapshot.WarmMinRequests,
					"warm_min_ms":                snapshot.WarmMinMs,
					"request_count":              snapshot.RequestCount,
					"framework_ready_to_park_ms": snapshot.ReadyToParkMs,
					"mem_bytes":                  stored.MemBytes,
					"tier":                       stored.Tier,
				})
			}
			h.log.Debug("imaged: recorded warm snapshot without deployment activation",
				"deployment_id", dep.ID, "snapshot_id", stored.ID)
			return nil
		}

		// snapshot_written is durably replayed. Once the init notification has
		// already activated this deployment, a redelivery must not rerun smoke,
		// rewrite its hosting receipt, or republish terminal lifecycle events.
		if dep.Status == state.DeployLive {
			h.log.Debug("imaged: snapshot activation already complete", "deployment_id", dep.ID)
			return nil
		}
		// A terminal deployment cannot become live, so a redelivered
		// activation has nothing left to verify. Before this guard, a failed
		// smoke marked the deployment failed and returned an error; the outbox
		// then redelivered for minutes, and every redelivery smoked a failed
		// candidate that schedd refuses to wake, producing hundreds of 429s that
		// the pressure rebalancer read as load.
		if dep.Status.IsTerminal() {
			h.log.Info("imaged: snapshot activation skipped for terminal deployment",
				"deployment_id", dep.ID, "status", dep.Status)
			return nil
		}
	}

	phase = "dependency"
	if stop, gateErr := h.gateProjectDependencyActivation(ctx, dep); stop || gateErr != nil {
		return gateErr
	}
	if stop, gateErr := h.gateAgentTests(ctx, dep); stop || gateErr != nil {
		return gateErr
	}
	phase = "verification"
	if dep.BypassesBuildCache() {
		if err := h.verifyCleanRebuild(ctx, dep); err != nil {
			return err
		}
	}
	// Snapshot candidates are verified through the gateway's authenticated,
	// deployment-pinned smoke path before the live pointer moves. Keeping the
	// predecessor live during this phase is the zero-downtime boundary: a slow
	// candidate restore or failed smoke cannot remove the serving revision.
	var hostingApp state.App
	verificationStarted := time.Now()
	stagedResponseRequired := dep.StagedResponsePath() != ""
	previewResponseRequired := dep.PreviewResponseContractSHA() != ""
	smokeRequired := h.hostingSmokeRequired || stagedResponseRequired || previewResponseRequired || (ready == nil && dep.CanaryTotalSteps > 0)
	verifiedLikeSnapshot := ready == nil || noSnapshotHTTP
	hostingReceiptEnabled := stagedResponseRequired || previewResponseRequired || (verifiedLikeSnapshot && (h.hostingSmoke != nil || smokeRequired))
	if _, ok := h.store.(state.DeploymentHostingReceiptStore); verifiedLikeSnapshot && ok {
		hostingReceiptEnabled = true
	}
	if hostingReceiptEnabled {
		var appErr error
		hostingApp, appErr = state.AppForDeployment(ctx, h.store, dep)
		if appErr != nil {
			return fmt.Errorf("imaged: load app for hosting receipt: %w", appErr)
		}
	}

	// ADR-121: evaluate the proposed customer-facing OpenAPI surface before
	// the deployment becomes routable. The gate is dark-launched by default;
	// when enabled, a production breaking change is a normal deployment
	// failure with a stable error code and an audit record.
	if contractErr := h.checkAPIContract(ctx, dep); contractErr != nil {
		var gateErr *openapidiff.GateError
		code := api.CodeCapacity
		if errors.As(contractErr, &gateErr) {
			code = api.CodeAPIContractBreakingChange
		}
		detail := contractErr.Error()
		_, markErr := h.store.SetDeploymentFailed(ctx, dep.ID, code, detail)
		if errors.Is(markErr, state.ErrDeploymentActivationStale) {
			return nil
		}
		if markErr != nil {
			h.log.Warn("api contract gate: mark deployment failed", "deployment_id", dep.ID, "err", markErr)
		}
		if h.audit != nil {
			h.audit.Emit(ctx, "deployment.api_contract_blocked", &app.AccountID, map[string]any{
				"app_id": app.ID, "deployment_id": dep.ID, "scope": dep.Scope,
				"code": code, "detail": detail,
			})
		}
		return fmt.Errorf("imaged: api contract gate: %w", contractErr)
	}

	// Remember the current same-scope deployment. After the candidate passes
	// smoke, MarkDeploymentLive atomically supersedes this row; only then may
	// schedd drain its serving instances.
	var previousLiveID string
	if previous, liveErr := h.store.LiveDeploymentForScope(ctx, dep.AppID, dep.Scope); liveErr == nil {
		if previous.ID != dep.ID {
			previousLiveID = previous.ID
		}
	} else if !errors.Is(liveErr, state.ErrNotFound) {
		return fmt.Errorf("imaged: load current live deployment: %w", liveErr)
	}
	if hostingReceiptEnabled {
		if err := h.verifyHostingCandidate(ctx, hostingApp, dep, smokeRequired, verificationStarted); err != nil {
			if errors.Is(err, errHostingVerificationFinalized) {
				return nil
			}
			return err
		}
	}

	// The candidate is now hot and externally verified. Swap the live pointer
	// atomically, refresh gateway weights, and only then tell schedd that an
	// actually-superseded predecessor may be drained. Manual traffic splits and
	// canaries can keep the predecessor live, so confirm its durable state
	// instead of inferring it from the attempted promotion.
	phase = "promotion"
	checkedRollback := false
	if rollbacks, ok := h.store.(state.CheckedRollbackStore); ok {
		operation, err := rollbacks.CheckedRollbackForTarget(ctx, dep.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return fmt.Errorf("imaged: read checked rollback: %w", err)
		}
		checkedRollback = err == nil && operation.Status == "preparing"
	}
	// ADR-1446: a plain rollback (manual or first-wake 5xx auto-rollback)
	// deliberately activates an older revision. Like a checked rollback it
	// must skip the latest-revision fence and the source-branch freshness
	// check, which would otherwise supersede every rollback target.
	preparedRollback := false
	if !checkedRollback {
		if prepared, ok := h.store.(state.RollbackPreparedStore); ok {
			isPrepared, err := prepared.DeploymentRollbackPrepared(ctx, dep.ID)
			if err != nil && !errors.Is(err, state.ErrNotFound) {
				return fmt.Errorf("imaged: read rollback marker: %w", err)
			}
			checkedRollback, preparedRollback = isPrepared, isPrepared
		}
	}

	if h.validatorArtifactCheck != nil {
		if err := h.validatorArtifactCheck(ctx, dep.AppID, dep.ID); err != nil {
			return fmt.Errorf("imaged: validator artifact preflight: %w", err)
		}
	}

	var promoteErr error
	if !checkedRollback && dep.GitHubSourceRef != "" {
		stale, verifyErr := h.gitHubSourceRefIsStale(ctx, dep)
		if stale && verifyErr == nil {
			// A newer push of the branch already has its own deployment:
			// this one was overtaken, not broken. Failing it put a red
			// "faas / build" check on the older commit (deploy-path review
			// P11). Without a newer deployment the branch moved under a
			// one-off deploy, which still fails as stale.
			if superseded, err := h.supersedeOutpacedRelease(ctx, dep); err != nil {
				return err
			} else if superseded {
				return nil
			}
		}
		if stale || verifyErr != nil {
			code := api.CodeSourceRefStale
			detail := fmt.Sprintf("GitHub branch %q no longer points to deployment commit %s", dep.GitHubSourceRef, dep.CommitSHA)
			if verifyErr != nil {
				code = api.CodeSourceRefUnavailable
				detail = "could not verify GitHub source branch before promotion: " + verifyErr.Error()
			}
			if _, markErr := h.store.SetDeploymentFailed(ctx, dep.ID, code, detail); markErr != nil {
				if errors.Is(markErr, state.ErrDeploymentActivationStale) {
					return nil
				}
				return fmt.Errorf("imaged: mark unverified GitHub source ref failed: %w", markErr)
			}
			h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
			return nil
		}
	}
	if !checkedRollback {
		if frozen, err := h.refuseReleaseFrozenSinceDeploy(ctx, dep); err != nil || frozen {
			return err
		}
		if refused, err := h.refuseIngressMismatchSinceDeploy(ctx, app, dep); err != nil || refused {
			return err
		}
	}
	recovering, _ := ctx.Value(mcpTaskRecoveryContextKey{}).(bool)
	if !recovering {
		hold, err := h.store.MCPTaskPromotionHold(ctx, dep.ID)
		if err != nil {
			return fmt.Errorf("imaged: inspect MCP promotion hold: %w", err)
		}
		recovering = hold != nil
	}
	if recovering {
		promoteErr = h.store.MarkMCPTaskRecoveryDeploymentLive(ctx, dep.ID, !checkedRollback && dep.Kind.RequiresLatestRevision())
	} else if !checkedRollback && dep.Kind.RequiresLatestRevision() {
		promoteErr = h.store.MarkDeploymentLiveIfLatest(ctx, dep.ID)
	} else if preparedRollback {
		// The store rechecks the marker under its lock: a rollback withdrawn
		// since the read above (its receipt failed) must not cut over.
		promoteErr = h.store.MarkDeploymentLive(state.WithPreparedRollbackPromotion(ctx), dep.ID)
	} else {
		promoteErr = h.store.MarkDeploymentLive(ctx, dep.ID)
	}
	if errors.Is(promoteErr, state.ErrDeploymentActivationStale) {
		h.log.Info("imaged: activation verification belongs to an earlier attempt", "deployment_id", dep.ID)
		return nil
	}
	if errors.Is(promoteErr, state.ErrRollbackCrossesRelease) || errors.Is(promoteErr, state.ErrRollbackTargetDatabaseRestored) {
		code, detail := api.CodeRollbackCrossesRelease, "Release commands started after this rollback was reviewed. Review migration history and submit a new rollback with acknowledgement."
		if errors.Is(promoteErr, state.ErrRollbackTargetDatabaseRestored) {
			code, detail = api.CodeRollbackTargetDatabaseRestored, "This deployment's release command was undone by a database restore."
		}
		failed, err := h.store.SetDeploymentFailed(ctx, dep.ID, code, detail)
		if err != nil {
			return fmt.Errorf("imaged: record rollback release refusal: %w", err)
		}
		h.notifyDeploymentState(ctx, dep.AppID, dep.ID, failed.Status)
		return nil
	}
	if errors.Is(promoteErr, state.ErrDeploymentSuperseded) {
		h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeploySuperseded)
		return nil
	}
	if errors.Is(promoteErr, state.ErrMCPTaskCompatibilityGate) {
		problem := api.ErrMCPTaskCompatibilityGate(promoteErr.Error())
		recovery := state.MCPTaskPromotionRecovery{DeploymentID: dep.ID, NodeID: h.nodeName, Channel: db.NotifySnapshotWritten}
		var payloadErr error
		if ready != nil {
			recovery.Channel = db.NotifyDeploymentReady
			recovery.Payload, payloadErr = json.Marshal(ready)
		} else {
			recovery.Payload, payloadErr = json.Marshal(snapshot)
		}
		if payloadErr != nil {
			return fmt.Errorf("imaged: encode MCP task promotion recovery: %w", payloadErr)
		}
		if err := h.store.RecordMCPTaskPromotionHold(ctx, dep.ID, problem.Detail, recovery); err != nil {
			return fmt.Errorf("imaged: persist MCP task promotion hold: %w", err)
		}
	}
	if promoteErr != nil {
		var routeRemovalBlocker *state.RouteRemovalBlockedError
		if errors.As(promoteErr, &routeRemovalBlocker) {
			_, markErr := h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeRouteRemovalRequired, routeRemovalBlocker.Error())
			if errors.Is(markErr, state.ErrDeploymentActivationStale) {
				return nil
			}
			if markErr != nil {
				return fmt.Errorf("imaged: record route removal blocker: %w", markErr)
			}
			if h.audit != nil {
				h.audit.Emit(ctx, "deployment.route_removal_blocked", &app.AccountID, map[string]any{"app_id": app.ID, "deployment_id": dep.ID, "detail": routeRemovalBlocker.Reason})
			}
			h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployFailed)
			return fmt.Errorf("imaged: route removal policy: %w", promoteErr)
		}
		var dependencyBlocker *state.DependencyGateError
		if errors.As(promoteErr, &dependencyBlocker) {
			// Refresh the durable blocker after a dependency changed during
			// smoke, before finalizing the failed or deferred activation.
			if stop, gateErr := h.gateProjectDependencyActivation(ctx, dep); stop || gateErr != nil {
				return gateErr
			}
		}
		if stop, gateErr := h.handleProjectDependencyBlocker(ctx, dep, promoteErr); stop {
			return gateErr
		}
		return fmt.Errorf("imaged: mark live: %w", promoteErr)
	}
	phase = "finalize"
	h.notifyDeploymentRoute(ctx, dep.AppID, dep.ID)
	if previousLiveID != "" {
		previous, previousErr := h.store.DeploymentByID(ctx, previousLiveID)
		if previousErr != nil {
			h.log.Warn("mark live: reload predecessor failed",
				"deployment_id", dep.ID, "previous_deployment_id", previousLiveID, "err", previousErr)
		} else if previous.Status == state.DeploySuperseded {
			h.notifyDeploymentState(ctx, dep.AppID, previous.ID, state.DeploySuperseded)
		}
	}
	// ADR-117: close the readiness stage. Reload the row after MarkDeploymentLive
	// so a redelivered snapshot notification sees the stage projection another
	// activation may already have completed. The old code tested the stale
	// pre-promotion `dep.Status`, replaying snapshot_prepare → readiness and
	// producing warning-level "state: not found" noise on successful builds.
	current, currentErr := h.store.DeploymentByID(ctx, dep.ID)
	if currentErr != nil {
		h.log.Warn("mark live: reload stage state failed", "deployment_id", dep.ID, "err", currentErr)
		current = dep
	}
	currentStage := state.StageName("")
	if len(current.StageState) > 0 {
		var ss state.StageState
		if json.Unmarshal(current.StageState, &ss) == nil {
			currentStage = ss.Current
		}
	}
	var appended state.Deployment
	if currentStage == state.StageSnapshotPrepare {
		var serr error
		appended, serr = h.store.AppendDeploymentStage(ctx, dep.ID,
			state.StageSnapshotPrepare, state.StageReadiness, time.Now(), "")
		if serr != nil && !errors.Is(serr, state.ErrNotFound) {
			h.log.Warn("mark live: stage append failed",
				"deployment_id", dep.ID, "from", "snapshot_prepare", "to", "readiness", "err", serr)
		}
	} else if currentStage != state.StageReadiness && currentStage != "" {
		h.log.Debug("mark live: stage already advanced", "deployment_id", dep.ID, "current_stage", currentStage)
	}
	if h.ops != nil && len(appended.StageState) > 0 {
		var ss state.StageState
		if json.Unmarshal(appended.StageState, &ss) == nil && len(ss.History) > 0 {
			stage := ss.History[len(ss.History)-1]
			if stage.Name == state.StageSnapshotPrepare && stage.StartedAt != nil && stage.EndedAt != nil {
				duration := stage.EndedAt.Sub(*stage.StartedAt)
				h.ops.ObserveDeployStageDuration(string(state.StageSnapshotPrepare), "completed", duration)
				if ready == nil {
					h.ops.ObserveAPIHostingPhase(hostingFlowForApp(app), "boot", wire.APIHostingOutcomeComplete, duration)
				}
			}
		}
	}
	// PR-A review fix: now close the readiness stage so the
	// customer's ticker carries a duration_ms on the wire rather
	// than showing "Readiness passed" stuck on in_progress.
	var closed state.Deployment
	if currentStage == state.StageReadiness || len(appended.StageState) > 0 {
		var serr error
		closed, serr = h.store.CloseDeploymentStage(ctx, dep.ID, state.StageReadiness, time.Now())
		if serr != nil && !errors.Is(serr, state.ErrNotFound) {
			h.log.Warn("mark live: stage close failed",
				"deployment_id", dep.ID, "stage", "readiness", "err", serr)
		}
	}
	if h.ops != nil && len(closed.StageState) > 0 {
		var ss state.StageState
		if json.Unmarshal(closed.StageState, &ss) == nil && len(ss.History) > 0 {
			last := ss.History[len(ss.History)-1]
			if last.Name == state.StageReadiness && last.StartedAt != nil && last.EndedAt != nil {
				duration := last.EndedAt.Sub(*last.StartedAt)
				h.ops.ObserveDeployStageDuration(string(state.StageReadiness), "completed", duration)
				if ready == nil {
					h.ops.ObserveAPIHostingPhase(hostingFlowForApp(app), "readiness", wire.APIHostingOutcomeComplete, duration)
				}
			}
		}
		if ready == nil && state.IsDeveloperApp(app) {
			// The live notification is the route switch boundary for a
			// developer environment. There is no customer-derived label.
			h.ops.ObserveAPIHostingPhase(wire.APIHostingFlowDev, "route_switch", wire.APIHostingOutcomeComplete, 0)
		}
	}
	// Fan out only now that the receipt and readiness stage are durable. The
	// pre-smoke notification is route-only and carries no terminal status, so
	// CLI/SSE waiters cannot report success while verification is still running.
	h.notifyDeploymentState(ctx, dep.AppID, dep.ID, state.DeployLive)
	return nil
}

// A stale notification can be a replay of an already-published capture. Only
// remove immutable capture artifacts when no live row points at their key.
func (h *Handler) discardStaleSnapshotCapture(ctx context.Context, snap state.Snapshot) error {
	if !state.IsSnapshotCaptureKey(snap.StorageKey) {
		return nil
	}
	live, err := state.LiveSnapshotsForTier(ctx, h.store, snap.DeploymentID, snap.Tier)
	if err != nil {
		return fmt.Errorf("imaged: inspect stale capture before cleanup: %w", err)
	}
	for _, row := range live {
		if row.StorageKey == snap.StorageKey {
			return nil
		}
	}
	h.deleteSnapshotPair(ctx, snap)
	return nil
}

// liveSnapshotOnPlatform is the deployment's live row of tier on one CPU
// platform (ADR-20261024225612 amendment 1); ErrNotFound when there is none.
func liveSnapshotOnPlatform(ctx context.Context, store state.Store, deploymentID, tier, platform string) (state.Snapshot, error) {
	rows, err := state.LiveSnapshotsForTier(ctx, store, deploymentID, tier)
	if err != nil {
		return state.Snapshot{}, err
	}
	for _, row := range rows {
		if row.CPUPlatform() == platform {
			return row, nil
		}
	}
	return state.Snapshot{}, state.ErrNotFound
}

func (h *Handler) notifyDeploymentState(ctx context.Context, appID, deploymentID string, status state.DeploymentStatus) {
	if h.notif == nil {
		return
	}
	payload, _ := json.Marshal(struct {
		AppID        string `json:"app_id"`
		DeploymentID string `json:"deployment_id"`
		To           string `json:"to"`
		Status       string `json:"status"`
	}{AppID: appID, DeploymentID: deploymentID, To: deploymentID, Status: string(status)})
	if err := h.notif.Notify(ctx, db.NotifyDeploymentChanged, string(payload)); err != nil {
		h.log.Warn("imaged: notify deployment state", "deployment_id", deploymentID, "status", status, "err", err)
	}
}

func (h *Handler) notifyDeploymentRoute(ctx context.Context, appID, deploymentID string) {
	if h.notif == nil {
		return
	}
	payload, _ := json.Marshal(struct {
		Kind         string `json:"kind"`
		AppID        string `json:"app_id"`
		DeploymentID string `json:"deployment_id"`
	}{Kind: "candidate_route", AppID: appID, DeploymentID: deploymentID})
	if err := h.notif.Notify(ctx, db.NotifyDeploymentChanged, string(payload)); err != nil {
		h.log.Warn("imaged: notify candidate route", "deployment_id", deploymentID, "err", err)
	}
}

// handleSnapshotBootLegacy preserves the pre-checkpoint path for narrow stores. builderd
// has finished its build VM, stamped the OCI image tarball onto
// deployments.rootfs_path, and emitted NotifySnapshotBoot. imaged:
//
//   - redelivery-guards on the deployment status (no work past `building`),
//   - runs the same buildImageLayer path the image deploy uses — the OCI
//     tarball is consumed via rootfs.Builder,
//   - re-emits NotifySnapshotPrime for schedd to cold-boot + snapshot.
//
// The pre-image-deploy transitions (pending → building → imaging →
// snapshotting) are NOT walked here: by the time builderd fires the boot
// notification, apid has already advanced the row to `building` (apid's
// POST /v1/apps/{app}/deployments handler flips it). imaged picks up at
// `imaging` to keep the state-machine CHECK constraints happy.
func (h *Handler) handleSnapshotBootLegacy(ctx context.Context, p snapshotBootPayload) (err error) {
	if p.DeploymentID == "" {
		return errors.New("imaged: snapshot_boot missing deployment_id")
	}
	dep, err := h.store.DeploymentByID(ctx, p.DeploymentID)
	if err != nil {
		return fmt.Errorf("imaged: load deployment: %w", err)
	}
	switch dep.Status {
	case state.DeployPending, state.DeployBuilding:
		// proceed
	default:
		// Redelivery or out-of-order; bail silently.
		h.log.Info("imaged: snapshot_boot ignored",
			"deployment", p.DeploymentID, "status", dep.Status)
		return nil
	}
	// Builderd opens image_build immediately before VM/Railpack work. Cache
	// hits and legacy producers can still arrive at source_download or
	// dependency_restore; this handler opens image_build for those paths
	// before it assembles the final application layer.
	fromStage := state.StageDependencyRestore
	if len(dep.StageState) > 0 {
		var ss state.StageState
		if uerr := json.Unmarshal(dep.StageState, &ss); uerr == nil && ss.Current != "" {
			if ss.Current != state.StageDependencyRestore && ss.Current != state.StageSourceDownload && ss.Current != state.StageImageBuild {
				h.log.Warn("imaged: snapshot_boot precondition violated — unsupported active stage",
					"deployment", p.DeploymentID, "current_stage", ss.Current, "status", dep.Status)
				return fmt.Errorf("imaged: snapshot_boot precondition violated (current=%q, want dependency_restore, source_download, or image_build)", ss.Current)
			}
			fromStage = ss.Current
		}
	}
	if dep.RootfsPath == "" {
		// builderd hasn't stamped yet. Treat as a transient no-op rather
		// than failing the deployment — the subsequent NotifySnapshotBoot
		// redelivery will find a stamp. F-01.
		h.log.Warn("imaged: snapshot_boot skipped — rootfs_path empty; waiting on builderd",
			"deployment", p.DeploymentID)
		return nil
	}
	// A builder export is a durable handoff until SetDeploymentRootfs stamps
	// the final app layer. Hold a shared lease for the complete consume/publish
	// attempt so builderd's exclusive cleanup lease cannot race an OCI read.
	// ErrBusy is retryable: another imaged worker or a cleanup decision won the
	// race, and the 2s durable recovery loop will re-read the authoritative row.
	exportLease, isBuildExport, leaseErr := buildexport.AcquireArtifact(dep.RootfsPath)
	if errors.Is(leaseErr, buildexport.ErrBusy) {
		h.log.Info("imaged: snapshot_boot build export busy; deferring to recovery",
			"deployment", dep.ID, "artifact", dep.RootfsPath)
		return nil
	}
	if leaseErr != nil {
		_ = h.markDeployFailed(ctx, dep.ID, leaseErr, "open builder export handoff")
		return fmt.Errorf("imaged: acquire build export handoff: %w", leaseErr)
	}
	if isBuildExport {
		defer func() {
			if closeErr := exportLease.Close(); closeErr != nil {
				h.log.Warn("imaged: release build export lease", "deployment", dep.ID, "err", closeErr)
			}
		}()
	}
	// Cache hits arrive through a deployment-specific hard link. Keep it for
	// crash recovery while this handler runs, then remove it only after the
	// deployment row has stopped referencing the handoff (or reached a
	// terminal failure). Register this before markFailedOnUnhandledError so
	// the failure transition runs before the release check on an error.
	defer h.releaseBuildCacheLease(ctx, dep)
	// Issue #195 B1.5: install the defer AFTER the empty-rootfs
	// early-return so the no-op skip path doesn't touch the row.
	// The defer covers the build-window + snapshot_prime notifier
	// windows — the build may succeed (builds.status='succeeded')
	// while the snapshot_prime notifier fails, and the deployment
	// row would otherwise be left in DeployBuilding indefinitely.
	defer h.markFailedOnUnhandledError(ctx, dep.ID, &err)
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return fmt.Errorf("imaged: load app: %w", err)
	}
	app, err = state.AppForDeploymentRuntime(app, dep)
	if err != nil {
		return err
	}
	acct, err := state.AppResourceAccount(ctx, h.store, app)
	if err != nil {
		return fmt.Errorf("imaged: load account: %w", err)
	}
	// Keep image_build open through final layer assembly. A real builder VM
	// opened it before Railpack/buildkit; cache-hit and legacy paths open it
	// here. This makes both failures and measured duration describe the work
	// customers recognize as the image build.
	if fromStage == state.StageImageBuild {
		if err := h.transition(ctx, dep.ID, state.DeployImaging, ""); err != nil {
			return err
		}
	} else {
		if err := h.transitionWithStage(ctx, dep.ID, fromStage, state.StageImageBuild, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
			return err
		}
	}
	// Dispatch on the deploy kind — builderd stamps the OCI tarball
	// (function deploy) or OCI image ref (tarball/dockerfile deploy)
	// onto deployments.rootfs_path before emitting NotifySnapshotBoot.
	// F4: an image-kind deploy for a tarball/dockerfile source is a
	// misconfig; we fail loud rather than silently try to OCI-pull a
	// local file.
	switch dep.Kind {
	case state.DeploymentKindImage:
		if app.Type == state.AppTypeFunction {
			if err := h.buildFunctionLayer(ctx, app, dep, acct, nil); err != nil {
				return err
			}
		} else if err := h.buildImageLayer(ctx, app, dep, acct); err != nil {
			return err
		}
	case state.DeploymentKindTarball, state.DeploymentKindDockerfile,
		state.DeploymentKindGitHub, state.DeploymentKindPreview:
		// GitHub push/preview deployments arrive here after builderd has
		// produced the OCI source-build tarball. They use the same local
		// OCI conversion as tarball/dockerfile builds; function apps still
		// need their runtime runner layered into the result.
		if err := h.consumeSourceBuild(ctx, app, dep, acct); err != nil {
			return err
		}
	default:
		return fmt.Errorf("imaged: snapshot_boot: unknown deployment kind %q", dep.Kind)
	}
	if err := h.ensureDeploymentRuntimeBaseForDeployment(ctx, app, dep); err != nil {
		return err
	}
	if err := h.transitionWithStage(ctx, dep.ID, state.StageImageBuild, state.StageSecurityScan, state.DeployImaging, "", hostingFlowForApp(app)); err != nil {
		return err
	}
	// The snapshot_boot path doesn't go through
	// handleDeploySourceChanged, so it owns the scan and closes the
	// security_scan stage here.
	if scanErr := h.runDeployScan(ctx, app, dep); scanErr != nil {
		_ = h.markDeployFailed(ctx, dep.ID, scanErr, "verified image scan gate")
		return scanErr
	}
	if err := h.transitionWithStage(ctx, dep.ID, state.StageSecurityScan, state.StageSnapshotPrepare, state.DeploySnapshotting, "", hostingFlowForApp(app)); err != nil {
		return err
	}
	return h.handoffSnapshotPrime(ctx, app, dep)
}

func (h *Handler) releaseBuildCacheLease(parent context.Context, dep state.Deployment) {
	if _, ok := buildcache.ParseLeasePath(dep.RootfsPath); !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	current, err := h.store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		h.log.Warn("imaged: check build cache lease", "deployment", dep.ID, "err", err)
		return
	}
	if current.RootfsPath == dep.RootfsPath && current.Status != state.DeployFailed && current.Status != state.DeployCancelled {
		return
	}
	if err := buildcache.Release(dep.RootfsPath); err != nil {
		h.log.Warn("imaged: release build cache lease", "deployment", dep.ID, "err", err)
	}
}

// ensureDeploymentRuntimeBase makes the shared drive0 available before
// schedd is asked to cold-boot the deployment. Empty runtime means a plain
// OCI app, whose legacy minimal-base path does not use the runtime matrix.
func (h *Handler) ensureDeploymentRuntimeBase(ctx context.Context, app state.App) error {
	_, err := h.stageDeploymentRuntimeBase(ctx, app)
	return err
}

// stageDeploymentRuntimeBase is ensureDeploymentRuntimeBase that also
// returns the staged runner base's result (zero for the minimal base or with
// staging disabled).
func (h *Handler) stageDeploymentRuntimeBase(ctx context.Context, app state.App) (BaseStageResult, error) {
	// Unit-test handlers without the production routed StorageBackend keep
	// the historical in-memory build seam; production cmd/imaged always
	// wires storage before accepting notifications.
	if !h.runtimeBaseStagingEnabled {
		return BaseStageResult{}, nil
	}
	if app.Runtime == "" {
		if _, err := h.EnsureMinimalBase(ctx, oci.ImageArchitecture, os.Getenv); err != nil {
			return BaseStageResult{}, fmt.Errorf("imaged: ensure minimal base: %w", runtimeBaseStagingError(err))
		}
		return BaseStageResult{}, nil
	}
	result, err := h.EnsureRuntimeBase(ctx, app.Runtime, oci.ImageArchitecture, os.Getenv)
	if err != nil {
		return BaseStageResult{}, fmt.Errorf("imaged: ensure runtime base %s: %w", app.Runtime, runtimeBaseStagingError(err))
	}
	return result, nil
}

// runtimeBaseStagingError marks a staging failure that another node's base
// publication caused with errRuntimeBaseStale.
func runtimeBaseStagingError(err error) error {
	if errors.Is(err, state.ErrApplicationStandardRuntimeStale) {
		return fmt.Errorf("%w: %w", errRuntimeBaseStale, err)
	}
	return err
}

// transition is the only place imaged writes to deployments.status. Keeps
// the state machine auditable.
func (h *Handler) transition(ctx context.Context, depID string, status state.DeploymentStatus, errMsg string) error {
	if handled, err := transitionImagePreparation(ctx, depID, status); handled {
		return err
	}
	if err := h.store.UpdateDeploymentStatus(ctx, depID, status, errMsg); err != nil {
		return fmt.Errorf("imaged: set %s: %w", status, err)
	}
	return nil
}

// transitionWithStage (ADR-117, migration 00302) is the single
// chokepoint for status changes that ALSO advance the customer-UX
// stage projection (deployments.stage_state). It maps the internal
// state-machine status (pending/building/imaging/snapshotting/live)
// onto the closed 6-stage StageName vocabulary and calls
// Store.AppendDeploymentStage after the bare transition.
//
// Mapping (the closed StageName set lives at pkg/state/types.go:89):
//
//	DeployPending       → StageSourceDownload
//	DeployBuilding      → StageDependencyRestore (cache hit) OR
//	                      StageImageBuild (cold cache) — see callers
//	DeployImaging       → StageSecurityScan (entry) or
//	                      StageImageBuild (after scan completes) —
//	                      see PR-A review fix, F1
//	DeploySnapshotting  → StageSnapshotPrepare
//	DeployLive          → StageReadiness
//	DeployFailed        → no stage advance; SetDeploymentFailed atomically
//	                      stamps the in-flight stage as failed.
//	DeploySuperseded    → no-op (not a customer-visible stage event)
//
// The from→to pair is computed by the caller — this helper is the
// seam, the policy lives at the call site so the future PR that
// refines the cache-hit vs cold-cache boundary has a single place
// to thread it. The bare `transition(...)` is preserved for the
// failure paths that don't want a stage projection (e.g.
// markDeployFailed's first flip before the active stage is known).
func hostingFlowForApp(app state.App) string {
	if state.IsDeveloperApp(app) {
		return wire.APIHostingFlowDev
	}
	return wire.APIHostingFlowFirstDeploy
}

func hostingPhaseForStage(stage state.StageName) string {
	switch stage {
	case state.StageDependencyRestore:
		return "dependency_cache"
	case state.StageImageBuild:
		return "build"
	case state.StageSnapshotPrepare:
		return "boot"
	default:
		return ""
	}
}

func (h *Handler) transitionWithStage(ctx context.Context, depID string, from, to state.StageName, status state.DeploymentStatus, errMsg string, hostingFlow ...string) error {
	if dependencyCheckedStage(to) {
		if err := h.failIfDependencyFailed(ctx, depID); err != nil {
			return err
		}
	}
	if err := h.transition(ctx, depID, status, errMsg); err != nil {
		return err
	}
	row, err := h.store.AppendDeploymentStage(ctx, depID, from, to, time.Now(), "")
	if err != nil {
		// Stage projection is best-effort: a failed append logs
		// but does NOT roll back the status flip. The SSE consumer
		// will simply miss one frame for this transition. The
		// stage_state column is a customer-UX projection; the
		// state machine on `status` is the source of truth.
		h.log.Warn("transitionWithStage: append stage failed (status flip preserved)",
			"deployment_id", depID, "from", from, "to", to, "err", err)
		return nil
	}
	// SLO histogram (ADR-117 §Production-ready follow-on). One
	// observation per closed stage: the duration is the just-
	// appended row's `ended_at - started_at` so the metric
	// agrees with the customer-facing stage timeline to the
	// millisecond. Status label tracks the deployment's terminal
	// state at write time — a "live" close observes status=completed;
	// the failure path is observed from the same returned row in
	// markDeployFailed. Safe on a nil h.ops (unit tests that don't wire
	// the registry).
	if h.ops != nil && len(row.StageState) > 0 {
		var ss state.StageState
		if json.Unmarshal(row.StageState, &ss) == nil && len(ss.History) > 0 {
			last := ss.History[len(ss.History)-1]
			if last.StartedAt != nil && last.EndedAt != nil {
				h.ops.ObserveDeployStageDuration(string(from), "completed", last.EndedAt.Sub(*last.StartedAt))
				if len(hostingFlow) > 0 {
					if phase := hostingPhaseForStage(from); phase != "" {
						h.ops.ObserveAPIHostingPhase(hostingFlow[0], phase, wire.APIHostingOutcomeComplete, last.EndedAt.Sub(*last.StartedAt))
					}
				}
			}
		}
	}
	return nil
}

// markDeployFailed transitions a deployment to `failed` with the given
// RFC 7807 code (deploy_failed if the upstream error didn't map to a
// sentinel, as schedd's prime failure does; H10-107) and a free-text message. The code column carries the stable signal;
// the message preserves the upstream string for debugging. Returns
// the mark error so the caller can choose to log-and-continue or
// bubble it up; in practice callers ignore the mark error (the
// deployment row already reflects the failure and the original error
// is what the caller actually wants to return).
//
// ADR-021: this is the single seam where puller-side sentinels get
// lifted into a stable code on deployments.error_code. The wake
// path reads the same column and lifts it into a Problem on the
// failed-deployment GET response, so a customer / dashboard can
// branch on a stable string rather than parsing the free-text
// deployments.error.
func (h *Handler) markDeployFailed(ctx context.Context, depID string, err error, prefix string) error {
	// A daemon shutdown must leave its checkpointed preparation recoverable.
	if _, preparing := ctx.Value(imagePreparationClaimKey{}).(imagePreparationClaim); preparing && ctx.Err() != nil {
		return ctx.Err()
	}

	code, _ := oci.SentinelToCode(err)
	if errors.Is(err, errSecurityScanBlocked) {
		code = api.CodeSecurityScanBlocked
	}
	if errors.Is(err, errImageAbuseDetected) {
		code = api.CodeImageAbuseDetected
	}
	detail := err.Error()
	if prefix != "" {
		detail = prefix + ": " + detail
	}
	// A typed problem (an app layer over the plan cap) keeps its stable code
	// and customer-safe detail; before, it reached the customer as
	// deploy_failed with imaged's wrapping (ADR-20261029103512 amendment 1).
	var hint, why, fix string
	if p := api.AsProblem(err); code == "" && p != nil && p.Code != "" {
		code, detail = p.Code, p.Detail
		// An app layer over the cap names what fills it (ADR-20261130120000).
		var observed any
		if breakdown, ok := rootfs.AppLayerBreakdownOf(err); ok {
			observed = breakdown
		}
		explained := whycopy.Decorate(&api.Problem{Code: p.Code, Hint: p.Hint, Why: p.Why, Fix: p.Fix}, p.Code, observed)
		hint, why, fix = explained.Hint, explained.Why, explained.Fix
		workload, attributed := workloadOf(err)
		if attributed {
			// The typed detail alone does not say which image failed.
			detail = workloadDetail(workload, detail)
		}
		if attributed && workload.Companion != "" {
			if code == api.CodeAppLayerTooBig {
				fix = strings.TrimSpace(fmt.Sprintf("Shrink or remove companion %q; each companion image is checked against the plan's filesystem capacity on its own, separately from the app image.", workload.Companion) + "\n" + fix)
			}
		} else if code == api.CodeAppLayerTooBig {
			if versionFix := h.layerTooLargeVersionFix(ctx, depID); versionFix != "" {
				fix = strings.TrimSpace(versionFix + "\n" + fix)
			}
		}
	}
	if code == "" {
		code = api.CodeDeployFailed
		if storage.IsBackendError(err) {
			if h.log != nil {
				h.log.Error("imaged: artifact storage failed a deployment", "deployment", depID, "step", prefix, "err", err)
			}
			detail = whycopy.ArtifactStorageFailedDetail
			hint, why, fix = whycopy.ArtifactStorageFailure()
		}
	}
	var row state.Deployment
	if hint != "" || why != "" || fix != "" {
		row, err = h.store.SetDeploymentFailedEx(ctx, depID, code, detail, hint, why, fix, nil)
	} else {
		row, err = h.store.SetDeploymentFailed(ctx, depID, code, detail)
	}
	if err != nil {
		return fmt.Errorf("imaged: mark failed: %w", err)
	}
	// SetDeploymentFailed closes the active customer stage in the same
	// transaction as the terminal status flip. The returned row is used for
	// the failure-duration metric, so no second best-effort write can leave
	// status and stage_state divergent.
	if h.ops != nil && len(row.StageState) > 0 {
		// SLO histogram (ADR-117 §Production-ready follow-on).
		// Observe the failed stage's wall-clock duration under status=failed so
		// the per-stage p99 panel surfaces failure-stall tails distinctly from
		// success tails. Same row-derived duration contract as
		// transitionWithStage.
		var ss state.StageState
		if json.Unmarshal(row.StageState, &ss) == nil && len(ss.History) > 0 {
			last := ss.History[len(ss.History)-1]
			if last.StartedAt != nil && last.EndedAt != nil {
				// Failure finalization clears state.Current on the way out (the in-flight
				// stage rolls into history with status=failed), so
				// reading `ss.Current` here produces stage="". That
				// falls outside the pre-instantiated closed-6 label
				// set and corrupts the §12 per-stage SLO panel
				// (every failed observation lands on an off-panel
				// time series instead of the row's actual failing
				// stage). Use the history row's Name — that IS the
				// stage that failed, by construction.
				h.ops.ObserveDeployStageDuration(string(last.Name), "failed", last.EndedAt.Sub(*last.StartedAt))
			}
		}
	}
	return nil
}

// transitionFailure is the compatibility seam for older imaging call sites
// that only have a rendered message. It keeps the deployment status and the
// customer-facing stage projection atomic from the caller's perspective by
// routing through markDeployFailed instead of the bare status updater.
// Callers that still hold the original error should prefer markDeployFailed
// directly so typed RFC 7807 sentinel codes are preserved.
func (h *Handler) transitionFailure(ctx context.Context, depID, message string) error {
	return h.markDeployFailed(ctx, depID, errors.New(message), "")
}

// markFailedOnUnhandledError is the catch-all (issue #195 B1.5). It
// runs from a named-return defer in handleDeployment and
// handleSnapshotBoot. The defer catches error windows the inner
// markDeployFailed calls miss:
//
//   - transition(DeployBuilding) → buildImageLayer call site
//     (the inner call has its own mark, but a notif.Notify failure
//     after a successful build does not — without this defer the
//     deployment row would stay in DeployBuilding indefinitely).
//   - handleSnapshotBoot's snapshot_prime notifier failure.
//   - any unknown-kind dispatch in the function-type switch.
//
// The defer uses a fresh context with a 5 s timeout so the catch-all
// mark survives a cancelled parent ctx (deploy restart). It reloads
// the deployment row before marking — the in-memory `dep` struct
// captured at function entry may be stale by the time the defer
// fires. If the reload sees a terminal-good status (DeployFailed /
// DeployLive / DeploySuperseded) the defer is a no-op so a late error
// after a successful path can never clobber the success.
//
// underlying SQL keeps its tracing handles but the cancellation chain
// is broken — the lint rule sees the WithoutCancel but expects a
// function-shape continuation; documenting the intent here is the
// cleaner alternative to passing ctx through unused.
//
//nolint:contextcheck // ctx is detached via context.WithoutCancel so the
func (h *Handler) markFailedOnUnhandledError(ctx context.Context, depID string, errp *error) {
	if errp == nil || *errp == nil {
		return
	}
	// Detach from the caller's ctx so a cancelled parent (deploy
	// restart) doesn't preclude the safety mark, but inherit values
	// (logger etc.) so the underlying SQL keeps its tracing handles.
	detached := context.WithoutCancel(ctx)
	markCtx, cancel := context.WithTimeout(detached, 5*time.Second)
	defer cancel()
	current, err := h.store.DeploymentByID(markCtx, depID)
	if err != nil {
		// Best-effort; if we can't read the row, we can't safely
		// mark it. Log and skip.
		h.log.Warn("imaged: catch-all mark: reload failed",
			"deployment", depID, "err", err)
		return
	}
	switch current.Status {
	case state.DeployFailed, state.DeployLive, state.DeploySuperseded, state.DeployCancelled, state.DeployBuilt:
		// Inner path already handled it (or it's a success). The
		// catch-all must NEVER clobber a terminal-good row.
		return
	}
	upstreamErr := *errp
	h.log.Warn("imaged: catch-all mark: unhandled error after transition",
		"deployment", depID, "status", current.Status, "err", upstreamErr)
	if mErr := h.markDeployFailed(markCtx, depID, upstreamErr, "handleDeployment"); mErr != nil {
		h.log.Warn("imaged: catch-all mark: mark failed",
			"deployment", depID, "err", mErr)
	}
}

// aboveBaseStream is the result of resolving the above-base layers for an
// app image. The Reader side is fed to rootfs.Builder; the Closers slice is
// closed by the caller in a defer so streaming ReadClosers don't leak.
type aboveBaseStream struct {
	readers      []io.Reader
	closers      []io.ReadCloser
	start        int
	baseProducer state.BaseImageProducer
}

// aboveBaseLayers is the M6 two-drive seam: given the app's image ref + runtime,
// pull the app manifest, pull the matching base manifest, compute the
// app's diff_ids that sit ABOVE the base, and stream only those compressed
// blob readers. Callers MUST close the returned closers in a defer.
//
// Spec §4.6 (CLAUDE.md "load-bearing — DO NOT fix"): flattening the base
// layers into every per-app ext4 would duplicate ~150 MB of base per app and
// break the 130 MB fleet-snapshot economics. drive0 (base ext4) and drive1
// (this ext4) overlay at guest-init; this function returns only the parts
// that go into drive1.
//
// appAuth (issue #461 / ADR-062) is the customer's per-app
// private-registry Basic Auth credential, transiently unsealed by
// buildImageLayer before calling this method. App manifest + app
// blob pulls carry it; base manifest + base blob pulls stay
// anonymous (the base is always public ghcr.io/onebox-faas/...).
// Production RegistryClient satisfies oci.AuthManifestPuller so
// both paths dispatch via PullManifestWithAuth / PullBlobWithAuth;
// offline DefaultPuller satisfies the interface too (auth
// ignored).
//
// baseRef "" resolves runtime's configured base; an upstream base
// (ADR-20261205152258) passes its runtime id and repository@digest.
func (h *Handler) aboveBaseLayersVerified(ctx context.Context, mp oci.ManifestPuller,
	appRef, runtime, baseRef string, _ api.AppManifest, appAuth *oci.BasicAuth, prepared preparedContainerWorkload) (aboveBaseStream, []string, error) {
	start := time.Now()
	descriptors, above, baseCount, err := h.aboveBaseLayerSelection(ctx, mp, appRef, runtime, baseRef, appAuth)
	if err != nil {
		return aboveBaseStream{}, nil, err
	}
	baseProducer, err := h.containerBaseProducer(ctx, prepared, runtime, baseCount)
	if err != nil {
		return aboveBaseStream{}, nil, err
	}
	closers := make([]io.ReadCloser, 0, len(descriptors))
	for _, desc := range descriptors {
		pullStart := time.Now()
		rc, err := pullBlobWithAuth(ctx, mp, repoWithHost(appRef), desc.Digest, appAuth)
		h.ops.ObserveImagedOCIPull("blob", pullResult(err), time.Since(pullStart))
		if err != nil {
			closeContainerLayers(closers)
			return aboveBaseStream{}, nil, fmt.Errorf("pull blob %s: %w", desc.Digest, err)
		}
		closers = append(closers, rc)
	}
	verified, err := wrapContainerLayerReaders(ctx, prepared, closers, baseCount)
	if err != nil {
		closeContainerLayers(closers)
		return aboveBaseStream{}, nil, err
	}
	// Zero above-base layers is a successful resolution as well.
	h.ops.ObserveImagedOCIPull("above_base", "ok", time.Since(start))
	return aboveBaseStream{readers: layersAsReaders(verified), closers: closers, start: baseCount, baseProducer: baseProducer}, above, nil
}

func (h *Handler) aboveBaseLayerSelection(ctx context.Context, mp oci.ManifestPuller, appRef, runtime, baseRef string, appAuth *oci.BasicAuth) ([]oci.Descriptor, []string, int, error) {
	appRepo := repoWithHost(appRef)
	if appRepo == "" {
		return nil, nil, 0, fmt.Errorf("imaged: cannot derive repo from %q", appRef)
	}
	appManifest, appCfg, err := h.pullManifestConfig(ctx, mp, appRef, appRepo, "app", appAuth)
	if err != nil {
		return nil, nil, 0, err
	}
	if baseRef == "" {
		baseRef = h.deployBaseRefOverride
	}
	if baseRef == "" {
		baseRef, err = resolveDeployBaseRef(runtime, os.Getenv)
		if err != nil {
			return nil, nil, 0, err
		}
	}
	baseRepo := repoWithHost(baseRef)
	if baseRepo == "" {
		return nil, nil, 0, fmt.Errorf("imaged: cannot derive repo from base %q", baseRef)
	}
	// Public platform-base reads never receive customer registry credentials.
	_, baseCfg, err := h.pullManifestConfig(ctx, mp, baseRef, baseRepo, "base", nil)
	if err != nil {
		return nil, nil, 0, err
	}
	above, err := oci.LayersAboveBase(baseCfg.DiffIDs, appCfg.DiffIDs)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("layers above base: %w", err)
	}
	// Preserve manifest/config positions, including repeated DiffIDs.
	if len(appManifest.Layers) != len(appCfg.DiffIDs) {
		return nil, nil, 0, fmt.Errorf("layer count mismatch: manifest=%d config=%d",
			len(appManifest.Layers), len(appCfg.DiffIDs))
	}
	return appManifest.Layers[len(baseCfg.DiffIDs):], above, len(baseCfg.DiffIDs), nil
}

func (h *Handler) pullManifestConfig(ctx context.Context, mp oci.ManifestPuller, ref, repo, label string, auth *oci.BasicAuth) (oci.Manifest, oci.Config, error) {
	start := time.Now()
	manifest, err := pullManifestWithAuth(ctx, mp, ref, auth)
	h.ops.ObserveImagedOCIPull("manifest", pullResult(err), time.Since(start))
	if err != nil {
		return oci.Manifest{}, oci.Config{}, fmt.Errorf("%s manifest: %w", label, err)
	}
	config, err := h.pullConfig(ctx, mp, repo, manifest.Config.Digest, auth)
	if err != nil {
		return manifest, config, fmt.Errorf("%s config: %w", label, err)
	}
	return manifest, config, nil
}

// pullResult maps a non-nil error to "err"; nil to "ok". The histogram
// takes a closed label set {"ok","err"}; anything else becomes a new
// series Prometheus doesn't know about (and silently drops).
func pullResult(err error) string {
	if err == nil {
		return "ok"
	}
	return "err"
}

// pullConfig fetches and parses the OCI image config referenced by a manifest.
// The config carries the env/entrypoint (run by guest-init) AND the
// rootfs.diff_ids that drive the two-drive math.
//
// `auth` (issue #461 / ADR-062) threads the customer's per-app
// private-registry Basic Auth credential through the blob fetch.
// Pass nil for base pulls (the base is always public).
func (h *Handler) pullConfig(ctx context.Context, mp oci.ManifestPuller, repo, digest string, auth *oci.BasicAuth) (oci.Config, error) {
	start := time.Now()
	r, err := pullBlobWithAuth(ctx, mp, repo, digest, auth)
	if err != nil {
		h.ops.ObserveImagedOCIPull("config", "err", time.Since(start))
		return oci.Config{}, err
	}
	defer func() { _ = r.Close() }()
	body, perr := io.ReadAll(io.LimitReader(r, api.OCIConfigMaxBytes+1))
	if perr == nil && int64(len(body)) > api.OCIConfigMaxBytes {
		perr = fmt.Errorf("%w: config exceeds size limit", oci.ErrImageManifestInvalid)
	}
	var cfg oci.Config
	if perr == nil {
		cfg, perr = oci.ParseConfig(bytes.NewReader(body))
	}
	res := pullResult(perr)
	h.ops.ObserveImagedOCIPull("config", res, time.Since(start))
	return cfg, perr
}

// repoWithHost returns "host/repo" for a parsed reference, or just "repo" when
// the reference is on the default registry (docker.io). The OCI client's
// PullBlob synthesizes a Reference from `repo+@digest` and looks up the
// registry from that synthesized ref; if the caller passes a bare repo path
// (e.g. "library/hello") the synthesised ref defaults to docker.io and
// non-Docker-Hub deploys dial the wrong host. Passing "host/repo" preserves
// the registry. Returns "" on parse failure.
func repoWithHost(ref string) string {
	r, err := oci.ParseReference(ref)
	if err != nil {
		return ""
	}
	if r.Registry == "docker.io" {
		return r.Repository
	}
	return r.Registry + "/" + r.Repository
}

// pullDigestWithAuth dispatches PullDigest through the AuthPuller seam
// when the production RegistryClient is wired; falls back to the
// anonymous PullDigest for offline DefaultPuller. auth == nil collapses
// to the anonymous path on both branches (issue #461 / ADR-062).
func pullDigestWithAuth(ctx context.Context, p oci.Puller, ref string, auth *oci.BasicAuth) (string, error) {
	if ap, ok := p.(oci.AuthPuller); ok {
		return ap.PullDigestWithAuth(ctx, ref, auth)
	}
	return p.PullDigest(ctx, ref)
}

// pullImageConfigWithAuth mirrors pullDigestWithAuth for PullImageConfig.
func pullImageConfigWithAuth(ctx context.Context, p oci.Puller, ref string, auth *oci.BasicAuth) (oci.ImageConfig, error) {
	if ap, ok := p.(oci.AuthPuller); ok {
		return ap.PullImageConfigWithAuth(ctx, ref, auth)
	}
	return p.PullImageConfig(ctx, ref)
}

// pullLayersWithAuth mirrors pullDigestWithAuth for PullLayers.
func pullLayersWithAuth(ctx context.Context, p oci.Puller, ref string, auth *oci.BasicAuth) (oci.PullLayersResult, error) {
	if ap, ok := p.(oci.AuthPuller); ok {
		return ap.PullLayersWithAuth(ctx, ref, auth)
	}
	return p.PullLayers(ctx, ref)
}

// pullManifestWithAuth dispatches PullManifest through the
// AuthManifestPuller seam when wired; falls back to the anonymous
// PullManifest otherwise. The M6 two-drive path calls this for both
// app manifest + base manifest pulls (issue #461 / ADR-062).
func pullManifestWithAuth(ctx context.Context, mp oci.ManifestPuller, ref string, auth *oci.BasicAuth) (oci.Manifest, error) {
	if amp, ok := mp.(oci.AuthManifestPuller); ok {
		return amp.PullManifestWithAuth(ctx, ref, auth)
	}
	return mp.PullManifest(ctx, ref)
}

// pullBlobWithAuth mirrors pullManifestWithAuth for PullBlob. The M6
// two-drive path uses this for app blobs (auth carried) AND base
// blobs (auth == nil).
func pullBlobWithAuth(ctx context.Context, mp oci.ManifestPuller, repo, digest string, auth *oci.BasicAuth) (io.ReadCloser, error) {
	if amp, ok := mp.(oci.AuthManifestPuller); ok {
		return amp.PullBlobWithAuth(ctx, repo, digest, auth)
	}
	return mp.PullBlob(ctx, repo, digest)
}

// --- F5: filesystem cleanup -------------------------------------------------
//
// imaged is the sole owner of `/srv/fc/snap/<depID>/` and
// `<appsRoot>/<slug>/<depID>.ext4`. The DB row is the source of truth; the
// filesystem is the cache. Missing files log Warn, never fail (ADR-005:
// cold boot must always work, even if a stale filesystem lingers).
//
// App soft-delete cleanup drops the ext4 AND the snap blobs for every
// deployment of the app. Superseded deployments are intentionally left
// intact here; the imaged GC owns the bounded rollback window. A rollback
// target inside it keeps its cold-boot layers whatever state its snapshots
// are in (Hunt 21 H21-1); outside it, a deployment's layers go once no
// restoreable snapshot remains.

// cleanupDeploymentFiles removes the on-disk artifacts for a single deployment.
// It remains available for explicit destructive cleanup paths and tests;
// normal supersede notifications are handled by the rollback-window GC so a
// retained snapshot never loses its drive1 layer.
func (h *Handler) cleanupDeploymentFiles(ctx context.Context, deploymentID string, keepSnap bool) error {
	dep, err := h.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return fmt.Errorf("imaged: cleanup load deployment: %w", err)
	}
	app, err := state.AppForDeployment(ctx, h.store, dep)
	if err != nil {
		return fmt.Errorf("imaged: cleanup load app: %w", err)
	}
	// Per-app ext4 (drive1). Storage.Delete swallows ErrNotFound; the
	// legacy os.Remove-Warn check is preserved via the storage backend's
	// own error wrapping.
	be, err := h.storageFor()
	if err != nil {
		// Issue #197 B3.8: storage init failure during cleanup is a
		// Warn — there's nothing useful to clean up if storage is
		// missing, and we don't want to fail the deploy that triggered
		// this cleanup. The caller (HandleNotification) logs the
		// returned error at Warn.
		h.log.Warn("imaged: cleanup storageFor", "deployment", dep.ID, "err", err)
		return err
	}
	if err := h.deleteDeploymentLayers(ctx, be, dep, app.Slug); err != nil {
		h.log.Warn("imaged: cleanup layers", "deployment", dep.ID, "err", err)
	}
	if !keepSnap {
		h.cleanupSnapshotCaptures(ctx, be, dep.ID)
		memKey := state.SnapMemKey(dep.ID)
		vmKey := state.SnapVMStateKey(dep.ID)
		if err := be.Delete(ctx, memKey); err != nil {
			h.log.Warn("imaged: cleanup snap mem", "key", memKey, "err", err)
		}
		if err := be.Delete(ctx, vmKey); err != nil {
			h.log.Warn("imaged: cleanup snap vmstate", "key", vmKey, "err", err)
		}
	}
	return nil
}

// cleanupAppFiles walks every deployment for the app, drops the per-app ext4
// and snapshot blobs for each through the storage backend.
//
// A missing app row is treated as a silent no-op (logs at Info level when
// the store surfaces ErrNotFound). app_changed notifications can fire on
// non-delete transitions; the switch in HandleNotification only routes
// kind="deleted" here, but defensive zero-error keeps the loop steady
// under redelivery or operator replay.
func (h *Handler) cleanupAppFiles(ctx context.Context, appID string) error {
	app, err := h.store.AppByID(ctx, appID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			h.log.Info("imaged: cleanup app no-op (missing)", "app", appID)
			return nil
		}
		return fmt.Errorf("imaged: cleanup load app: %w", err)
	}
	// Notifications are hints. A delayed or replayed delete must not remove
	// snapshot captures for an app that is still active in the store.
	if app.Status != state.AppDeleted {
		return nil
	}
	deps, err := h.store.ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return fmt.Errorf("imaged: cleanup list deployments: %w", err)
	}
	be, err := h.storageFor()
	if err != nil {
		// Issue #197 B3.8: storage init failure during app cleanup is
		// Warn-only — return the error so HandleNotification logs it,
		// but don't fail the caller.
		return fmt.Errorf("imaged: app cleanup storageFor: %w", err)
	}
	for _, d := range deps {
		if err := h.deleteDeploymentLayers(ctx, be, d, app.Slug); err != nil {
			h.log.Warn("imaged: app cleanup layers", "deployment", d.ID, "err", err)
		}
		h.cleanupSnapshotCaptures(ctx, be, d.ID)
		memKey := state.SnapMemKey(d.ID)
		vmKey := state.SnapVMStateKey(d.ID)
		if err := be.Delete(ctx, memKey); err != nil {
			h.log.Warn("imaged: app cleanup snap mem", "key", memKey, "err", err)
		}
		if err := be.Delete(ctx, vmKey); err != nil {
			h.log.Warn("imaged: app cleanup snap vmstate", "key", vmKey, "err", err)
		}
	}
	return nil
}

// --- F2/Issue #299 / ADR-038 Phase 3: SBOM populator seams -------------------

// sbomStorageKeyForDeployment resolves the canonical CycloneDX storage
// key for a deployment's source tree, or "" when no build row exists
// for the deployment (issue #299 / ADR-038 Phase 3). The image-only
// deploy path (app.Type == AppTypeApp on the legacy
// handleDeployment arm) has no build — the OCI image comes straight
// from the registry, and a build_provenance row would be empty. We
// return "" rather than synthesising an empty-key stamp; the build
// will populate the column on its first cache-hit (builderd calls
// recordProvenance at every markSucceeded site).
//
// When the deployment's source has a build row, the storage key is
// derived from its build_id:
//
//	sboms/<build_id>.cdx.json
//
// The convention mirrors BuildSBOMKey() in pkg/imaged/sbom.go (the
// populator helper). Re-deriving here rather than importing
// BuildSBOMKey avoids a tiny read-side alias across packages — the
// field is private, but the key shape is the load-bearing contract
// the apid GET handler reads back.
func (h *Handler) sbomStorageKeyForDeployment(ctx context.Context, deploymentID string) string {
	if deploymentID == "" {
		return ""
	}
	build, err := h.store.BuildByDeployment(ctx, deploymentID)
	if err != nil {
		// ErrNotFound is the steady-state for image-only deploys;
		// log at Debug (not Warn) so we don't pollute the log
		// stream with the legacy arm.
		if !errors.Is(err, state.ErrNotFound) {
			h.log.Debug("imaged: sbom key lookup failed",
				"deployment", deploymentID, "err", err)
		}
		return ""
	}
	return BuildSBOMKey(build.ID)
}

// updateBuildProvenanceSBOM stamps the SBOM storage key onto the
// build_provenance row for this deployment (issue #299 /
// ADR-038 Phase 3). Best-effort: an error here is logged at WARN
// and the build still succeeds (the SBOM is observational
// metadata, schema §4.2).
//
// The deployment may not have a build row yet (the image-only
// arm of handleDeployment) — in that case sbomKey is "" and we
// skip the lookup entirely. sbomKey == "" also covers the
// syft-failure case: the build still succeeds, build_provenance
// is stamped with empty sbom_storage_key, and the apid GET
// returns 503 build_sbom_unavailable.
func (h *Handler) updateBuildProvenanceSBOM(ctx context.Context, deploymentID, sbomKey string) {
	if deploymentID == "" {
		return
	}
	build, err := h.store.BuildByDeployment(ctx, deploymentID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// Image-only deploy or pre-build state — no
			// build_provenance row to stamp yet.
			return
		}
		h.log.Warn("imaged: build_provenance lookup failed",
			"deployment", deploymentID, "err", err)
		return
	}
	if err := h.store.UpdateBuildProvenanceSBOM(ctx, build.ID, sbomKey); err != nil {
		// A ErrNotFound here means the builderd populator
		// INSERT failed (logged at WARN inside
		// builderd.recordProvenance). We log at WARN too so the
		// missing pair surfaces in operator dashboards, but do
		// not fail the deploy — the build itself is the
		// load-bearing artefact.
		h.log.Warn("imaged: stamp sbom_storage_key",
			"build", build.ID, "sbom_key", sbomKey, "err", err)
	}
}

// updateBuildProvenanceRunnerDigest stamps the digest of the runner bytes
// injected into a function artifact. The build row and provenance row are
// created by builderd before imaged assembles the final layer, so this is a
// post-build update. Image-only deployments have no build row and are
// intentionally ignored.
func (h *Handler) updateBuildProvenanceRunnerDigest(ctx context.Context, deploymentID, runnerDigest string) {
	if deploymentID == "" || runnerDigest == "" {
		return
	}
	runnerStore, ok := h.store.(state.BuildProvenanceRunnerDigestStore)
	if !ok {
		h.log.Warn("imaged: runner digest persistence unavailable", "deployment", deploymentID)
		return
	}
	build, err := h.store.BuildByDeployment(ctx, deploymentID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// Image-only deploy or pre-build state — no
			// build_provenance row to stamp.
			return
		}
		h.log.Warn("imaged: build_provenance lookup failed",
			"deployment", deploymentID, "err", err)
		return
	}
	if err := runnerStore.UpdateBuildProvenanceRunnerDigest(ctx, build.ID, runnerDigest); err != nil {
		h.log.Warn("imaged: stamp runner_digest",
			"build", build.ID, "runner_digest", runnerDigest, "err", err)
	}
}

// --- F2: FC-version startup sweep ------------------------------------------

// MarkFCSnapshotsStale marks every live snapshot of another Firecracker
// version stale, fleet-wide. imaged startup no longer calls it (ADR-1344 §6):
// imaged runs on every compute node, so a startup sweep let one upgraded node
// retire every other node's warm snapshots in a rolling upgrade. It is for an
// operator to run once the whole fleet is on fcVersion. Idempotent.
//
// Issue #470 / PR C / ADR-074: when n > 0, walk the just-marked-stale
// rows and emit app.warm_snapshot_stale per affected app. The kind
// joins with imaged's app.warm_snapshot_promoted and apid's
// app.warm_snapshot_disabled to give operators a single-grep
// lifecycle audit trail. Subject = &app.AccountID per ADR-074 §3.2.
// The walk is best-effort: an audit-write failure here is logged
// and does NOT roll back the mark-stale (the FC-version truth is
// what matters; the audit row is observer signal only).
func (h *Handler) MarkFCSnapshotsStale(ctx context.Context, fcVersion string) (int64, error) {
	if fcVersion == "" {
		return 0, errors.New("imaged: MarkFCSnapshotsStale: empty fc version")
	}
	// Snapshot per-app non-stale row counts BEFORE the sweep so
	// emitWarmSnapshotStale can compute per-app "rows flipped" for
	// each emit. ListSnapshotsForGC filters stale=false; after the
	// sweep the same query returns only survivors.
	beforeByApp, err := h.snapshotNonStaleByApp(ctx)
	if err != nil {
		return 0, fmt.Errorf("imaged: mark stale by fc: pre-sweep list: %w", err)
	}
	n, err := h.store.MarkAllSnapshotsStaleByFCVersion(ctx, fcVersion)
	if err != nil {
		return 0, fmt.Errorf("imaged: mark stale by fc: %w", err)
	}
	if n > 0 && h.audit != nil {
		afterByApp, listErr := h.snapshotNonStaleByApp(ctx)
		if listErr != nil {
			// Best-effort: log the list failure and still return
			// n to the caller (the mark-stale itself succeeded).
			h.log.Warn("imaged: warm_snapshot_stale post-sweep list",
				"err", listErr)
		} else {
			h.emitWarmSnapshotStale(ctx, fcVersion, beforeByApp, afterByApp)
		}
	}
	return n, nil
}

// snapshotNonStaleByApp returns the {appID: count} of non-stale
// rows currently in ListSnapshotsForGC. Used to compute per-app
// delta for the warm_snapshot_stale audit emit. Empty apps are
// omitted from the map.
func (h *Handler) snapshotNonStaleByApp(ctx context.Context) (map[string]int64, error) {
	rows, err := h.store.ListSnapshotsForGC(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		if r.AppID == "" {
			continue
		}
		out[r.AppID]++
	}
	return out, nil
}

// MarkAppProtocolSnapshotsStale is the F3-app-protocol sweep
// (ADR-127 §D1, Layer 6). Mirrors MarkFCSnapshotsStale but flips
// non-stale {http2, grpc} snapshots made by an older runner base.
// A current-generation row survives every imaged replica restart.
// Called from runFCSweep AFTER F2 (the
// Firecracker-version sweep). The two sweeps have different
// triggers (F2 on FC upgrade per ADR-005; F3 on
// FAAS_BASE_IMAGE_VERSION bump per ADR-127) and different audit
// subjects ("fc_version:<v>" vs "app_protocol:<v>") — they are
// intentionally NOT merged.
//
// app_protocol=http1 snapshots are NEVER affected (ADR-126
// §Decision 6). The sweep's audit subject carries the
// FAAS_BASE_IMAGE_VERSION stamp so operators reading the audit
// log can correlate a base-image bump with the rebuild.
func (h *Handler) MarkAppProtocolSnapshotsStale(ctx context.Context) (int64, error) {
	// The wire-protocol-capable close-set is {http2, grpc}; http1
	// stays on the unchanged H1+chunked path.
	h2cProtocols := []string{api.AppProtocolHTTP2, api.AppProtocolGRPC}

	// Capture per-app non-stale row counts BEFORE the sweep so the
	// audit emit can compute per-app "rows flipped" deltas (same
	// shape as F2 — see MarkFCSnapshotsStale above).
	beforeByApp, err := h.snapshotNonStaleByApp(ctx)
	if err != nil {
		return 0, fmt.Errorf("imaged: mark stale by app_protocol: pre-sweep list: %w", err)
	}
	n, err := h.store.MarkAllSnapshotsStaleByAppProtocol(ctx, h2cProtocols, fcvm.FAAS_BASE_IMAGE_VERSION)
	if err != nil {
		return 0, fmt.Errorf("imaged: mark stale by app_protocol: %w", err)
	}
	if n > 0 && h.audit != nil {
		afterByApp, listErr := h.snapshotNonStaleByApp(ctx)
		if listErr != nil {
			// Best-effort: log the list failure and still return n
			// to the caller (the mark-stale itself succeeded).
			h.log.Warn("imaged: warm_snapshot_stale (app_protocol) post-sweep list",
				"err", listErr)
		} else {
			h.emitWarmSnapshotStale(ctx,
				"app_protocol:"+fcvm.FAAS_BASE_IMAGE_VERSION,
				beforeByApp, afterByApp)
		}
	}
	return n, nil
}

// emitWarmSnapshotStale (issue #470 / PR C / ADR-074) emits one
// app.warm_snapshot_stale audit row per app that had at least
// one snapshot row transition to stale during the FC-version
// sweep. stale_count is the per-app count of rows that flipped
// (NOT the fleet total — operators reading the audit row expect
// the value to be scoped to the app_id subject).
//
// Caveat (ADR-074 §3.2): apps whose ENTIRE fleet went stale in
// this sweep emit no row because ListSnapshotsForGC filters
// stale=false. Those apps surface through the fleet-level
// warm_snapshot_write_failures counter, not per-app audit.
// Best-effort: an audit-write failure is logged and does NOT
// roll back the mark-stale (ADR-005 says FC version is the
// source of truth; the audit row is observer signal only).
func (h *Handler) emitWarmSnapshotStale(ctx context.Context, fcVersion string, beforeByApp map[string]int64, afterByApp map[string]int64) {
	for appID, before := range beforeByApp {
		after, ok := afterByApp[appID]
		if !ok {
			// No surviving non-stale rows → all of this app's
			// rows went stale. The fleet-level counter is the
			// only signal; per-app audit omitted (caveat).
			continue
		}
		staleThisApp := before - after
		if staleThisApp <= 0 {
			continue
		}
		app, err := h.store.AppByID(ctx, appID)
		if err != nil {
			h.log.Warn("imaged: warm_snapshot_stale app load",
				"app", appID, "err", err)
			continue
		}
		h.audit.Emit(ctx, "app.warm_snapshot_stale", &app.AccountID, map[string]any{
			"app_id":      app.ID,
			"slug":        app.Slug,
			"fc_version":  fcVersion,
			"stale_count": staleThisApp,
		})
	}
}

// dispatchFullRootfs is the typed-sentinel gate that decides whether
// the deployment proceeds via the full-rootfs build path
// or surfaces today-equivalent failure (ADR-141 §Decision 2 +
// §Decision 3).
//
// Tri-state resolution:
//   - dep.FullRootfsOverride=&false → today-equivalent failure (force-off).
//   - dep.FullRootfsOverride=&true  → full-rootfs (force-on).
//   - dep.FullRootfsOverride=nil:
//   - dep.FullRootfsAllowAuto && api.PlanMeetsFullRootfs → full-rootfs (auto).
//   - else                                             → today-equivalent failure.
//
// Every plan, Free included, meets api.PlanMeetsFullRootfs since the
// ADR-147 amendment of 2026-11-28; the layer stays within the plan's
// app-layer cap. The two-drive path's behavior is unchanged for any
// image whose layers prefix one of our runner-* bases.
func (h *Handler) dispatchFullRootfs(
	ctx context.Context,
	app state.App,
	dep state.Deployment,
	acct state.Account,
	manifest api.AppManifest,
	appAuth *oci.BasicAuth,
	prepared preparedContainerWorkload,
) error {
	if dep.FullRootfsOverride != nil && !*dep.FullRootfsOverride {
		// Force-off: surface today-equivalent failure so pkg/api
		// SentinelToCode maps to CodeImageManifestInvalid (422).
		return fmt.Errorf("%w: customer forced two-drive path via FullRootfsOverride=&false", oci.ErrLayersNotAboveBase)
	}
	if dep.FullRootfsOverride != nil && *dep.FullRootfsOverride {
		// Force-on: honor regardless of plan / AllowAuto.
		return h.buildFullRootfsLayer(ctx, app, dep, acct, manifest, appAuth, prepared)
	}
	if dep.FullRootfsAllowAuto && api.PlanMeetsFullRootfs(acct.Plan) {
		// Auto-dispatch: every plan opts in by default.
		return h.buildFullRootfsLayer(ctx, app, dep, acct, manifest, appAuth, prepared)
	}
	// Default: today-equivalent failure when the deployment turned
	// auto-fallback off (full_rootfs_allow_auto=false), or on a plan
	// outside api.FullRootfsAllowedPlans. The message is customer-facing.
	return fmt.Errorf("%w: this image is not built on a Gregale runtime base and self-contained deploys are off for this deployment; set full_rootfs_override to true, or deploy from a Dockerfile",
		oci.ErrLayersNotAboveBase)
}

// buildFullRootfsLayer pulls ALL of the app image's layers
// (bottom-to-top), calls rootfs.Builder.BuildFullRootfs, and stamps
// the resulting ext4 to the same appsKey the two-drive path uses
// (ADR-141 §Decision 4: shared StorageKey shape). No drive0 base
// pull — full-rootfs images are self-contained.
//
// The auth wire mirrors aboveBaseLayers (M6 two-drive path): the
// app manifest + app blobs carry appAuth; no base is consulted.
func (h *Handler) buildFullRootfsLayer(
	ctx context.Context,
	app state.App,
	dep state.Deployment,
	acct state.Account,
	manifest api.AppManifest,
	appAuth *oci.BasicAuth,
	prepared preparedContainerWorkload,
) error {
	mp, ok := h.oci.(oci.ManifestPuller)
	if !ok {
		return fmt.Errorf("imaged: full-rootfs requires oci.ManifestPuller; got %T", h.oci)
	}
	ref := prepared.Reference
	appRepo := repoWithHost(ref)
	if appRepo == "" {
		return fmt.Errorf("imaged: cannot derive repo from %q", dep.ImageDigest)
	}
	start := time.Now()
	appManifest, err := pullManifestWithAuth(ctx, mp, ref, appAuth)
	h.ops.ObserveImagedOCIPull("manifest", pullResult(err), time.Since(start))
	if err != nil {
		return fmt.Errorf("imaged: full-rootfs manifest: %w", err)
	}
	// Issue #461 / ADR-062: stamp credential used after a
	// successful app manifest pull on the full-rootfs path too —
	// every authenticated pull above this line was either app
	// manifest, app config, or app blob.
	refHost := ""
	if parsedRef, parseErr := oci.ParseReference(ref); parseErr == nil {
		refHost = parsedRef.APIHost()
	}
	h.markRegistryCredentialUsed(ctx, app, refHost, appAuth)

	if len(appManifest.Layers) == 0 {
		return fmt.Errorf("imaged: full-rootfs image has zero layers")
	}
	closers := make([]io.ReadCloser, 0, len(appManifest.Layers))
	for _, l := range appManifest.Layers {
		start := time.Now()
		rc, err := pullBlobWithAuth(ctx, mp, appRepo, l.Digest, appAuth)
		h.ops.ObserveImagedOCIPull("blob", pullResult(err), time.Since(start))
		if err != nil {
			for _, c := range closers {
				_ = c.Close()
			}
			return fmt.Errorf("imaged: full-rootfs pull blob %s: %w", l.Digest, err)
		}
		closers = append(closers, rc)
	}
	defer func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}()

	verified, err := wrapContainerLayerReaders(ctx, prepared, closers, 0)
	if err != nil {
		return err
	}
	readers := layersAsReaders(verified)
	be, err := h.storageFor()
	if err != nil {
		return fmt.Errorf("imaged: full-rootfs storage backend: %w", err)
	}
	appsKey := storagekey.AppLayer(app.Slug, dep.ID)
	sbomKey := h.sbomStorageKeyForDeployment(ctx, dep.ID)
	sbomRun := h.syftRun
	// Direct OCI deployments have no source build row and therefore no
	// build-scoped SBOM storage key. Vulnerability and secret scans still run
	// on the resulting filesystem; skip only the source-build SBOM emission
	// instead of passing an impossible half-configured pair to rootfs.Builder.
	if sbomKey == "" {
		sbomRun = nil
	}

	res, err := h.builder.BuildFullRootfs(ctx, rootfs.BuildFullRootfsInput{
		Layers:         readers,
		Manifest:       manifest,
		GuestInitPath:  h.guestInitPath,
		Plan:           acct.Plan,
		Storage:        be,
		StorageKey:     appsKey,
		SBOMRun:        sbomRun,
		SBOMStorageKey: sbomKey,
		CommandPATH:    fullRootfsCommandPATH(ctx, h.store, app, dep, manifest),
		// BuildFullRootfs derives the image's merged /etc/passwd resolver
		// while applying the pulled layers; no host-side passwd data is used.
		Resolver: nil,
	})
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "build full-rootfs")
		return fmt.Errorf("imaged: build full-rootfs: %w", err)
	}
	h.updateBuildProvenanceSBOM(ctx, dep.ID, res.SBOMKey)
	prepared, err = consumedContainerLayers(prepared, readers, 0)
	if err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "verify consumed full-rootfs layers")
		return err
	}
	if err := h.publishContainerRootfs(ctx, app, dep, prepared, "", "full-rootfs", appsKey, res); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "stamp full-rootfs")
		return fmt.Errorf("imaged: stamp full-rootfs: %w", err)
	}
	if err := h.replicateLayer(ctx, appsKey); err != nil {
		_ = h.markDeployFailed(ctx, dep.ID, err, "replicate app layer")
		return err
	}
	h.log.Info("imaged: build app layer (full-rootfs)",
		"app", app.Slug,
		"digest", dep.ImageDigest,
		"key", res.ImageKey,
		"bytes", res.ContentBytes,
		"layers", len(appManifest.Layers),
		"plan", string(acct.Plan),
	)
	return nil
}
