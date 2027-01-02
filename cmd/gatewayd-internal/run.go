// Command gatewayd — routing + wake + proxy daemon (legacy / Tier A7 split, ADR-070).
//
// This daemon predates the Tier A7 split (gatewayd-public + gatewayd-internal,
// ADR-068). After the split ships, gatewayd-public owns TLS termination +
// ACME :80/:443 + the httpsec outer wrapper, and gatewayd-internal owns
// routing + wake + proxy on the unix socket /run/faas/gatewayd-internal.sock.
// This legacy binary remains in-tree (and on the box) during the migration
// window (cd-controlplane.yml BINARIES="apid schedd gatewayd …" still installs
// it) but is not in FAAS_SERVICES / FAAS_RESTART_ORDER. Operators disable the
// legacy systemd unit once the split pair is healthy.
//
// In the split topology the daemon body moves verbatim into
// cmd/gatewayd-internal/ (PR-A: pure refactor; PR-B: replace the
// placeholder handler); the legacy binary keeps its current shape so
// cd-controlplane installs it byte-for-byte until operators retire it.
//
// Listeners:
//
//	public :8080 plain HTTP   (legacy / e2e harness fallback)
//	private :9090 loopback    /healthz /readyz /metrics
//
// All share ctx cancellation so a SIGTERM shuts them down in parallel.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/caddyserver/certmagic"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/miekg/dns"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/protobuf/proto"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
	"github.com/onebox-faas/faas/pkg/audit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/chaos"
	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/edgewaf"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/activity"
	"github.com/onebox-faas/faas/pkg/gateway/backlog"
	"github.com/onebox-faas/faas/pkg/gateway/drain"
	"github.com/onebox-faas/faas/pkg/gateway/egresssink"
	"github.com/onebox-faas/faas/pkg/gateway/ingress"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalllog"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/gateway/writegate"
	"github.com/onebox-faas/faas/pkg/gatewayconfirmation"
	"github.com/onebox-faas/faas/pkg/geoip"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/knownhosts"
	"github.com/onebox-faas/faas/pkg/logarchive"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/muxroute"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/operations/generaladmission"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/publicrouting"
	"github.com/onebox-faas/faas/pkg/reqbudget"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	schedpkg "github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/trafficdeadline"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/usageoutbox"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// scheddSocket is schedd's gRPC unix socket (ADR-018). Phase 2 /
// Gate A: kept for tests and the e2e harness that point gatewayd at
// a single schedd by env override. Production wiring in run()
// ignores scheddSocket and uses the per-node scheddRouter (the
// cache derives each per-node client's dial target from
// compute_nodes.schedd_target_url, not from this var).
var scheddSocket = envOrGateway("FAAS_SCHEDD_SOCKET", "/run/faas/schedd.sock")

// gatewaydInternalSocket is the unix-domain socket schedd dials to
// fire synthetic cron requests through gatewayd (spec §4.4, M7).
// Mode 0660 group `faas` (ADR-015); only schedd can dial. Overridable
// via FAAS_GATEWAY_SYNTH_SOCKET so the e2e harness can place it on a
// per-test path without needing /run/faas on the host (PR #203).
var gatewaydInternalSocket = envOrGateway("FAAS_GATEWAY_SYNTH_SOCKET", "/run/faas/gatewayd-internal.sock")

// gatewaydInternalHopSocket serves the same handler in binary HTTP to this
// node's compute edge (ADR-20261110081523); "off" serves none. It listens
// whether or not the edge uses it, so an edge may switch to it in any
// release order. Unset, it sits beside the HTTP/1.1 socket:
// /run/faas/gatewayd-internal-hop.sock in production.
var gatewaydInternalHopSocket = os.Getenv("FAAS_INTERNAL_HOP_SOCKET")

// binaryHopSocket is the hop's socket path, or "" for none.
func binaryHopSocket() string {
	switch gatewaydInternalHopSocket {
	case "off":
		return ""
	case "":
		return strings.TrimSuffix(gatewaydInternalSocket, ".sock") + "-hop.sock"
	}
	return gatewaydInternalHopSocket
}

const internalGatewayHealthHost = "gatewayd-internal.faas"

// internalHealthRoute reserves the synthetic health response only for direct
// infrastructure probes. App-host requests, including unknown and parked
// hosts, continue through the normal host router so /healthz reflects the
// selected deployment instead of the gateway process.
func internalHealthRoute(infrastructure, app http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := strings.TrimSpace(r.Host)
		if parsed, _, err := net.SplitHostPort(host); err == nil {
			host = parsed
		}
		host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
		if r.URL.Path == "/healthz" && (host == internalGatewayHealthHost || host == "localhost" || net.ParseIP(host) != nil) {
			infrastructure.ServeHTTP(w, r)
			return
		}
		app.ServeHTTP(w, r)
	})
}

// publicListenOffSentinel is the value of FAAS_GATEWAY_LISTEN that
// disables the public listener entirely — used by
// faas-gatewayd-internal.service in production (ADR-068 / ADR-070
// Tier A7 split), where the public edge is owned by gatewayd-public
// (which forwards here over the unix socket at
// /run/faas/gatewayd-internal.sock). Without this opt-out, both
// daemons try to bind :8080; gatewayd-internal starts first and
// wins, leaving gatewayd-public crash-looping with "address already
// in use" (run 31121004495).
const publicListenOffSentinel = "off"

// defaultPublicListenAddr is the loopback public listener fallback for
// FAAS_GATEWAY_LISTEN. Production sets FAAS_GATEWAY_LISTEN=off (see
// publicListenOffSentinel) so this default is dev/e2e only — it MUST
// match the PublicAddr default in cmd/gatewayd-internal/config.go (the
// TOML shape). Pulled into a const so goconst doesn't fire on the
// multi-package usage and so the off-sentinel test fixtures reference
// the same source of truth.
const defaultPublicListenAddr = ":8080"

// listenAddr is the public listener (TLS lands here in M8). Overridable via
// FAAS_GATEWAY_LISTEN so the e2e harness can bind a free port without colliding
// with a dev daemon on :8080. Set FAAS_GATEWAY_LISTEN to
// publicListenOffSentinel ("off") to skip the public listener — see
// the const declaration above for the production rationale.
var listenAddr = envOrGateway("FAAS_GATEWAY_LISTEN", defaultPublicListenAddr)

// configPath is the on-disk TOML config. Overridable via FAAS_GATEWAYD_CONFIG
// for non-standard deployments; production uses /etc/faas/gatewayd.toml.
var configPath = envOrGateway("FAAS_GATEWAYD_CONFIG", "/etc/faas/gatewayd.toml")

// geoipDBPath is the on-disk MaxMind-compatible .mmdb file consulted
// by applyEdgeRuleGeo (ADR-091 D21). Override via FAAS_GEOIP_DB_PATH
// for non-standard deployments; production uses /var/lib/faas/geoip/
// dbip-country-lite.mmdb. Empty string = geo kind disabled (the
// reader stays nil and the gate fail-opens).
var geoipDBPath = envOrGateway("FAAS_GEOIP_DB_PATH", "/var/lib/faas/geoip/dbip-country-lite.mmdb")

// geoipAutoRefresh, when "1", spawns the periodic DB-IP download
// goroutine (cadence: 168h/weekly). Default "0" — the operator
// owns the file (rsync'd from a control-plane mirror, mounted via
// ConfigMap, etc.). The auto-refresh path is for environments
// where the daemon is the canonical source of the DB.
var geoipAutoRefresh = envOrGateway("FAAS_GEOIP_AUTO_REFRESH", "0")

// geoipASNDBPath is the DB-IP ASN Lite .mmdb file behind the asn match
// field (ADR-966). A missing file leaves the field absent: conditions on
// asn then never match, the same posture as an unknown country.
var geoipASNDBPath = envOrGateway("FAAS_GEOIP_ASN_DB_PATH", "/var/lib/faas/geoip/dbip-asn-lite.mmdb")

// controlAddr is the private control-plane listener — never reachable from
// the internet; bound to the loopback interface by default so an
// operator-prometheus scrape is the only thing that can reach it.
// SECURITY: the env override must stay loopback in production. An
// operator who sets FAAS_GATEWAY_CONTROL_LISTEN to a non-loopback
// address exposes /metrics to the network (the control mux is
// unauthenticated by design — it's intended for a trusted prometheus
// sidecar on the same host). Refuse anything that resolves to a
// non-loopback interface when the env knob is used (PR #218 review
// finding). Overridable via FAAS_GATEWAY_CONTROL_LISTEN so the e2e
// harness can pick a free port (without this, two parallel harness
// runs would race for the hard-coded 127.0.0.1:9090 — the
// deploy_wake_metal test is the only consumer of /metrics and lives
// behind a metal build tag, so CI on plain ubuntu-latest doesn't trip
// the race, but a local dev box with two concurrent invocations
// would). The default matches the legacy constant so existing
// deployments are unaffected.
var controlAddr = envOrGateway("FAAS_GATEWAY_CONTROL_LISTEN", "127.0.0.1:9090")

// streamingEnabledFromEnv is the per-process opt-in for the streaming
// response path (issue #471 / ADR-047). The flag flows into Handler
// end-to-end; PR-B enables the Flusher path. The runtime default is
// false — operators opt in per-cluster via FAAS_GATEWAY_STREAMING.
// cmd/e2e/streaming_metal_test.go flips this on via the harness's
// extraEnv parameter; the metal build tag keeps the streaming test
// off the default unit/e2e lane.
// streamingEnabledTruthy is the closed set of FAAS_GATEWAY_STREAMING
// values that turn the streaming path on. Mirrors the env-tristate
// convention used elsewhere (e.g. faasFlagTruthy in pkg/wire); the
// slice is package-local so the linter's goconst check stays quiet.
const (
	streamingFlagTrue  = "true"
	streamingFlagOne   = "1"
	streamingFlagYes   = "yes"
	streamingFlagFalse = "false"
)

var streamingEnabledTruthy = []string{streamingFlagOne, streamingFlagTrue, streamingFlagYes}

func streamingEnabledFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(envOrGateway("FAAS_GATEWAY_STREAMING", streamingFlagFalse)))
	for _, t := range streamingEnabledTruthy {
		if v == t {
			return true
		}
	}
	return false
}

// trafficResilienceEnabled resolves an ADR-201 operator gate. Reuses the
// streaming flag's truthy vocabulary so every gateway kill switch answers to
// the same values rather than each inventing its own.
func trafficResilienceEnabled(name string) bool {
	v := strings.ToLower(strings.TrimSpace(envOrGateway(name, streamingFlagFalse)))
	for _, t := range streamingEnabledTruthy {
		if v == t {
			return true
		}
	}
	return false
}

// egressBreakerGroup returns the ServiceProxy's health breaker (ADR-201 §2).
//
// Nil is NOT returned when the flag is off: NewServiceProxy installs
// circuit.LegacyQuarantineConfig for a nil breaker, which reproduces the
// fixed-TTL quarantine exactly. Returning nil here is therefore the
// flag-off path, and returning a DefaultConfig group is the flag-on one.
//
// The same group is installed on the public handler (H4-68), and source tunes
// each app's breakers from its kind=circuit_breaker rule. A nil source keeps
// DefaultConfig for every app.
func egressBreakerGroup(source gateway.CircuitRuleSource, log *slog.Logger) *circuit.Group {
	if !trafficResilienceEnabled("FAAS_GATEWAY_CIRCUIT_BREAKER") {
		return nil
	}
	g := circuit.NewGroup(circuit.DefaultConfig(), nil)
	if source != nil {
		g = g.WithConfigFor(gateway.NewCircuitConfigs(source, log).ForKey)
	}
	return g
}

// circuitRuleSource loads an app's kind=circuit_breaker rules for breaker
// tuning.
func circuitRuleSource(store interface {
	ListEdgeRulesForApp(context.Context, string) ([]state.EdgeRule, error)
}, capabilityAllowed func(capability, accountID string) bool) gateway.CircuitRuleSource {
	return func(ctx context.Context, appID string) ([]gateway.EdgeRuleCircuitBreakerResolved, error) {
		rules, err := store.ListEdgeRulesForApp(ctx, appID)
		if err != nil {
			return nil, err
		}
		compiled, _ := compileCircuitBreakerRules(rules)
		// ADR-20261023115741: with circuit breaking off, the app keeps the
		// platform default tuning.
		return capabilityRules(capabilityAllowed, capabilityCircuitBreaking, compiled, func(r *gateway.EdgeRuleCircuitBreakerResolved) string { return r.AccountID }), nil
	}
}

// rawStreamEnabledFromEnv (issue #676 / ADR-080 follow-up) resolves the
// FAAS_GATEWAY_RAW_STREAM_ENABLED operator kill switch. Default is true
// — production already runs the raw-bytes Upgrade bridge; defaulting
// to false would silently regress every deployment until operators
// set the env. Accepted truthy values mirror FAAS_GATEWAY_STREAMING
// (1/true/yes, case-insensitive); anything else falls through to
// false (operator must opt out explicitly) and is logged via slog
// at startup so a typo is visible.
//
// When the env resolves to false the handler.WithRawForwarding call
// is skipped below (run.go: ~line 1090), leaving h.rawByNode nil. The
// three-input gate at pkg/gateway/handler.go:2899
// (isUpgradeRequest(r) && app.WebSocketEnabled && h.rawByNode != nil)
// falls through to writeWebSocketNotAllowed with the
// forwarderMissing=true detail — a deterministic 501 with
// x-faas-error-reason: websocket_not_on_plan. The kill switch is
// therefore load-bearing: it is the first operator control to reach
// for when the raw forwarder itself is misbehaving (per-app PATCH
// only helps if the bridge is healthy for OTHER apps on the box).
func rawStreamEnabledFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(envOrGateway("FAAS_GATEWAY_RAW_STREAM_ENABLED", streamingFlagTrue)))
	for _, t := range streamingEnabledTruthy {
		if v == t {
			return true
		}
	}
	return false
}

// routeMetricsEnabledFromEnv (ADR-093) is the per-process
// opt-in for the per-route observability surface. Mirrors
// streamingEnabledFromEnv above: env (FAAS_GATEWAY_ROUTE_METRICS)
// OR TOML ([route_metrics].enabled) flips the bit, either is
// sufficient. The closed truthy set reuses the streamingFlag*
// constants — same convention, same linter-friendly shape —
// because the four-way {1, true, yes, false} mapping is platform
// convention rather than per-feature. The runtime default is
// false; operators opt in per-cluster after the envelope is
// comfortable. cmd/e2e/per_route_metrics_e2e_test.go flips this
// on via the harness's extraEnv parameter; the metal build tag
// keeps the per-route test off the default unit/e2e lane.
func routeMetricsEnabledFromEnv() bool {
	v := strings.ToLower(strings.TrimSpace(envOrGateway("FAAS_GATEWAY_ROUTE_METRICS", streamingFlagFalse)))
	for _, t := range streamingEnabledTruthy {
		if v == t {
			return true
		}
	}
	return false
}

// certIssuerFor (ADR-100 / issue #879) constructs the per-surface
// cert-remint engine wired to PGBackend. The runtime gate is kept
// in runtimeGatedCertIssuer so the delegate can be constructed once
// and enabled later without rebuilding gatewayd. The flag is the
// same dark-launch switch as the apid HTTP surface (PR-C), so a
// single durable value controls the entire surface stack.
//
// metrics may be nil (tests + the pre-construction window before
// deps.metrics is built); ObserveTenantSurfaceCert guards.
//
// PR-D cert-engine-real-mint code review (PR #959 candidate 2):
// production must wire a real *LetsEncryptCertIssuer when the
// engine env config is present (FAAS_TLS_STORAGE_DIR +
// FAAS_TLS_CONTACT_EMAIL + FAAS_TLS_DNS_PROVIDER). Without
// this, every tenant surface lands cert_state=failed with
// "cert engine unwired" last_error. The factory fallback
// mirrors NewCertMagicConfig (tls_wire.go:152-172) so the
// per-host engine and the wildcard path share the same DNS
// dispatch. The token source is supplied via dnsTokenLookup
// (cmd/apid/secrets.go or env-only fallback) so the operator
// stored in a sealed secret per the §11 secrets-at-rest rule.
func certIssuerFor(store state.Store, metrics *gateway.Metrics, enabled bool, dnsTokenLookup func(provider string) string, log *slog.Logger) gateway.CertIssuer {
	if !enabled {
		return nil
	}
	// Wire the LetsEncryptCertIssuer when the env config is
	// present. The wrapper's nil-issuer degradation is the
	// fail-closed path when the operator hasn't finished the
	// cert-engine rollout yet (PR-C dark-launch shape).
	var le *gateway.LetsEncryptCertIssuer
	if api.CertEngineWired() {
		provider := api.CertEngineDNSProvider()
		token := ""
		if dnsTokenLookup != nil {
			token = dnsTokenLookup(provider)
		}
		var dnsProvider certmagic.DNSProvider
		switch provider {
		case api.DNSProviderHetzner:
			dnsProvider = gateway.NewHetznerDNSProvider(token, "")
		case api.DNSProviderCloudflare:
			dnsProvider = gateway.NewCloudflareDNSProvider(token, "")
		}
		// dnsProvider may be nil (operator hasn't supplied a
		// token, or the provider doesn't exist yet). The
		// wrapper's nil-issuer degradation handles the
		// "engine wired but DNS provider missing" case the
		// same way as the "engine not wired" case: log a
		// clear last_error and keep the state machine
		// moving.
		if dnsProvider != nil {
			built, err := gateway.NewLetsEncryptCertIssuer(
				api.CertEngineStorageDir(),
				api.CertEngineContactEmail(),
				api.CertEngineStaging(),
				dnsProvider,
				log,
			)
			if err != nil {
				log.Warn("cert engine: LetsEncryptCertIssuer construction failed; falling back to nil-issuer degradation", "err", err)
			} else {
				le = built
				log.Info("cert engine: wired", "provider", provider, "staging", api.CertEngineStaging(), "storage_dir", api.CertEngineStorageDir())
			}
		} else {
			log.Warn("cert engine: DNS provider missing; falling back to nil-issuer degradation", "provider", provider)
		}
	} else {
		log.Info("cert engine: not wired (FAAS_TLS_STORAGE_DIR + FAAS_TLS_CONTACT_EMAIL unset); nil-issuer degradation engaged")
	}
	// The auditor param is nil today (PR-D commit 6): wiring
	// a real *audit.Auditor requires the gatewayd-internal
	// audit seam that lives outside the scope of this PR
	// (cmd/apid/audit_subscriber.go handles apid-side audit;
	// gatewayd-internal has no equivalent writer yet). The
	// wrapper's emitCertTransition helper is nil-safe so the
	// state-machine audit calls degrade cleanly until the
	// gatewayd-internal audit seam lands.
	return gateway.NewTenantSurfaceCertIssuer(store, metrics, le, nil)
}

// runtimeGatedCertIssuer keeps certificate work aligned with the same
// runtime tenant-surface gate used by routing. The issuer is constructed at
// boot so enabling the flag later does not require rebuilding gatewayd; calls
// while the surface is disabled are harmless no-ops.
type runtimeGatedCertIssuer struct {
	enabled  func() bool
	delegate gateway.CertIssuer
}

func (i runtimeGatedCertIssuer) RequestCertForSurface(ctx context.Context, surfaceID string) error {
	if i.enabled != nil && !i.enabled() {
		return nil
	}
	if i.delegate == nil {
		return nil
	}
	return i.delegate.RequestCertForSurface(ctx, surfaceID)
}

// RequestCertForWildcardDomain is deliberately independent of the tenant-
// surface runtime flag: F4 wildcard custom domains are their own plan-gated
// feature and must continue minting when ADR-100 surfaces are dark-launched.
func (i runtimeGatedCertIssuer) RequestCertForWildcardDomain(ctx context.Context, domain string) error {
	if i.delegate == nil {
		return nil
	}
	issuer, ok := i.delegate.(gateway.WildcardCertIssuer)
	if !ok {
		return nil
	}
	return issuer.RequestCertForWildcardDomain(ctx, domain)
}

func gateCertIssuer(enabled func() bool, delegate gateway.CertIssuer) gateway.CertIssuer {
	return runtimeGatedCertIssuer{enabled: enabled, delegate: delegate}
}

// dnsTokenLookupFromEnv resolves the DNS provider's API token
// from the FAAS_TLS_DNS_TOKEN environment variable. The token
// is sealed at rest by the operator's host.age bundle (CLAUDE.md
// §11 secret-at-rest rule); the daemon reads the unsealed form
// from env after the systemd LoadCredential / ansible decryption
// step. The sealed-at-rest refactor (gap G2, spec §17) widens
// this to a sealed-secret lookup once the gatewayd-internal
// audit seam lands (the follow-up ships the same secretbox
// unseal closure cmd/gatewayd-public/main.go uses for the
// wildcard TLS path).
func dnsTokenLookupFromEnv(provider string) string {
	return strings.TrimSpace(os.Getenv("FAAS_TLS_DNS_TOKEN"))
}

// synthAdapter implements gateway.SynthDispatcher on top of the schedd
// gRPC client + the in-process gateway handler. Move 1 widens the
// surface from Wake-only to two methods so the synthetic HTTP envelope
// (method + path + body + headers) actually reaches the runner on
// cron / async / queue-pull / delayed-task paths — the legacy
// wake-only path left cron traffic invisible to the runner and the
// meter (spec §4.4, M7).
type synthAdapter struct {
	// marketJobs records marketplace calls' usage; nil records none.
	marketJobs         marketJobReporter
	backend            gateway.Backend
	store              state.Store
	log                *slog.Logger
	wake               func(ctx context.Context, appID string) error
	invoke             func(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error)
	invokeWithStatus   func(ctx context.Context, appID string, inv state.Invocation, version state.InvocationVersion) (state.Invocation, int, error)
	trafficRevocations *trafficrevocation.Registry
	// forward is the same HTTP→vmmd bridge installed on the public
	// gateway handler. Synthetic invocations must use that bridge too;
	// waking an instance without delivering the envelope leaves the row
	// looking completed while the guest never sees a request.
	forward func(gateway.Target) http.Handler
	// requestObserver records each delivered invocation in request metrics
	// and telemetry (invocation_telemetry.go); nil records nothing.
	requestObserver *invocationRequestObserver
	// tenantFeatures returns the plan features header of an account's
	// customer (ADR-20261221215854 §6), or "".
	tenantFeatures func(ctx context.Context, accountID, tenantID string) string
	// answerWriters bounds the background writes that record which
	// deployment answered an event delivery; nil records inline. answers
	// tracks them so shutdown can wait for them (waitExecutionAnswers);
	// answersClosed, set under answersMu before that wait, makes every later
	// write inline, so no write starts in the background once it begins.
	answerWriters chan struct{}
	answers       sync.WaitGroup
	answersMu     sync.Mutex
	answersClosed bool
}

func (a *synthAdapter) Wake(ctx context.Context, appID string) error { return a.wake(ctx, appID) }

// recordExecutionAnswer records which deployment answered an event delivery
// without holding the delivery: the write runs in the background while a
// writer slot is free and inline otherwise, so a slow database delays
// deliveries only once every slot is busy. The execution watch waits
// api.ReleaseEventExecutionAnswerGrace for a background answer.
func (a *synthAdapter) recordExecutionAnswer(ctx context.Context, store state.ReleaseEventExecutionAnswerStore, inv state.Invocation, deployment string) {
	record := func(ctx context.Context) {
		bounded, cancel := context.WithTimeout(ctx, api.ReleaseEventExecutionAnswerTimeout)
		defer cancel()
		if err := store.RecordReleaseEventExecutionAnswer(bounded, inv, deployment); err != nil && a.log != nil {
			a.log.Warn("record release event handler response", "invocation", inv.ID, "err", err)
		}
	}
	if !a.startBackgroundAnswer() {
		record(ctx)
		return
	}
	// The delivery finishes before the write; keep its values, not its
	// cancellation.
	background := context.WithoutCancel(ctx)
	go func() {
		defer a.answers.Done()
		defer func() { <-a.answerWriters }()
		record(background)
	}()
}

// startBackgroundAnswer takes a writer slot and counts the write in answers,
// unless shutdown has begun waiting or every slot is busy.
func (a *synthAdapter) startBackgroundAnswer() bool {
	a.answersMu.Lock()
	defer a.answersMu.Unlock()
	if a.answersClosed {
		return false
	}
	select {
	case a.answerWriters <- struct{}{}:
		a.answers.Add(1)
		return true
	default:
		return false
	}
}

// waitExecutionAnswers waits, at most bound, for background answer writes,
// so they finish before the daemon closes its database pool. It reports
// whether they all finished.
func (a *synthAdapter) waitExecutionAnswers(bound time.Duration) bool {
	a.answersMu.Lock()
	a.answersClosed = true
	a.answersMu.Unlock()
	done := make(chan struct{})
	go func() {
		a.answers.Wait()
		close(done)
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// Invoke first wakes an instance (idempotent if RUNNING — always-Wake
// per the Move 1 plan), then routes the synthetic envelope through
// the wake gate via the in-process gateway handler. The runner side
// receives (method, path, headers, body), parses them, and answers
// the HTTP response; that response becomes the Invocation.Result the
// caller writes back via Store.CompleteInvocation.
func (a *synthAdapter) Invoke(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error) {
	var err error
	inv, err = admitPlatformTenantInvocation(ctx, a.store, appID, inv)
	if err != nil {
		return inv, err
	}
	if isDebugMirrorReplayInvocation(inv) {
		out, _, err := a.replayMirror(ctx, appID, inv)
		return out, err
	}
	out, _, err := a.InvokeWithStatus(ctx, appID, inv)
	return out, err
}

func (a *synthAdapter) InvokeWithStatus(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, int, error) {
	var err error
	inv, err = a.restoreDurableQueueIdentity(ctx, appID, inv)
	if err != nil {
		return inv, 0, err
	}
	inv, err = admitPlatformTenantInvocation(ctx, a.store, appID, inv)
	if err != nil {
		return inv, 0, err
	}
	if isDebugMirrorReplayInvocation(inv) {
		return a.replayMirror(ctx, appID, inv)
	}
	inv.AppID = appID
	ctx, inv, version, cleanup, err := a.prepareInvocation(ctx, inv, nil)
	if err != nil {
		return inv, 0, err
	}
	defer cleanup()
	var out state.Invocation
	var status int
	if a.invokeWithStatus != nil {
		out, status, err = a.invokeWithStatus(ctx, appID, inv, version)
	} else if a.invoke != nil {
		out, err = a.invoke(ctx, appID, inv)
		status = http.StatusOK
	} else {
		return inv, 0, fmt.Errorf("gateway synth: invoke is not wired (legacy wake-only adapter)")
	}
	if cause := context.Cause(ctx); cause != nil {
		inv.Result = nil
		return inv, 0, cause
	}
	return out, status, err
}

// replayMirror executes either a metadata-only debugger replay or an
// explicitly sanitized corpus item against the selected mirror deployment.
// Only envelopes stamped by apid as sanitized may carry a body or customer
// headers; legacy telemetry replays remain metadata-only.
func (a *synthAdapter) replayMirror(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, int, error) {
	metadata, err := debugReplayMetadata(inv)
	if err != nil {
		// A malformed platform-generated envelope cannot recover by retrying;
		// surface the scheduler sentinel so the durable row is terminally
		// failed instead of churning forever.
		return inv, 0, fmt.Errorf("%w: %w", schedpkg.ErrPermanentInvoke, err)
	}
	rule, ok, err := a.lookupReplayRule(ctx, appID, metadata[api.DebugReplayMirrorRuleIDHeader])
	if err != nil {
		return inv, 0, err
	}
	if !ok {
		return inv, 0, fmt.Errorf("gateway synth: debug replay mirror rule is unavailable")
	}
	// apid's sanitized corpus endpoint gates unsafe methods on the caller's
	// explicit flag; a telemetry replay carries no body and needs the rule's
	// own opt-in, exactly as live mirroring does. Re-checked here because the
	// rule may have changed since the replay was queued.
	sanitizedPayload := metadata[api.DebugReplaySanitizedPayloadHeader] == "true"
	if !sanitizedPayload && !rule.AllowUnsafeMethods && !api.MirrorSafeMethod(strings.ToUpper(inv.Method)) {
		return inv, 0, fmt.Errorf("%w: debug replay of %s needs a mirror rule with allow_unsafe_methods", schedpkg.ErrPermanentInvoke, inv.Method)
	}
	target, err := a.scheduleReplayTarget(ctx, appID, rule)
	if err != nil {
		return inv, 0, err
	}
	start := time.Now()
	mirrorInv := inv
	// Platform metadata is consumed at this boundary. A legacy telemetry
	// replay is bodyless; only apid's sanitized batch endpoint stamps the
	// marker that permits its bounded JSON body and filtered headers through.
	if !sanitizedPayload {
		mirrorInv.Payload = nil
	}
	mirrorInv.Headers = nil
	mirrorInv.InstanceID = target.InstanceID
	forwardHeaders := make(map[string]string)
	if sanitizedPayload {
		forwardHeaders = sanitizedReplayForwardHeaders(rule, metadata)
	}
	// A retained trace id is safe correlation metadata, unlike customer
	// headers. Re-attach it under the canonical platform trace header so the
	// mirror request and its ledger row remain joinable without replaying
	// authentication or other request credentials.
	if traceID := strings.TrimSpace(metadata[api.DebugReplayTraceIDHeader]); traceID != "" {
		forwardHeaders[middleware.TraceIDHeader] = traceID
	}
	if len(forwardHeaders) > 0 {
		mirrorInv.Headers, err = json.Marshal(forwardHeaders)
		if err != nil {
			return inv, 0, fmt.Errorf("gateway synth: encode replay headers: %w", err)
		}
	}
	out, statusCode, mirrorBody, err := a.forwardInvocationWithStatusAndBody(ctx, target, mirrorInv, state.InvocationVersion{}, false)
	latencyMs := int(time.Since(start) / time.Millisecond)
	if err != nil {
		statusCode = 0
	}
	sourceStatus, _ := strconv.Atoi(metadata[api.DebugReplaySourceStatusHeader])
	sourceLatency, _ := strconv.Atoi(metadata[api.DebugReplaySourceLatencyHeader])
	statusDiff := sourceStatus != 0 && statusCode != 0 && sourceStatus != statusCode
	var sourceBodyHash []byte
	if encodedHash := strings.TrimSpace(metadata[api.DebugReplaySourceBodyHashHeader]); encodedHash != "" {
		sourceBodyHash, _ = hex.DecodeString(encodedHash)
	}
	var mirrorBodyHash []byte
	if statusCode != 0 {
		_, _, _, _, _, mirrorHash := gateway.ClassifyResultWithHashes(0, nil, statusCode, mirrorBody)
		mirrorBodyHash = append([]byte(nil), mirrorHash[:]...)
	}
	hasExpectedBody := len(sourceBodyHash) == sha256.Size
	bodyDiff := hasExpectedBody && statusCode != 0 && !bytes.Equal(sourceBodyHash, mirrorBodyHash)
	crashed := statusCode == 0 || statusCode >= http.StatusInternalServerError
	// A bodyless replay of a method that usually carries a body is not the
	// original request, so its status is no evidence of a difference.
	bodylessBodyMethod := !sanitizedPayload && !api.MirrorSafeMethod(strings.ToUpper(inv.Method)) && !strings.EqualFold(inv.Method, http.MethodDelete)
	if bodylessBodyMethod {
		statusDiff = false
	}
	comparisonIncomplete := statusCode == 0 || (sourceStatus == 0 && !hasExpectedBody) || bodylessBodyMethod
	result := api.DebugReplayComparison{
		SourceDeploymentID:   metadata[api.DebugReplayDeploymentIDHeader],
		MirrorDeploymentID:   rule.MirrorDeploymentID,
		SourceStatusCode:     sourceStatus,
		MirrorStatusCode:     statusCode,
		SourceLatencyMS:      sourceLatency,
		MirrorLatencyMS:      latencyMs,
		StatusDiff:           statusDiff,
		BodyDiff:             bodyDiff,
		Crashed:              crashed,
		ComparisonIncomplete: comparisonIncomplete,
	}
	if encoded, marshalErr := json.Marshal(result); marshalErr == nil {
		out.Result = encoded
	}
	if a.store != nil {
		// This replay API compares exact body hashes supplied by its caller,
		// unlike live mirror comparisons which use keyed per-request HMACs.
		// Retain only the resulting bodyDiff bit; raw SHA-256 fingerprints of
		// response bodies may be low-entropy and are not written to the ledger.
		if storeErr := a.store.InsertMirrorResult(ctx, state.MirrorInvocationResult{
			MirrorRuleID:         rule.ID,
			AccountID:            rule.AccountID,
			AppID:                appID,
			SourceDeploymentID:   metadata[api.DebugReplayDeploymentIDHeader],
			MirrorDeploymentID:   rule.MirrorDeploymentID,
			InstanceID:           target.InstanceID,
			StatusCode:           statusCode,
			SourceStatusCode:     sourceStatus,
			LatencyMs:            latencyMs,
			SourceLatencyMs:      sourceLatency,
			StatusDiff:           statusDiff,
			SchemaDiff:           false,
			BodyDiff:             bodyDiff,
			Crashed:              crashed,
			ComparisonIncomplete: comparisonIncomplete,
			RequestID:            metadata[api.DebugReplayRequestIDHeader],
			CompletedAt:          time.Now().UTC(),
		}); storeErr != nil && a.log != nil {
			a.log.Warn("gateway synth: debug replay ledger write failed", "err", logsanitize.FieldAny(storeErr), "request_id", logsanitize.Field(metadata[api.DebugReplayRequestIDHeader]))
		}
	}
	if err != nil {
		return out, statusCode, err
	}
	return out, statusCode, nil
}

func sanitizedReplayForwardHeaders(rule gateway.MirrorRuleRow, metadata map[string]string) map[string]string {
	blocked := make(map[string]struct{}, len(api.MirrorAlwaysStrippedHeaders)+len(rule.RedactHeaders)+4)
	for _, key := range append(append([]string(nil), api.MirrorAlwaysStrippedHeaders...), rule.RedactHeaders...) {
		blocked[http.CanonicalHeaderKey(key)] = struct{}{}
	}
	for _, key := range []string{"Host", "Content-Length", "Transfer-Encoding", "Connection", state.EventAcknowledgmentTokenHeader} {
		blocked[http.CanonicalHeaderKey(key)] = struct{}{}
	}
	out := make(map[string]string)
	for key, value := range metadata {
		canonical := http.CanonicalHeaderKey(key)
		if _, drop := blocked[canonical]; drop || strings.HasPrefix(strings.ToLower(canonical), "x-faas-") {
			continue
		}
		out[canonical] = value
	}
	return out
}

func (a *synthAdapter) lookupReplayRule(ctx context.Context, appID, ruleID string) (gateway.MirrorRuleRow, bool, error) {
	if a.backend == nil {
		return gateway.MirrorRuleRow{}, false, fmt.Errorf("gateway synth: replay backend is not wired")
	}
	if b, ok := a.backend.(gateway.MirrorReplayRuleBackend); ok {
		return b.LookupMirrorRuleForReplay(ctx, appID, ruleID)
	}
	rules, ok := a.backend.LookupMirrorRules(ctx, appID)
	if !ok {
		return gateway.MirrorRuleRow{}, false, nil
	}
	for _, rule := range rules {
		if rule.ID == ruleID {
			return rule, true, nil
		}
	}
	return gateway.MirrorRuleRow{}, false, nil
}

func (a *synthAdapter) scheduleReplayTarget(ctx context.Context, appID string, rule gateway.MirrorRuleRow) (gateway.Target, error) {
	if b, ok := a.backend.(gateway.MirrorTargetBackend); ok {
		return b.ScheduleMirrorTarget(ctx, appID, rule.MirrorDeploymentID, rule.ID)
	}
	instanceID, wakeID, err := a.backend.ScheduleMirror(ctx, appID, rule.MirrorDeploymentID, rule.ID)
	if err != nil {
		return gateway.Target{}, err
	}
	pick := a.backend.Pick(appID)
	if !pick.OK || pick.Target.NodeID == "" {
		return gateway.Target{}, fmt.Errorf("gateway synth: mirror replay target has no forwarding node")
	}
	target := pick.Target
	target.InstanceID = instanceID
	target.WakeID = wakeID
	target.DeploymentID = rule.MirrorDeploymentID
	return target, nil
}

func isDebugMirrorReplayInvocation(inv state.Invocation) bool {
	if inv.Source != state.InvocationReplay || len(inv.Headers) == 0 {
		return false
	}
	var headers map[string]string
	if err := json.Unmarshal(inv.Headers, &headers); err != nil {
		return false
	}
	return headers[api.DebugReplayRequestIDHeader] != ""
}

func debugReplayMetadata(inv state.Invocation) (map[string]string, error) {
	var metadata map[string]string
	if err := json.Unmarshal(inv.Headers, &metadata); err != nil {
		return nil, fmt.Errorf("gateway synth: decode debug replay metadata: %w", err)
	}
	for _, key := range []string{
		api.DebugReplayRequestIDHeader,
		api.DebugReplayDeploymentIDHeader,
		api.DebugReplayMirrorRuleIDHeader,
	} {
		if strings.TrimSpace(metadata[key]) == "" {
			return nil, fmt.Errorf("gateway synth: debug replay metadata missing %s", key)
		}
	}
	return metadata, nil
}

// InvokeWithTarget is the pre-woken synthetic invocation path. Schedd owns
// admission, so gatewayd-internal must not resolve the app and issue another
// Wake RPC for the same invocation. The target claim is verified before it is
// forwarded through the existing node-client path.
func (a *synthAdapter) InvokeWithTarget(ctx context.Context, appID string, inv state.Invocation, target gateway.Target) (state.Invocation, error) {
	out, _, err := a.InvokeWithTargetStatus(ctx, appID, inv, target)
	return out, err
}

// InvokeWithTargetStatus is the pre-woken status-preserving path. The synth
// server echoes the status to schedd so a runner-generated handler error is
// reported with its real HTTP code and retryable 5xx responses remain distinct.
func (a *synthAdapter) InvokeWithTargetStatus(ctx context.Context, appID string, inv state.Invocation, target gateway.Target) (state.Invocation, int, error) {
	var err error
	inv, err = a.restoreDurableQueueIdentity(ctx, appID, inv)
	if err != nil {
		return inv, 0, err
	}
	if inv.ExclusiveClaim != nil {
		parts := strings.Split(inv.ExclusiveClaim.IncarnationID, "/")
		if len(parts) != 3 || target.InstanceID != parts[0] || target.WakeID != parts[1] || target.NodeID != parts[2] {
			return inv, 0, fmt.Errorf("gateway synth: target does not match exclusive owner incarnation")
		}
	}
	inv, err = admitPlatformTenantInvocation(ctx, a.store, appID, inv)
	if err != nil {
		return inv, 0, err
	}
	if target.InstanceID == "" || target.NodeID == "" {
		return inv, 0, fmt.Errorf("gateway synth: pre-woken target is incomplete")
	}
	if a.forward == nil {
		return inv, 0, fmt.Errorf("gateway synth: invocation forwarder is not wired")
	}
	inv.AppID = appID
	if a.store != nil {
		durableScope := inv.DeploymentScope != ""
		var version state.InvocationVersion
		var err error
		inv, version, err = state.ResolveInvocationVersion(ctx, a.store, inv)
		if err != nil {
			return inv, 0, fmt.Errorf("gateway synth: resolve invocation version: %w", err)
		}
		if version.DeploymentID != "" && target.DeploymentID != version.DeploymentID {
			return inv, 0, fmt.Errorf("gateway synth: pre-woken deployment does not match release pin")
		}
		if version.DeploymentID != "" {
			instance, lookupErr := a.store.InstanceByID(ctx, target.InstanceID)
			if lookupErr != nil || instance.AppID != appID || instance.DeploymentID != version.DeploymentID || instance.NodeID != target.NodeID || instance.State != string(state.StateRunning) {
				return inv, 0, fmt.Errorf("gateway synth: pre-woken instance does not belong to pinned deployment")
			}
		}
		if durableScope {
			if err := a.verifyInvocationScopeTarget(ctx, appID, version.Scope, target); err != nil {
				return inv, 0, err
			}
		}
	}
	// Schedd's pre-woken response identifies the instance and node, while the
	// invocation request remains authoritative for the app. Keep that identity
	// on the target so the shared forwarding path can attribute
	// wake.proxy_first_byte events just like an ordinary HTTP wake.
	target.AppID = appID
	inv.InstanceID = target.InstanceID
	return a.forwardInvocationWithStatus(ctx, target, inv)
}

// restoreDurableQueueIdentity recovers the authoritative scope and tenant
// identity for an in-platform queue delivery. The trigger batch carries only
// a claimed row ID and attempt fence; those fields are checked against the
// durable row before its environment can select a deployment.
func (a *synthAdapter) restoreDurableQueueIdentity(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error) {
	if inv.Source != "esm" || inv.Attempts == 0 {
		return inv, nil
	}
	if a.store == nil || inv.ID == "" || inv.AppID != appID || inv.Attempts < 1 || inv.ReplayGeneration < 0 {
		return inv, state.ErrConflict
	}
	stored, err := a.store.InvocationByID(ctx, inv.ID)
	if err != nil {
		return inv, fmt.Errorf("gateway synth: load durable queue delivery: %w", err)
	}
	if stored.ID != inv.ID || stored.AppID != appID ||
		(stored.Source != state.InvocationQueue && stored.Source != state.InvocationDelayedTask) ||
		stored.State != state.InvocationDispatching || stored.Attempts != inv.Attempts ||
		stored.ReplayGeneration != inv.ReplayGeneration || stored.LeaseExpiresAt == nil || !stored.LeaseExpiresAt.After(time.Now()) || !bytes.Equal(stored.Payload, inv.Payload) {
		return inv, state.ErrConflict
	}
	inv.AccountID = stored.AccountID
	inv.PlatformTenantID = stored.PlatformTenantID
	inv.DeploymentScope = stored.DeploymentScope
	inv.QueueBindingID = stored.QueueBindingID
	// Named bound work must enter the environment resolver as queue work.
	// The ESM transport omits its queue identity; all claim and payload checks
	// above apply before recovering the durable origin. Unbound/delayed ESM
	// deliveries retain their existing transport semantics.
	if stored.Source == state.InvocationQueue && stored.QueueBindingID != "" {
		inv.Source, inv.QueueName = state.InvocationQueue, stored.QueueName
	}
	return inv, nil
}

// forwardInvocation delivers a synthetic invocation through the same
// per-node vmmd bridge as an ordinary HTTP request and copies the response
// body into Invocation.Result. The scheduler persists that result when it
// completes the invocation row, which is what makes sync invoke and async
// polling return the function's actual response.
// invocationTimeout is how long one synthetic invocation of appID may run:
// the app's request timeout within its plan, at least 30 s (ADR-1180). A
// failed lookup keeps the 30 s every invocation had before.
func (a *synthAdapter) invocationTimeout(ctx context.Context, appID string) time.Duration {
	if a.store == nil || appID == "" {
		return api.AsyncInvocationTimeoutFloor
	}
	app, err := a.store.AppByID(ctx, appID)
	if err != nil {
		return api.AsyncInvocationTimeoutFloor
	}
	return state.AsyncInvocationTimeout(ctx, a.store, app)
}

func (a *synthAdapter) forwardInvocation(ctx context.Context, target gateway.Target, inv state.Invocation) (state.Invocation, error) {
	out, _, err := a.forwardInvocationWithStatus(ctx, target, inv)
	return out, err
}

func (a *synthAdapter) forwardInvocationWithStatus(ctx context.Context, target gateway.Target, inv state.Invocation) (state.Invocation, int, error) {
	claim := state.InvocationTarget{InstanceID: target.InstanceID, NodeID: target.NodeID, DeploymentID: target.DeploymentID}
	ctx, inv, version, cleanup, err := a.prepareInvocation(ctx, inv, &claim)
	if err != nil {
		return inv, 0, err
	}
	defer cleanup()
	out, status, _, err := a.forwardInvocationWithStatusAndBody(ctx, target, inv, version, true)
	if cause := context.Cause(ctx); cause != nil {
		inv.Result = nil
		return inv, 0, cause
	}
	return out, status, err
}

func (a *synthAdapter) prepareInvocation(ctx context.Context, inv state.Invocation, target *state.InvocationTarget) (context.Context, state.Invocation, state.InvocationVersion, func(), error) {
	noop := func() {}
	if a.store == nil { // Legacy in-process adapters have no durable state.
		if a.trafficRevocations != nil || trafficrevocation.HandoffValue(ctx) != "" {
			return ctx, inv, state.InvocationVersion{}, noop, trafficrevocation.ErrUnavailable
		}
		return ctx, inv, state.InvocationVersion{}, noop, nil
	}
	prepared, version, owner, err := state.ResolveInvocationDispatch(ctx, a.store, inv, target)
	if err != nil {
		return ctx, inv, state.InvocationVersion{}, noop, fmt.Errorf("gateway synth: verify invocation dispatch: %w", err)
	}
	scopes := []trafficrevocation.Scope{{Kind: "account", ID: owner}, {Kind: "app", ID: inv.AppID}}
	deployment := version.DeploymentID
	if target != nil {
		deployment = target.DeploymentID
	}
	if deployment != "" {
		scopes = append(scopes, trafficrevocation.Scope{Kind: "deployment", ID: deployment})
	}
	ctx, cleanup, err := gateway.AdmitSyntheticTraffic(ctx, a.trafficRevocations, scopes...)
	if err != nil {
		return ctx, inv, state.InvocationVersion{}, noop, fmt.Errorf("gateway synth: admit invocation security: %w", err)
	}
	return ctx, prepared, version, cleanup, nil
}

func (a *synthAdapter) forwardInvocationWithStatusAndBody(ctx context.Context, target gateway.Target, inv state.Invocation, version state.InvocationVersion, publish bool) (state.Invocation, int, []byte, error) {
	if a.forward == nil {
		return inv, 0, nil, fmt.Errorf("gateway synth: invocation forwarder is not wired")
	}
	target, err := a.prepareInvocationTarget(ctx, inv.AppID, target, publish)
	if err != nil {
		return inv, 0, nil, err
	}

	method := inv.Method
	if method == "" {
		method = http.MethodPost
	}
	path := inv.Path
	if path == "" {
		path = "/"
	}
	if path[0] != '/' {
		path = "/" + path
	}
	// A synthetic invocation has no request budget of its own. Stamp the
	// app's async timeout so the forwarder sends it as X-Faas-Deadline-Ms
	// and the runner lets the handler run that long (ADR-1180).
	timeout := a.invocationTimeout(ctx, inv.AppID)
	ctx, cancelBudget, _ := reqbudget.WithRemaining(ctx, timeout, timeout, "synth", path)
	defer cancelBudget()
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(inv.Payload))
	if err != nil {
		return inv, 0, nil, fmt.Errorf("gateway synth: build request: %w", err)
	}
	if len(inv.Headers) > 0 {
		var headers map[string]string
		if err := json.Unmarshal(inv.Headers, &headers); err != nil {
			return inv, 0, nil, fmt.Errorf("gateway synth: decode invocation headers: %w", err)
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
	}
	// Workflow step headers are authored by schedd's workflow orchestrator.
	// Any other persisted envelope (queued, replayed, CLI) cannot assert them.
	if inv.Source != state.InvocationSource("workflow") {
		for _, name := range []string{api.WorkflowRunIDHeader, api.WorkflowStepHeader, api.WorkflowAttemptHeader} {
			req.Header.Del(name)
		}
	}
	// CLI invoke, queue, task, and cron payloads are JSON values, but their
	// persisted envelopes need not carry HTTP headers. Common guest frameworks
	// will otherwise ignore the body. Preserve an explicit customer media type
	// and never reinterpret webhook or replay traffic from an original request.
	if defaultsSyntheticJSONContentType(inv.Source) && len(inv.Payload) > 0 && json.Valid(inv.Payload) {
		if _, explicit := req.Header[http.CanonicalHeaderKey("Content-Type")]; !explicit {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	// These headers are platform-owned context. Apply the shared identity
	// renderer after customer headers so a queued envelope cannot spoof its
	// invocation identity (or any deployment claim).
	identity := target.PlatformIdentity("", inv.ID)
	identity.AppID = inv.AppID
	identity.PlatformTenantID = inv.PlatformTenantID
	if a.tenantFeatures != nil {
		identity.PlatformTenantFeatures = a.tenantFeatures(ctx, inv.AccountID, inv.PlatformTenantID)
	}
	flagContextValues := req.Header.Values(api.FlagContextHeader)
	identity.ApplyGuestHeaders(req.Header)
	// PlatformIdentity clears reserved guest headers. Reattach only a canonical
	// Flags context whose customer matches the tenant identity admitted from the
	// durable invocation row; arbitrary persisted headers cannot assert tenants.
	if len(flagContextValues) == 1 && inv.PlatformTenantID != "" {
		if propagated, err := flags.DecodePropagationHeader(flagContextValues[0]); err == nil && propagated.CustomerID == inv.PlatformTenantID {
			if canonical, err := flags.EncodePropagationHeader(propagated); err == nil {
				req.Header.Set(api.FlagContextHeader, canonical)
			}
		}
	}
	req.Header.Set(api.InvocationIDHeader, inv.ID)
	req.Header.Set(api.InvocationSourceHeader, string(inv.Source))
	applyInvocationAttemptHeaders(req.Header, inv)
	if state.InvocationHasOperation(inv) {
		var proof map[string]string
		if err := json.Unmarshal(inv.Headers, &proof); err != nil {
			return inv, 0, nil, err
		}
		for _, name := range []string{api.OperationIDHeader, api.OperationAttemptHeader, api.OperationCapabilityHeader, api.OperationReceiptVersionHeader, api.OperationReceiptBindingHeader, api.OperationTransactionVersionHeader, api.OperationResultMaxBytesHeader, api.OperationMilestoneVersionHeader} {
			if value := proof[name]; value != "" {
				req.Header.Set(name, value)
			}
		}
	}
	// A step of an Operation-linked workflow run carries the identity the
	// guest presents back to apid. ApplyGuestHeaders cleared every reserved
	// Operation header above; render it again from the ledger-resolved step.
	applyWorkflowOperationHeaders(req.Header, inv.WorkflowOperation)
	if inv.ExclusiveClaim != nil {
		req.Header.Set(api.ExclusiveOperationIDHeader, inv.ExclusiveClaim.OperationID)
		req.Header.Set(api.ExclusiveOperationGenerationHeader, strconv.FormatInt(inv.ExclusiveClaim.Generation, 10))
		if inv.OperationResultVersion == api.ManagedOperationResultVersion {
			req.Header.Set(api.ManagedOperationResultVersionHeader, "1")
		}
	} else if inv.ManagedOperationID != "" {
		req.Header.Set(api.TenantIDHeader, inv.ManagedOperationAccountID)
		req.Header.Set(api.ExclusiveOperationIDHeader, inv.ManagedOperationID)
		req.Header.Set(api.ExclusiveOperationGenerationHeader, strconv.FormatInt(inv.ManagedOperationGeneration, 10))
		if inv.OperationResultVersion == api.ManagedOperationResultVersion {
			req.Header.Set(api.ManagedOperationResultVersionHeader, "1")
		}
	}
	// The synthetic marker is intentionally attached to this derived request
	// context so the internal bridge can preserve platform-owned headers.
	//nolint:contextcheck // gateway.WithSyntheticInvocation inherits req.Context.
	req = req.WithContext(gateway.WithSyntheticInvocation(req.Context()))
	// An async route's caller, as a kind=jwt rule verified it at admission,
	// read from the stored row by prepareInvocation (ADR-091 amendment
	// 2026-11-04, round 11). The forwarder renders it as X-Faas-Edge-Jwt-*;
	// copies in the persisted headers are x-faas-* and never cross.
	//nolint:contextcheck // gateway.WithEdgeJWTIdentity inherits req.Context.
	req = req.WithContext(gateway.WithEdgeJWTIdentity(req.Context(), gateway.EdgeJWTIdentity{Issuer: inv.EdgeJWTIssuer, Subject: inv.EdgeJWTSubject}))
	marketJob, marketTool := false, ""
	if inv.Source == state.InvocationAsyncInvoke && a.marketJobs != nil && gateway.MayBeMarketJob(req) {
		switch call, err := a.marketJobs.JobCall(ctx, inv.ID); {
		case err == nil:
			marketJob, marketTool = true, call.Tool
			//nolint:contextcheck // gateway.WithMarketJob inherits req.Context.
			req = gateway.WithMarketJob(req, call.ID)
		case !errors.Is(err, marketstore.ErrNotFound):
			return inv, 0, nil, fmt.Errorf("gateway synth: find marketplace call: %w", err)
		}
	}
	recordAnswer, watchExecution := a.store.(state.ReleaseEventExecutionAnswerStore)
	var answeredBy func() string
	if watchExecution && inv.Source == state.InvocationAsyncInvoke && inv.Attempts > 0 &&
		inv.ReplayGeneration == 0 && req.Header.Get("X-Gregale-Event-Subscription-Id") != "" {
		observed, deployment := gateway.ObserveGuestResponse(req.Context())
		//nolint:contextcheck // ObserveGuestResponse derives observed from req.Context().
		req = req.WithContext(observed)
		answeredBy = deployment
	}

	req, span := startInvocationSpan(req, inv, publish)
	defer span.End()
	resultLimit := invocationResultLimit(inv)
	rec := newCappedRecorder(resultLimit)
	started := time.Now()
	if err := serveSyntheticForward(ctx, a.forward(target), rec, req); err != nil {
		inv.Result = nil
		endInvocationSpan(span, 0, err)
		return inv, 0, nil, err
	}
	if answeredBy != nil {
		if deployment := answeredBy(); deployment != "" && ctx.Err() == nil {
			a.recordExecutionAnswer(ctx, recordAnswer, inv, deployment)
		}
	}
	if rec.Code == 0 {
		rec.Code = http.StatusOK
	}
	endInvocationSpan(span, rec.Code, nil)
	code, body := rec.Code, rec.Body.Bytes()
	switch {
	case marketJob && code >= http.StatusMultipleChoices && code < http.StatusBadRequest:
		// Only a 2xx answer is sold. Left as it is, a redirect would complete the job.
		code, body = http.StatusUnprocessableEntity, fmt.Appendf(nil, `{"message":"the service answered with a redirect (HTTP %d)"}`, rec.Code)
	case marketTool != "" && code < http.StatusMultipleChoices && !rec.truncated():
		// An MCP server answers 200 to a tool call that failed too.
		var ok bool
		if body, ok = gateway.MarketToolAnswer(inv.Payload, body); !ok {
			code = http.StatusUnprocessableEntity
		}
	}
	if publish && code < http.StatusMultipleChoices {
		a.reportMarketJob(ctx, req, inv.ID, marketTool != "" && !rec.truncated())
	}
	if publish {
		// A debug mirror replay (publish=false) is a copy, not a delivery.
		a.observeInvocation(req, target, inv, version, started, rec.Code)
	}
	inv.OutcomeCode = scheduledInvocationOutcomeCode(rec.Header())
	inv.ResponseRetryAfter = ""
	if retryAt := api.WorkflowRetryAfter(rec.Header().Get("Retry-After"), time.Now().UTC()); !retryAt.IsZero() {
		// HTTP dates have whole-second precision. Round up so serializing a
		// delta-seconds hint never brings the retry deadline forward.
		rounded := retryAt.Truncate(time.Second)
		if rounded.Before(retryAt) {
			rounded = rounded.Add(time.Second)
		}
		inv.ResponseRetryAfter = rounded.Format(http.TimeFormat)
	}
	if len(body) > 0 {
		// Function handlers conventionally return JSON. Preserve valid JSON
		// as raw result bytes; wrap plain-text responses so the API remains
		// valid JSON for CLI --json and SDK callers.
		if json.Valid(body) {
			inv.Result = append(json.RawMessage(nil), body...)
		} else {
			encoded, err := json.Marshal(string(body))
			if err != nil {
				return inv, 0, nil, fmt.Errorf("gateway synth: encode response: %w", err)
			}
			inv.Result = encoded
		}
	} else {
		inv.Result = nil
	}
	if rec.truncated() || len(inv.Result) > resultLimit {
		observed := max(rec.total, int64(len(inv.Result)))
		// A marketplace buyer does not pay for an answer it cannot read.
		if publish && (marketJob || strictInvocationResult(inv)) {
			inv.Result = nil
			return inv, 0, nil, errInvocationResultTooLarge(observed, resultLimit)
		}
		inv.Result = truncatedInvocationResult(observed, resultLimit)
	}
	if publish && marketJob && code >= http.StatusBadRequest && len(inv.Result) > 0 {
		if err := a.marketJobs.RefuseJob(ctx, inv.ID, inv.Result); err != nil {
			a.log.Warn("gateway: the answer of a failed marketplace job is not kept", "err", err, "invocation_id", inv.ID)
		}
	}
	if (code >= http.StatusBadRequest && code < http.StatusInternalServerError) ||
		(code == http.StatusInternalServerError && isHandlerErrorResult(body)) {
		// A 4xx or the runner's explicit handler_error means the invocation
		// reached customer code and cannot recover by moving to another VM.
		inv.State = state.InvocationFailed
	} else {
		inv.State = state.InvocationDispatching
	}
	return inv, code, append([]byte(nil), body...), nil
}

// marketJobReporter finds the marketplace call a job serves and records what
// the app reported for it.
type marketJobReporter interface {
	JobCall(ctx context.Context, invocationID string) (marketstore.ServedCall, error)
	ReportJob(ctx context.Context, invocationID string, meters map[string]int64, toolResult bool) error
	RefuseJob(ctx context.Context, invocationID string, refusal []byte) error
}

// reportMarketJob stores the units of a marketplace call before its job is
// marked complete. Without them a call priced per unit is free, and so is a
// tool call whose result the gateway did not report.
func (a *synthAdapter) reportMarketJob(ctx context.Context, req *http.Request, invocationID string, toolResult bool) {
	meters, ok := gateway.MarketJobMeters(req)
	if !ok || len(meters) == 0 && !toolResult || a.marketJobs == nil {
		return
	}
	if err := a.marketJobs.ReportJob(ctx, invocationID, meters, toolResult); err != nil {
		a.log.Error("gateway: marketplace job usage not recorded", "err", err, "invocation_id", invocationID)
	}
}

// serveSyntheticForward translates the HTTP abort signal at the buffered
// invocation boundary. A partial response cannot become a completed result.
// adr: 570
func serveSyntheticForward(ctx context.Context, handler http.Handler, w http.ResponseWriter, r *http.Request) (err error) {
	defer func() {
		if caught := recover(); caught != nil {
			abort, ok := caught.(error)
			if !ok || !errors.Is(abort, http.ErrAbortHandler) {
				panic(caught)
			}
			if cause := context.Cause(ctx); cause != nil {
				err = cause
			} else {
				err = fmt.Errorf("gateway synth: forwarding response aborted: %w", abort)
			}
		}
	}()
	handler.ServeHTTP(w, r)
	return nil
}

func (a *synthAdapter) prepareInvocationTarget(ctx context.Context, appID string, target gateway.Target, publish bool) (gateway.Target, error) {
	if target.AppID != "" && target.AppID != appID {
		return target, gateway.ErrTargetReadinessUnavailable
	}
	var err error
	if verifier, ok := a.backend.(interface {
		VerifyTargetReadiness(context.Context, gateway.Target) (gateway.Target, error)
	}); ok {
		target.AppID = appID
		target, err = verifier.VerifyTargetReadiness(ctx, target)
	}
	// Ownership/security verification precedes this call. Ordinary admitted
	// residents retain capacity even on readiness failure; dedicated mirrors
	// stay outside the ordinary public placement cache.
	if publish {
		if recorder, ok := a.backend.(interface{ RecordTarget(string, gateway.Target) }); ok {
			recorder.RecordTarget(appID, target)
		}
	}
	return target, err
}

func scheduledInvocationOutcomeCode(headers http.Header) string {
	values := headers.Values(api.ScheduledOutcomeCodeHeader)
	if len(values) != 1 || !workpolicy.ValidOutcomeCode(values[0]) {
		return ""
	}
	return values[0]
}

func defaultsSyntheticJSONContentType(source state.InvocationSource) bool {
	switch source {
	case state.InvocationAsyncInvoke, state.InvocationExclusiveOperation, state.InvocationQueue, state.InvocationDelayedTask, state.InvocationCron:
		return true
	default:
		return false
	}
}

func isHandlerErrorResult(body []byte) bool {
	var envelope struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(body, &envelope) == nil && envelope.Error == "handler_error"
}

// runDeps is the dependency seam for run. Tests inject net.Listen / http.Server
// wrappers so the seam is fully exercised without spawning a real daemon.
type runDeps struct {
	// invocationObserver connects the synth adapter's delivered invocations
	// to the public handler's request recorder once runWithDeps builds it
	// (invocation_telemetry.go). Nil records nothing.
	invocationObserver *invocationRequestObserver
	// credentialMatcher checks consumer keys and fork tokens against their
	// stored hashes through apid (ADR 20261029202403). Nil compares plain
	// hashes locally (unit tests).
	credentialMatcher gateway.CredentialMatcher
	// oauthConsumers enrolls MCP OAuth callers as API consumers through
	// apid (ADR-20261124094745); nil leaves them unattributed.
	oauthConsumers gateway.OAuthConsumerEnroller
	// oauthLinks links signed-in MCP callers to consumer keys they hold.
	oauthLinks gateway.OAuthConsumerLinker
	// accountTools answers MCP account tools (ADR-20261125194510).
	accountTools gateway.MCPAccountToolAnswerer
	// upgradeLinks adds apid's upgrade links to plan-limit refusals.
	upgradeLinks gateway.ConsumerUpgradeLinker
	// tenantUpgradeLinks adds tenants' plan page links to budget refusals
	// (ADR-20261219084814 §5).
	tenantUpgradeLinks gateway.TenantUpgradeLinker
	// tenantFeatures caches feature routes and customers' plan features
	// (ADR-20261221215854).
	tenantFeatures *gateway.TenantFeatures
	// credentialLinks adds apid's credentials page to missing-credential
	// refusals (ADR-20261206150000).
	credentialLinks gateway.ConsumerCredentialLinker
	// apiMonetization is the API monetization release gate
	// (ADR-20261018090210), following the api_monetization_enabled runtime
	// setting. Nil keeps monetization off.
	apiMonetization func() bool
	// awaitingResponseMax is the app-request backlog limit
	// (pkg/gateway/backlog), kept current by the runtime-config watcher from
	// gateway_awaiting_response_max. Nil holds api.GatewayAwaitingResponseMax.
	awaitingResponseMax *atomic.Int64
	// wafEmergencyRules is the edge_waf_emergency_rules set the runtime
	// config watcher applies and in-path checks read (ADR-20261202210153).
	wafEmergencyRules *edgewaf.EmergencyRules
	// platformFlags is every platform flag gatewayd-internal decides (the
	// api_monetization flag, ADR-20261020170649, the edge feature flags,
	// ADR-20261023113721, and the product capability flags,
	// ADR-20261023115741), kept current by the runtime-config watcher.
	platformFlags *platformflags.Set
	// capabilityAllowed decides product capability flags per account
	// (ADR-20261023115741) from platformFlags. Nil releases every
	// capability; runOnPool sets it.
	capabilityAllowed func(capability, accountID string) bool
	// capabilitySubject decides a capability for a full subject (account,
	// plan, organization), for the few decisions that load the account.
	// Nil releases every capability; runOnPool sets it.
	capabilitySubject func(capability string, subject platformflags.Subject) bool
	// operationsGeneralAdmission reads operations_general_admission
	// (ADR-20261017102231 amendment 2). Nil is off.
	operationsGeneralAdmission func() bool
	// operationsGeneralAdmissionKinds reads
	// operations_general_admission_kinds. Nil opens every kind.
	operationsGeneralAdmissionKinds func() []string
	// Private identity is built only with the process-wide drain tracker.
	runtimeIngressIdentity http.Handler
	// cachedHostPolicy is set unless FAAS_TRAFFIC_AUTHORITATIVE_HOST_POLICY
	// enables per-request ADR-570 host snapshots (see pgRouter).
	cachedHostPolicy bool
	listen           func(network, addr string) (net.Listener, error)
	listenPacket     func(network, addr string) (net.PacketConn, error)
	// Nil reads the system resolver configuration; tests can supply a local upstream.
	serviceDNSUpstreams func() []string
	newSrv              func(addr string, handler http.Handler) *http.Server
	backend             gateway.Backend
	// drain (issue #587 / PR-A) is the per-request WaitGroup-backed
	// drain tracker the graceful-shutdown path waits on. ONE
	// tracker per daemon, shared by Handler + InternalReverseProxy +
	// TraceHandler + control mux + raw-stream forwarder so every
	// ServeHTTP surface contributes to the same in-flight count.
	// Set in runWithDeps after construction; nil in unit tests
	// that don't exercise the shutdown path.
	drain *drain.Tracker
	// streamingEnabled (issue #471 / ADR-047) is the per-process
	// opt-in for the streaming response path. Production passes
	// envOr(TOML) || env("FAAS_GATEWAY_STREAMING"); tests leave it
	// false. The flag also drives the buffered-fallback deprecation
	// log when an SSE-emitting app lands on the legacy buffered path.
	streamingEnabled bool
	// routeMetricsEnabled (ADR-093) is the per-process operator
	// kill-switch for the per-route observability surface. When
	// false (the production default), every Handler.routeSetFor
	// lookup returns nil regardless of the per-app
	// app.RouteMetricsEnabled flag — the customer's per-app flag
	// is inert. The two flags are AND-gated in Handler.ServeHTTP.
	// Production passes env(TOML) || env("FAAS_GATEWAY_ROUTE_METRICS");
	// tests leave it false. Together with the per-app flag this
	// is the two-level opt-in the ADR promises: an operator can
	// disable wholesale on a hot day without a Postgres round-trip,
	// and a customer has to opt in per-app to use any of the
	// surface.
	routeMetricsEnabled bool
	// synth is the internal unix-socket RPC server schedd dials for cron
	// dispatch (spec §4.4, M7). nil in tests; production wires it after
	// the schedd client is dialed.
	synth               *gateway.SynthServer
	syntheticDispatcher *synthAdapter
	// egressGRPC is the ADR-046 PR-2 producer channel — a
	// *grpc.Server on a second unix socket dedicated to the egress
	// stream (one unix socket can serve either HTTP or gRPC, not
	// both; the synth socket stays HTTP). nil in tests; production
	// wires it after the Handler + EgressSink are constructed.
	egressGRPC *egressGRPCListener
	// Tests use a private ledger; an empty value retains the production path.
	egressPendingPath string
	// onHandoff stops node-level work run() started before runWithDeps once
	// a hand-off's successor serves (ADR-1736).
	onHandoff []func()
	// lastSeen flushes per-instance last_request_at to schedd (spec §4.1). nil in
	// tests (the wake/routing path doesn't need it); production wires the
	// schedFlushSink.
	lastSeen gateway.LastSeenSink
	// metrics is the process-local *gateway.Metrics bundle (Prometheus
	// collectors owned by gatewayd — separate from pkg/wire/metrics.go
	// OpsMetrics, which gatewayd does not instantiate). Constructed in run()
	// before the handler is built so the handler + warm-hint consumer +
	// top-N sampler share the same registry. Tests leave it nil; every
	// downstream consumer accepts nil safely.
	metrics *gateway.Metrics
	// opsMetrics is the *wire.OpsMetrics instance — a separate
	// Prometheus registry from `metrics` because it carries
	// daemon-wide labels (`gatewayd_*_total`) that the
	// per-process registry should not. Constructed in run()
	// (line ~635) after pgStore opens; passed into runWithDeps
	// so the Tier A9 standby write-redirect gate (B7) can
	// share the daemon-wide bundle. nil in tests.
	opsMetrics *wire.OpsMetrics
	// pool is the *pgxpool.Pool — the Tier A9
	// LeaderURLPublisher (B4) needs it to subscribe to
	// compute_node_changed via db.SubscribeWithReconnect.
	// nil in tests.
	pool *pgxpool.Pool
	// config (ADR-104 amendment 5, issue #881 Phase 4 C3) is
	// the parsed TOML config — needed by runWithDeps to read
	// the [ratelimit] mode knob and wire the production
	// CentralBackend iff cfg.RateLimit.Mode = "central".
	// nil in tests; defaultDeps leaves it nil so unit tests
	// don't need a config.
	config *Config
	// controlAddr is the loopback control-plane bind (default
	// 127.0.0.1:9090). Tests inject a free-port value via "127.0.0.1:0"
	// + the resolved listener so two tests in the same package don't race
	// for the hard-coded production port.
	controlAddr string
	// apidLoopback is the operator-configured upstream URL the apidProxy
	// forwards to (cfg.APIDLoopback / deploy/digitalocean/config/
	// gatewayd.toml `apid_loopback`). Empty in tests; run() populates it
	// from cfg before invoking runWithDeps.
	apidLoopback string
	// domains is the host layout (ADR-20261026100000). Its platform domain
	// scopes platform path reservations to platform hosts (ADR-480); empty
	// keeps the pre-ADR-480 every-host reservation.
	domains hostidentity.Domains
	// writeTimeout is the http.Server.WriteTimeout override (issue #471 /
	// ADR-047). When 0, the legacy 300 s default (spec §4.1) applies.
	// run() resolves this from cfg.ResponseWriteTimeout || api.ResponseWriteTimeoutDefault
	// so a TOML-only override (production) and a Plan-default fallback
	// (PR-B's per-plan cap lift) both flow into the listener. nil in
	// tests; the test seam injects the bit directly.
	writeTimeout time.Duration
	// readTimeout is the http.Server.ReadTimeout override (issue #995
	// Phase 3 / ADR-121). When 0, gatewayd falls back to
	// api.GatewaydInternalReadTimeoutSecondsDefault at the
	// public-listener site. The control + unix-socket listener uses
	// a tighter default (30s) set in defaultServer itself.
	readTimeout time.Duration
	// nodeCache holds the per-node *grpc.ClientConn cache plus the
	// compute_node_changed pg_notify subscriber (issue #98 / ADR-028).
	// nil in tests; production wires it after pgStore opens. PR
	// scale-out readiness: also the sink for the heartbeat goroutine
	// that bumps gateway_compute_node_changed_subscriber_alive every
	// subscriberHeartbeatInterval (30s); newNodeCache receives
	// deps.metrics for this purpose.
	nodeCache *nodeCache
	// sandboxForwarder is newSandboxForwarder's, shared by sessions' calls to
	// each other and apps' calls to sessions.
	sandboxForwarder *sandboxtcp.Forwarder
	// sandboxCallLog records both for the sessions' histories.
	sandboxCallLog *sandboxcalllog.Recorder
	// pgStore is the shared state.Store; used by the githubd proxy
	// for the issue #294 replay dedupe and by the gatewayd audit
	// emitter. nil in tests (the githubdProxy then skips the
	// replay check).
	pgStore        *state.PgStore
	trafficSession *trafficRuntimeSession
	// authMw is the pkg/auth.Middleware that powers the AppLogsHandler
	// (issue #254 / Move 4 PR-2). It hosts the bearer / session / MFA
	// / scope checks + the IDOR-safe LoadApp + the shared per-IP
	// AuthLimit bucket. nil in tests → the AppLogsHandler is constructed
	// in non-auth mode (the whitebox tests in cmd/gatewayd-internal/app_logs_test.go
	// drive `serveAppLogs` directly with a stub stream and bypass the
	// chain). ADR-046.
	authMw *authmw.Middleware
	// apiAuthLimiter is the shared per-IP bucket that backs
	// `authMw.RequireLimited`. cmd/apid carries its own instance of
	// the same bucket so the spec §11 10/min/IP rule is per-process
	// (the gatewayd-edge counter is the load-bearing one for
	// internet-facing traffic; apid's bucket is the loopback-only
	// counter for management plane traffic). nil in tests.
	apiAuthLimiter *middleware.Limiter
	// edgeChallengeSecret signs kind=challenge tokens and passes: the
	// gateway fleet key (ADR-20261102191500), and edgeChallengeKeySource
	// says where it came from. nil in tests leaves challenges unsigned.
	edgeChallengeSecret    []byte
	edgeChallengeKeySource string
	trafficDeadlines       *trafficdeadline.Signer
	// sandboxTokens verifies sandbox session tokens with apid's public keys
	// (ADR-20261027090013); nil keeps the sandbox data plane off.
	sandboxTokens *sandboxtoken.Verifier
	// sandboxResumes asks apid to resume a data-plane call's paused session
	// (ADR-20261122132055 §1); nil keeps such calls failing.
	sandboxResumes sandboxResumeClient
	// sandboxPreviewDomain is FAAS_SANDBOX_PREVIEW_DOMAIN (ADR-20261027090013
	// §11); "" keeps sandbox previews off.
	sandboxPreviewDomain string
	// sandboxResumableCalls is FAAS_SANDBOX_RESUMABLE_CALLS
	// (ADR-20270101161500 §5): calls into sessions outlive a move.
	sandboxResumableCalls bool
	trafficRevocations    *trafficrevocation.Registry
	// publicRoutingView admits ordinary public requests (ADR-20261027085556);
	// runWithDeps builds it when nil.
	publicRoutingView *publicrouting.Registry
	// financialBudgetAdmission defaults to the pgStore-backed check; outage
	// tests replace it to isolate the routing view.
	financialBudgetAdmission func(context.Context, gateway.App) error
	// rateLimitOutageGrace replaces api.TrafficRateLimitOutageGrace when
	// non-zero (negative: none); outage tests use it to cross the grace.
	rateLimitOutageGrace time.Duration
	// hostKeyDir (issue #477 / ADR-079) is the directory
	// secretbox.LoadHostKeys reads from to build the
	// multi-identity rotation-overlap slice for the basic-auth
	// unseal path. Empty = unseal disabled (unit tests + dev
	// boxes that don't have host.age loaded). Resolved from
	// FAAS_HOST_KEY_PATH (the same convention cmd/meterd +
	// cmd/vmmd use); production points at /etc/faas/keys.
	hostKeyDir string
	// edgeIdentities open app basic-auth credentials and log drain
	// headers: the edge seal-domain identity first once staged, then the
	// fleet and host identities (ADR 20261022111812).
	edgeIdentities []*agekey.Identity
	// audit is the *pkg/audit.Auditor that emits the auth.mfa_gate_hit
	// / auth.session.stolen rows. nil in tests.
	audit *audit.Auditor
	// requireAuthnAdapter (issue #560) wraps deps.authMw.Authn
	// to satisfy pkg/gateway's narrow RequireAuthnAuthenticator
	// interface. nil = authz branch disabled (preserves the
	// pre-issue public-by-default behaviour for unit tests +
	// dev boxes). Production wires this after deps.authMw is
	// constructed; the AppLogsHandler-style carve-out (only
	// when deps.authMw is non-nil) makes the wiring safe.
	requireAuthnAdapter *requireAuthnAdapter
	// keyAuthCache wraps requireAuthnAdapter so key-protected apps do not
	// read Postgres on every request; key_changed invalidates it.
	keyAuthCache *gateway.KeyAuthCache
	// requireAuthnAudit is the cmd/gatewayd-scope audit emitter
	// the per-deployment authz branch uses for the
	// instances.authn_* rows. nil = audit-disabled (tests).
	// Distinct from deps.audit (a *pkg/audit.Auditor) because
	// the gateway's narrow interface wants the
	// gatewaydAuditor.Emit(ctx, kind, subject, data) shape,
	// not the apid auditor's wider surface.
	requireAuthnAudit *gatewaydAuditor
	// edgeRulesMatcher (ADR-089 / issue #561 PR 3) is the
	// per-host LRU-backed gateway.EdgeRuleMatcher the handler
	// consults on every request before Backend.Lookup. nil =
	// matcher disabled (default; the handler's
	// matchAndSubstituteRoute short-circuits to false so the
	// legacy host→app lookup path runs unchanged). Production
	// wires a single *gatewaydEdgeRules constructed by
	// newGatewaydEdgeRules in run() so the cache + state.Store
	// loader share the same instance.
	edgeRulesMatcher *gatewaydEdgeRules
	// declaredRoutesMatcher enforces the opt-in OpenAPI/explicit route
	// contract before the handler reaches authentication or wake admission.
	declaredRoutesMatcher *declaredRoutesMatcher
	// routeLabelPins keeps route labels the route health guard or production
	// monitor selects in a full route set (ADR-20261028110044 amendment 4).
	routeLabelPins *routeLabelPins
	// edgeJWKSAdapter (ADR-091 PR 5) is the JWT verifier handle
	// consulted by applyEdgeRuleJWT. nil = JWT kind disabled
	// (pre-PR-5 + dev posture; matches edgeRulesAudit nil
	// allowance). Production wires a real adapter backed by
	// pkg/edgejwks.NewCache + pkg/edgejwks.NewVerifier.
	edgeJWKSAdapter *edgeJWKSAdapter
	// edgeValidateAdapter (PR-B) is the validate handle consulted
	// by applyEdgeRuleValidate. nil = validate kind disabled
	// (pre-PR-B + dev posture; mirrors edgeJWKSAdapter's
	// nil-allowance). Production wires a real adapter backed by
	// pkg/edgevalidate.NewManager; the loader calls CompileSchema
	// through this adapter on every kind=validate rule at
	// loadHost time, and the applier calls Validate through it
	// on every matched rule.
	edgeValidateAdapter *edgeValidateAdapter
	// edgeRulesAudit (ADR-089 PR 3) is the audit thin wrapper
	// the handler's edge_rule.route_matched / edge_rule.route_blocked
	// rows go through. nil = audit-disabled (matches the
	// WithRequireAuthn audit nil-allowance).
	edgeRulesAudit *gatewaydEdgeRulesAud
	// geoReader (ADR-091 D21) is the pkg/geoip.Reader consulted
	// by applyEdgeRuleGeo. nil = geo kind disabled (pre-PR-7 +
	// file-missing posture; matches the WithEdgeRules nil-allowance).
	// Production wires a real reader backed by the DB-IP Lite
	// .mmdb file at FAAS_GEOIP_DB_PATH; a missing file logs a
	// WARN and the reader stays nil so the daemon boots cleanly.
	geoReader *geoip.Reader
	// geoWatcher (ADR-091 D21) is the periodic refresh goroutine.
	// nil = no auto-refresh (the file is sourced from the operator,
	// not auto-downloaded). Production wires a Watcher with a
	// 168h (weekly) cadence if FAAS_GEOIP_AUTO_REFRESH=1.
	geoWatcher *geoip.Watcher
	// asnReader / asnWatcher back the asn match field (ADR-966).
	asnReader  *geoip.Reader
	asnWatcher *geoip.Watcher
	// publicAuthCache (issue #477 / ADR-079) is the unsealed
	// basic-auth credential cache shared between the Handler
	// (enforcePublicAuthBasic reads through it) and the
	// PGBackend (InvalidatePublicAuth drops it on
	// db.NotifyKeyChanged). nil = no caching; the basic-auth
	// path unseals per-request. Production wires a single
	// gateway.NewPublicAuthCache() constructed in run().
	publicAuthCache *gateway.PublicAuthCache
	// responseCache is the one process-local response cache shared by the
	// request handler and PGBackend invalidation subscriber. Both consumers
	// must receive the same instance: the handler serves and stores entries,
	// while app/deployment/edge-rule notifications remove stale entries.
	// Production creates it in run(); nil keeps cache rules disabled in tests
	// that do not opt into this surface.
	responseCache *gateway.ResponseCache
	// publicAuthUnsealer (issue #477 / ADR-079) is the
	// gateway.PublicAuthUnsealer the basic-auth branch uses
	// to convert the secretbox-sealed BasicSealed blob into
	// the {username, password} pair. nil = unseal disabled
	// (unit tests + dev boxes that don't load host.age);
	// mode='basic' returns 500 if hit. Production wires
	// the secretbox.OpenMulti closure below.
	publicAuthUnsealer gateway.PublicAuthUnsealer
	// internalSvcVerifier (ADR-119 / issue #477 #4) is the
	// per-service public-key allowlist consulted by
	// applyIngressInternalSvc (handler.go) and
	// SynthServer.applyIngressInternalSvc (synth.go) when an
	// app's public_auth_mode='internal_only'. nil = the gate
	// is disabled — an app in internal_only mode without the
	// verifier wired would 500 (operator_error) per the
	// loud-misconfig posture in pkg/gateway/internal_svc_auth.go.
	// Production wires the env-loaded FAAS_INTERNAL_SVC_PUBKEYS
	// map below; dev boxes + tests leave it nil.
	internalSvcVerifier gateway.InternalSvcVerifier
	// scheddClient is the ScheddClient interface (production: a
	// single *scheddgrpc.Client from the per-node cache) used by
	// AppLogsHandler (issue #254 / Move 4 PR-2) and the warm hint
	// stream consumer. Phase 2 / Gate A: production wires a single
	// client from the per-node cache; multi-stream fan-in is a v1.1
	// follow-up. nil in tests (the AppLogsHandler constructor
	// guards + the carve-out is silently disabled).
	scheddClient scheddgrpc.ScheddClient
	// warmHints is the long-lived StreamWarmHints consumer
	// (ADR-025 axis 4) that drains the sticky-warm affinity
	// stream from schedd and updates the picker's hint cache.
	// nil in tests; production wires it after the schedd client
	// is dialed so the consumer goroutine shares the existing
	// /run/faas/schedd.sock connection (no second dial).
	warmHints *warmHintConsumer
	// invalidationsReady is closed by watchInvalidations once its
	// pg_notify LISTEN is actually established. It backs a /readyz signal
	// so the daemon does not report ready while route invalidations are
	// still unsubscribed.
	//
	// Without it, /readyz could return 200 between "control port bound" and
	// "LISTEN registered". A deployment_changed / app_changed notify fired
	// in that window is delivered to nobody, and the gateway serves 404 for
	// the new route until some later refresh. In production that is an LB
	// routing traffic at a gateway with a cold routing cache after a
	// restart; in CI it is the TestE2E_NormalPath_* flake.
	//
	// nil in tests that do not construct the watcher.
	invalidationsReady <-chan struct{}
	// egressTLS is the server mTLS config the egress gRPC listener
	// uses when meterd dials it from a remote compute node (ADR-052).
	// nil in tests; production wires it in run() from
	// cfg.LoadEgressTLS() so the [egress_tls_*] TOML keys apply
	// before the listener binds.
	egressTLS *tls.Config
	// scheddRouter (Phase 2 / Gate A) is the per-node schedd gRPC
	// client cache. Wired in run() from newScheddRouter. nil in
	// tests — the legacy single-sched path stays in effect.
	scheddRouter *scheddRouter
	// archiveS3 (issue #562 PR-B) is the S3 client the
	// bucket-proxy read-back handler uses to fetch archived
	// .jsonl.gz objects. Constructed in run() from the same
	// FAAS_LOG_ARCHIVE_* env vars apid uses for its shipper
	// (single source of truth on the box). nil in tests +
	// when FAAS_LOG_ARCHIVE_BUCKET is unset / unseal
	// incomplete; the handler surfaces a 503
	// log_archive_unconfigured in that branch.
	archiveS3 *logarchive.S3Client
	// archiveBucket (issue #562 PR-B) is the destination bucket
	// name the shipper writes into and the read-back handler
	// reads from. Kept separate from archiveS3.Bucket so the
	// archive handler can be tested without rebuilding the
	// client. Empty when archiveS3 is nil.
	archiveBucket string
	// capCheck: DEPLOY-1 / ADR-075 capdecl gate seam (review
	// finding M2). nil → runtimecheck.MustCheckOnBoot(capsDecl,
	// log, nil) which exits on violation in production. Tests
	// inject func() error { return nil } to bypass the live
	// /proc/self/status check (the test runner doesn't carry
	// the production capset).
	capCheck func() error
}

func defaultDeps() runDeps {
	return runDeps{
		listen:       wire.ListenInherited,
		listenPacket: wire.ListenPacketInherited,
		newSrv:       defaultServer,
		backend:      unwiredBackend{},
		controlAddr:  controlAddr,
	}
}

func defaultServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           trace.HTTPHandler("gatewayd-internal", handler),
		ReadHeaderTimeout: 10 * time.Second,
		// Issue #995 Phase 3 / ADR-121: tighten the control +
		// unix-socket listener (small, short-lived requests;
		// 30 s is plenty for a control-plane RPC, 60 s idle bounds
		// the keep-alive pool, and 1 MiB header cap keeps a
		// malformed client from widening the surface beyond
		// what gatewayd-public already enforces).
		ReadTimeout:    time.Duration(api.GatewaydInternalControlReadTimeoutSecondsDefault) * time.Second,
		WriteTimeout:   time.Duration(api.GatewaydInternalControlWriteTimeoutSecondsDefault) * time.Second,
		IdleTimeout:    time.Duration(api.GatewaydInternalControlIdleTimeoutSecondsDefault) * time.Second,
		MaxHeaderBytes: int(api.DefaultMaxHeaderBytes),
	}
}

// run is the production body, moved verbatim from cmd/gatewayd-internal/main.go
// during the Tier A7 split (PR-A moved the file, PR-B dropped the
// placeholder that was previously serving TEMPLATE_OK from this
// package; the `prod` prefix was the placeholder-era workaround so
// the two `run` symbols could coexist in `package main`).
// readyWhenClosed flips signal ready once done closes, and never otherwise.
//
// Extracted so the ordering can be tested: the whole point of the
// invalidation-subscription signal is that readiness is announced AFTER the
// LISTEN exists, not when the goroutine watching for it starts. A version
// that set the signal eagerly would reintroduce exactly the window this
// closes and would still look correct at the call site.
//
// A cancelled ctx must NOT flip the signal: shutdown is not readiness.
func readyWhenClosed(ctx context.Context, signal *gateway.ReadySignal, done <-chan struct{}) {
	go func() {
		select {
		case <-done:
			signal.Set(true, "")
		case <-ctx.Done():
		}
	}()
}

func run(ctx context.Context, log *slog.Logger) error {
	pool, err := db.OpenWithAppName(ctx, "", "faas-gatewayd-internal")
	if err != nil {
		return fmt.Errorf("gatewayd: open db: %w", err)
	}
	return runThenClosePool(ctx, log, pool.Close, func(ctx context.Context) error {
		return runOnPool(ctx, log, pool)
	})
}

// runThenClosePool runs body under a context that ends when body returns,
// and closes the pool only after that. Goroutines body starts hold pooled
// connections until their context ends (the notify hub's LISTEN connection,
// the repair pollers), and pgxpool.Close waits for every one of them. Closing
// first left a gateway that failed to start hanging instead of exiting, with
// its error never logged. The error is logged before this cleanup so it
// reaches the journal even if a close stalls.
func runThenClosePool(ctx context.Context, log *slog.Logger, closePool func(), body func(context.Context) error) error {
	bodyCtx, stop := context.WithCancel(ctx)
	err := body(bodyCtx)
	if err != nil {
		log.Error("gatewayd-internal: stopping after error", "err", err)
	}
	stop()
	closePool()
	return err
}

// runOnPool is run's body; runThenClosePool owns the pool's lifetime.
func runOnPool(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool) error {
	// ADR-733 5xx capture requests; registered with gatewayOps below.
	crashCaptureRequests := newCrashCaptureRequestCounter()
	wafEmergencyExclusionReadFailures := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "gatewayd_waf_emergency_exclusion_read_failures_total",
		Help: "ADR-20261202210153 failed reads of an app's WAF emergency rule exclusions; each fails the app's resolve (last-known-good is served within the stale window).",
	})
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return err
	}
	// Gate-B box-role gate. gatewayd-internal is a compute-only
	// daemon — it refuses to start under RoleControlPlane. The
	// role is set from TOML or FAAS_GATEWAYD_ROLE at deploy time;
	// default is RoleSingleBox so single-box dev boots unmoved.
	if err := role.Require("gatewayd-internal", cfg.Role, role.RoleSingleBox, role.RoleComputeOnly); err != nil {
		return err
	}
	// Mega-PR-A (issue #911 / ADR-110 PR-1): boot log carrying the
	// multi-box identity. Mirrors schedd/apid/meterd/githubd/
	// gatewayd-public so the playbook shape is identical across
	// daemons.
	if cfg.NodeName != "" {
		log.Info("gatewayd-internal owner node", "node_name", cfg.NodeName)
	} else {
		log.Info("gatewayd-internal: legacy single-box (cfg.NodeName empty)")
	}

	// Phase 2 / Gate A: per-node schedd client cache. Wires the
	// production dial closure (cross-box via pkg/overlay for tcp
	// targets; unix for single-box). The router's WatchNodeChanges
	// goroutine maintains the cache from compute_node_changed
	// pg_notify. The legacy FAAS_SCHEDD_SOCKET dial is still wired
	// below as a fallback for the warm-hint stream consumer and the
	// AppLogsHandler (single-stream consumers; multi-stream fan-in
	// is a v1.1 follow-up).
	pgStore := state.NewPgStore(pool)
	vmmdTLS, err := cfg.LoadVMMDPingTLS()
	if err != nil {
		return fmt.Errorf("gatewayd: load vmmd TLS: %w", err)
	}
	scheddTLS, err := cfg.LoadScheddTLS()
	if err != nil {
		return fmt.Errorf("gatewayd: load schedd TLS: %w", err)
	}
	deps := defaultDeps()
	// Credentials are resolved and matched by apid, which alone holds the key
	// their stored hashes are computed with (ADR 20261029202403).
	credentialAuth, err := dialCredentialAuth(ctx, cfg, osGetenv)
	if err != nil {
		return fmt.Errorf("gatewayd: dial apid credential auth: %w", err)
	}
	defer func() { _ = credentialAuth.Close() }()
	credentialMatcher := apidgrpc.NewCredentialMatcher(credentialAuth)
	deps.credentialMatcher = credentialMatcher
	// ADR-20261027090013: sandbox session tokens verify with apid's public
	// key, fetched over the same channel; the gateway can mint none.
	deps.sandboxTokens = sandboxtoken.NewVerifier()
	go apidgrpc.RefreshSandboxKeys(ctx, credentialAuth, deps.sandboxTokens, log)
	deps.sandboxResumes = credentialAuth
	if deps.sandboxPreviewDomain, err = api.NormalizeSandboxPreviewDomain(osGetenv("FAAS_SANDBOX_PREVIEW_DOMAIN")); err != nil {
		return fmt.Errorf("gatewayd-internal: %w", err)
	}
	deps.sandboxResumableCalls = strings.TrimSpace(osGetenv("FAAS_SANDBOX_RESUMABLE_CALLS")) == "1"
	// Operation capabilities and dev-bridge tokens are keyed under rings this
	// node never holds; apid matches them (amendment 1, decision 2).
	credhash.SetRemote(credhash.FamilyScheduler, credentialMatcher.Remote())
	credhash.SetRemote(credhash.FamilyDevBridge, credentialMatcher.Remote())
	// handoffCtx carries the work that speaks for this node's gateway rather
	// than for one request: a hand-off ends it here and the successor takes it
	// over (ADR-1736). Requests and their sinks keep ctx.
	handoffCtx, endHandoffWork := context.WithCancel(ctx)
	defer endHandoffWork()
	deps.onHandoff = append(deps.onHandoff, endHandoffWork)
	// Issue #477 / ADR-079: resolve the host key directory the
	// secretbox unsealer reads from. Mirrors the FAAS_HOST_KEY_PATH
	// convention cmd/vmmd + cmd/meterd use (same env var so an
	// operator who rotates host.age on one daemon doesn't have to
	// update a separate knob on every other daemon). Empty →
	// basic-auth unseal disabled (mode='basic' returns 500);
	// open + bearer modes don't touch it.
	//
	// **filepath.Dir convention (foot-gun warning):** the env
	// var points at a FILE (the host.age key), but the unsealer
	// reads a DIRECTORY (LoadHostKeys walks the dir for the
	// rotation-overlap pair). The filepath.Dir() call below
	// strips the file component. Operators MUST set this to a
	// concrete file path (e.g. /etc/faas/keys/host.age), NOT
	// a directory path (/etc/faas/keys/) — the difference is
	// silent because filepath.Dir accepts both. If the
	// convention ever changes, this is the line to revisit:
	// either rename the env var to FAAS_HOST_KEY_DIR (the
	// natural name) and migrate the daemons, or add an
	// explicit "must be a file path, not a directory" check
	// here. For now the convention is documented in the
	// deploy/lima/faas-metal.yaml smoke tests and the
	// README's hostKey section.
	if hp := os.Getenv("FAAS_HOST_KEY_PATH"); hp != "" {
		deps.hostKeyDir = filepath.Dir(hp)
	}
	deps.scheddRouter = newScheddRouter(pgStore, scheddTLS, nil, log)
	go deps.scheddRouter.WatchNodeChanges(ctx, pool, nil)
	// Single-stream fallback: dial the legacy schedd socket once for
	// the consumers that don't currently fan-in (warm hints, log
	// stream). On the single-box default-local fleet this dials the
	// same client the router would resolve; on a multi-box install
	// the stream comes from one schedd only and is documented as
	// such in cmd/gatewayd-internal/warmhints.go.
	sched, err := scheddgrpc.DialContext(ctx, scheddSocket, scheddTLS)
	if err != nil {
		return fmt.Errorf("gatewayd: dial schedd: %w", err)
	}
	defer func() { _ = sched.Close() }()

	// Env-derived AppsDomain wins over the TOML file so the e2e harness can
	// run without writing a TOML. The legacy path is plain :8080 with the
	// suffix filter on; the production path is certmagic + :443/:80.
	domains, err := hostidentity.DomainsFromEnv(osGetenv, cfg.AppsDomain, cfg.FileConfig)
	if err != nil {
		return fmt.Errorf("gatewayd: %w", err)
	}
	hostidentity.Configure(domains)
	deps.domains = domains
	appsDomain := domains.Apps
	tenantSurfacesFlag := runtimeconfig.NewBoolFlag(api.TenantSurfacesEnabled())
	apiMonetizationFlag := runtimeconfig.NewBoolFlag(api.APIMonetizationEnabled())
	deps.apiMonetization = apiMonetizationFlag.Load
	deps.platformFlags = platformflags.NewSet(capflags.Bootstrap(osGetenv))
	capabilitySubject, err := capabilitySubjectDecision(deps.platformFlags)
	if err != nil {
		return err
	}
	deps.capabilitySubject = capabilitySubject
	deps.capabilityAllowed = func(capability, accountID string) bool {
		return capabilitySubject(capability, platformflags.Subject{AccountID: accountID})
	}
	operationsGeneralAdmissionFlag := runtimeconfig.NewBoolFlag(false)
	deps.operationsGeneralAdmission = operationsGeneralAdmissionFlag.Load
	var operationsGeneralAdmissionKinds atomic.Pointer[[]string]
	allOperationKinds := operations.ExecutionKinds()
	operationsGeneralAdmissionKinds.Store(&allOperationKinds)
	deps.operationsGeneralAdmissionKinds = func() []string { return *operationsGeneralAdmissionKinds.Load() }
	hstsFlag := runtimeconfig.NewBoolFlag(httpsec.HSTSEnabledFromEnv(osGetenv))
	httpsec.SetHSTSEnabled(hstsFlag.Load())
	// On until the first reconcile applies the durable value, so a failed
	// reconcile keeps the clone readiness read rather than skipping it.
	fullEnvironmentClonesFlag := runtimeconfig.NewBoolFlag(true)
	authoritativeHostPolicy, err := api.TrafficAuthoritativeHostPolicyEnabled(osGetenv("FAAS_TRAFFIC_AUTHORITATIVE_HOST_POLICY"))
	if err != nil {
		return fmt.Errorf("gatewayd: %w", err)
	}
	deps.cachedHostPolicy = !authoritativeHostPolicy
	router := pgRouter{
		store:                 pgStore,
		appsSuffix:            appsSuffix(appsDomain),
		deploySuffix:          hostidentity.DeploySuffix(),
		tenantSurfacesEnabled: tenantSurfacesFlag.Load,
		fullEnvironmentClones: fullEnvironmentClonesFlag.Load,
		cachedHostPolicy:      deps.cachedHostPolicy,

		wafEmergencyExclusionReadFailures: wafEmergencyExclusionReadFailures,
	}
	// ADR-025 axis 4: sticky-warm affinity cache. Built first so the
	// picker's WarmHintFunc reads from it on every Pick. The cache
	// itself is empty at this point — it gets populated by the
	// warmHintConsumer goroutine below as the schedd stream delivers
	// events. An empty cache degrades to per-node healthyCount
	// scoring, identical to a fresh install (ADR-005 cold boot must
	// always work).
	warmHintCache := gateway.NewWarmHintCache()
	// ADR-122: keep one cache instance for both the request path and the
	// notification invalidator. The cache implementation and metrics were
	// previously present, but production never attached a cache to Handler,
	// so every configured cache rule silently fell through to a wake and all
	// response-cache counters remained zero.
	responseCache := gateway.NewResponseCache()
	if redisURL := strings.TrimSpace(osGetenv("FAAS_GATEWAY_RESPONSE_CACHE_REDIS_URL")); redisURL != "" {
		sharedCache, cacheErr := gateway.NewRedisResponseCache(ctx, redisURL)
		if cacheErr != nil {
			// Response caching is an optimization, never an availability
			// dependency. Keep the local L1 active when Redis is unavailable.
			log.Warn("distributed response cache unavailable; using local cache", "err", cacheErr)
		} else {
			responseCache.WithSharedStore(sharedCache)
			log.Info("distributed response cache enabled")
		}
	}
	defer func() { _ = responseCache.Close() }()
	deps.responseCache = responseCache
	runtimeGatewaySession, runtimeGatewaySlot := "", ""
	var runtimeActivity *activity.Tracker
	runtimeDrainEnabled, err := privateRuntimeDrainEnabled(osGetenv)
	if err != nil {
		return err
	}
	if osGetenv("FAAS_RUNTIME_UPGRADE_ROUTING_CONFIRMATION") == "1" {
		runtimeGatewaySession = uuid.NewString()
		runtimeGatewaySlot = strings.TrimSpace(osGetenv("FAAS_RUNTIME_UPGRADE_GATEWAY_SLOT_ID"))
		if err := gatewayconfirmation.ValidateIdentity(runtimeGatewaySlot, runtimeGatewaySession); err != nil {
			return fmt.Errorf("private runtime gateway slot configuration: %w", err)
		}
		runtimeActivity, err = activity.New(runtimeGatewaySession)
		if runtimeDrainEnabled {
			runtimeActivity, err = activity.NewWithFences(runtimeGatewaySession)
		}
		if err != nil {
			return fmt.Errorf("private runtime gateway activity configuration: %w", err)
		}
		log.Info("gatewayd: private runtime routing confirmation enabled", "gateway_session_id", runtimeGatewaySession, "gateway_slot_id", runtimeGatewaySlot)
	}
	deps.runtimeIngressIdentity, err = privateRuntimeIngressIdentity(osGetenv, runtimeGatewaySlot, runtimeGatewaySession)
	if err != nil {
		return err
	}
	backend := gateway.NewPGBackend(router, sched, log).
		WithAccountAppLister(accountAppIDLister(pgStore)).
		WithTargetReadinessLoader(newTargetReadinessLoader(pgStore)).
		WithTargetPlacementLoader(newTargetPlacementLoader(pgStore)).
		WithProjectReleaseResolver(func(ctx context.Context, appID, scope, requestedID string) (string, string, error) {
			releaseID, deploymentID, err := pgStore.ResolveProjectRelease(ctx, appID, scope, requestedID)
			if errors.Is(err, state.ErrNotFound) {
				return "", "", gateway.ErrReleaseGone
			}
			return releaseID, deploymentID, err
		}).
		WithProjectCanaryResolver(func(ctx context.Context, appID, scope, key string) (string, string, error) {
			releaseID, deploymentID, err := pgStore.ResolveProjectCanary(ctx, appID, scope, key)
			if errors.Is(err, state.ErrNotFound) {
				err = gateway.ErrReleaseGone
			}
			return releaseID, deploymentID, err
		}).
		WithRevisionPinResolver(func(ctx context.Context, appID, scope, deploymentID string) (bool, error) {
			_, err := pgStore.ResolveRevisionPin(ctx, appID, scope, deploymentID)
			if errors.Is(err, state.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		}).
		WithWarmHint(warmHintCache.HintFunc()).
		WithAppResolver(func(ctx context.Context, appID string) (gateway.App, bool, error) {
			app, err := pgStore.AppByID(ctx, appID)
			if err != nil {
				if errors.Is(err, state.ErrNotFound) {
					return gateway.App{}, false, nil
				}
				return gateway.App{}, false, err
			}
			return router.toApp(ctx, app)
		}).
		WithDeploymentSmokeTargetLoader(newDeploymentSmokeTargetLoader(pgStore)).
		// ADR 20261114150000 §3: stamp each deployment's killed flags.
		WithFlagKillLoader(pgStore.FeatureFlagKillsForDeployment).
		// ADR-20261124212701: each app environment's edge-routed flags.
		WithEdgeFlagLoader(pgStore.FeatureFlagEdgeForApp).
		// ADR 20261119102741 §4: stamp each verified customer's cohorts.
		WithFlagCohortLoader(pgStore.AnalyticsCohortsForDeploymentCustomer).
		WithFlagEdgeCohortLoader(pgStore.AnalyticsCohortsForAppEnvironmentCustomer).
		// ADR-20261217171317 §1: stamp each verified customer's tenant plan.
		WithFlagTenantPlanLoader(pgStore.FlagTenantPlanForCustomer).
		// ADR-733: a 5xx asks for a crash capture; the store applies opt-in,
		// one-in-flight and cooldown. Off unless FAAS_CRASH_SNAPSHOTS=1.
		WithCrashCaptureRequester(crashCaptureRequester(pgStore, os.Getenv("FAAS_CRASH_SNAPSHOTS"), crashCaptureRequests)).
		// ADR-20261116120000 §3: a wake a baseline health probe alone causes
		// is recorded so meterd leaves it unbilled and schedd parks it early.
		WithPlatformProbeWakeRecorder(platformProbeWakeRecorder(pgStore, log)).
		// ADR-732: route a fork request only when the fork, its token and
		// its instance all check out (gateway.ForkTargetFromState), and the
		// fork's creator still holds the app (forkTargetLoader).
		WithForkTargetLoader(forkTargetLoader(pgStore, pgStore, time.Now, credentialMatcher)).
		WithClientForApp(func(ctx context.Context, app gateway.App) (gateway.Scheduler, bool, error) {
			cli, err := deps.scheddRouter.ScheddForApp(ctx, state.App{ID: app.ID, NodeID: app.NodeID})
			if err != nil {
				return nil, false, err
			}
			return cli, true, nil
		}).
		WithPublicAuthCache(deps.publicAuthCache).
		WithResponseCache(responseCache).
		// ADR-089 / issue #561 PR 3: arm the per-host edge-rule
		// matcher the invalidator resets on db.NotifyEdgeRuleChanged.
		// Nil-safe; production always wires a real *gatewaydEdgeRules
		// in run() above.
		WithEdgeRules(deps.edgeRulesMatcher).
		// Issue #556 / PR-B: wire the per-deployment weight
		// store so a deployment_changed notify refreshes the
		// picker's weight table. The adapter translates
		// state.Deployment to gateway.DeploymentWeightsRow
		// (the gateway package does not import pkg/state).
		WithStore(weightsStoreAdapter{store: pgStore, sessionID: runtimeGatewaySession, slotID: runtimeGatewaySlot, drainTracker: runtimeActivity, drainEnabled: runtimeDrainEnabled}).
		// Issue #72 / ADR-125: mirror dispatch and debugger replay
		// consume the same enabled-rule cache. The adapter keeps the
		// gateway package independent of pkg/state while allowing replay
		// to refresh the rule authoritatively when a notify is stale.
		WithMirrorStore(mirrorRulesStoreAdapter{store: pgStore}).
		// ADR-100 / issue #879: arm the per-surface cert-remint
		// engine so a tenant_surface_changed notification
		// re-mints the SAN-aggregated cert for the affected
		// surface. The engine is gated on
		// FAAS_TENANT_SURFACES_ENABLED (same dark-launch
		// switch as the apid HTTP surface, PR-C) so a
		// misconfigured rollout can be reverted by unsetting
		// the env var without bouncing the daemon. The
		// issuer is re-armed via WithCertIssuer below
		// (after deps.metrics is built) so the
		// gateway_tenant_surface_cert_total counter ticks
		// from boot.
		WithCertIssuer(gateCertIssuer(tenantSurfacesFlag.Load, certIssuerFor(pgStore, nil, true, dnsTokenLookupFromEnv, log)))
	// Every app slug and verified custom domain skips the new-host lookup
	// budget, so after a restart random names cannot starve real apps this
	// gateway has not yet served (ADR-20261103163954 §4).
	knownHosts := knownhosts.New(appsDomain)
	backend.PreloadKnownHosts(knownHosts)
	go knownhosts.Run(ctx, knownHosts, pgStore, log)

	// Phase 2 / Gate A: gate the resolveSched legacy fallback on the
	// active fleet. Single-box posture (only default-local active)
	// keeps the legacy fallback — every app is owned by the local
	// schedd, so a transient resolver miss is harmless. Multi-box
	// posture (any non-default-local active row) DISABLES the
	// fallback — b.sched is the legacy default-local dial and would
	// return FailedPrecondition for any foreign-owned app on transient
	// miss, surfacing as a 503 storm (PR #509 review finding F1).
	//
	// The posture check runs once at startup; subsequent compute_node
	// changes that flip the posture are out of scope (an operator
	// adding a second box restarts gatewayd alongside schedd).
	if nodes, err := pgStore.ActiveComputeNodes(ctx); err == nil {
		log.Info("gatewayd: schedd posture", "active_nodes", len(nodes))
		// Multi-host safety cluster PR-7 (audit F5): the legacy
		// single-box fallback is REMOVED. The backend always uses
		// the per-node schedd router; the resolveSched fallback
		// path is dead code. We keep the ActiveComputeNodes probe
		// so the boot log still surfaces the fleet posture, but
		// no longer use it to toggle any per-instance gate.
	} else {
		log.Warn("gatewayd: schedd posture probe failed; legacy fallback no longer exists", "err", err)
	}

	// Keep the routing + target caches fresh from apid/schedd's pg_notify
	// stream (spec §4.1): an instance state change evicts the app's cached
	// target so the next request re-resolves via an idempotent wake; an app or
	// domain change flushes the host→app routes.
	deps.trafficSession, err = newTrafficRuntimeSession(ctx, pgStore, cfg.NodeName)
	if err != nil {
		return err
	}
	invalidationsReady := make(chan struct{})
	go watchInvalidations(ctx, pool, backend, log, invalidationsReady, cfg.NodeName, deps.trafficSession)
	deps.invalidationsReady = invalidationsReady

	if runtimeGatewaySession != "" {
		var repairStore gatewayconfirmation.Store = pgStore
		if runtimeDrainEnabled {
			repairStore = gatewayconfirmation.DrainRepair{Store: pgStore, Tracker: runtimeActivity}
		}
		go gatewayconfirmation.Run(handoffCtx, repairStore, backend, log)
		go gatewayconfirmation.RunHeartbeat(handoffCtx, pgStore, runtimeGatewaySlot, runtimeGatewaySession, log)
	}
	deps.backend = backend
	// Flush per-instance last_request_at to schedd so its idle reaper sees
	// gateway traffic (spec §4.1, ADR-018) — without this a busy app parks once
	// its idle timer fires. schedd is the sole writer to `instances`, so we hand
	// it the batch over gRPC (the same client we wake through). Issue #168
	// dropped the addr→instance resolver hop: the handler now Touches by
	// instance_id directly, and schedd drops unknown ids on its side.
	// Phase 2 / Gate A: the flush is partitioned by instance.node_id
	// via the per-node router so touches land on the owner schedd.
	deps.lastSeen = newSchedFlushSink(deps.scheddRouter, pgStore, log)
	// Internal unix-socket RPC for schedd's cron dispatch loop (spec §4.4,
	// M7). Routes a synthetic wake through schedd so metering + the
	// per-minute sampler see the live instance. lastSeen-touches for cron
	// traffic land in a follow-up once we expose an app-scoped touch RPC
	// (today schedd's ReportActivity takes instance_ids, which the synth
	// path doesn't have without a Wake first). Phase 2 / Gate A: synth
	// calls resolve the owner schedd per app via the router — they no
	// longer dial the legacy single schedd.
	var synth *synthAdapter
	deps.invocationObserver = &invocationRequestObserver{}
	deps.tenantFeatures = gateway.NewTenantFeatures(tenantFeatureStore{store: pgStore}, log)
	synth = &synthAdapter{
		marketJobs:      marketstore.New(pool),
		tenantFeatures:  deps.invocationTenantFeatures,
		backend:         backend,
		store:           pgStore,
		log:             log,
		requestObserver: deps.invocationObserver,
		answerWriters:   make(chan struct{}, api.ReleaseEventExecutionAnswerWriters),
		wake: func(ctx context.Context, appID string) error {
			// wake_id is discarded on the synth path (gaps analysis
			// 2026-07-23): synthesized requests don't return a
			// response header to a customer, so x-faas-wake-id has
			// no consumer here. AdmitInstance is still called for
			// the admit + boot side effects.
			//
			// method is discarded for the same reason: the
			// wake-locality counter is observed at the public
			// handler's after-proxy chokepoint, not on the synth
			// path. Synth traffic is operational (cron, per-minute
			// sampler), not customer traffic, and would skew the
			// "what fraction of admissions were local" reading.
			//
			// Phase 2 / Gate A: resolve the owner schedd via the
			// per-node router so the cron path lands on the right
			// box.
			app, err := pgStore.AppByID(ctx, appID)
			if err != nil {
				return err
			}
			cli, err := deps.scheddRouter.ScheddForApp(ctx, app)
			if err != nil {
				return err
			}
			var identity api.PlatformIdentity
			var instanceID, nodeID, deploymentID, wakeID string
			var atCapacity bool
			var port int
			var admitErr error
			if rich, ok := cli.(interface {
				AdmitInstanceWithIdentity(context.Context, string, string, string, string) (string, string, string, string, int32, bool, int, api.PlatformIdentity, error)
			}); ok {
				instanceID, nodeID, deploymentID, wakeID, _, atCapacity, port, identity, admitErr = rich.AdmitInstanceWithIdentity(ctx, appID, "", "", schedpkg.TriggerGateway)
			} else {
				instanceID, nodeID, deploymentID, wakeID, _, atCapacity, port, admitErr = cli.AdmitInstance(ctx, appID, "", "", schedpkg.TriggerGateway)
			}
			err = admitErr
			if err == nil && !atCapacity {
				err = backend.RecordTargetWithReadiness(ctx, appID, gateway.Target{
					AppID:               appID,
					InstanceID:          instanceID,
					NodeID:              nodeID,
					DeploymentID:        deploymentID,
					WakeID:              wakeID,
					Port:                port,
					Region:              identity.Region,
					CommitSHA:           identity.CommitSHA,
					DeploymentTag:       identity.DeploymentTag,
					DeploymentCreatedAt: identity.DeploymentCreatedAt,
					ImageDigest:         identity.ImageDigest,
				})
			}
			return err
		},
		// Wake the instance, then deliver the synthetic envelope through
		// the same HTTP→vmmd bridge used by public traffic. The live
		// instance handle is echoed back on the returned Invocation so
		// schedd can StampInstanceInvocation; without it the meter's
		// per-instance count lands on 0.
		invoke: func(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error) {
			acceptedAt := time.Now()
			ctx = gateway.WithStartTime(ctx, acceptedAt)
			ctx = gateway.WithWakeTimelineStart(ctx, acceptedAt)
			inv.AppID = appID
			inv, version, err := state.ResolveInvocationVersion(ctx, pgStore, inv)
			if err != nil {
				return inv, fmt.Errorf("synth invoke resolve version: %w", err)
			}
			app, err := pgStore.AppByID(ctx, appID)
			if err != nil {
				return inv, fmt.Errorf("synth invoke resolve app %s: %w", appID, err)
			}
			cli, err := deps.scheddRouter.ScheddForApp(ctx, app)
			if err != nil {
				return inv, fmt.Errorf("synth invoke resolve schedd %s: %w", appID, err)
			}
			woke, err := wakeForSynth(ctx, synthScheddWake(cli, appID, version.DeploymentID, version.Scope), synthWakeSleep)
			if err != nil {
				return inv, fmt.Errorf("synth invoke wake %s: %w", appID, err)
			}
			identity := woke.identity
			instanceID, nodeID, deploymentID, wakeID, port := woke.instanceID, woke.nodeID, woke.deploymentID, woke.wakeID, woke.port
			target := gateway.Target{
				AppID:               appID,
				InstanceID:          instanceID,
				NodeID:              nodeID,
				DeploymentID:        deploymentID,
				WakeID:              wakeID,
				Port:                port,
				Region:              identity.Region,
				CommitSHA:           identity.CommitSHA,
				DeploymentTag:       identity.DeploymentTag,
				DeploymentCreatedAt: identity.DeploymentCreatedAt,
				ImageDigest:         identity.ImageDigest,
			}
			if err := synth.verifyInvocationScopeTarget(ctx, appID, version.Scope, target); err != nil {
				return inv, err
			}
			backend.RecordTarget(appID, target)
			inv.InstanceID = instanceID
			return synth.forwardInvocation(ctx, target, inv)
		},
		invokeWithStatus: func(ctx context.Context, appID string, inv state.Invocation, version state.InvocationVersion) (state.Invocation, int, error) {
			acceptedAt := time.Now()
			ctx = gateway.WithStartTime(ctx, acceptedAt)
			ctx = gateway.WithWakeTimelineStart(ctx, acceptedAt)
			inv.AppID = appID
			app, err := pgStore.AppByID(ctx, appID)
			if err != nil {
				return inv, 0, fmt.Errorf("synth invoke resolve app %s: %w", appID, err)
			}
			cli, err := deps.scheddRouter.ScheddForApp(ctx, app)
			if err != nil {
				return inv, 0, fmt.Errorf("synth invoke resolve schedd %s: %w", appID, err)
			}
			wakeScope := version.Scope
			woke, err := wakeForSynth(ctx, synthScheddWake(cli, appID, version.DeploymentID, wakeScope), synthWakeSleep)
			if err != nil {
				return inv, 0, fmt.Errorf("synth invoke wake %s: %w", appID, err)
			}
			identity := woke.identity
			instanceID, nodeID, deploymentID, wakeID, port := woke.instanceID, woke.nodeID, woke.deploymentID, woke.wakeID, woke.port
			if version.DeploymentID != "" && deploymentID != version.DeploymentID {
				return inv, 0, fmt.Errorf("synth invoke woke deployment %s instead of pinned %s", deploymentID, version.DeploymentID)
			}
			target := gateway.Target{AppID: appID, InstanceID: instanceID, NodeID: nodeID, DeploymentID: deploymentID, WakeID: wakeID, Port: port, Region: identity.Region, CommitSHA: identity.CommitSHA, DeploymentTag: identity.DeploymentTag, DeploymentCreatedAt: identity.DeploymentCreatedAt, ImageDigest: identity.ImageDigest}
			if err := synth.verifyInvocationScopeTarget(ctx, appID, version.Scope, target); err != nil {
				return inv, 0, err
			}
			backend.RecordTarget(appID, target)
			inv.InstanceID = instanceID
			inv.ResolvedDeploymentID = deploymentID
			if inv.Source == "esm" && inv.Attempts > 0 && inv.DeploymentScope == "production" && inv.QueueBindingID != "" && app.Manifest.ExecutionMode == api.ExecutionModeWorker {
				if err := pgStore.BeginProjectWorkerJobEvidence(ctx, inv); err != nil {
					return inv, 0, err
				}
				inv.WorkerJobEvidence = true
			}
			return synth.forwardInvocationWithStatus(ctx, target, inv)
		},
	}
	// Construct the SynthServer before wiring the gate — the
	// WithInternalSvcVerifier / WithMetrics / WithAudit /
	// WithAppModeLookup chain below mutates deps.synth in place.
	// Round-4 rebase: the previous round had this on a separate
	// line in main; the merge put it on the closing-brace line
	// of the synthAdapter struct literal, which broke the compile.
	// Restoring the off-the-brace call keeps both sides readable.
	deps.synth = gateway.NewSynthServer(gatewaydInternalSocket, synth, log)
	if hop := binaryHopSocket(); hop != "" {
		deps.synth.WithBinaryHop(hop)
	}
	deps.syntheticDispatcher = synth
	deps.synth.WithWorkerJobEvidence(pgStore.FinishProjectWorkerJobEvidence)
	// ADR-119 — wire synth-side metrics and audit. The verifier is loaded
	// later. runWithDeps attaches the actual startup store's verified mode
	// projection before serving, preserving lookup errors rather than an allow.
	deps.synth.WithMetrics(deps.metrics).WithAudit(deps.requireAuthnAudit.Emit).
		// ADR-1180: trigger batch records run as long as the app's
		// invocations may.
		WithInvocationTimeout(synth.invocationTimeout)
	deps.synth.WithWorkflowAdmission(func(ctx context.Context, appID, runID, platformTenantID, stepName string, attempt int) error {
		run, err := pgStore.GetWorkflowRun(ctx, runID)
		if err != nil {
			return fmt.Errorf("load workflow run: %w", err)
		}
		if run.AppID != appID || run.PlatformTenantID != platformTenantID {
			return fmt.Errorf("workflow run app or tenant identity does not match")
		}
		if run.Status != state.WorkflowRunStatusRunning {
			return fmt.Errorf("workflow run is %s", run.Status)
		}
		steps, err := pgStore.GetWorkflowSteps(ctx, runID)
		if err != nil {
			return fmt.Errorf("load workflow steps: %w", err)
		}
		for _, step := range steps {
			if step.StepName != stepName {
				continue
			}
			if step.Status != state.WorkflowStepStatusRunning || step.Attempt != attempt {
				return fmt.Errorf("workflow step is no longer active")
			}
			return nil
		}
		return fmt.Errorf("workflow step %q not found", stepName)
	})
	deps.synth.WithManagedWorkflowOperationIdentity(func(ctx context.Context, appID, runID, stepName string) (string, bool, error) {
		run, err := pgStore.GetWorkflowRun(ctx, runID)
		if err != nil || run.AppID != appID {
			return "", false, errors.New("workflow run is unavailable")
		}
		var definition api.WorkflowSpec
		if err := json.Unmarshal(run.DefinitionSnapshot, &definition); err != nil {
			return "", false, fmt.Errorf("decode managed workflow definition: %w", err)
		}
		enabled := false
		for _, step := range definition.Steps {
			if step.Name == stepName {
				enabled = step.ManagedOperation
				break
			}
		}
		if !enabled {
			return "", false, nil
		}
		app, err := pgStore.AppByID(ctx, appID)
		if err != nil || app.AccountID == "" {
			return "", false, errors.New("workflow application owner is unavailable")
		}
		return app.AccountID, true, nil
	})
	// Process-local Prometheus registry (spec §12). Constructed here so
	// every downstream consumer — handler, warm-hint consumer, top-N
	// sampler — shares the same registry. The registry is exposed via
	// :9090/metrics by gateway.RunControlServer; the gate/handler pick
	// it up via deps.metrics in runWithDeps.
	//
	// ADR-068 / Tier A7 split: TLS termination moved to gatewayd-public
	// (certmagic, httpsec, :443/:80 ACME mux). This daemon stays
	// plain HTTP on :8080; the resolved-TLS branch was removed in PR-A.
	deps.metrics = gateway.NewMetrics()
	// ADR-201: surface the closed-vocabulary retry/breaker series from
	// process start so an operator alerting on `rate(...) == 0` is not
	// reading a cold-start absence as a healthy zero.
	deps.metrics.PreInstantiateTrafficResilience()
	backend.WithMetrics(deps.metrics)
	apps, err := pgStore.ListAllApps(ctx)
	if err != nil {
		return fmt.Errorf("pre-instantiate app request metrics: %w", err)
	}
	for _, app := range apps {
		deps.metrics.PreInstantiateApp(app.ID)
	}

	// ADR-100 / issue #879: re-arm the per-surface cert-remint
	// engine with the now-built metrics registry so
	// gateway_tenant_surface_cert_total{result,kind} ticks from
	// boot. The earlier WithCertIssuer call (in the chained
	// builder above) ran with a nil metrics pointer because
	// deps.metrics didn't exist yet; ObserveTenantSurfaceCert
	// guards on nil but skipping the increment in production
	// made the dashboard panel observability-dead. The feature
	// flag is the same env var (PR-C dark-launch switch).
	backend.WithCertIssuer(gateCertIssuer(tenantSurfacesFlag.Load, certIssuerFor(pgStore, deps.metrics, true, dnsTokenLookupFromEnv, log)))

	// PR-D commit 3: cert-renewer goroutine. Periodically
	// re-mints tenant surfaces whose cert_not_after < now +
	// CertRenewBeforeNotAfterDays. The renewer rides the
	// existing pg_notify pipeline (TouchTenantSurfaceForRenewal
	// bumps updated_at → trigger fires → subscriber dispatches
	// to CertIssuer.RequestCertForSurface), so the state
	// machine stays single-writer.
	//
	// The renewer stays alive while the flag is off and gates each
	// tick, so a durable hot enable takes effect without restarting
	// gatewayd-internal.
	renewer := gateway.NewSurfaceCertRenewer(pgStore, log).SetEnabled(tenantSurfacesFlag.Load)
	go renewer.Run(handoffCtx)
	// Custom wildcard claims have a separate lifecycle and keep recovering
	// while tenant surfaces are disabled. Caddy mode skips legacy work.
	go gateway.NewCustomDomainCertRenewer(pgStore, backend, log).Run(handoffCtx)

	// ADR-132: routing and certificate lifecycle consume the same durable
	// runtime flag as apid. The watcher applies only acknowledged values and
	// repairs missed notifications on its five-second interval.
	if pool != nil {
		runtimeCtx, runtimeCancel := context.WithCancel(ctx)
		defer runtimeCancel()
		// ADR-20261101215228: per-instance request limits.
		requestConcurrency := &runtimeconfig.RequestConcurrency{}
		deps.awaitingResponseMax = new(atomic.Int64)
		deps.awaitingResponseMax.Store(api.GatewayAwaitingResponseMax)
		deps.wafEmergencyRules = edgewaf.NewEmergencyRules(log)
		wafEmergency := &wafEmergencyApplier{rules: deps.wafEmergencyRules, revisions: pgStore,
			disabled: os.Getenv("FAAS_EDGE_WAF_INLINE_DISABLED") == "1", log: log}
		keys, apply := runtimeconfig.WithPlatformFlags(
			append([]string{runtimeconfig.KeyTenantSurfaces, runtimeconfig.KeyHSTS, runtimeconfig.KeyAPIMonetization, runtimeconfig.KeyFullEnvironmentClones, runtimeconfig.KeyOperationsGeneralAdmission, runtimeconfig.KeyOperationsGeneralAdmissionKinds, runtimeconfig.KeyGatewayAwaitingResponseMax, api.EdgeWAFEmergencyRulesKey}, runtimeconfig.RequestConcurrencyKeys...),
			func(ctx context.Context, key string, value json.RawMessage, version int64) error {
				if handled, err := requestConcurrency.Apply(key, value); handled {
					return err
				}
				if handled, err := runtimeconfig.ApplyGatewayAwaitingResponseMax(deps.awaitingResponseMax, key, value); handled {
					return err
				}
				if key == api.EdgeWAFEmergencyRulesKey {
					return wafEmergency.apply(ctx, value, version)
				}
				if key == runtimeconfig.KeyOperationsGeneralAdmissionKinds {
					kinds := generaladmission.KindsFromSetting(value)
					operationsGeneralAdmissionKinds.Store(&kinds)
					return nil
				}
				enabled, err := runtimeconfig.Bool(value)
				if err != nil {
					return err
				}
				switch key {
				case runtimeconfig.KeyTenantSurfaces:
					tenantSurfacesFlag.Store(enabled)
				case runtimeconfig.KeyFullEnvironmentClones:
					fullEnvironmentClonesFlag.Store(enabled)
				case runtimeconfig.KeyOperationsGeneralAdmission:
					operationsGeneralAdmissionFlag.Store(enabled)
				case runtimeconfig.KeyAPIMonetization:
					apiMonetizationFlag.Store(enabled)
				case runtimeconfig.KeyHSTS:
					hstsFlag.Store(enabled)
					httpsec.SetHSTSEnabled(enabled)
				}
				return nil
			}, deps.platformFlags)
		watcher := runtimeconfig.New(pgStore, pool, keys, apply, log)
		watcher.Daemon = "gatewayd-internal" // ADR-1700 apply receipts
		if err := watcher.Reconcile(runtimeCtx); err != nil {
			log.Warn("gatewayd: initial runtime config reconcile failed", "err", err)
		}
		go func() {
			if err := watcher.Run(runtimeCtx); err != nil && !runtimeconfig.IsContextDone(err) {
				log.Error("gatewayd: runtime config watcher exited", "err", err)
			}
		}()
	}

	// Forward the operator-configured apid loopback URL through the
	// test seam so runWithDeps can stay TOML-free (issue #85).
	deps.apidLoopback = cfg.APIDLoopback
	// Issue #98 / ADR-028, plumbed via issue #120: per-node vmmd
	// client cache. The dial closure routes through pkg/overlay so the
	// cross-box dial primitive lives in one place; mTLS material is
	// loaded from the [vmmd_tls_*] TOML keys (mirroring schedd's
	// cmd/schedd/config.go LoadVMMTLS). For single-box deployments
	// all three paths are empty and LoadVMMDPingTLS returns nil,
	// which overlay.Dial (and the underlying wire.DialContext)
	// accepts on unix targets. Subscribing to compute_node_changed
	// runs in a goroutine that dies with ctx.
	// (vmmdTLS was loaded earlier in run() — see the scheddRouter
	// wiring above. The same TLS bundle is shared with the vmmd
	// node cache.)
	// ADR-052: load the server mTLS material the egress gRPC
	// listener uses when meterd dials it from a remote compute
	// node. Empty cluster returns (nil, nil); partial cluster is
	// rejected with the egress_tls_* field names.
	deps.egressTLS, err = cfg.LoadEgressTLS()
	if err != nil {
		return fmt.Errorf("gatewayd: load egress TLS: %w", err)
	}
	// PR scale-out readiness: thread *gateway.Metrics into the node
	// cache so the WatchEvictions heartbeat goroutine has a sink for
	// gateway_compute_node_changed_subscriber_alive. deps.metrics is
	// always non-nil after NewMetrics (cmd/gatewayd-internal/main.go:284).
	//
	// issue #517 / PR-C / ADR-064: thread the events Platform into
	// the node cache so the forwarder emits wake.proxy_first_byte
	// on the first downstream byte. The Platform writes the events
	// row + bumps wake_phase_emitted_total{wake.proxy_first_byte}.
	// We do NOT pass a Broadcaster — gatewayd is the public
	// listener (CLAUDE.md ownership), not an SSE fan-out source.
	gatewayOps := wire.NewOpsMetrics("gatewayd")
	wire.BootStamps(ctx, "gatewayd-internal", gatewayOps)
	wire.RegisterDefaultOps(gatewayOps)
	gatewayOps.Registry().MustRegister(crashCaptureRequests, wafEmergencyExclusionReadFailures)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(gatewayOps, pool)
	eventsPlatform := events.NewPlatform("gatewayd", pgStore, log, gatewayOps, nil)
	deps.nodeCache = newNodeCache(pgStore, vmmdTLS, log, deps.metrics, newLocalVmmd(osGetenv(localVmmdEnv) == "1", cfg.NodeName)).
		WithEvents(eventsPlatform).WithActivityTracker(runtimeActivity).
		WithForwardd(osGetenv(gateway.PreferForwarddEnv), pgStore, vmmdTLS, cfg.NodeName, deps.metrics.Registry())
	// Synthetic invocations share the same per-node HTTP→vmmd bridge as
	// public requests. This assignment happens after nodeCache creation so
	// the cache has its production mTLS/overlay wiring before schedd can
	// dispatch a cron, async, queue, or delayed-task envelope.
	synth.forward = deps.nodeCache.Forwarding()
	go deps.nodeCache.WatchEvictions(ctx, pool)
	// Issue #587 / PR-A: the raw-stream forwarder needs the drain
	// tracker so the hijacked Upgrade pump is held in the in-flight
	// count. Wired BEFORE the handler sets up WithRawForwarding
	// below so the factory closure captures the tracker.
	// nodeCache.WithDrainTracker is a no-op when deps.drain is
	// nil; see cmd/gatewayd-internal/nodecache.go for the seam.
	deps.pgStore = pgStore
	// Tier A9 / ADR-084 (PR-B sub-task B7): expose the
	// daemon-wide *wire.OpsMetrics to runWithDeps so the
	// standby write-redirect gate can increment the
	// gatewayd_internal_write_redirect_total counter
	// alongside the other daemons' bundles. The pool is
	// likewise needed by the gate's LeaderURLPublisher
	// (B4) — subscribe to compute_node_changed.
	deps.opsMetrics = gatewayOps
	deps.pool = pool
	// ADR-104 amendment 5 / issue #881 Phase 4 C3: hand the
	// parsed TOML config to runDeps so runWithDeps can read
	// the [ratelimit] mode knob and wire the production
	// CentralBackend iff cfg.RateLimit.Mode = "central".
	deps.config = cfg
	// Issue #471 / ADR-047 (PR-A): merge the per-process streaming
	// opt-in from TOML + env. Either source flips the bit. Production
	// default is false (no streaming — the legacy buffered path).
	// Tests override by setting one of the two knobs.
	deps.streamingEnabled = cfg.StreamingEnabled || streamingEnabledFromEnv()
	// ADR-093: operator kill-switch for the per-route observability
	// surface. Mirrors the streamingEnabled merge above — TOML or
	// FAAS_GATEWAY_ROUTE_METRICS flips the bit, either is sufficient.
	// The per-app flag (apps.route_metrics_enabled) is AND-gated against
	// this in Handler.routeSetFor, so flipping the kill-switch at process
	// level (via env or systemd drop-in) takes the surface offline
	// without a Postgres round-trip or a pg_notify fan-out — the
	// "operator can disable wholesale on a hot day" property the
	// two-level design promises.
	deps.routeMetricsEnabled = cfg.RouteMetricsEnabled || routeMetricsEnabledFromEnv()
	// Issue #471 / ADR-047 (PR-A): resolve the http.Server.WriteTimeout.
	// Spec §4.1 baseline is 300 s; the TOML [response_write_timeout]
	// key overrides per-cluster. PR-B lifts the per-plan cap on
	// Hobby+ to 900 s; that path flips deps.writeTimeout to the
	// per-app app.Plan.ResponseWriteTimeout() at request-init time
	// (http.Server.WriteTimeout is global, so the per-app lift needs
	// per-request bookkeeping via http.ResponseController — out of
	// scope here). 0 means "spec default"; runWithDeps fills it in.
	if cfg.ResponseWriteTimeout > 0 {
		deps.writeTimeout = cfg.ResponseWriteTimeout
	}
	// Issue #995 Phase 3 / ADR-121: resolve the http.Server.ReadTimeout
	// override (matches the ResponseWriteTimeout resolver above).
	// 0 means "use api.GatewaydInternalReadTimeoutSecondsDefault".
	if cfg.RequestReadTimeout > 0 {
		deps.readTimeout = cfg.RequestReadTimeout
	}
	// Issue #254 / Move 4 PR-2: pkg/auth.Middleware construction.
	// AppLogsHandler (cmd/gatewayd-internal/app_logs.go) shares the auth chain
	// with cmd/apid via ADR-046 — same bearer / session / MFA / scope
	// / IDOR-safe LoadApp, same per-IP AuthLimit bucket family. Session
	// cookies are opened by apid (ADR-20261102191500): opening one takes
	// the key that seals one, and a gateway must not be able to mint
	// dashboard sessions. The auditor is the same pkg/audit.Auditor
	// gatewayd already uses for githubd replay-dedupe audit rows
	// (cmd/gatewayd-internal/audit.go). The gateway fleet key keys edge
	// challenges and traffic deadlines; without it the gateway refuses to
	// start.
	fleetKey, err := loadGatewayFleetKey(osGetenv)
	if err != nil {
		return fmt.Errorf("gatewayd: %w", err)
	}
	deps.edgeChallengeSecret, deps.edgeChallengeKeySource = fleetKey, gatewayFleetKeyFleet
	deps.trafficDeadlines, err = newTrafficDeadlineSigner(fleetKey)
	if err != nil {
		return fmt.Errorf("gatewayd: traffic deadline signer init: %w", err)
	}
	deps.apiAuthLimiter = middleware.NewLimiter(middleware.AuthLimitConfig{Log: log})
	deps.audit = audit.New(pgStore, log, nil, "gatewayd")
	deps.authMw = authmw.New(
		storeAsAuthenticator(pgStore, apidgrpc.CredentialLookup{Apid: credentialAuth, Fallback: pgStore, Log: log}),
		apidgrpc.SessionVerifier{Auth: credentialAuth},
		storeAsSessionLookup(pgStore),
		auditorAsAuthAuditor(deps.audit),
		log,
		deps.apiAuthLimiter,
		// No binding-hash cross-check (ADR-076): the hash is keyed
		// by the session key, which gatewayd-internal does not hold
		// for cookies, and gatewayd-public in front of it holds none
		// either. nil ⇒ the cross-check is a no-op.
		nil,
	)
	// ADR-20261111150000: an agent key's gated request here (the developer
	// debugger tunnel) is decided, and its activity recorded, by apid, the
	// only writer of approval requests and the activity log.
	agentGate := apidgrpc.AgentGate{Auth: credentialAuth}
	deps.authMw.RemoteAgentGate, deps.authMw.ActivityRecorder = agentGate, agentGate
	// ADR-20261124094745: apid, the only writer of consumers, enrolls a
	// verified MCP OAuth caller as the app's consumer.
	deps.oauthConsumers = apidgrpc.OAuthConsumers{Auth: credentialAuth}
	deps.upgradeLinks = apidgrpc.OAuthConsumers{Auth: credentialAuth}
	deps.tenantUpgradeLinks = apidgrpc.TenantUpgradeLinks{Auth: credentialAuth}
	deps.credentialLinks = apidgrpc.OAuthConsumers{Auth: credentialAuth}
	deps.oauthLinks = apidgrpc.OAuthConsumers{Auth: credentialAuth}
	deps.accountTools = apidgrpc.OAuthConsumers{Auth: credentialAuth}
	// Issue #560: per-deployment require_authn (pro/Scale opt-in).
	// Build the narrow gateway.RequireAuthnAuthenticator
	// adapter around the production middleware and the
	// gatewayd-scope audit emitter used by every other gated
	// path. Both are nil-safe on the pkg/gateway side so a
	// future operator env-override can disable the chain
	// without code changes — for now production always wires
	// them when deps.authMw is non-nil (which it always is
	// outside unit tests).
	deps.requireAuthnAdapter = newRequireAuthnAdapter(deps.authMw, pgStore)
	if deps.requireAuthnAdapter != nil {
		deps.keyAuthCache = gateway.NewKeyAuthCache(deps.requireAuthnAdapter)
		go watchKeyChanges(ctx, pool, deps.keyAuthCache, log)
	}
	// Request-path audit rows (authn gates, edge-rule denials and matches)
	// go through one bounded async writer so attack traffic cannot turn into
	// synchronous Postgres inserts on the request path.
	requestPathAudit := newAsyncAuditStore(ctx, deps.pgStore, asyncAuditQueueCapacity, log)
	deps.requireAuthnAudit = newGatewaydAuditor(requestPathAudit, log)
	// Build the validate adapter before the edge-rule matcher captures it.
	// Assigning a nil *edgeValidateAdapter to the validateCompiler interface
	// produces a non-nil interface whose first CompileSchema call panics.
	deps.edgeValidateAdapter = newEdgeValidateAdapter(log)
	// ADR-089 / issue #561 PR 3 — build the edge-rule matcher
	// next to the requireAuthn chain so the per-host cache +
	// audit thin wrapper share the same auditor. The matcher
	// reads state.EdgeRule via the store; reset on
	// db.NotifyEdgeRuleChanged is wired via PGBackend.WithEdgeRules
	// below.
	deps.edgeRulesMatcher = newGatewaydEdgeRules(pgStore, log, deps.edgeValidateAdapter, deps.metrics).withPublicHostRouter(router)
	deps.edgeRulesMatcher.capabilityAllowed = deps.capabilityAllowed
	// The backend is constructed before the production matcher so the
	// dependency graph can be assembled in one pass. Re-attach the concrete
	// matcher here (rather than leaving a typed-nil interface in PGBackend),
	// then start the durable repair loop alongside LISTEN/NOTIFY.
	backend.WithEdgeRules(deps.edgeRulesMatcher)
	repairStore := &gatewayPolicyRepairStore{PgStore: pgStore, session: deps.trafficSession}
	go watchDurableEdgeRuleChanges(ctx, repairStore, backend, log, cfg.NodeName)
	go watchDurableCorsPresetChanges(ctx, repairStore, backend, log, cfg.NodeName)
	go watchDurableResponseCachePurges(ctx, repairStore, backend, log, cfg.NodeName)
	// App and traffic mutations still use notifications as their low-latency
	// signal. The durable broadcast ledger closes the reconnect gap for every
	// gateway replica without turning the shared notification outbox into a
	// single-consumer queue.
	go watchDurableControlPlaneChanges(ctx, repairStore, backend, log, cfg.NodeName)
	deps.declaredRoutesMatcher = newDeclaredRoutesMatcher(pgStore)
	deps.routeLabelPins = newRouteLabelPins(pgStore, log)
	deps.edgeRulesAudit = newGatewaydEdgeRulesAud(newGatewaydAuditor(requestPathAudit, log))
	// ADR-091 D21 — build the pkg/geoip.Reader backed by the
	// DB-IP Lite .mmdb file at FAAS_GEOIP_DB_PATH. The Reader
	// is nil-safe: a missing file logs a WARN and the reader
	// stays nil so the daemon boots cleanly; matching geo rules then receive
	// 503 rather than bypassing the rule. The watcher is optional and only
	// spawned when FAAS_GEOIP_AUTO_REFRESH=1 — the default is
	// operator-owned file (rsync / ConfigMap / volume mount).
	if geoipDBPath != "" {
		reader, gerr := geoip.Open(geoipDBPath, geoip.SourceDBIP, geoip.DBIPAttribution, log)
		if gerr != nil {
			log.Warn("geoip: open failed; matching geo rules will fail closed",
				"path", geoipDBPath,
				"err", gerr)
		} else {
			deps.geoReader = reader
			deps.metrics.TrackGeoIPDatabase(reader.BuildTime)
			log.Info("geoip: loaded",
				"path", geoipDBPath,
				"source", string(geoip.SourceDBIP),
				"attribution", geoip.DBIPAttribution,
				"built", reader.BuildTime().UTC().Format(time.DateOnly),
			)
			if geoipAutoRefresh == "1" {
				// 168h = 7 days. DB-IP publishes a monthly
				// snapshot; the weekly cadence is a safety
				// margin and tolerates a few days of drift.
				watcher, werr := geoip.NewWatcher(reader, 168*time.Hour, log)
				if werr != nil {
					log.Warn("geoip: watcher init failed; continuing without auto-refresh",
						"err", werr)
				} else {
					deps.geoWatcher = watcher
					// Best-effort fetch on boot so the
					// first request doesn't hit a stale
					// DB. Cancellable via the daemon's
					// shutdown context.
					if berr := watcher.WatcherOnce(ctx); berr != nil {
						log.Warn("geoip: boot refresh failed; continuing with the on-disk file",
							"err", berr)
					}
					watcher.Start(ctx)
				}
			}
		}
	}
	openASNReader(ctx, &deps, log)
	// Issue #561 / ADR-091 PR 5 — build the per-URL JWKS cache
	// + JWT verifier that applyEdgeRuleJWT consults. Lazy
	// registration on first match; the cache uses an HTTP client
	// with a 5s fetch timeout so an IdP outage can't block the
	// gateway hot path.
	deps.edgeJWKSAdapter = newEdgeJWKSAdapter(log)
	// Issue #477 / ADR-079: build the unsealed basic-auth
	// credential cache + the secretbox unsealer closure.
	// The cache is shared between the Handler (read path)
	// and the PGBackend (invalidation path on
	// db.NotifyKeyChanged). The unsealer closes over the
	// loaded host identities (the same secretbox.OpenMulti
	// path cmd/apid uses) so the gateway hot path doesn't
	// import pkg/secretbox directly. hostKeyDir follows
	// the FAAS_HOST_KEY_PATH convention (mirrors
	// cmd/meterd/main.go:983) — the same identities slice
	// the apid + meterd daemons load.
	deps.publicAuthCache = gateway.NewPublicAuthCache()
	// ADR 20261022111812: once the seal_domains role stages the edge
	// domain, its identity opens basic-auth credentials and log drain
	// headers ahead of the fleet and host identities.
	edgeRetired, err := edgeRetiredFromEnv(osGetenv)
	if err != nil {
		return err
	}
	if edgeRetired {
		log.Info("edge identity retired on this node: edge values open through secretd, verifiers and vmmd")
	}
	edgeDomainIdentities, err := loadEdgeSealDomain(osGetenv)
	if err != nil {
		return err
	}
	sealdomain.RegisterLoaded(gatewayOps.Registry(), sealdomain.Edge, len(edgeDomainIdentities) > 0)
	var legacyIdentities []*agekey.Identity
	if deps.hostKeyDir != "" {
		if identities, loadErr := secretbox.LoadFleetAndHostKeys(deps.hostKeyDir); loadErr != nil {
			log.Warn("gatewayd-internal: LoadHostKeys (rotation overlap) failed; edge credentials sealed to the fleet key will not open until next boot",
				"dir", deps.hostKeyDir, "err", loadErr.Error())
		} else {
			legacyIdentities = identities
		}
	}
	deps.edgeIdentities = edgeReaders(edgeDomainIdentities, legacyIdentities)
	if len(deps.edgeIdentities) > 0 {
		identities := deps.edgeIdentities
		deps.publicAuthUnsealer = newPublicAuthUnsealer(func() []*agekey.Identity { return identities })
		if deps.edgeRulesMatcher != nil {
			deps.edgeRulesMatcher.headerSecretOpener = newEdgeRuleHeaderSecretOpener(identities)
		}
	}
	injectEdgeHeaderSecrets, err := edgeHeaderSecretsInjectFromEnv(osGetenv)
	if err != nil {
		return err
	}
	if injectEdgeHeaderSecrets && deps.edgeRulesMatcher != nil {
		// ADR-20261110210000 slice 3i: this gateway never opens a sealed
		// request header value; the instance's vmmd does.
		deps.edgeRulesMatcher.headerSecretsInject = true
		deps.edgeRulesMatcher.headerSecretOpener = nil
		log.Info("edge rule header values are added by the instance's vmmd")
	}
	log.Info("edge seal domain", "domain_identity", len(edgeDomainIdentities) > 0, "identities", len(deps.edgeIdentities))
	// PR-3 / ADR-125 fleet-wide signing key: try the
	// cluster_signing_keys PG row FIRST so a JWT minted by
	// schedd on box A is verifiable by gatewayd-internal on
	// box B (audit F1+F20). The per-env path below is the
	// fallback for the operator-migration window (single-box
	// dev + legacy installs without `hostage-gen cluster-init`).
	rotatingVerifier := &rotatingVerifier{}
	clusterVerifier, clusterErr := loadClusterInternalSvcVerifier(ctx, pgStore)
	switch {
	case clusterErr == nil:
		if initErr := rotatingVerifier.initial(clusterVerifier); initErr != nil {
			return fmt.Errorf("gatewayd-internal: prime rotating verifier with cluster key: %w", initErr)
		}
		deps.internalSvcVerifier = rotatingVerifier
		log.Info("gatewayd-internal: internal_only verifier loaded (cluster_signing_keys)",
			"source", "cluster_signing_keys")
		// Subscribe to rotations so a cluster-init refresh lands
		// without daemon restart. Best-effort — if subscribe
		// fails the boot-time key keeps working.
		if subErr := SubscribeClusterVerifierChanges(ctx, pool, pgStore, rotatingVerifier, log); subErr != nil {
			log.Warn("gatewayd-internal: cluster verifier rotation subscribe failed; verifier frozen at boot key",
				"err", subErr.Error())
		}
	case errors.Is(clusterErr, ErrClusterVerifierUnavailable):
		log.Info("gatewayd-internal: cluster_signing_keys row missing; falling back to FAAS_INTERNAL_SVC_PUBKEYS env path")
	default:
		// Hard error — DB unreachable, parse error on
		// public_key_pem. Fall back to env path; log loudly so
		// the operator can investigate. We do NOT fail boot —
		// the env fallback is the operator-migration path and
		// must keep the box reachable.
		log.Warn("gatewayd-internal: cluster verifier load failed; falling back to FAAS_INTERNAL_SVC_PUBKEYS env path",
			"err", clusterErr.Error())
	}

	// ADR-119 — env-path fallback: load FAAS_INTERNAL_SVC_PUBKEYS
	// (JSON document mapping svcName → PEM-encoded Ed25519 public
	// key). Read once at boot; runtime rotation is a follow-up
	// (ADR-120 candidate — see plan). nil = no apps in
	// internal_only mode should be reachable, and the gate 500s
	// loudly rather than fail-open. Production wires schedd at
	// minimum; meterd / future daemons add keys to the same JSON
	// map.
	//
	// PR-3 / ADR-125 — this path runs ONLY when the cluster path
	// above returned ErrClusterVerifierUnavailable or a hard
	// error. In the cluster-OK case deps.internalSvcVerifier is
	// already the rotatingVerifier backed by cluster_signing_keys.
	if deps.internalSvcVerifier == nil {
		if rawPubkeys, ok := os.LookupEnv("FAAS_INTERNAL_SVC_PUBKEYS"); ok && rawPubkeys != "" {
			var perSvc map[string]string
			if err := json.Unmarshal([]byte(rawPubkeys), &perSvc); err != nil {
				log.Warn("gatewayd-internal: FAAS_INTERNAL_SVC_PUBKEYS is not valid JSON; internal_only mode will 500 until corrected",
					"err", err.Error())
			} else if len(perSvc) == 0 {
				log.Warn("gatewayd-internal: FAAS_INTERNAL_SVC_PUBKEYS is empty; internal_only mode will 500 until corrected")
			} else {
				deps.internalSvcVerifier = newInternalSvcVerifierFromPEMs(perSvc)
				log.Info("gatewayd-internal: internal_only verifier loaded (env)",
					"svc_count", len(perSvc),
					"source", "FAAS_INTERNAL_SVC_PUBKEYS")
			}
		}
	}
	// The synth server is constructed before key loading because its
	// dispatcher participates in the rest of the runtime wiring. Attach the
	// resolved verifier now, after the cluster-key and environment fallback
	// paths have run. Attaching the pre-load nil interface left workflow
	// admission permanently unconfigured and made every step return HTTP 500.
	if deps.internalSvcVerifier == nil {
		// ADR-20261103090000: the synth routes require a schedd token
		// only when one can be verified.
		log.Warn("gatewayd-internal: no internal-service verifier; synth routes accept requests without a scheduler token, guarded only by the public edge")
	}
	deps.synth.WithInternalSvcVerifier(deps.internalSvcVerifier)
	// The scheddClient reference is needed by AppLogsHandler (PR-2).
	// It outlives `run` because we want the AppLogsHandler to keep a
	// pointer to the same client; defers Close.
	deps.scheddClient = sched
	// Issue #562 PR-B: build the S3 client the bucket-proxy
	// read-back handler uses to fetch archived .jsonl.gz
	// objects. We re-use the same FAAS_LOG_ARCHIVE_* env vars
	// apid's shipper reads (single source of truth on the
	// box — same endpoint, region, key, secret, bucket). When
	// the bucket is unset (the disabled-path branch), the
	// handler surfaces 503 log_archive_unconfigured rather
	// than booting a half-configured client. apid is the
	// canonical shipper owner; gatewayd-internal only reads.
	// The wire-up happens AFTER the public-auth unseal so an
	// operator who rotates host.age picks up the new envelope
	// on the same boot — no separate restart needed.
	archiveCfg, archiveCfgErr := logarchive.ConfigFromEnv(os.Getenv, log)
	if archiveCfgErr == nil {
		archiveCredsPath := envOrGateway(logarchive.EnvCredentialsPath, logarchive.DefaultCredentialsPath)
		if creds, err := logarchive.ReadCredentials(archiveCredsPath); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				log.Warn("gatewayd-internal: log archive credentials unavailable; archive read-back disabled", "path", archiveCredsPath, "err", err)
			}
		} else {
			archiveCfg = archiveCfg.WithCredentials(creds)
		}
	}
	switch {
	case archiveCfgErr != nil:
		log.Warn("gatewayd-internal: log archive config parse failed; archive read-back disabled", "err", archiveCfgErr)
	case !archiveCfg.Enabled():
		log.Info("gatewayd-internal: log archive disabled (FAAS_LOG_ARCHIVE_BUCKET unset); archive read-back will return 503")
	case archiveCfg.WriteOnly:
		// ADR-20261110210000 slice 3l: this node's archive credentials
		// only create objects. Archive read-back belongs to the control
		// plane's gateways (the API host); here it answers 503.
		log.Info("gatewayd-internal: log archive credentials are write-only on this node; archive read-back is served by the control plane")
	default:
		s3c, s3Err := logarchive.NewS3Client(
			archiveCfg.Endpoint, archiveCfg.Region, archiveCfg.Bucket,
			archiveCfg.KeyID, archiveCfg.Secret,
			archiveCfg.AuthMode,
		)
		if s3Err != nil {
			log.Warn("gatewayd-internal: S3 client build failed; archive read-back disabled", "err", s3Err)
		} else {
			deps.archiveS3 = s3c
			deps.archiveBucket = archiveCfg.Bucket
			log.Info("gatewayd-internal: log archive read-back armed",
				"endpoint", archiveCfg.Endpoint,
				"region", archiveCfg.Region,
				"bucket", archiveCfg.Bucket)
		}
	}
	// ADR-025 axis 4: StreamWarmHints consumer. Long-lived
	// goroutine under the same ctx as the rest of the daemon —
	// drains the sticky-warm affinity stream from schedd into
	// the picker's hint cache. Reconnects with backoff on
	// transient errors; freezes the cache on persistent errors
	// (Phase 3 review policy). nil in tests (the e2e harness
	// doesn't drive the stream; the picker falls through to
	// per-node healthyCount as it always did).
	deps.warmHints = newWarmHintConsumer(sched, warmHintCache, log, nil)
	go deps.warmHints.Run(ctx)
	// Background answer writes each end within their own timeout; let them
	// land before the caller closes the pool.
	defer func() {
		if !synth.waitExecutionAnswers(2 * api.ReleaseEventExecutionAnswerTimeout) {
			log.Warn("gatewayd-internal: release event handler answers still recording at shutdown")
		}
	}()
	return runWithDeps(ctx, log, deps)
}

// runWithDeps is the test-friendly variant. It exercises:
//
//   - public listen on listenAddr via deps.listen / deps.newSrv (DI seam)
//   - control listen on controlAddr via gateway.RunControlServer
//   - SIGHUP-triggered rate-limit-bucket reset (same behaviour as production)
//
// Production calls run → runWithDeps(defaultDeps()); tests inject a custom
// deps.listen so they can probe a real socket without binding :8080.
func runWithDeps(ctx context.Context, log *slog.Logger, deps runDeps) error {
	if backend, ok := deps.backend.(*gateway.PGBackend); ok {
		repairCtx, stop := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() { defer close(stopped); backend.RunTargetReadinessReconciler(repairCtx) }()
		placementStopped := make(chan struct{})
		go func() { defer close(placementStopped); backend.RunTargetPlacementReconciler(repairCtx) }()
		defer func() { stop(); <-stopped; <-placementStopped }()
	}
	cleanup := &gatewayShutdownBudget{}
	cfg := deps.config
	if cfg == nil {
		cfg = &Config{}
	}
	var chaosMatchRecorder *scenarioChaosMatchRecorder
	if deps.pgStore != nil {
		chaosMatchRecorder = newScenarioChaosMatchRecorder(ctx, deps.pgStore, log)
		defer chaosMatchRecorder.Close()
	}
	// DEPLOY-1 / ADR-075 capdecl gate. gatewayd-internal is
	// unprivileged — no Allow, no Deny. The HTTP/1.1 listener,
	// the gRPC egress sink, the schedd dial, the vmmd dial and
	// every Postgres read/write in this daemon run inside the
	// unit's systemd hardening (NoNewPrivileges, ProtectSystem,
	// PrivateTmp, etc.). Any future cap_ add lands here, not
	// in the unit file, and the gate stops the daemon on boot
	// if the new cap isn't bound. The capCheck seam (review
	// finding M2) lets tests stub the live /proc/self/status
	// check.
	capCheck := deps.capCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}
	if deps.pgStore != nil && deps.trafficSession == nil {
		var err error
		deps.trafficSession, err = newTrafficRuntimeSession(ctx, deps.pgStore, cfg.NodeName)
		if err != nil {
			return err
		}
	}
	// handoffCtx carries the work that speaks for this node's gateway rather
	// than for one request: a hand-off ends it here and the successor takes it
	// over (ADR-1736). Requests and their sinks keep ctx.
	handoffCtx, endHandoffWork := context.WithCancel(ctx)
	defer endHandoffWork()
	stores := &generationStores{log: log}
	defer stores.close()
	var metricsRegisterer prometheus.Registerer
	var metricPrefix string
	if deps.opsMetrics != nil {
		metricsRegisterer = deps.opsMetrics.Registry()
		metricPrefix = deps.opsMetrics.MetricPrefix()
	}

	// Platform-owned service-proxy spans bypass the customer OTLP endpoint:
	// gatewayd-internal already knows the authorized account, so it can retain
	// those spans through apid's trusted writer without an SDK or customer API
	// key. The exporter only does in-memory accumulation on Span.End.
	var retainedSpansAcc *gateway.SpansAccumulator
	var retainedSpansWriter *apidgrpc.SpansWriterClientImpl
	var retainedSpansExporter *gateway.RetainedServiceSpansExporter
	if osGetenv("FAAS_OTEL_SPANS_WRITER_ENABLED") != "false" {
		retainedSpansAcc = gateway.NewSpansAccumulator()
		spansWriterTarget := cfg.GetSpansWriterTarget(osGetenv)
		spansWriterTLS, tlsErr := cfg.LoadAppErrorsTLS()
		if tlsErr != nil {
			return fmt.Errorf("gatewayd-internal: load retained spans writer TLS: %w", tlsErr)
		}
		var dialErr error
		retainedSpansWriter, dialErr = apidgrpc.DialSpansWriter(ctx, spansWriterTarget, spansWriterTLS)
		if dialErr != nil {
			return fmt.Errorf("gatewayd-internal: dial apid spans writer at %q: %w", spansWriterTarget, dialErr)
		}
		retainedSpansExporter = gateway.NewRetainedServiceSpansExporter(retainedSpansAcc, log)
	}

	var traceShutdown func(context.Context) error
	var traceErr error
	if retainedSpansExporter != nil {
		traceShutdown, traceErr = trace.InitTracerWithRegistryAndExporters(
			ctx,
			"gatewayd-internal",
			wire.Version,
			log,
			metricsRegisterer,
			metricPrefix,
			retainedSpansExporter,
		)
	} else {
		traceShutdown, traceErr = trace.InitTracerWithRegistry(ctx, "gatewayd-internal", wire.Version, log, metricsRegisterer, metricPrefix)
	}
	if traceErr != nil {
		if retainedSpansWriter != nil {
			_ = retainedSpansWriter.Close()
		}
		return fmt.Errorf("gatewayd-internal: init tracing: %w", traceErr)
	}

	var retainedFlushCancel context.CancelFunc
	var retainedFlushDone <-chan struct{}
	if retainedSpansAcc != nil && retainedSpansWriter != nil {
		flushInterval := 30 * time.Second
		if value := osGetenv("FAAS_OTEL_FLUSH_INTERVAL"); value != "" {
			if parsed, parseErr := time.ParseDuration(value); parseErr == nil && parsed > 0 {
				flushInterval = parsed
			} else {
				log.Warn("gatewayd-internal: invalid OTel flush interval; using default", "value", value)
			}
		}
		flushCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flushDone := make(chan struct{})
		retainedFlushCancel = cancel
		retainedFlushDone = flushDone
		go func() {
			defer close(flushDone)
			err := retainedSpansAcc.RunFlushLoop(flushCtx, gateway.FlushLoopConfig{
				Interval: flushInterval,
				// The target names the calling app, so a service binding's
				// span lands in its caller's rows only (tracing tenancy T4).
				WriteTargetFn: func(writeCtx context.Context, traceID string, summaryJSON []byte, target gateway.SpanTarget) (string, int64, error) {
					return retainedSpansWriter.WriteSummary(writeCtx, target.Request(traceID, summaryJSON))
				},
				Log: log,
				MaxSpansPerTrace: func(string) int {
					return api.MustLimitsFor(api.PlanScale).DebugTelemetrySpansPerTrace
				},
			})
			if err != nil {
				log.Error("gatewayd-internal: retained spans flush loop exited", "err", err)
			}
		}()
	}
	defer func() {
		shutdownCtx, cancel := cleanup.context(ctx)
		defer cancel()
		if err := traceShutdown(shutdownCtx); err != nil {
			log.Warn("gatewayd-internal: trace shutdown failed", "err", err)
		}
		if retainedFlushCancel != nil {
			retainedFlushCancel()
			select {
			case <-retainedFlushDone:
			case <-shutdownCtx.Done():
				log.Warn("gatewayd-internal: timed out draining retained spans")
			}
		}
		if retainedSpansWriter != nil {
			_ = retainedSpansWriter.Close()
		}
	}()

	// ADR-068 / Tier A7 split: TLS termination moved to gatewayd-public.
	// The legacy daemon always serves plain HTTP on :8080 (the e2e
	// harness path); production traffic terminates TLS at gatewayd-public
	// and proxies to the unix socket bound in cmd/gatewayd-internal/.

	counterCtx, stopCounters := context.WithCancel(ctx)
	defer stopCounters()
	retryBudget, budgetErr := buildTrafficRetryBudget(counterCtx, deps.config, deps.pool, deps.metrics, log)
	if budgetErr != nil {
		return budgetErr
	}
	retryBudget.WithObserver(deps.metrics)
	defer func() { _ = retryBudget.Close() }()
	if deps.pool != nil && deps.trafficRevocations == nil {
		var err error
		deps.trafficRevocations, err = newTrafficRevocationRegistry(counterCtx, deps.pool)
		if err != nil {
			return err
		}
	}
	if deps.trafficRevocations != nil {
		defer deps.trafficRevocations.Close()
		go deps.trafficRevocations.Run(counterCtx)
		if backend, ok := deps.backend.(*gateway.PGBackend); ok {
			backend.WithTrafficRevocations(deps.trafficRevocations)
		}
		if deps.syntheticDispatcher != nil {
			deps.syntheticDispatcher.trafficRevocations = deps.trafficRevocations
		}
	}
	if deps.synth != nil && deps.pgStore != nil {
		deps.synth.WithVerifiedAppModeLookup(deps.pgStore.ReadSyntheticIngressAuthMode)
	}
	handler := gateway.NewHandlerWith(deps.backend, deps.metrics, log).WithRetryBudget(retryBudget).
		WithTrafficDeadlines(deps.trafficDeadlines).WithTrafficRevocations(deps.trafficRevocations).
		WithSelectorSuffixes(appsSuffix(deps.domains.Apps), hostidentity.DeploySuffix())
	if deps.pgStore != nil {
		// Service calls record request metrics under the target's plan.
		handler = handler.WithAppPlanResolver(newAppPlanResolver(deps.pgStore))
		handler.WithOldTabReleases(deps.pgStore.OldTabReleases)
		handler.WithPreviewBrowserAccess(deps.pgStore.AuthorizePreviewBrowserGrant)
		handler.WithPreviewBrowserFailureRecorder(deps.pgStore.RecordPreviewBrowserRequestFailure)
	}
	// Scheduled and queued deliveries record like service calls.
	deps.invocationObserver.set(handler.RecordServiceRequest)
	if deps.financialBudgetAdmission == nil && deps.pgStore != nil {
		deps.financialBudgetAdmission = newFinancialBudgetAdmission(deps.pgStore)
	}
	if deps.financialBudgetAdmission != nil {
		handler.WithFinancialBudgetAdmission(deps.financialBudgetAdmission)
	}
	if err := configureOperationRoutes(handler, deps); err != nil {
		return fmt.Errorf("gatewayd-internal: %w", err)
	}
	if osGetenv("FAAS_PROFILING_ON_DEMAND") == "1" && deps.scheddRouter != nil {
		// ADR-1155: report requests in flight too long so the owning schedd
		// can snapshot the serving instance's stacks while they are stuck.
		watcher := gateway.NewSlowRequestWatcher(slowRequestReporter(deps.scheddRouter), log)
		go watcher.Run(ctx)
		handler.WithSlowRequestWatcher(watcher)
	}
	if osGetenv("FAAS_DEV_BRIDGE_ENABLED") == "1" && deps.pgStore != nil {
		bridgeTarget := deps.apidLoopback
		if bridgeTarget == "" {
			bridgeTarget = osGetenv("FAAS_APID_LOOPBACK")
		}
		if bridgeTarget == "" {
			bridgeTarget = "http://127.0.0.1:8081"
		}
		bridgeURL, err := url.Parse(bridgeTarget)
		if err != nil || bridgeURL.Host == "" || (bridgeURL.Scheme != "http" && bridgeURL.Scheme != "https") {
			return fmt.Errorf("invalid development bridge API target")
		}
		handler.WithDevBridge(developmentBridgeAuthorization(deps.pgStore), developmentBridgeForwarder(deps.pgStore, bridgeURL))
	}
	if strings.EqualFold(strings.TrimSpace(osGetenv("FAAS_REQUEST_AUDIT_ENABLED")), streamingFlagTrue) {
		handler.WithRequestAudit(true)
	}
	if strings.EqualFold(strings.TrimSpace(osGetenv("FAAS_API_DISCOVERY_ENABLED")), streamingFlagTrue) {
		handler.WithAPIDiscovery(true)
	}
	if deps.pgStore != nil {
		handler.WithHealthOutcomeLookup(healthOutcomeLookup(deps.pgStore))
		handler.WithMirrorResultStore(deps.pgStore).WithMirrorSlotLeaseStore(deps.pgStore)
	}
	if deps.pool != nil {
		handler.WithConcurrencyQueueAdmission(state.NewPGConcurrencyQueueAdmission(deps.pool))
	}
	// ADR-20261102081618 §5: requests a compute edge forwarded use this node's
	// instances first, responses name every node of the app, and scale-out
	// reads demand from this gateway's share. Turn it on after the edges
	// spread by node set (FAAS_EDGE_PLACEMENT_NODE_SET).
	if osGetenv("FAAS_GATEWAY_EDGE_LOCAL_FIRST") == "1" && deps.pgStore != nil && cfg.NodeName != "" {
		handler.WithEdgeLocalFirst(newLocalNodeID(deps.pgStore, cfg.NodeName).Get)
		log.Info("gatewayd-internal: edge local first on", "node_name", cfg.NodeName)
	}
	var realtimeControlProxy http.Handler
	// Managed realtime is an opt-in data plane. When the local realtimed
	// daemon socket is configured, reserve its namespace before ordinary
	// host lookup/wake so a quiet client connection does not keep an app VM
	// resident. Leaving the variable unset preserves the existing raw
	// Upgrade-bridge-only behavior for development and older deployments.
	if socket := strings.TrimSpace(osGetenv("FAAS_REALTIME_SOCKET")); socket != "" {
		if proxy := newRealtimedProxy(socket, log); proxy != nil {
			handler.WithManagedRealtime(proxy)
			log.Info("gatewayd-internal: managed realtime proxy armed", "socket", socket)
		}
		realtimeControlProxy = newRealtimedControlProxy(socket, log)
	}
	// The backend above owns invalidation; the handler owns lookup/store. Both
	// sides intentionally share deps.responseCache so a deploy or rule update
	// invalidates the exact cache serving customer traffic.
	handler.WithResponseCache(deps.responseCache)
	if deps.pgStore != nil && deps.responseCache != nil {
		handler.WithCacheWakeRefill(ctx, deps.pgStore)
	}
	if deps.declaredRoutesMatcher != nil {
		// A nil pointer in the interface would defeat the handler's nil checks.
		handler.WithDeclaredRouteMatcher(deps.declaredRoutesMatcher)
	}
	if deps.routeLabelPins != nil {
		handler.WithRouteLabelPins(deps.routeLabelPins)
	}
	if deps.pool != nil {
		routingStore := deps.pgStore
		if routingStore == nil {
			routingStore = state.NewPgStore(deps.pool)
		}
		// The authoritative host policy reads every request exactly, so it
		// has no use for the view.
		var view gateway.PublicRoutingViewSource
		if deps.cachedHostPolicy {
			if deps.publicRoutingView == nil {
				deps.publicRoutingView = publicrouting.New(routingStore)
			}
			deps.publicRoutingView.WithLogger(log)
			go deps.publicRoutingView.Run(counterCtx)
			if backend, ok := deps.backend.(*gateway.PGBackend); ok {
				backend.WithPublicRoutingView(deps.publicRoutingView)
			}
			view = deps.publicRoutingView
		}
		handler.WithPublicRoutingPolicy(publicRoutingViewPinnerFor(routingStore, view, deps.cachedHostPolicy))
	}
	if deps.declaredRoutesMatcher != nil && deps.pool != nil {
		go watchDeclaredRouteInvalidations(ctx, deps.pool, deps.declaredRoutesMatcher, log)
	}
	mode, modeErr := trafficCounterMode(deps.config)
	if modeErr != nil {
		return modeErr
	}
	var leaseCfg gateway.LeaseConfig
	leaseEnabled := false
	if deps.config != nil {
		var leaseErr error
		leaseCfg, leaseErr = deps.config.RateLimit.leaseConfig()
		if leaseErr != nil {
			return fmt.Errorf("gatewayd-internal: %w", leaseErr)
		}
		leaseEnabled = deps.config.RateLimit.Lease
	}
	if mode == "central" {
		backend, rps := buildCentralRateLimitBackend(deps.pool, log)
		if backend == nil {
			return errors.New("gatewayd-internal: ratelimit.mode central requires a Postgres pool")
		}
		handler.WithCentralBackend(backend)
		if deps.rateLimitOutageGrace != 0 {
			handler.WithRateLimitOutageGrace(deps.rateLimitOutageGrace)
		}
		// ADR-1520: spend central tokens from local leases.
		if leaseEnabled {
			handler.WithRateLimitLeasing(leaseCfg)
		}
		log.Info("gatewayd-internal: shared rate counters enabled", "rps_resolver", rpsKind(rps), "lease", leaseEnabled)
	} else {
		log.Warn("gatewayd-internal: explicit local traffic counters; fleet caps unavailable")
	}
	// Exact pre-auth routes opt into a shared source budget independently of
	// the app/account limiter mode. The handler consults this backend only for
	// routes with coordination="central"; all other requests remain local.
	if deps.pool != nil {
		preAuthBackend := state.NewPGRateLimitBackend(deps.pool)
		handler.WithPreAuthCentralBackend(preAuthBackend)
		go prunePreAuthCounters(ctx, preAuthBackend, log)
	}
	// Issue #587 / PR-A: construct the per-request drain tracker
	// the graceful-shutdown path waits on. ONE tracker per daemon
	// shared with the nodeCache raw forwarder + the control mux.
	// See pkg/gateway/drain for the WaitGroup/atomic contract.
	deps.drain = drain.NewTracker()
	handler.WithInFlightTracker(deps.drain)
	handler.SetWakeGateHook()
	// Issue #471 / ADR-047: per-process streaming opt-in. The Handler
	// buffers every response unless the flag is on; when off, a
	// misconfigured SSE-emitting app surfaces the once-per-process
	// deprecation log instead of a silent buffered blob. The flag
	// here is the merged (cfg.StreamingEnabled || env(FAAS_GATEWAY_STREAMING))
	// — run()
	// populates deps.streamingEnabled; tests inject the bit directly.
	handler.WithStreamingEnabled(deps.streamingEnabled)
	// ADR-201 §1. Two gates on purpose: FAAS_GATEWAY_RETRY turns the
	// machinery on, and a kind=retry edge rule still has to permit a replay.
	// An operator can therefore enable the flag fleet-wide and roll retry out
	// per app, rather than changing every app's behaviour at once — which is
	// why the default policy here is inert rather than a 2-attempt default.
	publicRetryEnabled := trafficResilienceEnabled("FAAS_GATEWAY_RETRY")
	handler.WithRetryEnabled(publicRetryEnabled)
	handler.WithRetryObserver(deps.metrics)
	// ADR-093: arm the per-process routeMetricsEnabled kill-switch on
	// the Handler so routeSetFor can AND the operator flag against the
	// per-app flag (apps.route_metrics_enabled). Same merge point as
	// WithStreamingEnabled above; both flags ride the same plumbing.
	handler.WithRouteMetricsEnabled(deps.routeMetricsEnabled)
	// ADR-20261024154324: bound this gateway's per-route series and drop
	// idle apps' series so the export tracks recently active apps.
	if deps.routeMetricsEnabled && deps.metrics != nil {
		deps.metrics.SetRouteSeriesBudget(routeMetricsMaxRoutesFromEnv(log), 0)
		go sweepRouteSeries(ctx, deps.metrics, log)
	}
	// Issue #560: per-deployment require_authn. The adapter
	// + auditor are nil-safe; the pre-issue public-by-default
	// behaviour is preserved for unit tests + dev boxes that
	// leave deps.requireAuthnAdapter / deps.requireAuthnAudit
	// nil. Production wires both unconditionally after
	// deps.authMw is built in run().
	if deps.keyAuthCache != nil {
		handler.WithRequireAuthn(deps.keyAuthCache, deps.requireAuthnAudit)
	} else {
		handler.WithRequireAuthn(deps.requireAuthnAdapter, deps.requireAuthnAudit)
	}
	// ADR-120: arm end-customer consumer-key authentication against the same
	// PgStore used by apid. The gateway keeps the hot-path policy and the
	// adapter translates only the narrow lookup/touch contract.
	handler.WithConsumerAuth(newConsumerAuthStore(deps.pgStore))
	if deps.credentialMatcher != nil {
		handler.WithCredentialMatcher(deps.credentialMatcher)
	}
	if deps.oauthConsumers != nil {
		handler.WithOAuthConsumers(deps.oauthConsumers)
	}
	if deps.oauthLinks != nil {
		handler.WithOAuthConsumerLinks(deps.oauthLinks)
	}
	if deps.tenantUpgradeLinks != nil {
		handler.WithTenantUpgradeLinks(deps.tenantUpgradeLinks)
	}
	if deps.tenantFeatures != nil {
		handler.WithTenantFeatures(deps.tenantFeatures)
	}
	if deps.upgradeLinks != nil {
		handler.WithUpgradeLinks(deps.upgradeLinks)
	}
	if deps.accountTools != nil {
		handler.WithMCPAccountTools(deps.accountTools)
	}
	// ADR-20261206150000: consumer credential references and refusals.
	// Enforced whatever the release flag says: the flag gates declaring.
	if creds := newConsumerCredentialStore(deps.pgStore); creds != nil {
		handler.WithConsumerCredentials(creds, deps.credentialLinks)
		if backend, ok := deps.backend.(*gateway.PGBackend); ok {
			backend.SetConsumerCredentialInvalidator(handler.InvalidateConsumerCredentials)
		}
	}
	handler.WithTenantRequestBudgetStore(newTenantRequestBudgetStore(deps.pgStore))
	if deps.pgStore != nil {
		refusals := gateway.NewTenantRefusals(deps.pgStore, log)
		handler.WithTenantRefusals(refusals)
		go refusals.Run(ctx)
		defer func() {
			shutdownCtx, cancel := cleanup.context(ctx)
			defer cancel()
			if err := refusals.Flush(shutdownCtx); err != nil {
				log.Warn("gatewayd: last customer refusals not written", "err", err)
			}
		}()
	}
	handler.WithAPIMonetization(deps.apiMonetization)
	handler.WithAPIMonetizationFlags(deps.platformFlags)
	handler.WithEdgeFeatureFlags(deps.platformFlags)
	handler.WithEdgeFlags(deps.platformFlags)
	handler.WithTrafficRevocationFenceFlags(deps.platformFlags)
	handler.WithCapabilities(deps.capabilityAllowed)
	if deps.pool != nil {
		handler.WithMarket(marketstore.New(deps.pool), appsSuffix(deps.domains.Apps))
		go handler.WatchMarket(ctx)
	}
	// ADR-978: order the warm-capacity queue by route priority. Rules are
	// read only for requests that have to queue, through a 30 s cache.
	if pgStore := deps.pgStore; pgStore != nil {
		handler.SetRoutePrioritySource(func(ctx context.Context, accountID, appID string) ([]api.RoutePriorityRule, error) {
			_, setting, err := state.EffectiveRoutePriorities(ctx, pgStore, accountID, appID)
			return setting.Routes, err
		})
	}
	if plans := newConsumerPlanStore(deps.pgStore); plans != nil {
		handler.WithConsumerPlanStore(plans)
	}
	// E2 / issue #1397: browser wake pages use the same gatewayd audit
	// writer as the auth gates so wake.page_served joins the eventual
	// scheduler wake by its real wake_id.
	handler.WithWakePageAudit(deps.requireAuthnAudit)
	// Tiered wake admission uses the same shared audit stream so operators can
	// correlate a higher-tier queue override with the two affected app IDs.
	handler.WithWakeAdmissionAudit(deps.requireAuthnAudit)
	// Per-instance request concurrency saturation uses the same shared
	// gateway audit stream so operators can correlate a full VM with the
	// wake/reaper timeline.
	handler.WithVMConcurrencyAudit(deps.requireAuthnAudit)
	// ADR-089 / issue #561 PR 3: arm the per-host edge-rule
	// matcher so ServeHTTP consults it BEFORE Backend.Lookup
	// (handler.go:1599-1618). The resolve closure wraps
	// AppBySlug so a matched route re-targets the gateway.App
	// end-to-end (handler.go:matchAndSubstituteRoute does the
	// same-account check).
	//
	// Field copy (review fix R1): every auth/forwarder-relevant
	// field on state.App MUST be copied onto the gateway.App —
	// enforceRequireAuthn reads App.RequireAuthn,
	// enforcePublicAuth reads App.PublicAuth.Mode, the streaming/
	// WS detectors read StreamingEnabled/WebSocketEnabled, per-node
	// schedd routing reads NodeID. A zero value on any of these
	// would silently disable the per-app gate ("auth remains
	// per-app on the target" promise would be broken — a target
	// with require_authn=true would suddenly appear open to the
	// inbound host's anonymous traffic after the route fires).
	// Sidecars is intentionally NOT copied: state.App doesn't
	// carry it (it lives on the deployment join), and a kind=route
	// hit never references the inbound host's sidecar roster —
	// the target's own routing resolves its own sidecars on the
	// next request to its own hostname.
	//
	// state.App does not carry Plan because it lives on accounts. Route
	// substitution therefore resolves through pgRouter.toPublicApp, including
	// its account lookup, so the account and app limiters receive the same
	// plan as the ordinary hostname path. An empty plan fails both limiters
	// closed.
	//
	// Selected target misses and policy read failures refuse the request before
	// source-app fallback. Read failures are also logged and audited. The policy
	// loader takes precedence over routeTargetResolver; both resolve through
	// toPublicApp, so an internal app is never a public route target.
	handler.WithEdgeRules(deps.edgeRulesMatcher, routeTargetResolver(deps.pgStore, log, deps.edgeRulesAudit), deps.edgeRulesAudit).WithEdgeTargetPolicyLoader(func(ctx context.Context, slug string) (gateway.App, bool, error) {
		resolved, ok, err := (pgRouter{store: deps.pgStore, cachedHostPolicy: deps.cachedHostPolicy}).resolvePublicAppSlug(ctx, slug)
		if err != nil {
			if log != nil {
				log.Warn("edge rule target policy lookup failed", "slug", slug, "err", err)
			}
			if deps.edgeRulesAudit != nil {
				subject := slug
				deps.edgeRulesAudit.Emit(ctx, "edge_rule.route_loader_error", &subject, map[string]any{
					"slug": slug, "err": err.Error(),
				})
			}
			return gateway.App{}, false, err
		}
		return resolved, ok, nil
	})
	if deps.pgStore != nil {
		handler.WithAsyncRouteEnqueuer(&asyncRouteEnqueuer{store: deps.pgStore})
	}
	// ADR-831 — kind=waf. Rule sets compile lazily on first use, so a node
	// with no WAF rules pays nothing. FAAS_EDGE_WAF_INLINE_DISABLED=1 is the
	// operator kill switch for in-path checks: warn and block rules then
	// behave like observe (amendment 4).
	wafInspector := edgewaf.New(deps.metrics, log).WithEmergencyRules(deps.wafEmergencyRules)
	go wafInspector.Run(ctx)
	handler.WithWAFInspector(wafInspector)
	if os.Getenv("FAAS_EDGE_WAF_INLINE_DISABLED") != "1" {
		handler.WithWAFInlineChecker(wafInspector)
		// ADR-20261202210153: WAF emergency rules share the in-path
		// kill switch (their slots and budget are their own).
		handler.WithWAFEmergencyChecker(wafInspector)
		log.Info("edge waf in-path checks armed", "slots", wafInspector.InlineSlots(), "slot_wait", api.EdgeWAFInlineSlotWait)
	} else {
		log.Warn("edge waf in-path checks disabled by FAAS_EDGE_WAF_INLINE_DISABLED; warn and block rules only observe and WAF emergency rules do not run")
	}
	// ADR-831 amendment 7 — kind=challenge. Tokens and passes are signed
	// with a key every gateway must share, so a pass issued by one gateway
	// is honoured by all: the gateway fleet key (ADR-20261102191500).
	// gateway_edge_challenge_key_info lets the fleet check that they agree.
	if secret, source := deps.edgeChallengeSecret, deps.edgeChallengeKeySource; secret != nil {
		key := gateway.DeriveEdgeChallengeKey(secret)
		handler.WithEdgeChallengeKey(key)
		deps.metrics.SetEdgeChallengeKey(gateway.EdgeChallengeKeyID(key), source)
		log.Info("edge challenge signing key", "source", source, "key_id", gateway.EdgeChallengeKeyID(key))
	}
	// Issue #561 / ADR-091 PR 5 — arm the per-rule JWT verifier.
	// nil-safe: deps.edgeJWKSAdapter nil falls through
	// (applyEdgeRuleJWT short-circuits, matching pre-PR-5 + dev
	// posture). Production wires a real adapter backed by
	// pkg/edgejwks.NewCache + pkg/edgejwks.NewVerifier.
	if deps.edgeJWKSAdapter != nil {
		handler.WithJWTVerifier(deps.edgeJWKSAdapter)
	}
	if deps.pgStore != nil {
		handler.WithPlatformTenantExternalRefResolver(newPlatformTenantExternalRefResolver(deps.pgStore))
	}
	// ADR-091 D21 — arm the geoip reader that applyEdgeRuleGeo
	// consults. nil-safe: deps.geoReader nil (file missing or
	// FAAS_GEOIP_DB_PATH empty) keeps the gate disabled; the
	// matcher still surfaces a geo rule, but the lookup is a
	// no-op and the gate fail-opens.
	if deps.geoReader != nil {
		handler.WithGeoReader(deps.geoReader)
	}
	if deps.asnReader != nil {
		handler.WithASNReader(deps.asnReader)
	}
	// ADR-973 — verified crawlers via forward-confirmed reverse DNS.
	// ADR-20261022083601 — plus operators' published IP ranges, which apid
	// stores and this gateway rereads: search crawlers verify without DNS,
	// and AI crawlers verify at all. Without the store the ranges stay
	// empty.
	botVerifier := gateway.NewBotVerifier(nil)
	if rangeStore, ok := any(deps.pgStore).(state.EdgeCrawlerRangesReader); ok && deps.pgStore != nil {
		crawlerRanges := gateway.NewCrawlerRanges()
		botVerifier.WithCrawlerRanges(crawlerRanges)
		go crawlerRanges.Run(ctx, rangeStore, 0, log)
	}
	handler.WithBotVerifier(botVerifier)
	// ADR-20261022105846 — rule penalty boxes. Amendment 1: with a store
	// that has the capability, boxes are shared with every gateway through
	// Postgres and survive a restart; otherwise they stay in this node.
	penaltyBox := gateway.NewPenaltyBox()
	handler.WithPenaltyBox(penaltyBox)
	if boxStore, ok := any(deps.pgStore).(state.EdgePenaltyBoxStore); ok && deps.pgStore != nil {
		sharer := newPenaltyBoxSharer(penaltyBox, boxStore, deps.metrics, log)
		penaltyBox.OnBox(sharer.queue)
		go sharer.run(ctx, penaltyBoxNotifications(ctx, deps.pool, log))
	}
	// ADR-960 — per-rule hit counts, flushed to Postgres once a minute. Only
	// a store with the hit-count capability gets a recorder, so test and
	// legacy wiring keep counting disabled.
	if hitStore, ok := any(deps.pgStore).(state.EdgeRuleHitStore); ok && deps.pgStore != nil {
		hitCounter := newEdgeRuleHitCounter()
		hitCounter.register(metricsRegisterer)
		handler.WithEdgeRuleHitRecorder(hitCounter)
		// ADR-831 amendment 5: off-path WAF detections become events too.
		wafInspector.WithEventRecorder(hitCounter)
		go hitCounter.run(ctx, hitStore, log)
	}
	// PR-B — arm the per-rule JSON-Schema validator that
	// applyEdgeRuleValidate consults. nil-safe:
	// deps.edgeValidateAdapter nil falls through
	// (applyEdgeRuleValidate short-circuits, matching pre-PR-B +
	// dev posture). Production wires a real adapter backed by
	// pkg/edgevalidate.NewManager.
	if deps.edgeValidateAdapter != nil {
		handler.WithValidator(deps.edgeValidateAdapter)
	}
	// Issue #477 / ADR-079: per-app public_auth (open|bearer|basic).
	// The 60s cache lives on the Handler (production wires
	// deps.publicAuthCache below); the secretbox unseal goes
	// through deps.publicAuthUnsealer, which closes over the
	// loaded host identities (the same secretbox.OpenMulti path
	// cmd/apid uses). nil-safe: tests + dev boxes that don't
	// wire either pass through the per-request unseal path.
	handler.WithPublicAuth(deps.publicAuthCache, deps.publicAuthUnsealer)
	// ADR-20261110210000 slice 3h: verify-only basic auth.
	basicVerifiers, basicErr := basicAuthVerifiersFromEnv(osGetenv, deps.pgStore, metricsRegisterer)
	if basicErr != nil {
		return basicErr
	}
	if basicVerifiers != nil {
		handler.WithBasicAuthVerifiers(basicVerifiers)
	}
	// ADR-119 — wire the per-service public-key allowlist into
	// the Handler so applyIngressInternalSvc (handler.go:~4586
	// area) can validate Authorization: Bearer JWTs on apps
	// whose public_auth_mode='internal_only'. The same verifier
	// is consulted by the synth-side gate
	// (pkg/gateway/synth.go::SynthServer.handleSynthesize) via
	// the SynthServer dependency wiring — single source of
	// truth on the verifier.
	handler.WithInternalSvcVerifier(deps.internalSvcVerifier)
	// ADR-046 PR-2: per-instance egress ring buffer + the gRPC
	// producer channel. The sink is shared between Handler.recordEgress
	// (writer) and egressgrpc.Server (drainer-on-cadence reader).
	// The gRPC server runs on a second unix socket (FAAS_GATEWAY_EGRESS_SOCKET)
	// because the existing synth socket serves an HTTP/1.1 listener
	// (pkg/gateway/synth.go) and a single unix socket cannot host both
	// HTTP and gRPC simultaneously; the DAC auth posture (ADR-015) is
	// identical — group `faas` ownership + 0660 mode. netns dialer is
	// unchanged.
	egressSink := egresssink.NewEgressSink()
	handler.WithEgressSink(egressSink)
	// Issue #676 / ADR-080 PR-C: the raw-stream forwarder writes
	// raw-bytes Upgrade chunks into the same per-instance egress
	// ring as the plain HTTP forwarder. They share the *EgressSink
	// pointer so both paths land in the same usage_minutes.tx_bytes
	// bucket — see cmd/gatewayd-internal/nodecache.go:WithEgressSink.
	if deps.nodeCache != nil {
		deps.nodeCache.WithEgressSink(egressSink)
		// Issue #587 / PR-A: raw-stream Upgrade pump drain tracking.
		// Captured by the ForwardingRawReverseProxyWithEventsAndDrain
		// closure in nodeCache.RawForwarding() — every hijacked
		// raw-stream conn holds a Begin("upgrade") slot for its
		// pump's lifetime, so the graceful-shutdown drain sees it
		// in-flight instead of force-closing on TimeoutStopSec=30s.
		deps.nodeCache.WithDrainTracker(deps.drain)
	}
	egressGRPCSocket := egressGRPCSocketPath()
	// Reject the silent-no-TLS path: a non-unix target without TLS
	// would build an insecure server (ADR-052). deps.egressTLS is
	// loaded in run() — see TomlTLSLoad order below.
	if !isUnixSocketPath(egressGRPCSocket) && deps.egressTLS == nil {
		return fmt.Errorf("gatewayd: egress target %q is non-unix but egress_tls_* is empty (set egress_tls_cert_path / key_path / ca_path or point the target at a unix socket for single-box mode)", egressGRPCSocket)
	}
	egressPendingPath := gatewayEgressPendingPath(deps.egressPendingPath, osGetenv)
	egressGRPCSrv, err := stores.openEgress(egressSink, egressPendingPath)
	if err != nil {
		return fmt.Errorf("gatewayd: open durable egress replay ledger: %w", err)
	}
	deps.egressGRPC = newEgressGRPCListener(egressGRPCSocket, deps.egressTLS, egressGRPCSrv, log)
	// Best-effort start, mirroring the synth listener pattern
	// (runWithDeps internal RPC). If the unix socket can't bind
	// (e.g. /run/faas doesn't exist on a dev/test box), log + continue
	// — the public + control listeners are still up, and the
	// per-instance egress sink continues to accumulate in memory
	// even though no consumer can dial the stream. The meterd side
	// reports ok=false on every EgressBytes read during the gap;
	// AppendUsage writes 0 to tx_bytes for that minute. Once the
	// socket becomes bindable (deploy-time /run/faas exists), the
	// next daemon restart picks up the stream automatically.
	if err := deps.egressGRPC.start(ctx); err != nil {
		log.Warn("gatewayd egress listen failed; tx_bytes will stay 0 until restart",
			"socket", egressGRPCSocket, "err", err)
		deps.egressGRPC = nil
	}
	//nolint:contextcheck // shutdown ctx must outlive the cancelled caller ctx per net/http + gRPC GracefulStop contract.
	defer func() {
		if deps.egressGRPC == nil {
			return
		}
		shutdownCtx, cancel := cleanup.context(ctx)
		defer cancel()
		_ = deps.egressGRPC.stop(shutdownCtx)
	}()
	// Issue #300: topNSampler drives the gateway_top_tenant_rps
	// gauge from the rolling per-app count fed by Handler.observe
	// (pkg/gateway/handler.go:observe). 5s tick; runs for the
	// daemon's lifetime; stops cleanly on ctx cancel. Local
	// topAccountSet mirrors pkg/wire/topn.go so pkg/gateway stays
	// free of any dependency on pkg/wire (avoids an import cycle
	// through cmd/gatewayd-internal → pkg/gateway → pkg/wire → cmd/gatewayd-internal).
	gatewayTopNSampler := newTopNSampler(handler.Metrics(), log)
	go gatewayTopNSampler.run(ctx)

	// Issue #98 / ADR-028 + ADR-047: install the per-node HTTP→gRPC
	// forwarder. Backend.Target returns a compute_node.id (string-typed
	// for backwards compat); the forwarder dereferences it via the
	// per-node vmmd client cache and bridges HTTP bytes to the
	// instance netns through vmmd's bidi ForwardHTTPStream RPC. nil
	// cache = legacy addr-based path (tests + e2e harness without
	// vmmd overlay).
	if deps.nodeCache != nil {
		handler.WithForwarding(deps.nodeCache.Forwarding())
		// Issue #676 / ADR-080: install the raw-bytes Upgrade
		// bridge alongside the plain forwarder. WithRawForwarding
		// takes the same NodeClientLookup + logger so the per-node
		// gRPC channel is reused; only the RPC method differs
		// (ForwardRawStream vs ForwardHTTPStream). The handler's
		// three-input gate routes Connection: Upgrade requests
		// here BEFORE falling through to WithForwarding's
		// ForwardHTTPStream bridge.
		//
		// Operator kill switch (issue #676 follow-up): when
		// FAAS_GATEWAY_RAW_STREAM_ENABLED=false, the call is
		// skipped — h.rawByNode stays nil, and the three-input
		// gate at pkg/gateway/handler.go:2899 falls through to
		// writeWebSocketNotAllowed(forwarderMissing=true),
		// returning a deterministic 501 + x-faas-error-reason:
		// websocket_not_on_plan. Default is true; see
		// rawStreamEnabledFromEnv above.
		if rawStreamEnabledFromEnv() {
			handler.WithRawForwarding(deps.nodeCache.RawForwarding())
		} else {
			slog.Info("gatewayd-internal: raw-bytes Upgrade bridge disabled by FAAS_GATEWAY_RAW_STREAM_ENABLED=false",
				"fallthrough", "writeWebSocketNotAllowed(forwarderMissing=true)")
		}
	}

	// Per-instance last_request_at flush loop (spec §4.1). Present in production;
	// nil in tests. FlushEvery stops with ctx; drain its error channel so a flaky
	// schedd logs rather than leaks a goroutine.
	if deps.lastSeen != nil {
		handler.WithLastSeenSink(deps.lastSeen)
		errc := gateway.FlushEvery(ctx, lastSeenFlushInterval, deps.lastSeen)
		go func() {
			for range errc {
			}
		}()
	}

	// Financial usage has a separate, fsynced gateway outbox. Open it before
	// accepting traffic even when the optional request debugger is disabled.
	usageRoot := envOrGateway("FAAS_CONSUMER_USAGE_OUTBOX_ROOT", usageoutbox.DefaultRoot)
	usageQueue, usageErr := stores.openUsage(usageRoot)
	if usageErr != nil {
		return fmt.Errorf("gatewayd: open consumer usage outbox: %w", usageErr)
	}
	usageTarget := cfg.GetRequestTelemetryTarget(osGetenv)
	usageTLS, usageTLSErr := cfg.LoadAppErrorsTLS()
	if usageTLSErr != nil {
		return fmt.Errorf("gatewayd: load consumer usage TLS: %w", usageTLSErr)
	}
	if deps.pgStore != nil {
		if err := confirmConsumerUsageReceiver(ctx, usageTarget, usageTLS); err != nil {
			return fmt.Errorf("gatewayd: apid must support durable consumer usage before gateway upgrade: %w", err)
		}
	}
	handler.WithUsageOutbox(usageQueue)
	// The outbox's slot returns home only after delivery stops (stores.close
	// runs after this defer).
	usageCtx, stopUsageDelivery := context.WithCancel(ctx)
	usageDelivered := make(chan struct{})
	go func() {
		defer close(usageDelivered)
		deliverConsumerUsage(usageCtx, usageQueue, usageTarget, usageTLS, log, handler.Metrics())
	}()
	defer func() { stopUsageDelivery(); <-usageDelivered }()
	stores.adopt()
	go stores.adoptLoop(handoffCtx)

	// ADR-127 production debugger — request_telemetry data plane.
	// Wires the recorder into Handler.observe + launches the
	// publisher goroutine. Single-box deployments use the dedicated
	// Unix socket; split-box deployments reuse the private mTLS AppErrors
	// endpoint, which is served by the same apid gRPC server.
	// The exact request-ID journal is independent of this optional,
	// sampled telemetry stream, so a debugger-enabled request can be looked
	// up by its public x-faas-request-id. It is written asynchronously
	// (ADR-634) in batches (ADR-1521).
	journalTarget := cfg.GetRequestTelemetryTarget(osGetenv)
	journalTLS, journalTLSErr := cfg.LoadAppErrorsTLS()
	if journalTLSErr != nil {
		return fmt.Errorf("gatewayd: load request ID journal TLS: %w", journalTLSErr)
	}
	journalClient, journalDialErr := apidgrpc.DialRequestTelemetry(ctx, journalTarget, journalTLS)
	if journalDialErr != nil {
		log.Warn("request ID journal: apid client unavailable; journal records will be counted as failed", "err", journalDialErr)
	}
	// ADR-634: the handler only enqueues; a bounded writer pool talks to apid,
	// so a slow journal never delays or fails a customer request. ADR-1521:
	// the pool writes batches, one apid RPC and insert per flush.
	var journalRPC requestIDJournalClient
	if journalClient != nil {
		journalRPC = journalClient
	}
	journalWrite := newRequestIDJournalWriter(journalRPC, log).Write
	// ADR-20261101085552: with the switch on, the journal stays on this node
	// and apid asks for a request ID over a lookup stream on the same apid
	// connection, instead of the control plane storing a row per request.
	if osGetenv("FAAS_REQUEST_ID_JOURNAL_LOCAL") == "1" {
		local, stop, err := startLocalRequestIDJournal(ctx, journalClient, cfg.NodeName, deps.metrics, log)
		if err != nil {
			return err
		}
		defer stop()
		journalWrite = gateway.LocalRequestIDJournalWriter(local)
	}
	journalQueue := gateway.NewRequestIDJournalQueue(journalWrite, deps.metrics, log)
	go journalQueue.Run(ctx)
	handler.WithRequestIDJournalWriter(journalQueue.Submit)
	if journalClient != nil {
		defer func() {
			if err := journalClient.Close(); err != nil {
				log.Warn("request ID journal: close apid client", "err", err)
			}
		}()
	}
	requestTelemetryEnabled := osGetenv("FAAS_REQUEST_TELEMETRY_ENABLED") != "false"
	{
		recorder := gateway.NewRequestTelemetryRecorder(gateway.RequestTelemetryConfig{
			Enabled:     requestTelemetryEnabled,
			RingSize:    4096,
			OnOverwrite: deps.metrics.IncRequestTelemetryOverwritten,
		}, log)
		// The split-box target falls back to FAAS_APID_APP_ERRORS_TARGET / the
		// TOML AppErrors target. Load the same client certificate so the
		// private endpoint cannot silently downgrade to plaintext.
		apidRTTarget := cfg.GetRequestTelemetryTarget(osGetenv)
		rtTLS, rtTLSErr := cfg.LoadAppErrorsTLS()
		if rtTLSErr != nil && requestTelemetryEnabled {
			return fmt.Errorf("gatewayd: load request telemetry TLS: %w", rtTLSErr)
		}
		var rtCli *apidgrpc.RequestTelemetryClientImpl
		dialErr := rtTLSErr
		if rtTLSErr == nil {
			rtCli, dialErr = apidgrpc.DialRequestTelemetry(ctx, apidRTTarget, rtTLS)
		}
		var rtShippedTotal int64
		coverageBootID := uuid.NewString()
		var coverageSequence int64
		coverageNode := cfg.NodeName
		if coverageNode == "" {
			coverageNode = state.DefaultLocalNodeName
		}
		publisher := gateway.NewRequestTelemetryPublisher(gateway.RequestTelemetryPublisherConfig{
			Enabled:           true,
			FlushInterval:     5 * time.Second,
			FlushBatchSize:    256,
			MaxRetries:        3,
			MinuteCollapse:    osGetenv("FAAS_REQUEST_TELEMETRY_MINUTE_COLLAPSE") == "1",
			OnDropped:         deps.metrics.AddRequestTelemetryDropped,
			OnPlatformDropped: deps.metrics.AddRequestTelemetryPlatformDropped,
			OnShipped:         deps.metrics.AddRequestTelemetryShipped,
			OnCoverage: func(heartbeatCtx context.Context, report gateway.RequestTelemetryCoverage) error {
				if rtTLSErr != nil {
					return rtTLSErr
				}
				coverageSequence++
				heartbeatCtx, cancel := context.WithTimeout(heartbeatCtx, 2*time.Second)
				defer cancel()
				if rtCli == nil {
					var err error
					rtCli, err = apidgrpc.DialRequestTelemetry(heartbeatCtx, apidRTTarget, rtTLS)
					if err != nil {
						return err
					}
				}
				appGaps := make([]*apidpb.TelemetryAppGap, 0, len(report.AppGaps))
				for _, gap := range report.AppGaps {
					appGaps = append(appGaps, &apidpb.TelemetryAppGap{AppId: gap.AppID.String(), DroppedCount: gap.DroppedCount, PendingCount: int32(gap.PendingCount),
						AnalyticsDroppedCount: gap.AnalyticsDroppedCount, AnalyticsPendingCount: int32(gap.AnalyticsPendingCount)})
				}
				var analytics *apidpb.AnalyticsCoverage
				if report.Analytics != nil {
					analytics = &apidpb.AnalyticsCoverage{Counting: report.Analytics.Counting, UnattributedDroppedTotal: report.Analytics.UnattributedDroppedTotal}
				}
				receipt, err := rtCli.RecordTelemetryCoverage(heartbeatCtx, &apidpb.TelemetryCoverage{
					NodeName: coverageNode, BootId: coverageBootID, Sequence: coverageSequence, Enabled: report.Enabled,
					SamplingBasisPoints: int32(report.SamplingBasisPoints), DroppedTotal: report.DroppedTotal,
					PendingCount: int32(report.PendingCount), SourceAtUnixMs: report.SourceAt.UnixMilli(),
					AppScoped: report.AppScoped, UnattributedDroppedTotal: report.UnattributedDroppedTotal, AppGaps: appGaps,
					Analytics: analytics, CleanStop: report.CleanStop,
				})
				if err != nil {
					return err
				}
				if receipt == nil || !receipt.GetRecorded() {
					return errors.New("telemetry coverage was not recorded")
				}
				return nil
			},
		}, recorder, func(ctx context.Context, rows []gateway.RequestTelemetryRow) error {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if rtCli == nil {
				// DialRequestTelemetry is intentionally lazy. If the
				// initial dial failed (or the connection was invalidated
				// after a stream error), retry the connection here rather
				// than claiming the drained batch was shipped.
				var err error
				rtCli, err = apidgrpc.DialRequestTelemetry(ctx, apidRTTarget, rtTLS)
				if err != nil {
					return fmt.Errorf("open request_telemetry client: %w", err)
				}
			}
			stream, err := rtCli.IncrementRequestTelemetry(ctx)
			if err != nil {
				_ = rtCli.Close()
				rtCli = nil
				return fmt.Errorf("open request_telemetry stream: %w", err)
			}
			for i := range rows {
				row := rows[i]
				req := &apidpb.IncrementRequestTelemetryRequest{
					EventId:                              row.EventID.String(),
					AccountId:                            row.AccountID.String(),
					AppId:                                row.AppID.String(),
					DeploymentId:                         row.DeploymentID.String(),
					RouteTemplate:                        row.Route,
					Method:                               row.Method,
					HttpStatus:                           int32(row.Status),
					LatencyMs:                            int32(row.LatencyMS),
					ColdBoot:                             row.ColdBoot,
					TraceId:                              row.TraceID,
					PublicRequestId:                      row.PublicRequestID,
					ReceivedAtUnixMs:                     row.ReceivedAt.UnixMilli(),
					Count:                                int32(row.Count),
					UaFamily:                             row.UAFamily,
					ReferrerHost:                         row.ReferrerHost,
					Country:                              row.Country,
					WakeId:                               row.WakeID,
					ExecutionPath:                        row.ExecutionPath,
					ExecutionWakeId:                      row.ExecutionWakeID,
					WakeWaitMs:                           int32(row.WakeWaitMS),
					TraceInferred:                        row.TraceInferred,
					PlatformRefusal:                      row.PlatformRefusal,
					DeploymentPinned:                     row.DeploymentPinned,
					LongLived:                            row.LongLived,
					InstanceId:                           row.InstanceID,
					GuestDurationMs:                      int32(row.GuestDurationMS),
					GuestRuntime:                         row.GuestRuntime,
					GuestOutcome:                         row.GuestOutcome,
					GuestErrorClass:                      row.GuestErrorClass,
					FlagEvidenceJson:                     row.FlagEvidenceJSON,
					ContentOutcome:                       row.ContentOutcome,
					GuestCpuTimeMs:                       int32(row.GuestCPUTimeMS),
					GuestPeakRssMb:                       int32(row.GuestPeakRSSMB),
					GuestResourceUsageAvailable:          row.GuestResourceUsageAvailable,
					ConsumerId:                           row.ConsumerID,
					PlatformTenantId:                     row.PlatformTenantID,
					PlatformTenantSurfaceId:              row.PlatformTenantSurfaceID,
					PlatformTenantJwtAuthorizationRuleId: row.PlatformTenantJWTAuthorizationRuleID,
					SubjectHash:                          row.SubjectHash,
					UsageOutboxed:                        row.UsageOutboxed,
					NodeId:                               row.NodeID,
					Region:                               row.Region,
					CommitSha:                            row.CommitSHA,
					DeploymentTag:                        row.DeploymentTag,
					DeploymentCreatedAt:                  row.DeploymentCreatedAt,
					ImageDigest:                          row.ImageDigest,
					AnalyticsCounted:                     row.AnalyticsCounted,
				}
				if row.Count < 1 {
					req.Count = 1
				}
				if !row.AdmittedMinute.IsZero() {
					req.AdmittedMinuteUnixMs = row.AdmittedMinute.UnixMilli()
				}
				if sum, most, ok := row.ExactLatency(); ok {
					req.LatencySumMs, req.LatencyMaxMs = proto.Int64(sum), proto.Int32(int32(min(most, math.MaxInt32)))
				}
				if err := stream.Send(req); err != nil {
					_ = stream.CloseSend()
					_ = rtCli.Close()
					rtCli = nil
					return fmt.Errorf("send request_telemetry row: %w", err)
				}
			}
			if err := stream.CloseSend(); err != nil {
				_ = rtCli.Close()
				rtCli = nil
				return fmt.Errorf("close request_telemetry stream: %w", err)
			}
			if err := acknowledgeTelemetryRows(stream, rows); err != nil {
				if errors.Is(err, errTelemetryStream) {
					_ = rtCli.Close()
					rtCli = nil
				}
				return err
			}

			for _, row := range rows {
				if row.Count > 0 {
					rtShippedTotal += int64(row.Count)
				} else {
					rtShippedTotal++
				}
			}
			if len(rows) > 0 {
				log.Debug("request_telemetry: drained batch",
					"batch_size", len(rows),
					"shipped_total", rtShippedTotal)
			}
			return nil
		}, log)
		// Surface dial failures back into the ShipFn via rtCli.
		// (Defer the close until after publisher.Stop so the
		// publisher's final-drain batch can still ship.)
		if dialErr != nil {
			log.Warn("request_telemetry: apid socket dial failed; will retry on flush",
				"err", dialErr)
		}
		defer func() {
			if rtCli != nil {
				if err := rtCli.Close(); err != nil {
					log.Warn("request_telemetry: close apid client", "err", err)
				}
			}
		}()
		if requestTelemetryEnabled && osGetenv("FAAS_REQUEST_ANALYTICS_GATEWAY_ROLLUPS") == "1" {
			// The gateway counts requests into per-minute rollups itself
			// (ADR-20261103113952 amendment 5). The publisher actor runs
			// the shipping, so it shares rtCli with the other RPCs.
			recorder.EnableAnalyticsRollups(gateway.RequestAnalyticsRollupsConfig{
				Ship: func(ctx context.Context, batchID uuid.UUID, rows []state.RequestAnalyticsRollup) error {
					if rtTLSErr != nil {
						return rtTLSErr
					}
					ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					if rtCli == nil {
						var err error
						rtCli, err = apidgrpc.DialRequestTelemetry(ctx, apidRTTarget, rtTLS)
						if err != nil {
							return fmt.Errorf("open request_telemetry client: %w", err)
						}
					}
					return shipAnalyticsRollups(ctx, rtCli, batchID, coverageNode, rows)
				},
				OnShipped: deps.metrics.AddRequestAnalyticsRollupShipped,
				OnLost:    deps.metrics.AddRequestAnalyticsRollupLost,
			}, log)
		}
		if osGetenv("FAAS_ROUTE_RESOURCE_PEAKS") != "0" {
			// ADR-20261121170000: per-instance route minutes for apps the
			// route_resource_peaks flag releases. Its own client, so the
			// shipper never races the publisher actor's rtCli.
			handler.WithInstanceRouteMinutes(ctx, gateway.InstanceRouteMinutesConfig{
				Ship:      newInstanceRouteShipper(apidRTTarget, rtTLS, rtTLSErr, coverageNode),
				OnDropped: func(n int) { deps.metrics.AddInstanceRouteMinutesDropped(int64(n)) },
			})
		}
		// Wake the publisher as the recorder approaches capacity so the
		// normal five-second ticker is only the idle fallback.
		recorder.SetWakeHook(publisher.Wake)
		publisher.Start(ctx)
		handler.WithRequestTelemetryRecorder(recorder)
		// Join the publisher's bounded final flush after the HTTP drain.
		defer func() {
			shutdownCtx, cancel := cleanup.context(ctx)
			defer cancel()
			publisher.StopWithContext(shutdownCtx)
		}()
		// Expose counters for the dashboard via /metrics; read by
		// the existing Prometheus scrape.
		log.Info("request_telemetry coverage publisher started",
			"collection_enabled", requestTelemetryEnabled,
			"ring_size", 4096,
			"flush_interval", 5*time.Second,
			"apid_target", apidRTTarget)
	}
	if deps.pgStore != nil && deps.responseCache != nil {
		handler.WithCacheStageLoader(deps.pgStore.ReadCommittedCacheStage)
		handler.WithCacheCheckVerifier(deps.pgStore.ConsumeCacheCheck)
		go watchCachePublications(ctx, deps.pgStore, handler, log)
		if deps.trafficSession != nil {
			go watchCacheStages(ctx, deps.pgStore, deps.responseCache, deps.trafficSession, log)
		}
	}

	// SIGHUP = "drop in-memory rate-limit buckets". Operators use this after
	// a mass-app-delete (apid → publish app.deleted; once M5 ships the LISTEN
	// channel, SIGHUP becomes the manual fallback). It's also safe to send
	// if rate-limit state ever drifts.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				// Reset app, account, and pre-auth source buckets.
				// Operators see each count and their sum.
				appDropped := handler.Limiter().ForgetAll()
				acctDropped := handler.AccountLimiter().ForgetAll()
				preAuthDropped := handler.ForgetPreAuthRateLimits()
				log.Info("gatewayd sighup reload",
					"action", "rate_limit_buckets_dropped",
					"app_count", appDropped,
					"account_count", acctDropped,
					"pre_auth_app_count", preAuthDropped,
					"count", appDropped+acctDropped+preAuthDropped)
			}
		}
	}()

	// Public listener: customer traffic (spec §4.1). The handler is
	// wrapped in an apidProxy (M7.5, ADR-011, broadened in issue #85)
	// so the full apid public surface — /dashboard/*, /oauth/*,
	// /v1/*, /login*, /auth/verify, /logout, /status*, /healthz —
	// reverse-proxies to apid's loopback listener. Everything else
	// falls through to gateway.Handler's wake/proxy flow.
	//
	// Target resolution (issue #85): the TOML-loaded
	// cfg.APIDLoopback (threaded via deps.apidLoopback) wins;
	// FAAS_APID_LOOPBACK env is kept as a fallback so the e2e
	// harness (no TOML) keeps working.
	apidTarget := deps.apidLoopback
	if apidTarget == "" {
		apidTarget = os.Getenv("FAAS_APID_LOOPBACK")
	}
	if apidTarget == "" {
		apidTarget = "http://127.0.0.1:8081"
	}
	// Issue #254 / Move 4 PR-2: the AppLogsHandler claims the
	// customer-facing `GET /v1/apps/{slug}/logs` route. gatewayd
	// already imports pkg/scheddgrpc (ADR-018) so the schedd dial
	// stays in one daemon (depguard apid-control-plane-only blocks
	// cmd/apid from importing pkg/scheddgrpc). The auth chain
	// (bearer / session / MFA / scope / IDOR-safe LoadApp) is
	// shared with cmd/apid via pkg/auth.Middleware (ADR-046), so
	// the spec §11 10/min/IP rule covers both gateways.
	//
	// The handler is mounted on a tiny *http.ServeMux so the
	// `{slug}` path parameter binds (the AppLogsHandler reads
	// r.PathValue("slug")). The mux is wrapped by the apidProxy
	// carve-out (cmd/gatewayd-internal/proxy.go::isApidLogsPath) so the
	// public listener dispatches the path straight to the handler
	// without consulting pkg/gateway.Handler's wake/proxy logic
	// (the route is hostname-agnostic — it owns /v1/apps/{slug}/logs
	// regardless of the Host header).
	//
	// The handler is wired only when deps.authMw is non-nil — tests
	// default deps.authMw to nil and the carve-out is silently
	// disabled (the path falls through to apid, matching the
	// pre-PR-2 behaviour).
	var logsHandler http.Handler
	if deps.authMw != nil && deps.pgStore != nil && deps.scheddRouter != nil {
		logsMux := http.NewServeMux()
		// PR-B (issue #562): mount a tiny dispatcher that routes
		// ?archive=1 to the bucket-proxy read-back handler
		// (cmd/gatewayd-internal/app_logs_archive.go) and the
		// bare /v1/apps/{slug}/logs path to the live handler.
		// The mux is mounted at GET /v1/apps/{slug}/logs and the
		// dispatcher reads r.URL.Query().Get("archive"); query
		// params don't appear in r.URL.Path, so the mux still
		// routes to the dispatcher regardless of whether
		// ?archive=1 is present.
		logStreams := newLogStreamSlots()
		var windowNodes appTaskAttachNodes
		if deps.nodeCache != nil {
			windowNodes = deps.nodeCache.cache
		}
		logsMux.Handle("GET /v1/apps/{slug}/logs", &appLogsDispatcher{
			live: &AppLogsHandler{
				Auth: deps.authMw,
				// Phase 2 / Gate A: dial the owner schedd via the
				// per-node router. The legacy scheddClient field is
				// retained for the warm-hint stream (single-stream
				// fallback); the log stream is the second fan-in
				// consumer and resolves per-app.
				ScheddFor:         appLogsScheddResolver{store: deps.pgStore, router: deps.scheddRouter},
				WindowNodes:       windowNodes,
				Store:             deps.pgStore,
				Log:               log,
				Ops:               nil,
				Traffic:           deps.trafficRevocations,
				CapabilityAllowed: deps.capabilityAllowed,
				Streams:           logStreams,
			},
			archive: &ArchiveLogsHandler{
				Auth:              deps.authMw,
				S3:                deps.archiveS3,
				Bucket:            deps.archiveBucket,
				Store:             deps.pgStore,
				Scope:             deps.pgStore,
				Log:               log,
				Ops:               nil,
				Traffic:           deps.trafficRevocations,
				CapabilityAllowed: deps.capabilityAllowed,
				Streams:           logStreams,
			},
		})
		logsHandler = logsMux
	}

	// Issue #1398 O4: customer runtime log drains consume the same
	// per-app schedd stream as the live logs endpoint, independently of
	// whether a customer currently has an SSE viewer open. The manager
	// reconciles enabled rows so create/update/delete changes take effect
	// without a gateway restart; delivery remains bounded and non-blocking.
	if deps.pgStore != nil && deps.scheddRouter != nil {
		unseal := newAppLogDrainUnsealer(deps.edgeIdentities)
		manager := newAppLogDrainManager(
			deps.pgStore,
			appLogsScheddResolver{store: deps.pgStore, router: deps.scheddRouter},
			unseal,
			deps.metrics,
			log,
		)
		// ADR-20261110210000 slice 3f: with FAAS_GATEWAY_LOG_DRAIN_OPENER=secretd
		// drain headers open on the control plane, for the owner node only.
		openHeader, closeOpener, openerErr := logDrainHeaderOpenerFromEnv(ctx, osGetenv, cfg.NodeName, log)
		if openerErr != nil {
			return openerErr
		}
		defer closeOpener()
		manager.openHeader = openHeader
		manager.standardNode = newLocalNodeID(deps.pgStore, cfg.NodeName)
		manager.capabilityAllowed = deps.capabilityAllowed
		manager.edgeEgress = egressSink.RecordEdgeBytes
		if cfg.NodeName != "" {
			manager.owns = newAppLogDrainOwnership(deps.pgStore, cfg.NodeName)
		}
		go manager.Run(handoffCtx)
	}

	// Tier A9 / ADR-084: standby write-redirect gate. The gate
	// sits in front of every apid-bound mutating request; on a
	// two-node fleet, standby writes are either relayed to the
	// leader over mTLS (bearer / anonymous) or 307-redirected to
	// the leader's public URL (cookie). When the resolver has
	// no leader, the gate emits 503 with a 60-second Retry-After.
	//
	// We construct the resolver + client + gate ONLY when:
	//   - pgStore is available (the resolver needs the leader
	//     store + the publisher needs a pool for pg_notify),
	//   - mTLS material is on disk (the certs are operator-
	//     deployed; missing material means the standby can
	//     never relay successfully anyway).
	// Single-node builds (the macOS dev loop, Lima unit tests)
	// omit both, so the gate is silently bypassed and writes
	// land on the local apid as before.
	var writeGate http.Handler
	if deps.pgStore != nil && osGetenv("FAAS_LEADER_REDIRECT_TLS_CERT") != "" {
		refresh := make(chan struct{}, 1)
		resolver := writegate.NewCachedLeaderResolver(
			newLeaderStoreAdapter(deps.pgStore),
			osGetenv("FAAS_NODE_NAME"),
			time.Duration(api.StandbyWriteLeaderURLCacheTTLSeconds)*time.Second,
			refresh,
		)
		client, err := writegate.NewMTLSLeaderClient(
			osGetenv("FAAS_LEADER_REDIRECT_TLS_CERT"),
			osGetenv("FAAS_LEADER_REDIRECT_TLS_KEY"),
			osGetenv("FAAS_LEADER_REDIRECT_TLS_CA"),
			time.Duration(api.StandbyWriteRedirectTimeoutMS)*time.Millisecond,
		)
		if err != nil {
			return fmt.Errorf("gatewayd-internal: build writeGate mTLS client: %w", err)
		}
		writeGate = newWriteGate(
			nil, // next is set by apidProxy; the gate's bypass forwards to it
			resolver, client,
			apid.IsApidPath,
			osGetenv("FAAS_NODE_NAME"),
			deps.opsMetrics, log,
		)
		go func() {
			if err := runLeaderURLPublisher(ctx, log, deps.pool, refresh, osGetenv("FAAS_NODE_NAME")); err != nil {
				log.Error("gatewayd-internal: leader url publisher exited", "err", err.Error())
			}
		}()
		log.Info("gatewayd-internal: standby write-redirect gate armed",
			"node", osGetenv("FAAS_NODE_NAME"),
			"cache_ttl_s", api.StandbyWriteLeaderURLCacheTTLSeconds,
			"timeout_ms", api.StandbyWriteRedirectTimeoutMS,
		)
	}

	// ADR-741: the `gregale dev --debug` tunnel is compute-owned like the
	// log stream. Its waker is the service proxy, wired below once built.
	debugTunnel := newDevDebugTunnel(deps, log)
	// App traffic past gateway_awaiting_response_max requests awaiting their
	// response head is answered 503 at once, so a CPU-saturated node sheds
	// load instead of growing past its MemoryMax (pkg/gateway/backlog).
	appTraffic := backlog.New(gateway.TrustedTrafficIngress(handler), deps.awaitingResponseMax, gatewayRegistry(deps.metrics))
	apidHandler := devDebugRoute(debugTunnel, newApidProxyWithGate(apidTarget, appTraffic, logsHandler, writeGate, deps.domains.Platform, log))
	// ADR-1037: interactive app-task attach is compute-owned too. The
	// handler dials the task node's vmmd, which apid must never do.
	if deps.authMw != nil && deps.pgStore != nil && deps.nodeCache != nil {
		attachMux := http.NewServeMux()
		attachMux.Handle("GET /v1/apps/{slug}/tasks/{id}/attach",
			&AppTaskAttachHandler{Auth: deps.authMw, Targets: deps.pgStore, Nodes: deps.nodeCache.cache, Log: log, Traffic: deps.trafficRevocations})
		// ADR-1330: an interactive image run's task uses the same session.
		attachMux.Handle("GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/attach",
			&JobTaskAttachHandler{Auth: deps.authMw, Targets: deps.pgStore, Nodes: deps.nodeCache.cache, Log: log, Traffic: deps.trafficRevocations})
		apidHandler = appTaskAttachCarveOut{attach: attachMux, next: apidHandler}
		// ADR-1163: live job task output follows the task VM on its node.
		logsMux := http.NewServeMux()
		logsMux.Handle("GET /v1/jobs/{name}/runs/{id}/tasks/{idx}/logs/stream",
			&JobTaskLogsHandler{Auth: deps.authMw, Targets: deps.pgStore, Nodes: deps.nodeCache.cache, Log: log, Traffic: deps.trafficRevocations})
		apidHandler = jobTaskLogsCarveOut{logs: logsMux, next: apidHandler}
	}
	// ADR-20261027090013: sandbox session commands and files run in the
	// session's VM, so they are compute-owned like attach.
	sandboxData := newSandboxDataHandler(deps, deps.sandboxTokens, log)
	if sandboxData != nil {
		apidHandler = sandboxDataCarveOut{sandbox: sandboxData, next: apidHandler}
	}
	if preview := newSandboxPreviewHandler(deps, log); preview != nil {
		apidHandler = sandboxPreviewCarveOut{preview: preview, next: apidHandler}
	}

	// Slice 7: githubd webhook HMAC-verify at the edge, then proxy
	// to githubd's loopback listener (ADR-012, §11 single-public-
	// listener invariant). githubd stays loopback-only so the
	// webhook secret is the only secret on this path that has to
	// leave githubd's own config (it doesn't — it lives in
	// gatewayd's env so the verify happens before the proxy hop).
	githubdTarget := os.Getenv("FAAS_GITHUBD_LOOPBACK")
	if githubdTarget == "" {
		githubdTarget = "http://127.0.0.1:8083"
	}
	githubdSecret := loadGithubWebhookSecret(osGetenv)
	platformDomain := deps.domains.Platform
	if platformDomain == "" {
		platformDomain = cfg.AppsDomain
	}
	// Issue #294: wire the githubd proxy with the dedupe check and
	// the audit emitter. The replay interface is satisfied by
	// *state.PgStore; the auditStore interface is also satisfied by
	// *state.PgStore (compile-time checked in audit.go). Tests with a nil store
	// use the proxy's in-process fallback.
	publicHandler := newGithubdProxy(githubdTarget, githubdSecret, platformDomain, apidHandler, log, newGatewaydAuditor(deps.pgStore, log), deps.pgStore)

	// ADR-096: customer-facing automatic error grouping writer
	// path. gatewayd-internal records every 4xx/5xx response on
	// the public edge and ships batches to apid via the AppErrors gRPC
	// IncrementAppError streaming RPC. The target is a local Unix socket
	// on one-box deployments and a private mTLS endpoint in split-box mode.
	// apid is
	// the sole writer to app_errors / app_error_requests
	// (CLAUDE.md ownership); the gateway never opens a direct
	// Postgres connection for this store.
	//
	// Kill-switch: FAAS_APP_ERRORS_ENABLED defaults to true
	// (PR-B's stable point — PR-A shipped it OFF so the schema
	// populated only by hand; PR-B flips the default to ON now
	// that the customer-facing surface is in place). When false,
	// the recorder middleware is a pass-through (no per-request
	// cost beyond a single int compare) and the publisher
	// goroutine is NOT started.
	//
	// The legacy AppErrors socket defaults to /run/faas/app_errors.sock
	// (the ADR-015 unix-socket DAC convention shared with schedd + vmmd).
	// Split-box manifests provide app_errors_target and its client mTLS
	// paths in gatewayd.toml.
	appErrorsEnabled := osGetenv("FAAS_APP_ERRORS_ENABLED") != "false"
	apidAppErrorsTarget := cfg.GetAppErrorsTarget(osGetenv)
	appErrorsTLS, appErrorsTLSErr := cfg.LoadAppErrorsTLS()
	if appErrorsTLSErr != nil {
		return fmt.Errorf("gatewayd: load app errors TLS: %w", appErrorsTLSErr)
	}
	if appErrorsEnabled && deps.opsMetrics != nil {
		// Build the recorder + publisher; wire the publisher
		// goroutine; wrap the public handler with the
		// recorder's middleware.
		cli, dialErr := apidgrpc.DialContext(ctx, apidAppErrorsTarget, appErrorsTLS)
		if dialErr != nil {
			log.Warn("app_errors: apid target dial failed; recorder disabled", "target", apidAppErrorsTarget, "err", dialErr)
		} else {
			recorder := newAppErrorsRecorder(appErrorsRecorderConfig{
				Enabled:               true,
				DedupeWindowSeconds:   3600,
				CardinalityLimit:      10000,
				SampleMessageCapBytes: 512,
				HeadersSampleMaxKeys:  8,
			}, nil, deps.opsMetrics, log)
			publisher := newAppErrorsPublisher(recorder, cli, deps.opsMetrics, log)
			recorder.pub = publisher
			go publisher.Run(ctx)
			publicHandler = recorder.Middleware(publicHandler)
			log.Info("app_errors recorder enabled", "apid_target", apidAppErrorsTarget)
		}
	} else {
		log.Info("app_errors recorder disabled (FAAS_APP_ERRORS_ENABLED == \"false\")")
	}

	// Issue #249 / spec §11: mount security response headers at the
	// outermost wrapper of the public listener.
	//
	// httpsec.Static emits the five static headers (HSTS, X-Frame-
	// Options, X-Content-Type-Options, Referrer-Policy, Permissions-
	// Policy) on every response — customer apps, dashboard, API, even
	// githubd webhooks. Static headers are universally safe; the
	// customer's own CSP just sits on top.
	//
	// httpsec.Nonce gates Content-Security-Policy on isApidPath so it
	// only fires on URLs that hit apid. Customer-app responses are
	// proxied through our wake/proxy path — those apps govern their
	// own CSP, and injecting a nonce-locked policy here would break
	// every customer HTML page (issue #249 risk callout).
	// isApidPath lives in cmd/gatewayd-internal/proxy.go (path-string
	// predicate); the httpsec.Nonce gate takes a *http.Request, so
	// the adapter below extracts r.URL.Path and forwards.
	//
	// The order is httpsec.Nonce outer / httpsec.Static inner so the
	// CSP can be set before Static runs (it doesn't matter for the
	// static headers, but keeps the middleware chain readable).
	// ADR-830: Gregale-owned hosts keep the forced static set; on customer
	// hosts this hop sets nothing so the app's own value is the only copy
	// gatewayd-public sees, and gatewayd-public fills defaults.
	// The CSP gate also needs a platform host: on app and custom-domain
	// hosts the apid paths (/login, /docs, /dashboard, /v1/…) belong to the
	// app (ADR-480), and the dashboard's nonce policy blocked those pages'
	// inline and CDN scripts (prod hunt r32).
	domains := deps.domains
	publicHandler = httpsec.ForSurface(
		func(r *http.Request) httpsec.Surface { return httpsec.ClassifyHostIn(r.Host, domains) },
		false,
		httpsec.Nonce(dashboardCSPGate, publicHandler),
	)

	// HSTS is seeded from the environment before the listener is built and
	// then reconciled by the runtime-config watcher above. Do not re-read the
	// environment here: doing so after reconciliation could briefly overwrite
	// a durable operator value on startup.
	if deps.pool == nil {
		// Keep the dependency-injected listener tests source-compatible; they
		// do not construct the production watcher and still rely on the env
		// helper to select the header behavior.
		httpsec.SetHSTSEnabled(httpsec.HSTSEnabledFromEnv(osGetenv))
	}

	// Private listener: control plane only — never authenticated (it's on a
	// private bind), never reachable from the public-internet path.
	//
	// Issue #568 / ADR-070 (Tier A7 edge split): the pre-split daemon
	// wired `nil` here, which made /readyz return 200 unconditionally.
	// That was acceptable for single-box (no LB to drain) but fails
	// closed wrong after the split: a partial-boot daemon would
	// happily accept traffic even though the routing cache, the cert-
	// bundle, and the warm-hint subscription are not yet ready.
	//
	// The pre-split daemon's readiness contract is the loosest of the
	// three flavours (gatewayd-public, gatewayd-internal, legacy
	// gatewayd): "we have a Postgres connection OR we're a unit test
	// that intentionally skips one". The split daemons (tasks #17,
	// #18) wire the full ReadyzProbe from pkg/gateway/readiness.go
	// with hydration tracking, schedd-router readiness, and PG ping.
	//
	// PR-B1 (issue #250 tier-1 ship-blocker): the gatewayd-internal
	// split daemon flips from legacyReady (only "pgStore != nil") to
	// the full ReadyzProbe. The tighter contract surfaces a partial-
	// boot daemon to the LB drain instead of letting it accept traffic
	// with a half-hydrated cache.
	//
	// Wiring strategy: each component-driven signal is constructed
	// via the appropriate helper (PG ping, staleness) or Register()
	// (manual), and is either Set(true, "") immediately (its
	// component is non-nil → already wired above) or left Set(false)
	// (nil → a test/dev path that intentionally skips the component).
	// Production paths with deps.pool != nil, deps.scheddRouter != nil,
	// deps.warmHints != nil, deps.nodeCache != nil flip true here.
	readyProbe := &gateway.ReadyzProbe{}
	usageReady := readyProbe.Register()
	go monitorConsumerUsage(ctx, usageQueue, usageReady, handler.Metrics())
	// PG ping — only constructed if a pool is wired. The helper
	// goroutine pings every 5s and flips true on success; it also
	// kicks one ping immediately so the bit flips to ready as fast
	// as Postgres can answer. The 5s cadence matches
	// api.ReplicaHeartbeatIntervalSeconds so a /readyz scrape
	// observes a coherent "all-replicas-healthy" surface.
	if deps.pool != nil {
		pgSig, _ := gateway.NewPGPingSignal(ctx, deps.pool, 5*time.Second)
		readyProbe.RegisterSignal(pgSig)
	}
	// Schedd-router readiness: a manual signal flipped true the
	// moment WatchNodeChanges has been started (called at runDeps
	// init time around deps.scheddRouter construction above).
	if deps.scheddRouter != nil {
		s := readyProbe.Register()
		s.Set(true, "")
	}
	// Per-node schedd dial cache (nodeCache) readiness: a manual
	// signal flipped true after nodeCache construction above. The
	// first dial lazy-fills; today the first dial happens on the
	// first /v1/apps/{slug} request, so this signal is "we've
	// constructed the cache and at least the first ClientFor can
	// proceed" — not "we've already dialed". The lazy semantic is
	// load-bearing for cold-boot latency; a stricter "cache primed"
	// signal would force a synchronous Dial on every boot, which is
	// what the legacy daemon deliberately avoided.
	if deps.nodeCache != nil {
		s := readyProbe.Register()
		s.Set(true, "")
	}
	// Warm-hint subscriber freshness: a staleness signal Touched by
	// warmHints on each delivery. 2-minute staleness catches "the
	// daemon thinks it's subscribed but actually the goroutine
	// exited" rather than "the stream is momentarily idle" (the
	// schedd stream cadence under steady-state is sub-second).
	// Skipped when deps.warmHints is nil so a test that doesn't
	// construct the consumer doesn't fail /readyz permanently.
	//
	// FIX-4 (PR #880 code review): the touch callback returned
	// by NewStalenessSignal MUST be wired back to the consumer,
	// otherwise the helper goroutine observes lastTouch == 0 on
	// every tick and flips the signal false with reason "no
	// touch yet" — /readyz would be 503 forever and the LB
	// would never route traffic to this daemon. SetOnTouch
	// invokes touch() once immediately so the signal's first
	// goroutine tick already sees touched > 0.
	if deps.warmHints != nil {
		signal, touch, _ := gateway.NewStalenessSignal(2 * time.Minute)
		readyProbe.RegisterSignal(signal)
		deps.warmHints.SetOnTouch(touch)
	}
	// Route-invalidation subscription readiness. Starts FALSE and flips true
	// only once watchInvalidations has established its LISTEN, so /readyz
	// finally means what the comment above has always claimed: the routing
	// cache is subscribed, not merely that a port is bound.
	//
	// Deliberately fail-closed: if the boot subscribe errors, the channel is
	// never closed and /readyz stays 503. A gateway that cannot hear route
	// changes would serve a frozen routing table, which is worse than being
	// drained out of rotation.
	if deps.invalidationsReady != nil {
		readyWhenClosed(ctx, readyProbe.Register(), deps.invalidationsReady)
	}
	readyProbe.SetReadyObserver(func(ready bool, reason string) {
		if deps.opsMetrics != nil {
			deps.opsMetrics.MarkReady("gatewayd-internal", ready, reason)
		}
	})
	var controlMux *http.ServeMux
	var serviceEndpointProvider gateway.ServiceEndpointProvider
	if provider, ok := deps.backend.(gateway.ServiceEndpointProvider); ok {
		serviceEndpointProvider = provider
	}
	if deps.opsMetrics != nil {
		// Serve the wire registry together with gateway.Metrics. The old
		// control mux exposed only handler.Metrics(), so daemon lifecycle,
		// HA, and restart/build signals were absent from the scrape.
		controlMux = gateway.ControlMuxWithExtra(handler.Metrics(), deps.opsMetrics.Registry(), readyProbe.ReadyFunc(), deps.drain)
	} else {
		controlMux = gateway.ControlMux(handler.Metrics(), readyProbe.ReadyFunc(), deps.drain)
	}
	mountSandboxArchiveControl(controlMux, sandboxData)
	// Test and operator cache reset for direct database repairs. The control
	// listener is loopback-only; ordinary mutations still invalidate through
	// the edge_rule_changed notification.
	controlMux.HandleFunc("/admin/edge-rules/reset", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if deps.edgeRulesMatcher != nil {
			deps.edgeRulesMatcher.Reset()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// Finding 6 (issue #314): mount the dashboard quota endpoint on the
	// control mux so an in-box caller (operator's curl today, future
	// apid-side dial) can read per-app bucket state without going through
	// the public :443 listener — that path self-rate-limits. The handler
	// reads from the same *Limiter the public edge uses (handler.Limiter()
	// is the seam) so the snapshot agrees with what Allow consumed.
	controlMux.HandleFunc("/v1/internal/quota", internalQuotaHandler(handler, log))
	responsePicker, _ := deps.backend.(deploymentResponsePicker)
	var responseStore state.Store
	if deps.pgStore != nil {
		responseStore = deps.pgStore
	}
	var responseForward func(gateway.Target) http.Handler
	if deps.nodeCache != nil {
		responseForward = deps.nodeCache.Forwarding()
	}
	responseChecker := deploymentResponseChecker{store: responseStore, picker: responsePicker, ensure: handler.EnsureRevisionDeploymentCapacity, forward: responseForward, appsDomain: deps.domains.Apps}
	controlMux.HandleFunc(api.DeploymentResponseCheckCapabilitiesControlPath, responseChecker.Capabilities)
	// ADR-093: mount the per-route observability reader on the
	// control mux so apid can reverse-proxy
	// /v1/apps/{slug}/routes → /v1/internal/apps/{slug}/routes
	// without going through the public :443 listener (which would
	// self-rate-limit and expose the internal route-label state
	// to a customer-scoped probe). The handler resolves slug via
	// pgStore.AppBySlug — the control listener does NOT open its
	// own Postgres connection (ADR-070 single-purpose control
	// mux), so the closure shares the daemon's existing pool.
	// nil pgStore (tests / single-box dev without a DB) renders
	// the lookup_unavailable problem so the dashboard can
	// distinguish "DB missing" from "unknown slug".
	// appsControl is also served on the compute node's private control
	// listener (ADR-20261022004500), so apid on the control plane reaches it.
	var appsControl http.HandlerFunc
	if deps.pgStore != nil {
		pgStore := deps.pgStore
		appsControl = func(w http.ResponseWriter, r *http.Request) {
			// Path-keyed: ServeMux's HandleFunc uses prefix
			// match, so /v1/internal/apps/foo/routes,
			// /v1/internal/apps/foo/service-endpoints,
			// /v1/internal/apps/foo/streaming-cap,
			// /v1/internal/apps/foo/mcp-health, and
			// /v1/internal/apps/foo/mcp-probe all
			// reach this dispatcher. Each reader validates its
			// complete suffix before serving a response.
			resolve := gateway.ResolveSlugFn(func(slug string) (string, bool) { //nolint:contextcheck // ADR-093 ResolveSlugFn signature is fixed; ctx captured from per-request r.Context().
				a, err := pgStore.AppBySlug(r.Context(), slug)
				if err != nil || a.ID == "" {
					return "", false
				}
				return string(a.ID), true
			})
			if strings.HasSuffix(r.URL.Path, "/streaming-cap") {
				internalStreamingCapHandler(deps.edgeRulesMatcher, resolve, log).ServeHTTP(w, r)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/cache-preflight") || strings.HasSuffix(r.URL.Path, "/cache-preflight/start") || strings.HasSuffix(r.URL.Path, "/cache-preflight/prepare") {
				responseChecker.CachePreflight(w, r, handler)
				return
			}
			if strings.HasSuffix(r.URL.Path, api.CacheInspectControlSuffix) || strings.HasSuffix(r.URL.Path, api.CacheInspectBatchControlSuffix) {
				serveCacheInspection(w, r, handler.InspectResponseCache)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/response-check") {
				responseChecker.ServeHTTP(w, r)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/service-endpoints") {
				internalServiceEndpointsHandler(serviceEndpointProvider, resolve, log).ServeHTTP(w, r)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/mcp-health") || strings.HasSuffix(r.URL.Path, "/mcp-probe") {
				var probeForward func(gateway.Target) http.Handler
				if deps.nodeCache != nil {
					probeForward = deps.nodeCache.Forwarding()
				}
				resolveProbeTarget := func(ctx context.Context, appID, deploymentID, instanceID string) (gateway.Target, bool, error) {
					deployment, err := pgStore.DeploymentByID(ctx, deploymentID)
					if errors.Is(err, state.ErrNotFound) {
						return gateway.Target{}, false, nil
					}
					if err != nil {
						return gateway.Target{}, false, err
					}
					if deployment.AppID != appID || (deployment.Status != state.DeploySnapshotting && deployment.Status != state.DeployLive) {
						return gateway.Target{}, false, nil
					}
					instance, err := pgStore.InstanceByID(ctx, instanceID)
					if errors.Is(err, state.ErrNotFound) {
						return gateway.Target{}, false, nil
					}
					if err != nil {
						return gateway.Target{}, false, err
					}
					if instance.AppID != appID || instance.DeploymentID != deploymentID || instance.State != string(state.StateRunning) || instance.ID == "" || instance.NodeID == "" {
						return gateway.Target{}, false, nil
					}
					return gateway.Target{
						AppID: appID, DeploymentID: deploymentID, InstanceID: instance.ID,
						NodeID: instance.NodeID, WakeID: instance.WakeID,
						Port: schedpkg.DeploymentRuntimePort(deployment),
					}, true, nil
				}
				if strings.HasSuffix(r.URL.Path, "/mcp-probe") {
					internalMCPInstanceProtocolProbeHandler(resolve, resolveProbeTarget, probeForward, log).ServeHTTP(w, r)
					return
				}
				internalMCPInstanceProbeHandler(resolve, resolveProbeTarget, probeForward, log).ServeHTTP(w, r)
				return
			}
			internalRoutesHandler(handler, resolve, log).ServeHTTP(w, r)
		}
		controlMux.HandleFunc("/v1/internal/apps/", appsControl)
	}
	// ADR-168/169: expose the node-local service proxy on the trusted control
	// listener and, when configured, on the tenant bridge. Both listeners use
	// the same endpoint registry, account authorizer, and vmmd transport; the
	// guest listener adds source-IP instance identity before forwarding.
	var guestServiceProxy http.Handler
	// wakeAheadPersisted closes after the ADR-1132 learner snapshot's final
	// write, so shutdown can wait for it.
	var wakeAheadPersisted chan struct{}
	// guestServices is the same proxy, typed, so the ADR-576 TCP path shares
	// its identity, authorizer, endpoint leases, wake and breaker.
	var guestServices *gateway.ServiceProxy
	var guestServiceCallerResolver gateway.ServiceProxyCallerResolver
	var guestServiceAliasAllowed gateway.ServiceAliasAllowed
	// guestServiceCallerIdentity maps a bridge source address to its app and
	// deployment; the bridge object relay (ADR-20261031193635 slice 6c)
	// checks the deployment's branch before it forwards anything.
	var guestServiceCallerIdentity func(context.Context, string) (string, string, error)
	managedCircuitWired := false
	if deps.pgStore != nil && serviceEndpointProvider != nil && deps.nodeCache != nil {
		pgStore := deps.pgStore
		guestServiceAliasAllowed = newServiceAliasAllowed(pgStore)
		// ADR-201 §2: one instance-health breaker for the service proxy and
		// the public path (H4-68), tuned per app by kind=circuit_breaker.
		breaker := egressBreakerGroup(circuitRuleSource(pgStore, deps.capabilityAllowed), log)
		handler.WithCircuitBreaker(breaker)
		// ADR-977: opt-in wake-ahead along service edges measured by this
		// gateway. A prediction restores through the same wake path as a
		// call, with its own trigger and below the fleet residency guard.
		wakeAheadLearner := gateway.NewWakeAheadLearner(nil, handler.Metrics())
		// ADR-1132: the measured evidence survives restarts and deploys
		// through a node-local snapshot instead of being relearned.
		wakeAheadPersisted = make(chan struct{})
		go func(dir string) {
			defer close(wakeAheadPersisted)
			gateway.PersistWakeAhead(handoffCtx, wakeAheadLearner, dir, api.ServiceWakeAheadSnapshotInterval, nil, log)
		}(envOrGateway("FAAS_GATEWAY_WAKE_AHEAD_STATE_DIR", gateway.DefaultWakeAheadStateDir))
		handler.SetWakeAhead(gateway.WakeAheadConfig{
			Learner:   wakeAheadLearner,
			Enabled:   pgStore.ServiceWakeAheadEnabled,
			Residency: pgStore.ServiceWakeAheadFleetResidency,
			Wake:      newServiceProxyWaker(pgStore, handler.EnsureWakeAheadCapacity),
			// ADR-1137: declared dependencies stand in until there is evidence.
			Declared: newWakeAheadDeclared(pgStore, newServiceProxyResolver(pgStore), newBudgetedServiceProxyAuthorizer(pgStore)),
		})
		serviceProxyConfig := gateway.ServiceProxyConfig{
			Policy:                    newServicePolicyPinner(pgStore),
			TrafficDeadlines:          deps.trafficDeadlines,
			TrafficRevocations:        deps.trafficRevocations,
			TrafficFenceFlags:         deps.platformFlags,
			AdmitRuntime:              financialBudgetServiceAdmission(pgStore),
			APIMonetization:           deps.apiMonetization,
			APIMonetizationFor:        handler.APIMonetizationEnabledFor,
			AdmitManagedAsync:         gateway.ChainServiceProxyAsyncAdmitters(gateway.NewRehearsalAsyncAdmitter(pgStore), gateway.NewFunctionSendAdmitter(pgStore), gateway.NewFunctionMapAdmitter(pgStore)),
			Provider:                  serviceEndpointProvider,
			Resolve:                   newServiceProxyResolver(pgStore),
			Authorize:                 newBudgetedServiceProxyAuthorizer(pgStore),
			AllowAlias:                guestServiceAliasAllowed,
			ResolveEnvironmentBinding: newServiceProxyEnvironmentBindingResolver(pgStore),
			AuthorizeBound:            newServiceProxyBoundAuthorizer(pgStore),
			ResolveChaos: func(ctx context.Context, runID, callerAppID, targetWorkload string) (chaos.Lease, error) {
				return pgStore.ScenarioTestChaosForCall(ctx, runID, callerAppID, targetWorkload)
			},
			ObserveChaosMatch:     chaosMatchRecorder.Observe,
			ObserveRequestAttempt: chaosMatchRecorder.ObserveRequestAttempt,
			ObserveTCPAttempt:     chaosMatchRecorder.ObserveTCPAttempt,
			Forward:               deps.nodeCache.Forwarding(),
			RawForward:            deps.nodeCache.ServiceRawForwarding(),
			ObserveRequest:        handler.RecordServiceRequest,
			// ADR-196: a call to a parked internal service must hold and
			// wake exactly like a public request does. Without this seam a
			// scale-to-zero internal service 503s on every cold call, which
			// forces customers to pin min_instances on every dependency and
			// gives up the platform's central economic claim for precisely
			// the workloads that are idle most of the time.
			Wake:               newServiceProxyWaker(pgStore, handler.EnsureServiceCapacity),
			ObserveCall:        handler.ObserveServiceCall,
			WakeDeployment:     newServiceProxyDeploymentWaker(pgStore, handler.EnsureServiceDeploymentCapacity),
			EvictEndpoint:      serviceEndpointEvictor(deps.backend),
			ValidateDeployment: newServiceProxyDeploymentValidator(pgStore),
			ResolveRelease: func(ctx context.Context, callerAppID, callerDeploymentID, targetAppID, requestedReleaseID string) (string, string, error) {
				releaseID, deploymentID, err := pgStore.ResolveServiceRelease(ctx, callerAppID, callerDeploymentID, targetAppID, requestedReleaseID)
				if errors.Is(err, state.ErrNotFound) {
					return "", "", gateway.ErrReleaseGone
				}
				if errors.Is(err, state.ErrConflict) {
					return "", "", gateway.ErrReleaseConflict
				}
				return releaseID, deploymentID, err
			},
			// ADR-201 §2. Nil Breaker installs the legacy fixed-TTL
			// quarantine, so with the flag off this is byte-identical to the
			// pre-ADR-201 behaviour.
			Breaker:     breaker,
			Metrics:     deps.metrics,
			RetryBudget: retryBudget,
			// Prefer a replica on this node before crossing the network.
			// Empty NodeName (legacy single-box) keeps flat round-robin.
			LocalNodeID: cfg.NodeName,
			// ADR-206. nil unless FAAS_SERVICE_CALLER_ASSERTIONS is on and a
			// signing key is available, so the default path is unchanged.
			MintCallerAssertion: newServiceCallerMinter(ctx, pgStore, cfg.NodeName, log),
		}
		managedCircuitWired = serviceProxyConfig.Breaker != nil
		controlServices := gateway.NewServiceProxy(serviceProxyConfig)
		// This proxy is built before the guest listener's caller resolver is
		// configured, so it trusts X-Faas-Caller-App. Serve it only when the
		// e2e harness asks; the debug tunnel below uses WakeTarget, not HTTP.
		if cfg.ControlServiceProxy {
			controlMux.Handle("/v1/internal/services/", controlServices)
		}
		if debugTunnel != nil {
			debugTunnel.setTargets(controlServices)
		}
		if strings.TrimSpace(cfg.ServiceProxyListen) != "" {
			// DNS and HTTP must use the same fresh source lookup. Ordinary
			// instance inventory carries node UUIDs rather than cfg.NodeName,
			// and cached HostIPs can belong to another guest after teardown.
			identityResolver := newServiceProxyCallerIdentityResolver(nil, cfg.NodeName)
			identityResolver.lookup = pgStore.LiveServiceCallersByHostIP
			if cfg.NodeName != "" {
				localNode := newLocalNodeID(pgStore, cfg.NodeName)
				identityResolver.lookup = newServiceProxyLiveLookup(pgStore, deps.nodeCache.cache, localNode)
				// ADR-1138: guest calls without trace context join the trace of
				// the one request their instance is serving. ADR-20261102082606:
				// with the switch on, the call also inherits that request's
				// deadline.
				serviceProxyConfig.InferCallerRequest = newServiceTraceInference(deps.nodeCache.cache, localNode, api.ServiceTraceInferenceTimeout)
				serviceProxyConfig.CallerDeadlines = osGetenv("FAAS_SERVICE_CALL_DEADLINES") == "1"
			}
			serviceProxyConfig.ResolveCallerIdentity = func(ctx context.Context, remote string) (string, string, error) {
				if err := ordinaryQualificationCallerGuard(ctx, pgStore, cfg.NodeName, remote); err != nil {
					return "", "", err
				}
				return identityResolver.ResolveIdentity(ctx, remote)
			}
			guestServiceCallerIdentity = identityResolver.ResolveIdentity
			guestServiceCallerResolver = func(ctx context.Context, remote string) (string, error) {
				// DNS only publishes an alias address. Let the separate
				// qualification alias check consider frozen graph bindings;
				// the ordinary HTTP authorizer retains its held-caller guard.
				appID, _, err := identityResolver.ResolveIdentity(ctx, remote)
				return appID, err
			}
			serviceProxyConfig.ResolveCaller = guestServiceCallerResolver
			if osGetenv("FAAS_DEV_BRIDGE_ENABLED") == "1" {
				serviceProxyConfig.DevBridge = developmentBridgeServiceForwarder(pgStore, handler)
			}
			guestServices = gateway.NewServiceProxy(serviceProxyConfig)
			guestServiceProxy = newEnvironmentQualificationServiceProxy(pgStore, cfg.NodeName, deps.nodeCache.Forwarding(), guestServices)
			// ADR-20261021090000: a contained rehearsal guest's queue sends and
			// delayed tasks at api.svc.gregale become run evidence. Every other
			// caller and request reaches the service proxy unchanged.
			guestServiceProxy = gateway.WithRehearsalPlatformAPI(guestServiceProxy, func(ctx context.Context, remote string) (string, error) {
				appID, _, err := serviceProxyConfig.ResolveCallerIdentity(ctx, remote)
				return appID, err
			}, pgStore)
			// ADR-20261112160000: a function reads the invocations it sent at
			// api.svc.gregale/v1/invocations/{id}, authorized by its own VM.
			guestServiceProxy = gateway.WithFunctionInvocationAPI(guestServiceProxy, func(ctx context.Context, remote string) (string, error) {
				appID, _, err := serviceProxyConfig.ResolveCallerIdentity(ctx, remote)
				return appID, err
			}, pgStore)
			// ADR-20261225120000: a function maps over another function and
			// collects the results at api.svc.gregale/v1/function-maps and
			// /v1/invocations/results.
			guestServiceProxy = gateway.WithFunctionMapAPI(guestServiceProxy, func(ctx context.Context, remote string) (string, error) {
				appID, _, err := serviceProxyConfig.ResolveCallerIdentity(ctx, remote)
				return appID, err
			}, pgStore)
			// ADR-20261113120824 §3: a function starts the workflow functions
			// it may call, and reads and signals the runs it started, at
			// api.svc.gregale/v1/workflow-runs.
			guestServiceProxy = gateway.WithFunctionWorkflowRunAPI(guestServiceProxy, serviceProxyConfig.ResolveCallerIdentity, pgStore)
		}
	}

	// Track every *http.Server we spin up so the shutdown path can drain
	// them in parallel. sslib guidance is "call Shutdown on each" rather
	// than Close: Shutdown lets in-flight requests finish; Close does not.
	errc := make(chan error, 6)
	var servers []drainedServer
	// sessionDrains stop raw listeners and wait for their sessions; a
	// hand-off's old generation runs them (ADR-1736).
	var sessionDrains []func(context.Context) error
	var serviceDiscoveryServers []*dns.Server
	addSrv := func(s *http.Server) *wire.HTTPDrain {
		drain := wire.NewHTTPDrain(s)
		servers = append(servers, drainedServer{srv: s, drain: drain})
		return drain
	}

	// Issue #675: build the unified mux that the unix-socket server
	// (`deps.synth`) serves. The mux routes:
	//   /v1/synthesize           → synth handler (existing, M7)
	//   /v1/invocations:dispatch → synth handler (existing, Move 1)
	//   /healthz on an infrastructure Host → synth handler
	//   /healthz on an app Host  → customer publicHandler
	//   everything else          → customer publicHandler (NEW — issue #675)
	//
	// Production (FAAS_GATEWAY_LISTEN=off) routes ALL customer traffic
	// through this mux via gatewayd-public's reverse proxy. On a split
	// compute box the TCP listener is also the schedd→compute synth
	// transport, so it must use this same mux; otherwise the cross-box
	// /v1/invocations:dispatch request falls through to the customer
	// handler and returns 404 while the VM wake itself succeeds.
	publicListenerHandler := http.Handler(publicHandler)
	if deps.synth != nil {
		unifiedMux := http.NewServeMux()
		// LOAD-BEARING ORDER: register Handle("/", publicHandler) FIRST,
		// then the more-specific synth routes AFTER. Go's
		// http.ServeMux uses longest-prefix matching, NOT
		// registration order — the catch-all written first does
		// NOT shadow the more-specific patterns written after.
		// Re-ordering this block "for readability" still works
		// in Go, but readers expect registration order to match
		// routing order and may "fix" it in a way that does NOT
		// work (e.g. moving the catch-all last while keeping
		// longest-prefix semantics). DO NOT change the order
		// without also updating the unified-mux test in
		// pkg/gateway/synth_test.go (TestSynthServer_UnifiedMux_RoutesPathsCorrectly).
		unifiedMux.Handle("/", publicHandler)
		if realtimeControlProxy != nil {
			unifiedMux.Handle("/v1/internal/realtime/", realtimeControlProxy)
		}
		// Pull the synth mux out of the SynthServer via a small
		// accessor; the server exposes SetHandler so the caller
		// owns the unified mux. The synth mux itself carries
		// the three routes registered in NewSynthServer.
		unifiedMux.Handle("/v1/synthesize", deps.synth.Mux())
		unifiedMux.Handle("/v1/invocations:dispatch", deps.synth.Mux())
		// Issue #757 / ADR-100 (commit #13): schedd's dispatch tick
		// posts trigger-driven batches here. SynthServer.handleInvocationDispatchBatch
		// fans each record through the same Invoke path and aggregates
		// the AWS Lambda ReportBatchItemFailures response back to the
		// schedd. The "POST /..." method-routed Handle below is the
		// route the spec-check AST scanner walks; the inner
		// unifiedMux.Handle above is the runtime prefix that
		// actually serves traffic on the unix socket.
		//
		// POST-only at the unified-mux level — a future GET surface
		// for a status read MUST go in the inner sub-mux
		// (synth.go:99), not here. Registering a bare
		// "/v1/invocations:dispatch_batch" pattern on top of the
		// POST-specific one was a copy-paste hazard: a future
		// maintainer adding GET for a status read would
		// silently fail because the bare pattern dispatches into
		// the POST handler's mux, which returns 405, not the
		// intended GET handler. Audit round 2 finding #3 (PR
		// #910).
		unifiedMux.Handle("POST /v1/invocations:dispatch_batch", deps.synth.Mux())
		unifiedMux.Handle("/healthz", internalHealthRoute(deps.synth.Mux(), publicHandler))
		// The compute data-plane listener is private: the generated nftables
		// policy admits port 8080 only from the control plane. Expose metrics at
		// a private platform path so Prometheus can scrape every compute node
		// without stealing a customer's ordinary /metrics application route.
		// Do not install this route on the single-box/public role.
		installComputeMetricsRoute(unifiedMux, cfg.Role, controlMux)
		// Wrap with h2c so the in-process unix-socket hop negotiates
		// H2C prior knowledge (no TLS). The customer publicHandler
		// speaks HTTP/1.1 downstream, but the gatewayd-public ← →
		// gatewayd-internal hop now carries H2 frames.
		//
		// Streaming responses (app.StreamingEnabled=true) still go
		// through the existing HTTP/1.1 chunked path inside the
		// handler — H2C is transparent to streaming because the
		// handler writes chunked on its own writer.
		//
		// Go 1.24+: the SynthServer's http.Server has Protocols set
		// to {HTTP/1.1, UnencryptedHTTP2} (see NewSynthServer), so
		// H2C is negotiated natively on the listener. No wrapper
		// needed — the deprecated golang.org/x/net/http2/h2c package
		// is gone.
		keepPath := muxroute.KeepPath(unifiedMux, publicHandler)
		deps.synth.SetHandler(keepPath)
		publicListenerHandler = keepPath
	} else if realtimeControlProxy != nil {
		// Legacy/test wiring without SynthServer still needs the private
		// control hop; keep ordinary customer routing as the catch-all.
		mux := http.NewServeMux()
		mux.Handle("/", publicHandler)
		mux.Handle("/v1/internal/realtime/", realtimeControlProxy)
		publicListenerHandler = muxroute.KeepPath(mux, publicHandler)
	}
	if deps.runtimeIngressIdentity != nil {
		publicListenerHandler = ingress.Wrap(publicListenerHandler, deps.runtimeIngressIdentity)
		if deps.synth != nil {
			deps.synth.SetHandler(publicListenerHandler)
		}
	}
	// addSrv is the closure for the public :8080 + control listeners
	// below; declared above so the unified-mux block above can run
	// before the public-listener gate without depending on it.
	// Plain-:8080 path. ADR-068 / Tier A7 split: TLS termination
	// moved to gatewayd-public (certmagic, httpsec, :443/:80 ACME
	// mux); this daemon no longer builds a *gateway.TLSBundle. The
	// e2e harness hits this listener over plain HTTP.
	//
	// When FAAS_GATEWAY_LISTEN is the publicListenOffSentinel ("off"),
	// skip the public listener entirely: the daemon serves only on the
	// unix socket at /run/faas/gatewayd-internal.sock (forwarded to by
	// gatewayd-public) and the control plane (controlAddr). This is the
	// production shape per ADR-068 / Tier A7 split;
	// faas-gatewayd-internal.service ships with FAAS_GATEWAY_LISTEN=off
	// in Environment=.
	if listenAddr != publicListenOffSentinel {
		srv := deps.newSrv(listenAddr, publicListenerHandler)
		public := srv
		public.Addr = listenAddr
		// The factory also builds the control listener and therefore starts
		// with its tighter 30 s defaults. Replace both values for this public
		// listener: http.Server starts WriteTimeout before the handler reads
		// the body, so either deadline must cover the largest valid upload.
		public.ReadTimeout = readTimeoutOrDefault(deps.readTimeout)
		public.WriteTimeout = writeTimeoutOrDefault(deps.writeTimeout)
		if public.MaxHeaderBytes == 0 {
			// Issue #995 Phase 3 / ADR-121: cap the header block on
			// the public listener too. gatewayd-public already
			// enforces 1 MiB, but defence in depth — a
			// misconfigured upstream that bypasses gatewayd-public
			// (loopback-only tests, the legacy single-box path)
			// still hits this cap.
			public.MaxHeaderBytes = int(api.DefaultMaxHeaderBytes)
		}
		publicDrain := addSrv(public)
		l, lerr := deps.listen("tcp", listenAddr)
		if lerr != nil {
			log.Error("gatewayd public listen failed", "addr", listenAddr, "err", lerr)
			return lerr
		}
		go func() {
			log.Info("gatewayd public listening", "addr", listenAddr)
			if err := publicDrain.ServeErr(public.Serve(publicDrain.Listener(l))); err != nil {
				errc <- err
			}
		}()
	} else {
		log.Info("gatewayd public listener disabled (FAAS_GATEWAY_LISTEN=off); serving on unix socket only")
	}
	ctrlAddr := controlAddr
	if deps.controlAddr != "" {
		ctrlAddr = deps.controlAddr
	}
	// PR #218 review finding: refuse non-loopback binds for the control
	// listener when the env knob was used. The control mux is
	// unauthenticated by design (operator-prometheus scrape), so an
	// accidental public bind would expose /metrics. The default address
	// is already loopback so this only fires for misconfigured overrides
	// (and silently no-ops for in-process tests that inject via
	// deps.controlAddr on a loopback listener).
	if os.Getenv("FAAS_GATEWAY_CONTROL_LISTEN") != "" {
		if err := assertLoopbackBind(ctrlAddr); err != nil {
			return fmt.Errorf("gatewayd: FAAS_GATEWAY_CONTROL_LISTEN must bind loopback: %w", err)
		}
	}
	serviceProxyAddr := strings.TrimSpace(cfg.ServiceProxyListen)
	if err := startRehearsalObjectProxy(ctx, deps, serviceProxyAddr, cfg.NodeName, errc); err != nil {
		return err
	}
	if err := startRehearsalPostgresProxy(ctx, deps, serviceProxyAddr, cfg.NodeName, errc); err != nil {
		return err
	}
	serviceProxyTLS, tlsErr := serviceProxyHTTPSConfig(cfg)
	if tlsErr != nil {
		return tlsErr
	}
	deps.sandboxForwarder, deps.sandboxCallLog = newSandboxForwarder(deps), newSandboxCallLog(deps, log)
	if serviceTCPAddr := strings.TrimSpace(cfg.ServiceTCPListen); serviceTCPAddr != "" {
		if err := validateServiceTCPListen(serviceTCPAddr, serviceProxyAddr); err != nil {
			return err
		}
		if guestServices == nil {
			return errors.New("gatewayd: service_tcp_listen requires an available guest service proxy")
		}
		drainServiceTCP, err := startServiceTCPProxy(ctx, deps, serviceTCPAddr, guestServices, deps.pgStore, cfg.NodeName, errc, log)
		if err != nil {
			return err
		}
		sessionDrains = append(sessionDrains, drainServiceTCP)
	}
	if guestServices != nil && deps.pool != nil && deps.sandboxForwarder != nil {
		sessionDrains = append(sessionDrains, startSandboxCalls(ctx, deps, guestServices, errc, log))
	}
	if deps.sandboxCallLog != nil {
		go deps.sandboxCallLog.Run(ctx)
		sessionDrains = thenFlush(deps.sandboxCallLog, sessionDrains)
	}
	if err := validateDatabaseRoute(cfg); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.DatabaseRouteListen) != "" {
		if err := startDatabaseRoute(ctx, deps, cfg, errc, log); err != nil {
			return err
		}
	}
	if serviceProxyAddr != "" {
		if err := validateServiceProxyListen(serviceProxyAddr); err != nil {
			return err
		}
		if guestServiceProxy == nil {
			if serviceProxyTLS != nil {
				return errors.New("gatewayd: private service HTTPS requires an available guest service proxy")
			}
			log.Warn("gatewayd guest service proxy disabled; dependencies are unavailable", "addr", serviceProxyAddr)
		} else {
			if err := startGuestServiceHTTPListeners(deps, serviceProxyAddr, guestServiceProxy, addSrv, errc, log); err != nil {
				return err
			}
			if serviceProxyTLS != nil {
				httpsAddr := strings.TrimSpace(cfg.ServiceProxyHTTPSListen)
				httpsSrv := deps.newSrv(httpsAddr, serviceProxyHTTPSHandler(guestServiceProxy))
				httpsSrv.Addr = httpsAddr
				httpsSrv.TLSConfig = serviceProxyTLS
				httpsSrv.Protocols = new(http.Protocols)
				httpsSrv.Protocols.SetHTTP1(true)
				httpsSrv.Protocols.SetHTTP2(true)
				httpsSrv.ReadTimeout = readTimeoutOrDefault(deps.readTimeout)
				httpsSrv.WriteTimeout = writeTimeoutOrDefault(deps.writeTimeout)
				guestServiceServer(httpsSrv)
				httpsDrain := addSrv(httpsSrv)
				httpsListener, listenErr := deps.listen("tcp", httpsAddr)
				if listenErr != nil {
					return fmt.Errorf("gatewayd guest service HTTPS listen %s: %w", httpsAddr, listenErr)
				}
				httpsListener = guestServiceListener{httpsListener}
				go func() {
					log.Info("gatewayd guest service HTTPS listening", "addr", httpsAddr)
					if err := httpsDrain.ServeErr(httpsSrv.ServeTLS(httpsDrain.Listener(httpsListener), "", "")); err != nil {
						errc <- err
					}
				}()
			}
			bridgeIP, bridgeErr := serviceProxyBridgeIP(serviceProxyAddr)
			if bridgeErr != nil {
				return fmt.Errorf("gatewayd: service discovery DNS bridge address: %w", bridgeErr)
			}
			upstreams := deps.serviceDNSUpstreams
			if upstreams == nil {
				upstreams = serviceDiscoveryUpstreams
			}
			for _, dnsPort := range []int{gateway.ServiceDiscoveryDNSPort, gateway.RehearsalServiceDiscoveryDNSPort, gateway.SandboxRegistriesDNSPort, gateway.SandboxWebDNSPort} {
				dnsHandler, dnsErr := gateway.NewServiceDiscoveryDNSHandler(bridgeIP, upstreams(), log, guestServiceCallerResolver, guestServiceAliasAllowed)
				if dnsErr != nil {
					return fmt.Errorf("gatewayd: service discovery DNS: %w", dnsErr)
				}
				if dnsPort == gateway.ServiceDiscoveryDNSPort {
					dnsHandler.WithMetrics(handler.Metrics())
				}
				if dnsPort == gateway.RehearsalServiceDiscoveryDNSPort {
					dnsHandler.WithPrivateServiceNamesOnly()
				}
				// ADR-20261027090013 §6: registries-mode sandbox sessions
				// resolve package registries and git hosts only.
				if dnsPort == gateway.SandboxRegistriesDNSPort {
					dnsHandler.WithAllowedNamesOnly(api.SandboxRegistryHost)
				}
				// ADR-20261112121456 §2: web-mode sandbox sessions resolve
				// public names only, never Gregale's internal ones.
				if dnsPort == gateway.SandboxWebDNSPort {
					dnsHandler.WithAllowedNamesOnly(api.SandboxWebHost)
					// A session's domain policy stops the lookup, not only
					// the connection. Without vmmd's hook below the gate
					// opens nothing, so there is no policy to ask.
					if deps.nodeCache != nil && deps.pgStore != nil && cfg.NodeName != "" {
						dnsHandler.WithOwnerPolicyFirst()
					}
				}
				if chaosMatchRecorder != nil {
					dnsHandler.WithScenarioDNSChaos(newServiceDNSChaosResolver(deps.pgStore, cfg.NodeName), chaosMatchRecorder.Observe)
				}
				// ADR-373: refuse abuse infrastructure at the pinned resolver.
				// FAAS_DNS_BLOCKLIST_FILE adds operator threat feeds to the
				// built-in mining-pool list; a configured file that cannot be
				// read fails startup rather than silently dropping the feed.
				var extraBlocked map[string]string
				if path := strings.TrimSpace(os.Getenv("FAAS_DNS_BLOCKLIST_FILE")); path != "" {
					loaded, loadErr := gateway.LoadDNSBlocklistFile(path)
					if loadErr != nil {
						return fmt.Errorf("gatewayd: %w", loadErr)
					}
					extraBlocked = loaded
				}
				blocklist := gateway.NewDNSBlocklist(extraBlocked)
				dnsHandler.WithBlocklist(blocklist, func(category string) {
					if c := deps.opsMetrics.DNSBlocked(category); c != nil {
						c.Inc()
					}
				})
				log.Info("gatewayd: guest DNS blocklist loaded", "domains", blocklist.Len())
				// ADR-373 DNS-gated egress: report every guest answer to this
				// node's vmmd before replying, so the guest may connect to it.
				// ADR-20261026150000: a bound managed database's answer also
				// opens its port for the calling app.
				if deps.nodeCache != nil && deps.pgStore != nil && cfg.NodeName != "" {
					dnsHandler.WithResolvedEgressPreparation(newResolvedEgressHook(deps.nodeCache.cache, newLocalNodeID(deps.pgStore, cfg.NodeName),
						newDatabaseEgressIndex(deps.pgStore)))
				}
				// ADR-576: answer service names with service addresses only once
				// the TCP proxy behind them is configured.
				if cfg.ServiceTCPDNS {
					if strings.TrimSpace(cfg.ServiceTCPListen) == "" || deps.pgStore == nil {
						return errors.New("gatewayd: service_tcp_dns requires service_tcp_listen and the state store")
					}
					var booting bootingServiceAddressCallerLookup
					if deps.nodeCache != nil && cfg.NodeName != "" {
						booting = newBootingServiceAddressCallerLookup(deps.pgStore, deps.nodeCache.cache, newLocalNodeID(deps.pgStore, cfg.NodeName))
					}
					dnsHandler.WithServiceAddressLookup(newServiceAddressLookup(deps.pgStore, cfg.NodeName, booting, log))
					if callers, ok := newSandboxCallers(deps, deps.pgStore); ok && dnsPort == gateway.ServiceDiscoveryDNSPort {
						dnsHandler.WithSandboxSessionAddresses(callers.addresses(cfg.NodeName, booting))
					}
					log.Info("gatewayd: service DNS answers private service addresses", "service_address_cidr", api.ServiceAddressCIDR().String())
				}
				// ADR-1027: app guests reach managed databases through the
				// private route; rehearsal guests see private services only.
				if dnsPort == gateway.ServiceDiscoveryDNSPort {
					if err := withDatabaseRouteDNS(dnsHandler, cfg, log); err != nil {
						return err
					}
					if guestServiceCallerIdentity != nil {
						dnsHandler.WithObjectRelayName(api.EnvironmentBranchObjectRelayHost)
					}
				}
				dnsAddr := net.JoinHostPort(bridgeIP.String(), strconv.Itoa(dnsPort))
				listenPacket := deps.listenPacket
				if listenPacket == nil {
					listenPacket = wire.ListenPacketInherited
				}
				packetConn, packetErr := listenPacket("udp", dnsAddr)
				if packetErr != nil {
					return fmt.Errorf("gatewayd: service discovery DNS UDP listen %s: %w", dnsAddr, packetErr)
				}
				dnsTCP, tcpErr := deps.listen("tcp", dnsAddr)
				if tcpErr != nil {
					_ = packetConn.Close()
					return fmt.Errorf("gatewayd: service discovery DNS TCP listen %s: %w", dnsAddr, tcpErr)
				}
				udpServer := &dns.Server{PacketConn: packetConn, Handler: dnsHandler, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second}
				tcpServer := &dns.Server{Listener: dnsTCP, Net: "tcp", Handler: dnsHandler, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second}
				serviceDiscoveryServers = append(serviceDiscoveryServers, udpServer, tcpServer)
				go func() {
					log.Info("gatewayd service discovery DNS listening", "addr", dnsAddr, "network", "udp")
					if err := udpServer.ActivateAndServe(); err != nil && ctx.Err() == nil {
						errc <- err
					}
				}()
				go func() {
					log.Info("gatewayd service discovery DNS listening", "addr", dnsAddr, "network", "tcp")
					if err := tcpServer.ActivateAndServe(); err != nil && ctx.Err() == nil {
						errc <- err
					}
				}()
			}
			if guestServiceCallerIdentity != nil && deps.pgStore != nil {
				if err := startEnvironmentBranchObjectRelay(deps, bridgeIP, guestServiceCallerIdentity, addSrv, errc, log); err != nil {
					return err
				}
			}
		}
	}
	// Claim both control sockets here, not in their serving goroutines: a
	// hand-off successor's readiness (below) closes every socket its
	// predecessor passed that nothing has claimed yet, and a later bind of the
	// same address fails while the predecessor still holds it. That race
	// restarted gatewayd-internal on fsn-3 on 2026-10-25 (bind 0.0.0.0:9097:
	// address already in use).
	ctrlListener, err := gateway.ListenControl(ctrlAddr)
	if err != nil {
		return fmt.Errorf("gatewayd: control listen %s: %w", ctrlAddr, err)
	}
	go func() {
		log.Info("gatewayd control listening", "addr", ctrlAddr)
		// A hand-off ends handoffCtx: the successor answers /metrics and probes.
		if err := gateway.ServeControl(handoffCtx, ctrlListener, controlMux); err != nil {
			errc <- err
		}
	}()
	if addr := privateControlAddr(cfg.Role, os.Getenv); addr != "" {
		var apps http.Handler
		if appsControl != nil {
			apps = appsControl
		}
		privateMux := newPrivateControlMux(apps, http.HandlerFunc(responseChecker.Capabilities), realtimeControlProxy)
		mountSandboxArchiveControl(privateMux, sandboxData)
		privateListener, err := gateway.ListenControl(addr)
		if err != nil {
			return fmt.Errorf("gatewayd: private control listen %s: %w", addr, err)
		}
		go func() {
			log.Info("gatewayd private control listening", "addr", addr)
			if err := gateway.ServeControl(handoffCtx, privateListener, privateMux); err != nil {
				errc <- err
			}
		}()
	}

	// Internal unix-socket RPC for schedd's cron dispatch (spec §4.4,
	// M7). Best-effort: if the socket can't bind (e.g. /run/faas
	// doesn't exist on a dev box), log and continue — the public +
	// control listeners are still up.
	servingListenerReady := listenAddr != "off"
	if deps.synth != nil {
		if err := deps.synth.Start(); err != nil {
			log.Warn("gatewayd synth listen failed; cron traffic will fail until restart",
				"socket", gatewaydInternalSocket, "err", err)
		} else {
			servingListenerReady = true
		}
	}
	if deps.pgStore != nil && servingListenerReady {
		managedHTTP := guestServiceProxy != nil && serviceProxyAddr != ""
		_, progressiveRollback := deps.backend.(*gateway.PGBackend)
		// A hand-off's successor registers its own process; the old
		// generation stops reporting so it cannot contest that registration.
		stopTrafficObserver := startTrafficRuntimeObserver(handoffCtx, deps.trafficSession, state.GatewayTrafficFeatures{
			RetryEnabled: publicRetryEnabled, RateCounterMode: mode,
			RetryCounterMode: retryBudget.CounterMode(), RetryBackendID: retryBudget.BackendID(),
			DeadlineSigning: deps.trafficDeadlines != nil, PolicySnapshot: deps.pool != nil,
			SecurityRevocation: deps.trafficRevocations != nil,
			ManagedHTTP:        managedHTTP, ManagedCircuit: managedHTTP && managedCircuitWired,
			// apid seals edge-rule header values only while every serving
			// gateway reports that it opens them (ADR-20261108110000).
			EdgeHeaderSecrets: deps.edgeRulesMatcher != nil &&
				(deps.edgeRulesMatcher.headerSecretOpener != nil || deps.edgeRulesMatcher.headerSecretsInject),
			ProgressiveRollback: progressiveRollback,
		}, readyProbe.ReadyFunc(), log)
		defer stopTrafficObserver()
	}
	// faas-gatewayd-internal.socket must only carry addresses this process
	// serves; anything else would hold its callers' connections forever.
	if err := wire.RequireInheritedListenersClaimed("gatewayd-internal"); err != nil {
		return err
	}

	notifyStop := wire.NotifyReadyWhen(ctx, readyProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, wire.NewLiveness(), deps.opsMetrics, log)()

	handoffs := wire.HandoffRequests(ctx)
	for {
		select {
		case err := <-errc:
			return err
		case <-handoffs:
			if _, err := wire.Handoff(ctx, wire.HandoffOptions{Log: log}); err != nil {
				log.Warn("gatewayd-internal: hand-off failed; this generation keeps serving", "err", err)
				continue
			}
			stores.markHandedOff()
			endHandoffWork()
			for _, stop := range deps.onHandoff {
				stop()
			}
			return drainOldGeneration(ctx, log, servers, serviceDiscoveryServers, sessionDrains, deps)
		case <-ctx.Done():
			// A hand-off drains without this budget: its old generation is not
			// bounded by the service manager's stop deadline.
			cleanup.beginDrain()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), drain.DrainGrace)
			defer cancel()
			if deps.drain != nil {
				// SSE and WebSocket sessions end now: their clients reconnect,
				// and the replacement process cannot start until this one exits.
				deps.drain.BeginShutdown()
			}
			//nolint:contextcheck // shutdown ctx must outlive the cancelled caller ctx (net/http contract).
			shutdownListenersAndSessions(shutdownCtx, servers, serviceDiscoveryServers, sessionDrains, deps.synth)
			if wakeAheadPersisted != nil {
				select {
				case <-wakeAheadPersisted:
				case <-shutdownCtx.Done():
				}
			}
			// ADR-068 / Tier A7 split: tlsBundle.Close + tlsCertExpiryCancel
			// moved to gatewayd-public's shutdown path (cmd/gatewayd-public/main.go).
			if deps.nodeCache != nil {
				// Closing every cached *grpc.ClientConn here means
				// in-flight ForwardHTTPStream RPCs see a "transport
				// closing" error → handler maps it to 502; the
				// listener is already draining so no new requests
				// land.
				_ = deps.nodeCache.Close()
			}
			// Issue #587 / PR-A: wait for the per-request drain
			// tracker to flush before exiting. shutdownCtx has
			// already been wired to drain.DrainGrace (25s). Deferred evidence,
			// egress and trace cleanup share the following 5s, capped at 30s
			// from drain start. Deployment must verify the service manager's
			// stop deadline separately. The drain sets its internal `draining`
			// flag so any post-Shutdown stragglers become no-op
			// Begin closures (pkg/gateway/drain.Drain doc).
			//
			// Exit-code discipline (systemd Restart=on-failure
			// contract, pkg/deploycontroller/controller.go:43-115):
			//   clean drain → return nil (no restart)
			//   deadline_exceeded / ctx_cancelled → return ctx.Err()
			//     so systemd restarts the daemon
			// Pre-PR-A this branch returned nil unconditionally,
			// which hid ctx-cancellation bugs from operators. The
			// PR-A fix surfaces them so a hung drain doesn't quietly
			// recycle on the next deploy.
			if deps.drain != nil {
				drainStart := time.Now()
				//nolint:contextcheck // shutdownCtx is intentionally
				// derived from context.Background() (line 1834)
				// because it must outlive the cancelled caller
				// ctx — the deadline budget for the drain comes
				// from drain.DrainGrace, not from the caller's
				// already-cancelled ctx. The Drain contract is to
				// honour shutdownCtx's deadline + cancellation;
				// the `deadline` param on Drain is the
				// upper-bound knob.
				outcome, drainErr := deps.drain.Drain(shutdownCtx, drain.DrainGrace)
				drainElapsed := time.Since(drainStart).Seconds()
				// Issue #587 / PR-A: record the drain histogram on
				// every shutdown so an operator can spot a
				// pattern of forced exits from the dashboard
				// without re-reading the daemon log. Recorded
				// against deps.metrics (gateway.Metrics) so the
				// existing /metrics scrape picks it up alongside
				// the rest of the gateway_* series.
				deps.metrics.ObserveDrainWait("gatewayd-internal", string(outcome), drainElapsed)
				if drainErr != nil {
					log.Warn("gatewayd-internal drain exited non-clean",
						"outcome", string(outcome),
						"max_inflight", deps.drain.MaxInflight(),
						"err", drainErr)
					return drainErr
				}
				if outcome != drain.OutcomeClean {
					log.Warn("gatewayd-internal drain exited non-clean",
						"outcome", string(outcome),
						"max_inflight", deps.drain.MaxInflight())
					return ctx.Err()
				}
			}
			return nil
		}
	}
}

// shutdownListenersAndSessions is shutdownListeners together with the raw
// listeners' sessionDrains.
func shutdownListenersAndSessions(ctx context.Context, servers []drainedServer, dnsServers []*dns.Server, sessionDrains []func(context.Context) error, synth *gateway.SynthServer) {
	var sessions sync.WaitGroup
	for _, drainSessions := range sessionDrains {
		sessions.Go(func() { _ = drainSessions(ctx) })
	}
	shutdownListeners(ctx, servers, dnsServers, synth)
	sessions.Wait()
}

// shutdownListeners stops every listener at once and waits for their
// requests within ctx. Stopping them one at a time let the first server's
// slowest request keep every later listener accepting and spend the grace
// serially, while connections to the stopped ones queued for the restart.
func shutdownListeners(ctx context.Context, servers []drainedServer, dnsServers []*dns.Server, synth *gateway.SynthServer) {
	var wg sync.WaitGroup
	for _, s := range dnsServers {
		wg.Go(func() { _ = s.ShutdownContext(ctx) })
	}
	for _, s := range servers {
		wg.Go(func() { _ = s.drain.Shutdown(ctx, s.srv) })
	}
	if synth != nil {
		wg.Go(func() { _ = synth.Stop(ctx) })
	}
	wg.Wait()
}

// drainedServer is an HTTP listener whose stop first lets accepted
// connections deliver their requests (wire.HTTPDrain).
type drainedServer struct {
	srv   *http.Server
	drain *wire.HTTPDrain
}

// unwiredBackend routes nothing; every request 404s until the Postgres routing
// cache and schedd wake path are connected in M5.
type unwiredBackend struct{}

func (unwiredBackend) Lookup(context.Context, string) (gateway.App, bool) {
	return gateway.App{}, false
}
func (unwiredBackend) Pick(string) gateway.PickResult { return gateway.PickResult{} }
func (unwiredBackend) HealthyCount(string) int        { return 0 }
func (unwiredBackend) Admit(context.Context, string, string, string, string, int) (string, gateway.WakeMethod, bool, error) {
	return "", gateway.WakeMethodUnspecified, false, nil
}

// LookupMirrorRules (PR-A3 / issue #72 / ADR-124) is a no-op on
// the unwired (test/dev fallback) backend — the runtime surface
// is the gateway's PGBackend; the unwired backend never dispatches
// mirror rules regardless of the customer's POST. Keeping the
// method satisfies the widened Backend interface so test builds
// wire this stub as Backend with zero changes elsewhere.
func (unwiredBackend) LookupMirrorRules(context.Context, string) ([]gateway.MirrorRuleRow, bool) {
	return nil, false
}

// ScheduleMirror (PR-A3 / issue #72 / ADR-124) — the unwired
// (test/dev fallback) backend doesn't dispatch mirror rules; the
// stub satisfies the widened Backend interface and is otherwise a
// no-op. Production wires PGBackend.ScheduleMirror through
// cmd/gatewayd-internal/backend.go where resolveSched looks up the
// per-app schedd client.
func (unwiredBackend) ScheduleMirror(context.Context, string, string, string) (string, string, error) {
	return "", "", nil
}

// envOrGateway returns the value of env key, or fallback when unset/empty.
// Named with the daemon prefix to avoid a collision if two daemons are ever
// linked into the same test binary.
func envOrGateway(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// writeTimeoutOrDefault resolves the http.Server.WriteTimeout the
// gatewayd public listener binds to (issue #471 / ADR-047 PR-A).
// The effective value is the larger of:
//
//  1. api.CustomerRequestEnvelopeTimeout — upload + platform waits + execution
//  2. cfg.ResponseWriteTimeout (TOML)     — a wider operator override
//
// A shorter operator value cannot make the advertised request-body contract
// unreachable. Slow clients are still bounded by the handler's total upload
// allowance and sliding idle read deadline.
func writeTimeoutOrDefault(d time.Duration) time.Duration {
	if d > api.CustomerRequestEnvelopeTimeout {
		return d
	}
	return api.CustomerRequestEnvelopeTimeout
}

// readTimeoutOrDefault mirrors writeTimeoutOrDefault for the
// http.Server.ReadTimeout field (issue #995 Phase 3 / ADR-121).
func readTimeoutOrDefault(d time.Duration) time.Duration {
	if d > api.CustomerRequestEnvelopeTimeout {
		return d
	}
	return api.CustomerRequestEnvelopeTimeout
}

// assertLoopbackBind rejects non-loopback control-listener addresses.
// The check accepts explicit 127.0.0.0/8 and ::1 forms plus the
// "localhost" hostname. Bare ":port" (empty host) is rejected —
// Listen on a bare ":port" binds 0.0.0.0, which is exactly what this
// guard exists to prevent. The PR #218 controlAddr env override only
// lands in the harness today, but a future operator footgun (env in a
// dev systemd unit) would otherwise be a silent /metrics exposure.
func assertLoopbackBind(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("parse %q: %w", addr, err)
	}
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("control listener %q is not loopback; bind 127.0.0.1:9090 (or ::1) only", addr)
}

// startGuestServiceHTTPListeners serves both canonical and persisted URLs
// through the same authorization handler and transport policy (ADR-384).
func startGuestServiceHTTPListeners(deps runDeps, addr string, handler http.Handler, addSrv func(*http.Server) *wire.HTTPDrain, errc chan<- error, log *slog.Logger) error {
	if err := validateServiceProxyListen(addr); err != nil {
		return err
	}
	host, _, _ := net.SplitHostPort(addr) // validated above
	for _, port := range []int{serviceProxyPort, serviceProxyLegacyPort} {
		httpAddr := net.JoinHostPort(host, strconv.Itoa(port))
		srv := deps.newSrv(httpAddr, handler)
		srv.Addr = httpAddr
		// ADR-197: preserve H1/H2C and the customer request envelope on
		// both ports; the control server's tighter defaults cut streams.
		srv.Protocols = new(http.Protocols)
		srv.Protocols.SetHTTP1(true)
		srv.Protocols.SetUnencryptedHTTP2(true)
		srv.ReadTimeout = readTimeoutOrDefault(deps.readTimeout)
		srv.WriteTimeout = writeTimeoutOrDefault(deps.writeTimeout)
		guestServiceServer(srv)
		drain := addSrv(srv)
		listener, err := deps.listen("tcp", httpAddr)
		if err != nil {
			return fmt.Errorf("gatewayd: guest service proxy listen %s: %w", httpAddr, err)
		}
		listener = guestServiceListener{listener}
		go func() {
			log.Info("gatewayd guest service proxy listening", "addr", httpAddr)
			if err := drain.ServeErr(srv.Serve(drain.Listener(listener))); err != nil {
				errc <- err
			}
		}()
	}
	return nil
}

func validateServiceProxyListen(addr string) error {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("gatewayd: service_proxy_listen must be host:port: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || (port != serviceProxyPort && port != serviceProxyLegacyPort) {
		return fmt.Errorf("gatewayd: service_proxy_listen must use reserved port %d or %d", serviceProxyPort, serviceProxyLegacyPort)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() {
		return fmt.Errorf("gatewayd: service_proxy_listen must bind a private host-bridge address")
	}
	return nil
}

func serviceProxyBridgeIP(addr string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return netip.Addr{}, err
	}
	return netip.ParseAddr(host)
}

func serviceDiscoveryUpstreams() []string {
	data, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil
	}
	var upstreams []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "nameserver" {
			continue
		}
		if ip := net.ParseIP(fields[1]); ip != nil {
			upstreams = append(upstreams, net.JoinHostPort(fields[1], "53"))
		}
	}
	return upstreams
}

const computeMetricsPath = "/v1/internal/metrics"

// installComputeMetricsRoute exposes only the private metrics path on a compute node's
// private data-plane listener. The listener is admitted from the control
// plane by the generated firewall; the single-box/public role never gets
// this route. The ordinary /metrics path remains customer-owned, including
// when gatewayd-public forwards an app-host request over its private hop.
func installComputeMetricsRoute(mux *http.ServeMux, boxRole role.Role, control http.Handler) {
	if mux == nil || control == nil || boxRole != role.RoleComputeOnly {
		return
	}
	mux.Handle(computeMetricsPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The private data-plane path is deliberately different from the
		// control listener's /metrics path. Rewrite it before dispatching into
		// ControlMux; handing the original path to that mux returns its 404.
		cloned := r.Clone(r.Context())
		cloned.URL.Path = "/metrics"
		cloned.URL.RawPath = ""
		control.ServeHTTP(w, cloned)
	}))
}

// weightsStoreAdapter (issue #556 / PR-B) adapts pkg/state.PgStore to
// the gateway.deploymentWeightsStore seam. The gateway package
// deliberately does NOT import pkg/state (same shape as Router above)
// so the hot-path picker has no Postgres dependency surface in tests;
// this adapter lives on the gatewayd-internal side where the
// pkg/state import already exists. It translates state.Deployment to
// gateway.DeploymentWeightsRow (only fields the picker reads).
type weightsStoreAdapter struct {
	store        liveDeploymentStore
	sessionID    string
	slotID       string
	drainTracker *activity.Tracker
	drainEnabled bool
}

func (a weightsStoreAdapter) LiveDeployments(ctx context.Context, appID string) ([]gateway.DeploymentWeightsRow, error) {
	deps, err := productionLiveDeployments(ctx, a.store, appID)
	if err != nil {
		return nil, err
	}
	out := make([]gateway.DeploymentWeightsRow, 0, len(deps))
	for _, d := range deps {
		out = append(out, gateway.DeploymentWeightsRow{
			ID:             d.ID,
			TrafficPercent: d.TrafficPercent,
		})
	}
	return out, nil
}

// DeploymentWeightsInstalled is called only after the picker swaps weights.
func (a weightsStoreAdapter) DeploymentWeightsInstalled(ctx context.Context, appID string, rows []gateway.DeploymentWeightsRow) error {
	if a.sessionID == "" {
		return nil
	}
	store, ok := a.store.(state.RuntimeUpgradeGatewayStore)
	if !ok {
		return state.ErrInvalidArgument
	}
	return gatewayconfirmation.RecordInstalled(ctx, store, a.sessionID, appID, rows)
}

// mirrorRulesStoreAdapter adapts the state-layer mirror rule projection to
// gateway.PGBackend's cache seam. Both the customer mirror fan-out and the
// debugger replay path use this adapter; replay additionally performs an
// authoritative read before admitting a target.
type mirrorRulesStoreAdapter struct {
	store *state.PgStore
}

func (a mirrorRulesStoreAdapter) ListMirrorRules(ctx context.Context, appID string) ([]gateway.MirrorRuleRow, error) {
	rules, err := a.store.ListMirrorRules(ctx, appID)
	if err != nil {
		return nil, err
	}
	out := make([]gateway.MirrorRuleRow, 0, len(rules))
	for _, r := range rules {
		out = append(out, gateway.MirrorRuleRow{
			ID:                 r.ID,
			AccountID:          r.AccountID,
			AppID:              r.AppID,
			SourceDeploymentID: r.SourceDeploymentID,
			MirrorDeploymentID: r.MirrorDeploymentID,
			Percent:            r.Percent,
			Enabled:            r.Enabled,
			IncludeBody:        r.IncludeBody,
			AllowUnsafeMethods: r.AllowUnsafeMethods,
			RedactHeaders:      r.RedactHeaders,
		})
	}
	return out, nil
}

// buildCentralRateLimitBackend shares the daemon's Postgres pool. The caller
// refuses central-mode startup when the pool is absent (ADR-570).
func buildCentralRateLimitBackend(pool *pgxpool.Pool, log *slog.Logger) (*state.PGRateLimitBackend, func(plan string) (float64, bool)) {
	if pool == nil {
		return nil, nil
	}
	rps := func(plan string) (float64, bool) {
		p := api.Plan(plan)
		if !p.Valid() {
			return 0, false
		}
		limits, ok := api.LimitsFor(p)
		if !ok {
			return 0, false
		}
		return float64(limits.RateLimitRPS), true
	}
	return state.NewPGRateLimitBackend(pool), rps
}

// routeMetricsMaxRoutesFromEnv reads FAAS_GATEWAY_ROUTE_METRICS_MAX_ROUTES,
// the operator override of api.RouteMetricsMaxRoutesPerGateway. Zero keeps
// the default; an invalid value is logged and ignored.
func routeMetricsMaxRoutesFromEnv(log *slog.Logger) int {
	raw := strings.TrimSpace(os.Getenv("FAAS_GATEWAY_ROUTE_METRICS_MAX_ROUTES"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		if log != nil {
			log.Warn("gatewayd-internal: ignoring invalid FAAS_GATEWAY_ROUTE_METRICS_MAX_ROUTES", "value", raw)
		}
		return 0
	}
	return n
}

// sweepRouteSeries deletes the per-route series of apps idle on this gateway
// for api.RouteMetricsSeriesIdleTTL (ADR-20261024154324).
func sweepRouteSeries(ctx context.Context, metrics *gateway.Metrics, log *slog.Logger) {
	ticker := time.NewTicker(api.RouteMetricsSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if n := metrics.SweepRouteSeries(now); n > 0 && log != nil {
				log.Debug("gatewayd-internal: dropped idle per-route series", "apps", n)
			}
		}
	}
}

// prunePreAuthCounters bounds storage left by source rotation and removed
// policies. Every replica can run it safely: row locks skip a peer's batch.
func prunePreAuthCounters(ctx context.Context, backend *state.PGRateLimitBackend, log *slog.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		pruneCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		removed, err := backend.PrunePreAuthCounters(pruneCtx)
		failureRemoved, failureErr := backend.PrunePreAuthFailureCounters(pruneCtx)
		cancel()
		if err != nil && log != nil {
			log.Warn("gatewayd-internal: pre-auth counter prune failed", "error", err)
		} else if removed > 0 && log != nil {
			log.Debug("gatewayd-internal: pruned idle pre-auth counters", "removed", removed)
		}
		if failureErr != nil && log != nil {
			log.Warn("gatewayd-internal: pre-auth failure counter prune failed", "error", failureErr)
		} else if failureRemoved > 0 && log != nil {
			log.Debug("gatewayd-internal: pruned idle pre-auth failure counters", "removed", failureRemoved)
		}
	}
}

// rpsKind is a tiny stringifier for the rps closure kind. Used
// in the "rate-limit central mode armed" log line so an
// operator can confirm the closure compiled to the api.LimitsFor
// lookup at boot. Purely cosmetic.
func rpsKind(fn func(plan string) (float64, bool)) string {
	if fn == nil {
		return "noop"
	}
	return "api.LimitsFor"
}

// applyWorkflowOperationHeaders renders a ledger-resolved workflow step's
// Operation identity for the guest. A nil step adds nothing.
func applyWorkflowOperationHeaders(h http.Header, step *state.WorkflowOperationStep) {
	if step == nil {
		return
	}
	h.Set(api.OperationIDHeader, step.OperationID)
	h.Set(api.OperationExecutionKindHeader, "workflow")
	h.Set(api.OperationWorkflowRunHeader, step.RunID)
	h.Set(api.OperationWorkflowStepHeader, step.StepName)
	h.Set(api.OperationGenerationHeader, strconv.Itoa(step.Generation))
	h.Set(api.OperationAttemptHeader, strconv.Itoa(step.Attempt))
	h.Set(api.OperationWorkflowCapabilityHeader, step.Capability)
}

// gatewayRegistry is the registry gatewayd-internal's /metrics serves, or nil
// when the daemon runs without gateway metrics (some tests).
func gatewayRegistry(m *gateway.Metrics) prometheus.Registerer {
	if m == nil {
		return nil
	}
	return m.Registry()
}
