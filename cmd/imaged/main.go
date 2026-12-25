// Command imaged — image and snapshot service (spec §4.6).
//
// imaged owns OCI→bootable-rootfs conversion (the two-drive scheme), base/runner
// images, and snapshot GC. It turns the layers ABOVE a shared base into a per-app
// ext4 app layer, injects guest-init + the app.json contract, and enforces the
// plan's app-layer cap. Never flatten to one rootfs per app (spec §4.6).
//
// M8 wiring: the daemon owns a Loop that drives
//
//   - the LISTEN subscriber (deployment_changed, build_queued, snapshot_boot,
//     snapshot_written, app_changed),
//   - the nightly GC (per-app keep current+previous; fleet budget pressure
//     evicts from the heaviest accounts first),
//   - a one-shot FC-version sweep on startup that marks all stale-version
//     snapshots stale (ADR-005).
//
// runDeps is the DI seam for tests (mirror cmd/schedd/main.go).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/cosign"
	"github.com/onebox-faas/faas/pkg/daemonenv"
	"github.com/onebox-faas/faas/pkg/daemonunit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/durableentity/validatorbundle"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/manifest"
	"github.com/onebox-faas/faas/pkg/objectgc"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagegrant/secretdgrant"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/wire"
)

func main() {
	if code, ok := runBaseProvenanceCommand(os.Args[1:], os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	wire.Daemon("imaged", run)
}

// runDeps is the DI seam for tests. Production wires every field via
// defaultDeps(); tests swap one or two. Mirrors cmd/schedd/main.go::runDeps.
type runDeps struct {
	openDB    func(ctx context.Context, url string) (*pgxpool.Pool, error)
	migrate   func(ctx context.Context, pool *pgxpool.Pool) error
	lvUsedPct func(ctx context.Context) (float64, error)
	detectFC  func(ctx context.Context) (string, error)
	now       func() time.Time
	// configPath is the on-disk TOML path; ADR-122 introduces a
	// minimal cmd/imaged/config.go that LoadConfig reads. Empty
	// defaults to /etc/faas/imaged.toml in defaultDeps.
	configPath string
	// loadConfig is the seam tests use to inject a pre-built
	// *Config without writing to disk. nil in production →
	// LoadConfig(configPath).
	loadConfig func(path string) (*Config, error)
	// capCheck: DEPLOY-1 / ADR-075 capdecl gate seam. nil →
	// runtimecheck.MustCheckOnBoot(capsDecl, log, nil) which
	// exits on violation in production. Tests inject
	// func() error { return nil } to bypass the live capset
	// (the runner lacks the production capset, and
	// MustCheckOnBoot's os.Exit on violation would kill the
	// test process). Review finding M2: this seam now matches
	// the vmmd shape — every daemon's runtimecheck boot gate
	// is overridable for tests.
	capCheck func() error
}

func defaultDeps() runDeps {
	return runDeps{
		openDB: func(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
			return db.OpenWithAppName(ctx, dsn, "faas-imaged")
		},
		migrate: func(ctx context.Context, pool *pgxpool.Pool) error {
			// F2 / ADR-124: acquires pg_advisory_lock; safe for fleet bootstrap.
			return db.MigrateUp(ctx, pool)
		},
		lvUsedPct:  imaged.DefaultFcVolumeUsedPct(envOr("FAAS_STORAGE_ROOT", defaultStorageRoot)),
		detectFC:   imaged.DetectFirecrackerVersion,
		now:        time.Now,
		configPath: imagedConfigPath(flag.Lookup),
		loadConfig: LoadConfig,
	}
}

func imagedConfigPath(lookup func(string) *flag.Flag) string {
	const fallback = "/etc/faas/imaged.toml"
	if lookup == nil {
		return fallback
	}
	if configFlag := lookup("config"); configFlag != nil {
		if path := configFlag.Value.String(); path != "" {
			return path
		}
	}
	return fallback
}

func run(ctx context.Context, log *slog.Logger) error {
	return defaultDeps().run(ctx, log)
}

func (d runDeps) run(ctx context.Context, log *slog.Logger) error {
	contractEnv, err := daemonenv.Load("imaged")
	if err != nil {
		return err
	}
	getenv := contractEnv.Get

	// DEPLOY-1 / ADR-075 capdecl gate. imaged's capsDecl
	// asserts no cap_sys_admin in Bnd (review finding M1).
	// A future PR that brings back
	// AmbientCapabilities=cap_sys_admin would trip this check
	// at boot, not silently at the first mount syscall. The
	// capCheck seam lets tests stub out the live /proc/self
	// status check (the test runner's cap set does not match
	// the production EX44 cap set).
	capCheck := d.capCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}
	ops := wire.NewOpsMetrics("imaged")
	traceShutdown, traceErr := trace.InitTracerWithRegistry(ctx, "imaged", wire.Version, log, ops.Registry(), ops.MetricPrefix())
	if traceErr != nil {
		return fmt.Errorf("imaged: init tracing: %w", traceErr)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := traceShutdown(shutdownCtx); err != nil {
			log.Warn("imaged: trace shutdown failed", "err", err)
		}
	}()

	// ADR-122 / follow-on to imaged env-only config (issue #995
	// post-merge audit): load /etc/faas/imaged.toml with defaults.
	// Missing file is not an error — the defaults produce a working
	// daemon. The pre-existing FAAS_IMAGED_METRICS_ADDR env overlay
	// is honoured by GetMetricsAddr below.
	loadCfg := d.loadConfig
	if loadCfg == nil {
		loadCfg = LoadConfig
	}
	cfgPath := d.configPath
	if cfgPath == "" {
		cfgPath = "/etc/faas/imaged.toml"
	}
	imgCfg, err := loadCfg(cfgPath)
	if err != nil {
		return err
	}

	// Gate-B box-role gate. imaged is a compute-only daemon — it
	// refuses to start under RoleControlPlane. The role is resolved
	// from TOML role (post-ADR-122) with FAAS_IMAGED_ROLE as the
	// env-overlay (role.FromConfig falls back to the second arg
	// when the first is empty). Default RoleSingleBox so single-box
	// dev boots unmoved. The gate runs before d.openDB so a
	// misconfigured boot doesn't waste a Postgres connection.
	if err := role.Require("imaged", role.FromConfig(string(imgCfg.Role), "FAAS_IMAGED_ROLE"),
		role.RoleSingleBox, role.RoleComputeOnly); err != nil {
		return err
	}

	// Mega-PR-A (issue #911 / ADR-110 PR-1): capture FAAS_NODE_NAME
	// before any control-plane handshake so the boot log carries
	// the identity. imaged has NO TOML NodeName field today — the
	// env var is read directly here. The systemd drop-in
	// (deploy/ansible/roles/compute_only_service/files/
	// faas-imaged.service.d/99-faas-node-name.conf) is the single
	// source of truth. Empty + log.Info("legacy single-box") mirrors
	// the schedd owner-node line. (Future improvement: lift
	// NodeName into cmd/imaged/config.go so it matches the
	// schedd/meterd/builderd shape — out of scope for ADR-122.)
	if nodeName := getenv("FAAS_NODE_NAME"); nodeName != "" {
		log.Info("imaged owner node", "node_name", nodeName)
	} else {
		log.Info("imaged: legacy single-box (FAAS_NODE_NAME unset)")
	}

	// PR-5 / issue #911 — manifest reconcile against FAAS_BUILDER_BASE_REF.
	// When FAAS_MANIFEST_PATH is set, load the split-box deployment
	// manifest and assert the manifest's release.builder_base_digest
	// (a sha256 digest from PR-0's schema) matches the resolved
	// FAAS_BUILDER_BASE_REF. A drift between what the manifest
	// promises and what imaged actually loads is silent today; PR-5
	// makes it fatal at boot, pointing the operator at
	// `gregale manifest validate`. Single-box installs that don't
	// carry a manifest are unaffected (env-only behaviour).
	if err := reconcileManifestBuilderBase(); err != nil {
		return err
	}

	pool, err := d.openDB(ctx, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := d.migrate(ctx, pool); err != nil {
		return err
	}

	store := state.NewPgStore(pool, state.WithTrafficAppsDomain(imgCfg.GetAppsDomain(getenv)))
	// Register the same canonical OpenAPI projector as apid. imaged owns the
	// snapshot_written → live transition, so the capture and the contract gate
	// must be wired in this process too.
	openapidiff.RegisterStateCapture()
	builder := rootfs.NewBuilder(wire.ExecRunner{})

	// ADR-038 / Tier 3 phase 3: validate the build-attestation
	// signing key at startup. The path defaults to
	// /etc/faas/secrets/sign.key (root:root 0400 or 0440);
	// FAAS_SIGN_KEY overrides for test harnesses + dev boxes
	// that don't have the canonical path. Fail-loud on
	// missing/insecure perms — silent insecure boots are the
	// failure mode ADR-038 §Consequences Compatibility calls
	// out. The actual signer is constructed below (after
	// storage is wired) via cosign.NewLocalSigner, which does
	// its own LoadPrivateKeyFile call — the parse is cheap
	// (PKCS8 in-memory, the previous read is cached by the
	// kernel), but holding the path string here also lets
	// NewLocalSigner own the single Load path.
	signKeyPath := envOr("FAAS_SIGN_KEY", cosign.DefaultSignKeyPath)
	// Eager mode check: fail-loud BEFORE we touch storage or
	// the DB pool so a missing sign.key gets the operator-facing
	// "run `faas sign-keys init`" message without a confusing
	// storage-dial error stacked on top.
	// ADR-20261109170000: with signd signing app layers this node holds no
	// signing key at all.
	signdSigns := os.Getenv("FAAS_ARTIFACT_SIGNER") == "signd"
	if !signdSigns {
		if _, err := os.Stat(signKeyPath); err != nil {
			return fmt.Errorf("imaged: sign key %q: %w (run `gregalectl sign-keys init` to provision)", signKeyPath, err)
		}
		log.Info("imaged: build attestation sign key present", "key", signKeyPath)
	}

	// Real registry v2 puller: resolves an image deploy's digest-pinned
	// reference against the public registry. The HTTP transport enforces
	// the egress denylist (RFC1918 / link-local / metadata / CGN / SMTP)
	// at dial time so a customer-side OCI reference that resolves (or
	// DNS-rebinds) to a private address is refused before any data leaves
	// the box (spec §11, issue #27).
	//
	// FAAS_OCI_INSECURE=1 swaps the egress-guarded client for a plain
	// http.Client AND flips the OCI scheme to http. Test harness only —
	// never set in production. Lets the e2e tests pull from an httptest
	// registry bound to loopback (which the egress guard denies and which
	// serves plain HTTP, not HTTPS).
	pullerOpts := []oci.Option{
		oci.WithHTTPClient(oci.NewEgressHTTPClient()),
		oci.WithTimeout(ociPullTimeout()),
	}
	if os.Getenv("FAAS_OCI_INSECURE") == "1" {
		log.Warn("FAAS_OCI_INSECURE=1 — egress guard disabled, e2e test mode only")
		pullerOpts = []oci.Option{
			oci.WithHTTPClient(&http.Client{}),
			oci.WithEndpoint("http", ""),
			oci.WithTimeout(ociPullTimeout()),
		}
	}
	// OCI-backed deployments get a node-local content-addressed blob cache by
	// default. Local-storage deployments can opt in with the explicit env var
	// without changing their existing storage layout. The cache is separate
	// from final ext4 artifacts because registry blobs are immutable and can be
	// shared by every deployment that references the same digest.
	blobCacheRoot := strings.TrimSpace(os.Getenv("FAAS_OCI_BLOB_CACHE_DIR"))
	if blobCacheRoot == "" && storage.IsRemoteBackendKind(envOr("FAAS_STORAGE_BACKEND", "local")) {
		blobCacheRoot = filepath.Join(envOr("FAAS_STORAGE_CACHE_DIR", "/var/lib/faas/cache"), "oci-blobs")
	}
	if blobCacheRoot != "" {
		blobCacheMaxBytes := ociBlobCacheMaxBytes()
		blobCache, cacheErr := oci.NewDiskBlobCache(blobCacheRoot, blobCacheMaxBytes)
		if cacheErr != nil {
			return fmt.Errorf("imaged: initialize OCI blob cache: %w", cacheErr)
		}
		blobCache.SetObserver(oci.BlobCacheObserverFuncs{
			Hit:      ops.ImagedOCIBlobCacheHit,
			Miss:     ops.ImagedOCIBlobCacheMiss,
			Eviction: ops.ImagedOCIBlobCacheEviction,
		})
		pullerOpts = append(pullerOpts, oci.WithBlobCache(blobCache))
		log.Info("imaged: OCI blob cache enabled", "root", blobCache.Root(), "max_bytes", blobCacheMaxBytes)
	}
	// ADR-20261025114554: anonymous Docker Hub pulls go through the
	// operator's mirrors first, since Docker Hub limits them per IP.
	mirrors, err := api.ParseDockerHubMirrors(os.Getenv(api.DockerHubMirrorsEnv))
	if err != nil {
		return fmt.Errorf("imaged: %w", err)
	}
	if len(mirrors) > 0 {
		pullerOpts = append(pullerOpts, oci.WithDockerHubMirrors(mirrors, func(mirror string, err error) {
			log.Warn("imaged: Docker Hub mirror failed; trying the next source", "mirror", mirror, "err", err)
		}))
		log.Info("imaged: Docker Hub mirrors enabled", "mirrors", mirrors)
	}
	puller := oci.NewRegistryClient(pullerOpts...)
	log.Info("imaged: oci puller ready", "timeout_s", int(ociPullTimeout().Seconds()))

	notifier := dbNotifier{pool: pool}
	guestInitPath := guestInitPathFromEnv()
	appsRoot := envOr("FAAS_APPS_ROOT", "/var/lib/faas/apps")

	// #96 / ADR-025 axis 2: build the StorageBackend the imaged Handler
	// publishes through. The env-driven fork (FAAS_STORAGE_BACKEND) lets
	// operators route the same call sites through a remote OCI
	// distribution-spec backend instead of the local FS layout — the
	// PrefixRouter / apps-fc split only applies to the local driver.
	storageBackend, err := storage.BackendFromEnvContext(ctx)
	if err != nil {
		return fmt.Errorf("imaged: %w", err)
	}
	// ADR-20261115180000: in defer mode the shared store's deletes become
	// requests the control plane's object GC decides.
	if deferred, err := objectgc.DeferFromEnv(getenv, storageBackend, store, "imaged"); err != nil {
		return fmt.Errorf("imaged: %w", err)
	} else if deferred {
		log.Info("imaged: shared-store deletes deferred to the control plane")
	}
	// ADR-20261117190000: with FAAS_STORAGE_ACCESS=secretd the node holds no
	// store credential; each object is reached through a secretd grant.
	if _, closeGrants, err := secretdgrant.FromEnv(ctx, getenv, storageBackend, "imaged", log); err != nil {
		return err
	} else {
		defer closeGrants()
	}
	indexedSnapshots, err := reconcileSnapshotRepositoryIndex(ctx, store, storageBackend)
	if err != nil {
		return fmt.Errorf("imaged: reconcile snapshot repository index: %w", err)
	}
	if _, ok := storageBackend.(storage.SnapshotRepositoryIndexer); ok {
		log.Info("imaged: snapshot repository index reconciled", "deployment_count", indexedSnapshots)
	}
	storageKind := envOr("FAAS_STORAGE_BACKEND", "local")
	switch storageKind {
	case "oci":
		log.Info("imaged: storage backend = oci", "registry", envOr("FAAS_OCI_REGISTRY", ""))
	case "gcs":
		log.Info("imaged: storage backend = gcs", "bucket", envOr("FAAS_GCS_BUCKET", ""),
			"fallback", envOr("FAAS_STORAGE_FALLBACK_BACKEND", ""))
	case "s3":
		log.Info("imaged: storage backend = s3", "bucket", envOr("FAAS_S3_BUCKET", ""),
			"endpoint", envOr("FAAS_S3_ENDPOINT", ""),
			"fallback", envOr("FAAS_STORAGE_FALLBACK_BACKEND", ""))
	default:
		log.Info("imaged: storage backend = local", "fc_root", envOr("FAAS_STORAGE_ROOT", "/srv/fc"),
			"apps_root", appsRoot)
	}

	// ADR-038: now that storage is wired, construct the production
	// LocalSigner. NewLocalSigner owns the canonical LoadPrivateKeyFile
	// call (mode check + PKCS8 parse); the earlier os.Stat guard above
	// is the eager fail-loud so a missing sign.key gets the
	// operator-facing "run `faas sign-keys init`" message BEFORE the
	// storage-backend dial errors confuse the failure surface.
	// In signd mode there is no local signer: signd signs app and sidecar
	// layers, and runtime bases and the agent layer, which no verifier
	// checks, are published unsigned (ADR-20261109170000 slice 3).
	var local rootfs.Signer
	if !signdSigns {
		signer, err := cosign.NewLocalSigner(signKeyPath, storageBackend, log)
		if err != nil {
			return fmt.Errorf("imaged: build signer: %w", err)
		}
		// ADR-20261109170000: v2 signatures bind each layer to its storage
		// key, so a signed layer copied over another app's key fails
		// verification. Every verifier reads v2 since v0.1.18-rc.333, so v2
		// is the default; v1 stays as an explicit rollback only.
		v2 := true
		switch format := os.Getenv("FAAS_ARTIFACT_SIGNATURE_FORMAT"); format {
		case "", "v2":
		case "v1":
			v2 = false
		default:
			return fmt.Errorf("imaged: FAAS_ARTIFACT_SIGNATURE_FORMAT=%q: want v1 or v2", format)
		}
		signer.WithSignatureV2(v2)
		log.Info("imaged: artifact signature format", "v2", v2)
		local = signer
	}
	layerSigner, closeSigner, err := artifactSignerFromEnv(ctx, os.Getenv, local, storageBackend, log)
	if err != nil {
		return err
	}
	defer closeSigner()
	builder.WithSigner(layerSigner)
	// One per-daemon Prometheus registry, shared by the handler
	// (OCI-pull observations inside aboveBaseLayers + buildImageLayer)
	// and the /metrics listener below. PR #132 constructed two
	// separate registries — the handler recorded into one, the listener
	// served an empty one, so /metrics never showed observed series.
	// (Fixup for PR #132: rules in deploy/ansible/roles/prometheus/
	// files/faas.rules.yml depend on imaged_oci_pull_duration_seconds
	// being live, not empty.)
	wire.BootStamps(ctx, "imaged", ops)
	wire.RegisterDefaultOps(ops)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(ops, pool)
	// M-1 / ADR-136 §Decision 2: wire pkg/rootfs's per-layer
	// ownership-clamp + skipped-entry counters onto the daemon's
	// OpsMetrics so imaged_ownership_clamp_total{reason} and
	// imaged_layer_entry_skipped_total surface on /metrics. The
	// setter is idempotent — call once at boot.
	rootfs.SetOpsMetrics(ops)
	// ADR-1239: publish root-owned image files as root. The production unit
	// runs as faas-imaged with CAP_CHOWN; without it (an unprivileged dev
	// daemon) extraction keeps the previous ownership instead of failing.
	canChown := canChownToRoot()
	rootfs.SetPreserveRootOwnership(canChown)
	if !canChown {
		log.Warn("imaged: no CAP_CHOWN; root-owned image files keep the daemon's uid")
	}
	// ADR-054 acceptance: wire the LocalCacheBackend observer onto the
	// daemon's *wire.OpsMetrics so stale-fallback serves emit
	// `imaged_storage_cache_stale_fallback_total`. Uses
	// storage.AsCacheBackend so the observer attaches even when the
	// BackendFromEnv shape changes (a future metrics wrapper,
	// router-encloses-cache, etc.). Nil result is expected on
	// single-box local deploys — the cache is opt-in there and the
	// counter stays at zero forever.
	if cacheBE := storage.AsCacheBackend(storageBackend); cacheBE != nil {
		cacheBE.SetObserver(storage.LogCacheObserver{
			Logger: log,
			Next: storage.FuncCacheObserver(func() {
				ops.StorageCacheStaleFallback().Inc()
			}),
		})
	}
	// PR-E: wire oci.EgressDenyHook to the imaged-side counter so
	// the OCI dialer refusals surface as
	// imaged_oci_egress_deny_total{cidr,family}. The hook is
	// installed exactly once at daemon startup (the oci package
	// holds it as a package-level var; subsequent test runs would
	// override it but we never re-enter imaged's main in the same
	// process). Pre-instantiate the OCI-only extras so their
	// (cidr, family) series surface from boot (the catalog
	// portion is already pre-instantiated inside NewOpsMetrics).
	oci.EgressDenyHook = func(_ netip.Addr, counterName, family string) {
		ops.OCIEgressDeny(counterName, family).Inc()
	}
	for _, lbl := range oci.OCIOnlyDenyCounterLabels() {
		ops.OCIEgressDeny(lbl.CounterName, lbl.Family)
	}
	var artifactReplicator imaged.ArtifactReplicator
	if helper := os.Getenv("FAAS_ARTIFACT_REPLICATOR"); helper != "" {
		// The command helper copies a host-local apps/<slug>/<deployment>.ext4
		// file to the control plane. OCI storage is already the shared artifact
		// store, and its published layer has no required path under
		// FAAS_APPS_ROOT. Reject the mixed configuration at boot instead of
		// allowing every deployment to build successfully and fail during the
		// later snapshot handoff with "layer not found".
		if storage.IsRemoteBackendKind(envOr("FAAS_STORAGE_BACKEND", "local")) {
			return fmt.Errorf("imaged: FAAS_ARTIFACT_REPLICATOR is incompatible with remote artifact storage; unset the replicator")
		}
		if !filepath.IsAbs(helper) {
			return fmt.Errorf("imaged: FAAS_ARTIFACT_REPLICATOR=%q must be absolute", helper)
		}
		st, statErr := os.Stat(helper)
		if statErr != nil {
			return fmt.Errorf("imaged: FAAS_ARTIFACT_REPLICATOR=%q: %w", helper, statErr)
		}
		if st.IsDir() {
			return fmt.Errorf("imaged: FAAS_ARTIFACT_REPLICATOR=%q is a directory", helper)
		}
		artifactReplicator = imaged.CommandArtifactReplicator{Path: helper}
		log.Info("imaged: split-box artifact replicator enabled", "helper", helper)
	}

	// ADR-053: imaged asks vmmd to mount parent ext4 layers. In a split-box
	// deployment vmmd serves TCP with mTLS rather than the legacy local Unix
	// socket, so load the optional client cluster before constructing the
	// lazy client. All three paths empty preserves single-box behaviour.
	vmmTLS, err := wire.LoadClientTLSConfigWithPrefix(
		"vmm_",
		envOr("FAAS_VMM_TLS_CERT_PATH", ""),
		envOr("FAAS_VMM_TLS_KEY_PATH", ""),
		envOr("FAAS_VMM_TLS_CA_PATH", ""),
	)
	if err != nil {
		return fmt.Errorf("imaged: load vmmd client TLS: %w", err)
	}
	vmmTarget := envOr("FAAS_VMM_SOCK", imaged.DefaultVMMSock)
	if vmmTLS != nil {
		log.Info("imaged: vmmd mTLS client configured", "target", vmmTarget)
	}
	githubdTLS, err := wire.LoadClientTLSConfigWithPrefix(
		"githubd_",
		envOr("FAAS_GITHUBD_TLS_CERT_PATH", ""),
		envOr("FAAS_GITHUBD_TLS_KEY_PATH", ""),
		envOr("FAAS_GITHUBD_TLS_CA_PATH", ""),
	)
	if err != nil {
		return fmt.Errorf("imaged: load githubd client TLS: %w", err)
	}
	githubdTarget := envOr("FAAS_GITHUBD_TARGET_URL", envOr("FAAS_GITHUBD_SOCKET", "/run/faas/githubd.sock"))
	githubdClient, err := githubdgrpc.DialContext(ctx, githubdTarget, githubdTLS)
	if err != nil {
		return fmt.Errorf("imaged: dial githubd source-ref verifier: %w", err)
	}
	defer func() {
		if closeErr := githubdClient.Close(); closeErr != nil {
			log.Warn("imaged: close githubd client", "err", closeErr)
		}
	}()
	if githubdTLS != nil {
		log.Info("imaged: githubd mTLS client configured", "target", githubdTarget)
	}

	validatorArtifacts, artifactErr := validatorbundle.OpenArtifacts(getenv)
	if artifactErr != nil {
		return artifactErr
	}
	// ADR-20261029155852: check a platform base's provenance before building it.
	baseProvenance, err := newBaseProvenanceVerifier(getenv, puller, envOr("FAAS_STORAGE_ROOT", defaultStorageRoot), ops.Registry(), log)
	if err != nil {
		return err
	}
	// ADR-1155: on-demand collectors reach only accounts profile-captures is
	// released to; ADR-20261104141122: pool sizes only those
	// postgres_pool_sizing is released to.
	releases, err := startPlatformReleases(ctx, getenv, store, pool, log)
	if err != nil {
		return err
	}
	// ADR-20261205152258: the metal acceptance serves the upstream catalog
	// from its own registry; a named (production) node refuses the override.
	upstreamRegistry := strings.TrimSpace(getenv(imaged.TestUpstreamBaseRegistryEnv))
	if upstreamRegistry != "" && strings.TrimSpace(getenv("FAAS_NODE_NAME")) != "" {
		return fmt.Errorf("imaged: %s is test-only and cannot be set on named node %q", imaged.TestUpstreamBaseRegistryEnv, getenv("FAAS_NODE_NAME"))
	}
	var profileCapturesReleased func(platformflags.Subject) bool
	if getenv("FAAS_PROFILING_ON_DEMAND") == "1" {
		profileCapturesReleased = releases.profileCaptures
	}
	h := imaged.New(store, notifier, puller, builder, guestInitPath, appsRoot, log).
		WithValidatorArtifactCheck(validatorArtifacts.Check).
		WithNodeName(getenv("FAAS_NODE_NAME")).
		WithProfilingOnDemand(getenv("FAAS_PROFILING_ON_DEMAND") == "1").
		WithProfileCapturesRelease(profileCapturesReleased).
		WithIssueCaptureRelease(releases.issueCapture).
		WithPostgresPoolSizingRelease(releases.postgresPoolSizing).
		WithUpstreamBasesRelease(releases.upstreamBases).
		WithUpstreamBaseRegistry(upstreamRegistry).
		WithSharedImagesRelease(releases.sharedImages).
		WithDevLayerUploadAsync(releases.devLayerUploadAsync).
		WithContinuousProfiling(getenv("FAAS_PROFILING_ENABLED") == "1").
		WithStorage(storageBackend).
		WithExecutionEnvironments(os.Getenv("FAAS_EXECUTION_ENVIRONMENTS_ENABLED") == "1").
		WithGitHubSourceRefVerifier(githubdClient).
		WithRuntimeBaseStaging().
		WithDeferredDeployScans().
		WithReleasePrestage(prestageOnlyFromEnv(getenv)).
		WithBaseArtifactValidator(imaged.ValidateBaseArtifact).
		WithArtifactReplicator(artifactReplicator).
		WithOpsMetrics(ops).
		// Issue #299 / ADR-038 Phase 3 + Tier-2 ship blocker.
		// Wire the production runners explicitly so a misconfigured
		// imaged (e.g. an ansible role that forgets to install
		// grype/syft) is observable at startup rather than silently
		// falling through to a nil-runner scan/sbom that emits a
		// fail-closed CRITICAL=9999 placeholder on every build.
		// Without these wires the supply-chain gate at
		// pkg/fcvm/manager.go::bringUpScanCheck would refuse to boot
		// every staged ext4, masquerading the misconfig as a
		// "scan-critical" failure rather than the supply-chain
		// installation gap it actually is.
		WithGrypeRun(makeGrypeRunner(os.Getenv("FAAS_GRYPE_BIN"))).
		WithGrypeIdentityProbe(os.Getenv("FAAS_GRYPE_BIN"), os.Getenv("GRYPE_DB_CACHE_DIR")).
		WithRuntimeGrypeRun(makeRuntimeGrypeRunner(os.Getenv("FAAS_GRYPE_BIN"))).
		WithSyftRun(makeSyftRunner(os.Getenv("FAAS_SYFT_BIN"))).
		WithBaseProvenance(baseProvenance).
		// PR-A: layer-side secret-scan walker. Wired
		// unconditionally so the default in
		// pkg/imaged/secretscan.go::runDeployLayerSecretScan
		// fires — the same engine cmd/apid
		// (cmd/apid/secretscan.go::scanExtractedTreeSecrets)
		// uses, so the apid source-tree path and the imaged
		// image-layer path agree on patterns + severities.
		// Loud-fail on findings — see handler.go runDeployLayerSecretScan.
		WithSecretScanRun(makeSecretScanRunner()).
		// ADR-053: imaged asks vmmd to loopback-mount the parent
		// ext4 read-only for the parent-ref staging path. The
		// client is constructed eagerly but the gRPC conn is lazy
		// (first MountParentExt4ReadOnly call dials) so a vmmd
		// restart doesn't delay imaged startup. Default target
		// matches /run/faas/vmmd.sock (ADR-015); operators can
		// override with FAAS_VMM_SOCK for dev (e.g. a bufconn
		// test on a Mac).
		WithVMMClient(imaged.NewVMMClientWithTLS(vmmTarget, vmmTLS, log)).
		// ADR 20261022184951 amendment 1: native runtime snapshots live in
		// vmmd's private tree, which imaged only reads; vmmd removes them.
		// An absent tree (every node without native runtime capture) leaves
		// collection exactly as before.
		WithNativeRuntimeSnapshotRoot(envOr("FAAS_NATIVE_RUNTIME_SNAPSHOT_ROOT", "/srv/fc/native-snap"))
	if pool != nil {
		h.WithAgentTests(agentstore.New(pool))
	}
	// ADR-20261112170911: reuse an app layer whose inputs are unchanged,
	// off by default.
	layerReuse, err := imaged.ParseLayerReuse(getenv(imaged.LayerReuseEnv))
	if err != nil {
		return fmt.Errorf("imaged: %w", err)
	}
	if layerReuse {
		dir := filepath.Join(filepath.Dir(appsRoot), "layer-reuse")
		if cache := storage.AsCacheBackend(storageBackend); cache != nil {
			dir = imaged.LayerReuseDir(cache.Root())
		}
		h.WithLayerReuse(dir)
		log.Info("imaged: app layer reuse on", "index", dir)
	}
	releasePhaseEnabled, err := parseBoolEnv("FAAS_RELEASE_PHASE_ENABLED", getenv("FAAS_RELEASE_PHASE_ENABLED"))
	if err != nil {
		return err
	}
	h.WithReleasePhaseEnabled(releasePhaseEnabled)
	if releasePhaseEnabled {
		log.Info("imaged: deployment release phase enabled")
	}
	// ADR-20261020085706 amendment 13: an approved release held before its
	// release command waits out the break-glass release pause.
	h.WithReleasePause(startReleasePauseWatcher(ctx, store, pool, log))
	// ADR-20261029174438: prepare several deployments at once, on unless
	// FAAS_IMAGED_PARALLEL_PREP=false. db sizes imaged's direct pool from the
	// same variable.
	parallelPrep, err := db.ImagedParallelPrep(getenv(db.ImagedParallelPrepEnv))
	if err != nil {
		return fmt.Errorf("imaged: %s must be a boolean", db.ImagedParallelPrepEnv)
	}
	prepWorkers := 1
	if parallelPrep {
		prepWorkers = api.ImagedImagePrepWorkers
	}
	// Same gate and semantics as apid's contained recipe commands
	// (ADR-20261020150000): a contained rehearsal's release runs only when the
	// operator has qualified and enabled contained command execution.
	h.WithRehearsalCommandsEnabled(getenv("FAAS_REHEARSAL_COMMAND_EXECUTION") == "1")
	// Public-beta compute nodes require a configured public-origin smoke. The
	// verifier remains optional for single-box/offline development, but the
	// required flag installs it even when the URL is missing so deployments
	// fail closed with a durable, actionable receipt instead of going live
	// with smoke_not_configured.
	smokeRequired, err := parseBoolEnv("FAAS_API_HOSTING_SMOKE_REQUIRED", getenv("FAAS_API_HOSTING_SMOKE_REQUIRED"))
	if err != nil {
		return err
	}
	smokeURL := strings.TrimSpace(getenv("FAAS_API_HOSTING_SMOKE_URL"))
	appsDomain := strings.Trim(strings.TrimSpace(getenv("FAAS_APPS_DOMAIN")), ".")
	if err := validateHostingSmokeConfig(smokeRequired, smokeURL, appsDomain); err != nil {
		return err
	}
	h.WithHostingSmokeRequired(smokeRequired)
	if smokeURL != "" || smokeRequired {
		verifier := apihostingreceipt.Verifier{
			BaseURL: smokeURL, AppsDomain: appsDomain,
			Timeout: 60 * time.Second, RequestTimeout: 12 * time.Second,
			RetryInterval: time.Second, Required: smokeRequired,
			Authorize: func(ctx context.Context, deploymentID, token string, expiresAt time.Time) error {
				dep, err := store.DeploymentByID(ctx, deploymentID)
				if err != nil {
					return err
				}
				payload, err := json.Marshal(struct {
					AppID        string    `json:"app_id"`
					DeploymentID string    `json:"deployment_id"`
					Token        string    `json:"token"`
					ExpiresAt    time.Time `json:"expires_at"`
				}{dep.AppID, deploymentID, token, expiresAt})
				if err != nil {
					return err
				}
				return notifier.Notify(ctx, db.NotifyDeploymentSmokeChallenge, string(payload))
			},
		}
		// ADR-20261122220000 amendment 2: contract headers' ${secret:NAME}
		// references open through secretd for this node's verification lease.
		verificationSecrets, closeVerificationSecrets, err := verificationSecretsFromEnv(ctx, getenv, log)
		if err != nil {
			return err
		}
		defer closeVerificationSecrets()
		contracts := imaged.ContractVerification{Verifier: verifier, Store: store, Released: releases.verificationContracts,
			Secrets: verificationSecrets, NodeName: getenv("FAAS_NODE_NAME")}
		toolContracts := imaged.ToolContractGate{Verifier: verifier, Store: store, Secrets: verificationSecrets, NodeName: getenv("FAAS_NODE_NAME")}
		h.WithHostingSmoke(func(ctx context.Context, app state.App, dep state.Deployment) (apihostingreceipt.SmokeResult, error) {
			smoke, err := imaged.VerifyHostingDeploymentWithContract(ctx, verifier, store, app, dep)
			if err != nil {
				return smoke, err
			}
			// ADR-20261122220000: the app's gregale.verify.yaml runs only
			// after the candidate's own health and route checks pass.
			smoke, err = imaged.ApplyVerificationContract(ctx, contracts, app, dep, smoke)
			if err != nil {
				return smoke, err
			}
			// ADR-20261127191645: a listed MCP server's candidate must keep
			// the tool contract its paying customers were promised.
			return imaged.ApplyMCPToolContract(ctx, toolContracts, app, dep, smoke)
		})
		if smokeURL == "" {
			log.Warn("imaged: API hosting readiness smoke required but public origin is unset; deployments will fail closed")
		} else {
			log.Info("imaged: API hosting readiness smoke enabled", "base_url", smokeURL, "required", smokeRequired)
		}
	}

	// Issue #461 / ADR-062: load the host age identity so imaged
	// can transiently unseal per-app private-registry Basic Auth
	// passwords in the pull path. Same FAAS_HOST_AGE_IDENTITY_PATH
	// env var apid loads for MFA — they're the SAME key file
	// (vmmd writes it on wake). The identity stays in-process; we
	// never log it or write it to disk. Required only when an
	// app has a private-registry credential stored; with no
	// identity wired, the registry credential lookup is skipped
	// and pulls stay anonymous (matches Free plan + no-cred
	// Hobby paths).
	var legacyIdentities []*agekey.Identity
	if identityPath := envOr("FAAS_HOST_AGE_IDENTITY_PATH", ""); identityPath != "" {
		identities, err := secretbox.LoadFleetAndHostKeys(filepath.Dir(identityPath))
		if err != nil {
			return fmt.Errorf("imaged: load host age identity %q: %w", identityPath, err)
		}
		h.WithSecretboxIdentities(identities)
		legacyIdentities = identities
		log.Info("host age identity loaded for registry credential unseal",
			"path", identityPath)
	}
	// ADR 20261022111812: once the seal_domains role stages the build
	// domain, its identity opens private-registry passwords ahead of the
	// fleet and host identities. Crash captures keep those two; vmmd seals
	// every capture at the source, so they matter only for one captured in
	// plaintext. Once the domain is contracted the role unsets the path and
	// imaged runs on the domain alone.
	buildIdentities, err := loadBuildSealDomain(os.Getenv)
	if err != nil {
		return err
	}
	if len(buildIdentities) > 0 {
		h.WithRegistryIdentities(registryReaders(buildIdentities, legacyIdentities))
	} else if len(legacyIdentities) == 0 {
		log.Warn("FAAS_HOST_AGE_IDENTITY_PATH unset — registry credential unseal disabled (Free plan + anonymous-only deployments)")
	}
	// ADR-20261110210000 slice 3j-2: private images through secretd, so
	// this node never opens an app's registry password.
	registryProxy, closeRegistryProxy, err := registryProxyFromEnv(ctx, getenv, log)
	if err != nil {
		return err
	}
	defer closeRegistryProxy()
	if registryProxy != nil {
		h.WithRegistryProxy(registryProxy)
	}
	// ADR-20261110210000 slice 3g-3: a node whose build identity is retired
	// holds nothing that opens a registry password, and reports no build
	// domain, so FaasSealDomainIdentityMissing does not read it as a node
	// that lost its identity.
	buildRetired, err := buildRetiredFromEnv(getenv, registryProxy != nil)
	if err != nil {
		return err
	}
	if buildRetired {
		log.Info("build identity retired on this node: private images pull through secretd")
	} else {
		sealdomain.RegisterLoaded(ops.Registry(), sealdomain.Build, len(buildIdentities) > 0)
	}
	log.Info("build seal domain", "domain_identity", len(buildIdentities) > 0, "fleet_identity", len(legacyIdentities) > 0)

	// F3: function runner wiring. cmd/imaged refuses to come up if either
	// env var is set but the path doesn't exist on disk — silent omission
	// was the M6 bug (a function deploy would build a layer without
	// /usr/local/bin/faas-runner and FAILED on first wake).
	for _, kw := range []struct {
		envKey, runtime string
		apply           func(string)
	}{
		{"FAAS_FUNCTION_RUNNER_NODE22", imaged.RuntimeNode22, func(p string) { h.WithFunctionRunnerNode22(p) }},
		{"FAAS_FUNCTION_RUNNER_PYTHON312", imaged.RuntimePython312, func(p string) { h.WithFunctionRunnerPython312(p) }},
		{"FAAS_FUNCTION_RUNNER_GO124", imaged.RuntimeGo124, func(p string) { h.WithFunctionRunnerGo124(p) }},
		{"FAAS_FUNCTION_RUNNER_GO124_ALPINE", imaged.RuntimeGo124Alpine, func(p string) { h.WithFunctionRunnerGo124Alpine(p) }},
		{"FAAS_FUNCTION_RUNNER_NODE24", imaged.RuntimeNode24, func(p string) { h.WithFunctionRunnerNode24(p) }},
		{"FAAS_FUNCTION_RUNNER_PYTHON313", imaged.RuntimePython313, func(p string) { h.WithFunctionRunnerPython313(p) }},
	} {
		p := getenv(kw.envKey)
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("imaged: %s=%q: %w", kw.envKey, p, err)
		}
		kw.apply(p)
		log.Info("imaged: function runner wired", "runtime", kw.runtime, "path", p)
	}

	// Production base selection is per-runtime and comes from the
	// FAAS_DEPLOY_BASE_REF_<RUNTIME> environment contract. The old global
	// FAAS_DEPLOY_BASE_REF could make builderd and imaged select different
	// layers, so fail closed if it is still present. Only the e2e harness may
	// use the explicitly test-only global redirect to a local registry.
	if dbr := os.Getenv("FAAS_DEPLOY_BASE_REF"); dbr != "" {
		return fmt.Errorf("imaged: FAAS_DEPLOY_BASE_REF is retired; set FAAS_DEPLOY_BASE_REF_<RUNTIME> instead")
	}
	if dbr := os.Getenv("FAAS_TEST_DEPLOY_BASE_REF"); dbr != "" {
		if node := strings.TrimSpace(os.Getenv("FAAS_NODE_NAME")); node != "" {
			return fmt.Errorf("imaged: FAAS_TEST_DEPLOY_BASE_REF is test-only and cannot be set on named node %q", node)
		}
		h.WithDeployBaseRef(dbr)
		log.Info("imaged: test deploy base ref override", "ref", dbr)
	}

	// Issue #571 PR-A2: construct the daemon-level readiness probe
	// independently of the optional metrics listener. systemd's
	// Type=notify state must use the same storage/cache signal as
	// /readyz even when metrics are disabled.
	cacheRoot := ""
	if cache := storage.AsCacheBackend(storageBackend); cache != nil {
		cacheRoot = cache.Root()
	}
	imagedProbe := buildImageReadinessProbe(envOr("FAAS_STORAGE_BACKEND", "local"), envOr("FAAS_STORAGE_ROOT", defaultStorageRoot), cacheRoot)
	registerDatabaseReadiness(ctx, imagedProbe, pool)
	imagedProbe.SetReadyObserver(func(ready bool, reason string) {
		ops.MarkReady("imaged", ready, reason)
	})
	defer imagedProbe.Drain("imaged", log)
	// H10-105: the listener below starts before boot staging so a long
	// re-stage (scan renewals, a rebuilt base) keeps up==1 instead of paging
	// FaasDaemonDown. /readyz, the ready metric and systemd READY still wait
	// for staging through this signal.
	bootStaging := imagedProbe.Register()
	bootStaging.Set(false, "staging boot-critical bases")

	// Optional /metrics listener (this PR). Mirrors cmd/apid/main.go
	// and cmd/builderd/main.go:146-157 — separate bind so a port
	// collision can't take the daemon down. Defaults to 127.0.0.1:9102
	// so an operator typo (or a missing env var in prod) can't accidentally
	// expose the internal registry to the public network — series like
	// imaged_oci_pull_duration_seconds{op,result} leak per-deploy timing
	// shape (review finding #1 on PR #132). Loopback bind is safe because
	// the local Prometheus scrapes from the box itself.
	//
	// Disable semantic (ADR-122 follow-on): set `metrics_addr = ""` in
	// /etc/faas/imaged.toml to disable the listener. The env overlay
	// (FAAS_IMAGED_METRICS_ADDR) does NOT disable when set to empty
	// string — both unset and empty env fall through to the TOML
	// default via GetMetricsAddr's `v != ""` gate (same conflation
	// the legacy envOr had). The legacy behaviour was already broken
	// in this respect; ADR-122 propagated it rather than fixing it.
	// Future improvement: distinguish "unset" from "explicit empty"
	// in the env overlay (e.g. via os.LookupEnv). Out of scope for
	// this PR.
	//
	// Bind target resolves via cfg.GetMetricsAddr: env wins when
	// non-empty, else TOML metrics_addr, else the default in
	// cmd/imaged/config.go::LoadConfig.
	// The pre-stage one-shot runs beside the serving imaged with the same
	// config, so it never binds the metrics listener.
	metricsAddr := imgCfg.GetMetricsAddr(os.Getenv)
	if metricsAddr != "" && !prestageOnlyFromEnv(getenv) {
		_, stopMetrics, err := startImagedMetricsListener(ctx, metricsAddr, imgCfg, ops, imagedProbe, log)
		if err != nil {
			return err
		}
		defer stopMetrics()
	}

	// F1 + F2: stage the builder-base ext4 on startup, then hand off to the
	// M8 loop which drives the LISTEN subscriber + nightly GC + one-shot FC
	// sweep. The stage is still required for cold-boot of builder microVMs
	// (see spec §4.6 two-drive scheme).
	baseRef, err := builderBaseRefFromEnv()
	if err != nil {
		return err
	}
	arch := imaged.BuilderArch()
	// ADR-20261026181418: publish and read each gated runtime base under the
	// shared keys of this release's generation, before anything stages one.
	routedBases, err := h.RouteBaseGenerations(arch, getenv)
	if err != nil {
		return err
	}
	log.Info("imaged: runtime bases routed to their generation keys", "bases", routedBases)
	basePath := builderBasePathFromEnv(arch)
	// #96 / ADR-025 axis 2: EnsureBaseExt4 publishes via the StorageBackend
	// under storagekey.BaseForArch / storagekey.BaseDigestForArch, partitioned
	// by the imaged binary's host arch (issue #197 B3.3). basePath is the
	// canonical local resolution target for Grype and builderd identity checks;
	// explicit FAAS_BUILDER_BASE_PATH remains a development harness override.
	baseKey := storagekey.BaseForArch("builder", arch)
	digestKey := storagekey.BaseDigestForArch("builder", arch)
	var baseRes imaged.BaseStageResult
	err = h.RetryStaleBase(ctx, "builder", func() (err error) {
		baseRes, err = h.EnsureBaseExt4(ctx, baseRef, baseKey, digestKey, basePath, "", "")
		return err
	})
	if err != nil {
		return fmt.Errorf("imaged: stage builder base %s → %s: %w", baseRef, basePath, err)
	}
	h.WithLegacyParentDeferral(prestageOnlyFromEnv(getenv))
	assignedBases, err := h.EnsureAssignedBases(ctx, arch, getenv)
	if err != nil {
		return err
	}
	h.StageExecutionProfiles(ctx, arch, getenv)
	markerLayers, err := h.EnsureExecutionMarkerLayers(ctx, getenv)
	if err != nil {
		return err
	}
	if len(markerLayers) > 0 {
		log.Info("imaged execution marker layers published", "keys", markerLayers)
	}
	agentBases, err := h.EnsureAgentRunDrives(ctx, arch, getenv)
	if err != nil {
		return err
	}
	for _, base := range agentBases {
		log.Info("imaged agent base ready", "digest", base.ConfigDigest, "skipped", base.Skipped)
	}
	// ADR-20261204214006 §5: drive1 of database task VMs, published only
	// on the exact opt-in.
	taskLayer, err := h.EnsurePostgresDatabaseTaskLayer(ctx, arch, getenv)
	if err != nil {
		return err
	}
	if taskLayer != "" {
		log.Info("imaged database task layer ready", "key", taskLayer)
	}
	if prestageOnlyFromEnv(getenv) {
		// ADR-20261024191249: the rolled vmmd must be able to boot every
		// runtime base the release configures, not only those of the apps
		// this node owns (rc.293: fsn-2 owned none and published nothing).
		releaseBases, err := h.EnsureReleaseBases(ctx, arch, getenv, assignedBases)
		if err != nil {
			return err
		}
		log.Info("imaged runtime-base pre-stage complete",
			"arch", arch,
			"assigned_runtimes", assignedBases.Runtimes,
			"assigned_minimal", assignedBases.Minimal,
			"release_bases_published", releaseBases.Staged,
			"release_bases_current", releaseBases.Current,
			"release_bases_unpublished", releaseBases.Unpublished,
			"deferred_to_serving_imaged", append(assignedBases.Deferred, releaseBases.Deferred...),
		)
		return nil
	}

	loop := imaged.NewLoop(imaged.LoopConfig{
		Handler:          h,
		Store:            store,
		Pool:             pool,
		Log:              log,
		Now:              d.now,
		LvUsedPct:        d.lvUsedPct,
		DetectFC:         d.detectFC,
		AppsRoot:         appsRoot,
		StorageRoot:      envOr("FAAS_STORAGE_ROOT", "/srv/fc"),
		GCEvery:          envDuration("FAAS_GC_INTERVAL", 24*time.Hour),
		ImagePrepWorkers: prepWorkers,
		// PR-B: builderd owns the build-queue durability surface now;
		// imaged no longer runs a reaper tick or subscribes to
		// NotifyBuildQueued. FAAS_REAP_INTERVAL +
		// FAAS_REAP_THRESHOLD env vars retired.
	})

	bootStaging.Set(true, "")
	log.Info("imaged ready",
		"min_layer_mb", rootfs.MinLayerMB,
		"arch", arch,
		"builder_base_path", basePath,
		"builder_base_ref", baseRef,
		"builder_base_digest", baseRes.ConfigDigest,
		"builder_base_skipped", baseRes.Skipped,
		"runtime_bases", "assigned",
		"assigned_runtimes", assignedBases.Runtimes,
		"assigned_minimal", assignedBases.Minimal,
	)
	// ADR-567: keep every staged base byte-identical to its shared
	// publication so snapshots restore on any node (ADR-510).
	go h.RunBaseConvergence(ctx, imaged.BaseConvergenceInterval)
	// ADR-736 amendment 1: publish this release's function runtimes before
	// the first deploy needs them. It starts once imaged is ready, and neither
	// readiness nor a deploy waits for it.
	defer startRuntimeReleasePrestage(ctx, h, arch, getenv, log)()

	// ADR-053: release the vmmd gRPC conn on shutdown so SIGTERM
	// doesn't leak the dial. Idempotent on a nil receiver; the
	// VMMClient's Close is also nil-safe.
	defer func() {
		if err := h.CloseVMMClient(); err != nil {
			log.Warn("imaged: close vmm client", "err", err)
		}
	}()

	// All boot-critical storage and runtime bases are staged before this point.
	notifyStop := daemonunit.NotifyReadyWhen(ctx, imagedProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, wire.NewLiveness(), ops, log)()

	// Recover deploy handoffs that were emitted while imaged was restarting or
	// its LISTEN connection was down. The replay worker shares Loop's handler
	// with the low-latency subscriber. Both paths claim the same row and renew
	// ownership while work runs; the grace period only favors immediate delivery.
	go func() {
		err := db.RunNotificationOutboxForNode(ctx, pool, "imaged", getenv("FAAS_NODE_NAME"), []string{
			db.NotifyEnvironmentWorkloadImage,
			db.NotifySnapshotBoot,
			db.NotifySnapshotWritten,
			db.NotifyDeploymentReady,
			db.NotifyAppTaskChanged,
		}, func(ctx context.Context, n db.Notification) error {
			return loop.HandleNotification(ctx, n)
		}, log)
		if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			log.Warn("imaged: durable notification replay exited", "err", err)
		}
	}()
	// ADR-20261205152258: poll the upstream base catalog so a digest stays
	// matchable for 90 days after its tag moves on. Only while the flag's
	// kill switch is on: dark, imaged makes no registry calls for it.
	go h.RunUpstreamBaseIndex(ctx, releases.upstreamBasesOn)
	// ADR-20261225133000: prepare popular sandbox images before an account
	// asks for one, only while the flag's kill switch is on.
	go h.RunPopularImages(ctx, releases.sharedImagesOn)

	// ADR-20261204195146: finish the developer layer uploads a previous
	// process handed off and did not complete.
	if n, err := h.ResumeDevLayerUploads(ctx); err != nil {
		log.Warn("imaged: resume developer layer uploads", "err", err)
	} else if n > 0 {
		log.Info("imaged: resumed developer layer uploads", "count", n)
	}

	return loop.Run(ctx)
}

// runtimeReleasePrestageStopWait bounds how long shutdown waits for a cancelled
// pre-stage to remove its private staging objects.
const runtimeReleasePrestageStopWait = 10 * time.Second

type runtimeReleasePrestager interface {
	PrestageRuntimeReleases(ctx context.Context, arch string, envLookup func(string) string)
}

// startRuntimeReleasePrestage runs the pre-stage in the background and returns
// a stop that waits, for a bounded time, until it has cleaned up after ctx.
func startRuntimeReleasePrestage(ctx context.Context, h runtimeReleasePrestager, arch string, getenv func(string) string, log *slog.Logger) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.PrestageRuntimeReleases(ctx, arch, getenv)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(runtimeReleasePrestageStopWait):
			log.Warn("imaged: runtime release pre-stage still running at shutdown")
		}
	}
}

type snapshotRepositoryIndexStore interface {
	ListSnapshotDeploymentIDs(ctx context.Context) ([]string, error)
}

// reconcileSnapshotRepositoryIndex keeps the registry mutation on imaged,
// which owns the lifecycle credential. Schedd consumes the resulting index
// through its read-only storage credential when it audits snapshot drift.
func reconcileSnapshotRepositoryIndex(ctx context.Context, store snapshotRepositoryIndexStore, backend storage.StorageBackend) (int, error) {
	indexer, ok := backend.(storage.SnapshotRepositoryIndexer)
	if !ok {
		return 0, nil
	}
	deploymentIDs, err := store.ListSnapshotDeploymentIDs(ctx)
	if err != nil {
		return 0, fmt.Errorf("list snapshot deployment IDs: %w", err)
	}
	if err := indexer.ReconcileSnapshotRepositoryIndex(ctx, deploymentIDs); err != nil {
		return 0, err
	}
	return len(deploymentIDs), nil
}

func prestageOnlyFromEnv(getenv func(string) string) bool {
	return strings.TrimSpace(getenv("FAAS_IMAGED_PRESTAGE_ONLY")) == "1"
}

// dbNotifier adapts *pgxpool.Pool to imaged.Notifier by closing over the pool
// and delegating to db.Notify. Kept private here so pkg/imaged stays free of
// pgxpool imports.
type dbNotifier struct{ pool *pgxpool.Pool }

func (d dbNotifier) Notify(ctx context.Context, channel, payload string) error {
	if err := db.Notify(ctx, d.pool, channel, payload); err != nil {
		// A failed notification here is a soft error: the deployment row
		// is still authoritative. imaged logs the original event; the
		// notification is best-effort fan-out.
		return errors.New("imaged: notifier: " + err.Error())
	}
	return nil
}

// envOr returns the value of env key, or fallback when unset/empty.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// builderBasePathFromEnv returns the host-local compatibility path for the
// canonical builder storage key. Production storage is partitioned by host
// architecture, so the path must agree with storagekey.BaseForArch and
// builderd's default. Keep an explicit override for native/e2e harnesses,
// but never make a fresh production node silently stage the legacy
// builder-base.ext4 spelling again.
func builderBasePathFromEnv(arch string) string {
	if v := strings.TrimSpace(os.Getenv("FAAS_BUILDER_BASE_PATH")); v != "" {
		return v
	}
	root := envOr("FAAS_STORAGE_ROOT", "/srv/fc")
	return filepath.Join(root, "base", "runner-builder-"+arch+".ext4")
}

func parseBoolEnv(name, raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("imaged: %s must be a boolean", name)
	}
	return value, nil
}

func validateHostingSmokeConfig(required bool, baseURL, appsDomain string) error {
	if !required {
		return nil
	}
	if strings.TrimSpace(baseURL) == "" {
		return fmt.Errorf("imaged: required public hosting smoke is missing FAAS_API_HOSTING_SMOKE_URL")
	}
	if strings.Trim(strings.TrimSpace(appsDomain), ".") == "" {
		return fmt.Errorf("imaged: required public hosting smoke is missing FAAS_APPS_DOMAIN")
	}
	return nil
}

// builderBaseRefFromEnv resolves the builder image reference. Single-box
// development keeps the historical latest default; a named multi-box host
// must receive an explicit digest-pinned ref from deployment configuration.
// This prevents a public compute node from silently changing its builder
// rootfs when GHCR's mutable latest tag advances.
func builderBaseRefFromEnv() (string, error) {
	v := os.Getenv("FAAS_BUILDER_BASE_REF")
	if v == "" {
		if os.Getenv("FAAS_NODE_NAME") != "" {
			return "", errors.New("imaged: FAAS_BUILDER_BASE_REF is required and must be digest-pinned on a named multi-box host")
		}
		return imaged.BaseRefBuilder, nil
	}
	ref, err := oci.ParseReference(v)
	if err != nil || ref.Digest == "" {
		return "", fmt.Errorf("imaged: FAAS_BUILDER_BASE_REF %q must be a digest-pinned reference (e.g. registry.gregale.dev/img@sha256:...)", v)
	}
	return v, nil
}

const (
	canonicalGuestInitPath = "/opt/faas/current/bin/init"
	legacyGuestInitPath    = "/usr/local/bin/faas-guest-init"
)

// guestInitPathFromEnv resolves the boot-critical PID 1 binary. Older
// single-box units defaulted to ./init, which depends on an implicit working
// directory and silently left a stale guest-init inside an already-published
// runtime base when the checkout was not present there. Prefer the paths used
// by release installs, then keep the local checkout path as a development
// fallback.
//
// A historical production override pointed FAAS_GUEST_INIT at
// /usr/local/bin/faas-guest-init. That path is not release-managed and can
// survive an otherwise successful daemon rollout, which makes the base image
// embed an old PID 1. Once the canonical release binary exists, ignore that
// one legacy override so a base refresh cannot silently preserve stale guest
// code. Other explicit paths remain supported for local development.
func guestInitPathFromEnv() string {
	explicit := os.Getenv("FAAS_GUEST_INIT")
	return resolveGuestInitPath(explicit, []string{
		canonicalGuestInitPath,
		legacyGuestInitPath,
		"./init",
	}, func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	})
}

func resolveGuestInitPath(explicit string, candidates []string, exists func(string) bool) string {
	if explicit != "" {
		if explicit != legacyGuestInitPath || !exists(canonicalGuestInitPath) {
			return explicit
		}
	}
	for _, candidate := range candidates {
		if exists(candidate) {
			return candidate
		}
	}
	// Return the release path even when the install is incomplete so the
	// subsequent base-build error names the missing boot contract directly.
	return canonicalGuestInitPath
}

// envDuration parses a duration env var, returning fallback on parse error
// or empty string. Used for the GC tick override (FAAS_GC_INTERVAL).
func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

// ociPullTimeout returns the per-pull HTTP timeout for the OCI puller.
// The platform default lives at api.OCIPullTimeoutSeconds (currently 60s);
// operators may override on the daemon with FAAS_OCI_PULL_TIMEOUT_SECONDS.
// A non-positive or unparseable override falls back to the platform
// default — silent adoption of a garbage value would manifest as a wake
// that never returns.
func ociPullTimeout() time.Duration {
	v := os.Getenv("FAAS_OCI_PULL_TIMEOUT_SECONDS")
	if v == "" {
		return time.Duration(api.OCIPullTimeoutSeconds) * time.Second
	}
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return time.Duration(api.OCIPullTimeoutSeconds) * time.Second
	}
	return time.Duration(secs) * time.Second
}

// ociBlobCacheMaxBytes returns the byte budget for the node-local OCI blob
// cache. Invalid or non-positive values fall back to the platform default so
// a malformed environment override cannot prevent imaged from starting.
func ociBlobCacheMaxBytes() int64 {
	v := strings.TrimSpace(os.Getenv("FAAS_OCI_BLOB_CACHE_MAX_BYTES"))
	if v == "" {
		return oci.DefaultBlobCacheMaxBytes
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return oci.DefaultBlobCacheMaxBytes
	}
	return n
}

// makeGrypeRunner wires an explicit Grype subprocess runner bound
// to the operator-supplied binary path (issue #299 / ADR-055
// PR-2). The default empty string means "use PATH lookup",
// matching the production behaviour pkg/imaged/grype.go's
// defaultGrypeRun implements natively; cmd/imaged calls
// WithGrypeRun regardless so the supply-chain gate at
// pkg/fcvm/manager.go::bringUpScanCheck reports the real install
// location rather than a nil-stub placeholder. The closure
// shape mirrors defaultGrypeRun — see that function for the
// JSON parse contract. The PR-2 refactor changed the return
// type from map[string]int to *imaged.ScanResult; the
// underlying subprocess invocation is unchanged.
func makeGrypeRunner(bin string) func(ctx context.Context, dir string) (*imaged.ScanResult, error) {
	return func(ctx context.Context, dir string) (*imaged.ScanResult, error) {
		if bin != "" {
			return imaged.RunGrypeAt(ctx, bin, dir)
		}
		return imaged.RunGrype(ctx, dir)
	}
}

func makeRuntimeGrypeRunner(bin string) func(context.Context, string) (*imaged.ScanResult, error) {
	if bin == "" {
		bin = "grype"
	}
	return func(ctx context.Context, dir string) (*imaged.ScanResult, error) {
		return imaged.RunRuntimeGrypeAt(ctx, bin, dir)
	}
}

// makeSyftRunner wires an explicit Syft subprocess runner bound
// to the operator-supplied binary path (issue #299 / ADR-038
// Phase 3). As with makeGrypeRunner, the empty-string path means
// "use PATH lookup"; cmd/imaged calls WithSyftRun regardless so
// the SBOM populator at pkg/imaged/sbom.go::writeBuildSBOM emits
// real CycloneDX on every build rather than persisting nothing.
func makeSyftRunner(bin string) func(ctx context.Context, dir string) ([]byte, error) {
	return func(ctx context.Context, dir string) ([]byte, error) {
		if bin != "" {
			return imaged.RunSyftAt(ctx, bin, dir)
		}
		return imaged.RunSyft(ctx, dir)
	}
}

// makeSecretScanRunner wires the package-level default walker
// (PR-A, imaged-layer secret scan). No subprocess binary to
// configure — the walker is a pure-Go filepath.WalkDir + secretscan.ScanFile
// caller (mirrors cmd/apid::scanExtractedTreeSecrets). The harness
// exists for symmetry with makeGrypeRunner / makeSyftRunner so a
// future operator override (e.g. a `FAAS_SECRETSCAN_BIN` shim
// against a custom scanner) can land here without churning the
// WithSecretScanRun wiring in main().
func makeSecretScanRunner() func(ctx context.Context, dir, layer string) ([]secretscan.Finding, error) {
	return imaged.RunDeployLayerSecretScan
}

// reconcileManifestBuilderBase is the PR-5 / issue #911 manifest
// reconcile step. It runs before the openDB call so a manifest
// mismatch fails the boot BEFORE we spend a Postgres connection.
//
// Behaviour:
//   - FAAS_MANIFEST_PATH unset (single-box dev today): no-op.
//   - FAAS_MANIFEST_PATH set but file unreadable / invalid: fatal
//     (load-failure surfaces the same `gregale manifest validate`
//     path operators already use).
//   - manifest.release.builder_base_digest empty: no-op (the
//     manifest does not pin a builder base — env-only mode).
//   - FAAS_BUILDER_BASE_REF resolves to a digest that does NOT
//     match the manifest's pinned digest: fatal with a message
//     pointing at `gregale manifest validate`.
//
// Single-box installs without a manifest keep today's env-only
// behaviour; split-box installs (post PR-2 renderer + PR-X secrets
// init) carry the manifest and benefit from the gate.
func reconcileManifestBuilderBase() error {
	manifestPath := os.Getenv("FAAS_MANIFEST_PATH")
	if manifestPath == "" {
		return nil
	}
	m, err := manifest.Load(manifestPath)
	if err != nil {
		return fmt.Errorf("imaged: reconcile manifest %s: %w (run `gregale manifest validate --file=%s` to inspect)",
			manifestPath, err, manifestPath)
	}
	pinned := m.Release.BuilderBaseDigest
	if pinned == "" {
		// Manifest does not pin a builder base digest — operator
		// opted out of the contract. Env-only behaviour applies.
		return nil
	}
	envRef := os.Getenv("FAAS_BUILDER_BASE_REF")
	if envRef == "" {
		// No env override — imaged will fall through to
		// imaged.BaseRefBuilder (the package default). The
		// reconcile still pins the manifest's digest; the gate
		// below fires only when an operator overrode the env.
		return nil
	}
	parsed, err := oci.ParseReference(envRef)
	if err != nil {
		return fmt.Errorf("imaged: reconcile manifest: FAAS_BUILDER_BASE_REF %q: %w", envRef, err)
	}
	if parsed.Digest == "" {
		return fmt.Errorf("imaged: reconcile manifest: FAAS_BUILDER_BASE_REF %q must be a digest-pinned reference (manifest pins %s)",
			envRef, pinned)
	}
	// OCI references carry the algorithm prefix (`sha256:<hex>`), while
	// production manifests historically store the same digest as raw
	// 64-character hex. Compare the canonical hex payload so both wire
	// forms describe the same immutable builder image.
	if digestHex(parsed.Digest) != digestHex(pinned) {
		return fmt.Errorf("imaged: reconcile manifest: FAAS_BUILDER_BASE_REF digest %q does not match manifest release.builder_base_digest %q (run `gregale manifest validate --file=%s` to inspect)",
			parsed.Digest, pinned, manifestPath)
	}
	return nil
}

func digestHex(digest string) string {
	return strings.TrimPrefix(strings.TrimSpace(digest), "sha256:")
}

// startImagedMetricsListener serves /metrics and the control endpoints
// (/readyz, /healthz) on addr and returns the bound address and a stop func.
// run starts it before boot staging (H10-105) so Prometheus keeps scraping a
// daemon that is still staging; /readyz reports not-ready from probe's
// boot-staging signal until staging finishes.
func startImagedMetricsListener(ctx context.Context, addr string, cfg *Config, ops *wire.OpsMetrics, probe *wire.ReadyzProbe, log *slog.Logger) (string, func(), error) {
	mux := http.NewServeMux()
	mux.Handle("/metrics", ops.Handler())
	wire.ControlMuxLite(mux, probe.ReadyFunc(), probe.ReasonFunc())
	// ADR-122: apply the canonical metrics-listener shape —
	// RT/WT/IT/MHB from cfg.MetricsListener (cfg → constant
	// fallback). ReadHeaderTimeout=10s stays from before ADR-122.
	readTimeout, writeTimeout, idleTimeout, maxHeaderBytes := cfg.MetricsListener()
	msrv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    int(maxHeaderBytes),
	}
	mlis, err := net.Listen("tcp", addr)
	if err != nil {
		return "", nil, fmt.Errorf("imaged: metrics listen %q: %w", addr, err)
	}
	go func() {
		log.Info("imaged /metrics listening", "addr", mlis.Addr().String())
		if err := msrv.Serve(mlis); err != nil && err != http.ErrServerClosed {
			log.Error("imaged /metrics serve", "err", err)
		}
	}()
	stop := func() {
		// Shutdown runs after run's ctx is cancelled, so it must not inherit
		// that cancellation; it keeps only a bounded deadline.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = msrv.Shutdown(shutdownCtx)
	}
	return mlis.Addr().String(), stop, nil
}
