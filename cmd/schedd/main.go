// Command schedd — scheduler and instance-lifecycle owner (spec §4.3).
//
// schedd is the ONLY writer to the instances table and the sole owner of the
// state machine (spec §Component ownership, §6). It runs admission control, the
// idle reaper, eviction, and cron in one process — single writer, no distributed
// locking. It serves a gRPC Wake/ReportActivity surface to gatewayd-internal on
// /run/faas/schedd.sock (ADR-018) and dials vmmd on /run/faas/vmmd.sock to drive
// the microVM lifecycle (ADR-014).
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/cosign"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/daemonunit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/durableentity/validatorbundle"
	"github.com/onebox-faas/faas/pkg/eventrecording"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/heartbeatretention"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	mirrorRollup "github.com/onebox-faas/faas/pkg/mirror"
	"github.com/onebox-faas/faas/pkg/objectgc"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/privatenetwork"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/sched/floor"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/sched/instancestats"
	"github.com/onebox-faas/faas/pkg/sched/prewarm"
	"github.com/onebox-faas/faas/pkg/sched/recentload"
	"github.com/onebox-faas/faas/pkg/sched/repairhealth"
	"github.com/onebox-faas/faas/pkg/sched/scaleup"
	"github.com/onebox-faas/faas/pkg/sched/targets"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagegrant/secretdgrant"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/wire/otelinit"
	"google.golang.org/grpc"
)

const metricsPath = "/metrics"

func main() {
	wire.Daemon("schedd", run)
}

func loadHostAgeIdentities(path string) ([]*agekey.Identity, error) {
	if path == "" {
		path = secretbox.DefaultHostKeyPath
	}
	dir := filepath.Dir(path)
	identities, err := secretbox.LoadFleetAndHostKeys(dir)
	if errors.Is(err, secretbox.ErrHostKeyNotFound) {
		return secretbox.LoadHostKeys(dir)
	}
	return identities, err
}

// scheddServerVerifier permits the registered compute-node identities and the
// role-specific service leaves that legitimately call schedd. The
// compute_nodes registry intentionally contains host identities, while the
// gatewayd, meterd, vmmd and agentd schedd-client leaves carry stable role CNs.
// Applying the registry verifier alone rejects those clients after the
// standard CA, SAN, and EKU checks have already succeeded.
func scheddServerVerifier(nodeVerifier wire.NodeVerifier) wire.NodeVerifier {
	if nodeVerifier == nil {
		return nil
	}
	serviceVerifier := wire.NewInmemNodeVerifier()
	serviceVerifier.Set([]string{
		"agentd.faas", // ADR-20261027090013: agent runs and sandbox sessions (pkg/pki FeatureAgentd)
		"apid.faas",   // ADR-1027: provisions databases when schedd listens on TCP
		"gatewayd.faas",
		"meterd.faas",
		"pgproxyd.faas", // ADR-1027: wakes databases, records activity
		"vmmd.faas",
	})
	return wire.NewAnyNodeVerifier(nodeVerifier, serviceVerifier)
}

// scheddVMMVerifier permits this schedd's declared owner identity in addition
// to the active-node registry. A compute rollout can restart schedd while its
// durable node row is unavailable. In that state the active-only PG verifier
// intentionally omits the node, but the local heartbeat must still be able to
// authenticate the node's vmmd and drive unavailable -> recovering. The
// explicit owner exception is bounded by cfg.NodeName; ResolveLocalNodeID
// below still requires that name to exist in compute_nodes, and the standard
// CA, SAN, and EKU checks run before this CN binding hook.
func scheddVMMVerifier(nodeVerifier wire.NodeVerifier, nodeName string) wire.NodeVerifier {
	if nodeVerifier == nil {
		return nil
	}
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		return nodeVerifier
	}
	ownerVerifier := wire.NewInmemNodeVerifier()
	ownerVerifier.Set([]string{nodeName})
	return wire.NewAnyNodeVerifier(nodeVerifier, ownerVerifier)
}

// runDeps is the dependency-injection seam for testing. Production uses the
// defaults; tests swap fields to drive run without Postgres, KVM, or a socket.
type runDeps struct {
	configPath string
	openDB     func(context.Context, string) (*pgxpool.Pool, error)
	migrate    func(context.Context, *pgxpool.Pool) error
	detectFC   func(context.Context) (string, error)
	dialVMM    func(ctx context.Context, target string, tlsCfg *tls.Config) (sched.VMM, error)
	listen     func(ctx context.Context, target string, tlsCfg *tls.Config, owner string) (net.Listener, error)
	// subscribeDeletion is the producer-side seam for the
	// NotifyAccountDeletionPending consumer (ADR-026). nil = the
	// subscriber is not started (cmd/schedd's main wires the
	// production db.Subscribe adapter; tests inject a fake).
	subscribeDeletion func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribeEgressDrift (tier-2 PR-B, ADR-031 + ADR-033) is the
	// producer-side seam for the app_changed consumer that fans
	// out per-app egress_allowlist updates to every vmmd that
	// owns a live instance of the app (the "live-instance drift"
	// closure). nil = the subscriber is not started; the loop's
	// existing app_changed consumer stays as the logging-only
	// fallback. Tests inject a fake channel.
	subscribeEgressDrift func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribeAppDelete (ADR-098) is the producer-side seam for
	// the app_delete consumer that evicts any in-flight wake for
	// a deleted app via Engine.wakeCoord.Forget. nil = the
	// subscriber is not started; tests inject a fake channel.
	subscribeAppDelete func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribePlacementClaim (Phase 2 / Gate A, migration 00084)
	// is the producer-side seam for the app_changed consumer that
	// atomically stamps apps.node_id via Engine.ClaimUnplaced.
	// The original plan placed the chooser in apid; the depguard
	// rule apid-control-plane-only forbids apid from importing
	// pkg/sched, so the chooser moved here. apid writes apps with
	// node_id = NULL; schedd races to stamp the owner on
	// kind="created". nil = the subscriber is not started; the
	// unplaced sweep (boot, then about once a minute) still places
	// any app left with node_id NULL.
	subscribePlacementClaim func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribeRebalancer (Tier A4 / ADR-064) is the
	// producer-side seam for the compute_node_changed consumer
	// that drains orphans from a freshly-inactive compute_node
	// onto the local schedd. Mirrors subscribePlacementClaim's
	// shape; nil = subscriber not started (tests that don't
	// want the channel can leave it nil — the cold-start sweep
	// below still reconciles orphans on boot).
	subscribeRebalancer func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribeNodeKeyChanges (ADR-053) is the producer-side seam
	// for the 'compute_node_changed' pg_notify consumer that
	// refreshes the in-memory NodeKeyRegistry on every relevant
	// INSERT/UPDATE/DELETE (migration 00076's trigger fires on
	// both compute_nodes AND compute_node_keys). nil = the
	// subscriber is not started; the initial Refresh at startup
	// still runs so a slice-3 schedd with no vmmd registered
	// yet has a coherent (empty) state. Tests inject a fake
	// channel.
	subscribeNodeKeyChanges func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error)
	// subscribeRouterRefresh (Tier A3) is the producer-side seam
	// for the compute_node_changed consumer that drops a stale
	// dialed client and reloads target_url into VMMRouter. The
	// first subscribe is critical-path (a vmmd URL rotation that
	// arrives before the daemon registered for events will silently
	// stale-dial the old URL until restart), so the wiring below
	// fails the boot inline rather than logging-and-continuing.
	// After boot, SubscribeWithReconnect handles transient LISTEN
	// failures internally (100ms→5s backoff).
	subscribeRouterRefresh func(context.Context, *pgxpool.Pool, *slog.Logger) (<-chan db.Notification, error)
	// heartbeatInterval overrides sched.DefaultHeartbeatInterval for
	// tests that want a sub-second cadence. Zero falls back to the
	// production default (30s).
	heartbeatInterval time.Duration
	// signPubPath overrides FAAS_SIGN_PUB / cosign.DefaultSignPubPath
	// for tests. ADR-038 / Tier 3 phase 3: the verifier loads the pub
	// PEM at startup and fails loud on missing/insecure perms. A unit
	// test that boots run() needs a valid temp file here, otherwise
	// the verifier step returns before any of the test's stubbed
	// deps (listen, dialVMM, etc.) get a chance to run. nil/empty
	// means the production envOr fallback fires.
	signPubPath string
	// capCheck: DEPLOY-1 / ADR-075 capdecl gate seam (review
	// finding M2). nil → runtimecheck.MustCheckOnBoot(capsDecl,
	// log, nil) which exits on violation in production. Tests
	// inject func() error { return nil } to bypass the live
	// /proc/self/status check.
	capCheck func() error
	// executionArtifacts resolves platform-owned runtime release metadata.
	// It is consulted only when FAAS_EXECUTION_DISPATCH=1.
	executionArtifacts func(context.Context, api.ExecutionRuntime, api.ExecutionSnapshotShape) (sched.ExecutionRuntimeArtifacts, error)
	// executionPayloadDecoder is the authenticated host-side payload decoder.
	// Production must inject it before enabling execution; nil is fail-closed.
	executionPayloadDecoder any
}

func defaultDeps() runDeps {
	return runDeps{
		configPath: envOr("FAAS_SCHEDD_CONFIG", "/etc/faas/schedd.toml"),
		openDB: func(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
			return db.OpenWithAppName(ctx, dsn, "faas-schedd")
		},
		migrate:  db.MigrateUp, // F2 / ADR-124: acquires pg_advisory_lock; safe for fleet bootstrap
		detectFC: fcvm.DetectFirecrackerVersion,
		dialVMM: func(ctx context.Context, target string, tlsCfg *tls.Config) (sched.VMM, error) {
			return sched.DialVMMContext(ctx, target, tlsCfg)
		},
		listen:             wire.ListenAs,
		executionArtifacts: executionRuntimeArtifactsFromEnv,
		// Production wires db.Subscribe. Tests inject a fake channel
		// so the subscriber's Park path is exercised end-to-end
		// without standing up Postgres.
		subscribeDeletion: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyAccountDeletionPending})
		},
		// app_changed preserves compatibility with existing API producers;
		// app_egress_policy_changed and app_cpu_limit_policy_changed are emitted
		// transactionally by their desired-revision triggers. The subscriber
		// periodically repairs missed notifications from current app/node state.
		subscribeEgressDrift: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyAppChanged, db.NotifyAppEgressPolicyChanged, db.NotifyAppCPULimitPolicyChanged})
		},
		// Phase 2 / Gate A: subscribe to NotifyAppChanged and let
		// PlacementClaimSubscriber filter to kind="created". The
		// subscriber is a no-op on every other kind. The
		// EgressDriftSubscriber above shares the same channel but
		// filters to kind="updated"; widening the LISTEN across
		// multiple subscribers is the canonical pattern (see
		// subscribeEgressDrift comment).
		subscribePlacementClaim: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyAppChanged})
		},
		// ADR-098: subscribe to app_delete so the wake coordinator
		// forgets in-flight wakes the moment apid deletes the app.
		// Mirrors subscribeDeletion's shape (one channel, db.Subscribe
		// is the production adapter, nil seam skips in tests).
		subscribeAppDelete: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyAppDelete})
		},
		// Tier A4 / ADR-064: subscribe to compute_node_changed
		// and let Rebalancer filter to active=false. The router
		// watcher + nodekeys + nodeVerifier above already share
		// the same channel; the rebalancer is the fourth
		// consumer. Pre-commit review in ADR-064 §"Trigger" — a
		// single LISTEN shared by N subscribers is the canonical
		// pattern (subscribers filter on the typed payload).
		subscribeRebalancer: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyComputeNodeChanged})
		},
		// Production wires db.Subscribe on the
		// 'compute_node_changed' channel. Migration 00075's
		// trigger fires on both compute_nodes AND
		// compute_node_keys writes, so a single subscription
		// covers both lifecycles. The registry's Run method
		// reruns Refresh on every notify (idempotent on the
		// ReplaceAll map swap).
		subscribeNodeKeyChanges: func(ctx context.Context, p *pgxpool.Pool) (<-chan db.Notification, func(), error) {
			return db.Subscribe(ctx, p, []string{db.NotifyComputeNodeChanged})
		},
		// Tier A3: a second LISTEN on compute_node_changed. The
		// node-key verifier above wraps its subscribe in a
		// goroutine because a transient LISTEN failure there is
		// a degraded (not fatal) state; the router refresh
		// watcher is critical-path for vmmd URL rotation
		// visibility, so we open a separate LISTEN backed by
		// SubscribeWithReconnect and fail the daemon inline if
		// the first Subscribe fails.
		subscribeRouterRefresh: func(ctx context.Context, p *pgxpool.Pool, l *slog.Logger) (<-chan db.Notification, error) {
			return db.SubscribeWithReconnect(ctx, p, []string{db.NotifyComputeNodeChanged}, l)
		},
	}
}

// envOr returns the value of env key, or fallback when unset/empty.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(ctx context.Context, log *slog.Logger) error {
	// ADR 20261029202403 amendment 1: the scheduler credential ring: schedd offers event acknowledgements and
	// consumer-group leases and issues CI and job operation capabilities.
	if err := credhash.Install(os.Getenv, credhash.FamilyScheduler); err != nil {
		return fmt.Errorf("schedd: %w", err)
	}
	return runWithDeps(ctx, log, defaultDeps())
}

func runWithDeps(ctx context.Context, log *slog.Logger, deps runDeps) error {
	// All startup goroutines share a context owned by this run. Cancel it
	// before releasing the database pool so notification subscribers can
	// relinquish their connections on every startup or serve error path.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// DEPLOY-1 / ADR-075 capdecl gate. schedd permits only CAP_NET_ADMIN for
	// read-only conntrack enumeration. The capCheck seam (review finding M2)
	// lets tests stub the live /proc/self/status check.
	capCheck := deps.capCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}

	cfg, err := LoadConfig(deps.configPath)
	if err != nil {
		return err
	}
	executionEnabled := executionDispatchEnabled(os.Getenv("FAAS_EXECUTION_DISPATCH"))
	executionDispatchConcurrency := sched.DefaultExecutionDispatchConcurrency
	if executionEnabled {
		executionDispatchConcurrency, err = executionDispatchConcurrencyFromEnv(os.Getenv(executionDispatchConcurrencyEnv))
		if err != nil {
			return err
		}
	}
	appTaskEnabled := appTaskDispatchEnabled(os.Getenv("FAAS_APP_TASK_DISPATCH"))
	appTaskDispatchConcurrency := sched.DefaultAppTaskDispatchConcurrency
	if appTaskEnabled {
		appTaskDispatchConcurrency, err = appTaskDispatchConcurrencyFromEnv(os.Getenv(appTaskDispatchConcurrencyEnv))
		if err != nil {
			return err
		}
	}
	// ADR 20261022111812: the delivery seal-domain identity opens the
	// execution payloads, app webhook secrets and commit-source connections
	// apid seals for schedd, ahead of the fleet and host identities. A
	// configured identity that does not load fails startup.
	deliveryIdentities, err := loadDeliverySealDomain(os.Getenv)
	if err != nil {
		return err
	}
	var executionHostAgeIdentities []*agekey.Identity
	if executionEnabled {
		if deps.executionArtifacts == nil {
			return errors.New("schedd: execution dispatch enabled but runtime artifacts or authenticated payload decoder is not wired")
		}
		if deps.executionPayloadDecoder == nil {
			hostAgePath := cfg.HostAgeIdentityPath
			if hostAgePath == "" {
				hostAgePath = secretbox.DefaultHostKeyPath
			}
			var identityErr error
			executionHostAgeIdentities, identityErr = loadHostAgeIdentities(hostAgePath)
			if identityErr != nil {
				return fmt.Errorf("schedd: authenticated payload decoder unavailable: load host age identities: %w", identityErr)
			}
			deps.executionPayloadDecoder = sched.NewAgeExecutionBundlePayloadDecoder(domainReaders(deliveryIdentities, executionHostAgeIdentities))
			if deps.executionPayloadDecoder == nil {
				return errors.New("schedd: authenticated payload decoder unavailable: no host age identities")
			}
		}
		log.Info("schedd: execution dispatch requested; validating disposable-VM dependencies")
	}
	// Gate-B box-role gate. schedd is a control-plane daemon — it
	// refuses to start under RoleComputeOnly. The role is set
	// from TOML or FAAS_SCHEDD_ROLE at deploy time; default is
	// RoleSingleBox so single-box dev boots unmoved.
	if err := role.Require("schedd", cfg.Role, role.RoleSingleBox, role.RoleControlPlane, role.RoleComputeOnly); err != nil {
		return err
	}
	// ADR-20261110210000 §4: who assigns app owners.
	owners, err := ownerAuthorityFromEnv()
	if err != nil {
		return err
	}
	if owners == ownerAuthorityControlPlane {
		log.Info("schedd: app owners are assigned by the control plane", "role", cfg.Role,
			"claims", owners.claimsOwners(cfg.Role), "central_recovery", owners.recoversCentrally(cfg.Role))
	}
	listenTarget := cfg.ResolveListenTarget()
	vmmTarget := cfg.ResolveVMMTarget()
	log.Info("config",
		"listen_addr", listenTarget,
		"vmmd_target", vmmTarget,
		"socket", cfg.SocketPath,
		"vmmd_socket", cfg.VMMDSocket,
		"metrics_addr", cfg.MetricsAddr)

	var bootWait db.BootWaitRecord
	pool, err := deps.openDB(db.WithBootWaitRecord(ctx, &bootWait), cfg.DBURL)
	if err != nil {
		return err
	}
	defer func() {
		cancel()
		pool.Close()
	}()
	if err := deps.migrate(ctx, pool); err != nil {
		return err
	}
	invocationTrafficRegistry, err := newInvocationTrafficRegistry(ctx, pool)
	if err != nil {
		return err
	}
	defer runInvocationTrafficRegistry(ctx, invocationTrafficRegistry)()

	// ADR-056: handshake-layer NodeVerifier. Gated on cfg.NodeName
	// (the multi-box gate, mirroring vmmd's cfg.ComputeNode.NodeName
	// at cmd/vmmd/main.go:394). When the gate is open, schedd is
	// part of a multi-box deployment and the verifier sits in
	// front of every mTLS leg (server-side on the gatewayd-internal-facing
	// surface, client-side on the vmmd dial). Empty NodeName =
	// single-box dev / pre-slice-3 schedd keeps the verifier off
	// entirely; stdlib chain + RFC 6125 SAN + EKU alone run.
	//
	// Refresh + Run only run when the gate is open. The factory
	// variants accept a nil verifier and degrade to the stdlib
	// trust path, so the closed-gate wiring reuses the same
	// LoadServerTLSWithVerifier / LoadVMMTLSWithVerifier call
	// sites as the open-gate wiring — a single code path.
	var nodeVerifier *wire.PGNodeVerifier
	if cfg.NodeName != "" {
		nodeVerifier = wire.NewPGNodeVerifier(wire.NewPGNodeLoader(pool), log)
		if _, err := nodeVerifier.Refresh(ctx); err != nil {
			return fmt.Errorf("schedd: node verifier startup refresh: %w", err)
		}
		// Last-known-good posture: the drain loop survives
		// transient Postgres blips because Refresh keeps the
		// previous snapshot on loader failure. A de-sync to "allow
		// nothing" would brick the cluster's mTLS legs (every
		// handshake would fail), so the contract is "best effort
		// refresh on every notify; never brick".
		go func() {
			ch, err := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyComputeNodeChanged}, log)
			if err != nil {
				log.Error("schedd: node verifier LISTEN failed", "err", err)
				return
			}
			if err := nodeVerifier.Run(ctx, ch); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("schedd: node verifier exited", "err", err)
			}
		}()
	}

	fcVersion := resolveFCVersion(ctx, os.Getenv(fcVersionPinEnv), deps.detectFC, log)

	// Issue #95 / ADR-025: dial vmmd through the location-transparent
	// helper. tcp/dns targets require the vmmd_tls_* cluster; nil TLS on
	// a unix target keeps single-box behaviour unchanged.
	//
	// ADR-052 §5 / PR-E: route the load through the WithReload factory
	// so a SIGHUP-driven reload (operator workflow: `gregale pki
	// rotate` → `kill -HUP $(pidof faas-schedd)`) swaps the leaf on
	// the next outbound TLS handshake. The vmmRotator holds the
	// live *tls.Config; vmmRouter / heartbeat / instance-stats
	// dialers consult vmmRotator.Get() at dial time so a swap
	// between rotations is observable to the next dial.
	vmmRotator := wire.NewTLSRotator(nil)
	vmmVerifier := scheddVMMVerifier(nodeVerifier, cfg.NodeName)
	vmmTLS, err := cfg.LoadVMMTLSWithPrefixAndVerifierAndReload(vmmVerifier, vmmRotator.Reload(nil))
	if err != nil {
		return fmt.Errorf("schedd: load vmmd TLS: %w", err)
	}
	vmmRotator.Set(vmmTLS)
	store := state.NewPgStore(pool, state.WithTrafficAppsDomain(cfg.GetAppsDomain(os.Getenv)))
	stopEventWriter, err := eventrecording.Start(ctx, store, "schedd", cfg.EventAcknowledgmentWriterSlot, cfg.EventAcknowledgmentWriterRoster, log)
	if err != nil {
		return err
	}
	defer stopEventWriter()

	// Phase 2 / Gate A: resolve this schedd's owner node id at
	// startup. Empty cfg.NodeName → empty owner (legacy
	// single-box posture, ownership guard short-circuits);
	// non-empty → compute_nodes.id. Failures (DB outage, missing
	// row, or default-local collision) exit fast rather than silently
	// falling back to in-process ownership. A compute-only schedd may
	// resolve an inactive row during a drained rollout; placement stays
	// disabled until the deploy workflow activates the node.
	ownerNodeID, err := cfg.ResolveLocalNodeID(ctx, store)
	if err != nil {
		return fmt.Errorf("schedd: resolve local node id: %w", err)
	}
	if ownerNodeID != "" {
		log.Info("schedd owner node resolved", "node_name", cfg.NodeName, "node_id", ownerNodeID)
	} else {
		log.Info("schedd owner node: legacy single-box (cfg.NodeName empty; ownership guard short-circuits)")
	}

	// Issue #97 / ADR-025 axis 3: enumerate the active compute_nodes
	// once at startup and build a VMMRouter that dials vmmd per target
	// URL on demand. The legacy single-box fleet has exactly one row
	// (the synthetic 'default-local' seeded by migration 00024) so
	// the router degenerates to "dial that one vmmd.sock on first
	// RPC" — same behaviour as pre-#97, just behind a per-node lookup
	// that the Wake / Park / KillStuck flow now plumbs through.
	nodes, err := store.ActiveComputeNodes(ctx)
	if err != nil {
		// Treat ctx-cancellation as a clean shutdown — the test
		// suite cancels during the bootstrap ActiveComputeNodes
		// call to verify a clean drain (TestRun_DrainsOnCancel,
		// PR #115 coverage gate). Returning the wrapped error
		// would surface a non-nil error on what is in fact a
		// graceful exit. Real I/O failures keep returning the
		// wrapped error unchanged.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil
		}
		return fmt.Errorf("schedd: list active compute_nodes: %w", err)
	}
	nodeInfos := make([]sched.ComputeNodeInfo, 0, len(nodes))
	for _, n := range nodes {
		nodeInfos = append(nodeInfos, sched.ComputeNodeInfo{ID: n.ID, Name: n.Name, TargetURL: n.TargetURL})
	}
	// The clone ownership recorders serve only full environment clones
	// (ADR-590). They run while full_environment_clones_enabled is on, which
	// it is until the first runtime reconcile applies the durable value.
	fullEnvironmentClones := runtimeconfig.NewBoolFlag(true)
	vmmRouter := sched.NewVMMRouter(nodeInfos, deps.dialVMM, vmmTLS).
		WithExecutionOutboundRelay(sched.NewLoopbackExecutionOutboundRelay()).
		WithCloneWakeDispatchRecorder(func(ctx context.Context, instance, app, deployment, node, method string) error {
			if !fullEnvironmentClones.Load() {
				return nil
			}
			return store.RecordCloneCheckpointWakeDispatch(ctx, instance, app, deployment, node, method)
		}).
		WithCloneMigrationAdoptionRecorder(func(ctx context.Context, instance, app, deployment, node, memKey, vmstateKey, lease string) error {
			if !fullEnvironmentClones.Load() {
				return nil
			}
			return store.RecordCloneCheckpointMigrationAdoption(ctx, instance, app, deployment, node, memKey, vmstateKey, lease)
		}).
		WithCloneMigrationResumeRecorder(func(ctx context.Context, instance, node, lease string) error {
			if !fullEnvironmentClones.Load() {
				return nil
			}
			return store.RecordCloneCheckpointMigrationResume(ctx, instance, node, lease)
		}).
		WithFinancialComputeAuthority(store)
	// A draining node takes no new work, but its instances still have to be
	// stopped after a schedd restart (ADR-20261222135238).
	if draining, err := store.NodeList(ctx, state.NodeLifecycleDraining); err != nil {
		log.Warn("schedd: list draining compute_nodes failed; the router learns them on their next change", "err", err)
	} else {
		for _, n := range draining {
			vmmRouter.RefreshNode(n.ID, n.TargetURL, n.Name)
		}
	}
	nodeRegistry := sched.NewNodeRegistry(nodes)

	// Tier A3: subscribe to compute_node_changed and refresh the
	// router's (nodeID, target_url) map on every payload. The
	// first subscribe is critical-path; on failure we fail the
	// boot inline (mirrors the inline Refresh call at lines
	// ~181-183 for the node-key verifier, but where that one is
	// best-effort, this one is critical because a missed notify
	// means vmmd URL rotations stale-dial silently until restart).
	// After boot, SubscribeWithReconnect drives the channel across
	// transient LISTEN failures.
	//
	// nil-deps.test-seam: a test that exercises a deeper failure
	// path (e.g. TestRun_ListenFailurePropagates) may build a
	// runDeps without this field set. Falling back to a closed
	// channel keeps the watcher alive but dormant — the test's
	// intended failure surface (the listen call further down)
	// still drives the assertion.
	subscribeRouterRefresh := deps.subscribeRouterRefresh
	if subscribeRouterRefresh == nil {
		subscribeRouterRefresh = func(context.Context, *pgxpool.Pool, *slog.Logger) (<-chan db.Notification, error) {
			ch := make(chan db.Notification)
			close(ch)
			return ch, nil
		}
	}
	routerRefreshCh, err := subscribeRouterRefresh(ctx, pool, log)
	if err != nil {
		// Same ctx-cancellation grace as the ActiveComputeNodes
		// call above (cmd/schedd/main.go:334-336): a test or
		// operator cancelling mid-boot must not surface as a
		// non-nil error from runWithDeps — the drain is clean.
		//
		// The double check (errors.Is on the err AND ctx.Err())
		// matters: under `-coverpkg=*` instrumentation
		// (memory golangci-lint-v2-4-0-handler-checklist) the
		// coverage pass can wrap pgxpool.Acquire errors in a
		// way that breaks errors.Is unwrapping; the ctx.Err()
		// side is the canonical "did the caller cancel" signal.
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil || strings.Contains(err.Error(), context.Canceled.Error()) {
			return nil
		}
		return fmt.Errorf("schedd: router refresh subscribe: %w", err)
	}
	// The watcher only needs the (nodeID, target_url) pair from
	// each compute_nodes row; pkg/sched does not import
	// pkg/state today, so the lookup lives here and the watcher
	// takes a RouterRefreshFunc closure. ErrNotFound means the row
	// was soft-deleted between NOTIFY and the SELECT — write "" so
	// the next resolveFor returns ErrCapacity (the same path an
	// unknown node takes).
	// ADR-20261024225612: say once, and again whenever it changes, when the
	// active nodes cannot share snapshots. The watcher runs on one goroutine.
	lastCPUWarning := ""
	warnCPUIdentities := func() {
		distinct, warning := sched.CPUIdentityWarning(nodeRegistry.Snapshot())
		if warning != lastCPUWarning && warning != "" {
			log.Warn("schedd: "+warning, "cpu_identities", distinct)
		}
		lastCPUWarning = warning
	}
	warnCPUIdentities()
	routerRefreshFn := func(rctx context.Context, nodeID string) error {
		row, err := store.ComputeNodeByID(rctx, nodeID)
		switch {
		case err == nil:
			vmmRouter.RefreshNode(nodeID, row.TargetURL, row.Name)
			nodeRegistry.Refresh(row)
			warnCPUIdentities()
			return nil
		case errors.Is(err, state.ErrNotFound):
			vmmRouter.Refresh(nodeID, "")
			nodeRegistry.Remove(nodeID)
			warnCPUIdentities()
			return nil
		default:
			return err
		}
	}
	go func() {
		sched.RunRouterRefreshWatcher(ctx, log, routerRefreshCh, routerRefreshFn)
	}()

	ledger := sched.NewNodeLedger()
	ops := wire.NewOpsMetrics("schedd")
	appTaskMetrics := sched.NewAppTaskMetrics(ops.Registry(), appTaskEnabled, appTaskDispatchConcurrency)
	go appTaskMetrics.RunObservation(ctx, store, log)
	repairHealth := &repairhealth.Collector{Store: store, Metrics: repairhealth.NewMetrics(ops.Registry(), ops.MetricPrefix()), Log: log}
	go repairHealth.Run(ctx)
	wire.BootStamps(ctx, "schedd", ops)
	wire.RegisterDefaultOps(ops)
	// ADR 20261022111812: report whether this schedd holds the control
	// seal-domain identity; a configured identity that does not load fails
	// startup, as for the other domains' readers.
	controlIdentities, err := loadControlSealDomain(os.Getenv)
	if err != nil {
		return err
	}
	// One gauge, one series per domain: registering it per domain would
	// collide on the same registry. A domain retired on this node
	// (ADR-20261110210000) exports no series, so FaasSealDomainIdentityMissing
	// does not fire for an identity the node is meant not to hold; the switch
	// itself is validated below.
	sealdomain.RegisterLoadedDomains(ops.Registry(), loadedSealDomains(os.Getenv, len(controlIdentities) > 0, len(deliveryIdentities) > 0))
	log.Info("control seal domain", "domain_identity", len(controlIdentities) > 0)
	log.Info("delivery seal domain", "domain_identity", len(deliveryIdentities) > 0)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(ops, pool)
	heartbeatRetentionMetrics := heartbeatretention.NewMetrics(ops.Registry(), ops.MetricPrefix())
	heartbeatRetention := heartbeatretention.New(store, log, heartbeatRetentionMetrics)
	go heartbeatRetention.Run(ctx)
	if err := startNodeLeaseKeeper(ctx, store, ownerNodeID, ops, log); err != nil {
		return err
	}
	leaseGuard, err := newNodeLeaseGuard(store, ops, log)
	if err != nil {
		return err
	}
	workflowMetrics := wire.NewWorkflowMetrics(ops.Registry())
	prewarmMetrics := wire.NewPrewarmMetrics(ops.Registry())
	privateNetworkMetrics := privatenetwork.NewMetrics(ops.Registry(), ops.MetricPrefix())
	// Dashboard gauges (spec §12): schedd owns the snapshots table and the
	// admission ledger, so the four fcvm_* gauges live here, not in vmmd.
	// The DashboardMetrics callbacks close over `store` (PG) and `ledger`
	// (in-memory resident accounting). The lv-fc percentage shells out to
	// `lvs`; on dev boxes where lvs is missing, the closure returns 0 and
	// the gauge degrades to "no data" (no error, no spike).
	// residencyReader is the instance stats reader once it exists; a scrape
	// before then keeps the gauge's previous value.
	var residencyReader atomic.Pointer[instancestats.Reader]
	dashGauges := fcvm.NewDashboardGauges(fcvm.DashboardMetrics{
		ListSnapshotStats: func(ctx context.Context) ([]fcvm.SnapshotStat, error) {
			rows, err := store.ListLiveSnapshotStats(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]fcvm.SnapshotStat, len(rows))
			for i, r := range rows {
				out[i] = fcvm.SnapshotStat{SnapshotBytes: r.SnapshotBytes, LayerBytes: r.LayerBytes}
			}
			return out, nil
		},
		// ADR 20261102072403: on a multi-node fleet this scheduler reports
		// its own node, every owner's instances over that node's ceiling;
		// its ledger alone summed its own bookings across every node.
		ResidentBytes: func(_ context.Context) (int64, error) {
			if ownerNodeID == "" {
				return int64(ledger.ResidentRAM()) * 1024 * 1024, nil
			}
			if r := residencyReader.Load(); r != nil {
				if mb, ok := r.ReservedMB(ownerNodeID, time.Now()); ok {
					return int64(mb) << 20, nil
				}
			}
			return 0, errNodeResidencyUnmeasured
		},
		CeilingMB: func(_ context.Context) (int, error) {
			for _, n := range nodeRegistry.Snapshot() {
				if n.ID == ownerNodeID {
					return n.AdmissionCeilingMB, nil
				}
			}
			return 0, nil
		},
		AdmissionBytes: admissionBytesSource(cfg.MeasuredAdmission, ownerNodeID, &residencyReader),
		LvFcUsedPct:    fcvm.DefaultFcVolumeUsedPct(api.FcVolumeRoot),
	})
	engine, err := sched.NewEngine(ctx, store, ledger, vmmRouter, sched.PoolNotifier{Pool: pool}, fcVersion, log)
	if err != nil {
		// A bootstrap failure caused by a cancelled ctx is the
		// normal "test cancelled runWithDeps before startup
		// completed" path; not an error worth reporting. Anything
		// else (missing migration 00024, dropped Postgres
		// connection, etc.) is the loud failure F-2 added.
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("schedd: init engine: %w", err)
	}
	// vmmd restart adoption ADR §3: creates retry through a planned vmmd
	// restart instead of failing.
	vmmRouter.WithRestartNotices(engine.RestartNotices())
	validatorArtifacts, artifactErr := validatorbundle.OpenArtifacts(os.Getenv)
	if artifactErr != nil {
		return artifactErr
	}
	engine.WithValidatorArtifactCheck(validatorArtifacts.Check)
	// The notifier and the store share this pool, so a wake's
	// instance_changed can commit with its RUNNING publication.
	engine.WithNotifyInPublication()
	// ADR-1344 §5 rule 4: a schedd that waited for Postgres at boot holds
	// its liveness verdicts for a full staleness window; every heartbeat is
	// old because nobody could write.
	storeOutageAtStartup := bootWait.Waited()
	if storeOutageAtStartup {
		log.Info("schedd: store was unavailable before startup; liveness verdicts wait for a full staleness window")
	}
	engine.WithStoreOutageAtStartup(storeOutageAtStartup)
	engine.WithOpsMetrics(ops)
	engine.WithJobFlexibleMetrics(wire.NewJobFlexibleMetrics(ops.Registry(), ops.MetricPrefix()))
	engine.WithJobDispatchMetrics(wire.NewJobDispatchMetrics(ops.Registry(), ops.MetricPrefix()))
	// Keep the engine's ownership scope aligned with the gRPC server,
	// heartbeat, and floor trigger. An empty owner preserves the central
	// scheduler's fleet-wide placement; a configured owner pins this
	// schedd to its registered compute node.
	engine.WithOwnerNodeID(ownerNodeID)
	// ADR-20261110210000 §3 slice 3c-2: the owner grants a peer its app's
	// secrets before placing an instance there, and renews while it runs.
	grantRPC, closeGrants, err := secretGrantRPCFromEnv(ctx, os.Getenv, ownerNodeID, log)
	if err != nil {
		return err
	}
	defer closeGrants()
	// ADR-20261110210000 slice 3g: delivery values by reference.
	mintViaSecretd, err := internalSvcMinterFromEnv(os.Getenv, grantRPC != nil)
	if err != nil {
		return err
	}
	deliveryViaSecretd, err := deliveryOpenerFromEnv(os.Getenv, grantRPC != nil, executionEnabled)
	if err != nil {
		return err
	}
	if retired, err := controlRetiredFromEnv(os.Getenv, mintViaSecretd, scheddHostAgeKeyDir()); err != nil {
		return err
	} else if retired {
		log.Info("control identity retired on this node: tokens are minted by secretd")
	}
	if retired, err := deliveryRetiredFromEnv(os.Getenv, deliveryViaSecretd, scheddHostAgeKeyDir()); err != nil {
		return err
	} else if retired {
		log.Info("delivery identity retired on this node: delivery values open through secretd")
	}
	var grantor *sched.SecretGrantor
	if grantRPC != nil {
		grantor = sched.NewSecretGrantor(grantRPC, ownerNodeID, vmmRouter.NodeName, engine.Ledger().AppPlacements, log)
		vmmRouter.WithSecretGrantor(grantor) // renewals start after SeedLedger
	}
	// Workloads reach this installation's API through GREGALE_API_URL:
	// FAAS_PUBLIC_API_URL, else api.<platform domain> (ADR-20261026100000).
	if pool != nil {
		volumes := agentstore.New(pool)
		engine.WithDeploymentVolumes(volumes).WithJobVolumes(volumes)
	}
	engine.WithPublicAPIURL(hostidentity.PublicAPIURL(os.Getenv("FAAS_PUBLIC_API_URL"), os.Getenv))
	engine.WithWorkloadS3(os.Getenv("FAAS_PUBLIC_S3_ENDPOINT"), os.Getenv("FAAS_PUBLIC_S3_REGION"))
	if leaseGuard != nil {
		engine.WithTakeoverGuard(leaseGuard)
	}
	engine.WithNodeRegistry(nodeRegistry)
	engine.WithEnvironmentQualificationServiceProxyForTransport(environmentQualificationServiceProxyResolver(store, ownerNodeID,
		os.Getenv(environmentQualificationServiceProxyHTTPEnv), os.Getenv(environmentQualificationServiceProxyHTTPSEnv)))
	// Qualification execution recovery is cleanup-only. Run it on the durable
	// owner that created each frame so an abandoned VM remains charged until
	// vmmd confirms attempt-bound native retirement.
	startEnvironmentQualificationRecovery(ctx, engine, store, ownerNodeID, log)
	startManagedPostgresDrainRecovery(ctx, engine, store, ownerNodeID, log)
	startDatabaseSwitchDrainCapture(ctx, engine, store, store, ownerNodeID, log)
	// ADR-098 PR-D: connection-aware upstream affinity. The
	// FAAS_UPSTREAM_AFFINITY environment value is the bootstrap
	// fallback; the durable data-placement flag can switch the
	// chooser without restarting schedd. When disabled, the
	// engine's upstreamAffinity stays nil and the chooser falls
	// back to the legacy tie-break. FAAS_UPSTREAM_AFFINITY_TTL is
	// operator-overridable (default api.UpstreamAffinityTTL = 30 s,
	// matching the meterd probe cadence so the cache is never more
	// than one probe-cycle stale).
	ttl := api.UpstreamAffinityTTL
	if v := os.Getenv("FAAS_UPSTREAM_AFFINITY_TTL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			ttl = d
		} else {
			log.Warn("FAAS_UPSTREAM_AFFINITY_TTL parse failed; using default", "got", v, "err", err)
		}
	}
	upstreamAffinity := sched.NewUpstreamAffinity(ttl, store)
	upstreamAffinityEnabled := runtimeconfig.NewBoolFlag(os.Getenv("FAAS_UPSTREAM_AFFINITY") != "")
	if upstreamAffinityEnabled.Load() {
		engine.WithUpstreamAffinity(upstreamAffinity)
	} else {
		log.Info("schedd: upstream affinity disabled — FAAS_UPSTREAM_AFFINITY unset; using legacy chooser")
	}
	// ADR-132: data placement is a fleet flag, not an apid-only toggle.
	// schedd keeps the affinity cache ready and switches the engine's pointer
	// atomically when the acknowledged runtime value changes.
	runtimeCtx, runtimeCancel := context.WithCancel(ctx)
	defer runtimeCancel()
	// ADR-20261023115741: schedd holds a capability's background work
	// (crons, triggers, queued deliveries, jobs, workflows) while its
	// platform flag is off for the owning account. The flags ride the same
	// runtime-config watcher and report apply receipts as schedd.
	capabilityFlags := platformflags.NewSet(capflags.Bootstrap(os.Getenv))
	capabilities, err := capflags.Load(capabilityFlags.Snapshot)
	if err != nil {
		return fmt.Errorf("schedd: load capability catalog: %w", err)
	}
	engine.WithCapabilities(capabilities)
	// ADR-1155: on-demand profile capture outcomes, queue waits and the
	// automatic captures schedd skips, for the capture alerts.
	engine.WithProfileCaptureMetrics(wire.NewProfileCaptureMetrics(ops.Registry()))
	requestConcurrency := &runtimeconfig.RequestConcurrency{}
	// ADR-20261106214916: after a node takes a release, find the recently
	// active apps whose snapshots there the release made stale.
	snapshotRefresher := sched.NewSnapshotRefresher(engine, ops.Registry(), log)
	// ADR-20261109172421: memory is the only capacity limit; count what the
	// vCPU and CPU budgets would have refused.
	engine.WithCPUAdmissionMetrics(ops.Registry())
	// ADR-20261107122928 amendment 6: the idle ladder's schedd switches start
	// from the unit's env and follow runtime config from then on.
	ladderSwitches := idleLadderSwitches{
		idleOut:       runtimeconfig.NewBoolFlag(cfg.IdleLadderIdleOut),
		cronWake:      runtimeconfig.NewBoolFlag(cfg.CronPrewake),
		inboundOnly:   runtimeconfig.NewBoolFlag(cfg.IdleInboundFlowsOnly),
		quietPause:    engine,
		idleOutWired:  cfg.QuietPauseLedger,
		cronWakeWired: prewarmEnabled(os.Getenv("FAAS_PREWARM_ENABLED")),
	}
	runtimeKeys, runtimeApply := runtimeconfig.WithPlatformFlags(append(append(append([]string{runtimeconfig.KeyDataPlacement, runtimeconfig.KeyFullEnvironmentClones, runtimeconfig.KeyDevPrimeServes}, runtimeconfig.RequestConcurrencyKeys...), snapshotRefreshKeys...), idleLadderConfigKeys...),
		func(ctx context.Context, key string, value json.RawMessage, _ int64) error {
			if handled, err := applyIdleLadderConfig(ladderSwitches, key, value); handled {
				if err == nil {
					log.Info("schedd: applied idle ladder setting (ADR-20261107122928)", "key", key, "value", string(value))
				}
				return err
			}
			if handled, err := requestConcurrency.Apply(key, value); handled {
				if err == nil {
					log.Info("schedd: applied request limit setting (ADR-20261101215228)", "key", key, "value", string(value))
				}
				return err
			}
			if handled, err := applySnapshotRefreshConfig(snapshotRefresher, key, value); handled {
				if err == nil {
					log.Info("schedd: applied snapshot refresh setting (ADR-20261106214916)", "key", key, "value", string(value))
				}
				return err
			}
			enabled, err := runtimeconfig.Bool(value)
			if err != nil {
				return err
			}
			if key == runtimeconfig.KeyFullEnvironmentClones {
				fullEnvironmentClones.Store(enabled)
			}
			if key == runtimeconfig.KeyDevPrimeServes {
				engine.SetDevPrimeServes(enabled)
				log.Info("schedd: applied developer prime setting (ADR-20261122200000)", "enabled", enabled)
			}
			if key == runtimeconfig.KeyDataPlacement {
				upstreamAffinityEnabled.Store(enabled)
				if enabled {
					engine.WithUpstreamAffinity(upstreamAffinity)
				} else {
					engine.WithUpstreamAffinity(nil)
				}
			}
			return nil
		}, capabilityFlags)
	watcher := runtimeconfig.New(store, pool, runtimeKeys, runtimeApply, log)
	watcher.Daemon = "schedd" // ADR-1700 apply receipts
	if err := watcher.Reconcile(runtimeCtx); err != nil {
		log.Warn("schedd: initial runtime config reconcile failed", "err", err)
	}
	go func() {
		if err := watcher.Run(runtimeCtx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("schedd: runtime config watcher exited", "err", err)
		}
	}()
	go func() {
		if err := snapshotRefresher.Run(runtimeCtx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("schedd: snapshot refresher exited", "err", err)
		}
	}()

	// ADR-201 §3: egress circuit breaker. Off unless the operator sets
	// FAAS_EGRESS_CIRCUIT_BREAKER, and additionally inert unless the
	// ADR-098 probe is running — without probe rows the breaker has no
	// health signal at all, so enabling one without the other would be a
	// silent no-op that looks like protection. That combination is a
	// startup error rather than a warning, per the ADR's rollout section.
	egressCircuitEnabled, err := api.EgressCircuitBreakerEnabled(os.Getenv("FAAS_EGRESS_CIRCUIT_BREAKER"))
	if err != nil {
		return err
	}
	if egressCircuitEnabled {
		if os.Getenv("FAAS_UPSTREAM_PROBE") == "" {
			log.Error("schedd: FAAS_EGRESS_CIRCUIT_BREAKER is set but FAAS_UPSTREAM_PROBE is not; " +
				"the breaker has no health signal without the ADR-098 probe")
			return fmt.Errorf("schedd: FAAS_EGRESS_CIRCUIT_BREAKER requires FAAS_UPSTREAM_PROBE")
		}
		applier := sched.NewRoutedEgressCircuitApplier(
			vmmRouter,
			sched.NewStoreEgressCircuitNodeLister(store),
		).WithDesiredStore(store)
		// The resolver is the node's own DNS. schedd resolves the upstream
		// locally so the plaintext host never crosses the vmmd wire — the
		// RPC carries a resolved address, and every label and log line
		// carries only host_redacted_hash (ADR-098 §11).
		resolver := func(ctx context.Context, host string) ([]string, error) {
			addrs, err := net.DefaultResolver.LookupHost(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(addrs) == 0 {
				return nil, fmt.Errorf("schedd: egress circuit: no address for upstream")
			}
			return addrs, nil
		}
		egressBreaker := sched.NewEgressCircuitBreaker(applier, resolver, log).WithMetrics(ops)
		egressLoop := sched.NewEgressCircuitLoop(
			egressBreaker,
			sched.NewStoreEgressCircuitCandidateReader(store, 10*time.Minute, time.Now),
			api.UpstreamAffinityTTL, // one probe cadence
			0,                       // default: four intervals
			log,
		).WithAppLister(store.ListAppEgressCircuitAppIDs).WithAppAllowed(engine.EgressCircuitAllowed)
		// One pass before the first tick so a schedd restart re-derives
		// breaker state from the probe history instead of starting blind
		// with every circuit closed. It looks names up, so it must not hold
		// up the daemon's start.
		go func() {
			if err := egressLoop.Tick(ctx); err != nil {
				log.Warn("schedd: initial egress circuit reconcile failed", "err", err)
			}
			egressLoop.Run(ctx)
		}()
		log.Info("schedd: egress circuit breaker enabled", "interval", egressLoop.Interval())
	}

	// Issue #555 PR-6 — per-deployment 100% sampling window.
	//
	// otelinit.Init wires the OTel SDK (sampler chain:
	// ParentBased(DeploymentAware(TraceIDRatioBased(rate)))). The
	// returned handle owns the per-deployment counter that the
	// scheduler (and the engine's sched.wake span) consult via
	// the sampler. Shutdown flushes the batch span processor on
	// drain.
	//
	// The watcher (sched.DeploymentCounterWatcher) resets the
	// counter on the "last live instance parked for this
	// deployment" transition, observed via the in-process
	// Platform `wake` topic — so we must also wire a real
	// Broadcaster into NewPlatform below (replacing the prior
	// `nil` arg).
	otelHandle, err := otelinit.Init(ctx, otelinit.Config{
		Name:              "schedd",
		Version:           wire.Version,
		MetricsRegisterer: ops.Registry(),
		MetricPrefix:      ops.MetricPrefix(),
	}, log)
	if err != nil {
		return fmt.Errorf("schedd: otelinit: %w", err)
	}
	defer func(ctx context.Context) {
		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = otelHandle.Shutdown(shutdownCtx)
	}(ctx)

	// ADR-053 — slice-3 signature verification. Construct the
	// in-memory (key_id → *ecdsa.PublicKey) registry, load the
	// initial snapshot from compute_node_keys (migration 00076),
	// then subscribe to the 'compute_node_changed' pg_notify
	// channel so a vmmd registering (or rotating) its key
	// lands on the next listener tick. The handler
	// (pkg/scheddgrpc.Server.ReportCapacity) reads
	// engine.NodeKeyRegistry() — the engine's accessor is
	// nil-safe so pre-slice-3 fixtures keep working, but
	// production always wires a non-nil registry here.
	//
	// The initial Refresh is best-effort: a transient loader
	// failure is logged at Warn and the daemon keeps running
	// with the empty registry. The first successful
	// 'compute_node_changed' notify populates the map; until
	// then the handler rejects every report with
	// ErrUnknownNodeKey, which is the safer default (silent
	// unsigned-accept is the failure mode slice-3 closes).
	keys := sched.NewNodeKeyRegistry(pgNodeKeyLoader{pool: pool}, log)
	wireNodeKeyMetrics(ops.Registry(), keys)
	engine.WithNodeKeyRegistry(keys)
	if n, err := keys.Refresh(ctx); err != nil {
		log.Warn("schedd: initial node key registry refresh failed; first notify will populate",
			"err", err)
	} else {
		log.Info("schedd: node key registry loaded", "keys", n)
	}
	if deps.subscribeNodeKeyChanges != nil {
		go subscribeWithReconnect(ctx, "node keys", log,
			deps.subscribeNodeKeyChanges, pool, keys.Run)
	}

	// ADR-038 / Tier 3 phase 3: load the build-attestation
	// verification pub key at startup. Defaults to
	// /etc/faas/secrets/sign-pub.pem (root:root 0444);
	// FAAS_SIGN_PUB overrides for test harnesses. Fail-loud on
	// missing/insecure perms — silent insecure boots are the
	// failure mode ADR-038 §Consequences Compatibility calls out.
	//
	// The verifier also needs the storage backend (to read the
	// layer + sig blobs during verification). schedd resolves
	// the same way imaged does — the env-driven fork
	// (FAAS_STORAGE_BACKEND) keeps a remote OCI distribution
	// backend transparent. vmmd does the storage.Get on the
	// chroot mount path; schedd reads the sig blob directly via
	// the same key the imaged signer wrote under.
	signPubPath := deps.signPubPath
	if signPubPath == "" {
		signPubPath = envOr("FAAS_SIGN_PUB", cosign.DefaultSignPubPath)
	}
	storageBackend, err := storage.BackendFromEnvContext(ctx)
	if err != nil {
		return fmt.Errorf("schedd: storage backend: %w", err)
	}
	// ADR-20261117190000: on a granted compute node schedd holds no store
	// credential either; its signature and snapshot reads go through
	// secretd grants and its deletes become control-plane requests.
	// Deletes must be deferred first: storage.UseGrants refuses a backend
	// that still deletes directly.
	if deferred, err := objectgc.DeferFromEnv(os.Getenv, storageBackend, store, "schedd"); err != nil {
		return fmt.Errorf("schedd: %w", err)
	} else if deferred {
		log.Info("schedd: shared-store deletes deferred to the control plane")
	}
	storageGranted, closeStorageGrants, err := secretdgrant.FromEnv(ctx, os.Getenv, storageBackend, "schedd", log)
	if err != nil {
		return err
	}
	defer closeStorageGrants()
	// ADR-054 acceptance: wire the LocalCacheBackend observer so
	// stale-fallback serves on the wake path emit
	// `schedd_storage_cache_stale_fallback_total`. The schedd
	// counter complements the vmmd/imaged emissions: a single cold-
	// boot that hits stale-fallback will trip both schedd and vmmd,
	// so the rate() comparison surfaces "one stall, two emitters"
	// (consistent) vs "registry down across many wakes" (rate
	// diverges — schedd's wake-side emits rise faster than vmmd's
	// boot-side emits). Uses storage.AsCacheBackend so the observer
	// attaches even when the BackendFromEnv shape changes (a future
	// metrics wrapper, router-encloses-cache, etc.). Nil result is
	// expected on single-box local deploys — the cache is opt-in
	// there.
	if cacheBE := storage.AsCacheBackend(storageBackend); cacheBE != nil {
		cacheBE.SetObserver(storage.LogCacheObserver{
			Logger: log,
			Next: storage.FuncCacheObserver(func() {
				ops.StorageCacheStaleFallback().Inc()
			}),
		})
	}
	verifier, err := cosign.NewLocalVerifier(signPubPath, storageBackend)
	if err != nil {
		return fmt.Errorf("schedd: load sign pub %q: %w (run `faas sign-keys init` on imaged's host if missing)", signPubPath, err)
	}
	// ADR-20261109170000: refuse v1 signatures, which can be replayed onto
	// another app's storage key, once `signd resign` has converted them.
	requireV2 := os.Getenv("FAAS_ARTIFACT_SIGNATURE_REQUIRE_V2") == "1"
	verifier.RequireV2(requireV2)
	log.Info("schedd: build attestation verifier ready", "pub", signPubPath, "require_v2", requireV2)
	// ADR-038 amendment (2026-10-24): remember verified layers across
	// restarts, so the first wakes after a restart do not wait for whole
	// layers to be read and hashed again.
	recordsPath := envOr("FAAS_LAYER_ATTESTATION_RECORDS", cosign.DefaultAttestationRecordsPath)
	if err := verifier.RememberVerifications(recordsPath, time.Duration(api.LayerAttestationRecordMaxAgeHours)*time.Hour); err != nil {
		log.Warn("schedd: layer verifications stay in memory only", "path", recordsPath, "err", err)
	}
	engine.WithVerifier(verifier)
	attestationWarmCtx, cancelAttestationWarm := context.WithCancel(ctx)
	defer cancelAttestationWarm()
	(&layerAttestationWarm{
		store:       store,
		verifier:    verifier,
		ownerNodeID: ownerNodeID,
		owns:        engine.OwnsApp,
		interval:    api.AttestationWarmInterval,
		log:         log,
	}).start(attestationWarmCtx)
	// Issue #561 — wire the spend-cap pause-workload seam. Engine
	// consults the checker inside admitGate AFTER the existing
	// min-floor branch; a cap-reached app refuses new wakes with
	// `*api.Problem{Code: CodeAdmissionRefused}`. 5 s TTL — the
	// customer raised the cap via POST /v1/account/overage-cap; the
	// next wake after a raise should succeed within seconds, not
	// minutes. Worst-case overadmission window: one extra wake per
	// customer per 5 s, bounded by the meterd quota tick (per-minute)
	// for sustained over-the-cap traffic.
	engine.WithOverageChecker(sched.NewMemCacheOverageChecker(store, 5*time.Second))

	// ADR-051 PR-D review finding #6: app.characterized audit row
	// emission on the cold-boot wake path. Shares the same
	// `audit.New(store, log, ops, "schedd")` instance Loop.WithAudit
	// uses — the Auditor is stateless and idempotent across callers
	// (pkg/audit/audit.go). Best-effort per ADR-035: never blocks
	// the RUNNING transition.
	engine.WithAudit(audit.New(store, log, ops, "schedd"))

	// issue #517 / PR-C / ADR-064 — wire the wake-timeline fan-out
	// (pkg/events.Platform) on the engine. Schedd is the canonical
	// emit site for wake.queue_accepted / wake.admitted /
	// wake.boot_started / wake.boot_completed / wake.boot_failed /
	// wake.park_started / wake.park_completed / wake.stalled
	// (vmmd / gatewayd-internal / builderd / apid mirror corroborating
	// observations).
	//
	// Issue #555 PR-6 — wire a real Broadcaster (was nil before)
	// so the DeploymentCounterWatcher can subscribe in-process.
	// Cross-process delivery for the /v1/apps/{slug}/wakes/
	// {wake_id}/timeline endpoint still uses pg_notify; the
	// Broadcaster is the in-process fast path.
	bc := events.New()
	eventsPlatform := events.NewPlatform("schedd", store, log, ops, bc)
	engine.WithEvents(eventsPlatform)

	// Workstream B / ADR-137: the recovery arbiter is driven by a durable
	// per-schedd sweep. It owns the migrate-vs-recreate decision and the
	// lifecycle-completion CAS; the old notify-only migrator is intentionally
	// not started below, otherwise the same node event would have two drivers.
	recoveryArbiter := sched.NewArbiter(
		sched.MigrationDispatcherFunc(engine.MigrateRecoveryInstance),
		engine,
	).WithParkDispatcher(engine)
	engine.WithRecoveryArbiter(recoveryArbiter)
	recoveryRunner := sched.NewRecoveryRunner(store, recoveryArbiter, eventsPlatform, log).
		WithNodeObserver(engine.ObserveNodeLifecycles)
	go func() {
		if err := recoveryRunner.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Warn("schedd: recovery runner: run returned", "err", err)
		}
	}()

	// Issue #554 / ADR-078 — per-deployment liveness-restart
	// sliding window. The Engine calls RecordRestart on every
	// DestroyForLivenessFailure; on the Nth restart in the
	// window the same call flips the parent app to evicted_cold
	// (audit kind instances.parked_liveness_exhausted). The
	// Loop shares the same pointer via WithLivenessWindow so
	// future periodic cleanup has the same ring the engine
	// already writes to.
	livenessWindow := sched.NewLivenessWindow(
		time.Duration(api.DefaultLivenessWindowSeconds)*time.Second,
		api.DefaultLivenessMaxRestarts,
	)
	engine.WithLivenessWindow(livenessWindow)

	// Issue #555 PR-6 — start the DeploymentCounterWatcher. The
	// watcher resets the per-deployment 100% sampling window on
	// the "last live instance parked" transition. The
	// LiveInstanceCounter interface is satisfied by
	// state.PgStore (and MemStore) via CountLiveInstancesByDeployment.
	counterWatcher := sched.NewDeploymentCounterWatcher(bc, otelHandle.DeploymentCounter, store, log)
	go func() {
		if err := counterWatcher.Run(ctx); err != nil {
			log.Warn("deployment_counter_watcher: run ended", "err", err)
		}
	}()

	// Mega-1 jobs wiring (issue #1184 Workstream A / ADR-099).
	// FAAS_JOBS_DISPATCH=1 opts this schedd into dispatching queued
	// job_tasks; the engine seams are wired regardless of the gate so
	// enabling dispatch does not select a fail-open/no-op implementation.
	jobsDispatched := jobsDispatchEnabled(os.Getenv("FAAS_JOBS_DISPATCH"))
	if jobsDispatched {
		log.Info("schedd jobs dispatch enabled — clustering flag FAAS_JOBS_DISPATCH=1 set")
	} else {
		log.Info("schedd jobs dispatch disabled — set FAAS_JOBS_DISPATCH=1 to enable (Mega-1 cluster-wide gate)")
	}
	engine.WithJobVmmClient(vmmRouter).WithJobExitWaiter(vmmRouter)
	engine.WithCIJobsRuntime(ci.NewPostgresStore(pool), ci.ConfigFromEnv(os.Getenv), os.Getenv(ci.RuntimeURLEnv))
	if leaser := sched.NewPgLeaserFromPool(pool, ownerNodeID, nil); leaser != nil {
		engine.WithJobLeaser(sched.AdaptJobLeaser(leaser))
	}
	// adr: 1578
	// Reconstruct measured destination work before ledger seeding and serving.
	// Failures retain durable capacity/ownership for the fenced expiry path.
	migrationRecoveryReady := true
	if recovered, err := engine.RecoverFunctionMigrations(ctx); err != nil {
		migrationRecoveryReady = false
		log.Warn("recover function migrations at startup", "recovered", recovered, "err", err)
	}
	// Rebuild admission accounting from any instances still live from a prior
	// run before we start admitting new wakes.
	seedLedgerReady := migrationRecoveryReady
	if err := engine.SeedLedger(ctx); err != nil {
		seedLedgerReady = false
		log.Warn("seed ledger", "err", err)
	}
	if grantor != nil {
		go grantor.Run(ctx)
	}
	if err := engine.SeedDataRepairRehearsals(ctx); err != nil {
		// As with init engine above: a cancel that lands before startup
		// completes is a clean drain, not a seeding failure.
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("schedd: seed repair rehearsal capacity: %w", err)
	}
	if err := startDataRepairRehearsals(ctx, engine, store, vmmRouter, ownerNodeID, seedLedgerReady, log); err != nil {
		return err
	}
	qualificationDispatchValue := os.Getenv("FAAS_ENVIRONMENT_GITOPS_QUALIFICATION_DISPATCH")
	qualificationDispatchRequested := environmentQualificationDispatchEnabled(qualificationDispatchValue)
	qualificationDispatchEnabled := environmentQualificationDispatchAllowed(qualificationDispatchValue, seedLedgerReady)
	if qualificationDispatchEnabled {
		log.Info("schedd: environment GitOps qualification dispatch enabled by explicit gate")
	} else if qualificationDispatchRequested {
		log.Warn("schedd: environment GitOps qualification dispatch withheld because migration recovery or admission ledger seeding failed")
	} else {
		log.Info("schedd: environment GitOps qualification dispatch disabled; native acceptance is still required")
	}
	startEnvironmentQualificationDispatch(ctx, engine, store, ownerNodeID, qualificationDispatchEnabled, log)

	// gRPC surface for gatewayd-internal (ADR-018): unix socket by default;
	// tcp requires the tls_* cluster and is issue #95.
	//
	// ADR-052 §5 / PR-E: route the load through the WithReload factory
	// so a SIGHUP-driven reload swaps the inbound server's leaf via
	// stdlib's per-handshake GetConfigForClient callback. serverRotator
	// holds the live config; Listen's outer tls.Config installs the
	// rotator's Reload closure at startup so subsequent Set calls
	// surface rotated material on the next handshake without
	// rebuilding the gRPC server.
	serverRotator := wire.NewTLSRotator(nil)
	serverTLS, err := cfg.LoadServerTLSWithPrefixAndVerifierAndReload(scheddServerVerifier(nodeVerifier), serverRotator.Reload(nil))
	if err != nil {
		return fmt.Errorf("schedd: load server TLS: %w", err)
	}
	serverRotator.Set(serverTLS)
	// ADR-052 §5 / PR-E: SIGHUP-driven TLS cert rotation. schedd
	// doesn't yet have its own hupCh (pkg/wire.Daemon's is consumed
	// by watchLogLevelReload). Install two parallel ones — each
	// gets every SIGHUP (signal.Notify fans the signal out to every
	// registered channel). Same pattern as cmd/vmmd/main.go:1115-1118's
	// egress-bundle reload. Best-effort failure posture (matches
	// egress bundle): a failed reload keeps prior material live,
	// never bricks.
	serverHupCh := make(chan os.Signal, 1)
	signal.Notify(serverHupCh, syscall.SIGHUP)
	defer signal.Stop(serverHupCh)
	vmmHupCh := make(chan os.Signal, 1)
	signal.Notify(vmmHupCh, syscall.SIGHUP)
	defer signal.Stop(vmmHupCh)
	// serverReload re-runs the loader on every SIGHUP and surfaces
	// the freshly-loaded *tls.Config via rotator.Set on success.
	// The closure is goroutine-safe (the loader is stateless
	// beyond cfg).
	serverReload := func() (*tls.Config, error) {
		return cfg.LoadServerTLSWithPrefixAndVerifierAndReload(scheddServerVerifier(nodeVerifier), nil)
	}
	vmmReload := func() (*tls.Config, error) {
		return cfg.LoadVMMTLSWithPrefixAndVerifierAndReload(vmmVerifier, nil)
	}
	go wire.WatchTLSReload(ctx, log, serverHupCh, serverRotator, serverReload)
	go wire.WatchTLSReload(ctx, log, vmmHupCh, vmmRotator, vmmReload)

	lis, err := deps.listen(ctx, listenTarget, serverTLS, cfg.OwnerUser)
	if err != nil {
		return fmt.Errorf("schedd: listen %s: %w", listenTarget, err)
	}
	// faas-schedd.socket keeps the listener open across restarts; it must
	// carry only the address schedd serves (listen_addr / socket_path).
	if err := wire.RequireInheritedListenersClaimed("schedd"); err != nil {
		_ = lis.Close()
		return err
	}
	// Issue #571 PR-A2: /readyz probe (PG ping + gRPC bound).
	// Probe construction is platform-portable — pool may be nil
	// in unit tests that don't wire a real pgxpool; the probe
	// short-circuits to "pg pool nil (test path)" in that case.
	scheddProbe, scheddBound := BuildReadinessProbe(ctx, pool, 5*time.Second)
	scheddProbe.SetReadyObserver(func(ready bool, reason string) {
		ops.MarkReady("schedd", ready, reason)
	})
	// NOTE: scheddBound.MarkBound() is intentionally NOT called
	// here — see cmd/schedd/readiness.go for why. The flip must
	// fire inside the serve goroutine, just before gsrv.Serve,
	// so a panic during the ~465 lines of setup below cannot
	// leave /readyz reporting ready while no gRPC server is
	// actually running (PR #1091 review Finding 5).
	// Gateways' warm-hint and log streams and vmmd's capacity reports stay
	// open indefinitely; the drain ends them at shutdown so GracefulStop
	// waits only for unary RPCs and the replacement starts sooner.
	streamDrain := wire.NewStreamDrain()
	gsrv := grpc.NewServer(append(append(
		wire.ServerCredsOrEmpty(serverTLS),
		wire.TraceServerOptions()...),
		streamDrain.ServerOption(),
		grpc.MaxRecvMsgSize(agentrunproto.MaxStartMessageBytes), // an agent run's start
	)...)
	// scheddgrpc.New(gsrv) is called after the instancestats.Reader
	// is constructed below, so the server can serve
	// ListInstanceStats (issue #279 / PR-B). A no-stats server
	// (the legacy path) would return an empty list — the meterd
	// sampler degrades to "no CPU data" without restarting.
	// See scheddgrpc.NewWithStats.

	var httpSrv *http.Server
	if cfg.MetricsAddr != "" {
		mux := http.NewServeMux()
		// The canonical scrape combines the wire metrics and the dashboard
		// gauges. Keep the sibling endpoint below for existing operators.
		registerSchedulerMetrics(mux, ops.Registry(), dashGauges.Registry())
		// Issue #571 PR-A2: /healthz + /readyz on the metrics mux
		// (operator-side, loopback-only). Source of truth is the
		// same BuildReadinessProbe wired at the deps.listen site
		// above — single source between /readyz body and the
		// daemon_ready gauge (issue #586 / ADR-129).
		wire.ControlMuxLite(mux, scheddProbe.ReadyFunc(), scheddProbe.ReasonFunc())
		// ADR-122: apply the canonical metrics-listener shape —
		// RT/WT/IT/MHB from cfg.MetricsListener (cfg → constant
		// fallback). ReadHeaderTimeout=10s stays from before ADR-122.
		readTimeout, writeTimeout, idleTimeout, maxHeaderBytes := cfg.MetricsListener()
		httpSrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       readTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       idleTimeout,
			MaxHeaderBytes:    int(maxHeaderBytes),
		}
		go func() {
			if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("metrics http", "err", err)
			}
		}()
		log.Info("metrics listening", "addr", cfg.MetricsAddr)
	}

	// The gRPC server is registered further down (after the
	// instancestats.Reader is constructed — issue #279 / PR-B). The
	// actual Serve(lis) call must run AFTER Register has been
	// invoked, otherwise grpc.NewServer fatals with
	// "Server.RegisterService after Server.Serve". We therefore
	// defer the Serve goroutine to just after the Register call
	// further below. Tests that look for "grpc listening" still
	// find the message — it's emitted from that goroutine.

	log.Info("schedd ready",
		"ram_ceiling_mb", api.RAMAdmissionCeilingMB,
		"eviction_threshold_mb", sched.EvictionThresholdMB,
		"vcpu_slots", api.VCPUSlots,
		"fc_version", fcVersion)

	// ADR-026 deletion subscriber. Long-lived goroutine under the
	// same ctx as loop.Run. The subscriber is purely a drain (PR #83
	// review #6 collapsed the SubFn reconnect path); the production
	// schedule is "Subscribe once at startup, dial again on transient
	// errors". Linear 1s → 30s backoff lives here in cmd/schedd, not
	// inside pkg/sched, so the package stays a thin adapter. nil seam
	// = skip in tests that don't want a fake channel.
	if deps.subscribeDeletion != nil {
		sub := sched.NewDeletionSubscriber(engine, log)
		go subscribeWithReconnect(ctx, "deletion", log, deps.subscribeDeletion, pool, sub.Run)
	}

	// ADR-098: app-delete dispatch is folded into loop.Run's
	// existing LISTEN (see loop.go's NotifyAppDelete case in
	// handleNotification). No standalone goroutine, no extra pool
	// connection — same zero-cost multiplexing pattern as
	// NotifyCronRunNow (PR-D / issue #791). The AppDeleteSubscriber
	// is constructed and passed to the loop via
	// WithAppDeleteSubscriber below so loop.handleNotification can
	// call evictApp on every NotifyAppDelete delivery.

	// tier-2 PR-B (ADR-031 + ADR-033): egress drift subscriber.
	// Same dial-loop shape as the deletion subscriber above
	// (see subscribeWithReconnect for the shared backoff shape).
	// The production channel is NotifyAppChanged; the subscriber
	// filters to kind="updated" internally. nil seam = skip in
	// tests that don't want a fake channel.
	if deps.subscribeEgressDrift != nil {
		driftSub := sched.NewEgressDriftSubscriber(engine, vmmRouter, log)
		go subscribeWithReconnect(ctx, "egress drift", log, deps.subscribeEgressDrift, pool, driftSub.Run)
	}

	// Private-network runtime integration (provider-neutral first slice). The
	// durable attachment reconciler remains disabled unless explicitly enabled;
	// Gregale-owned networks use the durable network store directly, while the
	// legacy operator registry remains available for external/provider attachments.
	var privateNetworkSubscriber *sched.PrivateNetworkAttachmentSubscriber
	var privateNetworkPolicySubscriber *sched.PrivateNetworkPolicySubscriber
	var privateNetworkPeeringSubscriber *sched.PrivateNetworkPeeringSubscriber
	var privateNetworkFabricDeletionSubscriber *sched.PrivateNetworkFabricDeletionSubscriber
	if api.PrivateNetworkEnabled() && !privateNetworkReconcilersRun(cfg.Role) {
		log.Info("schedd: private network reconciler left to the central scheduler", "role", cfg.Role)
	} else if api.PrivateNetworkEnabled() {
		reconcileStore, ok := any(store).(state.AppPrivateNetworkAttachmentReconcileStore)
		if !ok {
			log.Warn("schedd: private network reconciler unavailable; state store lacks reconcile extension")
		} else {
			var connector privatenetwork.Connector
			configuredCount := 0
			if api.PrivateNetworkFabricEnabled() {
				fabricStore, storeOK := any(store).(state.PrivateNetworkStore)
				if !storeOK {
					log.Warn("schedd: Gregale network fabric unavailable; state store lacks private network extension")
				} else {
					storeConnector, connErr := privatenetwork.NewStoreConnector(fabricStore)
					if connErr != nil {
						return connErr
					}
					connector = storeConnector
				}
			} else {
				networks, parseErr := privatenetwork.ConfiguredNetworksFromJSON(os.Getenv("FAAS_PRIVATE_NETWORKS"))
				if parseErr != nil {
					return parseErr
				}
				configuredConnector, connErr := privatenetwork.NewConfiguredConnector(networks)
				if connErr != nil {
					return connErr
				}
				connector = configuredConnector
				configuredCount = len(networks)
			}
			var fabricApplier privatenetwork.FabricApplier
			if api.PrivateNetworkFabricEnabled() {
				fabricRouter, fabricOK := any(vmmRouter).(sched.PrivateNetworkFabricRouter)
				if !fabricOK {
					log.Warn("schedd: Gregale network fabric unavailable; vmmd router lacks fabric capability")
					// Do not fall back to route-only readiness when the
					// Gregale fabric flag is on. That would publish a
					// ready attachment without a node bridge.
					connector = nil
				} else {
					fabricApplier = sched.NewPrivateNetworkFabricApplier(store, fabricRouter, log)
					teardownRouter, teardownOK := any(vmmRouter).(sched.PrivateNetworkFabricTeardownRouter)
					if !teardownOK {
						log.Warn("schedd: Gregale network fabric teardown unavailable; vmmd router lacks teardown capability")
					} else {
						teardown := sched.NewPrivateNetworkFabricTeardown(store, teardownRouter, log)
						privateNetworkFabricDeletionSubscriber = sched.NewPrivateNetworkFabricDeletionSubscriber(teardown, log)
					}
				}
			}
			if connector == nil {
				log.Warn("schedd: private network reconciler skipped; connector unavailable")
			} else {
				applier := sched.NewPrivateNetworkRouteApplier(store, vmmRouter, log)
				var peeringStore state.PrivateNetworkPeeringReconcileStore
				var peeringStoreOK bool
				if api.PrivateNetworkFabricEnabled() {
					peeringStore, peeringStoreOK = any(store).(state.PrivateNetworkPeeringReconcileStore)
					if peeringStoreOK {
						// Attachment replays must retain routes from peerings that
						// have already converged; otherwise the two workers could
						// race and a base-CIDR replay would withdraw them.
						applier.WithPeeringStore(peeringStore)
					}
				}
				reconciler, reconErr := privatenetwork.NewReconciler(reconcileStore, connector, applier, privatenetwork.ReconcilerOptions{
					Logger: log,
					RecordObservation: func(ctx context.Context, obs privatenetwork.ReconcileObservation) error {
						healthStore, ok := any(store).(state.PrivateNetworkAttachmentHealthStore)
						if !ok {
							return nil
						}
						return privatenetwork.PersistNodeObservations(ctx, healthStore, obs)
					},
					Fabric: fabricApplier,
					Observe: func(obs privatenetwork.ReconcileObservation) {
						privateNetworkMetrics.Observe(obs)
						readyNodes, failedNodes := 0, 0
						for _, node := range obs.Nodes {
							switch node.Status {
							case api.PrivateNetworkAttachmentStatusReady:
								readyNodes++
							case api.PrivateNetworkAttachmentStatusError:
								failedNodes++
							}
						}
						fabricReady, fabricFailed := 0, 0
						for _, node := range obs.FabricNodes {
							switch node.Status {
							case api.PrivateNetworkAttachmentStatusReady:
								fabricReady++
							case api.PrivateNetworkAttachmentStatusError:
								fabricFailed++
							}
						}
						log.Debug("private network reconciliation", "app", obs.AppID, "status", obs.Status, "outcome", obs.Outcome, "duration", obs.Duration, "ready_nodes", readyNodes, "failed_nodes", failedNodes, "fabric_ready_nodes", fabricReady, "fabric_failed_nodes", fabricFailed)
					},
				})
				if reconErr != nil {
					return reconErr
				}
				go func() {
					if err := reconciler.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
						log.Warn("schedd: private network reconciler stopped", "err", err)
					}
				}()
				if api.PrivateNetworkFabricEnabled() {
					if !peeringStoreOK {
						log.Warn("schedd: private network peering reconciler unavailable; state store lacks peering extension")
					} else {
						peeringApplier := sched.NewPrivateNetworkPeeringRouteApplierWithRouteApplier(store, applier, log)
						peeringReconciler, peeringErr := privatenetwork.NewPeeringReconciler(peeringStore, peeringApplier, privatenetwork.PeeringReconcilerOptions{
							Logger: log,
							Observe: func(obs privatenetwork.PeeringReconcileObservation) {
								log.Debug("private network peering reconciliation", "account", obs.AccountID, "region", obs.Region, "outcome", obs.Outcome, "duration", obs.Duration, "peerings", obs.Peerings, "routes", obs.Routes, "failed", obs.Failed)
							},
						})
						if peeringErr != nil {
							return peeringErr
						}
						privateNetworkPeeringSubscriber = sched.NewPrivateNetworkPeeringSubscriber(peeringReconciler, log)
						go func() {
							if err := peeringReconciler.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
								log.Warn("schedd: private network peering reconciler stopped", "err", err)
							}
						}()
						log.Info("schedd: private network peering reconciler enabled")
					}
				}
				// Use the loop's existing LISTEN connection for the live detach
				// fast path and the durable outbox worker below for replay. This
				// keeps both the operator-managed registry and Gregale's own
				// network fabric on the same provider-neutral path.
				privateNetworkSubscriber = sched.NewPrivateNetworkAttachmentSubscriber(applier, log).WithNotificationPool(pool)
				privateNetworkPolicySubscriber = sched.NewPrivateNetworkPolicySubscriber(reconciler, log)
				log.Info("schedd: private network reconciler enabled", "configured_networks", configuredCount, "gregale_fabric", api.PrivateNetworkFabricEnabled())
			}
		}
	} else {
		log.Info("schedd: private network reconciler disabled", "env", "FAAS_PRIVATE_NETWORK_ENABLED")
	}

	// Phase 2 / Gate A (migration 00084): placement claim
	// subscriber. The post-00084 schema lets apid insert apps
	// with node_id = NULL; schedd races to stamp the owner on
	// kind="created" via Engine.ClaimUnplaced. The
	// EgressDriftSubscriber above shares the same channel but
	// filters to kind="updated"; both run side-by-side. nil seam
	// = skip in tests that don't want a fake channel; the
	// unplaced sweep below still runs.
	// ADR-20261110210000 §4: under control-plane owner authority a compute
	// node's schedd never claims an app; the control plane's does.
	if deps.subscribePlacementClaim != nil && owners.claimsOwners(cfg.Role) {
		claimSub := sched.NewPlacementClaimSubscriber(engine, log)
		go subscribeWithReconnect(ctx, "placement claim", log, deps.subscribePlacementClaim, pool, claimSub.Run)
	}

	// Tier A4 / ADR-064: rebalancer tunables. Read once at
	// startup; panic on a malformed env (operator typo must
	// surface at boot, not as silent api.* defaults that
	// mask the typo at the next drain). Schedd main is the
	// only place an operator-facing env override lives;
	// every other limit stays a pkg/api/limits.go
	// constant (CLAUDE.md hard limits policy). This block
	// runs BEFORE the rebalancer goroutine + cold-start
	// sweep below so an early drain event observes the
	// tuned values, not the api.* defaults.
	if v := os.Getenv("FAAS_REBALANCE_COOLDOWN_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_REBALANCE_COOLDOWN_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_REBALANCE_COOLDOWN_SECONDS: %s", v)
		}
		if v2 := os.Getenv("FAAS_REBALANCE_MAX_PER_TICK"); v2 != "" {
			m, parseErr2 := strconv.Atoi(v2)
			if parseErr2 != nil || m <= 0 {
				return fmt.Errorf("FAAS_REBALANCE_MAX_PER_TICK: %s", v2)
			}
			engine.WithRebalanceConfig(n, m)
		} else {
			engine.WithRebalanceConfig(n, api.RebalanceMaxPerTickPerNode)
		}
	} else if v := os.Getenv("FAAS_REBALANCE_MAX_PER_TICK"); v != "" {
		m, parseErr := strconv.Atoi(v)
		if parseErr != nil || m <= 0 {
			return fmt.Errorf("FAAS_REBALANCE_MAX_PER_TICK: %s", v)
		}
		engine.WithRebalanceConfig(api.RebalanceCooldownSeconds, m)
	}

	// Tier A5 / ADR-066: live-instance migration cap. Same
	// rationale as the A4 rebalance block above — the
	// per-engine override exists so an operator can tune
	// without restarting schedd; a bad env panics via
	// WithMigrateLiveConfig so a typo doesn't silently fall
	// back to the api.* default.
	if v := os.Getenv("FAAS_MIGRATE_LIVE_MAX_PER_TICK"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_MIGRATE_LIVE_MAX_PER_TICK must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_MIGRATE_LIVE_MAX_PER_TICK: %s", v)
		}
		engine.WithMigrateLiveConfig(n)
	}

	// Tier A5 / ADR-066: live-instance migration lease
	// window. Same env-override rationale as the
	// MAX_PER_TICK above. The default lives in
	// pkg/api/limits.go (MigrateLiveLeaseSeconds); an operator
	// tunes this on the OCIRegistry backend's snapshot-pull
	// latency. A bad env returns a typed error so the daemon
	// fails fast at boot rather than silently falling back.
	if v := os.Getenv("FAAS_MIGRATE_LIVE_LEASE_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_MIGRATE_LIVE_LEASE_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_MIGRATE_LIVE_LEASE_SECONDS: %s", v)
		}
		engine.WithMigrateLiveLeaseSeconds(n)
	}

	// Tier A6 / ADR-067: migrating-instance watchdog. Self-heal
	// stuck state='migrating' rows that never committed (the new
	// owner vmmd died mid-handoff, etc.). The watchdog is the
	// only writer that can move a row out of 'migrating' without
	// a peer commit. Same env-override rationale as the A5
	// blocks above — explicit fail-fast on bad input.
	if v := os.Getenv("FAAS_MIGRATING_WATCHDOG_TICK_LIMIT"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_MIGRATING_WATCHDOG_TICK_LIMIT must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_MIGRATING_WATCHDOG_TICK_LIMIT: %s", v)
		}
		engine.WithMigratingWatchdogTickLimit(n)
	}
	if v := os.Getenv("FAAS_MIGRATING_WATCHDOG_INTERVAL_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_MIGRATING_WATCHDOG_INTERVAL_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_MIGRATING_WATCHDOG_INTERVAL_SECONDS: %s", v)
		}
		engine.WithMigratingWatchdogIntervalSeconds(n)
	}

	// Tier A9 / ADR-087: pressure-rebalancer config. Same
	// fail-fast contract as the A4/A5/A6 envs above — a
	// typo in any of the three overrides must not silently
	// fall back to the api.* defaults. The pressure
	// rebalance watcher reads the threshold + cadence at
	// every tick, so an operator tweak is picked up on the
	// next sweep without a schedd restart. The migration
	// policy is closed-set: validators panic on a bad value
	// via WithPressureMigrationPolicy.
	pressureThreshold := api.PressureAtCapacityThresholdPerMin
	pressureReassess := api.PressureReassessmentIntervalSeconds
	pressurePolicy := api.PressureMigrationPolicy
	if v := os.Getenv("FAAS_PRESSURE_THRESHOLD_PER_MIN"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_PRESSURE_THRESHOLD_PER_MIN must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_PRESSURE_THRESHOLD_PER_MIN: %s", v)
		}
		pressureThreshold = n
	}
	if v := os.Getenv("FAAS_PRESSURE_REASSESSMENT_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_PRESSURE_REASSESSMENT_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_PRESSURE_REASSESSMENT_SECONDS: %s", v)
		}
		pressureReassess = n
	}
	if v := os.Getenv("FAAS_PRESSURE_MIGRATION_POLICY"); v != "" {
		pressurePolicy = v
	}
	engine.WithPressureConfig(pressureThreshold, pressureReassess)
	engine.WithPressureMigrationPolicy(pressurePolicy)
	pressureAgg := sched.NewPressureAggregator()
	engine.WithPressureAggregator(pressureAgg)

	// Stale-RUNNING billing-leak self-healer (issue: dead vmmd
	// leaves instances RUNNING in PG → meterd bills for VMs that
	// no longer exist). Same fail-fast contract as the
	// migrating-watchdog envs above: a typo in either override
	// must not silently fall back to the api.* default. The
	// staleness env routes through the engine setter
	// (WithDeadNodeReconcilerStalenessSeconds) because the
	// reconciler reads it at tick time — operator tweaks don't
	// require a schedd restart. The interval env patches cfg
	// directly because the loop builder owns the ticker; the env
	// is the highest-precedence source so it overrides TOML
	// without redeploy.
	if v := os.Getenv("FAAS_DEAD_NODE_RECONCILER_STALENESS_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_DEAD_NODE_RECONCILER_STALENESS_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_DEAD_NODE_RECONCILER_STALENESS_SECONDS: %s", v)
		}
		engine.WithDeadNodeReconcilerStalenessSeconds(n)
	}
	if v := os.Getenv("FAAS_DEAD_NODE_RECONCILER_INTERVAL_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_DEAD_NODE_RECONCILER_INTERVAL_SECONDS must be a positive integer",
				"value", v)
			return fmt.Errorf("FAAS_DEAD_NODE_RECONCILER_INTERVAL_SECONDS: %s", v)
		}
		cfg.DeadNodeReconcilerIntervalSeconds = n
	}

	// ADR-421: periodic ownership recovery is authoritative. Notifications
	// accelerate a batch, but recovery does not depend on their connection.
	// ADR-20261110210000 §4: under control-plane owner authority the control
	// plane's schedd chooses each orphan's destination; no node pulls apps
	// onto itself.
	if owners.recoversCentrally(cfg.Role) {
		reb := sched.NewRebalancer(engine.RebalanceOrphanedAppsCentral, log)
		go func() {
			if err := reb.RunSweep(ctx); err != nil && ctx.Err() == nil {
				log.Warn("schedd: central ownership recovery stopped", "err", err)
			}
		}()
		if deps.subscribeRebalancer != nil {
			go subscribeWithReconnect(ctx, "central rebalancer", log, deps.subscribeRebalancer, pool, reb.Run)
		}
		// Pressured nodes' release requests: the control plane chooses
		// where each app goes.
		go func() {
			tick := time.NewTicker(ownerReleaseInterval)
			defer tick.Stop()
			for {
				if n, err := engine.ProcessOwnerReleaseRequests(ctx); err != nil && ctx.Err() == nil {
					log.Warn("schedd: owner release requests", "err", err)
				} else if n > 0 {
					log.Info("schedd: owner release requests processed", "count", n)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}()
	}
	if cfg.Role == role.RoleControlPlane && store != nil {
		go runOwnerAuthorityMetrics(ctx, ops.Registry(), store, time.Minute, log)
	}
	// A snapshot whose storage object is gone is retired so its app's next
	// wake cold-boots instead of failing a restore first, and the hourly
	// fan-out requeue stops (prod hunt r72). Marking stale is idempotent, so
	// every schedd may run it.
	if store != nil {
		go sched.RunSnapshotOriginMissingSweep(ctx, store, log)
	}
	// ADR-20261118160000: the control plane moves parked, long-idle apps back
	// toward the least owned node, which nothing did after a drain. Every
	// move is a compare-and-set on apps.node_id, so it is safe under either
	// owner authority. On unless an operator turns it off.
	if cfg.Role == role.RoleControlPlane {
		if os.Getenv("FAAS_OWNER_BALANCE") != "off" {
			go engine.NewOwnerBalancer().Run(ctx)
		} else {
			log.Warn("schedd: ownership balance off (FAAS_OWNER_BALANCE=off)")
		}
	}
	if os.Getenv("FAAS_SCHEDD_OBJECT_GC") == "1" {
		// ADR-20261115180000: the control plane deletes shared-store objects
		// compute nodes asked to delete (FAAS_STORAGE_DELETE_MODE=defer),
		// once nothing references them. Only a control plane holds the
		// delete-capable credentials.
		if cfg.Role == role.RoleComputeOnly {
			return fmt.Errorf("schedd: FAAS_SCHEDD_OBJECT_GC runs on the control plane, not a compute node")
		}
		// ADR-20261117190000: granted compute nodes cannot list the store,
		// so the jobs/ and sources/ sweeps run here too.
		go objectgc.NewWorker(store, storageBackend, ops.Registry(), log).WithSweep(store).Run(ctx)
		log.Info("schedd: object GC enabled")
	}
	if ownerNodeID != "" && owners.recoversOntoOwnNode(cfg.Role) {
		reb := sched.NewRebalancer(engine.RebalanceOrphanedApps, log)
		go func() {
			if err := reb.RunSweep(ctx); err != nil && ctx.Err() == nil {
				log.Warn("schedd: ownership recovery stopped", "err", err)
			}
		}()
		if deps.subscribeRebalancer != nil {
			go subscribeWithReconnect(ctx, "rebalancer", log, deps.subscribeRebalancer, pool, reb.Run)
		}
	}

	// Tier A9 / ADR-087: pressure-rebalancer watcher. Polls
	// the in-process aggregator (incremented at every
	// WakeResult{AtCapacity:true} return) on a fixed cadence
	// and dispatches Engine.RebalancePressuredApps for each
	// pressured app. The beforeSweepHook bumps the per-app
	// sweep counter so the policy gate (migrate_after_2)
	// reads the current sweep count when the handle is
	// invoked. Spawned only when ownerNodeID is set — the
	// legacy single-box posture has no peer to migrate to.
	// ADR-20261110210000 §4: under control-plane owner authority the node
	// asks the control plane to move the app instead of moving it.
	if ownerNodeID != "" {
		relieve := engine.RebalancePressuredApps
		if !owners.recoversOntoOwnNode(cfg.Role) {
			relieve = engine.RequestPressureRelease
		}
		prReb := sched.NewPressureRebalancer(
			pressureAgg,
			pressureThreshold,
			time.Duration(pressureReassess)*time.Second,
			func(appID string) { engine.IncrementPressureSweepCounter(appID) },
			func(ctx context.Context, appID string) error {
				return relieve(ctx, appID)
			},
			log,
		)
		go func() {
			if err := prReb.Run(ctx); err != nil &&
				!errors.Is(err, context.Canceled) {
				log.Warn("sched: pressure rebalancer: run returned", "err", err)
			}
		}()
		// Cold-start sweep — catches apps that breached the
		// threshold while schedd was down. The aggregator
		// is in-process and survives restarts only if the
		// schedd hadn't restarted; in practice the sweep
		// is best-effort.
		go func() {
			if n := prReb.RunColdStartSweep(ctx); n > 0 {
				log.Info("sched: pressure rebalancer: cold-start sweep done",
					"apps_swept", n)
			}
		}()
	}

	// Unplaced sweep: pg_notify is fire-and-forget, so an app whose
	// kind="created" never reached a claiming schedd (schedd down, or
	// an apid path that returned before notifying) keeps
	// apps.node_id NULL and every gateway wake for it fails. Sweep
	// ListUnplacedApps at boot and then about once a minute (jittered)
	// so such an app is placed without a schedd restart (prod
	// 2026-11-25, project 8624ac80). The subscriber stays the live
	// path; kind=updated is deliberately not a claim trigger.
	if owners.claimsOwners(cfg.Role) {
		go engine.RunUnplacedSweep(ctx, sched.UnplacedSweepInterval)
	}

	// PR #114 / ADR-025 axis 3: per-node liveness sweep. Every
	// `HeartbeatInterval` (default 30s) the heartbeat goroutine
	// probes active nodes through a bounded worker pool. Each probe still uses a
	// fresh *VMMClient via deps.dialVMM, but slow/dead nodes cannot serialize the
	// fleet sweep. On success we stamp last_heartbeat_at; on failure we flip
	// active=false so placement skips the dead node. Production cadence is
	// overridable via FAAS_HEARTBEAT_INTERVAL; tests inject a sub-second
	// interval through runDeps.heartbeatInterval.
	hb := sched.NewHeartbeat(store, sched.HeartbeatDialerFunc(deps.dialVMM), vmmTLS, log).
		WithOwnerNodeID(ownerNodeID).
		WithRestartNotices(engine.RestartNotices()).
		WithStalePeerObserver(ownerNodeID != "").
		WithStoreOutageAtStartup(storeOutageAtStartup).
		WithNodeRegistry(nodeRegistry).
		WithEvents(eventsPlatform).
		WithOpsMetrics(ops).
		WithReachableHook(engine.DestroyLostVMs)
	if leaseGuard != nil {
		hb.WithTakeoverGuard(leaseGuard)
	}
	hb.Interval = cfg.HeartbeatInterval
	hb.Staleness = cfg.HeartbeatStaleness
	// FAAS_HEARTBEAT_FAILURE_THRESHOLD overrides how many consecutive failed
	// pings fail a node over (default sched.DefaultHeartbeatFailureThreshold;
	// ADR-191 amendment 2026-10-12). Tests that pin failover latency set 1.
	if v := os.Getenv("FAAS_HEARTBEAT_FAILURE_THRESHOLD"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			log.Error("FAAS_HEARTBEAT_FAILURE_THRESHOLD must be a positive integer", "value", v)
			return fmt.Errorf("FAAS_HEARTBEAT_FAILURE_THRESHOLD: %s", v)
		}
		hb.FailureThreshold = n
	}
	if deps.heartbeatInterval > 0 {
		// Tests inject a sub-second cadence via runDeps to exercise
		// the wiring without waiting 30s for production cadence.
		hb.Interval = deps.heartbeatInterval
	}
	// PR-A observability slice (issue #170): per-{app,node} instance
	// stats poller. Builds a Reader (the canonical seam for per-instance
	// policy consumers; #169 scale-up reads from it), wires the Poller with the
	// same deps.dialVMM the heartbeat uses (so dial churn is bounded
	// by the dialer — same pattern PR #120 established), and
	// attaches it via WithInstanceStats. The same Reader is passed to
	// the reactive scale-up trigger below; its cumulative activity
	// counter is the provider-independent RPS fallback when the
	// optional gateway metrics endpoint is unavailable.
	reader := instancestats.NewReader()
	residencyReader.Store(reader)
	statsPoller := instancestats.NewPoller(
		store,
		instancestats.DialerFunc(deps.dialVMM),
		vmmTLS,
		reader,
		ops,
		log,
	).WithTelemetry(engine.NodeTelemetryCache()).
		WithNodeRegistry(nodeRegistry).
		WithOwnerNodeID(ownerNodeID).
		WithStatsRouter(vmmRouter).
		WithDiskPressureHandler(func(ctx context.Context, row instancestats.InstanceStat, _ fcvm.DiskPressure) error {
			return engine.RecycleForDiskPressure(ctx, row.InstanceID, row.DiskUsedBytes, row.DiskCapacityBytes)
		}).
		WithEgressAbuseHandler(func(ctx context.Context, row instancestats.InstanceStat, reason sched.EgressAbuseReason, observed, limit int64) error {
			return engine.RecycleForEgressAbuse(ctx, row.InstanceID, reason, observed, limit)
		}).
		WithSandboxEgressAbuseHandler(func(ctx context.Context, row instancestats.InstanceStat, reason sched.EgressAbuseReason, observed, limit int64) error {
			return engine.StopSandboxForEgressAbuse(ctx, agentstore.New(pool), row.InstanceID, reason, observed, limit)
		}).
		// ADR-20261214155209 amendment 5: a sandbox VM's transmitted bytes
		// count as its account's egress; apid meters what is recorded here.
		WithSandboxEgressUsageHandler(func(ctx context.Context, u instancestats.SandboxEgressUsage) error {
			_, err := agentstore.New(pool).RecordSandboxEgress(ctx, agentstore.SandboxEgressReading{SandboxID: u.SandboxID, NodeID: u.NodeID,
				TxBytes: u.TxBytes, InternalTxBytes: u.InternalTxBytes, ObservedAt: u.ObservedAt})
			return err
		})
	// ADR-20261112120603: config load already validated the mode.
	if mode, _ := sched.ParseCPUAbuseMode(cfg.CPUAbuseMode); mode != sched.CPUAbuseOff && mode != "" {
		statsPoller.WithCPUAbuseHandler(cpuAbuseSignals{engine: engine, mode: mode})
		log.Info("sustained CPU abuse detection enabled (ADR-20261112120603)", "mode", mode)
	}
	if os.Getenv("FAAS_PROFILING_ON_DEMAND") == "1" {
		statsPoller.WithCPUSaturationHandler(cpuSaturationCaptures{engine: engine, log: log})
		log.Info("automatic CPU captures on CPU saturation enabled (ADR-1155)")
	}
	if cfg.MeasuredAdmission {
		// ADR 20261101091815: this scheduler measures its own node; a peer
		// node is admitted by the report its own scheduler publishes.
		engine.Ledger().EnableMeasuredAdmission(func(nodeID string) (int, time.Time, bool) {
			now := time.Now()
			if mb, asOf, ok := reader.MeasuredMB(nodeID, now); ok {
				return mb, asOf, true
			}
			if report, ok := engine.PeerNodeMemory(nodeID, now); ok {
				return report.MeasuredMB, report.MeasuredAt, true
			}
			return 0, time.Time{}, false
		})
		log.Info("measured admission enabled (ADR-909)",
			"max_overcommit_percent", api.MeasuredAdmissionMaxOvercommitPercent)
		if ownerNodeID != "" {
			engine.EnableNodeMemoryReports(reader.MemoryReport)
			// ADR-20261205174347 §4 amendment 1: with sandbox measured
			// charge, peers admitting sessions here need each VM's charge.
			if strings.TrimSpace(os.Getenv("FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE")) == "1" {
				engine.EnableNodeVMChargeReports(reader.VMCharge)
			}
			go func() {
				if err := engine.RunNodeMemoryReports(ctx); err != nil && !errors.Is(err, context.Canceled) {
					log.Warn("node memory reports exited", "err", err)
				}
			}()
			log.Info("node memory reports enabled (ADR 20261101091815)",
				"report_seconds", api.NodeMemoryReportSeconds, "peer_max_age_seconds", api.NodeMemoryPeerMaxAgeSeconds)
		}
		// ADR-20261027090015 §3: agent run VMs are charged their measured
		// memory or their version's peak, which measured admission needs.
		if strings.TrimSpace(os.Getenv("FAAS_SCHEDD_AGENT_MEASURED_CHARGE")) == "1" {
			engine.Ledger().EnableAgentMeasuredCharge(func(nodeID string) (map[string]float64, time.Time, bool) {
				return reader.VMMemory(nodeID, time.Now())
			})
			log.Info("agent measured charge enabled (ADR-20261027090015)",
				"charge_floor_mb", api.AgentChargeFloorMB, "reservation_floor_mb", api.AgentReservationFloorMB)
		}
		// ADR-20261205174347 §4: sandbox sessions are charged their guest
		// memory, without the host page cache memory.current counts. vmmd
		// streams to its own scheduler only, so a peer node's charges come
		// from the report its scheduler publishes (amendment 1). Without a
		// fresh one the local reading has none of the node's VMs, and its
		// sessions are charged ram_mb + 8 once their start grace ends.
		if strings.TrimSpace(os.Getenv("FAAS_SCHEDD_SANDBOX_MEASURED_CHARGE")) == "1" {
			engine.Ledger().EnableSandboxMeasuredCharge(func(nodeID string) (map[string]float64, time.Time, bool) {
				now := time.Now()
				if mb, asOf, ok := engine.PeerVMCharge(nodeID, now); ok {
					return mb, asOf, true
				}
				return reader.VMCharge(nodeID, now)
			})
			log.Info("sandbox measured charge enabled (ADR-20261205174347)",
				"charge_floor_mb", api.SandboxChargeFloorMB, "start_charge_mb", api.SandboxStartChargeMB,
				"reservation_floor_mb", api.SandboxReservationFloorMB, "thaw_headroom_pct", api.SandboxThawHeadroomPercent)
		}
	}
	if cfg.QuietPauseLedger {
		ledger := instancestats.NewPauseLedger(store,
			time.Duration(api.QuietPauseLedgerFlushSeconds)*time.Second, log,
			instancestats.NewPauseLedgerMetrics(ops.Registry()))
		statsPoller.WithPauseLedger(ledger)
		log.Info("quiet pause ledger enabled (ADR-20261023171905)",
			"flush_seconds", api.QuietPauseLedgerFlushSeconds)
	}
	if !ladderSwitches.idleOutWired {
		if ladderSwitches.idleOut.Load() {
			log.Warn("idle_ladder_idle_out ignored: it needs quiet_pause_ledger (ADR-20261107122928)")
		}
	} else {
		// The reaper holds an account's paused instances only where meterd
		// leaves their paused seconds unbilled: the same flag decision. The
		// switch itself is hot (runtime config idle_ladder_idle_out_enabled,
		// amendment 6).
		engine.WithIdleLadderIdleOut(func(subject platformflags.Subject) bool {
			return ladderSwitches.idleOut.Load() && capabilityFlags.Enabled(platformflags.QuietPauseUnbilled, subject)
		})
		log.Info("idle ladder idle-out wired (ADR-20261107122928)",
			"enabled", ladderSwitches.idleOut.Load(),
			"snapshot_after_seconds", api.IdleLadderSnapshotAfterSeconds)
	}
	if cfg.ReadinessProbeAppHost {
		engine.EnableReadinessProbeAppHost(cfg.GetAppsDomain(os.Getenv))
		log.Info("schedd: readiness probes send the app's public host (ADR-20261119140000)")
	}
	if cfg.FrozenTier {
		engine.EnableFrozenTier()
		if cfg.FrozenTierApps {
			engine.EnableFrozenTierApps()
		}
		if cfg.FrozenTierWorkers {
			engine.EnableFrozenTierWorkers()
		}
		if cfg.FrozenTierEarlyFreezeAfterS > 0 {
			engine.EnableEarlyFreeze(time.Duration(cfg.FrozenTierEarlyFreezeAfterS) * time.Second)
		}
		if cfg.FrozenProactiveCompress {
			engine.EnableFrozenProactiveCompress()
			log.Info("proactive frozen compression enabled (ADR 20261031143521)",
				"high_water_percent", api.FrozenCompressHighWaterPercent,
				"low_water_percent", api.FrozenCompressLowWaterPercent,
				"min_age_seconds", api.FrozenCompressMinAgeSeconds,
				"per_node_per_tick", api.FrozenCompressPerNodePerTick)
		}
		log.Info("frozen tier enabled (ADR-1151)", "apps", cfg.FrozenTierApps, "workers", cfg.FrozenTierWorkers,
			"early_freeze_after_s", cfg.FrozenTierEarlyFreezeAfterS,
			"frozen_ttl_seconds", api.FrozenTTLSeconds, "frozen_max_per_node", api.FrozenMaxPerNode)
	}
	if cfg.FrozenFastPath {
		engine.EnableFrozenFastPath()
		log.Info("frozen fast path enabled (ADR-1740)")
	}
	if cfg.OwnerCache {
		if err := startOwnerCache(ctx, pool, engine, log); err != nil {
			return err
		}
		log.Info("owner cache enabled (ADR-1741)")
	}
	if cfg.AsyncWakeFinalize {
		engine.WithAsyncWakeFinalize()
		log.Info("async wake finalize enabled (ADR-20261105090246)")
	}
	// The local Reader above deliberately contains only instances physically
	// resident on this node: scheddgrpc.ListInstanceStats and meterd rely on
	// that non-overlapping partition. Scaling policy has a different ownership
	// boundary. An app-owning schedd must see its instances even when placement
	// put them on peer nodes, otherwise remote CPU/inflight/request signals are
	// silently absent. Build a separate owner-scoped reader over VMMRouter's
	// cached per-node clients; single-box installs keep the local reader.
	autoscaleReader := reader
	if ownerNodeID != "" {
		autoscaleReader = instancestats.NewReader()
		fleetInterval := cfg.ScaleUpInterval
		if fleetInterval <= 0 {
			fleetInterval = time.Duration(api.ScaleUpDecisionIntervalSeconds) * time.Second
		}
		fleetStatsPoller := instancestats.NewPoller(
			store, nil, vmmTLS, autoscaleReader, nil, log,
		).WithNodeRegistry(nodeRegistry).
			WithFleetStats(vmmRouter, ownerNodeID)
		fleetStatsPoller.Interval = fleetInterval
		go func() {
			if err := fleetStatsPoller.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Warn("owner fleet instance stats exited", "err", err)
			}
		}()
		log.Info("owner fleet instance stats enabled",
			"owner_node_id", ownerNodeID,
			"interval", fleetInterval)
	}
	// ADR-1151 quiet pause admission discounts this schedd's bookings that
	// vmmd reports quiet-paused: on its own node from the local reader, on
	// peer nodes from the owner fleet reader above.
	if cfg.QuietPauseAdmission {
		quietPaused := instancestats.QuietPausedAcross(reader, autoscaleReader, ownerNodeID)
		engine.Ledger().EnableQuietPauseAdmission(func(nodeID string) (map[string]struct{}, time.Time, bool) {
			return quietPaused(nodeID, time.Now())
		})
		log.Info("quiet pause admission enabled (ADR-1151)",
			"max_overcommit_percent", api.QuietPauseMaxVCPUOvercommitPercent,
			"peer_nodes", ownerNodeID != "")
		// ADR-20261107122928: instances vmmd holds at the idle ladder's
		// freeze level leave measured admission's cap on reservations, and
		// the durable guard applies the same discount. Only a vmmd with
		// idle_ladder on reports the level.
		ladderFrozen := instancestats.IdleLadderFrozenAcross(reader, autoscaleReader, ownerNodeID)
		engine.Ledger().EnableIdleLadderAdmission(func(nodeID string) (map[string]struct{}, time.Time, bool) {
			return ladderFrozen(nodeID, time.Now())
		})
	}
	// ADR 20261029151111 measured CPU admission reads instances' measured
	// CPU the same way: own node locally, peer nodes from the fleet reader.
	if cfg.MeasuredCPUAdmission {
		measuredCPU := instancestats.MeasuredCPUAcross(reader, autoscaleReader, ownerNodeID)
		engine.Ledger().EnableMeasuredCPUAdmission(func(nodeID string) (map[string]int, time.Time, bool) {
			return measuredCPU(nodeID, time.Now())
		})
		log.Info("measured CPU admission enabled (ADR 20261029151111)",
			"min_charge_percent", api.MeasuredCPUMinChargePercent,
			"max_overcommit_percent", api.MeasuredCPUMaxOvercommitPercent,
			"peer_nodes", ownerNodeID != "")
	}
	// ADR 20261030100950: the CPU pressure backstop reads the local reader
	// only. Each node's own schedd decides for it; peers honour its hold.
	if cfg.CPUPressureBackstop {
		engine.EnableCPUPressureBackstop(reader.NodeCPUPressure)
		log.Info("CPU pressure backstop enabled (ADR 20261030100950)",
			"stall_percent", api.NodeCPUPressureStallPercent,
			"busy_percent", api.NodeCPUPressureBusyPercent,
			"hold_seconds", api.NodeCPUPressureHoldSeconds)
	}
	// Register the gRPC server with the Reader wired so the
	// ListInstanceStats RPC (issue #279 / PR-B) can serve the
	// per-instance CPU-µs snapshot to meterd. The reader is
	// populated by the persistent capacity stream and projected locally at the
	// poller's 200 ms cadence; a meterd call before the first stream frame
	// returns an empty list.
	grpcHandler := scheddgrpc.NewWithStats(engine, reader, ops, log).
		WithOwner(scheddgrpc.OwnerNodeID(ownerNodeID), store).
		WithAppOwnership(engine.OwnsApp).
		WithForeignReportRelay(engine)
	// ADR-20261027090010 §1: agent runs stay off unless this schedd opts in.
	agentRunner, err := agentRunnerFromEnv(engine, vmmRouter, agentstore.New(pool), ops.Registry(), os.Getenv)
	if err != nil {
		return err
	}
	if agentRunner != nil {
		grpcHandler.WithAgentRunner(agentRunner)
		log.Info("agent runs enabled", "nodes", os.Getenv("FAAS_SCHEDD_AGENT_RUN_NODES"))
		// ADR-20261027090013: sandbox sessions need their own switch too.
		if agentRunner.SandboxesEnabled() {
			grpcHandler.WithSandboxRunner(agentRunner)
			log.Info("sandbox sessions enabled")
			// ADR-20261027090013 §12: a deleted template's warm snapshots go.
			go agentRunner.RunSandboxTemplateSnapshotSweep(ctx)
			// The warm snapshots an earlier process recorded, then
			// ADR-20261128180407 amendment 2 §5: the operator's warm shapes.
			go agentRunner.RunSandboxPrewarm(ctx)
		}
	}
	// An empty NodeName is the single-box, Unix-socket posture. Passing a
	// typed nil *PGNodeVerifier as the resolver still creates a non-nil
	// interface and would require mTLS peer identity on that Unix socket.
	if nodeVerifier != nil {
		grpcHandler.WithPeerNodeResolver(nodeVerifier)
	}
	// Database nodes (ADR-1027) present node-identity vmmd leaves that are
	// not compute_nodes rows; without a fleet registry (single box) the
	// CA alone authenticates vmmd, as on the compute path.
	loadDatabaseVMMTLS := func(v wire.NodeVerifier) (*tls.Config, error) {
		if nodeVerifier == nil {
			v = nil
		}
		return cfg.LoadVMMTLSWithPrefixAndVerifierAndReload(v, nil)
	}
	databases, stopDatabases, err := enableDatabaseScheduler(ctx, cfg.DatabaseScheduler, pool, loadDatabaseVMMTLS, grpcHandler, ops, log)
	if err != nil {
		return err
	}
	defer stopDatabases()
	grpcHandler.Register(gsrv)

	// Serve goroutine — must run AFTER Register or grpc fatals.
	serveErr := make(chan error, 1)
	go func() {
		log.Info("grpc listening", "addr", listenTarget, "service", scheddpb.Schedd_ServiceDesc.ServiceName)
		// Flip the gRPC bound signal immediately before
		// gsrv.Serve so /readyz reflects "the gRPC server is
		// actually running" — not merely "the unix socket is
		// bound" (PR #1091 review Finding 5).
		scheddBound.MarkBound()
		serveErr <- gsrv.Serve(lis)
	}()

	// Issue #169 / #172: per-app reactive scale-up trigger.
	// Reads apps.autoscale_target_* + Ledger.Concurrency every
	// cfg.ScaleUpInterval (default 1s); admits another instance
	// when measured per-instance RPS or CPU exceeds the target
	// and headroom is available. The trigger is nil-safe on every
	// dep; an empty GatewayMetricsURL disables only the optional
	// gateway scrape. The VMMD activity-counter signal from the
	// instancestats.Reader remains available for split-box and
	// bare-metal deployments. The engine adapter converts
	// sched.WakeResult → scaleup.AdmitResult (a small subset —
	// the trigger only inspects AtCapacity).
	//
	// Issue #557 / ADR-071: lift the auditor to a local so the
	// floor trigger can share the same actor="schedd" instance
	// and emit `floor.wake` audit rows on every proactive admit.
	schedulerAuditor := audit.New(store, log, ops, "schedd")
	hostAgePath := cfg.HostAgeIdentityPath
	if hostAgePath == "" {
		hostAgePath = secretbox.DefaultHostKeyPath
	}
	hostAgeIdentities := executionHostAgeIdentities
	var hostAgeErr error
	if hostAgeIdentities == nil {
		hostAgeIdentities, hostAgeErr = loadHostAgeIdentities(hostAgePath)
	}
	if hostAgeErr != nil {
		log.Warn("trigger credentials: host age identities unavailable", "path", hostAgePath, "err", hostAgeErr)
	}
	// Trigger configs join the delivery domain (ADR 20261022111812): apid
	// seals their credentials to it and the fleet key, and merges an update
	// without opening the stored config.
	deliveryReaders := domainReaders(deliveryIdentities, hostAgeIdentities)
	if err := startCommitRelay(ctx, store, deliveryReaders, log, ops.Registry(), capabilities.Enabled); err != nil {
		return err
	}
	// ADR-098: app-delete handler. Built here (not via the
	// runDeps.subscribeAppDelete seam — that seam's now a stub
	// retained only for the main_coverage_smoke_test defaultDeps
	// assertion) and dispatched from loop.Run's existing LISTEN
	// so we don't add a 7th long-term pool subscriber on top of
	// pool.MaxConns=16 (which leaves the async-invoke drain's
	// BeginTx into starvation under e2e query bursts).
	appDeleteSub := sched.NewAppDeleteSubscriber(engine, log)
	// ADR-190: the loop beats this registry on every iteration; the
	// systemd watchdog (started next to NotifyReadyWhen below) stops
	// pinging when the beat is older than sched.MainLoopBudget.
	liveness := wire.NewLiveness()
	// One app snapshot for every poller that lists apps each second: the
	// scale-up, targets and floor triggers, the reaper and the scaling-policy
	// observer. It rereads the rows only when their version changed.
	appSnapshot := sched.NewAppSnapshot(store)
	// PR scale-out readiness #3: read-only snap/ vs DB drift sweep, hourly
	// (api.DefaultDiskDriftInterval). Diagnostic only — never writes, never
	// follows symlinks, never repairs; ops alert on
	// rate(snapshot_disk_drift_total[5m]). ADR-054 §3: it enumerates snap/
	// through the storage backend (a remote backend degrades to a presence
	// check); ADR 20261022184951 amendment 1 adds vmmd's native runtime
	// snapshots. A granted node cannot list the shared store, and with a
	// shared store the sweep is fleet-wide: the control plane's schedd
	// runs it (ADR-20261117190000). A granted node holds no native runtime
	// snapshots either: execution dispatch, which writes them, stays off
	// on granted nodes (docs/runbooks/storage-grants.md).
	var diskDrift *sched.DiskDrift
	if !storageGranted {
		diskDrift = sched.NewDiskDrift(store, log).WithMetrics(ops).
			WithStorage(storageBackend).
			WithNativeRuntimeSnapshots(nativeRuntimeSnapshotLister(log))
	}
	loop := sched.NewLoop(pool, engine, log)
	if databases != nil {
		loop.WithDatabaseMover(databaseMover{sched: databases}).WithDatabaseRestarter(databaseMover{sched: databases}).
			WithDatabaseSwitcher(databaseMover{sched: databases})
	}
	loop = loop.
		WithAppSnapshot(appSnapshot).
		WithEventRecipientClaims(eventRecipientClaimsEnabled(os.Getenv("FAAS_EVENT_RECIPIENT_CLAIMS_ENABLED"))).
		WithLiveness(liveness).
		WithAppDeleteSubscriber(appDeleteSub).
		WithPrivateNetworkAttachmentSubscriber(privateNetworkSubscriber).
		WithPrivateNetworkPolicySubscriber(privateNetworkPolicySubscriber).
		WithPrivateNetworkPeeringSubscriber(privateNetworkPeeringSubscriber).
		WithPrivateNetworkFabricDeletionSubscriber(privateNetworkFabricDeletionSubscriber).
		WithTriggerSecretIdentities(deliveryReaders).
		WithTriggerConfigOpener(triggerConfigOpenerFor(grantRPC, deliveryViaSecretd)).
		// Broker triggers take at most their plan's
		// TriggerRecordsPerSecondPerApp; records over it stay on the
		// broker for a later poll (ADR-20261101093015).
		WithTriggerRecordRateLimiter(sched.NewTriggerRecordRateLimiter()).
		WithJobsDispatched(jobsDispatched).
		WithFlowCounter(sched.NewNodeAwareFlowCounter(engine.NodeTelemetryCache(), flowcount.NewReader(wire.ExecRunner{}))).
		// ADR-20261107122928 amendment 10: hot, follows runtime config.
		WithInboundFlowsOnly(ladderSwitches.inboundOnly.Load).
		WithWatchdog(sched.NewWatchdog(store, engine, log)).
		// §17 / issue #2415 retention sweep — DELETEs STOPPED/FAILED rows
		// from terminal_at and obsolete PARKED history from parked_at after
		// cfg.RetentionDuration (default api.DefaultInstanceRetention).
		WithRetention(sched.NewRetention(store, log).WithRetention(time.Duration(cfg.RetentionDuration))).
		// Failed Events projection retention shares the hourly retention ticker;
		// source rows and append-only audit events remain untouched.
		WithDeadLetterRetention(sched.NewDeadLetterRetention(store, log).
			WithRetention(time.Duration(cfg.DeadLetterRetentionDuration)).
			WithOpsMetrics(ops)).
		// ADR-134 PR-B / EPIC #1278: expire async invocations and route
		// deadline-breached rows through their configured failure destination.
		WithInvocationsRetention(sched.NewInvocationsRetention(store, log).
			WithOperationTelemetry(sched.NewOperationTelemetry(ops.Registry(), ops.MetricPrefix(), operationTelemetryStore(store)))).
		// Terminal trigger_records past their explicit retention or the
		// default ages in pkg/api (TriggerRecordRetention and
		// TriggerDeadLetterRetention). Off until
		// FAAS_TRIGGER_LEDGER_RETENTION_ENABLED=1; nil opts out.
		WithTriggersRetention(triggersRetention(store, log, os.Getenv("FAAS_TRIGGER_LEDGER_RETENTION_ENABLED"))).
		WithHeartbeat(hb).
		WithInstanceStats(statsPoller).
		WithInstanceActivity(autoscaleReader).
		WithIdleLadderIdleOutMetrics(sched.NewIdleLadderIdleOutMetrics(ops.Registry())).
		// Issue #171: shared Prometheus registry (same instance the
		// engine got) — needed by the aggressive-reaper scale-down
		// counter (ObserveScaleDown) and the audit-row emission.
		WithOpsMetrics(ops).
		// nil on a granted compute node (see diskDrift above).
		WithDiskDrift(diskDrift).
		// Audit seam (lifted from cmd/apid/audit.go into pkg/audit
		// for cross-daemon reuse). schedd uses actor="schedd" so the
		// cron-fire path can emit a `cron.fired` events row after
		// MarkCronFired. Best-effort failure semantics from
		// pkg/audit/audit.go — never rolls back the fire.
		//
		// Issue #557 / ADR-071: the same schedulerAuditor instance
		// is also wired into the floor trigger so floor.wake events
		// share the actor="schedd" attribution.
		WithAudit(schedulerAuditor).
		// Issue #171: aggressive reaper toggle + per-tick park cap.
		// cfg.ReaperAggressive defaults ON; FAAS_REAPER_AGGRESSIVE=false
		// disables in-place. cfg.ReaperAggressiveParkCap=0 → default
		// (sched.MaxParksPerTickPerApp = 8).
		WithReaperAggressive(cfg.ReaperAggressive).
		WithReaperParkCap(cfg.ReaperAggressiveParkCap).
		// Issue #554 / ADR-078: same LivenessWindow pointer as
		// Engine.WithLivenessWindow above (constructed earlier in
		// main). The loop doesn't tick the window — the Engine
		// calls RecordRestart synchronously inside
		// DestroyForLivenessFailure — but cmd/schedd wiring both
		// surfaces the integration point in one place.
		WithLivenessWindow(livenessWindow)

	// Issue #757 / ADR-118 (PR #993 review MED-3): attach the
	// broker-egress shaper to the dispatch loop. Env vars:
	//
	//	FAAS_BROKER_EGRESS_MBIT   positive int; 0/unset → noop
	//	FAAS_BROKER_EGRESS_IFNAME  default "faas-brokerq"
	//
	// Pre-MED-3 the BrokerEgressConfig seam existed in
	// pkg/sched/broker_egress.go and WithBrokerAccountor was on
	// the WireChain, but cmd/schedd never parsed the env vars,
	// so every dispatch tick silently fell through to the noop
	// accountor and the broker egress was effectively unbounded
	// in prod. A parse error fails boot loudly so a typo can't
	// silently disable the shaper.
	// ADR 20261104143005: the stats tick runs on the loop; its recycles and
	// capture requests run on the loop's work pool instead.
	statsPoller.WithEnforcementDispatch(loop.EnforcementDispatch)
	if beCfg, ok, err := brokerEgressConfigFromEnv(); err != nil {
		log.Error("broker egress config: invalid env", "err", err)
		os.Exit(1)
	} else if ok {
		loop = loop.WithBrokerAccountor(sched.NewBrokerAccountor(beCfg))
		log.Info("broker egress shaper attached",
			"mbit", beCfg.EgressMbit,
			"ifname", beCfg.InterfaceName)
	}

	// ADR-067: Tier A6 migrating-instance watchdog — self-heals
	// rows stuck in state='migrating' after a new-owner vmmd dies
	// mid-handoff. 1 s tick (api.MigratingWatchdogIntervalSeconds);
	// per-tick cap = cfg.MigratingWatchdogTickLimit (default
	// api.MigratingWatchdogTickLimit = 50). Active owners are
	// reinvited (state→running); dead owners are parked
	// (state→parked, node_id→migrated_from_node_id).
	//
	// cfg.*=0 means "use the api.* default" — cmd/schedd fills
	// them in here so an unset TOML and an unset env var both
	// resolve to the spec defaults (mirrors the existing
	// ReaperAggressive / ReaperAggressiveParkCap zero-handling).
	mwdInterval := cfg.MigratingWatchdogIntervalSeconds
	if mwdInterval <= 0 {
		mwdInterval = api.MigratingWatchdogIntervalSeconds
	}
	mwdTickLimit := cfg.MigratingWatchdogTickLimit
	if mwdTickLimit <= 0 {
		mwdTickLimit = api.MigratingWatchdogTickLimit
	}
	engine.WithMigratingWatchdogTickLimit(mwdTickLimit)
	loop.WithMigratingWatchdog(sched.NewMigratingWatchdog(
		engine.ReconcileExpiredMigrations,
		time.Duration(mwdInterval)*time.Second,
		log))

	// Stale-RUNNING billing-leak self-healer. Closes the gap
	// between heartbeat (which flips compute_nodes.active=false)
	// and meterd's sampler (which keeps billing on CountsForRAM
	// regardless of node liveness). Cadence mirrors the
	// migrating-watchdog pattern: zero cfg → api.* default. The
	// handle is the engine method directly so the reconciler
	// shares the same store / ledger / logger as the rest of the
	// loop — there is no per-call indirection that could go stale.
	dnrInterval := cfg.DeadNodeReconcilerIntervalSeconds
	if dnrInterval <= 0 {
		dnrInterval = api.DeadNodeReconcilerIntervalSeconds
	}
	loop.WithDeadNodeReconciler(sched.NewDeadNodeReconciler(
		engine.ReconcileDeadNodeInstances,
		time.Duration(dnrInterval)*time.Second,
		log))
	// ADR-191: the divergence sweep's sibling. The dead-node reconciler
	// above repairs rows on nodes that went silent; this one repairs
	// rows on nodes that are reporting but did not mention the VM. It
	// reads the same instance-stats reader the autoscaler consumes, so
	// a schedd without that reader wired simply never ticks.
	//
	// Ships report-only: FAAS_SCHEDD_RECONCILE_ENFORCE must be "1"
	// before any row is written.
	divergence := sched.NewInstanceDivergenceReconciler(engine, autoscaleReader, log)
	loop.WithInstanceDivergence(sched.NewDeadNodeReconciler(
		divergence.Reconcile,
		time.Duration(api.InstanceDivergenceIntervalSeconds)*time.Second,
		log))
	log.Info("schedd: instance divergence sweep wired",
		"interval_s", api.InstanceDivergenceIntervalSeconds,
		"enforce", sched.DivergenceEnforceEnabled())
	// vmmd restart adoption ADR §3: after a vmmd restart, fail the rows
	// whose guests the new vmmd did not adopt. A node whose vmmd does not
	// adopt never claims an epoch, so this stays idle there.
	adoptionReports := sched.NewAdoptionReportReconciler(engine, log)
	loop.WithAdoptionReports(sched.NewDeadNodeReconciler(
		adoptionReports.Reconcile,
		time.Duration(api.AdoptionReportIntervalSeconds)*time.Second,
		log))
	// Issue #171: share a single HTTPPromScraper between the gateway
	// scrape path for the RPS scale-up trigger and the aggressive-
	// reaper signal mirror.
	// The concurrent_requests and CPU triggers do not depend on the
	// optional gateway metrics endpoint, so an empty metrics URL must
	// not disable those workers.
	var scraper scaleup.PromScraper
	if cfg.GatewayMetricsURL != "" {
		scraper = scaleup.NewHTTPPromScraper(cfg.GatewayMetricsURL)
	}
	trigger := scaleup.New(
		// PR-C (issue #462): thread the *instancestats.Reader
		// into the scale-up trigger so InstatsReader.MaxCPU
		// is callable. The reader was nil before PR-B / PR-C;
		// PR-B added the accessor; PR-C wires the dependency
		// so the trigger can consult live CPU values alongside
		// the RPS scrape. MaxInflightForApp is exposed by the
		// same interface but the scaleup trigger itself does
		// not read it (the concurrent_requests axis lives in
		// pkg/sched/targets — see loop.WithTargets below).
		appSnapshot, autoscaleReader, scraper,
		schedScaleUpEngine{engine: engine},
		engine.Ledger(),
		scaleup.Options{
			Logger:   log,
			Metrics:  ops,
			Events:   store,
			Interval: cfg.ScaleUpInterval,
		},
	)
	trigger.WithOwnerNodeID(ownerNodeID)
	trigger.WithAppOwnership(engine.OwnsApp)
	loop.WithScaleUp(trigger)
	// The target trigger consumes the optional instance-stats reader for
	// concurrent_requests, and the store queue reader for queue_depth.
	// Construct it unconditionally: worker-only deployments may not have
	// instance stats enabled, but queue-depth autoscaling must still run.
	// Tick treats a missing reader as no-signal for that metric.
	targetsTrigger := targets.New(
		appSnapshot, autoscaleReader,
		schedTargetsEngine{engine: engine},
		schedTargetsLedger{ledger: engine.Ledger()},
		targets.Options{
			Logger:                  log,
			Metrics:                 ops,
			Interval:                cfg.ScaleUpInterval,
			QueueStatsReader:        store,
			QueueBindingStatsReader: store,
			// ADR-202: the store IS the custom-metric reader — pushes
			// land in app_custom_metrics via apid, and the trigger reads
			// them back. Without this a declared `custom` target
			// validates and never scales.
			CustomMetricReader: store,
		},
	)
	targetsTrigger.WithOwnerNodeID(ownerNodeID)
	targetsTrigger.WithAppOwnership(engine.OwnsApp)
	loop.WithTargets(targetsTrigger)
	log.Info("reactive target trigger enabled",
		"interval", cfg.ScaleUpInterval,
		"owner_node_id", ownerNodeID,
		"concurrent_requests_reader", autoscaleReader != nil,
		"queue_depth_reader", true)
	// Issue #557 / ADR-071: proactive min-instances floor
	// reconciler. Walks every app the schedd owns each tick and
	// admits instances up to the effective floor (max of legacy
	// column + ScalingPolicy jsonb). Distinct from the scale-up
	// and targets triggers — those are reactive (RPS / CPU /
	// inflight signal); the floor trigger is proactive, the
	// customer's SLA is "min N resident at all times". Uses the
	// same engine + ledger as the other triggers so the engine's
	// wake-gate remains the single admission authority.
	//
	// FAAS_FLOOR_INTERVAL_SECONDS overrides the trigger cadence
	// (operator can dampen during incidents without restarting).
	// Default falls back to cfg.ScaleUpInterval so a single
	// shared dial governs all three triggers when no env is set;
	// api.FloorDecisionIntervalSeconds (1s) is the trigger's own
	// last-resort default. A non-positive / unparseable env
	// returns a typed error so a typo surfaces at boot rather
	// than silently damping the floor reconciler off.
	floorInterval := cfg.ScaleUpInterval
	if v := os.Getenv("FAAS_FLOOR_INTERVAL_SECONDS"); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n <= 0 {
			return fmt.Errorf("FAAS_FLOOR_INTERVAL_SECONDS: %s", v)
		}
		floorInterval = time.Duration(n) * time.Second
	}
	floorTrigger := floor.New(
		appSnapshot,
		store, // deploymentStore — issue #557 closure / ADR-074 (per-deployment walk)
		schedFloorLedger{ledger: engine.Ledger(), headroom: engine.FloorHeadroomMB},
		schedFloorEngine{engine: engine},
		floor.Options{
			Logger:       log,
			Metrics:      ops,
			Interval:     floorInterval,
			Auditor:      schedulerAuditor,
			PlanResolver: schedFloorPlanResolver{store: store},
		},
	)
	floorTrigger.WithOwnerNodeID(ownerNodeID)
	floorTrigger.WithAppOwnership(engine.OwnsApp)
	loop.WithFloor(floorTrigger)
	log.Info("min-instances floor reconciler enabled",
		"interval", floorInterval,
		"owner_node_id", ownerNodeID)
	// Scheduled/predicted demand-window restore is an exact opt-in while the
	// migration and API are rolled through the fleet. This avoids a noisy
	// missing-table query on an older schedd; set FAAS_PREWARM_ENABLED=1 after
	// applying the prewarm_intents migration.
	if prewarmEnabled(os.Getenv("FAAS_PREWARM_ENABLED")) {
		loop.WithPrewarm(prewarm.New(store, engine, prewarm.Options{
			Logger:  log,
			Auditor: schedulerAuditor,
			Metrics: prewarmMetrics,
		}))
		log.Info("scheduled prewarm reconciler enabled",
			"interval", prewarm.DefaultInterval,
			"lead_time", prewarm.DefaultLeadTime)
	} else {
		log.Info("scheduled prewarm reconciler disabled — set FAAS_PREWARM_ENABLED=1 to enable")
	}
	if !ladderSwitches.cronWakeWired {
		if ladderSwitches.cronWake.Load() {
			log.Warn("cron_prewake ignored: it needs the prewarm drain (FAAS_PREWARM_ENABLED=1) (ADR-20261107122928)")
		}
	} else {
		// Pre-woken seconds are unbilled only for the accounts meterd's quiet
		// pause release decides: the same flag decision as the idle-out. The
		// switch itself is hot (runtime config cron_prewake_enabled,
		// amendment 6).
		loop.WithCronPrewake(func(subject platformflags.Subject) bool {
			return capabilityFlags.Enabled(platformflags.QuietPauseUnbilled, subject)
		}, ops.Registry()).WithCronPrewakeSwitch(ladderSwitches.cronWake.Load)
		log.Info("cron pre-wake wired (ADR-20261107122928)",
			"enabled", ladderSwitches.cronWake.Load(),
			"lead_seconds", api.CronPrewakeLeadSeconds, "hold_seconds", api.CronPrewakeHoldSeconds)
	}
	// Issue #171: wire the recent-load mirror off the same scraper and the
	// VMMD telemetry reader. Split-box schedulers commonly leave the local
	// gateway metrics URL empty; the telemetry fallback keeps scale-down
	// symmetric with the scale-up trigger in that deployment shape.
	if scraper != nil || autoscaleReader != nil {
		mirror := recentload.New(scraper, api.ScaleUpWindowSeconds, time.Second)
		if autoscaleReader != nil {
			mirror.WithRateReader(autoscaleReader)
		}
		loop.WithRecentLoad(mirror)
		signalSource := "vmmd_telemetry"
		if scraper != nil {
			signalSource = "gateway_metrics+vmmd_telemetry"
		}
		log.Info("autoscale signal mirror enabled",
			"metrics_url", cfg.GatewayMetricsURL,
			"source", signalSource,
			"window_s", api.ScaleUpWindowSeconds,
			"aggressive", cfg.ReaperAggressive)
	}
	// Issue #72 / ADR-221: mirror recovery and retention need only Postgres.
	// Disabling the optional gateway metrics scrape must not disable them.
	go mirrorRollup.RollupLoop(ctx, pool, mirrorRollup.DefaultRollupInterval, log)
	log.Info("mirror rollup + ledger sweep enabled",
		"interval", mirrorRollup.DefaultRollupInterval,
		"retention", mirrorRollup.DefaultLedgerRetention)
	// Cron dispatch path: route synthetic requests through gatewayd-internal's
	// internal listener so metering + rate limits apply identically
	// to user traffic (spec §4.4, M7). Multi-box schedd uses the
	// GatewaySynthTarget URL (placement scheduler PR, ADR-025 axis 3
	// Q8); the legacy GatewaySynthSocket field stays as a fallback
	// for one-box deploys + the e2e harness. A failure to dial is
	// logged but non-fatal — the cron loop tolerates a missing
	// gateway (Wake still runs, the synth step is best-effort).
	synthTarget := cfg.GatewaySynthTarget
	if synthTarget == "" {
		synthTarget = "unix://" + cfg.GatewaySynthSocket
	}
	var internalSvcModeLookup sched.PublicAuthModeLookupFunc
	var internalSvcTokenMinter sched.InternalSvcMintFunc
	if synthTarget != "" {
		synth, dialErr := sched.DialGatewaySynthTarget(synthTarget, nil, log)
		if dialErr != nil {
			log.Warn("gateway synth dial: cron traffic will not flow until gatewayd-internal is up",
				"target", synthTarget, "err", dialErr)
		} else {
			// ADR-119 — wire the per-app public_auth_mode lookup
			// + JWT minter so cron traffic reaching an
			// internal_only app carries Authorization: Bearer.
			// The mode lookup reads the same per-app cache the
			// dispatcher already populates (no extra SQL). The
			// minter is the closure below — it loads the
			// Ed25519 keypair from cluster_signing_keys (PR-3
			// / ADR-125 fleet-wide key) with a per-host
			// FAAS_INTERNAL_SVC_KEY_PATH fallback, and mints
			// a fresh JWT per synth request (TTL 30s; the
			// §15 plan calls out replay-attack posture). The
			// minter is nil-safe: a dev box without either
			// source leaves the minter nil and SynthesizeRequest
			// logs a loud warn + internal_only requests 403.
			var workflowOutboundMinter sched.WorkflowOutboundMinter
			if grants, ok := grantRPC.(secretdGrants); mintViaSecretd && ok {
				// ADR-20261110210000 slices 3k and 3k-2: the control plane's
				// secretd mints each app's internal-service token and each
				// workflow outbound attempt's identity; this box loads no
				// cluster key.
				remote := newRemoteInternalSvcMinter(grants.rpc)
				workflowOutboundMinter = remote.MintWorkflow
				modeLookup := sched.PublicAuthModeFromStore(store.AppByID)
				internalSvcModeLookup = modeLookup
				internalSvcTokenMinter = remote.AsFunc()
				sched.ConfigureInternalSvcAuth(synth, modeLookup, remote.AsFunc())
				loop.WithAppPublicAuthModeLookup(modeLookup)
				loop.WithMintInternalSvcToken(remote.AsFunc())
				log.Info("schedd: internal-service tokens minted by secretd")
			} else if minter, mErr := newSchedInternalSvcMinter(ctx, store, log); mErr != nil {
				log.Warn("schedd: internal-svc minter not wired; internal_only cron requests will 403 until corrected",
					"err", mErr.Error())
			} else {
				workflowOutboundMinter = minter.MintWorkflow
				modeLookup := sched.PublicAuthModeFromStore(store.AppByID)
				internalSvcModeLookup = modeLookup
				internalSvcTokenMinter = minter.AsFunc()
				sched.ConfigureInternalSvcAuth(synth, modeLookup, minter.AsFunc())
				// The trigger batch path (postBatch) does NOT
				// route through httpGatewaySynth — it uses
				// l.gatewayHTTPClient directly. Wire the same
				// lookup + minter on the Loop so the batch
				// endpoint carries the JWT for internal_only
				// apps. Without this, the gate at
				// synth.go::handleInvocationDispatchBatch would
				// 403 every internal_only batch the schedd posts.
				loop.WithAppPublicAuthModeLookup(modeLookup)
				loop.WithMintInternalSvcToken(minter.AsFunc())

				// PR-3 / ADR-125 rotation: subscribe to the
				// cluster_signing_keys_changed channel and
				// atomic-swap the minter on every delivery.
				// Best-effort — if the subscribe fails the
				// boot-time key keeps working; rotation
				// just requires a daemon restart until the
				// operator fixes the channel/subscribe path.
				if subErr := SubscribeClusterKeyChanges(ctx, pool, store, minter, log); subErr != nil {
					log.Warn("schedd: cluster key rotation subscribe failed; minter frozen at boot key",
						"err", subErr.Error())
				}
			}
			loop.WithGatewaySynth(synth)
			if workflowsDispatchEnabled(os.Getenv("FAAS_WORKFLOWS_ENABLED")) {
				if executor, ok := synth.(sched.WorkflowStepExecutor); ok {
					orchestrator := sched.NewWorkflowOrchestrator(store, executor, schedulerAuditor, workflowMetrics, log)
					if os.Getenv("FAAS_WORKFLOW_OUTBOUND_ENABLED") == "1" {
						// Integration steps stay off (each fails with "workflow
						// outbound executor is disabled") rather than stopping
						// schedd, which also runs crons, jobs and every other step.
						if reason := workflowOutboundUnavailable(ctx, mintViaSecretd, workflowOutboundMinter, store.LoadClusterSigningKey); reason != "" {
							log.Error("schedd: workflow integration steps disabled", "reason", reason)
						} else {
							orchestrator.WithOutboundExecutor(sched.NewWorkflowOutboundExecutor(store, workflowOutboundMinter))
							log.Info("schedd: workflow integration steps enabled", "minter", map[bool]string{true: "secretd", false: "local"}[mintViaSecretd])
						}
					}
					// Pipeline handoffs use the agents store. apid owns job admission.
					if os.Getenv("FAAS_SANDBOX_JOB_PIPELINES") == "1" {
						orchestrator.WithSandboxJobs(agentstore.New(pool))
					}
					// ADR-20261027090010 §9: automation agent steps admit agent runs
					// and wait for them; agentd runs them.
					if os.Getenv("FAAS_SCHEDD_AGENT_STEPS") == "1" {
						orchestrator.WithAgents(agentstore.New(pool).WithRunFanout(runFanoutSwitch(capabilityFlags)))
						orchestrator.WithTeams(agentstore.New(pool), teamsSwitch(capabilityFlags))
						log.Info("schedd workflow agent steps enabled — FAAS_SCHEDD_AGENT_STEPS=1")
					}
					loop.WithWorkflowsDispatched(true).
						WithWorkflowOrchestrator(orchestrator).
						WithWorkflowRetention(sched.NewWorkflowRetention(store, log))
					log.Info("schedd workflows dispatch enabled — FAAS_WORKFLOWS_ENABLED=1")
				} else {
					log.Error("schedd workflows dispatch requested but gateway synth has no workflow executor")
				}
			} else {
				log.Info("schedd workflows dispatch disabled — set FAAS_WORKFLOWS_ENABLED=1 to enable")
			}
		}
	}
	// ADR-20261027090010 §9: broker triggers that target an agent admit one agent
	// run per record; agentd runs them. Without the switch those triggers
	// are not polled.
	if os.Getenv("FAAS_SCHEDD_AGENT_TRIGGERS") == "1" {
		loop.WithTriggerAgents(agentstore.New(pool).WithRunFanout(runFanoutSwitch(capabilityFlags)))
		log.Info("schedd agent trigger targets enabled — FAAS_SCHEDD_AGENT_TRIGGERS=1")
	}

	// Issue #757 / ADR-100 (commits #13/#14): wire the HTTP transport
	// the trigger dispatch tick uses to post batch envelopes to
	// /v1/invocations:dispatch_batch. The gateway side serves that
	// route on the same unix socket as the cron dispatch path
	// (cmd/gatewayd-internal/run.go::gatewaydInternalSocket);
	// postBatch() strips the unix:// scheme and dials that path
	// directly. We keep a separate http.Client (rather than sharing
	// the synth RPC) because the cron surface uses gRPC semantics
	// over a unix socket transport, while the batch endpoint is
	// plain HTTP/1.1 JSON — different idle-pool shapes, different
	// request timeouts.
	//
	// Mirror the cron path above: a failed dial is warn-and-skip,
	// not boot-fatal. Otherwise a schedd-only e2e (no gatewayd-internal
	// in the harness, so cfg.GatewaySynthSocket="") crashes schedd on
	// PR #910 even when the test never exercises the trigger batch
	// path. The trigger tick's `WithGatewayHTTPClient(nil, "")` shape
	// makes `l.runTriggerTick` short-circuit on every tick (it returns
	// at the top when the http client is nil; see runTriggerTick at
	// pkg/sched/dispatch_triggers.go). Production schedd whose
	// gatewayd-internal is genuinely down still gets caught by the
	// systemd unit restart loop — the cron dial failure above is
	// already a journal signal in that case.
	//
	// Audit finding #5 (PR #910 boot-fatal stance): the rationale was
	// "every trigger wake funnels through dispatch_batch, so a missed
	// dial silently loses wakes". The mitigation here preserves that
	// visibility (a `trigger batch dispatch dial failed` warn line
	// appears at every boot) without bricking the daemon when the
	// trigger primitive isn't being exercised. Future work (PR-B):
	// schedule a 30s reconnect ticker that retries the dial so a
	// transient gatewayd-internal outage self-heals.
	if synthTarget != "" {
		triggerClient, triggerBase, triggerDialErr := sched.HTTPClientForGatewaySynthTarget(synthTarget)
		if triggerDialErr != nil {
			log.Warn("trigger batch dispatch dial: trigger tick will idle until gatewayd-internal is up",
				"target", synthTarget, "err", triggerDialErr)
		} else {
			loop.WithGatewayHTTPClient(triggerClient, triggerBase)
		}
	} else {
		log.Warn("trigger batch dispatch dial skipped: synthTarget empty (gatewayd-internal not wired in this schedd)")
	}

	// Execution dispatch is an exact opt-in because it claims durable tenant
	// payloads and starts disposable VMs. The resolver supplies node, plan,
	// resource, artifact, and snapshot identity; the backend then pins every
	// restore/execute/destroy RPC to that node. Snapshot verification remains
	// fail-closed until a storage-backed verifier is supplied, so an indexed
	// entry without verification becomes a same-identity cold boot.
	var executionCoordinator *sched.ExecutionCoordinator
	if executionEnabled {
		executionNodeID := ownerNodeID
		if executionNodeID == "" && len(nodes) == 1 {
			executionNodeID = nodes[0].ID
		}
		if strings.TrimSpace(executionNodeID) == "" {
			return errors.New("schedd: execution dispatch enabled but no compute node is available")
		}
		templateReader, err := sched.NewRuntimeSnapshotReader(storageBackend, envOr("FAAS_NATIVE_RUNTIME_SNAPSHOT_ROOT", "/srv/fc/native-snap"))
		if err != nil {
			return err
		}
		// ADR-171 amendment 1: with the release kernel digest set, standard
		// runtimes resolve from the base producer catalog; per-runtime pins win.
		artifactCatalog, err := newExecutionArtifactCatalog(store, fcVersion, os.Getenv, deps.executionArtifacts)
		if err != nil {
			return err
		}
		artifactCatalog.withNodeBases(vmmRouter, executionNodeID)
		executionArtifacts := sched.ExecutionRuntimeArtifactsFunc(artifactCatalog.resolve)
		// The template loop's full checks spare each claim from hashing the
		// template again (ADR-171 amendment 13).
		templateChecks := sched.NewRuntimeSnapshotVerificationCache(templateReader)
		if err := startExecutionTemplates(ctx, log, store, templateReader, templateChecks, vmmRouter, executionNodeID, executionArtifacts, ops); err != nil {
			return err
		}
		catalog := sched.NewRuntimeSnapshotCatalog(sched.NewStateRuntimeSnapshotIndex(store), templateChecks)
		resolver := sched.NewExecutionClaimResolver(
			store,
			catalog,
			executionArtifacts,
			executionNodeID,
		).WithStartupCPUBoost(strings.TrimSpace(os.Getenv(executionStartupCPUBoostEnv)) == "1")
		decoder, ok := deps.executionPayloadDecoder.(sched.ExecutionPayloadDecoderV2)
		if !ok || decoder == nil {
			return errors.New("schedd: execution payload decoder is not bundle-capable")
		}
		backend := sched.NewRoutedVmmdExecutionBackendWithBundle(vmmRouter, decoder)
		executionCoordinator = sched.NewExecutionCoordinator(store, backend, sched.ExecutionCoordinatorConfig{
			Enabled:            true,
			Owner:              executionNodeID,
			MaxConcurrent:      executionDispatchConcurrency,
			ExtendedConcurrent: api.ExecutionExtendedDispatchWorkers,
			Metrics:            ops,
		}, log).WithClaimResolver(resolver).WithAdmission(engine).WithRestartNotices(engine.RestartNotices(), executionNodeID, store)
		log.Info("schedd: execution dispatch enabled", "node_id", executionNodeID, "snapshot_verifier", "storage-digest-pair")
	}
	var appTaskCoordinator *sched.AppTaskCoordinator
	if appTaskEnabled {
		backend := sched.NewRoutedVmmdAppTaskBackend(vmmRouter, engine.ResolveAppTaskRuntime)
		config := appTaskCoordinatorConfig(engine, ownerNodeID, appTaskDispatchConcurrency, appTaskMetrics)
		appTaskCoordinator = sched.NewAppTaskCoordinator(store, backend, config, log)
		log.Info("schedd: app task dispatch enabled", "owner", config.Owner, "claim_node_id", config.NodeID, "max_concurrent", config.MaxConcurrent)
	}
	crashForkMetrics := wire.NewCrashForkMetrics(ops.Registry())
	var forkCoordinator *sched.ForkCoordinator
	if appForksEnabled(os.Getenv("FAAS_APP_FORKS")) {
		// ADR-732: the lease owner scopes TTL teardown to this scheduler,
		// so it must name this process's node.
		owner := strings.TrimSpace(ownerNodeID)
		if owner == "" {
			owner = "schedd"
		}
		forkCoordinator = sched.NewForkCoordinator(store, engine, sched.ForkCoordinatorConfig{Owner: owner, Metrics: crashForkMetrics}, log).
			WithForkExecs(store, engine)
		log.Info("schedd: production forks enabled", "owner", owner)
	}
	loopErr := make(chan error, 1)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		loopErr <- loop.Run(ctx)
	}()
	defer func() {
		cancel()
		drainTimer := time.NewTimer(2*sched.DestroyTimeout + 10*time.Second)
		defer drainTimer.Stop()
		select {
		case <-loopDone:
		case <-drainTimer.C:
			log.Warn("schedd: timed out waiting for scheduler loop shutdown")
		}
	}()
	// Durable deploy handoffs recover the snapshot_prime edge when a LISTEN
	// delivery is missed during a Postgres or schedd restart. The normal
	// subscriber acknowledges rows after dispatching the same handler; this
	// worker only sees rows that remain pending after the wakeup grace period.
	go func() {
		// Only the app's owner claims its wake or restart; peers skip the
		// row instead of claiming and deferring it.
		err := db.RunNotificationOutboxForAppOwner(ctx, pool, "schedd", engine.ClaimNodeID(),
			[]string{db.NotifyAppWake, db.NotifyRuntimeConfigRestart, db.NotifySnapshotPrime}, durableReplayHandler(ctx, loop.HandleDurableNotification), log)
		if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			log.Warn("schedd: durable notification replay exited", "err", err)
		}
	}()
	go newNotificationOutboxMetrics(ops.Registry()).run(ctx, pool, log)
	if privateNetworkSubscriber != nil || privateNetworkPolicySubscriber != nil || privateNetworkPeeringSubscriber != nil || privateNetworkFabricDeletionSubscriber != nil {
		// Private-network mutations have their own durable channel because an
		// attachment policy update must converge immediately, while a peering
		// withdrawal carries the affected region after its row is gone.
		go func() {
			err := db.RunNotificationOutbox(ctx, pool, "schedd-private-network",
				[]string{db.NotifyPrivateNetworkAttachmentChanged, db.NotifyPrivateNetworkChanged}, loop.HandleDurableNotification, log)
			if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
				log.Warn("schedd: private network mutation replay exited", "err", err)
			}
		}()
	}
	if executionCoordinator != nil {
		go func() {
			if err := executionCoordinator.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("schedd: execution coordinator exited", "err", err)
			}
		}()
	}
	if appTaskCoordinator != nil {
		go func() {
			if err := appTaskCoordinator.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("schedd: app task coordinator exited", "err", err)
			}
		}()
	}
	if forkCoordinator != nil {
		go forkCoordinator.Run(ctx)
	}
	// ADR-20261031193635 slice 5a: credential-free captures of branch
	// parents. Rows exist only once an opted-in branch cold-boots.
	go sched.NewEnvironmentBranchCaptureWorker(store, engine, 0, log).Run(ctx)
	if strings.TrimSpace(os.Getenv("FAAS_SCHEDD_SEAL_SNAPSHOTS")) == "1" {
		// ADR-20261110210000 slice 3d-3: park and warm snapshots are sealed
		// at the source. Every vmmd must understand SnapshotRef.sealed_cache
		// first, or a sealed wake on an older node fails instead of cold
		// booting.
		engine.WithSealedSnapshots(true)
		log.Info("schedd: park and warm snapshots sealed at the source")
	}
	if strings.TrimSpace(os.Getenv("FAAS_CRASH_SNAPSHOTS")) == "1" {
		// ADR-733: captures pause a serving instance, so one coordinator
		// runs them one at a time. vmmd seals every capture at the source,
		// so plaintext never reaches storage (local or remote) or a node's
		// read-through cache.
		engine.WithSealedCrashCaptures(true)
		go sched.NewCrashCaptureCoordinator(store, engine, 0, log).WithMetrics(crashForkMetrics).Run(ctx)
		log.Info("schedd: crash snapshots enabled", "sealed_at_source", true)
	}

	// Issue #757 / ADR-0NN (commit #16): trigger dispatch
	// wakeups. Subscribe to the trigger_ready + trigger_changed
	// channels and forward every payload as a single
	// Loop.WakeupTriggers() nudge so an idle broker doesn't sit
	// for a full 1s tick before the first batch. The 1s ticker
	// remains the safety net (PR-C pattern).
	//
	// Audit finding #9: a failed first Subscribe was previously
	// logged and the daemon kept running — the 1s ticker caught
	// every trigger_ready notify that arrived during the outage,
	// but a missed delivery on a stream-of-record entry stays
	// missed until the trigger re-fires. Pair the boot-fatal
	// (sibling to the dial above) with a 5s retry ticker so a
	// transient Postgres blip recovers without a daemon restart.
	// A queue message also wakes its app's idle worker pool now rather than
	// at the next targets tick (ADR-20261018101500).
	onTriggerNotification := func(n db.Notification) {
		if triggerWakeNotification(n) {
			loop.WakeupTriggers()
		}
		if appID, ok := queueInvocationApp(n); ok {
			targetsTrigger.WakeWorkerPool(ctx, appID)
		}
	}
	triggerNotifC, triggerSubErr := db.SubscribeWithReconnect(ctx, pool,
		[]string{db.NotifyTriggerReady, db.NotifyTriggerChanged, db.NotifyInvocationDue}, log)
	if triggerSubErr != nil {
		log.Error("schedd: trigger notify first-subscribe failed; safety ticker + retry-loop running",
			"err", triggerSubErr)
		// Pair #5 + #9: spawn a retry loop so a transient blip
		// doesn't strand the dispatch tick until next restart.
		// 5s cadence balances (operator wants visibility) vs
		// (Postgres LISTEN recovery is usually < 1s). On
		// success we install the notifier exactly like the
		// happy path.
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					ch, sErr := db.SubscribeWithReconnect(ctx, pool,
						[]string{db.NotifyTriggerReady, db.NotifyTriggerChanged, db.NotifyInvocationDue}, log)
					if sErr != nil {
						log.Warn("schedd: trigger notify subscribe retry failed",
							"err", sErr)
						continue
					}
					log.Info("schedd: trigger notify subscribe recovered")
					for {
						select {
						case <-ctx.Done():
							return
						case n, ok := <-ch:
							if !ok {
								break
							}
							onTriggerNotification(n)
						}
					}
				}
			}
		}()
	} else {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case n, ok := <-triggerNotifC:
					if !ok {
						return
					}
					onTriggerNotification(n)
				}
			}
		}()
	}

	// Issue #791 PR-D: fire-now is folded into loop.Run's existing
	// LISTEN (db.NotifyCronRunNow is multiplexed onto the same
	// long-term connection as NotifyAppChanged / NotifyDeploymentChanged
	// / NotifySnapshotPrime — see pkg/sched/loop.go:348-352) plus a
	// 60s safety ticker (fireNowT). Zero extra pool connections vs
	// the pre-rebase PR-D posture; the standalone FireNowRun
	// goroutine added a 7th long-term subscriber that tipped
	// pool.MaxConns=16 over the edge and starved the async-invoke
	// drain's BeginTx under e2e query bursts.
	drainDispatchConcurrency := sched.DefaultDrainDispatchConcurrency
	if v := strings.TrimSpace(os.Getenv("FAAS_SCHEDD_INVOCATION_DISPATCH_CONCURRENCY")); v != "" {
		n, parseErr := strconv.Atoi(v)
		if parseErr != nil || n < 1 {
			return fmt.Errorf("FAAS_SCHEDD_INVOCATION_DISPATCH_CONCURRENCY must be a positive integer: %q", v)
		}
		drainDispatchConcurrency = n
	}

	// Move 1 drain: the same scheduler loop also owns durable exclusive
	// Job/AppTask operations. Without a gateway synth it still services those
	// adapters while ordinary invocation delivery remains idle.
	var drainGateway sched.GatewaySynth
	if synthTarget != "" {
		synth, dialErr := sched.DialGatewaySynthTarget(synthTarget, nil, log)
		if dialErr != nil {
			log.Error("drain: synth dial failed; invocation delivery is disabled", "target", synthTarget, "err", dialErr)
		} else {
			// The durable invocation drain uses its own gateway client.
			// Keep the same short-lived service-token auth as the cron
			// client above so exclusive operations can cross the gateway's
			// authenticated dispatch boundary.
			sched.ConfigureInternalSvcAuth(synth, internalSvcModeLookup, internalSvcTokenMinter)
			drainGateway = synth
		}
	}
	drain := sched.NewDrain(engine.Store(), engine,
		sched.WithDrainGatewaySynth(drainGateway),
		sched.WithDrainTrafficRevocations(invocationTrafficRegistry),
		sched.WithDrainAppTaskCoordinator(appTaskCoordinator),
		sched.WithDrainNotifier(engine.Notifier()),
		sched.WithDrainLogger(log),
		sched.WithDrainAudit(schedulerAuditor),
		sched.WithDrainOpsMetrics(ops),
		sched.WithDrainDispatchConcurrency(drainDispatchConcurrency))
	notifC, subErr := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyInvocationDue}, log)
	if subErr != nil {
		log.Error("drain: subscribe invocation_due failed; safety ticker still runs", "err", subErr)
	}
	go func() {
		if err := drain.Run(ctx, notifC); err != nil && !errors.Is(err, context.Canceled) {
			log.Warn("drain", "err", err)
		}
	}()

	// Issue #476 / ADR-076: outbound webhook delivery dispatcher.
	// Drains app_webhook_deliveries on a 5s tick with FOR UPDATE SKIP
	// LOCKED claim (per-account round-robin) + retry-with-backoff +
	// DLQ-at-7. Shares the schedulerAuditor so the audit rows carry
	// actor="schedd". The IdentityLoader is the same FAAS_HOST_AGE
	// path the alert evaluator uses (pkg/alerts/evaluator.go:380-395).
	//
	// The dispatcher is a sibling goroutine, not an HTTP server, so
	// it gets the full DefaultDrainTimeout (10s) to flush in-flight
	// POSTs on SIGTERM. The HTTP graceful-stop 5s budget above
	// applies to gsrv + httpSrv only — they do not gate the
	// dispatcher's drain.
	// ADR-20261110210000 slice 3g: a compute schedd that opens delivery
	// values through secretd leaves webhook delivery (account webhooks have
	// no app to authorize by) to the control plane's schedd.
	webhookDispatcher := webhook.NewDispatcher(store, schedulerAuditor, log)
	webhookDispatcher.HealthMetrics = webhook.NewDeliveryHealthMetrics(ops.Registry(), "schedd")
	go (&webhook.RetentionWorker{
		Store: store, Metrics: webhookDispatcher.HealthMetrics, Log: log,
	}).Run(ctx)
	webhookDispatcher.IdentityLoader = func() []*agekey.Identity {
		return append([]*agekey.Identity(nil), deliveryReaders...)
	}
	// Propagate the dispatcher's lifecycle error through loopErr so
	// a non-context-canceled exit (e.g. a poisoned row) tears down
	// schedd with the rest of the loop — same posture as loopErr +
	// the drain goroutine above. A ctx-canceled return is treated as
	// a clean shutdown and ignored.
	webhookLoopErr := make(chan error, 1)
	go func() {
		if deliveryViaSecretd {
			log.Info("schedd: webhook delivery left to the control plane (FAAS_SCHEDD_DELIVERY_OPENER=secretd)")
			webhookLoopErr <- nil
			return
		}
		err := webhookDispatcher.Run(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			webhookLoopErr <- err
		} else {
			webhookLoopErr <- nil
		}
	}()
	notifyStop := daemonunit.NotifyReadyWhen(ctx, scheddProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, liveness, ops, log)()

	select {
	case <-ctx.Done():
		log.Info("draining")
	case err := <-serveErr:
		if err != nil {
			return err
		}
	case err := <-loopErr:
		if err != nil {
			return err
		}
	case err := <-webhookLoopErr:
		if err != nil {
			log.Warn("webhook dispatcher exited with error", "err", err)
			return err
		}
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	streamDrain.Begin()
	//nolint:contextcheck // shutdown must outlive the canceled daemon context.
	stopGRPCServer(stopCtx, gsrv)
	// ADR-20261105090246: keep the records of wakes that already answered.
	//nolint:contextcheck // shutdown must outlive the canceled daemon context.
	if err := engine.WaitWakeFinalize(stopCtx); err != nil {
		log.Warn("schedd: wake bookkeeping still running at shutdown", "err", err)
	}
	if httpSrv != nil {
		//nolint:contextcheck // shutdown context is intentionally detached from the already-cancelled caller ctx.
		_ = httpSrv.Shutdown(stopCtx)
	}
	_ = lis.Close()
	return nil
}

// triggerWakeNotification keeps the trigger tick event-driven without
// waking it for every async invocation. Queue and delayed-task rows are
// push-consumer inputs once a first-class queue trigger is bound; trigger
// records and trigger mutations always wake the tick.
func triggerWakeNotification(n db.Notification) bool {
	if n.Channel != db.NotifyInvocationDue {
		return true
	}
	var payload struct {
		Source string `json:"source"`
	}
	if json.Unmarshal([]byte(n.Payload), &payload) != nil {
		return false
	}
	return payload.Source == string(state.InvocationQueue) || payload.Source == string(state.InvocationDelayedTask)
}

// queueInvocationApp returns the app of an invocation_due notification for a
// queue message.
func queueInvocationApp(n db.Notification) (string, bool) {
	if n.Channel != db.NotifyInvocationDue {
		return "", false
	}
	var payload struct {
		AppID  string `json:"app_id"`
		Source string `json:"source"`
	}
	if json.Unmarshal([]byte(n.Payload), &payload) != nil || payload.Source != string(state.InvocationQueue) {
		return "", false
	}
	return payload.AppID, payload.AppID != ""
}

// eventRecipientClaimsEnabled defaults to independent routing. Explicit values
// other than 1 pause adoption without abandoning already adopted receipts.
func eventRecipientClaimsEnabled(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || value == "1"
}

// jobsDispatchEnabled is intentionally an exact opt-in. Treating any
// non-empty value (including "0" or "false") as enabled makes a templated
// production environment unexpectedly activate an incomplete jobs path.
func jobsDispatchEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

// workflowsDispatchEnabled is an exact opt-in so a partially configured
// workflow runtime cannot activate from a truthy-but-ambiguous environment
// value. It mirrors the jobs dispatch gate above.
func workflowsDispatchEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

// prewarmEnabled is intentionally an exact opt-in, matching jobs/workflows:
// only the explicit value 1 enables the scheduler during rollout.
func prewarmEnabled(value string) bool {
	return strings.TrimSpace(value) == "1"
}

// triggersRetention returns the trigger-ledger reaper when value is exactly
// "1". It deletes terminal rows past their explicit retention or the default
// ages, so it stays off until trigger ledgers have been tested end to end.
func triggersRetention(store state.Store, log *slog.Logger, value string) *sched.TriggersRetention {
	if strings.TrimSpace(value) != "1" {
		return nil
	}
	return sched.NewTriggersRetention(store, log)
}

// privateNetworkReconcilersRun reports whether a schedd with this role runs
// the private-network reconcilers and their notify subscribers. They sweep
// every attachment and push it to every live node through the vmmd router,
// so one scheduler per fleet runs them: the control-plane or single-box one.
// A node-local schedd (ADR-062) reads the same host-wide
// FAAS_PRIVATE_NETWORK_ENABLED, and its unclaimed sweeps would race the
// central one's attachment status writes.
func privateNetworkReconcilersRun(r role.Role) bool {
	return r != role.RoleComputeOnly
}

// subscribeWithReconnect drains a pg_notify-style feed via the
// Shared subscriber Drain loop. Shared by the deletion
// subscriber (ADR-026) and the egress drift subscriber (PR-B).
//
// contract: ctx is the long-lived daemon context; subscribe is
// the producer-side seam (already opened channel + cancel +
// error); run is the subscriber's drain (run blocks until the
// channel closes or ctx fires).
//
// brokerEgressConfigFromEnv is the MED-3 (PR #993 / issue #757
// closure) env-var seam for the broker egress shaper. The
// WireChain callsite at main.go:1271+ consumes the returned
// (cfg, true, nil) pair to attach the BrokerAccountor to the
// dispatch loop. Returns:
//
//   - (zero, false, nil)  → env unset, deploy without a shaper
//     (noopBrokerAccountor, the pre-MED-3
//     default; preserves the broker_egress
//     seam's documented "zero = noop"
//     semantics).
//   - (cfg, true, nil)    → env set, attach cfg to the loop.
//   - (zero, false, err)  → parse error; caller MUST fail boot
//     loudly so the operator notices the
//     typo instead of silently running
//     without a shaper.
func brokerEgressConfigFromEnv() (sched.BrokerEgressConfig, bool, error) {
	v := os.Getenv("FAAS_BROKER_EGRESS_MBIT")
	if v == "" {
		return sched.BrokerEgressConfig{}, false, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return sched.BrokerEgressConfig{}, false, fmt.Errorf("FAAS_BROKER_EGRESS_MBIT must be a positive integer (got %q)", v)
	}
	cfg := sched.BrokerEgressConfig{
		InterfaceName: os.Getenv("FAAS_BROKER_EGRESS_IFNAME"),
		EgressMbit:    n,
	}
	if cfg.InterfaceName == "" {
		cfg.InterfaceName = "faas-brokerq"
	}
	return cfg, true, nil
}

// Backoff schedule: linear 1s → 30s on dial failure or drain
// exit. Reset to 1s after a successful drain that exited
// cleanly (channel-closed from the producer side, which
// db.Subscribe uses as a reconnect signal).
func subscribeWithReconnect(
	ctx context.Context,
	name string,
	log *slog.Logger,
	subscribe func(context.Context, *pgxpool.Pool) (<-chan db.Notification, func(), error),
	pool *pgxpool.Pool,
	run func(context.Context, <-chan db.Notification) error,
) {
	delay := 1 * time.Second
	const maxDelay = 30 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		feed, cancel, err := subscribe(ctx, pool)
		if err != nil {
			log.Warn("schedd: "+name+" subscriber dial failed",
				"err", err, "retry_in", delay.String())
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if delay < maxDelay {
				delay *= 2
				if delay > maxDelay {
					delay = maxDelay
				}
			}
			continue
		}
		// Dial succeeded — run the drain on this channel
		// until it closes (a reconnect signal from
		// db.Subscribe) or ctx fires.
		err = run(ctx, feed)
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Warn("schedd: "+name+" subscriber exited; retrying dial",
				"err", err, "retry_in", delay.String())
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return
		}
		// Reset backoff after a successful drain that we
		// voluntarily tore down (rare in practice, but
		// keeps the curve sane after a partial outage).
		if err == nil || errors.Is(err, context.Canceled) {
			delay = 1 * time.Second
		}
	}
}

// schedScaleUpEngine adapts *sched.Engine to the scaleup.Engine
// interface (issue #169 / #172). The trigger only needs the
// AtCapacity flag and the InstanceID echo — the rest of
// WakeResult's surface (Method, WakeID, NodeID) is internal to
// the gateway's wake path. The adapter is a thin closure stored
// as a value so the trigger never pays an indirection cost on the
// hot path.
type schedScaleUpEngine struct {
	engine *sched.Engine
}

// AdmitInstance implements scaleup.Engine: delegates to the wrapped
// engine and lifts the relevant fields into the thinned
// scaleup.AdmitResult. trigger (ADR-127) is forwarded so the emitted
// wake.boot_started / wake.boot_completed events stamp the scaleup
// trigger enum value.
func (s schedScaleUpEngine) AdmitInstance(ctx context.Context, appID, scope, trigger string) (scaleup.AdmitResult, error) {
	r, err := s.engine.AdmitInstance(ctx, appID, "", scope, trigger)
	if err != nil {
		return scaleup.AdmitResult{}, err
	}
	return scaleup.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity}, nil
}

// AdmitInstances implements scaleup.BurstEngine and preserves only the
// result fields the trigger consumes. The wrapped scheduler still owns every
// admission check and returns partial results with the first error.
func (s schedScaleUpEngine) AdmitInstances(ctx context.Context, appID, scope, trigger string, count int) ([]scaleup.AdmitResult, error) {
	results, err := s.engine.AdmitInstances(ctx, appID, scope, trigger, count)
	out := make([]scaleup.AdmitResult, 0, len(results))
	for _, r := range results {
		out = append(out, scaleup.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity})
	}
	return out, err
}

// EnsureWake (ADR-098) implements scaleup.Engine: delegates to the
// wrapped engine's single-flight wake entry and lifts the relevant
// fields into the thinned scaleup.WakeOutcome. AtCapacity is dropped
// because the leader's ledger closes the at-cap loop; the trigger
// observes the path via the bus, not the return value. trigger
// (ADR-127) is forwarded to the leader's Engine.Wake call.
func (s schedScaleUpEngine) EnsureWake(ctx context.Context, appID, trigger string) (scaleup.WakeOutcome, error) {
	r, err := s.engine.EnsureWake(ctx, appID, trigger)
	if err != nil {
		return scaleup.WakeOutcome{}, err
	}
	if r.Instance == nil {
		return scaleup.WakeOutcome{}, nil
	}
	return scaleup.WakeOutcome{
		InstanceID: r.Instance.InstanceID,
		WakeID:     r.Instance.WakeID,
		ColdBoot:   r.Instance.ColdBoot,
	}, nil
}

// schedTargetsEngine (PR-C, issue #462) adapts *sched.Engine to
// the targets.Engine interface. Mirrors schedScaleUpEngine above
// but lifts into the thinned targets.AdmitResult shape (which only
// carries the InstanceID echo — the targets trigger never reads
// AtCapacity itself; the engine's internal admitGate handles the
// cap rejection).
type schedTargetsEngine struct {
	engine *sched.Engine
}

var _ targets.ScopedWorkerPoolEngine = schedTargetsEngine{}

func (s schedTargetsEngine) ReconcileWorkerPools(ctx context.Context, appID, trigger string) error {
	return s.engine.ReconcileWorkerPools(ctx, appID, trigger)
}

// AdmitInstance implements targets.Engine: delegates to the wrapped
// engine and lifts InstanceID + AtCapacity into targets.AdmitResult.
// AtCapacity MUST be forwarded — pkg/sched/targets.Trigger.Tick
// consults result.AtCapacity on the admit path and re-observes
// the wake-gate outcome metric as reject_at_cap when the engine
// itself refused the admit (the race between decide()'s cap check
// and engine.AdmitInstance's ledger call). Without forwarding,
// the re-observe branch is dead code and the metric loses the
// per-tick AtCapacity signal that the dashboard's "would have
// scaled but cap reached" pane depends on.
func (s schedTargetsEngine) AdmitInstance(ctx context.Context, appID, scope, trigger string) (targets.AdmitResult, error) {
	r, err := s.engine.AdmitInstance(ctx, appID, "", scope, trigger)
	if err != nil {
		return targets.AdmitResult{}, err
	}
	return targets.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity}, nil
}

// AdmitInstances implements targets.BurstEngine and preserves only the
// result fields the trigger consumes. The wrapped scheduler still owns every
// admission check and returns partial results with the first error.
func (s schedTargetsEngine) AdmitInstances(ctx context.Context, appID, scope, trigger string, count int) ([]targets.AdmitResult, error) {
	results, err := s.engine.AdmitInstances(ctx, appID, scope, trigger, count)
	out := make([]targets.AdmitResult, 0, len(results))
	for _, r := range results {
		out = append(out, targets.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity})
	}
	return out, err
}

// EnsureWake (ADR-098) implements targets.Engine: delegates to the
// wrapped engine's single-flight wake entry and lifts the relevant
// fields into the thinned targets.WakeOutcome. AtCapacity is dropped
// because the leader's ledger closes the at-cap loop. trigger
// (ADR-127) is forwarded to the leader's Engine.Wake call.
func (s schedTargetsEngine) EnsureWake(ctx context.Context, appID, trigger string) (targets.WakeOutcome, error) {
	r, err := s.engine.EnsureWake(ctx, appID, trigger)
	if err != nil {
		return targets.WakeOutcome{}, err
	}
	if r.Instance == nil {
		return targets.WakeOutcome{}, nil
	}
	return targets.WakeOutcome{
		InstanceID: r.Instance.InstanceID,
		WakeID:     r.Instance.WakeID,
		ColdBoot:   r.Instance.ColdBoot,
	}, nil
}

// schedFloorEngine (issue #557 / ADR-071) adapts *sched.Engine to
// the floor.Engine interface. Mirrors schedTargetsEngine above —
// delegates to engine.AdmitInstance and lifts InstanceID +
// AtCapacity into floor.AdmitResult. AtCapacity is forwarded so
// the trigger's at_capacity branch re-observes the wake-gate
// rejection (no FAILED row, no backoff — engine already handled
// the unattached row).
type schedFloorEngine struct {
	engine *sched.Engine
}

// AdmitInstance implements floor.Engine.
func (s schedFloorEngine) AdmitInstance(ctx context.Context, appID, scope, trigger string) (floor.AdmitResult, error) {
	r, err := s.engine.AdmitInstance(ctx, appID, "", scope, trigger)
	if err != nil {
		return floor.AdmitResult{}, err
	}
	return floor.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity}, nil
}

// AdmitInstanceForDeployment implements floor.Engine (issue #557
// closure / ADR-074 — per-deployment floor wake). trigger (ADR-127)
// is forwarded so the emitted wake.boot_started / wake.boot_completed
// events stamp the floor.deployment trigger enum value.
func (s schedFloorEngine) AdmitInstanceForDeployment(ctx context.Context, appID, deploymentID, scope, trigger string) (floor.AdmitResult, error) {
	r, err := s.engine.AdmitInstanceForDeployment(ctx, appID, deploymentID, scope, trigger)
	if err != nil {
		return floor.AdmitResult{}, err
	}
	return floor.AdmitResult{InstanceID: r.InstanceID, AtCapacity: r.AtCapacity}, nil
}

// EnsureWake (ADR-098) implements floor.Engine: delegates to the
// wrapped engine's single-flight wake entry and lifts the relevant
// fields into the thinned floor.WakeOutcome. AtCapacity is dropped
// because the leader's ledger closes the at-cap loop; the trigger
// observes the path via the bus, not the return value. trigger
// (ADR-127) is forwarded to the leader's Engine.Wake call.
func (s schedFloorEngine) EnsureWake(ctx context.Context, appID, trigger string) (floor.WakeOutcome, error) {
	r, err := s.engine.EnsureWake(ctx, appID, trigger)
	if err != nil {
		return floor.WakeOutcome{}, err
	}
	if r.Instance == nil {
		return floor.WakeOutcome{}, nil
	}
	return floor.WakeOutcome{
		InstanceID: r.Instance.InstanceID,
		WakeID:     r.Instance.WakeID,
		ColdBoot:   r.Instance.ColdBoot,
	}, nil
}

// schedFloorPlanResolver (issue #557 / ADR-071) adapts
// state.Store.AccountByID into floor.PlanResolver. The trigger
// walks apps per-tick and consults the resolver to gate the
// floor-wake (Free plan → OutcomeDisabled). Returns false when the
// account lookup misses so the trigger falls back to PlanFree
// (fail-closed).
type schedFloorPlanResolver struct {
	store state.Store
}

// ResolvePlan implements floor.PlanResolver. An account that may not run
// workloads (suspended, deleted_pending) resolves to Free, which carries
// no floor entitlement: the engine refuses those wakes anyway, and the
// trigger otherwise retried them forever, logging "floor: admit error"
// and counting a reconcile error for every suspended app with a floor.
func (s schedFloorPlanResolver) ResolvePlan(ctx context.Context, accountID string) (api.Plan, bool) {
	acct, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		return api.PlanFree, false
	}
	return floorPlan(acct), true
}

// ResolveAppPlan implements floor.AppPlanResolver: a company app's floor
// follows its organization's plan and status, the subject meterd bills the
// floor to, not its creator's account (ADR-20261101113742).
func (s schedFloorPlanResolver) ResolveAppPlan(ctx context.Context, app state.App) (api.Plan, bool) {
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return api.PlanFree, false
	}
	return floorPlan(acct), true
}

func floorPlan(acct state.Account) api.Plan {
	if !acct.Active() {
		return api.PlanFree
	}
	return acct.Plan
}

// schedFloorLedger (issue #557 / ADR-071) adapts *sched.NodeLedger
// to floor.Ledger. The floor trigger reads Concurrency (per-app
// gate), ResidentRAM (global Σ), and HeadroomMB (§6.2-2 ceiling
// pre-check). Concurrency + ResidentRAM are already exposed by
// schedTargetsLedger; HeadroomMB is the new method the floor
// trigger adds.
// errNodeResidencyUnmeasured keeps fcvm_resident_ram_pct at its previous
// value until this node has a fresh measurement (ADR 20261102072403).
var errNodeResidencyUnmeasured = errors.New("schedd: this node's residency is not measured yet")

// admissionBytesSource feeds fcvm_admission_ram_pct, which the RAM page reads:
// under measured admission (ADR-909) this node's measured memory. Bookings may
// reach MeasuredAdmissionMaxOvercommitPercent of the ceiling by design, so the
// page on fcvm_resident_ram_pct fired on a node with a third of its memory in
// use (prod, 2026-11-16). Reservation admission, and a single-box scheduler
// with no node of its own, get nil: the gauge then reports the bookings, which
// is what admission counts there.
func admissionBytesSource(measured bool, nodeID string, reader *atomic.Pointer[instancestats.Reader]) func(context.Context) (int64, error) {
	if !measured || nodeID == "" {
		return nil
	}
	return func(context.Context) (int64, error) {
		if r := reader.Load(); r != nil {
			if mb, _, ok := r.MeasuredMB(nodeID, time.Now()); ok {
				return int64(mb) << 20, nil
			}
		}
		return 0, errNodeResidencyUnmeasured
	}
}

type schedFloorLedger struct {
	ledger *sched.NodeLedger
	// headroom is Engine.FloorHeadroomMB; nil falls back to the ledger.
	headroom func() int
}

// Concurrency implements floor.Ledger.
func (s schedFloorLedger) Concurrency(appID string) int {
	return s.ledger.Concurrency(appID)
}

// ConcurrencyForDeployment implements floor.Ledger (issue #557
// closure / ADR-074 — per-(app, deployment) live count).
func (s schedFloorLedger) ConcurrencyForDeployment(appID, deploymentID string) int {
	return s.ledger.ConcurrencyForDeployment(appID, deploymentID)
}

// ResidentRAM implements floor.Ledger.
func (s schedFloorLedger) ResidentRAM() int {
	return s.ledger.ResidentRAM()
}

// HeadroomMB implements floor.Ledger with the best single admitting node's
// admission headroom, the figure Admit places against; the fleet sum went
// negative under measured admission and stopped every floor refill, and the
// ledger alone missed nodes it held nothing on (ADR 20261031190030).
func (s schedFloorLedger) HeadroomMB() int {
	if s.headroom != nil {
		return s.headroom()
	}
	return s.ledger.AdmissionHeadroomMB()
}

// schedTargetsLedger (PR-C, issue #462) adapts *sched.NodeLedger
// to the targets.Ledger interface. Read-only — the trigger never
// mutates the ledger; AdmitInstance inside engine.admitGate is the
// sole mutation path.
type schedTargetsLedger struct {
	ledger *sched.NodeLedger
}

// Concurrency implements targets.Ledger: delegates to the wrapped
// ledger's Concurrency accessor (pkg/sched/admission.go).
func (s schedTargetsLedger) Concurrency(appID string) int {
	return s.ledger.Concurrency(appID)
}

// operationTelemetryStore is the store's Customer Operations reader, or nil
// for a store without one (ADR-20261016123221).
func operationTelemetryStore(store state.Store) state.OperationTelemetryStore {
	reader, _ := store.(state.OperationTelemetryStore)
	return reader
}
