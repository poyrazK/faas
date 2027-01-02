// Command vmmd — microVM supervisor: firecracker + jailer, the only root
// component (spec §4.4). vmmd owns everything that touches
// /usr/bin/firecracker and the jailer. It is the sole root-privileged daemon;
// per-VM work drops to the jailer immediately. Do not add a path that lets
// another component touch firecracker directly (spec §Component ownership).
//
// M1 wires the gRPC control surface (CreateFromSnapshot, CreateColdBoot,
// Pause+Snapshot, Destroy, Stats) per ADR-013..016. The control-plane TCP
// port is gated by the metrics_addr config field; the only required listen
// is the unix-domain socket at /run/faas/vmmd.sock.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/builderslots"
	"github.com/onebox-faas/faas/pkg/capdecl/runtimecheck"
	"github.com/onebox-faas/faas/pkg/credhash"
	"github.com/onebox-faas/faas/pkg/daemonunit"
	"github.com/onebox-faas/faas/pkg/datarepair"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/dbvm"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/fcvm/cpustats"
	"github.com/onebox-faas/faas/pkg/fcvm/logbuf"
	"github.com/onebox-faas/faas/pkg/fcvm/netstats"
	"github.com/onebox-faas/faas/pkg/frameworkready"
	"github.com/onebox-faas/faas/pkg/functionlifetime"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/mcpprotocol"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/nodereport"
	"github.com/onebox-faas/faas/pkg/objectgc"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/snapshothipd"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagegrant/secretdgrant"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/vmmdmount"
	"github.com/onebox-faas/faas/pkg/webbotauth"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
)

// ellipticP256 returns the P-256 curve. Mirrors
// sched.ecdsaP256 without importing the unexported name from
// pkg/sched — we just need a stable pointer for the curve
// equality check inside loadNodeSigningKey.
func ellipticP256() elliptic.Curve { return elliptic.P256() }

func configuredRuntimeBaseGenerations(envLookup func(string) string) (map[string]string, error) {
	if envLookup == nil {
		envLookup = os.Getenv
	}
	// The rollout pre-stage publishes, and base-adoption-check gates on,
	// this same list (ADR-20261024191249), and imaged routes it to the same
	// generation keys (ADR-20261026181418).
	out, err := imaged.ConfiguredBaseGenerations(runtime.GOARCH, envLookup)
	if err != nil {
		return nil, fmt.Errorf("vmmd: %w", err)
	}
	return out, nil
}

// signalAdapter (M-2 / ADR-138 §Decision 1) wraps *fcvm.Manager
// so the gRPC surface can take int32 (the wire shape — every
// language binding sees int32) while the underlying Manager
// uses syscall.Signal (the kernel shape). All other Manager
// methods are inherited via embedding; only SignalAndKill
// needs the int32→syscall.Signal translation. The adapter is
// intentionally minimal — a single-method wrapper that keeps
// Manager's public API syscall-typed (matches the fcvm
// package's kernel-shaped idiom) without leaking the wire
// type into fcvm.
type signalAdapter struct {
	*fcvm.Manager
}

// vmmdgrpc reports an instance its bridges cannot reach through this method
// (reportTrafficUnreachable); the adapter must keep exposing it.
var _ interface {
	ReportLivenessFailed(ctx context.Context, instanceID, reason string)
} = signalAdapter{}

// vmmd checks snapshot keys against the instance's deployment through this
// lookup; a wrapper that hid it would turn the check off (bug hunt H95).
var _ vmmdgrpc.InstanceDeploymentLookup = signalAdapter{}

func (a signalAdapter) SignalAndKill(ctx context.Context, instance string, signal int32, graceSeconds int32) (bool, int32, error) {
	return a.Manager.SignalAndKill(ctx, instance, syscall.Signal(signal), time.Duration(graceSeconds)*time.Second)
}

// defaultNodeKeyPath is the canonical location for the slice-3
// node signing key (ADR-053). Mirrors DefaultSignKeyPath from
// pkg/cosign but lives under the vmmd-specific secrets dir so a
// future signer split (e.g. per-daemon keys) doesn't collide.
// Mode 0400 root:root on the install (PR-#237 stat-assert).
const defaultNodeKeyPath = "/etc/faas/secrets/vmmd/node.key"

// errNodeKeyInsecure is returned by loadNodeSigningKey when the
// node.key file's mode permits any group/other access. Inserting
// a node key whose file is readable by the faas-imaged or faas-
// schedd user is a §11 G2 violation: the canonical install is
// 0400 root:root (vmmd is the only root daemon, so the file is
// only readable because vmmd runs as root). Anything looser
// (group read, world read, any write/exec/setuid) is a PKI
// tamper signal and the daemon refuses to start.
var errNodeKeyInsecure = errors.New("vmmd: node.key mode permits group/other access")

// loadNodeSigningKey loads the per-node ECDSA P-256 signing key
// vmmd uses to stamp every CapacityReport with node_signature
// (ADR-053).
//
// Returns (nil, "", nil) when the file is missing — single-box
// dev default falls through to pre-slice-3 mode (unsigned
// reports). The wire field is additive per ADR-016, so legacy
// schedd silently accepts the empty signature.
//
// On a non-empty file: the file must be mode 0400 root:root
// (mode 0440 owner+group read is NOT accepted here — vmmd is
// the only root daemon, so the canonical install is owner-only
// to keep the post-restart file-mode stat-assert simple). The
// PEM type must be PRIVATE KEY (PKCS#8) and the curve must be
// P-256. The key_id is computed once as SHA-256(SPKI) hex so the
// hot path stays cheap and the schedd-side registry can bind
// signatures to the leaf's identity without re-running the PEM
// parse on every report.
//
// The mode check is performed via the open fd (f.Stat after
// os.Open), not a separate os.Stat call. A separate Stat +
// ReadFile pair is TOCTOU-racy: an attacker with write access
// to /etc/faas/secrets/vmmd/ could chmod 0400 node.key, then
// replace its body before ReadFile sees the new contents.
// Reading the inode via the open fd binds the mode check to
// the same inode the body comes from — a rename-aside attack
// surfaces as the open fd continuing to read the original
// (now-unlinked) inode, not as a swapped body.
//
// The matching public key is registered in schedd's
// compute_node_keys table by an out-of-band install step; the
// registry listens for `compute_node_changed` pg_notify and
// picks up the row within its next refresh tick (migration
// 00076).
// loadNodeSigningKeyDefault is the zero-arg shim used by every
// call site that doesn't carry a vmmd.toml (notably the
// loadNodeSigningKey unit tests and any test that exercises the
// env-var fallback path). Delegates to loadNodeSigningKey with
// an empty pathOverride so the env-or-default resolution
// applies.
func loadNodeSigningKeyDefault() (*ecdsa.PrivateKey, string, error) {
	return loadNodeSigningKey("")
}

func loadNodeSigningKey(pathOverride string) (*ecdsa.PrivateKey, string, error) {
	// Resolution order (most-specific first):
	//   1. pathOverride — empty string means "use the next layer down".
	//      Wired from cfg.NodeKeyPath in run() so a vmmd.toml with
	//      `node_key_path = "/path/to/key"` is honoured.
	//   2. FAAS_VMMD_NODE_KEY_PATH env var — containerised-deploys
	//      path (no toml in those images).
	//   3. defaultNodeKeyPath — the canonical install location
	//      /etc/faas/secrets/vmmd/node.key.
	//
	// Layer 1 wins over the env var so an operator who sets BOTH
	// gets the toml value; that matches the precedence every other
	// daemon follows (config.go + daemonunitspec wiring). Passing
	// empty from run() preserves the original env-or-default
	// behaviour for callers that don't carry a config (notably
	// tests that exercise this function directly).
	path := pathOverride
	if path == "" {
		path = envOr("FAAS_VMMD_NODE_KEY_PATH", defaultNodeKeyPath)
	}
	//nolint:forbidigo // vetted daemon-id path (/etc/faas/secrets/vmmd/node.key); the
	// openCustomerFile guard is for customer-supplied CLI paths. Here the
	// path is constructed from the FAAS_VMMD_NODE_KEY_PATH env var with a
	// fixed default, then stat'd on the same fd to bind the mode check to
	// the body read (F4 TOCTOU pin) — os.ReadFile would discard the fd and
	// re-introduce the swap window.
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// Pre-slice-3 mode: no node key on disk. The
			// publisher emits unsigned reports; legacy
			// schedd accepts, slice-3 schedd (with a
			// configured registry) rejects the stream.
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("vmmd: open node key %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	// Mode 0400 strict, read via the open fd so the inode
	// can't be swapped between the mode check and the body
	// read. vmmd is root, so group/other bits are an
	// unambiguous tamper signal. Anything looser →
	// errNodeKeyInsecure (fail-loud, not fail-open).
	info, err := f.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("vmmd: fstat node key %q: %w", path, err)
	}
	// Mode 0400 strict, AND no setuid/setgid/sticky bits.
	// info.Mode().Perm() returns only the lower 9 bits
	// (rwxrwxrwx), so a file with mode 0o4600 (setuid + no
	// group/other read) would otherwise pass the perm check
	// while still being an unprivileged-escalation surface.
	// Rejecting anything beyond the strict 9 bits closes
	// that window — the canonical install is owner-read only
	// and any deviation (sticky, setuid, setgid, write, exec)
	// is a PKI tamper signal.
	if perm := info.Mode().Perm(); perm != 0o400 {
		return nil, "", fmt.Errorf("vmmd: node.key %q mode %#o: %w",
			path, perm, errNodeKeyInsecure)
	}
	if extra := info.Mode() &^ os.ModePerm; extra != 0 {
		return nil, "", fmt.Errorf("vmmd: node.key %q has setuid/setgid/sticky bits (%#o): %w",
			path, extra, errNodeKeyInsecure)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, "", fmt.Errorf("vmmd: read node key %q: %w", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, "", fmt.Errorf("vmmd: node key %q is not PEM-encoded", path)
	}
	// PKCS#8 form. The image builder (cmd/faas-pki) emits
	// "PRIVATE KEY" (PKCS#8), not "EC PRIVATE KEY" (SEC1),
	// so the matching PEM type is required.
	if block.Type != "PRIVATE KEY" {
		return nil, "", fmt.Errorf("vmmd: node key %q PEM type %q, want PRIVATE KEY",
			path, block.Type)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, "", fmt.Errorf("vmmd: parse node key %q: %w", path, err)
	}
	priv, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, "", fmt.Errorf("vmmd: node key %q is not ECDSA (got %T)", path, key)
	}
	if priv.Curve != ellipticP256() {
		return nil, "", fmt.Errorf("vmmd: node key %q curve %s, want P-256",
			path, priv.Curve.Params().Name)
	}
	keyID, err := nodereport.KeyID(&priv.PublicKey)
	if err != nil {
		return nil, "", fmt.Errorf("vmmd: compute key_id for %q: %w", path, err)
	}
	return priv, keyID, nil
}

const metricsPath = "/metrics"

func main() {
	if runMountBindHelper() {
		return
	}
	if code, ok := runAdoptionCommand(os.Args[1:], os.Stdout, os.Stderr); ok {
		os.Exit(code)
	}
	wire.Daemon("vmmd", run)
}

// runDeps is the dependency-injection seam for testing. Production code
// uses the defaults; tests can swap individual fields to drive `run` without
// needing KVM, root, or a real /etc/faas/vmmd.toml.
type runDeps struct {
	configPath  string                                                                                                // defaults to /etc/faas/vmmd.toml
	adminSocket string                                                                                                // vmmd's adoption admin socket; "" serves none
	detectFC    func(context.Context) (string, error)                                                                 // defaults to fcvm.DetectFirecrackerVersion
	readHostCPU func() (fcvm.HostCPU, error)                                                                          // defaults to fcvm.ReadHostCPU (ADR-20261024225612)
	listen      func(ctx context.Context, target string, tlsCfg *tls.Config, daemonUser string) (net.Listener, error) // defaults to wire.ListenAs (issue #95 / ADR-025)
	// readPhysBits is the host's physical address width, which gates pmem
	// (ADR-908). nil reads /proc/cpuinfo.
	readPhysBits func() (int, error)
	// databaseLeases overrides the jail uid allocator of a database node;
	// nil uses the whole range (tests share a host with a compute vmmd).
	databaseLeases dbvm.Leaser
	// openDB / openStore: invoked when a DB URL is configured, including
	// default-local nodes that need durable managed PostgreSQL admission.
	openDB    func(context.Context, string) (*pgxpool.Pool, error)
	openStore func(*pgxpool.Pool) *state.PgStore
	// detectOverlayIP — best-effort, default shelles out to
	// `tailscale ip -4`. nil means "skip overlay detection"
	// (WireGuard-mode operators set [compute_node].overlay_ip
	// explicitly and don't need this hook).
	detectOverlayIP func(context.Context) (string, error)
	// hostKey plumbing — function-typed so tests can drive first-boot
	// (LoadHostKey returns ErrHostKeyNotFound → GenerateAndSaveHostKey)
	// and restart (LoadHostKey returns id) paths without touching disk.
	loadHostKey    func(path string) (*agekey.Identity, error)
	loadHostKeys   func(dir string) ([]*agekey.Identity, error)
	genAndSaveKey  func(path string) (*agekey.Identity, error)
	writeRecipient func(path string, id *agekey.Identity) error
	// popCounters: PR-E egress-deny poll seam. nil → netns.PopCounters
	// (metal) / netns.PopCounters non-metal stub (unit tests on dev box).
	// Tests inject a stub map-returning func to drive runEgressPoll
	// without shelling out to nft.
	popCounters popCountersFunc
	// popInstanceCounters: C1 per-netns egress-denied poll seam.
	// nil selects netns.PopCountersInNetns.
	popInstanceCounters popInstanceCountersFunc
	// egressPollInterval: PR-E override for runEgressPoll's cadence.
	// nil → EgressPollInterval (15s). Tests inject a 1ms cadence so the
	// loop ticks fast enough to be observable in a unit test.
	egressPollInterval *time.Duration
	// startEgressPoll: PR-E seam. nil → start the production goroutine
	// bound to ctx + ops + popCounters + log. Tests inject a no-op to
	// skip the loop entirely, or a callback to observe the seam args.
	startEgressPoll func(ctx context.Context, ops *wire.OpsMetrics, pop popCountersFunc, interval time.Duration, log *slog.Logger)
	// scheddTarget: ADR-025 axis 5 — vmmd's outbound gRPC target for
	// the capacity publisher. Empty disables the publisher entirely
	// (single-box dev default). Tests inject a fake target to drive
	// the seam without a real schedd.
	scheddTarget string
	// scheddClientTLS: ADR-052 — mTLS config the capacity publisher
	// uses to dial schedd. nil → no TLS (single-box unix socket);
	// loaded from cfg.ScheddClientTLS in main.go and passed through.
	// Tests inject a stub to assert the seam forwards the right
	// *tls.Config to wire.DialContext.
	scheddClientTLS *tls.Config
	// capacityInterval: ADR-025 axis 5 — override for the publisher's
	// tick cadence. nil → CapacityInterval (1 s). Tests inject
	// sub-second cadence so the loop has observable ticks in a unit
	// test.
	capacityInterval *time.Duration
	// residentFn: ADR-025 axis 5 — leakcheck seam. nil → leakcheck.ResidentBytes.
	// Tests inject a stub returning a fixed map.
	residentFn func() (map[string]int64, bool)
	// startCapacityPublish: ADR-025 axis 5 — seam for the publisher
	// goroutine. nil → start the production loop rooted at runCapacityPublish.
	// Tests inject a no-op to skip the loop or a callback to drive
	// the seam args.
	//
	// `counts` is a countReader (PR-1 review) rather than a concrete
	// *fcvm.Manager so the production wiring still passes `mgr` (which
	// satisfies the interface) and tests can inject a stub without
	// booting a real Manager.
	startCapacityPublish func(ctx context.Context, counts countReader, nodeID string, cfg ComputeNodeConfig, scheddTarget string, scheddClientTLS *tls.Config, tick time.Duration, resident func() (map[string]int64, bool), nodeKey *ecdsa.PrivateKey, nodeKeyID string, log *slog.Logger)
	// startEgressWatcher: ADR-055 — seam for the runtime egress
	// policy watcher. nil → start the production goroutine bound to
	// ctx + log + the watcher struct built inline. Tests inject a
	// no-op to skip the loop, or a callback to capture the watcher
	// reference for stub-driven reload assertions.
	//
	// The watcher is gated on cfg.ComputeNode.NodeName != "" in
	// runWithDeps (mirrors the capacity publisher gate), so single-box
	// default-local vmmd does NOT observe the egress_policy_changed
	// channel. The watcher is the only consumer of NotifyEgressPolicyChanged.
	startEgressWatcher func(ctx context.Context, log *slog.Logger)
	// egressWatcher: the constructed watcher. nil in production
	// (runWithDeps builds it); tests inject a stub to drive Reload
	// without subscribing to pg_notify. Bulk of the watcher's logic
	// is in egressWatcher.Reload — see cmd/vmmd/egress_watcher.go.
	egressWatcher *egressWatcher
	// capCheck: DEPLOY-1 / ADR-075 capdecl gate seam. nil → call
	// runtimecheck.MustCheckOnBoot(capsDecl, log, nil) which exits
	// on violation in production. Tests inject func() error { return nil }
	// to bypass the live /proc/self/status check (the runner lacks
	// the production capset, and MustCheckOnBoot's os.Exit on
	// violation would kill the test process). Tests that want to
	// exercise the violation branch inject a func returning a
	// non-nil error.
	capCheck func() error
	// prepareJailHelper moves the release helper copy onto daemon startup.
	// nil lets orchestration tests avoid writing the production chroot.
	prepareJailHelper func(*fcvm.JailerVMM) error
	// Tests may inject recovery failure to verify startup stops before host
	// network effects and before serving RPCs. nil uses real native recovery.
	recoverNativeProcesses func(context.Context, *fcvm.Manager) error
	// recoverResources permits deterministic cancellation during startup inventory.
	// nil selects the platform restart quarantine implementation.
	recoverResources func(context.Context, *fcvm.Manager, string, fcvm.ResourceJournalConfig, *slog.Logger) (*fcvm.ResourceJournal, error)
}

func defaultDeps() runDeps {
	return runDeps{
		configPath:  envOr("FAAS_VMMD_CONFIG", "/etc/faas/vmmd.toml"),
		adminSocket: vmmdgrpc.AdoptionAdminSocket,
		detectFC:    fcvm.DetectFirecrackerVersion,
		readHostCPU: fcvm.ReadHostCPU,
		listen:      wire.ListenAs,
		openDB: func(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
			return db.OpenWithAppName(ctx, dsn, "faas-vmmd")
		},
		openStore:           func(pool *pgxpool.Pool) *state.PgStore { return state.NewPgStore(pool) },
		detectOverlayIP:     nil, // Mega-PR-B Commit 3: detectOverlayIP is bound inline at the only call site (post-LoadConfig) so it can read cfg.ComputeNode.OverlayCIDR. Legacy first-line behavior preserved when the detector finds tailscale but no PreferCIDR match.
		loadHostKey:         secretbox.LoadHostKey,
		loadHostKeys:        secretbox.LoadFleetAndHostKeys,
		genAndSaveKey:       secretbox.GenerateAndSaveHostKey,
		writeRecipient:      secretbox.WriteRecipientFile,
		popCounters:         netns.PopCounters,
		popInstanceCounters: netns.PopCountersInNetns,
		egressPollInterval:  durationPtr(EgressPollInterval),
		startEgressPoll:     nil, // defaultDeps() leaves nil so the runtime branch can detect "use production"
		scheddTarget:        envOr("FAAS_VMMD_SCHEDD_TARGET", "unix:///run/faas/schedd.sock"),
		capacityInterval:    durationPtr(CapacityInterval),
		prepareJailHelper: func(jailer *fcvm.JailerVMM) error {
			if err := jailer.PrepareJailHelper(); err != nil {
				return err
			}
			// Best effort: a launch stages on demand and falls back to the
			// installed jailer and firecracker (ADR-20261105100000).
			jailer.PrepareResidentBinaries()
			return nil
		},
		// residentFn left nil; runWithDeps fills it with
		// leakcheck.ResidentBytes once the resolver runs.
		// startCapacityPublish left nil; the runtime branch
		// detects "use production" and calls runCapacityPublish.
	}
}

func durationPtr(d time.Duration) *time.Duration { return &d }

// envOr returns the value of env key, or fallback when unset/empty.
// Named envOr to avoid colliding with any same-named helper in
// cmd/<other-daemon> if these are ever linked into the same binary.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(ctx context.Context, log *slog.Logger) error {
	// ADR 20261029202403 amendment 1: the attach credential ring, the only one a compute node holds: vmmd
	// checks interactive attach tokens.
	if err := credhash.Install(os.Getenv, credhash.FamilyAttach); err != nil {
		return fmt.Errorf("vmmd: %w", err)
	}
	return runWithDeps(ctx, log, defaultDeps())
}

func runWithDeps(ctx context.Context, log *slog.Logger, deps runDeps) error {
	// vmmd restart adoption ADR (guest channels): the job-exit listeners the
	// predecessor kept in systemd's fd store. Opened first, so every passed
	// descriptor is close-on-exec before any child process starts.
	fdStore, fdStoreErr := daemonunit.OpenFDStore()
	if fdStoreErr != nil {
		log.Warn("vmmd: stored listeners unreadable; adopted jobs re-bind", "err", fdStoreErr)
	}
	// DEPLOY-1 / ADR-075 capdecl gate. Validates the live
	// /proc/self/status against the declared capability set in
	// cmd/vmmd/caps.go. A misconfigured
	// AmbientCapabilities / CapabilityBoundingSet pair fails
	// fast with a *runtimecheck.Violation rather than silently
	// restart-looping in production (the failure mode that
	// drove DEPLOY-1). On success the check is silent — every
	// boot doesn't need a "validated" log line. Tests inject
	// deps.capCheck to bypass the live capset (the test runner
	// doesn't carry the production capset, and MustCheckOnBoot
	// calls os.Exit on violation).
	capCheck := deps.capCheck
	if capCheck == nil {
		capCheck = func() error { return runtimecheck.MustCheckOnBoot(capsDecl, log, nil) }
	}
	if err := capCheck(); err != nil {
		return err
	}
	ops := wire.NewOpsMetrics("vmmd")
	traceShutdown, traceErr := trace.InitTracerWithRegistry(ctx, "vmmd", wire.Version, log, ops.Registry(), ops.MetricPrefix())
	if traceErr != nil {
		return fmt.Errorf("vmmd: init tracing: %w", traceErr)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := traceShutdown(shutdownCtx); err != nil {
			log.Warn("vmmd: trace shutdown failed", "err", err)
		}
	}()

	cfg, err := LoadConfig(deps.configPath)
	if err != nil {
		return err
	}
	// Gate-B box-role gate. vmmd is a compute-only daemon — it
	// refuses to start under RoleControlPlane. The role is set
	// from TOML or FAAS_VMMD_ROLE at deploy time; default is
	// RoleSingleBox so single-box dev boots unmoved.
	if err := role.Require("vmmd", cfg.Role, role.RoleSingleBox, role.RoleComputeOnly, role.RoleDatabase); err != nil {
		return err
	}
	// ADR-1027: a database node runs database VMs only. Branch before any
	// compute setup so it never registers as a compute node.
	if role.Role(cfg.Role) == role.RoleDatabase {
		return runDatabaseNode(ctx, cfg, ops, log, deps)
	}
	if err := checkBridgeUIDRange(os.Getenv, "/etc/passwd", "/etc/group"); err != nil {
		return err
	}
	// PR scale-out tier-1 residual (Gap #3 wiring): seed the
	// slot allocator with the operator-supplied bridge CIDR so
	// every per-VM /30 lease (hostIPForSlot) is carved from the
	// right /16 on this box. The setter is documented as
	// "exactly once at boot, before any Acquire" (see
	// pkg/fcvm/alloc.go SetHostIPBase). Wiring it HERE — after
	// LoadConfig + role gate, before registerComputeNode —
	// guarantees the order: any Wake path that calls Acquire
	// runs after the setter returns. The default branch (empty
	// HostBridgeCIDR) falls through to api.DefaultHostBridgeCIDR
	// (10.100.0.0/16) so single-host dev keeps its previous
	// allocation.
	var parsedBridge netip.Prefix
	bridgeCIDR := strings.TrimSpace(cfg.ComputeNode.HostBridgeCIDR)
	if bridgeCIDR == "" {
		parsedBridge = api.DefaultHostBridgeCIDR()
	} else {
		var perr error
		parsedBridge, perr = netip.ParsePrefix(bridgeCIDR)
		if perr != nil {
			// LoadConfig already rejected malformed CIDRs via
			// validateHostBridgeCIDR. This branch exists only as a
			// safety net for the api-default fallback path — the
			// default is a constant known-good.
			return fmt.Errorf("vmmd: bridge CIDR %q unparseable (load-time validator missed it): %w", bridgeCIDR, perr)
		}
	}
	fcvm.SetHostIPBase(parsedBridge.Masked().Addr())
	// Mirror the bridge base into the per-netns default-route. The
	// slot allocator reserves the .1 (see pkg/fcvm/alloc.go), so the
	// next-hop for every per-VM netns is the .1 of the same /16 we
	// just seeded the allocator with. This is a one-shot boot-time
	// write — the EgressPolicyChanged pg_notify reload path
	// (cmd/vmmd/egress_watcher.go) does NOT touch the bridge IP; it
	// only re-renders the nftables ruleset from compile-time
	// defaults. The setter is invoked exactly once per process.
	netns.SetDefaultHostBridgeIP(parsedBridge.Masked().Addr().Next())
	serviceProxyCAPEM, caErr := loadServiceProxyCA(cfg.ServiceProxyCAPath)
	if caErr != nil {
		return caErr
	}
	dataAPIInspectionCAPEM, caErr := loadDataAPIInspectionCA(cfg.DataAPIInspectionCAPath)
	if caErr != nil {
		return caErr
	}
	// Keep the :443 admission rule coupled to trust delivery. Both remain
	// disabled unless the operator explicitly configures the private CA.
	netns.SetDefaultServiceProxyHTTPS(len(serviceProxyCAPEM) > 0)
	// ADR-576: seed before any netns is prepared, like the bridge IP above,
	// so every namespace this process creates carries the same admission.
	if cfg.ComputeNode.ServiceTCPEnabled {
		netns.SetDefaultServiceAddressCIDR(api.ServiceAddressCIDR())
	} else {
		netns.SetDefaultServiceAddressCIDR(netip.Prefix{})
	}
	// ADR-1027: the database route is seeded the same way.
	if cfg.ComputeNode.DatabaseRouteEnabled {
		netns.SetDefaultDatabaseRouteAddress(api.DatabaseRouteAddress())
	} else {
		netns.SetDefaultDatabaseRouteAddress(netip.Addr{})
	}
	// ADR-20261114100000 amendment 2026-11-23: public destinations that are
	// Gregale's own count as internal egress in every namespace from here on.
	if err := seedInternalEgressDestinations(ctx, cfg.ComputeNode, log); err != nil {
		return err
	}
	// Runtime policy rebuilds happen after every VM cache mutation. Seed the
	// mutable policy from this host's deployment-owned network values before
	// any wake can trigger a render; otherwise the package default (eth0)
	// replaces a valid provider-specific boot policy (for example ens4 on
	// GCP), cutting every guest off from DNS and the public internet.
	hostPolicy := runtimeHostPolicy(cfg.ComputeNode, parsedBridge, len(serviceProxyCAPEM) > 0)
	hostPolicy.PublicForwarding = cfg.NativeProcessRecovery
	netns.SwapActiveHostPolicy(hostPolicy)
	log.Info("vmmd: runtime host policy configured",
		"public_iface", hostPolicy.PublicIface,
		"masquerade_cidr", hostPolicy.MasqueradeCIDR,
		"service_tcp", hostPolicy.ServiceTCP != nil)
	listenTarget := cfg.ResolveListenTarget()
	// targetURL is the DIAL target schedd/gatewayd use to reach
	// this vmmd. Distinct from listenTarget (the bind address):
	// a bind like tcp://0.0.0.0:50051 listens on all interfaces,
	// but it is NOT a routable dial target — schedd/gatewayd
	// would dial 0.0.0.0:50051 and resolve to the local host,
	// not the second box. ResolveTargetURL prefers an explicit
	// [compute_node].target_url (the operator's routable FQDN),
	// then falls back to tcp://+overlay_ip+:50051, then to the
	// unix socket for single-box. See
	// docs/runbooks/multi-host-rollout.md §3.5 for the operator
	// warning. We also log a Warn at startup if the resolved
	// targetURL is a tcp:// form AND it matches the bind form
	// (the most common re-introduction of the conflation is
	// "set listen_addr to the FQDN" without a separate
	// target_url — works on dev but routes to wrong host on
	// a multi-box fleet).
	targetURL := cfg.ResolveTargetURL()
	if listenTarget == targetURL && strings.HasPrefix(targetURL, "tcp://") {
		log.Warn("vmmd: target_url equals listen_addr — schedd/gatewayd will dial the same string you bind to; set [compute_node].target_url to a routable FQDN for multi-box routing to land on this host",
			"target_url", targetURL, "listen_addr", listenTarget)
	}
	log.Info("config", "listen_addr", listenTarget, "target_url", targetURL, "socket", cfg.SocketPath, "kernel_key", cfg.KernelKey,
		"kernel_path_legacy", cfg.KernelPath,
		"metrics_addr", cfg.MetricsAddr)
	var privateNetworkTransport fcvm.PrivateNetworkTransportConfig
	if cfg.ComputeNode.PrivateNetworkTransportEnabled {
		transportIP := strings.TrimSpace(cfg.ComputeNode.OverlayIP)
		if transportIP == "" {
			detect := deps.detectOverlayIP
			if detect == nil {
				detect = func(ctx context.Context) (string, error) {
					return defaultDetectOverlayIP(ctx, cfg.ComputeNode)
				}
			}
			var detectErr error
			transportIP, detectErr = detect(ctx)
			if detectErr != nil {
				return fmt.Errorf("vmmd: private network transport overlay IP detection: %w", detectErr)
			}
		}
		localAddress, parseErr := netip.ParseAddr(strings.TrimSpace(transportIP))
		if parseErr != nil || !localAddress.Is4() {
			return fmt.Errorf("vmmd: private network transport overlay_ip %q must be an IPv4 address", transportIP)
		}
		// Reuse the validated address during self-registration so the control
		// plane persists exactly the endpoint used by the VXLAN underlay. This
		// also avoids running an injected/slow detector a second time.
		cfg.ComputeNode.OverlayIP = localAddress.String()
		transportInterface := strings.TrimSpace(cfg.ComputeNode.PrivateNetworkTransportInterface)
		if transportInterface == "" {
			transportInterface = strings.TrimSpace(cfg.ComputeNode.OverlayInterface)
		}
		peers := make([]netip.Addr, 0, len(cfg.ComputeNode.PrivateNetworkTransportPeers))
		for _, raw := range cfg.ComputeNode.PrivateNetworkTransportPeers {
			peer, parseErr := netip.ParseAddr(strings.TrimSpace(raw))
			if parseErr != nil || !peer.Is4() {
				return fmt.Errorf("vmmd: private network transport peer %q must be an IPv4 address", raw)
			}
			peers = append(peers, peer)
		}
		privateNetworkTransport = fcvm.PrivateNetworkTransportConfig{
			Enabled:          true,
			OverlayInterface: transportInterface,
			LocalAddress:     localAddress,
			PeerAddresses:    peers,
			MTU:              cfg.ComputeNode.PrivateNetworkTransportMTU,
		}
		log.Info("vmmd: private network transport enabled",
			"overlay_interface", transportInterface,
			"local_address", localAddress,
			"peer_count", len(peers))
	}

	// Slice-3 / ADR-053: the node signing key is loaded once at
	// startup and reused in two places — the per-node
	// compute_node_keys upsert (right after registerComputeNode)
	// and the capacity publisher wiring below. Declared at
	// function scope so both call sites see the same key bytes
	// without re-reading the file. nil means pre-slice-3 mode
	// (no node.key on disk); the publisher emits unsigned
	// reports and legacy schedd accepts them per ADR-016.
	var nodeKey *ecdsa.PrivateKey
	var nodeKeyID string

	// Fill in host-key defaults if a test passed a zero-value runDeps
	// without these. The other deps (configPath, detectFC, listen) are
	// not defaulted here — they're test seams where nil is meaningful
	// (e.g. TestRun_BadConfigPath passes configPath = a directory).
	if deps.loadHostKey == nil {
		deps.loadHostKey = secretbox.LoadHostKey
	}
	if deps.loadHostKeys == nil {
		deps.loadHostKeys = secretbox.LoadFleetAndHostKeys
	}
	if deps.genAndSaveKey == nil {
		deps.genAndSaveKey = secretbox.GenerateAndSaveHostKey
	}
	if deps.writeRecipient == nil {
		deps.writeRecipient = secretbox.WriteRecipientFile
	}

	// Snapshots are pinned to the running Firecracker version (ADR-005);
	// detect it so restore only loads compatible snapshots and everything
	// else cold boots.
	fcVersion, err := deps.detectFC(ctx)
	if err != nil {
		log.Warn("could not detect firecracker version; treating all snapshots as stale", "err", err)
	}
	// Issue #96 / ADR-025 axis 2 (PR #116): derive the canonical
	// StorageBackend key for the kernel artifact from the detected
	// FC version. Operators may pin a specific key via vmmd.toml
	// (cfg.KernelKey); when unset we fall back to the version-keyed
	// form storagekey.Kernel(fcVersion). The deprecated cfg.KernelPath
	// still flows into the log line so an operator can spot drift
	// between the two during the migration window.
	//
	// When fcVersion is empty (the FC-detect-failure warning path
	// pinned by TestRun_FCDetectFailureIsWarning), we leave cfg.KernelKey
	// empty and let the rest of startup proceed — every snapshot will
	// be marked stale and every wake will cold-boot, which is the
	// correct cold-boot-always-works behaviour (ADR-005).
	//
	// With kernel_digest set (ADR-20261112030000 amendment 1) the key is
	// content-addressed, kernel/<fc_version>-<digest>, so a release that
	// changes the kernel's bytes publishes a new object instead of
	// colliding with the old one. Snapshots captured on another kernel are
	// refused by the backing check (ADR-510) and cold-boot.
	if cfg.KernelKey == "" && fcVersion != "" {
		cfg.KernelKey = storagekey.Kernel(fcVersion)
		if cfg.KernelDigest != "" {
			cfg.KernelKey = storagekey.KernelForDigest(fcVersion, cfg.KernelDigest)
		}
	}

	// ADR-20261024225612: every guest boots with cfg.CPUTemplate, which
	// must be a template Firecracker documents as safe on this host's CPU.
	// The host signature is registered either way so schedd restores a
	// template-less snapshot only on identical hardware.
	if err := resolveCPUIdentity(cfg, deps.readHostCPU, log); err != nil {
		return err
	}

	// Host-key lifecycle (ADR-020 / spec §11 G2). Without this, the
	// Manager refuses to wake any app that PUT a secret (Manager.Wake
	// returns ErrNoHostKey). vmmd is the only writer to the on-disk
	// key — apid reads the public recipient to seal, builderd reads
	// it to seal build-time env, and the wake path inside vmmd unseals
	// with the private identity. The first-boot branch generates a
	// fresh X25519 identity; the restart branch loads the existing
	// one and re-emits the public recipient file (idempotent).
	hostID, keyPath, pubPath, err := loadOrGenerateHostIdentity(deps,
		envOr("FAAS_HOST_KEY_PATH", secretbox.DefaultHostKeyPath),
		envOr("FAAS_HOST_AGE_RECIPIENT_PATH", secretbox.DefaultHostAgeRecipientPath),
	)
	if err != nil {
		return err
	}

	// Issue #316 / ADR-057: load BOTH the current AND previous
	// host.age identities (during the 30-day rotation overlap
	// window) so the Manager can unseal envelopes sealed under
	// either key. The first-boot / restart single-identity path
	// above already wrote host.age.pub from the current identity,
	// so the apid-side sealing endpoint keeps working unchanged.
	// ADR 20261022111812, contract step: a contracted vmmd does not read the
	// fleet and host identities at all. host.age above stays, since the
	// node's other units and the join check still load it.
	var legacyIdentities []*agekey.Identity
	if !cfg.RuntimeSealDomainContracted {
		legacyIdentities, err = loadHostIdentities(deps, filepath.Dir(keyPath))
		if err != nil {
			return fmt.Errorf("vmmd: load host identities (%s): %w", filepath.Dir(keyPath), err)
		}
	}
	// ADR 20261022111812: runtime secrets sealed to the runtime seal domain
	// open with its identity; the fleet and host identities keep opening
	// the rest until the domain re-seal completes.
	runtimeIdentities, err := loadRuntimeSealDomain(filepath.Dir(keyPath))
	if err != nil {
		return fmt.Errorf("vmmd: load runtime seal domain: %w", err)
	}
	// ADR-20261026091500: builder VMs pull private base images with the
	// built app's registry credentials, which the build domain opens.
	buildIdentities, err := loadBuildSealDomain(filepath.Dir(keyPath))
	if err != nil {
		return fmt.Errorf("vmmd: load build seal domain: %w", err)
	}
	// ADR-20261110210000 slice 3g-3: a node whose build identity is
	// retired pulls builder registries through secretd and holds none.
	if cfg.BuildSealDomainRetired {
		if err := checkBuildRetired(filepath.Dir(keyPath), cfg.RuntimeSealDomainContracted,
			os.Getenv("FAAS_VMMD_BUILD_REGISTRY_MIRROR")); err != nil {
			return err
		}
		log.Info("vmmd: build identity retired; builder registry passwords open on the control plane only")
	}
	hostIdentities, registryIdentities, err := unsealIdentities(runtimeIdentities, buildIdentities, legacyIdentities,
		cfg.RuntimeSealDomainContracted, cfg.RuntimeSealDomainRetired, cfg.BuildSealDomainRetired)
	if err != nil {
		return err
	}
	// ADR-20261110210000 slice 3e: a retired node holds no runtime
	// identity and seals capture keys to the runtime recipient.
	var captureRecipient *agekey.Recipient
	// A retired domain is not reported at all, so
	// FaasSealDomainIdentityMissing does not read the node as one that lost
	// its identity.
	loadedDomains := map[sealdomain.Domain]bool{}
	if !cfg.BuildSealDomainRetired {
		loadedDomains[sealdomain.Build] = len(buildIdentities) > 0
	}
	if cfg.RuntimeSealDomainRetired {
		captureRecipient, err = runtimeRetiredRecipient(filepath.Dir(keyPath), cfg.RuntimeSealDomainContracted,
			os.Getenv("FAAS_RUNTIME_SECRET_OPENER"))
		if err != nil {
			return err
		}
		log.Info("vmmd: runtime identity retired; runtime secrets open on the control plane only")
	} else {
		// A retired node reports no runtime domain at all, so
		// FaasSealDomainIdentityMissing does not read it as a node that
		// lost its identity.
		loadedDomains[sealdomain.Runtime] = len(runtimeIdentities) > 0
	}
	sealdomain.RegisterLoadedDomains(ops.Registry(), loadedDomains)
	sealdomain.RegisterLegacyIdentities(ops.Registry(), len(legacyIdentities))
	log.Info("vmmd: unseal identities loaded", "runtime_domain", len(runtimeIdentities) > 0, "identities", len(hostIdentities),
		"contracted", cfg.RuntimeSealDomainContracted, "legacy_identities", len(legacyIdentities))

	// Issue #98 / ADR-028: vmmd self-registers in compute_nodes
	// before the gRPC listener binds. Fail-closed: if the upsert
	// fails (Postgres down, schema drift), vmmd exits rather than
	// serving traffic with no identity. The legacy default-local
	// path skips self-registration. A configured DB URL also enables
	// durable app admission on that node (ADR-468).
	var nodeID string
	var pool *pgxpool.Pool
	var store state.Store
	dbURL := cfg.DBURL
	if dbURL == "" {
		dbURL = envOr("FAAS_VMMD_DBURL", "")
	}
	if cfg.ComputeNode.NodeName != "" && dbURL == "" {
		return errors.New("vmmd: [compute_node].name set but [db_url] (or FAAS_VMMD_DBURL) is empty")
	}
	if dbURL != "" {
		// Issue #938 / PR-A Blocker 2: the original code was
		// `pool, err := deps.openDB(ctx, dbURL)` — Go 1.22's shadowing
		// rules treated `err` as already declared (from the outer
		// runWithDeps scope) and redeclared `pool` in this inner
		// scope, leaving the outer `pool` at line 554 nil. The node-
		// verifier wiring at line ~882 then constructed a
		// PGNodeLoader(nil) and tripped the "pgNodeLoader has nil
		// pool" guard at the first Refresh. Assign to the outer
		// `pool` (and `err`) by using `=` instead of `:=` so the
		// verifier sees the live pool.
		var err error
		pool, err = deps.openDB(ctx, dbURL)
		if err != nil {
			return fmt.Errorf("vmmd: open db for admission and self-registration: %w", err)
		}
		defer pool.Close()
		store = deps.openStore(pool)
	}
	if cfg.ComputeNode.NodeName != "" {
		cn, err := registerComputeNode(ctx, store, cfg.ComputeNode, targetURL,
			func(ctx context.Context) (string, error) {
				return defaultDetectOverlayIP(ctx, cfg.ComputeNode)
			}, log, deps.scheddTarget)
		if err != nil {
			return err
		}
		nodeID = cn.ID
		// Slice-3 / ADR-053: register the public half of the
		// node signing key against the just-inserted
		// compute_nodes.id. The signing key itself is loaded
		// further down at the capacity publisher wiring, so
		// call site reads it once into a local var first.
		// Doing the upsert here — inside the same scope as
		// registerComputeNode — keeps both writes sharing the
		// same pool, which the defer pool.Close() then cleans
		// up. Fail-closed: an upsert failure is a fatal startup
		// error so the daemon can't serve signed reports
		// against a registry that won't accept them.
		//
		// Pre-slice-3 / empty NodeName paths are handled by
		// registerComputeNodeKey's nil/empty guards — see the
		// comment on the function for why this is the right
		// posture (legacy schedd accepts unsigned reports per
		// ADR-016, so a missing key row is not a wire-level
		// regression).
		keyLoadedNode, keyLoadedID, keyErr := loadNodeSigningKey(cfg.NodeKeyPath)
		if keyErr != nil {
			return fmt.Errorf("vmmd: load node signing key: %w", keyErr)
		}
		nodeKey, nodeKeyID = keyLoadedNode, keyLoadedID
		if err := registerComputeNodeKey(ctx, store, nodeID, nodeKey, nodeKeyID, log); err != nil {
			return err
		}
		recordServiceAddressReadiness(ctx, store, nodeID, cfg.ComputeNode.ServiceTCPEnabled, log)
	}
	identityNodeID, err := physicalNodeID(ctx, store, nodeID)
	if err != nil {
		return err
	}

	cbm := fcvm.NewColdBootMetrics()
	// PR #470-FU-B (issue #470): the framework-ready receiver
	// needs the vmmd_guest_framework_warmup_seconds histogram
	// wired so the MarkInstanceFrameworkReady receipt can
	// observe per-runner warmup durations. nil-safe on the
	// Manager side, so a producer binary that doesn't wire
	// metrics still runs.
	frm := fcvm.NewFrameworkReadyMetrics()
	dsm := fcvm.NewDiskMetrics()
	// ADR-098 C11: wake-phase histogram (vmmd_wake_phase_duration_seconds).
	// Mirrors frm / cbm — dedicated per-vmmd registry, mounted
	// alongside on the cmd-side mux below.
	wpm := fcvm.NewWakePhaseMetrics()
	// #96 / ADR-025 axis 2: vmmd publishes the mem blob via the configured
	// StorageBackend after a successful Snapshot, and resolves it back
	// from the key on Restore. The env-driven fork (FAAS_STORAGE_BACKEND)
	// routes the same call sites through a remote OCI distribution-spec
	// backend when the operator sets one up.
	storageBackend, err := storage.BackendFromEnvContext(ctx)
	if err != nil {
		return fmt.Errorf("vmmd: %w", err)
	}
	storageKind := envOr("FAAS_STORAGE_BACKEND", "local")
	switch storageKind {
	case "oci":
		log.Info("vmmd: storage backend = oci", "registry", envOr("FAAS_OCI_REGISTRY", ""))
	case "gcs":
		log.Info("vmmd: storage backend = gcs", "bucket", envOr("FAAS_GCS_BUCKET", ""),
			"fallback", envOr("FAAS_STORAGE_FALLBACK_BACKEND", ""))
	case "s3":
		log.Info("vmmd: storage backend = s3", "bucket", envOr("FAAS_S3_BUCKET", ""),
			"endpoint", envOr("FAAS_S3_ENDPOINT", ""),
			"fallback", envOr("FAAS_STORAGE_FALLBACK_BACKEND", ""))
	default:
		log.Info("vmmd: storage backend = local", "fc_root", envOr("FAAS_STORAGE_ROOT", "/srv/fc"))
	}
	// ADR-20261115180000: in defer mode the shared store's deletes become
	// requests the control plane's object GC decides.
	var deleteRequests state.StorageObjectDeletionRequester
	if r, ok := store.(state.StorageObjectDeletionRequester); ok && store != nil {
		deleteRequests = r
	}
	if deferred, err := objectgc.DeferFromEnv(os.Getenv, storageBackend, deleteRequests, "vmmd"); err != nil {
		return fmt.Errorf("vmmd: %w", err)
	} else if deferred {
		log.Info("vmmd: shared-store deletes deferred to the control plane")
	}
	// ADR-20261117190000: with FAAS_STORAGE_ACCESS=secretd the node holds no
	// store credential; each object is reached through a secretd grant.
	if _, closeGrants, err := secretdgrant.FromEnv(ctx, os.Getenv, storageBackend, "vmmd", log); err != nil {
		return err
	} else {
		defer closeGrants()
	}
	// issue #517 / PR-C / ADR-064 — Ops constructed ABOVE the
	// Manager wiring so the wake-timeline fan-out (vmmd's canonical
	// emit site for wake.readiness_200) can capture them at
	// JailerVMM construction. Hoisted from the listener block
	// below; same single-registry pattern as every other daemon.
	wire.BootStamps(ctx, "vmmd", ops)
	wire.RegisterDefaultOps(ops)
	// ADR-190 follow-up: export this pool's live statistics so the
	// DaemonMaxConnections cap above is measurable rather than arithmetic.
	wire.RegisterPoolMetrics(ops, pool)
	// ADR-054 acceptance: wire the LocalCacheBackend observer so
	// stale-fallback serves on the cold-boot Restore path emit
	// `vmmd_storage_cache_stale_fallback_total`. vmmd is the
	// primary emitter on the cold-boot path; imaged emits only on
	// the build/GC paths. Uses storage.AsCacheBackend so the
	// observer attaches even when the BackendFromEnv shape changes
	// (a future metrics wrapper, router-encloses-cache, etc.). Nil
	// result is expected on single-box local deploys — the cache is
	// opt-in there.
	if cacheBE := storage.AsCacheBackend(storageBackend); cacheBE != nil {
		cacheBE.SetObserver(storage.LogCacheObserver{
			Logger: log,
			Next: storage.FuncCacheObserver(func() {
				ops.StorageCacheStaleFallback().Inc()
			}),
		})
		// ADR-20261122132055 memory delta amendment: capture upload bytes
		// and delta rebuild times.
		cacheBE.SetDeltaObserver(fcvm.NewCaptureDeltaMetrics(ops.Registry()))
	}
	// Issue #1054: vmmd is the node-local worker host in the current
	// compute-only topology. Unlike schedd, vmmd is installed on every
	// compute box, already owns that box's StorageBackend/cache, and has
	// the self-registered node ID in hand. The local backend is intentionally
	// excluded: two hosts can both have /srv/fc while sharing no bytes, so
	// marking local-only reads as replicas would create false-ready rows.
	if nodeID != "" && storage.IsRemoteBackendKind(os.Getenv("FAAS_STORAGE_BACKEND")) {
		if storage.AsCacheBackend(storageBackend) == nil {
			return errors.New("vmmd: OCI snapshot fan-out requires the local read-through cache")
		}
		replicaStore, ok := store.(state.SnapshotReplicaLeaseStore)
		if !ok {
			return errors.New("vmmd: OCI snapshot fan-out requires a lease-aware snapshot replica store")
		}
		fanoutRegion := ""
		if node, regionErr := store.ComputeNodeByID(ctx, nodeID); regionErr != nil {
			log.Warn("vmmd: snapshot fan-out region lookup failed", "node_id", nodeID, "err", regionErr)
		} else if node.Region != nil {
			fanoutRegion = strings.TrimSpace(*node.Region)
		}
		fanoutMetrics, metricErr := snapshothipd.NewPrometheusMetrics(ops.Registry(), fanoutRegion)
		if metricErr != nil {
			return fmt.Errorf("vmmd: register snapshot fan-out metrics: %w", metricErr)
		}
		fanout := snapshothipd.New(replicaStore, storageBackend, nodeID, log).
			WithMetrics(fanoutMetrics).
			// ADR-956 and its 2026-10-31 amendment (sharing between memory
			// files): both on unless an operator switches them off.
			WithMemoryPeerSharing(os.Getenv("FAAS_SNAPSHOT_MEMORY_PEER_SHARING") != "off").
			WithMemorySharing(os.Getenv("FAAS_SNAPSHOT_MEMORY_SHARING") != "off")
		// ADR-20261114182830: remove cached captures and runtime release
		// bases nothing references, and order eviction by what is live.
		// FAAS_NODE_CACHE_SWEEP=off leaves the cache to oldest-first eviction.
		if os.Getenv("FAAS_NODE_CACHE_SWEEP") != "off" {
			if reader, ok := store.(state.NodeCacheRetentionReader); ok {
				fanout.WithCacheRetention(reader)
			} else {
				log.Warn("vmmd: node cache sweep disabled: the store cannot list what rows reference")
			}
		}
		if raw := os.Getenv("FAAS_SNAPSHOT_FANOUT_INTERVAL"); raw != "" {
			interval, parseErr := time.ParseDuration(raw)
			if parseErr != nil || interval <= 0 {
				return fmt.Errorf("FAAS_SNAPSHOT_FANOUT_INTERVAL=%q: must be a positive duration", raw)
			}
			fanout.WithInterval(interval)
		}
		// FAAS_SNAPSHOT_FANOUT_LISTEN=off keeps the fixed interval, the
		// behaviour before snapshot_fanout existed.
		if pool != nil && os.Getenv("FAAS_SNAPSHOT_FANOUT_LISTEN") != "off" {
			wake, listenErr := snapshotFanoutWake(ctx, pool, log)
			if listenErr != nil {
				log.Warn("vmmd: snapshot fan-out LISTEN failed; keeping the fixed interval", "err", listenErr)
			} else {
				fanout.WithWake(wake)
			}
		}
		go func() {
			if runErr := fanout.Run(ctx); runErr != nil && ctx.Err() == nil {
				log.Error("vmmd: snapshot fan-out stopped", "err", runErr)
			}
		}()
		log.Info("vmmd: snapshot fan-out enabled", "node_id", nodeID, "interval", fanout.Interval())
		// ADR-20261114182830 amendment: vmmd alone evicts the shared node
		// cache, by the tiers its fan-out sets; schedd, imaged and builderd
		// then leave snapshot captures and app layers to it.
		if release, ownErr := storage.ClaimCacheEvictionOwnership(storageBackend); ownErr != nil {
			log.Warn("vmmd: node cache eviction not claimed; other daemons keep evicting oldest-first", "err", ownErr)
		} else {
			defer release()
		}
	}
	// Issue #667 / ADR-078: single storeStamper adapter satisfies
	// BOTH the FrameworkReadyStamper interface (PR #470-FU-B) and
	// the TailTerminalStamper interface (PR 3 of this issue) — the
	// two receipt paths share one SQL-persistence seam so the
	// framework_ready DGRAM and the type=0x04 tail_event DGRAM
	// route to the same adapter, the same store, the same error
	// policy. stamperFromStore returns *storeStamper precisely so
	// the With*Stamper chain shares one receiver rather than
	// allocating two equivalent adapters.
	tailStamper := stamperFromStore(store, log)
	archiveSink, stopArchive := startVMMDLogArchive(ctx, log, ops)
	if stopArchive != nil {
		defer stopArchive()
	}
	// ADR-907: Firecracker before 1.14 rejects the balloon field, so an
	// older or undetected binary boots without it.
	freePageReporting := !cfg.DisableFreePageReporting && fcvm.FreePageReportingSupported(fcVersion)
	// ADR-20261109120000: advance a restored guest's monotonic clock by the
	// parked time. Firecracker 1.16+ only, and only where KVM records the
	// realtime clock flag in captures (a tsc host clocksource).
	restoreClockRealtime := !cfg.DisableRestoreClockRealtime && fcvm.ClockRealtimeSupported(fcVersion) && fcvm.HostClocksourceTSC()
	// ADR-908: pmem needs Firecracker 1.16+, a host with at least 40 physical
	// address bits, and no native recovery, whose image journal has no pmem
	// slot yet.
	pmemBaseDir, pmemOffReason := resolvePmemBaseDir(cfg.PmemBaseDir, fcVersion, cfg.NativeProcessRecovery, deps.readPhysBits, log)
	if pmemOffReason != "" {
		log.Warn("vmmd: pmem base disabled; app bases boot from virtio-blk", "reason", pmemOffReason)
	}
	protocolMetrics := mcpprotocol.New(ops.Registry())
	protocolCoverage := mcpprotocol.NewCoverage(ops.Registry())
	jailer := fcvm.NewJailerVMM(fcvm.JailChrootBase, 30*time.Second).
		WithRuntimeSourceRoot(vmmdRuntimeSourceRoot(storageBackend)).
		WithServiceProxyCA(serviceProxyCAPEM).
		WithDataAPIInspectionCA(dataAPIInspectionCAPEM).
		WithLogCommitCallback(func(appID string, line logbuf.Line) { protocolMetrics.Observe(appID, line.Line, line.WrittenAt) }).
		WithInstanceLogObserver(protocolCoverage.Start).
		WithInstancePauseObserver(protocolCoverage.Pause).
		// Same registry the Manager gets below, so per-artifact
		// materialization lands next to the wake phases in one scrape.
		WithWakePhaseMetrics(wpm).
		WithStorage(storageBackend).
		WithRestoreConcurrency(cfg.RestoreConcurrency).
		WithRestorePrefetch(!cfg.DisableRestorePrefetch).
		WithFreePageReporting(freePageReporting).
		// The squeeze inflates the free-page-reporting balloon.
		WithSandboxBalloonSqueeze(cfg.SandboxFreezeReclaim && freePageReporting).
		WithSandboxCoreScheduling(cfg.SandboxCoreScheduling).
		WithSandboxMCPRelay(strings.TrimSpace(os.Getenv("FAAS_SANDBOX_MCP")) == "1").
		WithRestoreClockRealtime(restoreClockRealtime).
		WithSandboxDiffSnapshots(cfg.SandboxDiffSnapshots, fcVersion).
		WithSandboxCaptureDeltas(cfg.SandboxCaptureDeltas).
		WithCPUTemplate(cfg.CPUTemplate).
		WithPmemBase(pmemBaseDir).
		WithRestoreReseedThread(cfg.RestoreReseedThread).
		// Issue #309 / tier-2 DX: install the per-VMM
		// slow-subscriber callback that every ring
		// registerRing creates will fire on a full
		// subscriber channel. The closure adapts to
		// the vmmd-wide wire.OpsMetrics so the
		// apid_logs_dropped_total{reason="slow_subscriber"}
		// counter the §12 dashboard queries surfaces
		// a real rate under load. The wire registry is
		// per-daemon, so this closure runs in vmmd's
		// /metrics scrape — the schedd's filter_* path
		// lives on the schedd registry (different
		// daemon), so the closed-set guard in
		// IncLogDropped is what keeps the label space
		// consistent across both scrape targets.
		WithSlowSubscriberCallback(func() {
			ops.IncLogDropped("slow_subscriber")
		})
	log.Info("vmmd: snapshot restore concurrency configured", "limit", cfg.RestoreConcurrency,
		"working_set_prefetch", !cfg.DisableRestorePrefetch, "free_page_reporting", freePageReporting, "restore_clock_realtime", restoreClockRealtime, "pmem_base_dir", pmemBaseDir,
		"cpu_template", cfg.CPUTemplate)
	if deps.prepareJailHelper != nil {
		if err := deps.prepareJailHelper(jailer); err != nil {
			return fmt.Errorf("vmmd: prepare jail helper: %w", err)
		}
	}
	if archiveSink != nil {
		jailer.WithLogEvictionCallback(archiveSink.Enqueue)
		jailer.WithLogRetireCallback(archiveSink.Retire)
	}
	// ADR-746: count error and warn guest log lines per app for log alerts.
	jailer.WithLogCommitCallback(newAppLogLineCounter(ops.Registry()).Observe)
	// ADR-20261018083536 slice B: project warn and error lines into the
	// customer log ledger, before any ring is registered.
	closeRuntimeLogEvents, err := startRuntimeLogEvents(ctx, log, os.Getenv, ops.Registry(), jailer)
	if err != nil {
		return fmt.Errorf("vmmd: %w", err)
	}
	defer closeRuntimeLogEvents()
	// Activity tracker (PR-B, issue #462): per-instance in-flight
	// ForwardHTTP request counter. It is shared by the gRPC server's
	// stats surface and the liveness loop so load-correlated probe misses
	// can receive the bounded infrastructure grace (issue #1267).
	activityTracker := activity.NewWithDefaults()
	if cfg.NativeImageStagingRoot != "" {
		jailer.WithNativeImageStagingRoot(cfg.NativeImageStagingRoot)
	}
	if cfg.NativeSnapshotPublicationRoot != "" {
		jailer.WithNativeSnapshotPublicationRoot(cfg.NativeSnapshotPublicationRoot)
	}
	if cfg.NativeProcessRecovery {
		jailer.WithNativeProcessRecovery()
	}
	if cfg.NativeLaunchOwnerRecords {
		jailer.WithNativeLaunchOwners()
	}
	if cfg.NativeRuntimeSnapshotRoot != "" {
		if err := jailer.UseNativeRuntimeSnapshotRoot(cfg.NativeRuntimeSnapshotRoot); err != nil {
			return err
		}
	}
	if cfg.NativeRuntimeCapture {
		jailer.WithNativeRuntimeCapture()
	}
	if cfg.NativeQualificationCapture {
		// ADR 20261023093000: LoadConfig already required native recovery
		// and both private roots.
		jailer.WithEnvironmentQualificationCapture()
	}
	// Adoption ADR §2: only guests whose console is a file survive a vmmd
	// restart in an adoptable state (V-A3). Records imply file consoles.
	if cfg.AdoptionRecord && !cfg.NativeProcessRecovery {
		jailer.WithFileConsole()
	}
	mgr := fcvm.NewManager(
		wire.ExecRunner{},
		jailer,
		fcvm.Paths{Kernel: cfg.KernelKey},
		fcVersion,
		log,
		cbm,
	).WithFrameworkReady(frm).
		WithRuntimeAdmissionNodeID(identityNodeID).
		WithCaptureRunner(wire.ExecRunner{}).
		WithPrivateNetworkTransport(privateNetworkTransport).
		WithDiskMetrics(dsm).
		SetWakePhaseMetrics(wpm).
		// Configure the owner RPC after loading scheduler TLS, before serving.
		WithFrameworkReadyStamper(&frameworkReadyReporter{}).
		// Issue #667 / ADR-078: same adapter also implements
		// the TailTerminalStamper interface so the type=0x04
		// tail_event DGRAM receipt path mirrors the
		// in-memory TailCount decrement to the SQL column.
		WithTailTerminalStamper(tailStamper)
	// Process lifecycle + liveness monitoring are daemon-scoped.
	// Wake RPC contexts are canceled when the request returns and
	// must not own either background activity.
	mgr.WithLifecycleContext(ctx)
	mgr.WithFlatTenantCgroups(cfg.FlatTenantCgroups)
	sandboxVolumes := fcvm.NewSandboxVolumes(fcvm.DefaultSandboxVolumeRoot)
	startVolumeReads(mgr, sandboxVolumes, cfg.VolumeReadCacheGB, ops.Registry(), log)
	// ADR-20261205174347 amendment 2: sessions yield CPU to apps.
	mgr.WithSandboxCPUSlice(cfg.SandboxCPUSlice)
	mgr.WithPrivateNetworkMembers(privateNetworkMemberSource(store, identityNodeID), privateNetworkMemberRelease(store, identityNodeID))
	mgr.WithPrivateNetworkTransportIdentitySource(func(ctx context.Context, account, network, region string) (uint32, error) {
		source, ok := store.(state.PrivateNetworkTransportStore)
		if !ok {
			return 0, fmt.Errorf("private transport identity store unavailable")
		}
		return source.EnsurePrivateNetworkTransportVNI(ctx, account, network, region)
	})
	// Require a local operator grant even before the asynchronous bundle loader runs.
	mgr.SetStaticEgressIPAliases(nil) //nolint:contextcheck // The context-free bundle API bounds discovery and retirement of stale kernel aliases.
	httpAdmissionEnabled, err := api.HTTPAdmissionEnabled(os.Getenv("FAAS_HTTP_ADMISSION"))
	if err != nil {
		return err
	}
	mgr.WithHTTPAdmission(httpAdmissionEnabled)
	if !httpAdmissionEnabled {
		// ADR-570 kill switch: an operator lifted the per-VM HTTP cap on this node.
		slog.Warn("vmmd: FAAS_HTTP_ADMISSION=off; per-VM HTTP admission cap is not enforced on this node")
	}
	egressCircuitEnabled, err := api.EgressCircuitBreakerEnabled(os.Getenv("FAAS_EGRESS_CIRCUIT_BREAKER"))
	if err != nil {
		return err
	}
	mgr.WithEgressCircuitBreaker(egressCircuitEnabled)
	// ADR-20261109130000: reset an app guest's TCP connections before
	// destroying it, so its databases free the sessions at once.
	mgr.WithReleaseConnectionsOnDestroy(!cfg.DisableReleaseConnectionsOnDestroy)
	if egressCircuitEnabled {
		if store == nil {
			return fmt.Errorf("vmmd: FAAS_EGRESS_CIRCUIT_BREAKER requires a compute-node database configuration for durable policy")
		}
		mgr.WithEgressCircuitSource(store.GetAppEgressCircuits)
	}
	if store != nil {
		mgr.WithStaticEgressPolicySource(func(policyCtx context.Context, accountID, appID string) (*netip.Addr, error) {
			return staticEgressIntent(policyCtx, store, accountID, appID)
		})

		if rehearsalContainmentEnabled(os.Getenv) {
			policies, ok := store.(state.ScenarioNetworkPolicyStore)
			if !ok {
				return errors.New("vmmd: rehearsal network policy storage is unavailable")
			}
			mgr.WithRehearsalNetworkPolicies(policies)
		}
		// Contained environment branches (ADR-20261031193635): every app
		// wake reads its deployment's branch egress, so a contained branch
		// never boots with live egress on this node.
		branches, ok := store.(state.EnvironmentBranchEgressStore)
		if !ok {
			return errors.New("vmmd: environment branch egress storage is unavailable")
		}
		mgr.WithEnvironmentBranchEgress(branches)
		// Revoke unconditionally: identities left by an earlier enabled
		// incarnation must not survive a restart with containment disabled.
		if fencer, ok := store.(interface {
			RevokeScenarioCommandNetworksForNode(context.Context, string) error
		}); ok {
			if err := fencer.RevokeScenarioCommandNetworksForNode(ctx, nodeID); err != nil {
				return fmt.Errorf("vmmd: revoke prior command network identities: %w", err)
			}
		}
	}
	// Native recovery owns the physical inventory, but must also exclude a
	// concurrent legacy daemon and refuse any outstanding legacy leases. Hold
	// the legacy journal lock for this daemon's entire lifetime before native
	// recovery starts. Its records never become native cleanup authority.
	var resourceJournal *fcvm.ResourceJournal
	// adoptionReport is what this start adopted, served by AdoptionReport.
	var adoptionReport *vmmdgrpc.AdoptionReport
	if cfg.NativeProcessRecovery {
		resourceJournal, err = fcvm.OpenResourceJournalConfig(cfg.resourceJournal())
		if err != nil {
			return fmt.Errorf("vmmd: lock legacy resources before native recovery: %w", err)
		}
		defer func() { _ = resourceJournal.Close() }()
		if err := resourceJournal.RequireEmptyForNativeRecovery(); err != nil {
			return fmt.Errorf("vmmd: native recovery mode transition: %w", err)
		}
	}
	recoverNative := func(ctx context.Context, manager *fcvm.Manager) error { return manager.RecoverNativeProcesses(ctx) }
	if cfg.NativeProcessRecovery && deps.recoverNativeProcesses != nil {
		recoverNative = deps.recoverNativeProcesses
	}
	// Ownership must be restored before prepared-network reaping, allocation
	// or RPC admission. Disabled mode also refuses any existing journal rather
	// than silently handing its resources to the legacy allocator/reapers.
	if err := recoverNative(ctx, mgr); err != nil {
		return fmt.Errorf("vmmd: recover native ownership: %w", err)
	}
	// ADR-435: publish the same startup incarnation exposed by the native
	// capability before accepting grants. Only this node's own registration is
	// read/written here; inherited customer intent remains owned by apid/schedd.
	if store != nil {
		identity, err := mgr.RuntimeAdmissionIdentity()
		if err != nil {
			return fmt.Errorf("vmmd: native process identity: %w", err)
		}
		if err := registerRuntimeAdmissionIdentity(ctx, store, identity); err != nil {
			return err
		}
	}
	if cfg.NativeSnapshotPublicationRoot != "" {
		go runNativeArtifactRetirementRecovery(ctx, mgr, nativeArtifactRetirementRecoveryInterval, log)
		log.Info("vmmd: recurring native artifact retirement recovery enabled",
			"interval", nativeArtifactRetirementRecoveryInterval.String())
	}
	// ADR-471: install durable failure delivery before accepting Wake RPCs.
	failureNodeID := identityNodeID
	// The native qualification journal and RPC envelope must agree on the
	// physical node that owns an attempt. A named node uses its registered
	// identity; the single-box path uses the already-resolved default-local
	// row without turning on unrelated multi-node lifecycle loops.
	qualificationNodeID := ""
	if cfg.NativeProcessRecovery {
		qualificationNodeID = failureNodeID
		mgr.WithNativeQualificationNodeID(qualificationNodeID)
	}
	repairRunner, repairConfigured, repairErr := datarepair.RunnerFromEnv(os.Getenv)
	if repairErr != nil || repairConfigured && (!cfg.NativeProcessRecovery || qualificationNodeID == "") {
		return fmt.Errorf("vmmd: data repair runner requires complete artifact metadata and native process recovery")
	}
	if cfg.NativeProcessRecovery {
		mgr.WithDataRepairRehearsals(qualificationNodeID, repairRunner)
	}
	// The schedd client mTLS material is loaded further down, after the
	// node verifier exists; delivery reads it through this reference.
	var failureReportTLS atomic.Pointer[tls.Config]
	failureReports, err := wireFailureReports(failureNodeID, mgr, cfg, deps, failureReportTLS.Load, log)
	if err != nil {
		return err
	}
	if failureReports != nil {
		defer func() { _ = failureReports.Close() }()
	}
	mgr.WithAppAdmissionGuard(managedPostgresAdmissionGuard(store))
	if err := wireFinancialCompute(ctx, mgr, store, cfg.NativeProcessRecovery); err != nil {
		return err
	}
	mgr.WithManagedPostgresDrainNodeID(nodeID)
	if !cfg.NativeProcessRecovery {
		// ADR-20261222135238: no journal, so the host itself is the evidence.
		mgr.WithObservedManagedPostgresDrain()
	}
	// ADR-20261213134629 §6: IPv6 egress for VMs leaving from the node, when
	// the uplink holds a global IPv6 address and the IPv6 default route.
	// Decided before adoption, which takes IPv6 from survivors when it is off.
	if cfg.ComputeNode.TenantIPv6 {
		uplink, err := fcvm.TenantIPv6Uplink(ctx)
		if err == nil && uplink != hostPolicy.PublicIface {
			// The host masquerades the tenant prefix and forwards br-tenants
			// only out the public interface; IPv6 routed elsewhere is dropped.
			err = fmt.Errorf("IPv6 default route is on %s, not the public interface %s", uplink, hostPolicy.PublicIface)
		}
		if err == nil {
			err = mgr.PrepareTenantIPv6Bridge(ctx, parsedBridge.Masked().Addr().Next())
		}
		if err != nil {
			log.Warn("vmmd: tenant IPv6 stays off", "event", "tenant_ipv6_unavailable", "err", err)
		} else {
			log.Info("vmmd: tenant VMs get IPv6 egress (FAAS_TENANT_IPV6=1)", "uplink", uplink)
			mgr.WithTenantIPv6(true)
		}
	}
	// ADR-20261117185346 §3: sandbox sessions with egress leave through the
	// agent tunnel. The switch with an incomplete tunnel refuses to start
	// rather than leave sessions on the tenant path. Set before adoption, which
	// gives an adopted session back its tunnel address (ADR-20261122132055
	// amendment "adoption across a vmmd restart"), and after tenant IPv6 is
	// decided.
	if strings.TrimSpace(os.Getenv("FAAS_AGENT_EGRESS_GATEWAY")) == "1" {
		node := cfg.ComputeNode
		cfg, err := agentEgressConfigFromEnv(os.Getenv)
		if err != nil {
			return err
		}
		if cfg.IPv6 && !mgr.TenantIPv6() {
			log.Warn("vmmd: FAAS_AGENT_EGRESS_IPV6=1 without tenant IPv6 on this node; sessions through the agent gateway stay IPv4",
				"event", "agent_egress_ipv6_unavailable")
			cfg.IPv6 = false
		}
		dedicated, err := agentDedicatedEgressFromEnv(os.Getenv, node.PublicIface, node.AgentGatewayUplinkIface,
			node.AgentGatewayUplinkCIDR)
		if err != nil {
			return err
		}
		cfg.Dedicated = dedicated
		withAgentEdge(&cfg, hostPolicy.AgentEdgeAddrs())
		if !slices.ContainsFunc(hostPolicy.PublicEntryAddrs, netip.Addr.Is4) {
			log.Warn("vmmd: no IPv4 public entry address; sandboxes cannot reach apps served by this node's own edge (ADR-20261230090000)",
				"event", "agent_edge_unreachable")
		}
		if err := mgr.SetAgentEgress(cfg); err != nil {
			return fmt.Errorf("vmmd: %w", err)
		}
		// Sessions with a dedicated address are never adopted
		// (ADR-20261220090000 §5), so whatever a previous vmmd installed
		// for them is stale.
		if err := mgr.CleanupAgentDedicatedEgress(ctx); err != nil {
			log.Warn("vmmd: could not clear dedicated egress addresses a previous vmmd left", "err", err)
		}
		if err := mgr.SyncAgentEdgeSources(ctx); err != nil {
			log.Warn("vmmd: sandboxes share one address at this node's edge until the next renewal", "err", err)
		}
		log.Info("vmmd: sandbox sessions leave through the agent egress gateway", "iface", cfg.Iface, "slice", cfg.Slice.String(),
			"proxy", cfg.Proxy != nil, "ipv6", cfg.IPv6)
		go mgr.RunAgentEgressRenewal(ctx)
	}
	// ADR-472: preserve restart-survivor identities before a prepared pool
	// or any Wake RPC can consume the new allocator's initially free slots.
	if !cfg.NativeProcessRecovery {
		recoverResources := deps.recoverResources
		if recoverResources == nil {
			recoverResources = recoverRestartResources
		}
		resourceJournal, err = recoverResources(ctx, mgr, jailer.JailRoot(), cfg.resourceJournal(), log)
		if err != nil {
			if errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			return err
		}
		if resourceJournal != nil {
			defer func() { _ = resourceJournal.Close() }()
			claimEpoch := func(ctx context.Context) (ownershipClaim, error) {
				epochStore, ok := store.(vmmdEpochStore)
				if store == nil || !ok {
					return ownershipClaim{}, errors.New("vmmd: adoption needs the database for the ownership epoch")
				}
				node := nodeID
				if node == "" {
					local, err := store.ComputeNodeByName(ctx, state.DefaultLocalNodeName)
					if err != nil {
						return ownershipClaim{}, fmt.Errorf("vmmd: resolve the local node for the ownership epoch: %w", err)
					}
					node = local.ID
				}
				boot, err := kernelBootID()
				if err != nil {
					return ownershipClaim{}, err
				}
				return claimOwnershipEpoch(ctx, resourceJournal, epochStore, node, mgr.RestartIncarnation(), boot)
			}
			if cfg.AdoptRunningVMs {
				jailer.WithListenerStore(fdStore)
				mgr.WithAdoptAdmittedRuntimes(cfg.AdoptAdmittedRuntimes).WithSandboxAdoption(cfg.AdoptSandboxSessions)
			}
			mgr.WithAdoptionDriveBase(cfg.AdoptionDriveBase)
			adoptionReport, err = startAdoption(ctx, mgr, cfg.AdoptionRecord, cfg.AdoptRunningVMs, claimEpoch, newAdoptionMetrics(ops.Registry()), log)
			if err != nil {
				return err
			}
		}
	}
	if names := fdStore.Untaken(); len(names) > 0 {
		log.Info("vmmd: closed stored listeners no adopted guest took", "n", len(names))
	}
	// ADR-373: DNS-gated egress is on unless the operator turns it off for
	// this node, e.g. while the node's resolver hook is unavailable.
	if strings.EqualFold(strings.TrimSpace(os.Getenv("FAAS_EGRESS_DNS_GATING")), "off") {
		log.Warn("vmmd: DNS-gated egress disabled by FAAS_EGRESS_DNS_GATING=off")
		mgr.WithDNSGatedEgress(false)
	}
	// ADR-20261112121456 §3: web-mode sandbox sessions need the tenant egress
	// gateway; a development or test fleet may let them use the node's own
	// address instead.
	if strings.TrimSpace(os.Getenv("FAAS_SANDBOX_WEB_NODE_EGRESS")) == "1" {
		log.Warn("vmmd: web-mode sandbox sessions may leave from this node's own address (FAAS_SANDBOX_WEB_NODE_EGRESS=1)")
		mgr.WithSandboxWebNodeEgress(true)
	}
	// ADR-477: journal survivors remain quarantined. The legacy name reaper
	// is only available to portable wiring without a journal.
	preparedCleanupCtx, preparedCleanupCancel := context.WithTimeout(ctx, 5*time.Second)
	var preparedCleanupErr error
	if resourceJournal == nil {
		preparedCleanupErr = fcvm.ReapPreparedNetworks(preparedCleanupCtx, wire.ExecRunner{})
	} // Journal survivors require verified recovery, never name-based deletion.
	preparedCleanupCancel()
	if preparedCleanupErr != nil {
		return fmt.Errorf("vmmd: recover prepared networks: %w", preparedCleanupErr)
	}
	mgr.SetPreparedSandboxNetworks(cfg.PreparedSandboxNetworks)
	if err := mgr.EnablePreparedNetworks(ctx, cfg.PreparedNetworks); err != nil {
		// ADR-149: the default-on cache must not stop a host without the
		// tenant bridge from starting; wakes then set up networks inline.
		if cfg.PreparedNetworksExplicit || !errors.Is(err, fcvm.ErrPreparedNetworkHost) {
			return err
		}
		log.Warn("vmmd: prepared network cache disabled", "err", err)
	}
	defer func() {
		if err := mgr.ClosePreparedNetworks(); err != nil {
			log.Error("vmmd: prepared network cleanup", "err", err)
		}
	}()
	jailer.WithProcessExitAttemptSink(mgr.ProcessExitedAttempt)
	jailer.WithJobExitSink(mgr.RecordJobExit)
	// Issue #554 / ADR-078 / PR review fix: wire the per-instance
	// liveness probe registry + starter so the Manager's bringUp /
	// Park hooks actually launch + cancel the probe loops. The
	// defaultCfg carries the per-plan Hobby/Pro/Scale defaults
	// (5 s period, 2 s timeout, 3 consecutive, 60 s cooldown) merged into
	// per-deployment overrides at Wake time. The starter closure
	// builds the cmd-side loop body via startLivenessLoopHelper
	// (cmd/vmmd/liveness_recv.go). sink is wired below after
	// scheddTarget is known.
	mgr.WithLivenessProbes(
		fcvm.NewLivenessRegistry(),
		fcvm.LivenessProbeConfig{
			Path:                "/healthz",
			TimeoutSeconds:      api.DefaultLivenessTimeoutSeconds,
			PeriodSeconds:       api.DefaultLivenessPeriodSeconds,
			ConsecutiveFailures: api.DefaultLivenessConsecutiveFailures,
			CooldownSeconds:     api.DefaultLivenessCooldownSeconds,
			IdleResetOnDestroy:  true,
		},
	).WithLivenessProbeStarter(func(ctx context.Context, instance string, slot int, deploymentID string, cfg fcvm.LivenessProbeConfig) context.CancelFunc {
		return startLivenessLoopHelper(ctx, mgr, log, instance, slot, deploymentID, cfg,
			jailer.VsockUDSSocketPath(instance), activityTracker)
	})
	var appReadinessEvents *events.Platform
	if store != nil {
		appReadinessEvents = events.NewPlatform("vmmd", store, log, ops, nil)
	}
	mgr.WithReadinessProbeStarter(func(ctx context.Context, instance string, slot int, appID string, cfg fcvm.ReadinessProbeConfig) {
		startAppReadinessProbeLoop(ctx, log, appReadinessEvents, instance, appID, cfg,
			jailer.VsockUDSSocketPath(instance), func() (bool, uint64) { return mgr.QuietGate(instance) })
	})
	mgr.SetHostIdentities(hostIdentities)
	mgr.SetCaptureRecipient(captureRecipient)
	sealedSnapshots, err := sealedSnapshotConfigFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	if err := sealedSnapshots.apply(mgr, jailer); err != nil {
		return err
	}
	log.Info("vmmd: sealed snapshots", "chunked_format", sealedSnapshots.chunked,
		"plaintext_cache", sealedSnapshots.cacheDir != "", "plaintext_cache_mb", sealedSnapshots.cacheBytes>>20)
	mgr.SetRegistryIdentities(registryIdentities)
	mgr.RequireSecretBinding(cfg.RequireSecretBinding)
	sealdomain.RegisterBindingRequired(ops.Registry(), cfg.RequireSecretBinding)
	if cfg.RequireSecretBinding {
		log.Info("vmmd: runtime secrets must be bound to their account (ADR-20261023173624)")
	}
	opener, closeOpener, err := runtimeSecretOpenerFromEnv(ctx, os.Getenv, cfg.RequireSecretBinding, log)
	if err != nil {
		return err
	}
	defer closeOpener()
	if opener != nil {
		mgr.SetRuntimeSecretOpener(opener)
	}
	// ADR-20261110210000 slice 3j-3: builders pull private registries
	// through secretd, and no registry password opens here.
	buildMirror, closeBuildMirror, err := buildRegistryMirrorFromEnv(ctx, os.Getenv, log)
	if err != nil {
		return err
	}
	defer closeBuildMirror()
	if buildMirror != nil {
		mgr.SetBuildRegistryMirror(buildMirror)
	}
	var signatureStore any
	if store != nil {
		signatureStore = store
	}
	signatures, err := runtimeSecretSignatureChecker(cfg, signatureStore, ops.Registry(), log)
	if err != nil {
		return err
	}
	mgr.WithRuntimeSecretSignatures(signatures)
	// CPU cache: a per-instance rate + accumulator over cgroup
	// usage_usec, fed by runCPUSampleLoop below and consumed by
	// vmmdgrpc.Server.Stats and the model-wait pause. issue #279 / PR-B.
	// nil-safe so tests that don't care about CPU can pass a fresh
	// cpustats.NewWithDefaults() and skip the sample loop
	// entirely via runCPUSampleInterval=0.
	cpuCache := cpustats.NewWithDefaults()
	// Netstats cache: per-instance byte-counter over root-side
	// vethHost rx/tx_bytes, fed by runNetworkEgressPoll below and
	// consumed by vmmdgrpc.Server.Stats as the net_tx_bytes wire field
	// (ADR-046 step 7) and by the idle ladder's activity guard
	// (ADR-20261107122928). nil-safe so tests can pass nil to
	// vmmdgrpc.NewWithCPUAndNet and skip the sample loop entirely.
	netCache := netstats.NewWithDefaults()
	// ADR-20261027090012: pause an eligible agent run VM while it waits on
	// the model. It shares ADR-1151's pause pass below.
	if cfg.AgentWaitPause {
		mgr.WithAgentWaitPause(fcvm.AgentWaitPauseConfig{
			CPU:     agentWaitCPU{cache: cpuCache},
			Metrics: fcvm.NewAgentWaitMetrics(ops.Registry()),
		})
		log.Info("agent run model-wait pause enabled (ADR-20261027090012)")
	}
	// ADR-1151 quiet pause: pause eligible instances between requests. schedd
	// marks which instances are eligible; this flag lets an operator keep
	// the whole node out of it. Observe mode measures the pauses instead of
	// making them.
	if cfg.QuietPause || cfg.QuietPauseObserve {
		observe := !cfg.QuietPause
		if cfg.QuietPause && cfg.QuietPauseObserve {
			log.Warn("quiet_pause_observe ignored: quiet_pause is on and pauses instances")
		}
		mgr.WithQuietPause(fcvm.QuietPauseConfig{
			Activity: activityTracker,
			Metrics:  fcvm.NewQuietPauseMetrics(ops.Registry()),
			Observe:  observe,
		})
		if observe {
			log.Info("quiet pause observe mode enabled (ADR-1151): measuring would-be pauses, pausing nothing")
		} else {
			log.Info("quiet pause enabled (ADR-1151)")
		}
	}
	if cfg.QuietPause || cfg.QuietPauseObserve || cfg.AgentWaitPause {
		go mgr.RunQuietPause(ctx)
	}
	// ADR-20261107122928 idle ladder. Observe measures the level each
	// request-serving instance's idle time reaches and pauses nothing; on
	// also quiet-pauses at the ladder's 1 s and reports instances quiet for
	// 10 s at L2, whose memory measured admission charges with the frozen
	// floor. LoadConfig
	// refuses on without quiet pause.
	if cfg.IdleLadder != idleLadderOff {
		on := cfg.IdleLadder == idleLadderOn
		// A paused app resumes on IPv4 packets addressed to its namespace,
		// not on the bridge's broadcasts and floods (amendment 4).
		var addressed *fcvm.NetnsIngressReader
		if on && cfg.IdleLadderApps {
			addressed = fcvm.NewNetnsIngressReader("/proc")
			go runNetnsIngressPoll(ctx, mgr.SnapshotLive, addressed, 0)
		}
		mgr.WithIdleLadder(fcvm.IdleLadderConfig{
			Activity: activityTracker,
			Metrics:  fcvm.NewIdleLadderMetrics(ops.Registry()),
			On:       on,
			Apps:     cfg.IdleLadderApps,
			// The activity guard (ADR §6) watches apps quiet pause does not
			// pause: their VM CPU, veth bytes and addressed packets.
			CPU: agentWaitCPU{cache: cpuCache},
			Net: idleLadderNet{cache: netCache, addressed: addressed},
			// L3/L4: compress quiet-paused VMs' cold pages (LoadConfig
			// refuses it without on).
			Compress:        cfg.IdleLadderCompress,
			CompressMetrics: fcvm.NewIdleCompressMetrics(ops.Registry()),
		})
		go mgr.RunIdleLadderObserve(ctx)
		go mgr.RunIdleLadderCompress(ctx)
		if on {
			log.Info("idle ladder on (ADR-20261107122928): quiet pause at 1 s, L2 reported at 10 s quiet",
				"guarded_app_pause", cfg.IdleLadderApps, "cold_compression", cfg.IdleLadderCompress)
		} else {
			log.Info("idle ladder observe mode enabled (ADR-20261107122928): measuring ladder levels, pausing nothing")
		}
	}
	// ADR-1151 frozen tier: nothing is frozen until schedd calls
	// FreezeInstance. The activity tracker lets a freeze refuse an instance
	// that is serving a request.
	mgr.WithFreeze(fcvm.FreezeConfig{
		Activity: activityTracker,
		Metrics:  fcvm.NewFreezeMetrics(ops.Registry(), mgr),
	})
	if functionlifetime.NativeQualificationBuild {
		mgr.WithFunctionExecutionActivity(activityTracker)
	}
	// issue #299: wire the artifact backend the Manager uses to
	// read Grype scan sidecars at boot time. Mirrors the VMM's
	// own WithStorage wiring at line 223 above; the VMM uses
	// storage to materialize snapshot blobs while the Manager
	// uses it to fetch the per-runtime scan sidecar. Both share
	// the same backend (the production PrefixRouter rooted at
	// /srv/fc).
	mgr.WithStorage(storageBackend)
	baseGenerations, err := configuredRuntimeBaseGenerations(os.Getenv)
	if err != nil {
		return err
	}
	// ADR-20261026181418: read each gated base from the shared keys of the
	// generation this release configures, never another release's copy.
	routedBases, err := imaged.RouteBaseGenerations(storageBackend, baseGenerations)
	if err != nil {
		return fmt.Errorf("vmmd: %w", err)
	}
	log.Info("vmmd: runtime bases routed to their generation keys", "bases", routedBases)
	// ADR-20261116190000: this vmmd is the only one on the node now, so the
	// base generations it does not boot need no eviction pin. The cache
	// reclaims them under pressure; running guests keep their own links.
	if unpinned, err := imaged.UnpinOtherBaseGenerations(storageBackend, baseGenerations, routedBases); err != nil {
		log.Warn("vmmd: unpin other runtime base generations", "err", err)
	} else if unpinned > 0 {
		log.Info("vmmd: unpinned runtime base generations this release does not boot", "entries", unpinned)
	}
	mgr.WithBaseGenerations(baseGenerations)
	// ADR-510: identify the kernel and cached bases in the background so the
	// first restore after this start does not hash a base in its wake path,
	// and keep following them: a release pre-stage replaces bases while this
	// process still serves wakes (amendment 2).
	go mgr.RunBackingDigestPrimer(ctx, fcvm.BackingDigestPrimeInterval)
	// issue #517 / PR-C / ADR-064 — wire the wake-timeline fan-out
	// (pkg/events.Platform) on the VMM. vmmd is the canonical emit
	// site for wake.readiness_200 (the first 2xx probe) and a
	// corroborating wake.boot_observed event at the gRPC server
	// boundary. nil events opts out (legacy
	// default-local path). Schedd is the canonical writer for
	// wake.boot_started — the vmmd observation is a sanity check that the
	// boot RPC actually entered the FC bring-up path.
	vmm := mgr.VMM()
	if vmm != nil && store != nil {
		vmm.WithEvents(events.NewPlatform("vmmd", store, log, ops, nil))
	}

	// ADR-053: parent-base loopback registry. Constructed AFTER
	// WithStorage so Manager.MountParentExt4's storage.Get has a
	// backend to read from. The cap + max-age + sweep cadence come
	// from cfg (defaults via pkg/vmmdmount). Without this wiring
	// every production MountParentExt4ReadOnly RPC short-circuits
	// to vmmdmount.ErrNotFound (Manager.parentMounts nil guard) —
	// see review blocker #1.
	parentReg := vmmdmount.NewRegistry(cfg.ParentMountCap)
	mgr.SetParentMountRegistry(parentReg)
	log.Info("vmmd: parent-mount registry wired",
		"cap", cfg.ParentMountCap,
		"max_age", cfg.ParentMountMaxAge.String(),
		"sweep_interval", cfg.ParentSweepInterval.String())

	// Reap microVMs orphaned by a previous vmmd. Firecracker children
	// do not die with vmmd (they are jailed into faas-tenant.slice, a
	// sibling cgroup), but the live-instance map that makes them
	// reachable is in-memory — so after a restart they burn tenant RAM
	// while nothing can route to them. Measured on a production node
	// on 2026-09-04: 23 such VMs, oldest 3.7 days, 5.3 GB.
	//
	// Gated on durable state, never on "vmmd restarted". On that same
	// node 2 of the 25 running VMs were instances schedd still
	// considered live (one RUNNING and serving, one mid-SNAPSHOTTING);
	// an ungated sweep would have killed a customer's VM. A nil store
	// (default-local / tests) means there is no durable view to gate
	// on, so the sweep is skipped entirely rather than run blind.
	var sourceSweep func(context.Context)
	// Durable state alone cannot authorize source removal behind a journal
	// quarantine. The native owner retains these leases until retirement.
	if !cfg.NativeProcessRecovery {
		sourceSweep = vmmdRuntimeSourceSweep(store, vmmdRuntimeSourceRoot(storageBackend), log)
		if sourceSweep != nil {
			sourceSweep(ctx)
		}
	}
	// Legacy reapers cannot retire journal-owned resources.
	if store != nil && !cfg.NativeProcessRecovery {
		// A guest this vmmd adopted is not an orphan, whatever its row
		// says: one whose row is no longer live is the live-VM reaper's
		// (runLiveVMReap), which tears it down through the Manager. Killing
		// it here left the Manager's teardown failing on the removed jail,
		// retaining its lease (production-us fsn-2, rc.312 and rc.313).
		isLiveInstance := layerCloneOwnershipGate(vmmdRuntimeSourceLiveness(store), mgr, resourceJournal)
		rep, err := fcvm.ReapOrphanedJails(ctx, fcvm.ReapOptions{
			JailRoot: jailer.JailRoot(),
			Runner:   wire.ExecRunner{},
			Log:      log,
			IsLive:   isLiveInstance,
		})
		if err != nil {
			log.Warn("vmmd: orphan reap failed", "err", err)
		} else if rep.Scanned > 0 {
			log.Info("vmmd: orphan reap complete",
				"scanned", rep.Scanned, "reaped", rep.Reaped,
				"process_only", rep.ProcessOnly,
				"skipped_live", rep.SkippedLive,
				"skipped_young", rep.SkippedYoung,
				"skipped_unknown", rep.SkippedUnknown)
		}
	}
	// ADR-631: writable layer clones that nothing owns — not this Manager,
	// not a resource-journal record, not durable state — are reclaimed on
	// startup and periodically, including host-path clones beside
	// /srv/fc/base drives that the cache-bucket sweep never saw; failed
	// teardowns are retried. Journal-owned resources stay with verified
	// recovery (ADR-477) in both recovery modes.
	if store != nil {
		cloneRoot := ""
		if cacheBackend := storage.AsCacheBackend(storageBackend); cacheBackend != nil {
			cloneRoot = cacheBackend.Root()
		}
		cloneGate := layerCloneOwnershipGate(vmmdRuntimeSourceLiveness(store), mgr, resourceJournal)
		go runLayerCloneMaintenance(ctx, log, cloneRoot, layerCloneFlatDirs(cfg.KernelPath, os.TempDir()), cloneGate, mgr)
		// ADR-191 amendment (H9-171): VMs that outlived their instance row.
		go runLiveVMReap(ctx, log, mgr, store)
	}

	// §11: restore any per-VM cgroup fence reset outside vmmd.
	go runCgroupFenceRepair(ctx, log, jailer, cgroupFenceRepairInterval)

	// Orphan sweep — schedule via a context-bound goroutine that
	// exits cleanly on ctx.Done. Mirrors the schedd watchdog tick
	// pattern (1s tick + KillStuck), adapted to the configurable
	// sweep interval. A tick that fires during shutdown exits
	// harmlessly because Registry.SweepOrphans is safe on a
	// partially-drained map.
	sweepCtx, sweepCancel := context.WithCancel(ctx)
	defer sweepCancel()
	// ADR-190: the sweep is vmmd's one periodic loop, so it carries
	// the liveness beat. Budget = three intervals (default 90 s).
	liveness := wire.NewLiveness()
	sweepInterval := cfg.ParentSweepInterval
	if sweepInterval <= 0 {
		sweepInterval = 30 * time.Second
	}
	liveness.Register(sweepLoopName, 3*sweepInterval)
	go runParentMountSweep(sweepCtx, parentReg, cfg.ParentSweepInterval, log, func() { liveness.Beat(sweepLoopName) }, sourceSweep)
	// Shutdown sweep — registered as a defer BEFORE the gRPC
	// GracefulStop so a late RPC still gets serviced and the
	// registry is empty when vmmd exits. Defers run LIFO, so
	// this fires AFTER gsrv.GracefulStop + httpSrv.Shutdown —
	// correct order (no late caller waiting on a mountpoint
	// while we sweep it).
	defer func() {
		if n := parentReg.SweepAll(ctx, log); n > 0 {
			log.Info("vmmd: shutdown parent-mount sweep", "n", n)
		}
	}()

	// Ops metrics are constructed above (hoisted for the vmmd's
	// wake-timeline fan-out — same single-registry pattern as
	// every other daemon). The listener block below uses the same
	// `ops` variable for the metrics HTTP handler.
	// issue #299: wire the OpsMetrics the Manager's scan check
	// feeds per-severity finding counts into (vmmd_trivy_image_vulns_total{image, severity}).
	// The counter is pre-instantiated at boot on every daemon's
	// single-registry OpsMetrics (memory note wire/OpsMetrics),
	// so this call is the vmmd-side producer wiring only — no new
	// registration, no new listener.
	mgr.SetImageScanMetrics(ops)

	// Wave 0 PR-C / ADR-047: vmmd becomes a gRPC client for the
	// first time. The AdvisoryClient dials /run/faas/apid.sock to
	// forward guest-init stateless advisory batches. Empty FAAS_APID_ADVISORY_SOCK
	// disables (matches apid's explicit-empty pattern); nil client
	// short-circuits Manager.ForwardStatelessAdvisory to a no-op.
	//
	// Mega-PR B: pass `ops` so the AdvisoryClient can increment
	// stateless_advisory_batches_emitted_total{result} on every
	// Forward outcome. The accessor is nil-receiver safe, so a
	// nil ops is also a clean no-op (kept for symmetry / unit
	// tests that don't wire metrics).
	//
	// ADR-047 amendment 2026-11-12: a database-backed vmmd writes the audit
	// row through its own store instead. apid runs on the control plane, so
	// a compute node has no apid.sock and the gRPC hop never delivered.
	advisoryTarget := envOr("FAAS_APID_ADVISORY_SOCK", "unix:///run/faas/apid.sock")
	var advisoryCli *vmmdgrpc.AdvisoryClient
	switch {
	case store != nil:
		advisoryAuditor := &statelessAdvisoryAuditor{audit: audit.New(store, log, ops, "vmmd"), apps: store}
		if pool != nil {
			advisoryAuditor.notify = func(ctx context.Context, payload string) error {
				return db.Notify(ctx, pool, db.NotifyStatelessAdvisory, payload)
			}
		}
		mgr.SetAdvisoryClient(advisoryAuditor)
		log.Info("vmmd: stateless advisory writes audit rows through the store")
	case advisoryTarget != "":
		advisoryCli = vmmdgrpc.NewAdvisoryClient(advisoryTarget, log, ops)
		mgr.SetAdvisoryClient(advisoryCli)
		log.Info("vmmd: stateless advisory client wired", "target", advisoryTarget)
	}

	// PR #470-FU-B (issue #470): the host-side DGRAM recv loop
	// for the framework-ready signal. Soft-fatal on bind failure
	// in BOTH directions:
	//
	//   - non-linux (Mac dev box): the stub returns an error; we
	//     log at Warn and continue so the dev workflow isn't gated.
	//   - linux WITHOUT the AF_VSOCK kernel module loaded (CI unit
	//     test container, build hosts without /dev/vsock): bind
	//     returns EADDRNOTAVAIL. The unit-test seam must keep
	//     running — the warm-tier path is dormant but the rest of
	// Guest-initiated platform channels are registered here and bound as
	// per-instance Firecracker Unix listeners during boot/restore. Registration
	// remains soft at process startup so diagnostics stay available, but the
	// receiver health signals below hold /readyz at 503 on failure.
	if err := startProfilingReceiver(ctx, log, mgr, store, jailer); err != nil {
		return fmt.Errorf("register profile receiver: %w", err)
	}
	closeTraceReceiver, err := startTraceReceiver(ctx, log, mgr, store, jailer)
	if err != nil {
		return fmt.Errorf("register trace receiver: %w", err)
	}
	defer closeTraceReceiver()
	guestReceiverHealth := newGuestVsockReceiverHealth(ops.Registry())
	if pool != nil && nodeID != "" {
		if err := mgr.RegisterSandboxCLIReceiver(ctx, jailer, nodeID, agentstore.New(pool), store); err != nil {
			return fmt.Errorf("register sandbox CLI receiver: %w", err)
		}
		if err := mgr.RegisterSandboxPrivateRelay(ctx, jailer, nodeID, dialSandboxPrivate); err != nil {
			return fmt.Errorf("register sandbox private relay: %w", err)
		}
	}
	// ADR-20261207161113 §6: Docker sessions pull Docker Hub through a
	// node-local cache on their vsock.
	dockerHubCache, err := sandboxRegistryCacheFromEnv(os.Getenv, jailer.SandboxMinFreeDiskBytes, ops.Registry(), log)
	if err != nil {
		return err
	}
	if dockerHubCache != nil {
		if err := mgr.RegisterSandboxDockerMirror(jailer, dockerHubCache); err != nil {
			return fmt.Errorf("register sandbox Docker Hub cache: %w", err)
		}
	}
	jailer.WithGuestVsockTransportObserver(guestReceiverHealth.Observe)
	if functionlifetime.NativeQualificationBuild {
		if err := mgr.RegisterFunctionExecutionReceiver(jailer); err != nil {
			return err
		}
		go mgr.RunFunctionExecutionWatchdog(ctx)
	}
	recv, err := StartFrameworkReadyReceiver(ctx, log, mgr, jailer)
	if err != nil {
		log.Warn("vmmd: framework_ready receiver unavailable", "err", err, "goos", runtime.GOOS)
		recv = nil
	}
	if recv != nil {
		startResourceMinutes(ctx, log, mgr, recv)
		if readinessStore, ok := store.(state.EnvironmentQualificationFrameworkReadyReceiptStore); ok {
			record := func(recordCtx context.Context, frame state.EnvironmentQualificationExecution,
				runtimeName string, warmupMS int64) error {
				_, err := readinessStore.RecordEnvironmentQualificationFrameworkReadyReceipt(recordCtx, frame, runtimeName, warmupMS)
				return err
			}
			recv.WithQualificationFrameworkReadyRecorder(record)
			// A native qualification restore reads the restored runner's
			// stored framework-ready state itself (ADR 20261023093000).
			mgr.WithQualificationFrameworkReadyRecorder(record)
		}
		// Workstream B: the guest metadata event proxy sends only the
		// caller-authored JSON over the instance-bound vsock stream. Resolve
		// account identity from vmmd's live or booting instance (ADR-1141
		// amendment 2026-10-24) and persist the same canonical
		// event envelope as POST /v1/events:publish. A missing database is the
		// expected default-local development posture, so the endpoint reports
		// a bounded transport error instead of accepting an unverifiable event.
		guestRate := &guestEventRate{}
		// ADR-20261027125625: the events flag pauses in-guest publishes too.
		var guestEvents *guestEventGate
		if store != nil && pool != nil {
			gate, gateErr := startGuestEventGate(ctx, store, pool, log)
			if gateErr != nil {
				return gateErr
			}
			guestEvents = gate
		}
		recv.WithEventPublisher(func(publishCtx context.Context, instance string, body []byte) error {
			if store == nil || pool == nil {
				return errors.New("event publish persistence is not configured")
			}
			appID, accountID, identityErr := mgr.InstanceExternalActionIdentity(publishCtx, instance)
			if identityErr != nil {
				return identityErr
			}
			envelope, err := normalizeGuestEvent(publishCtx, store, appID, accountID, body, time.Now().UTC())
			if err != nil {
				return err
			}
			// A stage's events stay in its stage (ADR-20261104120000).
			deploymentID, deploymentApp, deploymentAccount, identityErr := mgr.InstanceRuntimeSecretIdentity(instance)
			if identityErr != nil || deploymentApp != appID || deploymentAccount != accountID {
				return errors.New("in-guest event publish: instance identity changed")
			}
			if envelope.EnvironmentID, err = guestEventEnvironment(publishCtx, store, accountID, appID, deploymentID, body); err != nil {
				return err
			}
			// Fanout keeps the app's company boundary (ADR-20261025211616).
			envelope.Producer = eventcontract.AppProducer(appID)
			// A capture-only rehearsal keeps its ordinary network, but its
			// events still belong to its run (ADR-20261020090000).
			if captured, err := captureGuestEvent(publishCtx, store, appID, "", accountID, envelope); captured || err != nil {
				return err
			}
			if err := guestEvents.allow(publishCtx, store, appID); err != nil {
				return err
			}
			if err := guestRate.allow(publishCtx, store, accountID); err != nil {
				return err
			}
			payload, err := json.Marshal(envelope)
			if err != nil {
				return fmt.Errorf("encode in-guest event publish: %w", err)
			}
			if err := checkGuestEventEnvelope(publishCtx, store, accountID, payload); err != nil {
				return err
			}
			if err := store.AppendEvent(publishCtx, "vmmd", "event.published", &accountID, payload); err != nil {
				return fmt.Errorf("persist in-guest event publish: %w", err)
			}
			// The ledger insert also creates durable fanout work; this small
			// advisory only wakes schedd ahead of its periodic sweep.
			if err := db.Notify(publishCtx, pool, db.NotifyEventPublished, "1"); err != nil {
				log.Warn("vmmd: in-guest event publish wake failed", "event_id", envelope.ID, "err", err)
			}
			return nil
		})
		recv.WithEventCapturer(func(captureCtx context.Context, _ string, appID, accountID, runID string, body []byte) error {
			if store == nil {
				return errors.New("rehearsal event capture persistence is not configured")
			}
			envelope, err := normalizeGuestEvent(captureCtx, store, appID, accountID, body, time.Now().UTC())
			if err != nil {
				return err
			}
			captured, err := captureGuestEvent(captureCtx, store, appID, runID, accountID, envelope)
			if err == nil && !captured {
				err = fcvm.ErrRehearsalExternalActionDenied
			}
			return err
		})
		// PR-C §3,§4 (issue #463 / ADR-069 / ADR-071):
		// wire the sidecar events emitter onto the
		// receiver. Production uses
		// SidecarEventsThroughPlatform which bundles the
		// canonical pkg/events.Platform (events.NewPlatform
		// constructed up front by the cmd main loop), the
		// OpsMetrics incrementer, and the audit-store
		// shibboleth for init_failed (failure_class:
		// user_error, AC #1). nil = no-op emitter so a
		// receiver that came up but the wiring didn't (e.g.
		// default-local run without a state.Store) keeps
		// working without audit drift.
		platform := events.NewPlatform("vmmd", store, log, ops, nil)
		recv.WithSidecarEmitter(&SidecarEventsThroughPlatform{
			Platform: platform,
			Metrics:  ops,
			Store:    store,
			// PR-B AC #1 (issue #463 / ADR-069): wire the
			// state.Store as the deploymentFailer so a
			// non-zero init sidecar exit flips the
			// deployments row to status='failed' with
			// error_code = api.CodeInitSidecarFailed at the
			// dispatch site (no pg_notify bridge). The store
			// satisfies the narrowed deploymentFailer
			// interface via SetDeploymentFailed
			// (pkg/state/store.go:1197, ADR-021).
			Failer: store,
			Log:    log,
		})
		defer recv.Close()
	}
	// Workload identity (issue #14 from the companion report): guests
	// request a short-lived RS256 assertion over a host-CID vsock stream.
	// The key is optional during rollout; a configured guest endpoint returns
	// identity_not_configured until FAAS_WORKLOAD_IDENTITY_KEY_PATH is set.
	identitySigner, identityErr := loadWorkloadIdentitySigner(cfg)
	if identityErr != nil {
		log.Warn("vmmd: workload identity signer unavailable", "err", identityErr)
	}
	if identitySigner != nil {
		mgr.UseSandboxIdentitySigner(identitySigner)
	}
	// ADR-20261226130000: the key that signs browser sessions' requests.
	// Without one, sessions that ask browse unsigned.
	if requestSigner, err := webbotauth.FromEnv(os.Getenv); err != nil {
		log.Warn("vmmd: browser request signer unavailable", "err", err)
	} else if requestSigner != nil {
		mgr.UseSandboxRequestSigner(requestSigner)
	}
	identityRecv, identityRecvErr := StartWorkloadIdentityReceiver(ctx, log, mgr, identitySigner, jailer)
	if identityRecvErr != nil {
		log.Warn("vmmd: workload identity receiver unavailable", "err", identityRecvErr, "goos", runtime.GOOS)
	} else {
		identityRecv.UseMetrics(newWorkloadIdentityMetrics(ops.Registry()))
		if store != nil {
			identityRecv.UseDeployments(store)
		}
		defer identityRecv.Close()
	}
	// ADR-989: apps reach managed outbound integrations through a loopback
	// relay. An unset target, or one whose mTLS material is missing (for
	// example before the outboundd-client leaf is issued), leaves the relay
	// closed instead of failing VM hosting; plaintext TCP is never used.
	relayDial, relayTargetErr := outboundRelayTarget(os.Getenv, log)
	if relayTargetErr != nil {
		log.Log(ctx, outboundRelayDisabledLevel(relayTargetErr), "vmmd: outbound relay disabled", "err", relayTargetErr)
		relayDial = nil
	}
	relayRecv, relayRecvErr := StartOutboundRelayReceiver(ctx, log, mgr, identitySigner, relayDial, jailer)
	if relayRecvErr != nil {
		log.Warn("vmmd: outbound relay receiver unavailable", "err", relayRecvErr, "goos", runtime.GOOS)
	} else {
		if store != nil {
			relayRecv.UseDeployments(store)
		}
		defer relayRecv.Close()
	}
	// ADR-990: Runs stream through the relay only when this vmmd serves it.
	mgr.SetOutboundRelayEnabled(relayRecvErr == nil && relayDial != nil && identitySigner != nil)
	// Workstream E: serve live, non-sensitive app configuration through the
	// instance-bound guest metadata endpoint. The receiver only returns rows
	// for the deployment/app/account attached to the Firecracker stream.
	runtimeEnvStore, _ := store.(runtimeConfigStore)
	// ADR-740: instances served a developer live patch are never snapshotted.
	// The receiver marks them; the gRPC snapshot handlers refuse them.
	divergedInstances := vmmdgrpc.NewDivergedInstances()
	if adoptionReport != nil {
		// ADR-740 marks live in memory; adopted guests carry theirs in the block.
		for _, v := range adoptionReport.Verdicts {
			if v.Adoptable && v.DevPatched {
				divergedInstances.Mark(v.Instance)
			}
		}
	}
	runtimeConfigRecv, runtimeConfigErr := StartRuntimeConfigReceiver(ctx, log, mgr, runtimeEnvStore, jailer, divergedInstances, newDevPatchMetrics(ops.Registry()))
	if runtimeConfigErr != nil {
		log.Warn("vmmd: runtime config receiver unavailable", "err", runtimeConfigErr, "goos", runtime.GOOS)
	} else {
		defer runtimeConfigRecv.Close()
	}
	// ADR-733 SDK trigger: an app asks for a crash capture of its own
	// instance; the stream's listener names the instance.
	crashStore, _ := store.(crashCaptureStore)
	crashRecv, crashRecvErr := StartCrashCaptureReceiver(log, mgr, crashStore,
		strings.TrimSpace(os.Getenv("FAAS_CRASH_SNAPSHOTS")) == "1", jailer)
	if crashRecvErr != nil {
		log.Warn("vmmd: crash capture receiver unavailable", "err", crashRecvErr, "goos", runtime.GOOS)
	} else {
		defer crashRecv.Close()
	}
	// ADR-047 (amended 2026-11-12): guest-init ships stateless advisory
	// batches over a guest-initiated stream; the listener names the app.
	if err := StartStatelessAdvisoryReceiver(log, mgr, jailer); err != nil {
		log.Warn("vmmd: stateless advisory receiver unavailable", "err", err, "goos", runtime.GOOS)
	}
	log.Info("vmmd ready", "fc_version", fcVersion, "max_slots", fcvm.MaxSlots,
		"uid_lo", fcvm.JailUIDBase, "uid_hi", fcvm.JailUIDMax,
		"host_key_path", keyPath, "recipient_path", pubPath,
		"recipient", hostID.Recipient().String())
	// ADR-056: handshake-layer NodeVerifier. Single-box vmmd
	// (cfg.ComputeNode.NodeName == "") does NOT construct a
	// verifier — stdlib trust alone runs. Multi-box vmmd
	// constructs a PG-backed verifier, refreshes once at
	// startup, and pumps compute_node_changed notifications into
	// a drain goroutine for the lifetime of the daemon.
	var nodeVerifier *wire.PGNodeVerifier
	if nodeID != "" {
		nodeVerifier = wire.NewPGNodeVerifier(wire.NewPGNodeLoader(pool), log)
		// Drive a synchronous startup Refresh so the first
		// handshake after listen sees a populated snapshot.
		if _, rerr := nodeVerifier.Refresh(ctx); rerr != nil {
			return fmt.Errorf("vmmd: node verifier startup refresh: %w", rerr)
		}
		go func() {
			ch, lerr := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyComputeNodeChanged}, log)
			if lerr != nil {
				log.Error("vmmd: node verifier LISTEN failed", "err", lerr)
				return
			}
			if rerr := nodeVerifier.Run(ctx, ch); rerr != nil && !errors.Is(rerr, context.Canceled) {
				log.Error("vmmd: node verifier exited", "err", rerr)
			}
		}()
	}

	// The compute-node registry describes compute/service peers, but it does
	// not contain the control-plane schedd leaf. vmmd has both directions on
	// this boundary: its server accepts schedd, while its capacity publisher
	// dials schedd and must validate schedd's server certificate. Keep those
	// identities explicit instead of applying the compute registry to the
	// control-plane certificate.
	var serverVerifier wire.NodeVerifier = nodeVerifier
	var scheddVerifier wire.NodeVerifier
	if nodeVerifier != nil {
		controlPlaneVerifier := wire.NewInmemNodeVerifier()
		controlPlaneVerifier.Set([]string{"schedd.faas"})
		// The compute_nodes registry contains vmmd identities, but local
		// service clients use role-specific leaves and are intentionally not
		// rows in that registry. Keep the server-side CN gate strict while
		// allowing the services that legitimately call vmmd directly.
		// pgproxyd opens DatabaseSession streams on database nodes
		// (ADR-1027); the RPC itself admits no other caller.
		serviceVerifier := wire.NewInmemNodeVerifier()
		serviceVerifier.Set([]string{
			"builderd.faas",
			"gatewayd.faas",
			"imaged.faas",
			"pgproxyd.faas",
			"schedd.faas",
		})
		serverVerifier = wire.NewAnyNodeVerifier(nodeVerifier, controlPlaneVerifier, serviceVerifier)
		scheddVerifier = controlPlaneVerifier
	}

	serverTLS, err := cfg.LoadServerTLSWithVerifier(serverVerifier)
	if err != nil {
		return fmt.Errorf("vmmd: load server TLS: %w", err)
	}
	// Issue #900 follow-up: surface the leaf-CN-vs-registered-name
	// gap at startup so an operator running `gregale pki init &&
	// systemctl start faas-vmmd` sees the mismatch before traffic
	// starts to fail. The Warn is advisory-only — vmmd still starts
	// and serves traffic; the verifier (which runs AFTER stdlib
	// trust) only fails on the handshake with schedd / gatewayd.
	// Triggered only when the operator's [compute_node].name was
	// set (so auto-append will fire) AND serverTLS is non-nil
	// (the verifier path is installed). Other paths are silent.
	warnIfPkiCNMismatch(cfg.ComputeNode, serverTLS, log)
	scheddClientTLS, err := cfg.LoadScheddClientTLSWithVerifier(scheddVerifier)
	if err != nil {
		return fmt.Errorf("vmmd: load schedd client TLS: %w", err)
	}
	deps.scheddClientTLS = scheddClientTLS

	// ADR-052 §5 / PR-E: route the server + schedd-client loads
	// through the WithReload factories so a SIGHUP-driven reload
	// (`gregale pki rotate` → `kill -HUP $(pidof faas-vmmd)`)
	// swaps material on the next inbound / outbound handshake
	// without restart. serverRotator / scheddClientRotator hold
	// the live *tls.Config; Listen's tls.Config + the per-handshake
	// stdlib callback consult the rotator's Reload closure at
	// handshake time.
	serverRotator := wire.NewTLSRotator(serverTLS)
	scheddClientRotator := wire.NewTLSRotator(scheddClientTLS)
	// Replace the boot-time configs with reload-wrapped variants
	// so Listen + ServerCreds + the schedd dial go through the
	// rotator's Reload path. Listen and the publisher dial cache
	// *tls.Config pointers — the rotator's Get() is observed on
	// subsequent operations after Set.
	serverTLS, err = cfg.LoadServerTLSWithPrefixAndVerifierAndReload(serverVerifier, serverRotator.Reload(serverTLS))
	if err != nil {
		return fmt.Errorf("vmmd: load server TLS (reload): %w", err)
	}
	serverRotator.Set(serverTLS)
	scheddClientTLS, err = cfg.LoadScheddClientTLSWithPrefixAndVerifierAndReload(scheddVerifier, scheddClientRotator.Reload(scheddClientTLS))
	if err != nil {
		return fmt.Errorf("vmmd: load schedd client TLS (reload): %w", err)
	}
	scheddClientRotator.Set(scheddClientTLS)
	deps.scheddClientTLS = scheddClientTLS
	// The same leaf toward other compute nodes' vmmds, which the registry
	// names (live sandbox moves, ADR-20270101161500).
	var peerTLS *tls.Config
	if nodeVerifier != nil {
		if peerTLS, err = cfg.LoadScheddClientTLSWithPrefixAndVerifierAndReload(nodeVerifier, scheddClientRotator.Reload(scheddClientTLS)); err != nil {
			return fmt.Errorf("vmmd: load compute peer TLS: %w", err)
		}
	}
	failureReportTLS.Store(scheddClientTLS)
	// Framework-ready replies are read through each VM's Firecracker bridge.
	mgr.WithFrameworkReadyStamper(&frameworkReadyReporter{target: deps.scheddTarget, tlsConfig: deps.scheddClientTLS})
	mgr.WithFrameworkReadyReader(func(ctx context.Context, instance string) (frameworkready.Status, error) {
		return fcvm.ReadFrameworkReady(ctx, jailer.VsockUDSSocketPath(instance))
	})

	lis, err := deps.listen(ctx, listenTarget, serverTLS, cfg.OwnerUser)
	if err != nil {
		return fmt.Errorf("vmmd: listen %s: %w", listenTarget, err)
	}
	// Issue #571 PR-A2: construct the /readyz probe (kvm +
	// firecracker + gRPC). The gRPC bound signal flips to true
	// here — deps.listen() succeeded, so the unix socket is
	// bound and schedd can dial. BuildReadinessProbe also does
	// a one-shot /dev/kvm open + firecracker LookPath; both
	// succeed here or the daemon exits via the
	// BuildReadinessProbe call's failure path (the probe is
	// ready regardless).
	vmmdProbe, grpcBound := BuildReadinessProbe()
	vmmdProbe.RegisterSignal(guestReceiverHealth.Signal(guestReceiverEvents), nil)
	vmmdProbe.RegisterSignal(guestReceiverHealth.Signal(guestReceiverIdentity), nil)
	if functionlifetime.NativeQualificationBuild {
		vmmdProbe.RegisterSignal(guestReceiverHealth.Signal(guestReceiverFunction), nil)
	}
	vmmdProbe.SetReadyObserver(func(ready bool, reason string) {
		ops.MarkReady("vmmd", ready, reason)
	})
	// NOTE: grpcBound.MarkBound() is intentionally NOT called
	// here — see cmd/vmmd/readiness.go BuildReadinessProbe for
	// why. The flip must fire inside the serve goroutine, just
	// before gsrv.Serve, so a panic during the ~90 lines of
	// setup below cannot leave /readyz reporting ready while
	// no gRPC server is actually running (PR #1091 review
	// Finding 5).
	// cpuCache (created before quiet pause below) feeds
	// vmmdgrpc.Server.Stats.
	// netCache (created with cpuCache above) feeds
	// vmmdgrpc.Server.Stats as the net_tx_bytes wire field.
	gsrv := grpc.NewServer(append(append(
		wire.ServerCredsOrEmpty(serverTLS),
		wire.TraceServerOptions()...),
		// Exec and destroy RPCs take schedd's certificate (bug hunt H17).
		grpc.ChainUnaryInterceptor(vmmdgrpc.CallerPolicyUnaryInterceptor()),
		grpc.ChainStreamInterceptor(vmmdgrpc.CallerPolicyStreamInterceptor()),
		vmmdgrpc.StreamWorkers(),
		grpc.MaxRecvMsgSize(agentrunproto.MaxStartMessageBytes), // an agent run's start
	)...)
	sandboxVolumes.EnableFileWrites(jailer)
	limitSandboxVolumeDisk(sandboxVolumes, jailer, ops.Registry())
	impl := vmmdgrpc.NewWithCPUAndNetAndActivity(signalAdapter{mgr}, ops, fcVersion, log, cpuCache, netCache, activityTracker).
		WithFlowCounter(flowcount.NewReader(wire.ExecRunner{})).
		// The physical node identity: runtime admission and promotion grants,
		// wake.boot_observed events and migration ownership all compare it
		// with rows that a single box records on default-local.
		WithNodeID(identityNodeID).
		WithQualificationNodeID(qualificationNodeID).
		WithExecutionIdentitySigner(identitySigner).
		WithDivergedInstances(divergedInstances).
		WithInvokeHookBackoff(cfg.InvokeHookBackoff).
		WithBridgeStreamHeadroom(cfg.BridgeStreamHeadroom).
		WithStreamBridgeGoRuntime(cfg.StreamBridgeGOMAXPROCS, cfg.StreamBridgeGOGC).
		// ADR-20261027090010 §1: agent runs stay off unless this node opts in.
		WithAgentRuns(strings.TrimSpace(os.Getenv("FAAS_VMMD_AGENT_RUNS")) == "1").
		// ADR-20261205174347 §5: squeeze and compress idle sandbox sessions.
		WithSandboxFreezeReclaim(cfg.SandboxFreezeReclaim).
		WithSandboxReclaimWatermark(cfg.SandboxReclaimWatermarkPercent, cfg.ComputeNode.AdmissionCeilingMB).
		WithSandboxFreezeDropCaches(cfg.SandboxFreezeDropCaches).
		WithSandboxDeadGuestKill(cfg.SandboxDeadGuestKill).
		WithSandboxAdoption(cfg.AdoptRunningVMs && cfg.AdoptSandboxSessions).
		// ADR-20261027090013 step 7: sandbox workspaces persist to, and
		// sessions start from, this node's artifact store.
		WithExecutionFileStorage(storageBackend).
		WithSandboxWorkspaces(storageBackend).
		// ADR-20261122132055 §4: persistent sessions' workspace volumes.
		WithSandboxVolumes(sandboxVolumes).
		// ADR-20261227150000 §2: how often a named volume writer is backed up.
		WithSandboxVolumeBackupEvery(cfg.SandboxVolumeBackupEvery)
	enableSandboxMoves(cfg, impl, sandboxVolumes, peerTLS, log)
	// ADR-20261122132055 §2, §4: pause captures and volume backups a restart
	// left on this node alone reach the shared store.
	go impl.PublishPendingSandboxCaptures(ctx)
	go impl.PublishPendingSandboxVolumeBackups(ctx)
	// ADR-20261118154632: builders on borrowed slots, and vmmd's forced
	// give-back of their memory to tenants.
	borrowedBuilders := vmmdgrpc.NewBorrowedBuilders(builderslots.NewReader(), ops.Registry(), log)
	impl.WithBorrowedBuilders(borrowedBuilders)
	go borrowedBuilders.Run(ctx, func(killCtx context.Context, instance string) error {
		_, _, err := signalAdapter{mgr}.SignalAndKill(killCtx, instance, 9, 0)
		return err
	})
	if store != nil && pool != nil {
		startBorrowedBuilderWatcher(ctx, store, pool, borrowedBuilders, log)
		startSandboxDiskWatcher(ctx, store, pool, jailer, sandboxVolumes, log)
	}
	// ADR-20261022184531: Ping tells schedd whether this vmmd can adopt each
	// configured base generation, so a node that cannot is marked degraded.
	impl.WithBaseGenerationReadiness(vmmdgrpc.NewCachedBaseGenerationReadiness(
		baseGenerationReadinessCheck(storageBackend, baseGenerations)))
	// ADR-20261110210000 slice 3i: sealed edge-rule request headers open
	// here, for this node's instances, through the control plane's secretd.
	edgeHeaderSecrets, closeEdgeHeaderSecrets, err := edgeHeaderSecretOpenerFromEnv(ctx, os.Getenv, mgr.InstanceAppID, log)
	if err != nil {
		return err
	}
	defer closeEdgeHeaderSecrets()
	if edgeHeaderSecrets != nil {
		impl.WithEdgeHeaderSecrets(edgeHeaderSecrets)
		// ADR-20261206150000 §5: forwards issue fetch-mode tickets and the
		// guest metadata receiver redeems them, through the same secretd.
		if opener, ok := edgeHeaderSecrets.(vmmdgrpc.ConsumerCredentialOpener); ok {
			tickets := vmmdgrpc.NewConsumerCredentialTickets()
			impl.WithConsumerCredentialTickets(tickets)
			runtimeConfigRecv.WithConsumerCredentials(tickets, opener)
		}
	}
	if err := vmmdgrpc.FenceStaleStreamBridges(ctx); err != nil {
		return fmt.Errorf("vmmd: fence previous HTTP forwarding owner: %w", err)
	}
	if cfg.AdoptRunningVMs {
		// Every guest receiver is registered and configured by now, and the
		// report is not served yet.
		if adoptionReport != nil {
			opened, refused, err := mgr.OpenAdoptedGuestChannels(ctx, adoptionReport.Verdicts)
			if err != nil {
				return fmt.Errorf("vmmd: open adopted guest channels: %w", err)
			}
			logOpened := log.Info
			if refused > 0 {
				logOpened = log.Error
			}
			logOpened("vmmd: adopted guest channels opened", "opened", opened, "refused", refused)
		}
		impl.WithAdoptionReport(adoptionReport)
		// Before serving: an adopted session waits detached for its owner's
		// reattach, which its first stream to this vmmd is.
		impl.AdoptSandboxes(ctx)
	}
	// After the adoption, which keeps no VM whose volume still loads, and
	// before the first session is served (ADR-20261227150000).
	startSandboxVolumeLoads(sandboxVolumes, storageBackend, fdStore, cfg.SandboxVolumeLazyLoad, ops, log)
	// ADR-20261209094558 §2.4: named volume read copies the last process
	// left are removed before any session can take one, and after the VMs of
	// those still loading ended: their load records go with them.
	impl.RemoveStaleNamedVolumeReads()
	// After the adoption, which claims the volumes of the VMs it keeps.
	go impl.RunSandboxVolumeReclaim(ctx)
	go sweepJobVolumes(ctx, mgr, log)
	// Bridge units (connection-survival ADR 1c): keep the adopted instances'
	// proven ones, stop the rest; leave them running at a planned stop
	// whose successor adopts the guests.
	impl.WithInstanceBridgeHandoff(cfg.AdoptRunningVMs && cfg.AdoptionRecord)
	// Quiet pause through the bridges' gates (connection-survival ADR P1d
	// slice 2): nil unless FAAS_INSTANCE_BRIDGE_GATE=1. Set before the
	// reconcile so adopted bridges get their resume watchers.
	if gate := impl.InstanceBridgeGate(); gate != nil {
		mgr.SetQuietBridgeGate(gate)
		log.Info("vmmd: quiet pause uses instance bridge gates (connection-survival ADR P1d)")
	}
	impl.ReconcileInstanceBridgeUnits(ctx)
	// Bridge activity counters in shadow (connection-survival ADR P1d):
	// returns at once unless FAAS_INSTANCE_BRIDGE_CONTROL=1. The counter goes
	// on the ops registry: /metrics serves only vmmd's own registries. It is
	// diagnostic only, so a failure is logged rather than stopping vmmd.
	if err := vmmdgrpc.RegisterInstanceBridgeMetrics(ops.Registry()); err != nil {
		log.Warn("vmmd: instance bridge activity metric not registered", "err", err)
	}
	go impl.RunInstanceBridgeActivityShadow(ctx)
	// The bridge registry forwardd will read (connection-survival ADR P1d
	// slice 4): returns at once unless FAAS_INSTANCE_BRIDGE_REGISTRY=1.
	go impl.RunInstanceBridgeRegistry(ctx)
	if err := enableDatabaseVMs(ctx, impl, cfg.DatabaseVMs, mgr.JailLeases(), log); err != nil {
		return err
	}
	// issue #517 / PR-C / ADR-064 — wire the wake-timeline fan-out
	// on the gRPC server. vmmd is the source for the corroborating wake.boot_observed event at the
	// gRPC server boundary and the canonical emit site for wake.readiness_200
	// (the first 2xx probe). nil events opts out (legacy default-
	// local path).
	if store != nil {
		impl.WithEvents(events.NewPlatform("vmmd", store, log, ops, nil))
		impl.WithMigrationStore(store)
		// ADR-20261220090000 §5: a dedicated sandbox egress address is
		// routed only when the inventory names it the account's on this node.
		if inventory, ok := store.(state.SandboxStaticEgressStore); ok && nodeID != "" {
			impl.WithDedicatedEgressCheck(dedicatedEgressCheck(inventory, nodeID))
		}
		if parks, ok := store.(state.OperatorParkStore); ok {
			impl.WithOperatorParkStore(parks, qualificationNodeID)
		}
		if restarts, ok := store.(state.OperatorRestartStore); ok {
			impl.WithOperatorRestartStore(restarts, qualificationNodeID)
		}
		if authority, ok := store.(state.ManagedPostgresDrainAuthority); ok {
			impl.WithManagedPostgresDrainAuthority(authority)
		}
	}
	impl.Register(gsrv)
	localData := newLocalDataSocket(ctx, cfg.LocalDataSocket, api.VmmdLocalDataSocket, cfg.OwnerUser, impl.Register, log)
	defer func() {
		if err := impl.Close(context.WithoutCancel(ctx)); err != nil {
			log.Warn("vmmd: stream bridge cleanup during shutdown failed", "err", err)
		}
	}()

	// Optional /metrics endpoint.
	var httpSrv *http.Server
	if cfg.MetricsAddr != "" {
		// Issue #2350: sample compute-host journal pressure and remaining
		// networkd-dispatcher errors out of band. vmmd's endpoint is already
		// discovered per active compute node, so these host signals reach the
		// control-plane Prometheus without exposing node_exporter on a new port.
		hostMetrics := newHostJournalMetrics(ops.Registry(), nil, nil)
		go hostMetrics.runSampler(ctx, log)
		registerJailTmpfsMetrics(ops.Registry(), fcvm.JailChrootBase, nil)
		fcvm.RegisterAppResourceMetrics(ops.Registry(), mgr, identityNodeID)
		mux := newMetricsMux(ops, cbm, frm, wpm, dsm)
		if identitySigner != nil {
			mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "public, max-age=300")
				_ = json.NewEncoder(w).Encode(identitySigner.JWKS())
			})
		}
		// Issue #571 PR-A2: /healthz + /readyz on the metrics mux
		// (operator-side, loopback-only) for the LB scrape and
		// on-box monitoring. Source of truth is the same
		// BuildReadinessProbe wired at the deps.listen site
		// above — single source between /readyz body and the
		// daemon_ready gauge (issue #586 / ADR-129).
		wire.ControlMuxLite(mux, vmmdProbe.ReadyFunc(), vmmdProbe.ReasonFunc())
		// ADR-122: apply the canonical metrics-listener shape —
		// RT/WT/IT/MHB from cfg.MetricsListener (cfg → constant
		// fallback). ReadHeaderTimeout=10s stays from before ADR-122.
		readTimeout, writeTimeout, idleTimeout, maxHeaderBytes := cfg.MetricsListener()
		httpSrv = &http.Server{
			Addr:              cfg.MetricsAddr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second, // match schedd; guards the metrics endpoint against Slowloris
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

	// vmmd restart adoption ADR §4: the root-only admin socket a release's
	// adoption-check and adoption-report commands use. Optional: without it
	// a release drains, as before.
	var adminSrv *grpc.Server
	if resourceJournal != nil && deps.adminSocket != "" {
		if adminLis, err := vmmdgrpc.ListenAdoptionAdmin(deps.adminSocket); err != nil {
			log.Warn("vmmd: adoption admin socket unavailable; releases will drain", "path", deps.adminSocket, "err", err)
		} else {
			adminSrv = grpc.NewServer()
			vmmdpb.RegisterVmmdServer(adminSrv, vmmdgrpc.NewAdoptionAdmin(impl))
			go func() { _ = adminSrv.Serve(adminLis) }()
		}
	}

	serveErr := make(chan error, 1)
	go func() {
		log.Info("grpc listening", "addr", listenTarget, "service", vmmdpb.Vmmd_ServiceDesc.ServiceName)
		// Flip the gRPC bound signal immediately before
		// gsrv.Serve so /readyz reflects "the gRPC server is
		// actually running" — not merely "the unix socket is
		// bound" (PR #1091 review Finding 5).
		grpcBound.MarkBound()
		serveErr <- gsrv.Serve(lis)
	}()
	localData.serve(log)
	if adoptionReport != nil {
		endRestartNotice(ctx, store, adoptionReport.NodeID, log)
	}
	if failureReports != nil {
		failureReports.Start(ctx)
	}

	// PR-E egress-deny counter poll adapter. Reads `nft list counters`
	// every EgressPollInterval (15 s by default) and emits the per-CIDR
	// delta as <daemon>_egress_deny_total{cidr,family}. Tests inject
	// startEgressPoll to skip the loop or capture the seam args; nil
	// means "start the production goroutine". The interval is
	// parameterised so a unit test can drive the loop at sub-second
	// cadence (see cmd/vmmd/poller_test.go::TestRunEgressPoll_DeltaOnSecondTick).
	interval := EgressPollInterval
	if deps.egressPollInterval != nil {
		interval = *deps.egressPollInterval
	}
	pop := deps.popCounters
	if pop == nil {
		pop = netns.PopCounters
	}
	if deps.startEgressPoll != nil {
		deps.startEgressPoll(ctx, ops, pop, interval, log)
	} else {
		go runEgressPoll(ctx, ops, pop, interval, log)
	}
	// C1: the global poll above preserves the existing per-CIDR series;
	// this companion loop reads each live namespace so those same counters
	// can be attributed to an app and rolled up by deny class.
	popInstance := deps.popInstanceCounters
	if popInstance == nil {
		popInstance = netns.PopCountersInNetns
	}
	go runEgressDeniedPoll(ctx, mgr, ops, popInstance, interval, log)
	// ADR-371: persist each instance's new egress destinations so an
	// abuse report about this node's address can be traced to a tenant.
	if flowStore, ok := store.(state.EgressFlowLogStore); ok && store != nil {
		go runEgressFlowLog(ctx, mgr, flowStore, cfg.ComputeNode.NodeName, nil, nil, ops, interval, log)
	}

	// CPU sample loop (issue #279 / PR-B): drives the cpustats
	// cache at 250 ms cadence — half the schedd poller's
	// 200 ms so a fresh rate is always ready when schedd dials
	// Stats. 250 ms matches the spike-capture window the
	// cgroupstats metal test was written against
	// (pkg/sched/instancestats/poller_metal_test.go:153). On
	// non-Linux hosts cgroupstats.Sample returns ok=false; the
	// loop is a no-op there, leaving cpuCache cold.
	go runCPUSampleLoop(ctx, cpuCache, log)
	// Network egress poll loop (ADR-046, step 7): reads
	// /sys/class/net/<vethHost>/statistics/rx_bytes for every
	// live instance on a 250 ms tick and feeds netstats.Cache.
	// The schedd poller pulls the value via Stats at its own
	// 200 ms cadence; meterd's sampler appends to
	// usage_minutes.net_tx_bytes additively per minute.
	go runNetworkEgressPoll(ctx, mgr, netCache, ops, nil, nil, nil, 0, log)
	notifyStop := daemonunit.NotifyReadyWhen(ctx, vmmdProbe.ReadyFunc())
	defer notifyStop()
	defer wire.StartWatchdog(ctx, liveness, ops, log)()

	// Tier A5 (ADR-066) live-migration lease sweeper. Drops
	// tracker entries whose lease has expired so a dead vmmd's
	// orphaned leases don't leak memory across long-running
	// processes. Started unconditionally — the tracker is
	// empty in non-migration vmmds and listExpired returns
	// an empty slice fast.
	go impl.LeaseExpiryLoop(ctx)

	// ADR-025 axis 5: vmmd publishes live capacity (live_count,
	// leased_count, used_mb, ram_headroom_mb, vcpu_busy) to
	// schedd on a 1 s cadence. The publisher only runs on the
	// multi-node path (NodeName set, nodeID non-empty). The
	// single-box default-local vmmd skips the loop entirely,
	// preserving backward compatibility (ADR-005 cold-boot).
	//
	// residentFn is the leakcheck seam — leakcheck.ResidentBytes
	// on Linux, nil on non-Linux dev boxes (the chooser then
	// falls back to the store sum).
	if nodeID != "" && deps.scheddTarget != "" {
		interval := CapacityInterval
		if deps.capacityInterval != nil {
			interval = *deps.capacityInterval
		}
		resident := deps.residentFn
		if resident == nil {
			resident = leakcheckResidentBytes
		}
		// Slice-3 (ADR-053): the signing key + key_id were
		// loaded at registerComputeNodeKey above so the
		// compute_node_keys row could be written in the same
		// scope as the compute_nodes row. Reuse the values
		// here for the publisher wiring; do not reload — the
		// file is mode 0400 root:root and reading it twice
		// doubles the TOCTOU surface for no benefit (the F4
		// pin is the open-fd mode check, not the count of
		// loads). The nil/empty log lines emitted by
		// registerComputeNodeKey already explain the
		// pre-slice-3 posture; the publisher's hot path only
		// cares about the key bytes + the key_id string.
		if deps.startCapacityPublish != nil {
			deps.startCapacityPublish(ctx, mgr, nodeID, cfg.ComputeNode, deps.scheddTarget, deps.scheddClientTLS, interval, resident, nodeKey, nodeKeyID, log)
		} else {
			stats := capacityTelemetryGuard(mgr, nodeID, telemetryReader(func(statsCtx context.Context) (*vmmdpb.StatsResponse, error) {
				return impl.Stats(statsCtx, &vmmdpb.StatsRequest{})
			}), ops, log)
			go runCapacityPublish(ctx, mgr, nodeID, cfg.ComputeNode, deps.scheddTarget, deps.scheddClientTLS, interval, resident, nodeKey, nodeKeyID, log, stats)
		}
		log.Info("vmmd: capacity publisher wired", "node_id", nodeID, "target", deps.scheddTarget, "interval", interval.String())
	}

	// ADR-055 / Tier 1 Phase 4: the per-host egress policy watcher.
	// Subscribes to `egress_policy_changed` pg_notify and re-renders
	// the host nftables ruleset on every notification. Gated on
	// nodeID (the multi-node path) so single-box default-local vmmd
	// does NOT observe the channel — the legacy single-box install
	// has no compute_nodes row, no platform-wide migration runner,
	// and the operator's working contract is `make bootstrap` which
	// already drops the policy file into place. The watcher is the
	// multi-box hot-reload path.
	//
	// Runtime policy files live below /run/faas, which is already the
	// vmmd unit's writable runtime directory. ProtectSystem=strict makes
	// /tmp and /etc read-only for this service; the former hard-coded
	// /tmp staging path therefore prevented every live SMTP/egress policy
	// refresh before nft was even invoked. The boot-time baseline remains
	// /etc/nftables.conf; runtime refreshes validate and load the complete
	// rendered ruleset from /run/faas/nftables.conf.
	// Construct the watcher on every host so Manager cache mutations can
	// use it as the HostRenderer seam. Only the pg_notify drain loop is
	// gated on nodeID; default-local still needs live policy writes when a
	// Hobby app changes its SMTP destination allowlist.
	const (
		egressStagingDir = "/run/faas/vmmd-egress-staging"
		egressLivePath   = "/run/faas/nftables.conf"
	)
	w := deps.egressWatcher
	if w == nil {
		w = newEgressWatcher(log, egressStagingDir, egressLivePath)
	}
	mgr.SetHostRenderer(w)
	// ADR-20261103163954 §2: the operator's block list on the public entry
	// addresses, re-added after every reload and on a loop.
	var blocks *publicBlockApplier
	if nodeID != "" && len(hostPolicy.PublicEntryAddrs) > 0 {
		blocks = &publicBlockApplier{path: publicBlockListPath, stagingDir: egressStagingDir, nft: w.nft, log: log, now: time.Now}
		w.afterReload = blocks.apply
	}
	if nodeID != "" {
		// A previous vmmd process may have left a runtime ruleset rendered
		// from different host-network values. Apply the deployment-owned
		// policy before accepting any wake or relying on the compute gateway;
		// waiting for a cache mutation or pg_notify event leaves the node
		// unreachable after an otherwise successful rollout.
		if err := applyStartupEgressPolicy(ctx, nodeID, w); err != nil {
			return err
		}
		log.Info("vmmd: startup egress policy applied",
			"public_iface", hostPolicy.PublicIface,
			"masquerade_cidr", hostPolicy.MasqueradeCIDR)
		if deps.startEgressWatcher != nil {
			deps.startEgressWatcher(ctx, log)
		} else {
			go func() {
				if err := w.Run(ctx, pool); err != nil {
					log.Error("vmmd: egress watcher exited", "err", err)
				}
			}()
		}
		log.Info("vmmd: egress watcher wired", "node_id", nodeID, "staging", egressStagingDir, "live", egressLivePath)
		if blocks != nil {
			go blocks.run(ctx, w)
		}
	}

	// Issue #679 / PR-A: install the SIGHUP-driven egress
	// bundle reload. The signal goroutine is serialised against
	// Wake/Park/Destroy via Manager.SetEgressOperatorBundle's
	// internal locking, so concurrent reloads + live-patches
	// cannot corrupt the operator-bundle slice. A failed reload
	// keeps the prior bundle live (best-effort, never blocks
	// signal delivery).
	hupCh, staticHupCh, stopPolicySignals := policyBundleSignals()
	defer stopPolicySignals()
	go watchEgressBundleReload(ctx, mgr, cfg.EgressOperatorAllowlist, log, hupCh)
	// ADR-119 redesign: SIGHUP-driven static egress IP bundle
	// reload. Wired on the same hupCh as the operator-allowlist
	// bundle through a separate signal registration. The watcher
	// (cmd/vmmd/egress_static_ip_bundle.go) reads the operator
	// TOML, installs the bridge aliases, pushes the rules into
	// the host renderer (via netns.SwapActiveHostPolicy), and
	// mirrors the (account_id, customer_ip) tuples into the
	// Postgres gate table the apid PUT path reads.
	//
	// `st` is the same state.Store the rest of the daemon
	// consumes (the apid uses it for the gate read).
	// ADR-20261128090000: the bundle and this node's operator inventory rows
	// feed one grant set, so each replaces only its own part of the aliases.
	staticGrants := newStaticEgressGrantSet(mgr)
	go watchStaticEgressIPBundleReload(ctx, staticGrants, store, cfg.StaticEgressIPBundlePath, log, staticHupCh, nodeID)
	if inventory, ok := store.(staticEgressInventorySource); ok && store != nil {
		var inventoryWake <-chan struct{}
		if pool != nil {
			if notes, listenErr := db.SubscribeWithResync(ctx, pool, []string{db.NotifyStaticEgressAddresses}, log); listenErr != nil {
				log.Warn("vmmd: static egress inventory LISTEN failed; polling only", "err", listenErr)
			} else {
				inventoryWake = coalesceWakes(notes)
			}
		}
		go watchStaticEgressInventory(ctx, staticGrants, inventory, nodeID, inventoryWake, log)
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if cfg.StaticEgressIPBundlePath == "" {
					staticGrants.SetStaticEgressIPAliases(nil) //nolint:contextcheck // The context-free bundle API bounds its kernel repair.
				}
				repairCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				if err := mgr.ReconcilePrivateNetworkServices(repairCtx); err != nil {
					slog.Warn("vmmd: reconcile private services", "err", err)
				}
				cancel()
			}
		}
	}()
	if store != nil {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					repairCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
					if err := mgr.ReconcileStaticEgressPolicies(repairCtx); err != nil {
						slog.Warn("vmmd: reconcile static egress intent", "err", err)
					}
					if cfg.StaticEgressIPBundlePath == "" {
						staticGrants.SetStaticEgressIPAliases(nil) //nolint:contextcheck // Context-free bundle API bounds each kernel repair.
						_ = writeProvisionedStaticEgressIPs(repairCtx, store, nil, log, nodeID)
					}
					cancel()
				}
			}
		}()
	}
	// ADR-052 §5 / PR-E: SIGHUP-driven TLS cert rotation on the
	// same hupCh the egress-bundle reload watches. Reuses the
	// channel — each signal is consumed by both watchers — and
	// uses the best-effort failure posture WatchTLSReload pins
	// (matches watchEgressBundleReload's contract: a malformed
	// cert file does NOT brick the daemon's mTLS leg).
	serverReload := func() (*tls.Config, error) {
		return cfg.LoadServerTLSWithPrefixAndVerifierAndReload(serverVerifier, nil)
	}
	scheddClientReload := func() (*tls.Config, error) {
		return cfg.LoadScheddClientTLSWithPrefixAndVerifierAndReload(scheddVerifier, nil)
	}
	// serverHupCh + scheddHupCh get every SIGHUP (signal.Notify
	// fans the signal out to every registered channel). The
	// single hupCh above is owned by watchEgressBundleReload and
	// is consumed there; the new channels keep the tls reloads
	// independent of that path.
	serverHupCh := make(chan os.Signal, 1)
	signal.Notify(serverHupCh, syscall.SIGHUP)
	defer signal.Stop(serverHupCh)
	scheddClientHupCh := make(chan os.Signal, 1)
	signal.Notify(scheddClientHupCh, syscall.SIGHUP)
	defer signal.Stop(scheddClientHupCh)
	go wire.WatchTLSReload(ctx, log, serverHupCh, serverRotator, serverReload)
	go wire.WatchTLSReload(ctx, log, scheddClientHupCh, scheddClientRotator, scheddClientReload)

	// Heartbeat retains the §6.2 leak signal (live + leased must be 0 when idle).
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
heartbeat:
	for {
		select {
		case <-ctx.Done():
			log.Info("draining", "live", mgr.LiveCount())
			break heartbeat
		case <-tick.C:
			log.Debug("heartbeat", "live", mgr.LiveCount(), "leased", mgr.LeasedCount())
		case err := <-serveErr:
			if err != nil {
				return err
			}
		}
	}

	// Graceful shutdown — 5s deadline; M2 schedd may be holding a Connect
	// we don't want to drop before its replacement lease is acquired.
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// ADR-20261122132055 §7: sandbox sessions the successor does not adopt
	// are evacuated: their owners pause persistent ones (kept on this node)
	// and end the others while vmmd still serves their streams. With
	// adopt_sandbox_sessions, adoptable ones are handed off first (below).
	// Code runs end first: no successor adopts them, and a guest's lookups
	// need this vmmd (ADR-171 amendment 16). The planned-restart notice goes
	// out before all of it and is kept up until the stop, so wakes meanwhile
	// are retried.
	var announce func()
	if cfg.AdoptRunningVMs && adoptionReport != nil {
		//nolint:contextcheck // the caller ctx is already done; the notice is shutdown work.
		announce = func() { announceRestart(context.WithoutCancel(ctx), store, adoptionReport.NodeID, log) }
	}
	//nolint:contextcheck // the caller ctx is already done; this is shutdown work.
	impl.SettleBeforeStop(context.WithoutCancel(ctx), announce, log)
	// Streams the stop cuts from here on end their VMs, and VMs kept for a
	// reattach are destroyed: the successor adopts only the sessions handed
	// off above, which this must therefore follow (HandOffSandboxes takes
	// them out of the detached set and detachSandbox keeps them).
	//nolint:contextcheck // the caller ctx is already done; this is shutdown work.
	impl.StopDetachingSandboxes(context.WithoutCancel(ctx))
	localDataStopped := localData.stop(cfg.AdoptRunningVMs, log)
	stopGRPC(gsrv, cfg.AdoptRunningVMs, log)
	<-localDataStopped
	// The successor adopts from the journal: write what the last RPCs changed.
	mgr.FlushAdoptionRecords()
	if adminSrv != nil {
		adminSrv.Stop()
	}
	if httpSrv != nil {
		//nolint:contextcheck // shutdown context must outlive caller ctx (which is already Done); detached from caller per gRPC + net/http contract.
		_ = httpSrv.Shutdown(stopCtx)
	}
	_ = lis.Close()
	// Advisory gRPC client holds the dial to /run/faas/apid.sock
	// open for ~30s of keepalive if we don't close it explicitly.
	// Idempotent at the gRPC layer (pkg/vmmdgrpc uses sync.Once).
	if advisoryCli != nil {
		_ = advisoryCli.Close()
	}
	return nil
}

// loadOrGenerateHostIdentity implements the G2 host-key lifecycle:
//
//  1. Try LoadHostKey(path).
//  2. On ErrHostKeyNotFound (first boot) → GenerateAndSaveHostKey(path).
//  3. Always WriteRecipientFile(pubPath, id) so apid / builderd have
//     a fresh public recipient to seal against on every startup.
//
// Returns the identity plus the resolved paths so the caller can log
// them. Extracted so tests can drive the lifecycle without booting
// the full gRPC + listener stack.
func loadOrGenerateHostIdentity(deps runDeps, keyPath, pubPath string) (*agekey.Identity, string, string, error) {
	id, err := deps.loadHostKey(keyPath)
	if errors.Is(err, secretbox.ErrHostKeyNotFound) {
		id, err = deps.genAndSaveKey(keyPath)
	}
	if err != nil {
		return nil, keyPath, pubPath, fmt.Errorf("vmmd: host key (%s): %w", keyPath, err)
	}
	if err := deps.writeRecipient(pubPath, id); err != nil {
		return nil, keyPath, pubPath, fmt.Errorf("vmmd: write recipient (%s): %w", pubPath, err)
	}
	return id, keyPath, pubPath, nil
}

// loadHostIdentities loads the multi-identity unseal set for the
// Manager (issue #316 / ADR-057). During the 30-day rotation
// overlap window the operator renames host.age → host.age.previous
// and drops a new host.age; this helper returns the slice
// [current, previous] so the Manager can pass it to
// secretbox.OpenMulti and unseal envelopes sealed under either
// key. Outside the overlap window the slice has length 1 (just
// the current identity) — same shape as SetHostIdentity(id)
// modulo a slice allocation.
//
// The dir is the parent of the canonical host.age file
// (e.g. /etc/faas/secrets for the production install). vmmd
// derives the dir from the FAAS_HOST_KEY_PATH the boot-time
// loadOrGenerateHostIdentity call already validated, so this
// helper does not need a separate env-var lookup.
func loadHostIdentities(deps runDeps, dir string) ([]*agekey.Identity, error) {
	ids, err := deps.loadHostKeys(dir)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("vmmd: loadHostKeys(%q) returned empty slice", dir)
	}
	return ids, nil
}
