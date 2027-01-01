// Command gatewayd-public — plain-HTTP edge (Tier A7 split, ADR-070).
//
// gatewayd-public is the box's only public listener. In production
// it sits BEHIND Caddy + Cloudflare (api.gregale.dev) which handle
// TLS termination; this daemon serves plain HTTP on 127.0.0.1:8080
// and reverse-proxies to gatewayd-internal over the unix socket
// /run/faas/gatewayd-internal.sock (or a private TCP target on a split-box
// deployment).
//
// It owns:
//   - The plain-HTTP listener at FAAS_PUBLIC_LISTEN_ADDR
//     (default 127.0.0.1:8080 — loopback only, behind Caddy upstream)
//   - pkg/httpsec outer wrapper (HSTS / CSP nonce / X-Frame-Options /
//     Referrer-Policy / X-Content-Type-Options / Permissions-Policy)
//   - /healthz, /readyz, /metrics on loopback FAAS_PUBLIC_CONTROL_ADDR
//     (default 127.0.0.1:9092 — ADR-070; the legacy gatewayd daemon
//     owns :9090 and must not collide on the same node)
//   - Drain semantics: SIGTERM → flip /readyz → stop accepts → wait in-flight
//
// It does NOT own:
//   - hostname→app routing (gatewayd-internal does)
//   - the wake gate (gatewayd-internal does)
//   - the per-node forwarder (gatewayd-internal does)
//   - the rate limiter (gatewayd-internal does)
//   - TLS termination (Caddy + Cloudflare do, upstream)
//
// Inbound traffic shape:
//
//	customer HTTPS → Caddy (:443, ACME) → 127.0.0.1:8080 here →
//	                                          httpsec outer wrapper
//	                                          → gatewayd-internal over
//	                                            /run/faas/gatewayd-internal.sock
//
// Operators configure gatewayd-public via env overrides only (no
// certmagic, no TOML — TLS is upstream): FAAS_INTERNAL_SOCKET or
// FAAS_INTERNAL_TARGET, FAAS_PUBLIC_LISTEN_ADDR, FAAS_PUBLIC_CONTROL_ADDR.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/drain"
	"github.com/onebox-faas/faas/pkg/gateway/grpcproblem"
	"github.com/onebox-faas/faas/pkg/gateway/ingress"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/knownhosts"
	"github.com/onebox-faas/faas/pkg/oauthmetadata"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/securitytxt"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tcpmetrics"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/udpd"
	"github.com/onebox-faas/faas/pkg/wire"
)

// hstsEnabledFromEnv is the httpsec.HSTSEnabledFromEnv-shaped
// adapter. Note we use os.LookupEnv here (per the FAAS_APID_METRICS_ADDR
// empty=skip precedent) so an operator who explicitly sets
// FAAS_HSTS_ENABLED="" can distinguish "unset" from "off".
func hstsEnabledFromEnv(k string) string {
	if v, ok := os.LookupEnv(k); ok {
		return v
	}
	return ""
}

type internalUpstreamMode uint8

const (
	internalUpstreamUnix internalUpstreamMode = iota
	internalUpstreamStatic
	internalUpstreamDatabase
)

// selectInternalUpstreamMode makes explicit database discovery authoritative.
// Old rollout drop-ins may retain FAAS_INTERNAL_TARGET while the unit contract
// has already switched to database discovery; honoring the stale target would
// pin all customer traffic to one compute node during a drain.
func selectInternalUpstreamMode(computeDiscovery, internalTarget string) internalUpstreamMode {
	if strings.TrimSpace(computeDiscovery) == "database" {
		return internalUpstreamDatabase
	}
	if strings.TrimSpace(internalTarget) != "" {
		return internalUpstreamStatic
	}
	return internalUpstreamUnix
}

// selectInternalDialer builds the control-plane edge's upstream dialer for
// mode. Static mode also points target at the configured host.
func selectInternalDialer(ctx context.Context, mode internalUpstreamMode, internalTarget string, target *url.URL, pgStore *state.EdgeStore, pool *pgxpool.Pool, log *slog.Logger) (gateway.InternalDialer, error) {
	switch mode {
	case internalUpstreamDatabase:
		cgp := newComputeGatewayPool(pgStore, log).(*computeGatewayPool).withRestartWait()
		go cgp.WatchReadiness(ctx)
		log.Info("gatewayd-public: database-backed compute gateway pool enabled", "restart_wait", cgp.readiness.wait)
		if internalTarget != "" {
			log.Warn("gatewayd-public: ignoring legacy FAAS_INTERNAL_TARGET because database discovery is enabled",
				"target", internalTarget)
		}
		// Workstream B / issue #1184 / Task #65: subscribe to
		// compute_node_changed pg_notify so a node drain /
		// activation / overlay-IP change refreshes the cached
		// endpoints within <500ms instead of waiting for the
		// 5s TTL to elapse. Mirrors gatewayd-internal's
		// nodecache.WatchEvictions pattern.
		if pool != nil {
			go cgp.WatchInvalidations(ctx, pool)
		}
		return cgp, nil
	case internalUpstreamStatic:
		parsedTarget, parseErr := url.Parse(internalTarget)
		if parseErr != nil || parsedTarget.Scheme != "tcp" || parsedTarget.Host == "" || parsedTarget.Path != "" {
			return nil, fmt.Errorf("gatewayd-public: FAAS_INTERNAL_TARGET must be tcp://host:port, got %q", internalTarget)
		}
		target.Host = parsedTarget.Host
		log.Info("gatewayd-public: split-box internal target", "target", internalTarget)
		return gateway.NewTCPDialer(parsedTarget.Host), nil
	default:
		return gateway.NewUnixSocketDialer(envOr("FAAS_INTERNAL_SOCKET", defaultInternalSocket)), nil
	}
}

const (
	internalGatewayHealthHost = "gatewayd-internal.faas"
	// defaultListenAddr is the loopback bind for the public listener.
	// Caddy (api.gregale.dev) reverse-proxies here.
	defaultListenAddr = "127.0.0.1:8080"
	// defaultInternalSocket is the unix socket gatewayd-public dials
	// to reach gatewayd-internal; the path lives under faas-vmmd's
	// /run/faas tmpfs (the SOLE RuntimeDirectory=faas).
	defaultInternalSocket = "/run/faas/gatewayd-internal.sock"
	// defaultPublicControlAddr is the loopback control plane
	// (/healthz, /readyz, /metrics). Pinned at :9092 per ADR-070
	// (Tier A7 edge split); the legacy gatewayd daemon owns :9090
	// and must not collide on the same node.
	defaultPublicControlAddr = "127.0.0.1:9092"
)

// gatewaydPublicCapCheck is the DEPLOY-1 / ADR-075 capdecl gate
// seam (review finding M2). It is a package-level var instead of
// a runDeps field because gatewayd-public has a single-file
// `run()` body with no DI struct to extend. Production leaves it
// nil → run() falls back to the live runtimecheck.MustCheckOnBoot
// call against /proc/self/status. Tests override it (typically
// with func() error { return nil }) so the test runner's
// capset doesn't fail the gate. The override is package-scoped,
// not exported, so cmd/gatewayd-public_test.go can swap it within
// a t.Cleanup.
var gatewaydPublicCapCheck func() error

// loadPublicStorageRegistry keeps customer object storage optional at the
// public edge. The systemd unit always advertises the canonical configuration
// path, including on installations where the feature has not been provisioned
// yet. A missing file therefore means "disabled"; an existing but unreadable
// or invalid file remains a fatal operator error.
func loadPublicStorageRegistry(getenv func(string) string) (*objectstorage.Registry, error) {
	path := strings.TrimSpace(getenv("FAAS_OBJECT_STORAGE_CONFIG"))
	if path == "" {
		return nil, nil
	}
	if _, err := os.Stat(path); err != nil { //nolint:forbidigo // Trusted operator path from the process environment.
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("object storage: inspect configuration: %w", err)
	}
	return objectstorage.LoadGateway(getenv)
}

func main() {
	wire.HandoffDaemon("gatewayd-public", run)
}

// run is the daemon entry point. It builds the listener stack,
// wires the readiness probe, and blocks on ctx cancellation.
func run(ctx context.Context, log *slog.Logger) error {
	// DEPLOY-1 / ADR-075 capdecl gate. gatewayd-public is
	// unprivileged — no Allow, no Deny. The plain-HTTP loopback
	// listener, the httpsec outer wrapper, the unix-socket
	// reverse-proxy to gatewayd-internal, and the Postgres
	// readiness ping all run inside the unit's systemd hardening
	// (NoNewPrivileges, ProtectSystem, PrivateTmp, etc.). Any
	// future cap_ add lands here, not in the unit file.
	//
	// Note (review finding M2): unlike the runDeps-shaped
	// daemons, gatewayd-public has a single-file `run()` body —
	// there is no test seam struct to extend. The
	// capCheck-style override lives in the cmd-level
	// helper below for tests that want to drive the body
	// without exercising the live /proc/self/status check.
	capCheck := gatewaydPublicCapCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}

	// Gate-B box-role gate. gatewayd-public is a control-plane
	// daemon — it refuses to start under RoleComputeOnly unless it
	// runs as a compute-node app edge (ADR-1343). The
	// role is set from FAAS_GATEWAYD_PUBLIC_ROLE at deploy time
	// (gatewayd-public has no config.go today; the env is the
	// only source); default is RoleSingleBox so single-box dev
	// boots unmoved. The gate runs before db.Open so a
	// misconfigured boot doesn't waste a Postgres connection.
	edgeMode, err := parsePublicEdgeMode(os.Getenv(publicEdgeModeEnv))
	if err != nil {
		return fmt.Errorf("gatewayd-public: %w", err)
	}
	if err := edgeMode.requireRole(role.FromConfig("", "FAAS_GATEWAYD_PUBLIC_ROLE")); err != nil {
		return err
	}
	if edgeMode == edgeModeCompute {
		if err := requireComputeEdgeConfig(os.Getenv); err != nil {
			return err
		}
		log.Info("gatewayd-public: compute-node app edge (ADR-1343)")
	}
	edgeTLS, err := edgeTLSConfigFromEnv(edgeMode, os.Getenv)
	if err != nil {
		return err
	}
	edgeRedirectAddr, err := edgeHTTPRedirectAddr(edgeTLS, os.Getenv)
	if err != nil {
		return err
	}
	edgeLimits, err := edgeClientLimitsFromEnv(edgeMode, os.Getenv)
	if err != nil {
		return err
	}
	if edgeTLS.direct() && !edgeLimits.on {
		log.Warn("gatewayd-public: the edge serves clients directly without per-address limits; set " + edgeClientLimitsEnv + "=1 (ADR-20261103163954 §4)")
	}
	// ADR-20261026100000: the platform, apps, deployment-preview and alias
	// domains. Only FAAS_APPS_DOMAIN set keeps the shared layout.
	domains, err := hostidentity.DomainsFromEnv(os.Getenv, hostidentity.DefaultAppsDomain, hostidentity.FileConfig{})
	if err != nil {
		return fmt.Errorf("gatewayd-public: %w", err)
	}
	hostidentity.Configure(domains)

	// Mega-PR-A (issue #911 / ADR-110 PR-1): capture FAAS_NODE_NAME
	// before any control-plane handshake so the boot log carries the
	// identity. gatewayd-public has no config.go today (env-only);
	// the systemd drop-in (deploy/ansible/roles/gatewayd_public_service/
	// files/faas-gatewayd-public.service.d/99-faas-node-name.conf) is
	// the only source. Empty + log.Info("legacy single-box") mirrors
	// the schedd owner-node line so an operator reading either journal
	// gets the same diagnostic shape.
	if nodeName := os.Getenv("FAAS_NODE_NAME"); nodeName != "" {
		log.Info("gatewayd-public owner node", "node_name", nodeName)
	} else {
		log.Info("gatewayd-public: legacy single-box (FAAS_NODE_NAME unset)")
	}

	log.Info("gatewayd-public: starting", "pid", os.Getpid())

	// Postgres — required for the readiness ping (no other PG
	// dependency: certsync leader election is gone in plain-HTTP
	// mode, the warm-hint mirror is owned by gatewayd-internal).
	pool, err := db.OpenWithAppName(ctx, "", "faas-gatewayd-public")
	if err != nil {
		return fmt.Errorf("gatewayd-public: open db: %w", err)
	}
	defer pool.Close()
	// pool.Close waits for every acquired connection, and the LISTEN
	// subscriptions below hold one until their context ends. The daemon
	// context ends only on SIGTERM, so a generation that handed off returned
	// from run and then hung in pool.Close for good, its pollers failing with
	// "closed pool" (#5709). Deferred after pool.Close, this runs first.
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	trafficRevocations, err := newPublicTrafficRevocationRegistry(ctx, pool)
	if err != nil {
		return fmt.Errorf("gatewayd-public: %w", err)
	}
	defer trafficRevocations.Close()
	go trafficRevocations.Run(ctx)
	// pgStore is the edge store: the queries gatewayd-public runs and
	// nothing else, so a store change elsewhere does not change this
	// daemon (docs/adr/20261021092138-edge-store-blast-radius.md).
	pgStore := state.NewEdgeStore(pool)
	tcpMetrics := tcpmetrics.New(prometheus.NewRegistry(), "gatewayd_public")
	// ADR-20261027090013 item 17: sandbox sessions' public TCP ports, once
	// the operator turns them on beside tcpd.
	var sandboxTCP sandboxtcp.Store
	if envBoolOr("FAAS_SANDBOX_TCPD_ENABLED", false) {
		// Only the two reads it makes, as with pgStore.
		sandboxTCP = agentstore.NewSandboxTCPEdgeStore(pool)
	}
	tcpStop, tcpDrain, err := startTCPIngress(ctx, log, pgStore, sandboxTCP, tcpMetrics)
	if err != nil {
		return err
	}
	defer tcpStop()
	udpMetrics := udpd.NewMetrics(prometheus.NewRegistry(), "gatewayd_public")
	udpStop, err := startUDPIngress(ctx, log, pgStore, udpMetrics)
	if err != nil {
		return err
	}
	defer udpStop()
	rawIngressDrain := func(drainCtx context.Context) error {
		udpStop()
		return tcpDrain(drainCtx)
	}
	publicStorageRegistry, err := loadPublicStorageRegistry(os.Getenv)
	if err != nil {
		return fmt.Errorf("gatewayd-public: load object storage: %w", err)
	}
	hstsFlag := runtimeconfig.NewBoolFlag(httpsec.HSTSEnabledFromEnv(hstsEnabledFromEnv))
	s3Flag := runtimeconfig.NewBoolFlag(false)
	tenantSurfacesFlag := runtimeconfig.NewBoolFlag(api.TenantSurfacesEnabled())
	productMCPFlag := runtimeconfig.NewBoolFlag(false)
	// The product_control flag, per app owner (ADR-20261223083954 am. 1).
	platformFlagSet := platformflags.NewSet(nil)
	httpsec.SetHSTSEnabled(hstsFlag.Load())
	// gatewayd-public owns the outer response headers, so it must consume the
	// same durable HSTS flag as apid and gatewayd-internal. This keeps a hot
	// operator change from producing different security headers at the edge.
	runtimeCtx, runtimeCancel := context.WithCancel(ctx)
	defer runtimeCancel()
	runtimeKeys, runtimeApply := runtimeconfig.WithPlatformFlags([]string{runtimeconfig.KeyHSTS, runtimeconfig.KeyS3, runtimeconfig.KeyTenantSurfaces, runtimeconfig.KeyProductControlCustomerMCP},
		func(ctx context.Context, key string, value json.RawMessage, _ int64) error {
			enabled, err := runtimeconfig.Bool(value)
			if err != nil {
				return err
			}
			if key == runtimeconfig.KeyHSTS {
				hstsFlag.Store(enabled)
				httpsec.SetHSTSEnabled(enabled)
			}
			if key == runtimeconfig.KeyS3 {
				s3Flag.Store(enabled)
			}
			if key == runtimeconfig.KeyTenantSurfaces {
				tenantSurfacesFlag.Store(enabled)
			}
			if key == runtimeconfig.KeyProductControlCustomerMCP {
				productMCPFlag.Store(enabled)
			}
			return nil
		}, platformFlagSet)
	// A product_control value this edge cannot apply leaves the previous one
	// in the set; the edge then lets the API decide (ADR-20261223083954 am. 1).
	var productControlStale atomic.Bool
	applyRuntime := func(ctx context.Context, key string, value json.RawMessage, version int64) error {
		err := runtimeApply(ctx, key, value, version)
		if key == platformflags.ConfigKey(platformflags.ProductControl) {
			productControlStale.Store(err != nil)
		}
		return err
	}
	watcher := runtimeconfig.New(pgStore, pool, runtimeKeys, applyRuntime, log)
	watcher.Daemon = "gatewayd-public" // ADR-1700 apply receipts
	if err := watcher.Reconcile(runtimeCtx); err != nil {
		log.Warn("gatewayd-public: initial runtime config reconcile failed", "err", err)
	}
	go func() {
		if err := watcher.Run(runtimeCtx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("gatewayd-public: runtime config watcher exited", "err", err)
		}
	}()

	// Tier A8 / ADR-083 wiring (code-review fix #2 + #3 + #5).
	// Built BEFORE the public listener so the in-flight tracker
	// can be hung off the listener's ConnState callback. The DNS
	// handoff subscribes to pg_notify compute_node_changed; the
	// standby warmup probes the local public listener on every
	// tick. Both block on ctx; both return nil on cancel.
	//
	// Sealed-secret seam (fix #3): the package-level
	// OpenBytesDNSProvider var in pkg/gateway starts out as
	// errSecretBoxUnconfigured. main.go reassigns it at startup
	// to a closure that loads host.age identities via
	// secretbox.LoadHostKeys (mirrors cmd/gatewayd-internal's
	// public_auth_unsealer.go). When FAAS_HOST_KEY_PATH is unset
	// the identity list is empty and the closure returns
	// errSecretBoxUnconfigured on first call — the right
	// behaviour (fail loud at the first DNS attempt, never
	// silently no-op).
	if hp := os.Getenv("FAAS_HOST_KEY_PATH"); hp != "" {
		identities, idErr := secretbox.LoadHostKeys(filepath.Dir(hp))
		if idErr != nil || len(identities) == 0 {
			errMsg := "<nil>"
			if idErr != nil {
				errMsg = idErr.Error()
			}
			log.Warn("gatewayd-public: load host identities for DNS token unseal; DNS_PROVIDER namespace unseal will fail at first call",
				"err", errMsg)
		}
		gateway.OpenBytesDNSProvider = func(sealed []byte) ([]byte, error) {
			if len(identities) == 0 {
				return nil, gateway.ErrSecretBoxUnconfigured
			}
			_, plaintext, err := secretbox.OpenBytesMulti(identities, sealed)
			if err != nil {
				return nil, fmt.Errorf("dns_provider unseal: %w", err)
			}
			return plaintext, nil
		}
	}
	inflight := gateway.NewConnStateTracker()

	// Reverse-proxy to gatewayd-internal. Same-box installs keep the unix
	// socket contract. Stable split-box control planes use the database-backed
	// compute gateway pool; FAAS_INTERNAL_TARGET remains a temporary legacy
	// fallback so an old box can converge without an outage.
	internalTarget := strings.TrimSpace(os.Getenv("FAAS_INTERNAL_TARGET"))
	computeDiscovery := strings.TrimSpace(os.Getenv("FAAS_COMPUTE_GATEWAY_DISCOVERY"))
	upstreamMode := selectInternalUpstreamMode(computeDiscovery, internalTarget)
	internalURL := &url.URL{Scheme: "http", Host: "gatewayd-internal"}
	var internalDialer gateway.InternalDialer
	edgeMetricsSet := newEdgeMetrics()
	edgeLimits.refused = edgeMetricsSet.refused
	edgeLimits.runOverload(ctx, edgeMetricsSet, log)
	// A dynamic dialer can pick a different upstream per request, so the
	// transport must not pool connections under the one logical URL.
	dynamicUpstream := upstreamMode == internalUpstreamDatabase
	// ADR-20261031105055: a compute edge may route each host to the node
	// that last served it. Off by default for a measured rollout.
	var placement *edgePlacement
	var lfd *localFirstDialer
	if edgeMode == edgeModeCompute {
		// ADR-1343: prefer this node's gatewayd-internal while it is healthy
		// and has active inventory membership, then use the compute pool.
		localDialer := gateway.NewUnixSocketDialer(envOr("FAAS_INTERNAL_SOCKET", defaultInternalSocket))
		cgp := newComputeGatewayPool(pgStore, log).(*computeGatewayPool).withRestartWait()
		go cgp.WatchReadiness(ctx)
		if pool != nil {
			go cgp.WatchInvalidations(ctx, pool)
		}
		// ADR-1343 §6: FAAS_NODE_NAME is the name vmmd registers this node
		// under (the shared node-name drop-in). That registry entry controls
		// when this edge may route to the local gateway.
		lfd = newLocalFirstDialer(localDialer, cgp, internalURL, edgeMetricsSet, log).
			withDrainWatch(strings.TrimSpace(os.Getenv("FAAS_NODE_NAME")), cgp)
		if envBoolOr(edgePlacementRoutingEnv, false) {
			placement = newEdgePlacement()
			if envBoolOr(edgePlacementNodeSetEnv, false) {
				placement.withNodeSet()
			}
			lfd.withPlacement(placement, cgp)
		}
		go lfd.run(ctx)
		internalDialer = lfd
		dynamicUpstream = true
		if upstreamMode != internalUpstreamUnix {
			log.Warn("gatewayd-public: compute edge ignores FAAS_COMPUTE_GATEWAY_DISCOVERY and FAAS_INTERNAL_TARGET")
		}
	} else {
		internalDialer, err = selectInternalDialer(ctx, upstreamMode, internalTarget, internalURL, pgStore, pool, log)
		if err != nil {
			return err
		}
	}
	// Issue #675: FAAS_INTERNAL_H2C toggles H2C (HTTP/2 cleartext) on
	// the public→internal hop. The unix SynthServer enables native H2C;
	// the split-box TCP listener uses the ordinary HTTP/1.1 server unless
	// an operator explicitly enables H2C after both ends are configured.
	// A compute edge can fall back to the TCP pool, so it defaults to off.
	h2cEnabled := envBoolOr("FAAS_INTERNAL_H2C", upstreamMode == internalUpstreamUnix && edgeMode != edgeModeCompute)
	// Require compute gateways' traffic security snapshots only while every
	// gateway this edge may dial stamps them; N-1 gateways do not (ADR-570).
	securityMembers := localTrafficSecurityMembers(os.Getenv("FAAS_NODE_NAME"))
	if dynamicUpstream {
		securityMembers = fleetTrafficSecurityMembers
	}
	trafficSecurityPeers := newTrafficSecurityPeers(ctx, pgStore, securityMembers, log)
	go trafficSecurityPeers.run(ctx)
	trustedIngressCIDRs, err := gateway.ParseTrustedIngressCIDRs(os.Getenv("FAAS_TRUSTED_INGRESS_CIDRS"))
	if err != nil {
		return fmt.Errorf("gatewayd-public: trusted ingress config: %w", err)
	}
	proxy := gateway.NewInternalReverseProxy(
		internalDialer,
		internalURL,
		log,
		h2cEnabled,
	).WithTrustedIngressCIDRs(trustedIngressCIDRs).WithTrafficRevocations(trafficRevocations).
		WithTrafficSecurityPeers(trafficSecurityPeers)
	proxy.AllowForwardedHTTP = envBoolOr("FAAS_GATEWAY_ALLOW_PLAIN_HTTP", false)
	// A dynamic dialer selects a different compute node per request. Do not
	// let the transport pool an idle connection under the single logical
	// gatewayd URL, otherwise a drained node could keep receiving traffic.
	if dynamicUpstream {
		if transport, ok := proxy.Transport.(*http.Transport); ok {
			transport.DisableKeepAlives = true
		}
	}
	// ADR-20261022184531 step 5: retry a response gatewayd-internal marked
	// not dispatched on another compute node. Off by default for a measured
	// rollout; safe beside N-1 gatewayd-internal, which never marks. It
	// needs a node-choosing dialer (the compute pool, or a compute edge's
	// local-first dialer).
	if placement != nil {
		proxy.WithEdgePlacement(placement)
	}
	if envBoolOr("FAAS_GATEWAY_WAKE_FAILOVER", false) {
		proxy.WithWakeFailover(gateway.NewWakeFailover(edgeMetricsSet.observeWakeFailover))
	}
	if err := configureRuntimeIngressProxy(proxy, pgStore, os.Getenv); err != nil {
		return err
	}
	// The pickers name the node before the transport looks for an idle
	// connection, so connections can stay alive per node without reaching a
	// drained node or a node a failover retry excluded. Off by default for a
	// measured rollout. The runtime ingress guard proves every connection
	// itself, so it keeps one connection per request.
	if dynamicUpstream && envBoolOr(internalKeepAlivePerNodeEnv, false) && !proxy.WithUpstreamKeepAlive() {
		log.Warn("gatewayd-public: " + internalKeepAlivePerNodeEnv + " ignored: this upstream cannot keep connections per node")
	}
	// ADR-20261110081523: requests to this node's gatewayd-internal in
	// binary HTTP, on per-node keep-alive's transport.
	if err := configureBinaryHop(proxy, lfd, edgeMetricsSet, os.Getenv, log); err != nil {
		return err
	}
	// Issue #587 / PR-A: per-request drain tracker shared between
	// the InternalReverseProxy and the control mux so every
	// ServeHTTP surface contributes to the same in-flight count.
	// gatewayd-public has no Handler (the public listener is just
	// a TLS-terminating reverse proxy) so the proxy is the
	// load-bearing entry point here. runDrain below consumes the
	// tracker to bound shutdown by known in-flight requests
	// instead of a hard wall-clock.
	drainTracker := drain.NewTracker()
	proxy.WithInFlightTracker(drainTracker)
	// Readiness follows both control-plane Postgres and the upstream path
	// that carries customer traffic. The dependency check uses the same
	// dialer as the reverse proxy and asks gatewayd-internal's lightweight
	// /healthz endpoint, so a listening-but-unresponsive socket stays
	// out of service.
	probe, pgProbeSig, pgStop := setupReadiness(ctx, pool, internalDialer, internalURL, log)
	defer pgStop()
	// gatewayMetrics is the gateway.Metrics bundle local to the
	// public daemon. The public daemon also owns wire.OpsMetrics;
	// both registries are mounted on the control mux below so the
	// drain histogram, in-flight gauge, and daemon-level telemetry
	// are available from the same /metrics endpoint.
	gatewayMetrics := gateway.NewMetrics()
	// ADR-127 PR-D: gatewayd-public keeps wire.OpsMetrics in a
	// separate registry from gateway.Metrics. The OTel span series
	// (gatewayd_public_otel_spans_ingested_total,
	// _otel_spans_truncated_total, _otel_auth_failures_total)
	// that need a separate registry so the §12 OTel spans
	// panel can scrape them. The OpsMetrics is mounted on the
	// control mux via ControlMuxWithExtra's extraGatherer
	// alongside the request-budget registry (PR-D code-review
	// #9 — both registries are combined into a
	// prometheus.Gatherers below).
	opsMetrics := wire.NewOpsMetrics("gatewayd_public")
	wire.BootStamps(ctx, "gatewayd-public", opsMetrics)
	wire.RegisterDefaultOps(opsMetrics)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(opsMetrics, pool)
	edgeCerts, err := startEdgeCertificates(ctx, edgeTLS, pool, probe, edgeMetricsSet.registry, log)
	if err != nil {
		return err
	}
	probe.SetReadyObserver(func(ready bool, reason string) {
		opsMetrics.MarkReady("gatewayd-public", ready, reason)
	})
	// The hop to gatewayd-internal carries no otelhttp.Transport. The proxy
	// injects the edge's span context itself (InternalReverseProxy), so
	// gateway.request stays on the edge's trace. The wrapper only added a
	// client span and, in otelhttp v0.72, built metric attribute sets on
	// every request even though no meter provider is installed: 47 µs of
	// the edge's 550 µs per 404 on gregale-compute-1 (2026-11-10).

	// ADR-093 / PR-B: end-to-end request budgets. The BudgetMiddleware
	// stamps a per-request deadline onto r.Context() before the proxy
	// forwards to gatewayd-internal, and writes a 504 RFC 7807
	// problem envelope if the budget fires. The metrics registry is
	// a fresh one (gatewayd-public's ControlMux today exposes no
	// default metrics — /metrics is empty unless we wire a
	// registry), and is plumbed into the control mux below so
	// /metrics scrapes both the budget histogram and the
	// exceeded-counter families alongside any future series.
	//
	// ADR-093 amendment: this daemon stamps a BACKSTOP, not a policy.
	//
	// gatewayd-public does not resolve the app, so it cannot see a
	// kind=budget rule. reqbudget derives a CHILD budget from
	// whatever is already on the context, so anything stamped here
	// becomes the parent of every downstream budget. The original
	// PR-B wiring used api.RequestBudgetDefault (3 s) alongside a
	// comment saying budgets "come from the edge-rule kind=budget
	// match (resolved deeper in the chain)" — but the deeper match
	// could then only tighten the 3 s it inherited, never widen it.
	// Measured with a 25 s rule confirmed applied on 713/1000
	// requests, upstream latency still capped at max 3121 ms.
	//
	// Every request this daemon forwards lands on a hop that stamps
	// its own authoritative budget: controlPlaneProxy routes apid
	// paths to apid (api.RequestBudgetApidDefault) and everything
	// else to gatewayd-internal, whose applyEdgeRuleBudget always
	// stamps (rule match, else plan default) and owns the 504 +
	// request_budget_exceeded envelope. So the edge defers to the
	// owner and keeps only the platform ceiling as a liveness guard
	// — a wedged downstream is still cut at CustomerRequestEnvelopeTimeout, so a
	// public connection can never be pinned indefinitely.
	//
	// This also subsumes the previous sync-invoke DefaultFor
	// carve-out, which returned exactly this value for the same
	// reason (apid owns its plan-aware wait).
	budgetReg := prometheus.NewRegistry()
	budgetMetrics, err := reqbudget.NewMetrics(budgetReg, "gateway")
	if err != nil {
		return fmt.Errorf("gatewayd-public: reqbudget metrics: %w", err)
	}
	budgetCfg, err := newForwardBudgetConfig(budgetMetrics, log)
	if err != nil {
		return fmt.Errorf("gatewayd-public: reqbudget middleware config: %w", err)
	}

	// Trace pipeline (issue #555 PR-2). Builds the in-memory ring,
	// wires the OTLP/HTTP exporter when OTEL_EXPORTER_OTLP_ENDPOINT
	// is set, and installs the GET /v1/traces/{trace_id} handler.
	// The trace setup is gatewayd-public's responsibility because
	// the ring is per-daemon (ADR-070 cross-box HA is N boxes each
	// with their own ring; the GET endpoint reaches this box only).
	traceSetup, err := gateway.InstallTracePipelineWithRegistry(ctx, "gatewayd-public", wire.Version, log, opsMetrics.Registry(), opsMetrics.MetricPrefix())
	if err != nil {
		return fmt.Errorf("gatewayd-public: trace setup: %w", err)
	}
	// traceHandler mounts under /v1/traces/ (the trace handler
	// reads the path suffix). Wrap the proxy in a mux that
	// routes /v1/traces/ to the handler and falls through to the
	// proxy for everything else.
	controlPlaneTarget := envOr("FAAS_CONTROL_PLANE_API_TARGET", "http://127.0.0.1:8081")
	controlPlaneHandler, err := newControlPlaneProxy(controlPlaneTarget, proxy, log, trustedIngressCIDRs...)
	if err != nil {
		return fmt.Errorf("gatewayd-public: control-plane API proxy: %w", err)
	}
	if cp, ok := controlPlaneHandler.(*controlPlaneProxy); ok {
		// ADR-20261223083954: a product app's domains serve its customer
		// MCP server at the path its catalog names.
		if cp.productMCP = newProductMCPRoutes(pgStore, log); cp.productMCP != nil {
			cp.productMCP.enabled = productMCPFlag.Load
			cp.productMCP.released = productControlReleased(platformFlagSet, productControlStale.Load)
		}
		// ADR-20261222164500 amendment 8: hosts that serve only a seller's
		// agents page.
		cp.agentPages = newAgentPageHosts(pgStore, log)
		cp.agentPages.refresh(ctx) // before the first request
		go cp.agentPages.run(ctx)
	}
	// ADR-1343 §2: a compute edge sends requests that need control-plane
	// credentials or sockets to the control plane's edge.
	var edgeForward http.Handler
	if edgeMode == edgeModeCompute {
		edgeForward, err = newControlPlaneForwarder(os.Getenv(publicEdgeControlPlaneTargetEnv), trustedIngressCIDRs, log)
		if err != nil {
			return fmt.Errorf("gatewayd-public: %w", err)
		}
		// ADR-20261103163954 §4: bounded however many clients send them.
		edgeForward = edgeLimits.forwards(edgeForward, trustedIngressCIDRs)
		if cp, ok := controlPlaneHandler.(*controlPlaneProxy); ok {
			cp.productMCPForward = edgeForward
			cp.agentPageForward = edgeForward
		}
	}
	traceMux := http.NewServeMux()
	var tenantRoot http.Handler
	installPublicStaticRoutes(traceMux, domains.Platform, func() http.Handler { return tenantRoot })
	traceMux.Handle("/v1/traces/", traceSetup.Handler)
	if edgeMode == edgeModeCompute {
		traceMux.Handle(otelTracesPath, edgeForward)
	}
	// ADR-127 PR-D: OTLP spans writer handler. Mounted on the
	// same traceMux so it shares the same drain tracker as
	// /v1/traces/ and the control proxy. Gated behind
	// FAAS_OTEL_SPANS_WRITER_ENABLED (default true); the dial
	// of the apid Auth service is only attempted when the
	// handler is enabled, so killing the env var is the
	// fail-closed kill-switch.
	if edgeMode != edgeModeCompute && envOr("FAAS_OTEL_SPANS_WRITER_ENABLED", "true") != "false" {
		authTarget := envOr("FAAS_APID_AUTH_SOCKET", "/run/faas/auth.sock")
		authCli, authErr := apidgrpc.DialAuth(ctx, authTarget, nil)
		if authErr != nil {
			return fmt.Errorf("gatewayd-public: dial apid auth at %q: %w", authTarget, authErr)
		}
		spansAcc := gateway.NewSpansAccumulator()
		otelHandler := gateway.NewOTelSpansHandler(gateway.OTelSpansHandlerConfig{
			AuthClient: authCli,
			Limiter:    peraccount.NewLimiter(),
			Acc:        spansAcc,
			Ops:        opsMetrics,
			Drain:      drainTracker,
		})
		traceMux.Handle("/v1/otel/v1/traces", otelHandler)

		// Stage 4 flush loop — drains the accumulator every
		// FAAS_OTEL_FLUSH_INTERVAL seconds (default 30s) and
		// ships each (trace_id, summary_json, account_id)
		// triple to apid's WriteSpansSummary RPC. The dial
		// is lazy: the loop is wired first, the actual
		// connection happens on the first flush.
		spansWriterTarget := envOr("FAAS_APID_OTEL_SPANS_WRITER_SOCKET", "/run/faas/otel_spans_writer.sock")
		spansWriterCli, spansWriterErr := apidgrpc.DialSpansWriter(ctx, spansWriterTarget, nil)
		if spansWriterErr != nil {
			return fmt.Errorf("gatewayd-public: dial apid spans writer at %q: %w", spansWriterTarget, spansWriterErr)
		}
		flushInterval := 30 * time.Second
		if v := os.Getenv("FAAS_OTEL_FLUSH_INTERVAL"); v != "" {
			if d, parseErr := time.ParseDuration(v); parseErr == nil && d > 0 {
				flushInterval = d
			}
		}
		go func() {
			err := spansAcc.RunFlushLoop(ctx, gateway.FlushLoopConfig{
				Interval: flushInterval,
				WriteFn: func(flushCtx context.Context, traceID string, summaryJSON []byte, accountID string) (string, int64, error) {
					return spansWriterCli.WriteSpansSummary(flushCtx, traceID, summaryJSON, accountID)
				},
				Log: slog.Default(),
				// PR-D code-review #5: per-trace truncation
				// applied at flush time, NOT per-POST at the
				// handler. The closure returns the plan's
				// DebugTelemetrySpansPerTrace ceiling
				// (Hobby=50 / Pro=200 / Scale=1000). The
				// handler already enforces the same cap as a
				// per-POST gate; the flush-time cap is the
				// memory bound the gateway needs across
				// chunked POSTs within one window.
				MaxSpansPerTrace: gateway.MaxSpansPerTraceForPlan,
				// PR-D code-review #5: fires once per bucket
				// the flush truncated. Drives the §12 metric
				// gatewayd_public_otel_spans_truncated_total.
				OnTruncated: func(traceID string) {
					opsMetrics.IncrementGatewaydPublicOtelSpansTruncated()
				},
			})
			if err != nil {
				log.Error("otel spans flush loop exited", "err", err)
			}
			_ = spansWriterCli.Close()
		}()
	}
	rootHandler := http.Handler(controlPlaneHandler)
	// Public-read host lookups run in front of every GET and HEAD; names this
	// edge never saw name an app spend a budget (ADR-20261103163954 §4).
	hostLookups := objectstorage.NewHostLookupBudget("gatewayd_public_object")
	opsMetrics.Registry().MustRegister(hostLookups.Collectors()...)
	// Every app slug and verified custom domain skips that budget, so after
	// a restart random names cannot starve real apps this edge has not yet
	// served.
	knownHosts := knownhosts.New(domains.Apps)
	hostLookups.Preload(knownHosts)
	go knownhosts.Run(runtimeCtx, knownHosts, pgStore, log)
	// Derived objects (ADR-20261207225454): the control-plane edge renders a
	// miss a public bucket's derive rule matches; a compute edge forwards it.
	deriveMetrics := objectstorage.NewDeriveMetrics()
	opsMetrics.Registry().MustRegister(deriveMetrics.Collectors()...)
	if edgeMode == edgeModeCompute {
		// Upload routes go to the control plane's edge: only apid resolves
		// their keys. Public bucket reads are served here once the node holds
		// the gateway credential (ADR-20261031122757 step 7), and forwarded
		// to the control plane's edge otherwise.
		var localReads http.Handler
		if publicStorageRegistry != nil {
			budget, err := computePublicReadBudget(os.Getenv, publicStorageRegistry)
			if err != nil {
				return fmt.Errorf("gatewayd-public: %w", err)
			}
			transfers := objectstorage.NewTransferLimiter(budget, "gatewayd_public_object")
			opsMetrics.Registry().MustRegister(transfers.Collectors()...)
			fenceOpen := startObjectStorageFence(runtimeCtx, pgStore, log)
			reads, stopReads := startPublicReadAdmitter(ctx, pgStore, publicStorageRegistry, opsMetrics.Registry(), log)
			defer stopReads()
			localReads, err = publicObjectReads(pgStore, publicStorageRegistry, reads, transfers, hostLookups, publicReadClientKey(trustedIngressCIDRs), func() bool { return s3Flag.Load() && fenceOpen() },
				tenantSurfacesFlag.Load, domains, controlPlaneHandler, &objectstorage.DeriveConfig{Rules: pgStore, Forward: edgeForward, Metrics: deriveMetrics}, log)
			if err != nil {
				return err
			}
			log.Info("gatewayd-public: public object reads served on this node", "max_bytes_per_second", budget)
		}
		rootHandler, err = computeEdgeRoot(controlPlaneHandler, edgeForward, localReads, pgStore, hostLookups, tenantSurfacesFlag.Load, domains, log)
		if err != nil {
			return fmt.Errorf("gatewayd-public: compute edge routes: %w", err)
		}
	} else if publicStorageRegistry != nil {
		// Public reads wait out the same restore fence as the S3 gateway
		// (ADR-20261025111015 amendment).
		fenceOpen := startObjectStorageFence(runtimeCtx, pgStore, log)
		// Upload keys are resolved by apid on its local auth socket (ADR
		// 20261029202403); this edge runs on the control plane.
		uploadAuth, dialErr := apidgrpc.DialAuth(ctx, envOr("FAAS_APID_AUTH_SOCKET", "/run/faas/auth.sock"), nil)
		if dialErr != nil {
			return fmt.Errorf("gatewayd-public: dial apid credential auth: %w", dialErr)
		}
		defer func() { _ = uploadAuth.Close() }()
		credentials := apidgrpc.CredentialLookup{Apid: uploadAuth, Fallback: pgStore, Log: log}
		// runDrain returns after the servers stop, so the last read-count
		// flush runs before the pool closes.
		reads, stopReads := startPublicReadAdmitter(ctx, pgStore, publicStorageRegistry, opsMetrics.Registry(), log)
		defer stopReads()
		rootHandler, err = publicObjectStorageRoot(pgStore, credentials, publicStorageRegistry, reads, hostLookups, publicReadClientKey(trustedIngressCIDRs), func() bool { return s3Flag.Load() && fenceOpen() },
			tenantSurfacesFlag.Load, domains, controlPlaneHandler, &objectstorage.DeriveConfig{Rules: pgStore, Store: pgStore, App: refuseComputePrivatePaths(controlPlaneHandler), Metrics: deriveMetrics}, log)
		if err != nil {
			return err
		}
	}
	// Outside both the control-plane proxy and the compute edge: neither may
	// forward gatewayd-internal's private paths for a public request.
	rootHandler = refuseComputePrivatePaths(rootHandler)
	if cp, ok := controlPlaneHandler.(*controlPlaneProxy); ok {
		// A page host serves none of its app's bucket files either.
		rootHandler = cp.agentPageFirst(rootHandler)
	}
	tenantRoot = rootHandler
	traceMux.Handle("/", rootHandler)

	// Public-facing handler: httpsec outer wrapper → budget middleware →
	// trace mux → internal proxy.
	// hstsFlag is seeded above and updated by the runtime-config watcher.
	// Issue #555 PR-3: otelhttp.NewHandler extracts W3C traceparent
	// from inbound headers and starts a server span per request; the
	// emitted spans flow into the TraceRing (PR-2) + OTLP exporter.
	// This wrap sits INSIDE httpsec.Security so the response headers
	// (HSTS, CSP nonce, etc.) don't show up as span attributes (the
	// OTel view is the request itself, not the security headers).
	//
	// ADR-093 / PR-B: budget middleware wraps the otel handler so the
	// budget deadline lands on the same ctx the OTel span reads. The
	// budget middleware writes the 504 problem when the inner chain
	// (proxy → gatewayd-internal) doesn't return in time, regardless
	// of where the slowness lives.
	edgeRoot := normalizeAppPaths(traceMux, domains.Platform)
	if edgeMode == edgeModeCompute {
		edgeRoot = appHostsOnly(edgeRoot, domains, edgeMetricsSet.misdirected)
	}
	publicHandler := budgetCfg.Middleware(otelhttp.NewHandler(
		trace.WithTraceIDHeader(edgeRoot), "gatewayd-public.handler"))
	// Stamp the request id before the budget middleware so a public-edge
	// timeout that fires before gatewayd-internal replies still carries the
	// same correlation id a CDN/Worker can preserve.
	publicHandler = gateway.RequestIDMiddleware(publicHandler)
	// ADR-830: forced headers on Gregale-owned hosts; on customer hosts the
	// platform values are defaults the proxy hop replaces with the app's.
	publicHandler = httpsec.ForSurface(
		func(r *http.Request) httpsec.Surface { return httpsec.ClassifyHostIn(r.Host, domains) },
		true, publicHandler)
	// An alias apps domain host becomes its canonical host here, before
	// host classification, routing and every host-keyed policy; in redirect
	// mode it is answered here and never reaches tenant code.
	publicHandler = aliasHosts(publicHandler, domains)
	if edgeMode == edgeModeCompute {
		// ADR-20261103163954 §4: inside cloudflareClientIP, so behind
		// Cloudflare the request rate counts against CF-Connecting-IP.
		publicHandler = edgeLimits.body(publicHandler)
		publicHandler = edgeLimits.hosts(publicHandler)
		publicHandler = edgeLimits.shed(publicHandler, trustedIngressCIDRs)
		publicHandler = edgeLimits.requests(publicHandler, trustedIngressCIDRs)
		// Outermost, so every layer below sees the canonical client address.
		publicHandler = cloudflareClientIP(publicHandler, trustedIngressCIDRs)
	}
	// Hunt 14 H14-56: outermost, so a refusal from any layer (app auth, rate
	// limits, the request budget, gatewayd-internal) reaches gRPC callers as a
	// gRPC status, while the layers below still record the HTTP status.
	publicHandler = grpcproblem.Middleware(publicHandler)
	// Outermost: a platform problem's 502/504 leaves as 503, which Cloudflare
	// passes through with its body (ADR-20261030115139). gRPC callers already
	// got their status above, on an HTTP 200.
	publicHandler = gateway.PlatformErrorStatus(publicHandler)

	// Control mux + listeners. Combine opsMetrics.Registry() with
	// budgetReg into a prometheus.Gatherers so /metrics exposes
	// BOTH the apid-wires-pr-D counters (otel_spans_*) AND the
	// request-budget histogram + exceeded-counter. The previous
	// wiring passed only opsMetrics.Registry() — budgetReg was
	// constructed at line 318 but never registered, silently
	// dropping gateway_request_budget_* from the scrape (PR-D
	// code-review #9; SLO blindness for the budget tier).
	// Pass drainTracker so every control request is counted
	// during graceful shutdown.
	tlsAskReg := prometheus.NewRegistry()
	controlMux := gateway.ControlMuxWithExtra(gatewayMetrics,
		prometheus.Gatherers{opsMetrics.Registry(), budgetReg, tcpMetrics.Registry(), udpMetrics.Registry(), tlsAskReg, edgeMetricsSet.registry, trafficSecurityPeers.registry},
		probe.ReadyFunc(), drainTracker)
	if dynamicUpstream {
		controlMux.HandleFunc("GET "+gatewayinventory.ControlPath, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set(gatewayinventory.Header, "1")
			w.WriteHeader(http.StatusNoContent)
		})
	}
	previewCerts, err := startPreviewCertificates(ctx, pool, tlsAskReg, log)
	if err != nil {
		return err
	}
	installOnDemandTLSAsk(controlMux, pgStore, domains, previewCerts, tlsAskReg, log)
	controlAddr := envOr("FAAS_PUBLIC_CONTROL_ADDR", defaultPublicControlAddr)
	listenAddr := envOr("FAAS_PUBLIC_LISTEN_ADDR", defaultListenAddr)
	// Multi-host safety cluster PR-8 (audit F8-A): in multi-host
	// posture (FAAS_NODE_NAME != ""), refuse to boot with the
	// loopback default — operator must explicitly set
	// FAAS_PUBLIC_LISTEN_ADDR / FAAS_PUBLIC_CONTROL_ADDR. Without
	// this gate, gatewayd-public binds 127.0.0.1 on a multi-box
	// node and serves nothing; the LB can't reach it, traffic
	// disappears. PR-9 emits the env vars from the manifest
	// renderer so the box never reaches this error in a
	// correctly bootstrapped fleet; this is the backstop.
	if err := requirePublicBindInMultiHost(); err != nil {
		return fmt.Errorf("gatewayd-public: multi-host bind check failed: %w", err)
	}
	publicSrv, controlSrv := buildServers(listenAddr, controlAddr, publicHandler, controlMux)
	edgeObserver, err := prepareRuntimePublicEdgeObserver(ctx, proxy, pgStore, publicEdgeConfig(upstreamMode, h2cEnabled, listenAddr, trustedIngressCIDRs, os.Getenv), os.Getenv, log)
	if err != nil {
		return err
	}
	publicSrv.Handler = ingress.WrapPublicIdentity(publicSrv.Handler, edgeObserver.identityHandler())
	publicSrv.Handler = ingress.WrapNativePublicIdentity(publicSrv.Handler, edgeObserver.nativeIdentityHandler())
	defer edgeObserver.attach(ctx, publicSrv)()
	// Tier A8 / ADR-083 (code-review fix #5): hook the public
	// listener's ConnState to the in-flight tracker so the
	// DNSHandoff orchestrator can wait for in-flight to reach
	// zero on drain. The control listener doesn't drain — it
	// only serves /healthz, /readyz, /metrics — so it's not
	// counted.
	publicSrv.ConnState = inflight.ConnState
	edgeTLSErrors := edgeTLS.attach(publicSrv, log, edgeMetricsSet.tlsHandshakeFailures)

	// Tier A8 / ADR-083 (code-review fix #2 + #6): start the
	// DNSHandoff subscriber and the StandbyWarmup loop. Both are
	// gated on the FAAS_DNS_PROVIDER and FAAS_STANDBY_WARMUP_ENABLED
	// knobs and both return nil on ctx cancellation. The DNSHandoff
	// is skipped when no store is wired (the dev single-box path).
	// The DNS hand-off subscriber and standby warm-up speak for this node's
	// edge; a two-generation hand-off ends them here and the successor runs
	// them (ADR-1736).
	handoffCtx, endHandoffWork := context.WithCancel(ctx)
	defer endHandoffWork()
	if err := startHAComponents(handoffCtx, log, pool, pgStore, inflight, envOr("FAAS_NODE_NAME", ""), envOr("FAAS_NODE_PUBLIC_IP", listenAddr), opsMetrics); err != nil {
		return err
	}
	// Claim every listening socket before reporting ready: a hand-off
	// successor's readiness closes the sockets its predecessor passed that
	// nothing has claimed, and binding one of those addresses afterwards
	// fails while the predecessor still holds it.
	listeners, err := openEdgeListeners(publicSrv.Addr, strings.TrimSpace(os.Getenv(publicPrivateListenEnv)), controlSrv.Addr)
	if err != nil {
		return err
	}
	if edgeTLS.enabled() {
		appHost := func(name string) bool { return isAppHost(name, domains) }
		if listeners.tls, err = openEdgeTLSListener(ctx, edgeTLS, appHost, edgeCerts, edgeLimits, edgeTLSErrors.handshakeFailed); err != nil {
			listeners.close()
			return err
		}
	}
	// ADR-20261127170000: plain HTTP on the entry addresses is redirected.
	stopRedirect, err := startEdgeHTTPRedirect(ctx, edgeRedirectAddr, domains.Platform, log)
	if err != nil {
		listeners.close()
		return err
	}
	defer stopRedirect()
	notifyStop := wire.NotifyReadyWhen(ctx, probe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, wire.NewLiveness(), opsMetrics, log)()

	// Drain orchestration.
	checks := handoffChecks(publicSrv.Addr, controlSrv.Addr, edgeMode == edgeModeCompute)
	if err := runDrain(ctx, log, publicSrv, controlSrv, listeners, pgProbeSig, pgStop, traceSetup, drainTracker, gatewayMetrics, rawIngressDrain, endHandoffWork, checks); err != nil {
		return err
	}
	return nil
}

// installPublicStaticRoutes mounts anonymous edge metadata before the
// catch-all control-plane proxy. Both documents describe Gregale, so they are
// served on platform hosts only (ADR-480): on an app or customer domain the
// path belongs to the app — an MCP server that is its own authorization
// server must publish its own RFC 8414 metadata, and RFC 9116 security.txt is
// per origin. tenant resolves the handler that serves those hosts; it is a
// func because the catch-all is built after these routes are mounted.
func installPublicStaticRoutes(mux *http.ServeMux, platformDomain string, tenant func() http.Handler) {
	mux.Handle("/.well-known/security.txt", platformHostOnly(securitytxt.Handler(), platformDomain, tenant))
	mux.Handle(oauthmetadata.Path, platformHostOnly(oauthmetadata.Handler(), platformDomain, tenant))
}

// normalizeAppPaths gives an app host's request the path the gateway routes and
// forwards (ADR-20261108100000) before next, a http.ServeMux, can answer
// /a//b with a 307 to /a/b: that redirect ran before edge rules and the app,
// and broke clients that do not follow one on POST (prod hunt r166). Every
// check on this edge therefore still sees the cleaned path. Platform hosts
// keep the redirect.
//
// Only the escaped path is cleaned, as the mux's redirect did: an encoded
// dot segment or slash stays as sent, for the WAF's traversal signatures and
// for bucket keys that hold "//".
func normalizeAppPaths(next http.Handler, platformDomain string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL != nil && r.Method != http.MethodConnect && !apid.IsPlatformHost(r.Host, platformDomain) {
			escaped := r.URL.EscapedPath()
			if cleaned := api.NormalizeEdgeRequestPath(escaped); cleaned != escaped {
				if path, err := url.PathUnescape(cleaned); err == nil {
					clone, target := *r, *r.URL
					target.Path, target.RawPath = path, cleaned
					clone.URL = &target
					r = &clone
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// platformHostOnly serves platform on platform hosts and hands every other
// Host to the tenant handler (404 when none is wired yet).
func platformHostOnly(platform http.Handler, platformDomain string, tenant func() http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if apid.IsPlatformHost(r.Host, platformDomain) {
			platform.ServeHTTP(w, r)
			return
		}
		if next := tenant(); next != nil {
			next.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
}

// setupReadiness builds the probe with checks for Postgres and the
// gatewayd-internal upstream. The returned stopper is idempotent and
// stops every background check used by the probe.
func setupReadiness(ctx context.Context, pool *pgxpool.Pool, internalDialer gateway.InternalDialer, internalTarget *url.URL, log *slog.Logger) (*gateway.ReadyzProbe, *gateway.ReadySignal, func()) {
	probe := &gateway.ReadyzProbe{}
	var pgSig *gateway.ReadySignal
	var pgStop func()
	if pool != nil {
		pgSig, pgStop = gateway.NewPGPingSignal(ctx, pool, 5*time.Second)
		probe.RegisterSignal(pgSig)
	} else {
		pgSig = probe.Register()
		pgSig.Set(false, "pg pool unavailable")
		pgStop = func() {}
	}
	internalSig, internalStop := gateway.NewDependencySignal(ctx, "gatewayd-internal", 5*time.Second, func(checkCtx context.Context) error {
		return checkInternalGateway(checkCtx, internalDialer, internalTarget)
	})
	probe.RegisterSignal(internalSig)
	_ = log
	return probe, pgSig, func() {
		internalStop()
		pgStop()
	}
}

// checkInternalGateway performs a bounded HTTP/1.1 health request over the
// exact InternalDialer used by the reverse proxy. Internal listeners support
// HTTP/1.1 alongside H2C, so this probe works for unix sockets, static TCP
// targets, and the database-backed compute gateway pool alike.
func checkInternalGateway(ctx context.Context, dialer gateway.InternalDialer, target *url.URL) error {
	if dialer == nil {
		return errors.New("internal dialer unavailable")
	}
	if target == nil {
		return errors.New("internal target unavailable")
	}
	conn, err := dialer.DialContext(ctx, target.String())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	probeURL := *target
	probeURL.Path = "/healthz"
	probeURL.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL.String(), nil)
	if err != nil {
		return err
	}
	// The internal listener also serves app traffic. Pin a private Host so its
	// health route cannot be confused with an app's configured /healthz path.
	req.Host = internalGatewayHealthHost
	req.Header.Set("Connection", "close")
	if err := req.Write(conn); err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %s", resp.Status)
	}
	return nil
}

// buildServers constructs the plain-HTTP public + loopback control
// servers. Both pin MaxHeaderBytes to api.DefaultMaxHeaderBytes (1 MiB)
// so a future stdlib default change cannot widen the attack surface
// on this listener; the value mirrors stdlib's historical 1 MiB ceiling.
//
// Knob set (ADR-122 post-merge audit, issue #995 closure):
//
//   - publicSrv (customer-facing TLS edge): RHT=10s + RT/WT sized to the
//     maximum supported upload plus guest execution +
//     IT=120s + MHB=1 MiB. RT/WT match the customer-facing values from
//     ADR-121 (kept narrower than the metrics variant because
//     customer-facing requests are larger than scrapes). IT=120s
//     matches apid's customer-facing listener at cmd/apid/main.go:452
//     (APIDIdleTimeoutSecondsDefault=120) — closes the keep-alive
//     ceiling that was previously unbounded on the edge.
//   - controlSrv (loopback :9092 healthz/readyz/metrics): the canonical
//     metrics variant (RHT=10s + RT=10s + WT=10s + IT=60s + MHB=1 MiB)
//     from pkg/api/limits.go::Metrics*SecondsDefault. RHT is bumped from
//     the pre-amendment 5s to 10s for consistency with the rest of the
//     canonical surface; the loopback bind keeps the listener under the
//     ADR-122 metrics shape regardless of which routes it grows.
func buildServers(listenAddr, controlAddr string, publicHandler http.Handler, controlMux *http.ServeMux) (*http.Server, *http.Server) {
	publicSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           trace.HTTPHandler("gatewayd-public", publicHandler),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       api.CustomerRequestEnvelopeTimeout,
		WriteTimeout:      api.CustomerRequestEnvelopeTimeout,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    api.DefaultMaxHeaderBytes,
	}
	// The public edge sends gRPC over HTTP/2 with prior knowledge (h2c)
	// once it opts in (faas_public_edge_grpc_h2c), so bidirectional streams
	// work end to end; every other request keeps HTTP/1.1 on the same
	// loopback listener. Accepting h2c first lets that opt-in follow this
	// release without an older edge ever sending a preface we cannot read.
	publicSrv.Protocols = new(http.Protocols)
	publicSrv.Protocols.SetHTTP1(true)
	publicSrv.Protocols.SetUnencryptedHTTP2(true)
	controlSrv := &http.Server{
		Addr:              controlAddr,
		Handler:           trace.HTTPHandler("gatewayd-public-control", controlMux),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Duration(api.MetricsReadTimeoutSecondsDefault) * time.Second,
		WriteTimeout:      time.Duration(api.MetricsWriteTimeoutSecondsDefault) * time.Second,
		IdleTimeout:       time.Duration(api.MetricsIdleTimeoutSecondsDefault) * time.Second,
		MaxHeaderBytes:    int(api.DefaultMaxHeaderBytes),
	}
	return publicSrv, controlSrv
}

// runDrain blocks on SIGTERM or a listener error. On SIGTERM it flips
// /readyz probes to not-ready and immediately starts a bounded graceful
// shutdown. The systemd-owned public socket remains open while this process's
// duplicate listener closes, so new connections queue for the replacement
// process instead of extending the old process's drain.
//
// The order matches the ADR-068 spec:
//
//  1. SIGTERM → flip probe bits to false. /readyz=503 immediately.
//  2. Stop the PG ping signal so a wedged connection cannot make the
//     readiness probe healthy again during the drain.
//  3. Shutdown the public server and stop raw-TCP accepts, then the control
//     server, inside one GatewayDrainGraceSeconds budget. Closing the public
//     listeners first prevents new traffic from racing the in-flight barrier.
//  4. Wait for tracked requests and hijacked streams within the remainder of
//     that same budget. A second SIGTERM cancels the drain immediately.
//  5. The caller's deferred pgStop runs again as an idempotent safety net.
//
// listeners.private, when set, is a second listener for publicSrv on the
// control plane's private address (ADR-1343 §2): compute-node edges forward
// credential-bound requests there. It shares publicSrv, so Shutdown closes and
// drains it with the public listener. listeners.tls, a compute edge's public
// TLS listener (ADR-20261102081618), shares publicSrv the same way.
func runDrain(ctx context.Context, log *slog.Logger, publicSrv, controlSrv *http.Server, listeners edgeListeners, pgProbeSig *gateway.ReadySignal, pgStop func(), traceSetup *gateway.TraceSetup, drainTracker *drain.Tracker, gMetrics *gateway.Metrics, tcpDrain func(context.Context) error, endHandoffWork func(), checks []wire.HandoffCheck) error {
	drainCtx, cancelDrain := context.WithCancel(context.Background())
	defer cancelDrain()
	forceCtx, forceCancel := context.WithCancel(context.WithoutCancel(ctx))
	defer forceCancel()
	drainComplete := make(chan struct{})
	defer close(drainComplete)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case <-sigCh:
		case <-drainComplete:
			return
		}
		log.Info("gatewayd-public: SIGTERM received; draining")
		pgProbeSig.Set(false, "draining")
		// Stop the PG ping signal BEFORE shutting down so the
		// probe stays 503 during the entire drain. The PG signal
		// goroutine may otherwise be stuck in pool.Ping and add
		// up to every/2 to the drain time.
		pgStop()
		cancelDrain()
		// A second signal is the operator's force-stop request. Cancel the
		// shared shutdown context so Shutdown and Tracker.Drain both exit.
		select {
		case <-sigCh:
			log.Warn("gatewayd-public: second SIGTERM received; forcing shutdown")
			forceCancel()
		case <-drainComplete:
		}
	}()

	// Start the listeners. The drain lets connections accepted just before
	// shutdown deliver their requests instead of being closed unanswered.
	publicDrain := wire.NewHTTPDrain(publicSrv)
	errc := make(chan error, 4)
	if listeners.private != nil {
		go func() {
			log.Info("gatewayd-public: private listening for compute edges", "addr", listeners.private.Addr().String())
			if err := publicDrain.ServeErr(publicSrv.Serve(publicDrain.Listener(listeners.private))); err != nil {
				errc <- err
			}
		}()
	}
	if listeners.tls != nil {
		go func() {
			log.Info("gatewayd-public: edge TLS listening", "addr", listeners.tls.Addr().String())
			if err := publicDrain.ServeErr(publicSrv.Serve(publicDrain.Listener(listeners.tls))); err != nil {
				errc <- err
			}
		}()
	}
	go func() {
		log.Info("gatewayd-public: public listening", "addr", publicSrv.Addr)
		if err := publicDrain.ServeErr(publicSrv.Serve(publicDrain.Listener(listeners.public))); err != nil {
			errc <- err
		}
	}()
	go func() {
		log.Info("gatewayd-public: control listening", "addr", controlSrv.Addr)
		if err := controlSrv.Serve(listeners.control); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	handoffs := wire.HandoffRequests(forceCtx)
	for {
		select {
		case <-drainCtx.Done():
			log.Info("gatewayd-public: shutting down")
		case err := <-errc:
			return err
		case <-handoffs:
			// The successor takes traffic only after it passed this
			// generation's pre-traffic checks (handoff_checks.go).
			if _, err := wire.Handoff(forceCtx, wire.HandoffOptions{Log: log, Checks: checks}); err != nil {
				log.Warn("gatewayd-public: hand-off failed; this generation keeps serving", "err", err)
				continue
			}
			// The successor serves new connections; finish what this
			// generation holds, including requests and streams that outlive
			// a restart's grace (ADR-1736).
			if endHandoffWork != nil {
				endHandoffWork()
			}
			return drainOldGeneration(forceCtx, drainCtx, log, publicSrv, publicDrain, controlSrv, drainTracker, gMetrics, tcpDrain)
		}
		break
	}
	grace := time.Duration(api.GatewayDrainGraceSeconds) * time.Second
	if err := shutdownGatewayServers(forceCtx, log, publicSrv, publicDrain, controlSrv, drainTracker, gMetrics, grace, tcpDrain, nil); err != nil {
		return err
	}
	// Flush any in-flight spans from the BatchSpanProcessor. forceCtx is
	// independent of wire.Daemon's first-signal cancellation, but a second
	// signal still cuts this best-effort flush short.
	if traceSetup != nil {
		flushCtx, cancel := context.WithTimeout(forceCtx, 5*time.Second)
		if err := traceSetup.Shutdown(flushCtx); err != nil {
			log.Warn("gatewayd-public: trace shutdown", "err", err)
		}
		cancel()
	}
	return nil
}

// drainOldGeneration finishes this generation's requests after a hand-off,
// for up to api.HandoffDrainMaxSeconds. SSE and WebSocket sessions end one
// restart grace before that bound so their clients reconnect cleanly. A
// SIGTERM (the unit is stopping, or a newer hand-off) ends them at once and
// allows one more restart grace.
func drainOldGeneration(forceCtx, stopping context.Context, log *slog.Logger, publicSrv *http.Server, publicDrain *wire.HTTPDrain, controlSrv *http.Server, drainTracker *drain.Tracker, gMetrics *gateway.Metrics, tcpDrain func(context.Context) error) error {
	maxDrain := time.Duration(api.HandoffDrainMaxSeconds) * time.Second
	grace := time.Duration(api.GatewayDrainGraceSeconds) * time.Second
	ctx, cancel := context.WithCancel(forceCtx)
	defer cancel()
	endStreams := make(chan struct{})
	var endOnce sync.Once
	end := func() { endOnce.Do(func() { close(endStreams) }) }
	streamsTimer := time.AfterFunc(maxDrain-grace, end)
	defer streamsTimer.Stop()
	go func() {
		select {
		case <-stopping.Done():
			log.Info("gatewayd-public: old generation asked to stop; ending its streams")
			end()
			time.AfterFunc(grace, cancel)
		case <-ctx.Done():
		}
	}()
	// The successor answers probes and /metrics from now on; scrapes split
	// across two generations would make every counter jump.
	controlCtx, controlCancel := context.WithTimeout(ctx, 5*time.Second)
	if err := controlSrv.Shutdown(controlCtx); err != nil {
		log.Warn("gatewayd-public: old generation control Shutdown", "err", err)
	}
	controlCancel()
	return shutdownGatewayServers(ctx, log, publicSrv, publicDrain, controlSrv, drainTracker, gMetrics, maxDrain, tcpDrain, endStreams)
}

// shutdownGatewayServers closes both listeners before arming the request
// barrier. http.Server.Shutdown waits for ordinary HTTP handlers; Tracker then
// covers anything outside that envelope, notably hijacked stream pumps. The
// optional raw-TCP drain uses the same context so every phase shares one
// deadline; an idle gateway exits immediately and a busy gateway cannot
// accidentally spend the full grace budget twice.
func shutdownGatewayServers(ctx context.Context, log *slog.Logger, publicSrv *http.Server, publicDrain *wire.HTTPDrain, controlSrv *http.Server, drainTracker *drain.Tracker, gMetrics *gateway.Metrics, grace time.Duration, tcpDrain func(context.Context) error, endStreams <-chan struct{}) error {
	if grace <= 0 {
		grace = drain.DrainGrace
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, grace)
	defer cancel()
	drainStart := time.Now()
	if drainTracker != nil {
		// SSE and WebSocket clients reconnect. A restart ends them now so
		// the replacement waiting on the socket can start sooner; a
		// hand-off's old generation keeps them until endStreams fires.
		if endStreams == nil {
			drainTracker.BeginShutdown()
		} else {
			go func() {
				select {
				case <-endStreams:
					drainTracker.BeginShutdown()
				case <-shutdownCtx.Done():
				}
			}()
		}
	}

	var shutdownErr error
	stopPublic := publicSrv.Shutdown
	if publicDrain != nil {
		stopPublic = func(ctx context.Context) error { return publicDrain.Shutdown(ctx, publicSrv) }
	}
	// Every listener stops at once: raw TCP and UDP ingress must not keep
	// accepting while the HTTP drain waits for its slowest request, which
	// after a hand-off can be many minutes.
	var tcpErr error
	tcpDone := make(chan struct{})
	go func() {
		defer close(tcpDone)
		if tcpDrain != nil {
			tcpErr = tcpDrain(shutdownCtx)
		}
	}()
	if err := stopPublic(shutdownCtx); err != nil {
		log.Warn("gatewayd-public: public Shutdown", "err", err)
		shutdownErr = fmt.Errorf("gatewayd-public: public shutdown: %w", err)
	}
	<-tcpDone
	if tcpErr != nil {
		log.Warn("gatewayd-public: TCP drain", "err", tcpErr)
		if shutdownErr == nil {
			shutdownErr = fmt.Errorf("gatewayd-public: TCP drain: %w", tcpErr)
		}
	}
	if err := controlSrv.Shutdown(shutdownCtx); err != nil {
		log.Warn("gatewayd-public: control Shutdown", "err", err)
		if shutdownErr == nil {
			shutdownErr = fmt.Errorf("gatewayd-public: control shutdown: %w", err)
		}
	}

	if drainTracker != nil {
		outcome, drainErr := drainTracker.Drain(shutdownCtx, grace)
		drainElapsed := time.Since(drainStart).Seconds()
		observedOutcome := outcome
		if shutdownErr != nil && outcome == drain.OutcomeClean {
			observedOutcome = drain.OutcomeDeadlineExceeded
			if errors.Is(shutdownErr, context.Canceled) {
				observedOutcome = drain.OutcomeCancelled
			}
		}
		if gMetrics != nil {
			gMetrics.ObserveDrainWait("gatewayd-public", string(observedOutcome), drainElapsed)
		}
		if drainErr != nil {
			log.Warn("gatewayd-public: drain exited non-clean",
				"outcome", string(outcome),
				"max_inflight", drainTracker.MaxInflight(),
				"err", drainErr)
			return drainErr
		}
		if outcome != drain.OutcomeClean {
			log.Warn("gatewayd-public: drain exited non-clean",
				"outcome", string(outcome),
				"max_inflight", drainTracker.MaxInflight())
			return fmt.Errorf("gatewayd-public: drain exited %s", outcome)
		}
	}
	return shutdownErr
}

// publicListener consumes the single socket passed by
// faas-gatewayd-public.socket. systemd keeps the listening socket open across
// a service restart: the old process drains accepted connections while new
// connections wait in the kernel backlog for the replacement. Local/dev runs
// without LISTEN_PID/LISTEN_FDS retain the normal net.Listen path.
//
// edgeListeners are gatewayd-public's listening sockets, opened before the
// daemon reports ready. private is nil when no private address is set.
type edgeListeners struct {
	public, private, control net.Listener
	// tls is a compute edge's public TLS listener (ADR-20261102081618), nil
	// while it is off. It serves the public handler.
	tls net.Listener
}

func (l edgeListeners) close() {
	for _, ln := range []net.Listener{l.public, l.private, l.control, l.tls} {
		if ln != nil {
			_ = ln.Close()
		}
	}
}

// openEdgeListeners opens the public, optional private and control listeners,
// claiming any socket a hand-off predecessor passed for them. On error it
// closes the ones it already opened.
func openEdgeListeners(publicAddr, privateAddr, controlAddr string) (edgeListeners, error) {
	var l edgeListeners
	var err error
	closeAll := func() {
		for _, ln := range []net.Listener{l.public, l.private, l.control} {
			if ln != nil {
				_ = ln.Close()
			}
		}
	}
	if privateAddr != "" {
		if l.private, err = wire.ListenInherited("tcp", privateAddr); err != nil {
			return edgeListeners{}, fmt.Errorf("gatewayd-public: listen private %s: %w", privateAddr, err)
		}
	}
	if l.public, err = publicListener(publicAddr); err != nil {
		closeAll()
		return edgeListeners{}, fmt.Errorf("gatewayd-public: listen %s: %w", publicAddr, err)
	}
	if l.control, err = wire.ListenInherited("tcp", controlAddr); err != nil {
		closeAll()
		return edgeListeners{}, fmt.Errorf("gatewayd-public: listen control %s: %w", controlAddr, err)
	}
	return l, nil
}

// Issue #607 / ADR-068: this closes the remaining connection-refused window
// between the existing Caddy edge and gatewayd-public's graceful drain.
func publicListener(addr string) (net.Listener, error) {
	pidValue, hasPID := os.LookupEnv("LISTEN_PID")
	fdsValue, hasFDs := os.LookupEnv("LISTEN_FDS")
	if !hasPID && !hasFDs {
		// No systemd socket: a hand-off successor claims the socket its
		// predecessor passed, and a development run binds one.
		return wire.ListenInherited("tcp", addr)
	}
	if !hasPID || !hasFDs {
		return nil, errors.New("gatewayd-public: incomplete systemd socket activation environment")
	}
	if pidValue != fmt.Sprint(os.Getpid()) {
		// systemd's activation contract says a mismatched PID belongs to an
		// ancestor and must be ignored rather than consuming its descriptor.
		return net.Listen("tcp", addr)
	}
	if fdsValue != "1" {
		return nil, fmt.Errorf("gatewayd-public: LISTEN_FDS=%s, want exactly 1", fdsValue)
	}
	if names := os.Getenv("LISTEN_FDNAMES"); names != "" && names != "public" {
		return nil, fmt.Errorf("gatewayd-public: LISTEN_FDNAMES=%q, want public", names)
	}

	file := os.NewFile(uintptr(3), "faas-gatewayd-public.socket")
	if file == nil {
		return nil, errors.New("gatewayd-public: systemd listener fd 3 is unavailable")
	}
	listener, err := activatedListener(file, addr)
	_ = file.Close()
	if err != nil {
		return nil, err
	}
	// Do not leak the activation contract to any helper process spawned after
	// startup; the descriptor returned by FileListener is close-on-exec.
	_ = os.Unsetenv("LISTEN_PID")
	_ = os.Unsetenv("LISTEN_FDS")
	_ = os.Unsetenv("LISTEN_FDNAMES")

	wire.Share(listener) // a hand-off passes it to the successor
	return listener, nil
}

func activatedListener(file *os.File, addr string) (net.Listener, error) {
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, fmt.Errorf("gatewayd-public: consume systemd listener: %w", err)
	}
	want, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("gatewayd-public: resolve configured listener: %w", err)
	}
	got, ok := listener.Addr().(*net.TCPAddr)
	if !ok || got.Port != want.Port || !got.IP.Equal(want.IP) {
		_ = listener.Close()
		return nil, fmt.Errorf("gatewayd-public: activated listener is %s, want %s", listener.Addr(), want)
	}
	return listener, nil
}

// envOr is the canonical env-override helper (per cmd/gatewayd/main.go).
// Empty env falls back to `def`. Use os.LookupEnv directly when the
// caller needs to distinguish unset from empty (the empty=skip
// pattern; see FAAS_APID_METRICS_ADDR memory note).
func envOr(envKey, def string) string {
	if v := os.Getenv(envKey); v != "" {
		return v
	}
	return def
}

// requirePublicBindInMultiHost enforces the multi-host safety
// cluster PR-8 (audit F8-A) invariant: when the operator has
// configured a node name (FAAS_NODE_NAME != "" — the multi-box
// posture signal) AND the listen addr is the loopback default
// the daemon would otherwise bind silently on a multi-box node,
// refuse to boot with a loud error. Single-box installs leave
// FAAS_NODE_NAME unset and the check falls through.
//
// The "explicit env override" branch is the escape hatch: an
// operator who really does want the loopback bind (a node
// behind an external LB, a smoke-test box) sets
// FAAS_PUBLIC_LISTEN_ADDR explicitly. The os.LookupEnv check
// distinguishes "unset → default → would loopback" from
// "explicitly set to loopback" — the latter is allowed.
//
// The companion check for FAAS_PUBLIC_CONTROL_ADDR mirrors this
// shape; the control listener serves /healthz, /readyz, /metrics,
// but a loopback control bind on a multi-box node is also a
// misconfiguration (no operator-side prometheus / kube-probe
// can reach it).
func requirePublicBindInMultiHost() error {
	nodeName := os.Getenv("FAAS_NODE_NAME")
	if nodeName == "" {
		return nil // single-box posture; loopback is correct.
	}

	// Listen addr: distinguish unset (default → loopback) from
	// explicitly set (operator override). The set-to-loopback
	// case is permitted (escape hatch).
	if _, explicit := os.LookupEnv("FAAS_PUBLIC_LISTEN_ADDR"); !explicit {
		// Default would be the loopback bind. Refuse.
		return fmt.Errorf(
			"gatewayd-public: FAAS_NODE_NAME=%q indicates multi-host posture, but "+
				"FAAS_PUBLIC_LISTEN_ADDR is unset and the default %q would loopback on this box. "+
				"Set FAAS_PUBLIC_LISTEN_ADDR to a reachable host:port (e.g. 0.0.0.0:443 or "+
				"the node's public IP) and ensure TLS termination is wired upstream. "+
				"See docs/adr/126-public-bind-multi-host.md",
			nodeName, defaultListenAddr)
	}

	// Control addr: same check. Single-box default loops back
	// to 127.0.0.1:9092 which is correct (the loopback kube-probe
	// path); multi-box demands an explicit bind.
	if _, explicit := os.LookupEnv("FAAS_PUBLIC_CONTROL_ADDR"); !explicit {
		return fmt.Errorf(
			"gatewayd-public: FAAS_NODE_NAME=%q indicates multi-host posture, but "+
				"FAAS_PUBLIC_CONTROL_ADDR is unset and the default %q would loopback on this box. "+
				"Set FAAS_PUBLIC_CONTROL_ADDR to a reachable host:port for kube-probes / "+
				"prometheus scrape. "+
				"See docs/adr/126-public-bind-multi-host.md",
			nodeName, defaultPublicControlAddr)
	}
	return nil
}

// envBoolOr parses common true/false spellings for an env knob.
// Unset (or empty) returns def. Accepts "1"/"true"/"yes"/"on" as true
// and "0"/"false"/"no"/"off" as false (case-insensitive); an
// unrecognised value returns def and emits a one-shot warn (the
// FAAS_LOG_LEVEL precedent — never refuse to start on log/config
// misconfiguration).
func envBoolOr(envKey string, def bool) bool {
	v := os.Getenv(envKey)
	if v == "" {
		return def
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}
