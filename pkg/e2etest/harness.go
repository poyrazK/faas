// Package e2etest — harness helpers for the M5 acceptance tests in cmd/e2e.
//
// The harness boots every daemon as a real subprocess, each on its own port /
// unix socket inside a t.TempDir(), against one pgtest schema. Tests drive the
// production HTTP / gRPC / pg_notify surface — never the in-process types —
// so the integration is the same code path customers exercise.
//
// Why subprocesses (not in-process wiring):
//
//   - cmd/apid, cmd/schedd, cmd/imaged, cmd/gatewayd-internal, cmd/vmmd, cmd/meterd
//     are all package main; Go forbids importing them as libraries, so the
//     only way to drive the real listener lifecycle is `go build` + `exec.Cmd`.
//   - This matches the EX44 / Lima deployment: every daemon is its own
//     process. If a test passes here, the wire is the same.
//
// Build-tag splits in cmd/e2e:
//
//   - quota_e2e_test.go            (no tag)        boots apid only; CI-safe.
//   - meterd_quota_e2e_test.go     (no tag)        boots apid + schedd +
//     meterd for the M7 "park within one tick" gate (issue #52).
//   - deploy_wake_metal_test.go    //go:build metal boots apid + schedd +
//     imaged + vmmd + gatewayd-internal.
//     Needs /dev/kvm and root.
//
// Per-daemon configuration:
//
//   - apid        env    FAAS_APID_LISTEN=127.0.0.1:<port>
//   - gatewayd-internal    env    FAAS_GATEWAY_LISTEN=127.0.0.1:<port>
//     FAAS_SCHEDD_SOCKET=<tmp>/schedd.sock
//     FAAS_APPS_DOMAIN=<test domain>
//   - imaged      env    FAAS_GUEST_INIT=<repo>/guest/init  (or empty)
//     FAAS_APPS_ROOT=<tmp>/apps
//     FAAS_OCI_INSECURE=1                  (test-only)
//   - schedd      toml   socket_path / vmmd_socket
//   - vmmd        toml   socket_path / kernel_path (metal tag only)
//   - builderd    toml   vmmd_socket / cache_dir / builder_base /
//     build_drive_dir / build_export_dir (issue #57 M6 e2e)
//
// FAAS_OCI_INSECURE swaps imaged's egress-guarded http.Client for a plain one
// so the fakeregistry on 127.0.0.1 is reachable. The guard denies loopback by
// design; this knob is for tests only (the WARN log makes that obvious).
//
// FAAS_SKIP_SOCKET_GROUP is set by the harness on every daemon so the
// shared unix socket (schedd.sock, vmmd.sock) binds even when the test
// host has no `faas` group. Production deploys always have the group —
// the ansible role creates it at bootstrap — so this knob is test-only.
// Without it, schedd errors with "wire: lookup gid for \"faas\": group:
// unknown group faas" on CI runners and dev Macs (issue #52 PR #59).
package e2etest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cosign"
	"github.com/onebox-faas/faas/pkg/daemonunitspec"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/logarchive"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/state"
)

// Harness owns one booted set of daemons + the shared PG pool. Stop() is
// registered via t.Cleanup so an assertion failure still tears everything down.
//
// Fields are exported for test consumption: H.APIDURL, H.GatewayURL, H.Pool.
type Harness struct {
	// grants is the store-grants world (StorageGrantsEnv), nil when off.
	grants     *storageGrants
	T          *testing.T
	Pool       *pgxpool.Pool
	TmpDir     string
	BinDir     string
	SockDir    string // short-path unix-socket directory (see Start comment)
	APIDURL    string
	ScheddSock string
	VMMDPath   string
	VMMDSock   string
	// RealtimeSock is realtimed's socket when the harness boots it.
	RealtimeSock string
	// VMMDMetricsURL is vmmd's /metrics endpoint, set only when the test
	// starts the harness with VMMDMetrics.
	VMMDMetricsURL string

	// startedAt bounds which guest consoles belong to this harness: only files
	// modified after it are dumped on failure (see DumpLogs).
	startedAt time.Time
	// SignKeyPath is the PRIVATE half of the cosign keypair whose public half
	// schedd verifies with. imaged must sign with this exact key; see
	// writeScheddSignPub.
	SignKeyPath string
	// signPubPath is the public half written by ensureSignPub. apid gets it
	// too, so its rollback precheck verifies the same signatures schedd does.
	signPubPath string
	// GatewayURL addresses gatewayd-internal directly. Prefer EdgeURL for a
	// customer-shaped request; reach for this only when a test is
	// deliberately bypassing the public hop.
	GatewayURL              string
	GatewayControlURL       string // /metrics + /healthz, loopback only
	GatewayPublicURL        string
	GatewayPublicControlURL string
	// ScheddMetricsURL is schedd's loopback /metrics endpoint. The canary
	// circuit breaker reads its liveness and OOM counters (ADR-1446).
	ScheddMetricsURL string
	// gatewayPublicAddr and gatewayControlAddr are reserved before schedd
	// starts so its RPS scale-up scraper can be pointed at the real
	// gatewayd-internal control listener. Keeping the addresses on the
	// harness also lets startGatewayd bind the exact ports named in the
	// schedd config instead of silently falling back to another pair.
	gatewayPublicAddr  string
	gatewayControlAddr string
	// Keep the gateway ports held between configuration and daemon startup.
	// freeTCPAddr closes its probe immediately, leaving a long race while the
	// harness boots apid and schedd before gatewayd (notably on CI).
	gatewayPublicReservation  net.Listener
	gatewayControlReservation net.Listener
	// RecoveryHMACKeyHex is a per-test 64-char hex string (32 bytes
	// when decoded) that the harness injects as FAAS_MFA_RECOVERY_HMAC_KEY
	// into every daemon's environment. Required because apid's
	// recovery-hmac loader (cmd/apid/main.go:loadOrGenerateRecoveryHMACKey)
	// REFUSES to boot without a key — there is no zero-key Warn fallback
	// like audit-hmac has. Tests that don't read recovery codes still
	// need a key wired or apid exits at boot with a recoverable-error
	// log line and the harness's waitTCP() times out. Populated in
	// Start / StartWithEnv; empty in tests that build their own
	// harness struct directly (which then must set it themselves or
	// accept the boot refusal).
	RecoveryHMACKeyHex string
	// HostHMACKeyPath is a per-test filesystem path to a 32-byte
	// file (mode 0o400) that apid loads via
	// FAAS_HOST_HMAC_KEY_PATH at startup (ADR-117 PR-C). apid
	// REFUSES to boot without this — see the rationale at
	// cmd/apid/main.go::loadHostHMACKey. The file is fresh per
	// test (crypto/rand) so two parallel tests don't share a
	// key, and so a leaked key from one test's debug output is
	// useless for the next test's value_hash discriminator. Path
	// populated in Start / StartWithEnv; tests that build their
	// own harness struct must set it themselves.
	HostHMACKeyPath string
	// Agent run daemons (agents.go); empty unless booted.
	AgentDaemons AgentDaemons
	ImagedTmp    string // FAAS_APPS_ROOT
	BuilderdCfg  string // FAAS_BUILDERD_CONFIG path (issue #57 M6 e2e)

	// Per-daemon state. nil for a daemon not started (e.g. quota test skips
	// the metal-only daemons).
	procs []*exec.Cmd
	// Controlled fault stops remain reaped until their explicit restart.
	expectedStops map[*exec.Cmd]bool
	// scheddEnv/config retain the launch recipe so metal acceptance tests can
	// fault-inject a schedd restart without reaching into this package's
	// private process list.
	scheddEnv        []string
	scheddConfigPath string
	vmmdLaunchEnv    []string
	// vmmdConfigPath is the vmmd.toml the harness wrote.
	vmmdConfigPath string
	// vmmdJournalDir is vmmd's resource journal directory.
	vmmdJournalDir string
	// nativeRuntimeSnapshotRoot is vmmd's private tree for native runtime
	// snapshots when the run enables them (ADR 20261022184951 amendment 1).
	nativeRuntimeSnapshotRoot string

	// retired are daemons PlannedRestartVMMD replaced; DumpLogs still
	// prints them.
	retired []*exec.Cmd
	// agentdMetricsAddr is where agentd serves /metrics.
	agentdMetricsAddr string
	// apidEnv/listen/socket retain the launch recipe for restart durability
	// tests that exercise persistent control-plane state across apid lifetimes.
	apidEnv              []string
	apidListen           string
	requestTelemetrySock string
	// meterdBin/meterdEnv retain meterd's launch recipe for RestartMeterd.
	meterdBin string
	meterdEnv []string
	// killed holds daemons stopped on purpose by KillAPID or KillSchedd.
	killed map[*exec.Cmd]bool
}

func (h *Harness) markKilled(proc *exec.Cmd) {
	if h.killed == nil {
		h.killed = map[*exec.Cmd]bool{}
	}
	h.killed[proc] = true
}

// currentHarness points at the most recently booted Harness. Used by
// dumpProcs (called from waitUnix on timeout) to flush the live daemon
// stdout/stderr to the test log so a CI failure has the daemon's last
// words to bisect with. Single-active-harness is the only supported
// shape — cmd/e2e runs one test at a time per package. Set/cleared in
// Start + StartWithEnv.
var currentHarness *Harness

// snapshotProcs returns the active harness's running procs, or nil. Used
// by dumpProcs to keep waitUnix timeout debug logs self-contained.
func snapshotProcs() []*exec.Cmd {
	if currentHarness == nil {
		return nil
	}
	return currentHarness.procs
}

// Start brings up `which` daemons and wires readiness. Optional extraEnv
// entries are appended to the selected daemons' explicit test environment;
// the harness never inherits the caller's full environment. Each daemon
// subprocess runs in its own goroutine draining stdout/stderr to a per-daemon
// buffer (logged on teardown so a flaky failure has the daemon's last words).
func Start(t *testing.T, pool *pgxpool.Pool, which Which, extraEnv ...string) *Harness {
	t.Helper()
	return StartWithAPIDEnv(t, pool, which, nil, extraEnv...)
}

// StartWithAPIDEnv confines provider proxies, trust roots and OAuth keys to
// apid. Builder and image downloads retain their own normal transport trust.
// APID restarts reuse the same scoped launch environment.
func StartWithAPIDEnv(t *testing.T, pool *pgxpool.Pool, which Which, apidOnlyEnv []string, extraEnv ...string) *Harness {
	t.Helper()

	tmp := harnessTempDir(t)
	// Daemon binaries are built once per process and shared across tests;
	// see EnsureSharedBinaries for why this is not under t.TempDir().
	bin := buildBinaries(t)
	appsRoot := filepath.Join(tmp, "apps")
	if err := os.MkdirAll(appsRoot, 0o755); err != nil {
		t.Fatalf("e2etest: mkdir apps: %v", err)
	}
	// imaged, schedd's signature verifier and vmmd must resolve the same
	// app artifacts. Keep explicit caller overrides last, as for other env.
	extraEnv = append([]string{"FAAS_APPS_ROOT=" + appsRoot}, extraEnv...)
	extraEnv = append(internalSvcKeyEnv(t, tmp, extraEnv), extraEnv...)

	// Socket dir lives outside t.TempDir() because macOS's t.TempDir() is
	// under /var/folders/.../T/<random> and a test name + random suffix
	// can exceed sun_path's 104-byte cap. /tmp is short and stable on
	// every runner; we own the directory exclusively so cleanup is just
	// an os.RemoveAll (registered via t.Cleanup).
	sockDir := newHarnessSocketDir(t)

	h := &Harness{T: t, Pool: pool, TmpDir: tmp, BinDir: bin, ImagedTmp: appsRoot, SockDir: sockDir, RecoveryHMACKeyHex: newRecoveryHMACKeyHex(t), HostHMACKeyPath: newHostHMACKeyFile(t, tmp)}
	currentHarness = h
	// Stop is registered with t.Cleanup only once every daemon is up. A
	// t.Fatal part-way through (a daemon that never listens or subscribes)
	// must not leave the daemons already started running on the host.
	booted := false
	defer func() {
		if !booted {
			h.stop()
		}
	}()
	if which&Gatewayd != 0 {
		reserveGatewayAddresses(t, h)
		// APID starts first, but its probes must target this reserved control
		// port rather than another gateway's default localhost listener.
		extraEnv = append([]string{"FAAS_GATEWAYD_CONTROL_URL=http://" + h.gatewayControlAddr}, extraEnv...)
		t.Cleanup(h.releaseGatewayAddressReservations)
	}
	if which&GatewaySynthStub != 0 {
		startGatewaySynthStub(t, h)
	}
	// The agent daemons' keys and sockets are fixed before apid and vmmd
	// boot: apid seals with the fleet recipient and serves githubd's bridge,
	// and vmmd mints relay identities and dials outboundd's relay.
	extraEnv = append(prepareAgentDaemons(t, h, which), extraEnv...)
	h.startedAt = time.Now()

	// DB URL — pgtest opened the test pool with search_path=<schema>,public.
	// The daemon subprocess must use the SAME schema so its reads/writes
	// land where the test seeded rows. Append search_path as a connection
	// option (pgx accepts it both in DSN and via RuntimeParams).
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres:///faas?host=/run/postgresql&user=faas"
	}
	dbURL = daemonDSN(dbURL, pool)

	// Block until the schema is at the current migration target. The
	// meterd subprocess (issue #52) reads accounts on its first tick and
	// would otherwise race the migration — see cmd-e2e-schedd-migration-race.
	// See e2eMigrationTarget for the head value and the bump rationale.
	pgtest.WaitForMigration(t, pool, e2eMigrationTarget, 30*time.Second)

	if StorageGrantsRequested() {
		h.startStorageGrants(t, bin, dbURL)
		t.Cleanup(func() { h.checkStorageGrants(t) })
	}

	// apid's rollback precheck verifies the signatures schedd does, so it
	// gets the same key when schedd runs. This only writes the key: schedd
	// itself still starts after vmmd (TestStart_BootsVMMDBeforeSchedd).
	scheddVerifies := which&Schedd != 0
	extraEnv = h.prepareRealtimed(which, extraEnv)
	if which&APID != 0 {
		if scheddVerifies {
			h.ensureSignPub(t)
		}
		startAPID(t, h, bin, dbURL, append(append([]string(nil), extraEnv...), apidOnlyEnv...)...)
	}
	if which&Realtimed != 0 {
		startRealtimed(t, h, bin, extraEnv)
	}

	// Both socket paths are fixed up front: vmmd's env carries schedd's target
	// and schedd's config carries vmmd's socket, whichever boots first.
	if h.ScheddSock == "" {
		h.ScheddSock = filepath.Join(h.SockDir, "schedd.sock")
	}
	if h.VMMDSock == "" {
		h.VMMDSock = os.Getenv("FAAS_E2E_VMMD_SOCKET")
	}
	if h.VMMDSock == "" {
		h.VMMDSock = filepath.Join(h.SockDir, "vmmd.sock")
	}

	// vmmd boots BEFORE schedd. schedd's heartbeat dials compute_nodes.
	// target_url — the vmmd socket — on its very first tick, and one failed
	// dial marks the node unavailable for 30s and out of placement. With
	// schedd first, that dial raced vmmd's own startup: in smoke run
	// 35157946150 the first ping fired 48ms before vmmd had even logged its
	// config, ENOENT on the socket, and every wake in the test then failed
	// with "no active compute_node fits ... across 0 candidates". vmmd's
	// outbound side (capacity publish to schedd) retries with backoff, so it
	// tolerates schedd arriving later; the reverse is not true.
	if which&VMMD != 0 {
		// Metal-only path. Caller is responsible for ensuring /dev/kvm + root.
		sockPath := h.VMMDSock
		if sockPath == "" {
			sockPath = filepath.Join(h.SockDir, "vmmd.sock")
			h.VMMDSock = sockPath
		}
		cfgPath := filepath.Join(tmp, "vmmd.toml")
		// FAAS_TEST_KERNEL matches the convention used by pkg/fcvm/manager_metal_test.go.
		kernelPath := os.Getenv("FAAS_TEST_KERNEL")
		if kernelPath == "" {
			kernelPath = "/srv/fc/base/vmlinux-6.1"
		}
		cfg := fmt.Sprintf(
			`socket_path = %q
owner_user = %q
kernel_path = %q
resource_journal_dir = %q
failure_report_dir = %q
`,
			sockPath, "root", kernelPath, filepath.Join(tmp, "vmmd-resources"), filepath.Join(tmp, "vmmd-failures"),
		)
		h.vmmdJournalDir = filepath.Join(tmp, "vmmd-resources")
		if dir := os.Getenv("FAAS_VMMD_RESOURCE_JOURNAL_DIR"); dir != "" {
			h.vmmdJournalDir = dir // vmmd's environment override wins over the TOML
		}
		if os.Getenv("GREGALE_GITOPS_NATIVE_ACCEPTANCE") == "1" || os.Getenv("FAAS_FINANCIAL_SYSTEM_ACCEPTANCE") == "1" {
			images, publications := filepath.Join(tmp, "native-images"), filepath.Join(tmp, "native-publications")
			for _, path := range []string{images, publications} {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatalf("e2etest: create native ownership root: %v", err)
				}
			}
			// Owner records let a restarted vmmd clean up after the one it
			// replaced (ADR-2026101710 Amendment 1).
			cfg += fmt.Sprintf("native_process_recovery = true\nnative_launch_owner_records = true\nprepared_networks = 0\nnative_image_staging_root = %q\nnative_snapshot_publication_root = %q\n", images, publications)
			// Strict budgets need the native owner; their apps must still park
			// and wake from snapshots (ADR 20261022184951).
			if os.Getenv("FAAS_FINANCIAL_SYSTEM_ACCEPTANCE") == "1" {
				// They publish into a tree only vmmd writes (amendment 1);
				// vmmd refuses a root with group write or other access.
				snapshots := filepath.Join(tmp, "native-snap")
				if err := os.Mkdir(snapshots, 0o750); err != nil {
					t.Fatalf("e2etest: create native runtime snapshot root: %v", err)
				}
				if err := os.Chmod(snapshots, 0o750); err != nil {
					t.Fatalf("e2etest: restrict native runtime snapshot root: %v", err)
				}
				h.nativeRuntimeSnapshotRoot = snapshots
				cfg += fmt.Sprintf("native_runtime_capture = true\nnative_runtime_snapshot_root = %q\n", snapshots)
			}
			if os.Getenv("GREGALE_GITOPS_NATIVE_ACCEPTANCE") == "1" {
				// The native GitOps journey is the qualification capture
				// acceptance (ADR 20261023093000).
				cfg += "native_qualification_capture = true\n"
			}
		}
		if which&VMMDMetrics != 0 {
			addr := freeTCPAddr(t)
			cfg += fmt.Sprintf("metrics_addr = %q\n", addr)
			h.VMMDMetricsURL = "http://" + addr + "/metrics"
		}
		if ca := os.Getenv("FAAS_E2E_SERVICE_HTTPS_CA"); ca != "" {
			cfg += fmt.Sprintf("service_proxy_ca_path = %q\n", ca)
		}
		cfg += os.Getenv(vmmdExtraConfigEnv)
		if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
			t.Fatalf("e2etest: write vmmd.toml: %v", err)
		}
		env := append(vmmdEnv(dbURL, cfgPath, h.ScheddSock), extraEnv...)
		h.vmmdConfigPath = cfgPath
		h.vmmdLaunchEnv = append([]string(nil), env...)
		h.procs = append(h.procs, startProc(t, bin, "vmmd", env))
		// vmmd reconciles netns, jails and its journal before it listens;
		// on a loaded shared acceptance host that took longer than 10s.
		waitUnix(t, sockPath, time.Minute)
	}

	// Start the gateway before imaged when the reference-node acceptance opts
	// into the public API-hosting smoke. imaged needs the gateway origin before
	// it handles snapshot_written; the default path remains unchanged because
	// the smoke is opt-in for metal acceptance only.
	if which&Schedd != 0 {
		sockPath := h.ScheddSock
		vmmdSock := h.VMMDSock
		cfgPath := writeScheddConfig(t, h, tmp, which&(Gatewayd|GatewaySynthStub) != 0)
		signPubPath := h.ensureSignPub(t)
		env := append(testEnvCommon(dbURL),
			"FAAS_SCHEDD_CONFIG="+cfgPath,
			"FAAS_SIGN_PUB="+signPubPath,
			h.nativeRuntimeSnapshotEnv(tmp),
		)
		if h.grants != nil {
			// The control plane decides the nodes' deferred deletes and
			// sweeps jobs/ and sources/ (ADR-20261117190000).
			env = append(env, "FAAS_SCHEDD_OBJECT_GC=1")
		}
		env = append(env, extraEnv...)
		h.scheddConfigPath = cfgPath
		h.scheddEnv = append([]string(nil), env...)
		// Repoint the seeded node before schedd's initial heartbeat. A
		// KVM-free test may already have a fake VMMD listening on the
		// configured socket; even when it does not, keeping the durable
		// target aligned before boot avoids one probe using /run/faas.
		setDefaultLocalScheddTarget(t, pool, sockPath, vmmdSock)
		h.procs = append(h.procs, startProc(t, bin, "schedd", env))
		// 30s tolerates schedd's first-boot db.MigrateUp on a fresh
		// schema — observed 16s on CI's postgres15 service for 12
		// migrations. The metal path reuses the same socket so this
		// ceiling also covers the post-migration cold start.
		waitUnix(t, sockPath, 30*time.Second)
		// Multi-host safety cluster PR-7 (audit F5) removed the
		// legacy FAAS_SCHEDD_SOCKET fallback in
		// pkg/gateway/pgbackend.go:resolveSched; the scheddrouter
		// now dials compute_nodes.schedd_target_url, which
		// migration 00090 seeds with the canonical production
		// socket (/run/faas/schedd.sock). Re-point the row at the
		// per-test socket so synth dispatch can find schedd.
		setDefaultLocalScheddTarget(t, pool, sockPath, h.VMMDSock)
		if h.grants != nil {
			// A compute node's schedd also holds no store key after slice 5.
			h.startGrantedComputeSchedd(t, bin, tmp, dbURL, signPubPath)
		}
	}

	if which&Gatewayd != 0 {
		// Guest DNS is pinned to the tenant bridge, including in builder VMs.
		// Metal source-build tests need the gateway's real bridge resolver.
		guestDNS := nativeGuestDNS(which)
		startGatewayd(t, h, bin, dbURL, extraEnv, guestDNS)
	}
	if which&GatewaydPublic != 0 {
		if which&Gatewayd == 0 {
			t.Fatal("e2etest: GatewaydPublic requires Gatewayd")
		}
		startGatewaydPublic(t, h, bin, dbURL, extraEnv)
	}

	if which&Imaged != 0 {
		startImaged(t, h, bin, dbURL, tmp, appsRoot, extraEnv)
	}

	if which&Meterd != 0 {
		startMeterd(t, h, bin, dbURL, extraEnv)
	}
	if which&Builderd != 0 {
		// Issue #57: builderd participates in the M6 orchestrator e2e.
		// It subscribes to build_queued on the same Postgres the harness
		// uses, then asks vmmd to cold-boot a builder microVM. The
		// per-test config redirects cache_dir, build_drive_dir, and
		// build_export_dir into <tmp> so two parallel runs never collide
		// (each t.TempDir is unique per test process). Without the env
		// override (FAAS_BUILDERD_CONFIG, cmd/builderd/main.go), the
		// daemon would load /etc/faas/builderd.toml and write into the
		// host's production dirs.
		cfgPath := filepath.Join(tmp, "builderd.toml")
		vmmdSock := h.VMMDSock
		if vmmdSock == "" {
			vmmdSock = "/run/faas/vmmd.sock" // matches builderd default
		}
		cfg := builderdConfig(tmp, vmmdSock, envBuilderBase(t), metricsAddrFor(t, "builderd"))
		if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
			t.Fatalf("e2etest: write builderd.toml: %v", err)
		}
		env := []string{
			"FAAS_BUILDERD_CONFIG=" + cfgPath,
			"DATABASE_URL=" + dbURL,
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + os.Getenv("HOME"),
		}
		if dbr := os.Getenv("FAAS_TEST_DEPLOY_BASE_REF"); dbr != "" {
			env = append(env, "FAAS_TEST_DEPLOY_BASE_REF="+dbr)
		}
		env = append(env, h.StorageGrantsComputeEnv()...)
		env = append(env, extraEnv...)
		h.procs = append(h.procs, startProc(t, bin, "builderd", env))
		h.BuilderdCfg = cfgPath
		// builderd doesn't expose a TCP/unix listener (it's a pg_notify-
		// driven orchestrator). imaged has the same shape and the harness
		// already relies on the same "no wait, daemon self-asserts readiness
		// in its first log line" pattern. giveSubscribedToBuildQueued polls
		// pg_stat_activity for a session holding LISTEN build_queued in this
		// schema — the only consumer of that channel is builderd.
		if err := h.waitBuilderdListens(10 * time.Second); err != nil {
			// As for imaged: keep builderd's last words, or a slow or
			// crashed builderd reads only as "never subscribed".
			dumpProcs(t)
			t.Fatalf("e2etest: builderd did not subscribe to build_queued: %v", err)
		}
	}

	startAgentDaemons(t, h, bin, dbURL, which, extraEnv)

	h.requireDaemonsAlive(t)
	booted = true
	t.Cleanup(h.stop)
	if h.grants != nil {
		// Registered after stop, so it runs before it: the compute-only
		// schedd must still be up when the test ends.
		t.Cleanup(func() { h.checkGrantedComputeSchedd(t) })
	}
	return h
}

// Which flags select which daemons to boot. Bitmask so a test can ask for
// just apid (quota) or all seven (M6 metal + M7 meterd).
type Which int

const (
	APID Which = 1 << iota
	Schedd
	VMMD
	Imaged
	Gatewayd
	GatewaydPublic
	Meterd
	Builderd
	// GatewaySynthStub serves a successful invocation-dispatch response on
	// the per-test Unix socket. It lets CI exercise the durable drain without
	// pretending a missing vmmd bridge is a successful customer response.
	GatewaySynthStub
	// Realtimed boots the managed realtime daemon after apid; apid and the
	// gateways get its socket (ADR-20261019102657 acceptance).
	Realtimed
	// VMMDMetrics gives vmmd a loopback /metrics listener (VMMDMetricsURL).
	// It starts no daemon of its own. vmmd binds a fixed reserved port here,
	// so only tests that read its counters opt in.
	VMMDMetrics
	// Agentd, Outboundd and Githubd boot the agent run daemons (ADR-20261027090010,
	// ADR-20261027090014; agents.go): agentd drives runs through schedd, outboundd
	// relays their model calls from vmmd, and githubd forwards pull request
	// deliveries to apid's bridge.
	Agentd
	Outboundd
	Githubd
	// AgentSecretd boots secretd beside Outboundd and gives agentd its secretd
	// leaf, so that runs may use secrets (ADR-20261226200000 §6). vmmd opens
	// what secretd seals with the host's own fleet key, so the test names that
	// key in FleetIdentityEnv.
	AgentSecretd
)

// DeployWake is the daemon set the image deploy → snapshot → park → wake
// acceptance requires. The path never queues a build, so Builderd is
// excluded — the test starts faster and the failure surface is smaller.
const DeployWake = APID | Schedd | VMMD | Imaged | Gatewayd

// All is the full metal set (DeployWake + Meterd + Builderd). Used by tests that
// exercise the build pipeline (TestBuildMetal and friends) where the
// builderd daemon must actually queue and serve a build, and by the M7 meterd
// tests that need the quota-meter writer running.
const All = DeployWake | Meterd | Builderd

const testDomain = "apps.test.example"

// e2eMigrationTarget is the migration head every e2e harness boot waits
// for. Centralised here so the next migration land only touches this one
// constant (Start and StartWithEnv both reference it). The value MUST
// match the highest NNNNN_<name>.sql filename under migrations/. The
// per-plan tests that need a tighter target (e.g. meterd_quota_e2e)
// call pgtest.WaitForMigration with their own N and remain green.
//
// Bumped 83 → 86 → 93 → 94 → 102 → 118 → 120 → 134 → 136 across twelve rebase cycles:
//
// (issue #461 / ADR-064 — registry_credentials landing on slot 94
// after PR #529 (Tier A4 cross-node app rebalance, ADR-064) raced
// from 92 to 93 between my pushes, holding both 92 and 93 as real
// migrations on its branch. 92 stays as a reservation fence here so
// the embedded FS stays contiguous from 1..94 without a 92 gap.
// Bumped 83 → 87 → 92 → 93 → 94 across four rebase cycles; the
// renumber chain tracks the gate's "next free slot past the live
// head" rule when sibling PRs race for the same N.)
//
//   - 94 → 110 after PR #533 (Tier A5 cross-node live-instance
//     migration, ADR-066) merged real migrations at 00103 +
//     00104, then PR #536 (iam-6 personal-org backfill) merged
//     real at 00105, then PR #525 (issue #470 M8 warm snapshot)
//     merged real at 00109 + 00110, then PR #539 (iam-5 key
//     expiry) merged real at 00115 (renumbered 00106 → 00115 on
//     its branch), then PR #538 (Tier A6 migrating watchdog)
//     merged real at 00114, then PR #532 (issue #517 PR-C)
//     merged real at 00107. The renumber commits in this
//     branch's history (101/102 → 103/104 → 105/106 → 107/108 →
//     109/110) collided with main's new files, so all five were
//     dropped on rebase (the work is now collapsed into a single
//     post-rebase commit). The branch renumbered 00101 → 00109 +
//     00102 → 00110 past main's new head at 105; the 106-108 gap
//     is filled by reserve_slot.sql fences at 00106/00107/00108
//     per ADR-041 so the embedded FS stays contiguous 1..110.
//     (Slot 00105 is owned by main's 00105_personal_org_backfill.sql
//     — no fence needed there.) Open PRs claim: 00101 (PR #531
//     issue #463 sidecars), 00107 (PR #532 issue #517 PR-C
//     canonical wake timeline) — none overlap with 00109/00110.
//
//   - 110 → 118 after PR #531 (issue #463 sidecars) merged real
//     at 00118_deployments_sidecars.sql. The PR was the first
//     sibling to take the slot past 110; the renumber chain
//     110 → 111 → 112 on this branch + 113/114/115/116/117
//     reserve_slot fences collapsed into a single 110 → 118
//     jump. The 111-117 gaps are filled by main's reserve_slot
//     fences at 00111/00112/00113/00116/00117 (slot 115 was
//     real — 00115_api_key_expiry_rotation.sql; slot 114 was
//     real — 00114_events_wake_id_idx.sql).
//
//   - 118 → 120 → 122 on the final two rebases onto main
//     (1768ed4b) for PR #543 (issue #470 / PR #470-FU-B,
//     framework_ready signal). The renumber chain (112 → 116 →
//     117 → 118 → 119 → 120) tracked sibling PRs racing for the
//     same N (#540 webhook, #531 sidecars) but on the first
//     rebase all five renumber commits + their reserve_slot
//     fences collapsed into a single 112 → 120 jump. The 119
//     gap is filled by 00119_reserve_slot.sql per ADR-041 so
//     the embedded FS stays contiguous 1..120. PR #543 held
//     the 119 fence on that branch; PR #531 claimed 118 (now
//     main's real migration 00118_deployments_sidecars.sql —
//     fence dropped on merge).
//
//     After the first rebase merged (slot 120 live on the
//     branch), PR #547 (Tier A7 gatewayd-internal split) opened against
//     main claiming slots 00119/00120/00121. The cross-PR slot
//     gate then rejected PR #543's push with "migration slot
//     00120 is also claimed by open PR #547", forcing a second
//     renumber: 120 → 122. The 119 fence (already on this
//     branch from the previous cycle) was renamed 119 → 121 to
//     keep the embedded FS contiguous 1..122 while PR #547's
//     00119_reserve_slot.sql + 00120_warm_hint.sql occupy slots
//     119 + 120 on main. Whichever side lands first, the other
//     drops its reservation on rebase. Slot 122 adds the
//     `instances.framework_ready_at TIMESTAMPTZ NULL` column
//     that vmmd's `FrameworkReady` gRPC handler writes to when
//     the guest-init signals via vsock DGRAM port 1027 (msg=4).
//     Slots 127/128 (issue #463 / ADR-069 / PR-B) add the
//     `deployment_sidecar_layers` table and the
//     `events_sidecar_name_idx` partial expression index.
//     Slots 131/132/133 (issue #557 / ADR-072, PR #618) add the
//     apps.min_instances + instances.app_id/deployment_id + deployments
//     .min_instances columns + checks/indexes for the per-deployment
//     floor reconciler. Slots 129 + 130 are fenced on main per ADR-041
//     to keep the embedded set contiguous 1..133 while the cross-PR
//     collision detector excludes the reservations. Slot 134 (issue
//     #190 / ADR-061 / PR-6) flips api_keys.org_id to NOT NULL after
//     the personal-org backfill.
//
//     Slot 138 (issue #475 / ADR-075) adds apps.eviction_priority
//     (text NOT NULL DEFAULT 'best_effort', CHECK
//     apps_eviction_priority_chk) so the schedd reaper can tier
//     apps between cross-account RAM-pressure eviction. Slot 135
//     is held open by a fence on this branch because four sibling
//     PRs (#540 webhook-deliveries, #651 deploy-scans, #653 IAM
//     provenance, #654 per-deployment authn) all touched slot 135
//     in their first commits; this PR renumbered 135→138 after the
//     cross-PR slot gate surfaced the cluster. Whichever of #540/
//     #651/#653/#654 lands first, the fences resolve themselves
//     (real schema shadows the fence on the side that merges last).
//
//   - 138 → 145 with PR #653 (IAM hardening mega-PR). The mega-PR
//     adds slot 00144_api_keys_provenance.sql (logical change 2:
//     api_keys.created_ip / created_ua / parent_key_id — the SOC2
//     audit-evidence lineage) and slot 00145_sessions_binding.sql
//     (logical change 5: sessions.binding_hash for the stolen-cookie
//     auto-revoke cross-check). Originally landed at 135/136, then
//     renumbered to 139/140 after PR #647 (issue #475 / ADR-075
//     eviction priority) merged at slot 138 with reserve_slot
//     fences at 135/136/137, then renumbered a second time to
//     141/142 after the cross-PR slot gate surfaced that open PRs #651 (deploy-scans) and #654 (per-deployment authn) also claimed slot 139, then renumbered a third time to 144/145 after PR #658 (issue #476 webhook delivery) claimed slots 140 + 141
//     PRs #651 (deploy-scans) and #654 (per-deployment authn) also
//     claimed slot 139. The four fence files
//     (00135/00136/00137/00139_reserve_slot.sql) on this branch are
//     byte-for-byte identical to the fences on main (139 is a new
//     fence added in this cycle to fill the slot vacated by the
//     second renumber). They hold the carved-out slots while this
//     branch sits past the eviction_priority land and get
//     `git rm`'d on merge.
//
//   - 145 → 157 with PR #697 (issue #554 / ADR-079 follow-up), which
//     adds 00157_deployments_parked_reason.sql (parked_reason +
//     parked_at + closed-set CHECK). Originally landed at 155; renumbered
//     to 157 after main's PR #676 (issue #676 raw bridge) shipped the
//     real 00155_apps_websocket_enabled.sql, then to 156 with a 156
//     fence to dodge PR #698's 00156_apps_auth_default_flip, then back
//     to 157 once PR #698 merged into main at 16:21:08 with
//     00156_apps_auth_default_flip.sql — the 156 slot became a real
//     main-landed migration and PR #697 picks 157 as the next free
//     slot above main's head. The renumber chain is the standard
//     PR-#697 follow-up to the PR-#653 145 chain.
//
// PR-C: bumped 216 → 237 for the maintenance cluster
// (00236_edge_rules_kind_maintenance.sql +
// 00237_apps_maintenance_mode.sql). The previous target (228)
// made `pgtest.WaitForMigration` return early because the
// schema head was already past 228 — every `cmd/e2e` test would
// silently skip for the entire maintenance cluster. 237 is
// chosen as "next free integer above main's real head" so a
// future migration merely bumps this constant again. The
// discipline (memory: cross-pr-slot-gate-fence-pattern) is that
// the only line a migration land touches in this file is this
// constant + the doc-comment history above.
//
// PR #882 ADR-098 §9.A connection-aware execution PR-A re-bumped
// 226 → 229 — slot 226 is the data_upstreams + data_upstream_probes
// schema (real DDL, landed via PR-A's `feat(migration): ADR-098
// §9.A`); the run-up from 226 to 229 happened because main absorbed
// PR #845's 00229_edge_rules_kind_geo.sql + sibling PRs #864/#867
// in the interim (see the chain below). PR-A's own renumber story
// was the reverse: PR-0 fenced 226 from PR-0 (issue # PR #858,
// ADR-098 §renumber) and PR-A replaced the fence with the real DDL
// on top of (still 00221 → 00226) renumbers.
//
// PR #845 (kind=geo, ADR-091 D21) + PR #863 (ADR-096 PR-A
// app_errors) + PR #866 (ADR-091 D20-D25 cors_defaults) + PR #864
// (reqbudget PR1, ADR-093) + PR #867 (maintenance PR-A, ADR-091
// amendment): all five bumped 215/216 → 229 in flight. The renumber
// chain tracks the gate's "next free slot past the live head AND
// past open-PR claims" rule when sibling PRs race for the same N.
//
//   - 215 → 229 after PR #844 (ADR-093 per-route app metrics)
//     landed 00216_apps_route_metrics_enabled.sql, after
//     PR #855 (ADR-091 D24 kind=limit) landed
//     00219_edge_rules_kind_limit.sql, after PR #851
//     (issue-272 PR-preview environments) landed
//     00220_preview_app_columns.sql, after PR #854
//     (ADR-095 scale-to-zero T1 single-flight + phase
//     telemetry) claimed 00221_instances_request_count.sql,
//     after PR #863 (ADR-096 PR-A app_errors) landed
//     00222_app_errors.sql, after PR #866 (ADR-091
//     D20-D25 cors_defaults) landed 00224_apps_cors_defaults.sql,
//     and after open-PR stampede with PR #864 (reqbudget PR1
//     claiming 00226), PR #867 (maintenance PR-A claiming 00227
//     kind=maintenance + 00228 apps.maintenance_mode), and PR
//     #873 (cli-secret-scan fencing 223-227) — which pushed
//     PR #845's kind=geo from 00220 → 00221 → 00222 → 00223 →
//     00226 → 00229.
//   - 215/216 → 229 by ADR-096 PR-A + ADR-091 D20-D25
//   - open-PR stampede (app_errors schema at 00222, leaving
//     00223 free for PR #845; PR #866's CORS team then placed a
//     coexistence fence at 00223 alongside their own real
//     migration at 00224, so PR #845 renumbered to 00226 — but
//     PR #864 (reqbudget PR1) ALSO claimed 00226 with a real
//     schema, so PR #845 stepped past PR #864 + PR #867's
//     00227/00228 to the next free slot 00229). The in-flight
//     cross-PR fences at 215..228 sit between main's 214
//     (edge-rules-kind=validate) and 229 (kind=geo): 215
//     compute_node_heartbeats_stats (PR #851), 216
//     apps_route_metrics_enabled (PR #860), 217 ADR-092
//     app_secrets_scope (PR #849), 218 preview-envs (PR
//     preview-envs ADR-098 per PR #876), 219 edge_rules_kind_limit (PR
//     kind=validate PR-C), 220 preview_app_columns (PR preview
//     envs), 221 ADR-096 reserve fence for slot 222 itself, 222
//     app_errors (PR #863), 223 PR #866 coexistence fence
//     (passed-through by PR #845, now historical), 224
//     apps_cors_defaults (PR #866), 225 PR #866 reserve fence,
//     226 PR #864 real (reqbudget) + PR #858 fence, 227
//     PR #867 real (kind=maintenance) + PR #873 fence, and
//     228 PR #867 real (apps.maintenance_mode).
//
// PR-C renumber history (8 cycles) on top of main's
// 00220_preview_app_columns + 00221_instances_request_count
// (PR #851 + PR #854 wake single-flight) + 00222_app_errors
// (PR #863 ADR-096 PR-A) + 00223..00226 fences (PR #866 CORS
// cluster + ADR-098 PR-0) + 00227..00228/00229..00230 fences
// (PR #845 kind=geo added 00229 + 00230 fence during the
// kind=geo/maintenance cross-PR stampede):
//
//	00220/00221 → 00222/00223 → 00224/00225 → 00227/00228 →
//	00231/00232 → 00234/00235 → 00236/00237 (final; main absorbed
//	00220..00226, then PR #845 added 00227/00228/00229/00230
//	(00229 real kind=geo, rest fences), and after the renumber
//	to 00231/00232 the cross-PR slot precheck on push caught a
//	collision with open PR #864 (ADR-093 request budgets claims
//	00232) and PR #873 (secretscan v2 fences 00231/00232/00233),
//	stepping to 00234/00235; then after PR #872 landed (and
//	PR #882 data_upstreams opened), PR #864 reshuffled to 00234
//	re-claiming our slot — cross-PR slot precheck tripped again,
//	kind=maintenance cluster stepped to 00236/00237 to dodge the
//	reshuffle).
//
// The 00217 + 00218 slots carry `*_reserve_slot.sql` fences
// for PR #849 (ADR-092 PR-A app_secrets.scope) and PR #845's
// own fence respectively; the 00221 fence is PR #863's
// ADR-096 reservation; the 00223 fence is PR #866's
// coexistence marker (passed-through by PR #845's renumber,
// kept as a no-op so the contiguity gate doesn't trip on the
// renumber chain).
//
// PR-B (this PR, #875, ADR-096 handlers + SDK + OpenAPI) adds
// NO migration; the head stays at 237 against main at merge.
// PR-C (e2e + ADR-096 docs) will need its own slot fence —
// pre-check via `gh api .../contents/migrations?ref=main`
// before opening the PR per the cross-PR slot precheck pattern.
//
// Triggers-mega audit #10: bumped 237 → 275 → 287 → 290 → 296 → 297/298/299
// → 305 → 308 → 309 → 313 → 314 across the post-rebase renumber chain. The
// BrokerPoisonStrategy migration is 00299_triggers_poison_strategy.sql,
// payload_max is 00298, and the unified triggers schema is 00297.
// PR #986's ADR-120 domain doctor claims 00313_domain_doctor_observations.sql
// (rebumped 00296 → 00309 → 00305 → 00308 → 00309 → 00313 — the cross-PR
// slot precheck CI caught 00305 colliding with PR #984/992, 00308 colliding
// with PR #999, and 00309 colliding with PR #990 (app_secret_value_hash)
// + PR #1000 (consumer_keys); PR #990 fences 00310-00312 in its own
// renumber chain, leaving 00313 as the first free slot above all
// open PR fences). Issue #977 / ADR-116 deployment annotations rebump
// 00288 → 00346 (00310-00312 fenced by PR #990; 00313 taken by #986;
// 00314 + 00315 taken by #990/#991; PR #999 fences 00326 (apps_public_auth_ip_allowlist; merged to main); 00329 taken by #1000 consumer_keys; 00333 fence by #1005; PR #1004 kinesis/documentdb 00334; PR #1010 repair_app_secrets_scope 00341; 00342 is the first free slot above #1010 repair's 00338 fence line). The discipline
// (memory: cross-pr-slot-gate-fence-pattern) is that the only line a
// migration land touches in this file is this constant + the doc-comment
// history above.
//
// PR #990 (ADR-117 PR-C, env-diff matrix) bumped 313 → 327 → 340 → 347 → 352 → 356 → 357 → 387 → 410
// across fourteen rebump rounds. The value_hash column lands at
// 00410_app_secret_value_hash.sql (HMAC-SHA256 of plaintext, truncated
// to 16 hex — the trustworthy value-equality discriminator for the
// GET /v1/apps/{slug}/env-diff matrix). Slot rebump chain
// 291 → 296 → 303 → 309 → 314 → 321 → 322 → 327 → 340 → 347 → 352 →
// 356 → 357 → 387 → 410 → 416. Round 15 forced by open PRs claiming
// real schemas at 00387 (PR #1036 compute_nodes_active_unique),
// 00388-00390 (PR #1036 instances_wake_attempt_active_unique /
// migration_notify / cluster_signing_keys), 00409 (origin/main's
// 00409_reserve_slot.sql fence from PR-C rebump), 00411-00412
// (PR #1017 alert_presets, PR #1024 deployments_priority, PR #1064
// deployment_audit), 00413-00415 (PR #1017 alert_presets), and 00416
// (PR #1049 openapi_import rebump). Round 15 added 5 fences at
// 00411-00415 to bridge alphasort positions 411-415; my real lands at
// position 416 = version 416. Past 00416 is currently clear of real
// claims.
const e2eMigrationTarget = 416

// StartWithEnv is the G2-aware entrypoint used by the secrets e2e:
// the test wants apid to load a specific host.age.pub (FAAS_HOST_AGE_
// RECIPIENT_PATH) so it can seal. StartWithEnv boots JUST apid — not
// the metal-only daemons — with the extra env appended.
//
// Use this when the test isn't metal and only needs apid under
// configuration control (which is most of the quota-style e2es; quota
// only needs apid, no schedd/vmmd).
func StartWithEnv(t *testing.T, pool *pgxpool.Pool, which Which, extraEnv []string) *Harness {
	t.Helper()
	if StorageGrantsRequested() {
		// Only StartWithAPIDEnv wires the grant world; running keyed here
		// would pass the storage-grants lane without testing grants.
		t.Fatalf("e2etest: %s=1 needs a test started with StartWithAPIDEnv (StartWithEnv does not support storage grants)", StorageGrantsEnv)
	}
	tmp := harnessTempDir(t)
	// Shared, built-once daemon binaries — see EnsureSharedBinaries.
	bin := buildBinaries(t)
	appsRoot := filepath.Join(tmp, "apps")
	if err := os.MkdirAll(appsRoot, 0o755); err != nil {
		t.Fatalf("e2etest: mkdir apps: %v", err)
	}
	// Match Start: share imaged's app store with every harness daemon.
	extraEnv = append([]string{"FAAS_APPS_ROOT=" + appsRoot}, extraEnv...)
	extraEnv = append(internalSvcKeyEnv(t, tmp, extraEnv), extraEnv...)
	// See Start for why sockDir lives outside t.TempDir() — macOS sun_path
	// limit, and `/tmp/faas-e2e-sock-*` is short and stable everywhere.
	sockDir := newHarnessSocketDir(t)
	h := &Harness{T: t, Pool: pool, TmpDir: tmp, BinDir: bin, ImagedTmp: appsRoot, SockDir: sockDir, RecoveryHMACKeyHex: newRecoveryHMACKeyHex(t), HostHMACKeyPath: newHostHMACKeyFile(t, tmp)}
	currentHarness = h
	// Stop is registered with t.Cleanup only once every daemon is up. A
	// t.Fatal part-way through (a daemon that never listens or subscribes)
	// must not leave the daemons already started running on the host.
	booted := false
	defer func() {
		if !booted {
			h.stop()
		}
	}()
	if which&Gatewayd != 0 {
		reserveGatewayAddresses(t, h)
		extraEnv = append([]string{"FAAS_GATEWAYD_CONTROL_URL=http://" + h.gatewayControlAddr}, extraEnv...)
		t.Cleanup(h.releaseGatewayAddressReservations)
	}
	if which&GatewaySynthStub != 0 {
		startGatewaySynthStub(t, h)
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres:///faas?host=/run/postgresql&user=faas"
	}
	dbURL = daemonDSN(dbURL, pool)

	// Gate every daemon launch on the schema arriving at the current
	// migration target. Without this, meterd's first tick races the
	// migration (issue #52 acceptance race; see
	// cmd-e2e-schedd-migration-race memory). See e2eMigrationTarget
	// for the head value and bump history.
	pgtest.WaitForMigration(t, pool, e2eMigrationTarget, 30*time.Second)

	extraEnv = h.prepareRealtimed(which, extraEnv)
	if which&APID != 0 {
		addr := freeTCPAddr(t)
		// Every daemon gets its own free metrics port — see
		// metricsAddrFor. This used to stamp FAAS_APID_METRICS_ADDR=
		// (empty) believing that disabled the listener; apid cannot
		// tell "unset" from "empty" (resolveMetricsAddr reads through
		// os.Getenv) and fell back to 127.0.0.1:9101. With 9101 held
		// by anything else on the host, apid exited with
		// `bind: address already in use` before its main listener
		// was up — three of four smoke tests in run 35217250297.
		// Per-test FAAS_SPOOL_ROOT + FAAS_SCAN_SPOOL_ROOT — see
		// startAPID in Start for the rationale.
		spoolRoot := spoolRootFor(h.TmpDir)
		scanRoot := filepath.Join(h.TmpDir, "scan-spool")
		for _, d := range []string{spoolRoot, scanRoot} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("e2etest: mkdir spool: %v", err)
			}
		}
		requestTelemetrySock := filepath.Join(h.SockDir, "request_telemetry.sock")
		env := append(testEnvCommon(dbURL),
			"FAAS_APID_LISTEN="+addr,
			"FAAS_APPS_DOMAIN="+testDomain,
			"FAAS_TCP_LISTENERS_ENABLED=1",
			"FAAS_UDP_LISTENERS_ENABLED=1",
			"FAAS_APID_METRICS_ADDR="+metricsAddrFor(t, "apid"),
			"FAAS_APID_REQUEST_TELEMETRY_SOCKET="+requestTelemetrySock,
			"FAAS_APID_OTEL_SPANS_WRITER_SOCKET="+filepath.Join(h.SockDir, "otel_spans_writer.sock"),
			apidAuthSocketEnv(h.SockDir),
			"FAAS_SPOOL_ROOT="+spoolRoot,
			"FAAS_SCAN_SPOOL_ROOT="+scanRoot,
		)
		// As in Start: apid's rollback precheck verifies the signatures
		// schedd does, so it gets the same key when schedd runs. Without it
		// every checked rollback was refused with capacity_unavailable.
		if which&Schedd != 0 {
			env = append(env, "FAAS_SIGN_PUB="+h.ensureSignPub(t))
		}
		env = append(env, extraEnv...)
		// Keep the named-control-plane acceptance knob scoped to apid. The
		// surrounding harness shares extraEnv across daemons, while setting
		// FAAS_NODE_NAME globally would change schedd/gateway ownership too.
		for _, entry := range extraEnv {
			if nodeName, ok := strings.CutPrefix(entry, "FAAS_E2E_APID_NODE_NAME="); ok && nodeName != "" {
				env = append(env, "FAAS_NODE_NAME="+nodeName)
			}
		}
		h.apidEnv = append([]string(nil), env...)
		h.apidListen = addr
		h.requestTelemetrySock = requestTelemetrySock
		h.procs = append(h.procs, startProc(t, bin, "apid", h.apidEnv))
		h.APIDURL = "http://" + addr
		// APID can take longer than the other daemons to initialize on a
		// cold, concurrently loaded CI runner. Keep waiting for the
		// listener while still failing promptly on a crashed process.
		waitTCP(t, addr, 30*time.Second)
	}
	if which&Realtimed != 0 {
		startRealtimed(t, h, bin, extraEnv)
	}
	if which&Schedd != 0 {
		sockPath := filepath.Join(h.SockDir, "schedd.sock")
		vmmdSock := os.Getenv("FAAS_E2E_VMMD_SOCKET")
		if vmmdSock == "" {
			vmmdSock = filepath.Join(h.SockDir, "vmmd.sock")
		}
		h.ScheddSock = sockPath
		h.VMMDSock = vmmdSock
		cfgPath := writeScheddConfig(t, h, tmp, which&(Gatewayd|GatewaySynthStub) != 0)
		signPubPath := h.ensureSignPub(t)
		env := append(testEnvCommon(dbURL),
			"FAAS_SCHEDD_CONFIG="+cfgPath,
			"FAAS_SIGN_PUB="+signPubPath,
			h.nativeRuntimeSnapshotEnv(tmp),
		)
		env = append(env, extraEnv...)
		h.scheddConfigPath = cfgPath
		h.scheddEnv = append([]string(nil), env...)
		// See Start: make the node target correct before schedd performs
		// its initial heartbeat, including for a pre-bound fake VMMD.
		setDefaultLocalScheddTarget(t, pool, sockPath, vmmdSock)
		h.procs = append(h.procs, startProc(t, bin, "schedd", env))
		// 30s tolerates schedd's first-boot db.MigrateUp (same
		// rationale as the Start path above).
		waitUnix(t, sockPath, 30*time.Second)
		// Multi-host safety cluster PR-7 (audit F5) removed the
		// legacy FAAS_SCHEDD_SOCKET fallback in
		// pkg/gateway/pgbackend.go:resolveSched; the scheddrouter
		// now dials compute_nodes.schedd_target_url, which
		// migration 00090 seeds with the canonical production
		// socket (/run/faas/schedd.sock). Re-point the row at the
		// per-test socket so synth dispatch can find schedd.
		setDefaultLocalScheddTarget(t, pool, sockPath, h.VMMDSock)
	}
	// StartWithEnv implements a subset of Start's daemons. It used to ignore
	// the rest SILENTLY: a test could ask for imaged, get no imaged, no error,
	// and a deployment that simply never moved. Refuse instead, so the next
	// caller learns in one second rather than after a three-minute poll.
	if unsupported := which &^ (APID | Schedd | Imaged | Gatewayd | GatewaydPublic | Meterd | GatewaySynthStub | Realtimed); unsupported != 0 {
		t.Fatalf("e2etest: StartWithEnv cannot start daemon mask %b (VMMD and Builderd are Start-only); "+
			"use Start, or teach StartWithEnv to boot them", unsupported)
	}
	if which&Imaged != 0 {
		startImaged(t, h, bin, dbURL, tmp, appsRoot, extraEnv)
	}
	if which&Meterd != 0 {
		startMeterd(t, h, bin, dbURL, extraEnv)
	}
	if which&Gatewayd != 0 {
		startGatewayd(t, h, bin, dbURL, extraEnv, false)
	}
	if which&GatewaydPublic != 0 {
		if which&Gatewayd == 0 {
			t.Fatal("e2etest: GatewaydPublic requires Gatewayd")
		}
		startGatewaydPublic(t, h, bin, dbURL, extraEnv)
	}
	h.requireDaemonsAlive(t)
	booted = true
	t.Cleanup(h.stop)
	return h
}

// startAPID boots apid under Start()'s shared schedule. Kept for the
// inner-loop case where Start() already handled the other daemons but
// apid wasn't part of the Which mask (the existing quota_e2e relies on
// this — Start with APID and no extras is fine).
func startAPID(t *testing.T, h *Harness, bin, dbURL string, extraEnv ...string) {
	t.Helper()
	addr := freeTCPAddr(t)
	// Per-test spool roots. Without per-test FAAS_SPOOL_ROOT +
	// FAAS_SCAN_SPOOL_ROOT, every test writes to the system-wide default
	// (/var/spool/faas/builds) and concurrent tests in the same
	// package race each other to mkdir the same parent — yielding 503
	// capacity_unavailable "could not create spool dir" in
	// cmd/apid/extract.go and cmd/apid/deploy_inputs.go. (Go runs
	// tests in the same package serially unless -parallel is set, but
	// once any package-level parallelism is introduced, the per-test
	// temp dirs keep behaviour stable.)
	spoolRoot := spoolRootFor(h.TmpDir)
	scanRoot := filepath.Join(h.TmpDir, "scan-spool")
	for _, d := range []string{spoolRoot, scanRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("e2etest: mkdir spool: %v", err)
		}
	}
	requestTelemetrySock := filepath.Join(h.SockDir, "request_telemetry.sock")
	env := append(testEnvCommon(dbURL),
		"FAAS_APID_LISTEN="+addr,
		"FAAS_APPS_DOMAIN="+testDomain,
		"FAAS_TCP_LISTENERS_ENABLED=1",
		"FAAS_UDP_LISTENERS_ENABLED=1",
		// Its own metrics port, like every daemon — see metricsAddrFor.
		// This is the apid start path Start uses; #2881 stamped only
		// the other one, and smoke run 35220096082 still lost three
		// tests to `bind: address already in use` on 9101.
		"FAAS_APID_METRICS_ADDR="+metricsAddrFor(t, "apid"),
		"FAAS_APID_REQUEST_TELEMETRY_SOCKET="+requestTelemetrySock,
		"FAAS_APID_OTEL_SPANS_WRITER_SOCKET="+filepath.Join(h.SockDir, "otel_spans_writer.sock"),
		apidAuthSocketEnv(h.SockDir),
		"FAAS_SPOOL_ROOT="+spoolRoot,
		"FAAS_SCAN_SPOOL_ROOT="+scanRoot,
	)
	if h.signPubPath != "" {
		env = append(env, "FAAS_SIGN_PUB="+h.signPubPath)
	}
	env = append(env, extraEnv...)
	for _, entry := range extraEnv {
		if nodeName, ok := strings.CutPrefix(entry, "FAAS_E2E_APID_NODE_NAME="); ok && nodeName != "" {
			env = append(env, "FAAS_NODE_NAME="+nodeName)
		}
	}
	h.apidEnv = append([]string(nil), env...)
	h.apidListen = addr
	h.requestTelemetrySock = requestTelemetrySock
	h.procs = append(h.procs, startProc(t, bin, "apid", h.apidEnv))
	h.APIDURL = "http://" + h.apidListen
	// Match the StartWithEnv path above: APID startup can exceed 10s on
	// a cold CI runner while migrations and dependency wiring settle.
	waitTCP(t, h.apidListen, 30*time.Second)
}

// writeScheddConfig renders the per-test schedd.toml and writes it under
// tmp. Returns the path to the file. The gateway_synth_socket line is
// emitted when includeSynth is true so the drain goroutine actually
// subscribes to invocation_due; an empty value silently disables the
// drain (cmd/schedd/main.go:319-345) which is the correct shape for
// tests that don't exercise async-invoke. Centralised so a future env
// var or config knob lands in one place instead of two (Start vs
// StartWithEnv had identical templates before PR #218).
//
// gateway_metrics_url points at gatewayd-internal's bounded request counter
// endpoint when the harness includes Gatewayd. The address is reserved before
// schedd starts, so the production RPS scale-up trigger is exercised by metal
// tests instead of being accidentally disabled by test boot ordering.
func writeScheddConfig(t *testing.T, h *Harness, tmp string, includeSynth bool) string {
	t.Helper()
	sockPath := filepath.Join(h.SockDir, "schedd.sock")
	vmmdSock := h.VMMDSock
	if vmmdSock == "" {
		vmmdSock = filepath.Join(h.SockDir, "vmmd.sock")
	}
	gatewaySynth := ""
	if includeSynth {
		gatewaySynth = filepath.Join(h.SockDir, "gatewayd-internal.sock")
	}
	cfgPath := filepath.Join(tmp, "schedd.toml")
	metricsURL := ""
	if h.gatewayControlAddr != "" {
		metricsURL = "http://" + h.gatewayControlAddr + "/metrics/gateway-requests"
	}
	// A concrete port, unlike metricsAddrFor's :0, so a test can scrape it.
	scheddMetricsAddr := freeTCPAddr(t)
	h.ScheddMetricsURL = "http://" + scheddMetricsAddr + "/metrics"
	cfg := fmt.Sprintf(
		`socket_path = %q
owner_user = %q
vmmd_socket = %q
gateway_synth_socket = %q
gateway_metrics_url = %q
metrics_addr = %q
`,
		sockPath, "root", vmmdSock, gatewaySynth, metricsURL, scheddMetricsAddr,
	)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatalf("e2etest: write schedd.toml: %v", err)
	}
	return cfgPath
}

// startGatewayd boots gatewayd-internal (Tier A7 PR-B+) against the
// per-test schedd + apid + PG schema. The legacy 'gatewayd' binary is
// gone (its source moved into cmd/gatewayd-internal/ in PR-A); the
// single binary now serves the real routing + wake + proxy chain.
//
// Per-test setup:
//
//   - FAAS_GATEWAYD_CONFIG points at a freshly written TOML with the
//     public_addr, control_addr, apid_loopback fields. PublicAddr +
//     ControlAddr are free ports reserved via freeTCPAddr (no
//     collisions across tests in the same package).
//   - FAAS_GATEWAY_SYNTH_SOCKET is the unix socket path schedd's
//     drain goroutine dials to forward invocation_due envelopes
//     (cmd/schedd/main.go:319-345). Without the listener, schedd's
//     drain is silently disabled and async-invoke tests deadlock
//     waiting for state='completed'.
//   - FAAS_GATEWAY_LISTEN binds the per-test public HTTP port. Tests
//     that hit h.GatewayURL over plain HTTP now reach the real
//     handler chain (no more TEMPLATE_OK banner — that's the PR-A
//     gap that PR-B closes).
//   - FAAS_GATEWAY_CONTROL_LISTEN binds the loopback control plane
//     (/healthz, /readyz, /metrics).
//   - FAAS_SKIP_SOCKET_GROUP=1 suppresses wire.ListenOrRecreateByName's
//     group-faas lookup (every CI runner and dev Mac lacks the group;
//     production has it via the ansible role).
//   - FAAS_SCHEDD_SOCKET and FAAS_APPS_DOMAIN mirror what schedd
//     already expects; see writeScheddConfig for the dual.
//
// extraEnv is appended last so a test can inject extra knobs (none
// today; mirrors startMeterd's signature).
func gatewaydConfig(addr, controlAddr, apidLoopback string, guestDNS bool) string {
	// control_service_proxy: service e2e tests call /v1/internal/services/
	// on the loopback control listener with a chosen caller app. Test-only.
	config := fmt.Sprintf("public_addr=%q\ncontrol_addr=%q\napid_loopback=%q\ncontrol_service_proxy=true\n", addr, controlAddr, apidLoopback)
	if guestDNS {
		// Keep the single-host acceptance bridge aligned with VMMD's default.
		// This listener also enables the production DNS server on port 53.
		bridge := api.DefaultHostBridgeCIDR().Addr().Next().String()
		// DNS-gated egress needs the answer hook to dial this schema's VMMD.
		// setDefaultLocalScheddTarget keeps the seeded node's endpoint current.
		config += fmt.Sprintf("service_proxy_listen=%q\nnode_name=%q\n",
			net.JoinHostPort(bridge, strconv.Itoa(netns.ServiceProxyPort)), "default-local")
		if ca := os.Getenv("FAAS_E2E_SERVICE_HTTPS_CA"); ca != "" {
			config += fmt.Sprintf("service_proxy_https_listen=%q\nservice_proxy_tls_ca_path=%q\nservice_proxy_tls_cert_path=%q\nservice_proxy_tls_key_path=%q\n",
				net.JoinHostPort(bridge, "443"), ca, os.Getenv("FAAS_E2E_SERVICE_HTTPS_CERT"), os.Getenv("FAAS_E2E_SERVICE_HTTPS_KEY"))
		}
		// ADR-576: private TCP service addresses ride the same bridge. The
		// test also passes FAAS_SERVICE_TCP_ENABLED=1 to vmmd so the netns
		// admission and host NAT exist.
		if os.Getenv("FAAS_E2E_SERVICE_TCP") == "1" {
			config += fmt.Sprintf("service_tcp_listen=%q\nservice_tcp_dns=true\n",
				net.JoinHostPort(bridge, strconv.Itoa(api.ServiceTCPProxyPort)))
		}
	}
	return config
}

func startGatewayd(t *testing.T, h *Harness, bin, dbURL string, extraEnv []string, guestDNS bool) {
	t.Helper()
	if h.SockDir == "" {
		h.SockDir = filepath.Join(h.TmpDir, "socks")
	}
	addr := h.gatewayPublicAddr
	if addr == "" {
		addr = freeTCPAddr(t)
	}
	controlAddr := h.gatewayControlAddr
	if controlAddr == "" {
		controlAddr = freeTCPAddr(t)
	}
	// freeTCPAddr releases its probe listener before returning. The kernel can
	// immediately hand the same ephemeral port back to the next probe, which
	// makes the public and control servers race to bind one address. Keep
	// probing until the two configured listeners are distinct.
	if h.ScheddSock == "" {
		h.ScheddSock = filepath.Join(h.SockDir, "schedd.sock")
	}
	apidLoopback := h.APIDURL
	if apidLoopback == "" {
		apidLoopback = "http://127.0.0.1:8081"
	}
	gwCfg := filepath.Join(t.TempDir(), "gatewayd.toml")
	if err := os.WriteFile(gwCfg, []byte(gatewaydConfig(addr, controlAddr, apidLoopback, guestDNS)), 0o600); err != nil {
		t.Fatalf("e2etest: write gatewayd.toml: %v", err)
	}
	// Release the held ports only after the final config is written and just
	// before exec. This closes the allocation gap that let another listener
	// claim a reserved address while apid/schedd were booting.
	h.releaseGatewayAddressReservations()
	synthSock := filepath.Join(h.SockDir, "gatewayd-internal.sock")
	env := append(testEnvCommon(dbURL),
		"FAAS_GATEWAY_LISTEN="+addr,
		"FAAS_GATEWAYD_CONFIG="+gwCfg,
		"FAAS_GATEWAY_CONTROL_LISTEN="+controlAddr,
		"FAAS_GATEWAY_SYNTH_SOCKET="+synthSock,
		"FAAS_SCHEDD_SOCKET="+h.ScheddSock,
		"FAAS_APID_REQUEST_TELEMETRY_SOCKET="+filepath.Join(h.SockDir, "request_telemetry.sock"),
		apidAuthSocketEnv(h.SockDir),
		"FAAS_GATEWAY_WAKE_AHEAD_STATE_DIR="+filepath.Join(h.TmpDir, "wake-ahead"),
		"FAAS_APPS_DOMAIN="+testDomain,
	)
	env = append(env, gatewaydDurableEnv(h.TmpDir)...)
	env = append(env, gatewaydFleetKeyEnv(t, h.TmpDir))
	env = append(env, extraEnv...)
	// Multi-gateway tests need a named gateway without making the legacy
	// single-box schedd claim the synthetic default-local node. Keep this
	// test-only override scoped to gatewayd-internal.
	for _, entry := range extraEnv {
		if nodeName, ok := strings.CutPrefix(entry, "FAAS_E2E_GATEWAY_NODE_NAME="); ok {
			// The process captures its registration baseline at boot. Publish
			// the named serving node first, as fleet bootstrap does in production.
			result, err := h.Pool.Exec(t.Context(), `UPDATE compute_nodes
			 SET role='compute-node', gateway_target_url=$2 WHERE name=$1`, nodeName, "tcp://"+addr)
			if err != nil || result.RowsAffected() != 1 {
				t.Fatalf("e2etest: register named gateway %q before boot: rows=%d err=%v", nodeName, result.RowsAffected(), err)
			}
			env = append(env, "FAAS_NODE_NAME="+nodeName)
		}
	}
	h.procs = append(h.procs, startProc(t, bin, "gatewayd-internal", env))
	h.GatewayURL = "http://" + addr
	h.GatewayControlURL = "http://" + controlAddr
	waitReadyz(t, controlAddr, 30*time.Second)
}

// StartAdditionalGateway runs a second named gatewayd-internal against this
// harness's database and schedd. Its independent listener, cache, and PG
// subscription let rollout tests exercise the real fleet ACK barrier rather
// than manufacturing acknowledgements in a notifier fake. The process is
// owned by Harness.Stop like the primary gateway.
func (h *Harness) StartAdditionalGateway(nodeName string, extraEnv ...string) string {
	publicURL, _ := h.StartAdditionalGatewayWithControl(nodeName, extraEnv...)
	return publicURL
}

// StartAdditionalGatewayWithControl runs a second named gatewayd-internal
// against this harness's database and schedd, returning both listeners. The
// control listener is useful for tests that exercise a gateway's private
// service-proxy API or inspect its metrics. The process is owned by
// Harness.Stop like the primary gateway.
func (h *Harness) StartAdditionalGatewayWithControl(nodeName string, extraEnv ...string) (string, string) {
	publicURL, controlURL, _ := h.startAdditionalGatewayWithControl(nodeName, extraEnv...)
	return publicURL, controlURL
}

// StartAdditionalGatewayPublic starts a second real gatewayd-public in front
// of an additional gatewayd-internal. It returns the customer-facing URL,
// internal URL so multi-node acceptance tests can route traffic through each
// public edge and publish the right registry target.
func (h *Harness) StartAdditionalGatewayPublic(nodeName string, extraEnv ...string) (string, string) {
	internalURL, _, internalSocket := h.startAdditionalGatewayWithControl(nodeName, extraEnv...)
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres:///faas?host=/run/postgresql&user=faas"
	}
	dbURL = daemonDSN(dbURL, h.Pool)
	publicAddr := freeTCPAddr(h.T)
	controlAddr := freeTCPAddr(h.T)
	env := gatewaydPublicEnv(dbURL, publicAddr, controlAddr, internalSocket, h.ScheddSock, h.SockDir, extraEnv)
	h.procs = append(h.procs, startProc(h.T, h.BinDir, "gatewayd-public", env))
	waitReadyz(h.T, controlAddr, 30*time.Second)
	return "http://" + publicAddr, internalURL
}

func (h *Harness) startAdditionalGatewayWithControl(nodeName string, extraEnv ...string) (string, string, string) {
	if h == nil || h.T == nil {
		panic("e2etest: nil harness")
	}
	t := h.T
	t.Helper()
	if h.GatewayURL == "" || h.ScheddSock == "" || nodeName == "" {
		t.Fatal("e2etest: additional gateway requires a running gateway, schedd, and node name")
	}
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres:///faas?host=/run/postgresql&user=faas"
	}
	dbURL = daemonDSN(dbURL, h.Pool)
	publicAddr := freeTCPAddr(t)
	controlAddr := freeTCPAddr(t)
	for controlAddr == publicAddr {
		controlAddr = freeTCPAddr(t)
	}
	dir, err := os.MkdirTemp(h.SockDir, "gw-*")
	if err != nil {
		t.Fatalf("e2etest: create additional gateway socket dir: %v", err)
	}
	configPath := filepath.Join(dir, "gatewayd.toml")
	config := fmt.Sprintf("public_addr=%q\ncontrol_addr=%q\napid_loopback=%q\ncontrol_service_proxy=true\n", publicAddr, controlAddr, h.APIDURL)
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("e2etest: write additional gateway config: %v", err)
	}
	env := append(testEnvCommon(dbURL),
		"FAAS_GATEWAY_LISTEN="+publicAddr,
		"FAAS_GATEWAYD_CONFIG="+configPath,
		"FAAS_GATEWAY_CONTROL_LISTEN="+controlAddr,
		"FAAS_GATEWAY_SYNTH_SOCKET="+filepath.Join(dir, "gatewayd-internal.sock"),
		"FAAS_SCHEDD_SOCKET="+h.ScheddSock,
		"FAAS_APID_REQUEST_TELEMETRY_SOCKET="+filepath.Join(h.SockDir, "request_telemetry.sock"),
		apidAuthSocketEnv(h.SockDir),
		"FAAS_GATEWAY_WAKE_AHEAD_STATE_DIR="+filepath.Join(dir, "wake-ahead"),
		"FAAS_APPS_DOMAIN="+testDomain,
		"FAAS_NODE_NAME="+nodeName,
	)
	env = append(env, gatewaydDurableEnv(dir)...)
	env = append(env, gatewaydFleetKeyEnv(t, h.TmpDir))
	env = append(env, extraEnv...)
	h.procs = append(h.procs, startProc(t, h.BinDir, "gatewayd-internal", env))
	waitReadyz(t, controlAddr, 30*time.Second)
	return "http://" + publicAddr, "http://" + controlAddr, filepath.Join(dir, "gatewayd-internal.sock")
}

// startGatewaydPublic boots the public edge next to gatewayd-internal. It is
// opt-in because most metal tests only need the internal HTTP path; the raw
// TCP acceptance test needs the real gatewayd-public/tcpd composition.
// prepareRealtimed fixes realtimed's socket before any daemon starts, so
// apid and gatewayd-internal reach it.
func (h *Harness) prepareRealtimed(which Which, extraEnv []string) []string {
	if which&Realtimed == 0 {
		return extraEnv
	}
	h.RealtimeSock = filepath.Join(h.SockDir, "realtimed.sock")
	return append([]string{"FAAS_REALTIME_SOCKET=" + h.RealtimeSock}, extraEnv...)
}

// startRealtimed boots realtimed after apid: on a single box it reads
// retained history, tickets and fleet state from apid's request-telemetry
// socket. Callers pass the preview flags they exercise in extraEnv.
func startRealtimed(t *testing.T, h *Harness, bin string, extraEnv []string) {
	t.Helper()
	if err := ensureRealtimed(bin); err != nil {
		t.Fatal(err)
	}
	outbox := filepath.Join(h.TmpDir, "realtime-outbox")
	if err := os.MkdirAll(outbox, 0o700); err != nil {
		t.Fatalf("e2etest: mkdir realtime outbox: %v", err)
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"FAAS_REALTIME_SOCKET=" + h.RealtimeSock,
		"FAAS_REALTIME_CALLBACK_OUTBOX=" + outbox,
		"FAAS_REALTIME_HEALTH_LISTEN=" + freeTCPAddr(t),
		"FAAS_REALTIME_HISTORY_TARGET=" + filepath.Join(h.SockDir, "request_telemetry.sock"),
	}
	env = append(env, extraEnv...)
	h.procs = append(h.procs, startProc(t, bin, "realtimed", env))
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(h.RealtimeSock); err == nil {
			return
		}
		if time.Now().After(deadline) {
			dumpProcs(t)
			t.Fatalf("e2etest: realtimed did not create %s", h.RealtimeSock)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func startGatewaydPublic(t *testing.T, h *Harness, bin, dbURL string, extraEnv []string) {
	t.Helper()
	if h.ScheddSock == "" {
		t.Fatal("e2etest: gatewayd-public requires schedd")
	}
	publicAddr := freeTCPAddr(t)
	controlAddr := freeTCPAddr(t)
	internalSocket := filepath.Join(h.SockDir, "gatewayd-internal.sock")
	env := gatewaydPublicEnv(dbURL, publicAddr, controlAddr, internalSocket, h.ScheddSock, h.SockDir, extraEnv)
	h.procs = append(h.procs, startProc(t, bin, "gatewayd-public", env))
	h.GatewayPublicURL = "http://" + publicAddr
	h.GatewayPublicControlURL = "http://" + controlAddr
	waitReadyz(t, controlAddr, 30*time.Second)
}

// apidAuthSocketEnv gives a test's apid and gateways their own auth socket.
// Gateways resolve API keys through apid (ADR 20261029202403); on the shared
// /run/faas/auth.sock default, parallel tests' gateways reached another
// test's apid and rejected every key.
func apidAuthSocketEnv(sockDir string) string {
	return "FAAS_APID_AUTH_SOCKET=" + filepath.Join(sockDir, "auth.sock")
}

func gatewaydPublicEnv(dbURL, publicAddr, controlAddr, internalSocket, scheddSock, sockDir string, extraEnv []string) []string {
	env := append(testEnvCommon(dbURL),
		apidAuthSocketEnv(sockDir),
		"FAAS_PUBLIC_LISTEN_ADDR="+publicAddr,
		"FAAS_PUBLIC_CONTROL_ADDR="+controlAddr,
		"FAAS_INTERNAL_SOCKET="+internalSocket,
		"FAAS_OTEL_SPANS_WRITER_ENABLED=false",
		"FAAS_TCPD_SCHEDD_TARGET=unix://"+scheddSock,
		"FAAS_UDPD_SCHEDD_TARGET=unix://"+scheddSock,
		"FAAS_APPS_DOMAIN="+testDomain,
	)
	env = append(env, extraEnv...)
	return env
}

// reserveGatewayAddresses chooses and holds the public and control ports
// before schedd's TOML is rendered. The listeners stay open while apid and
// schedd boot, then startGatewayd releases them immediately before exec so a
// second local process cannot claim one of the configured ports in between.
func reserveGatewayAddresses(t *testing.T, h *Harness) {
	t.Helper()
	public, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("e2etest: reserve gateway public address: %v", err)
	}
	control, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = public.Close()
		t.Fatalf("e2etest: reserve gateway control address: %v", err)
	}
	h.gatewayPublicReservation = public
	h.gatewayControlReservation = control
	h.gatewayPublicAddr = public.Addr().String()
	h.gatewayControlAddr = control.Addr().String()
}

// releaseGatewayAddressReservations closes the held gateway listeners. It is
// safe to call more than once: startup calls it immediately before launching
// gatewayd and test cleanup calls it again for failed/partial boots.
func (h *Harness) releaseGatewayAddressReservations() {
	if h == nil {
		return
	}
	if h.gatewayPublicReservation != nil {
		_ = h.gatewayPublicReservation.Close()
		h.gatewayPublicReservation = nil
	}
	if h.gatewayControlReservation != nil {
		_ = h.gatewayControlReservation.Close()
		h.gatewayControlReservation = nil
	}
}

func startGatewaySynthStub(t *testing.T, h *Harness) {
	t.Helper()
	if h.SockDir == "" {
		t.Fatal("e2etest: gateway synth stub requires a socket directory")
	}
	path := filepath.Join(h.SockDir, "gatewayd-internal.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("e2etest: listen gateway synth stub: %v", err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/invocations:dispatch" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"state":"dispatching","status_code":200,"result":{"ok":true}}`)
	})}
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
	})
}

// testEnvCommon returns the env every daemon gets in the harness:
//   - DATABASE_URL  (per-test schema via search_path injection in the
//     caller; the daemon's pool therefore targets the same schema the
//     test seeded rows in)
//   - FAAS_SKIP_SOCKET_GROUP=1 — see package doc comment. Without it,
//     the daemon's wire.ListenOrRecreateByName errors on a host without
//     the `faas` group, which is every CI runner and dev Mac. Production
//     deploys have the group; the ansible role creates it at bootstrap.
//   - FAAS_APP_ERRORS_ENABLED=false — ADR-096 / PR-B flipped the
//     kill-switch to default-on in cmd/apid/main.go, which now tries
//     to bind /run/faas/app_errors.sock in runAppErrorsServer on every
//     apid boot. The CI runner / dev Mac lacks the `faas-apid` user
//     that the listener boot probes (config.go:144-149); the lookup
//     returns an error and the apid never reaches the main HTTP
//     listener, so e2e `waitTCP(t, addr, 30s)` exhausts and every
//     test reports "did not accept within 30s". Production deploys
//     have the user (the systemd unit runs as `faas-apid`); the e2e
//     harness sets this off so the apid skips the new gRPC listener
//     and the main HTTP path boots cleanly. The reader-path handlers
//     (cmd/apid/handlers_app_errors.go) are not affected — they read
//     from the SQL store regardless of the gRPC listener state.
//   - FAAS_REQUEST_TELEMETRY_ENABLED=false — ordinary E2E fixtures disable
//     the optional request-telemetry recorder. The listener still starts so
//     durable consumer usage remains available; both APID launch paths set
//     FAAS_APID_REQUEST_TELEMETRY_SOCKET to a per-test Unix socket.
//   - FAAS_MFA_RECOVERY_HMAC_KEY=<per-test hex> — see Harness
//     .RecoveryHMACKeyHex. apid refuses to boot without a recovery
//     HMAC key (cmd/apid/main.go:loadOrGenerateRecoveryHMACKey); the
//     audit-hmac Warn-and-zero-key fallback that previously let the
//     e2e harness boot apid with no secrets at all does NOT apply
//     here. We generate a fresh per-test key so two tests running
//     in parallel don't share a key (and so a leaked key from one
//     test's debug output is useless for the next test's recovery
//     codes). The key is in-memory only — the test never persists
//     it to disk — so a reboot of the daemon in the middle of the
//     test is unsupported (matches production "key stable across
//     boot" semantics only if the operator persists it).
//   - PATH / HOME inherited so go-built daemons can `exec.LookPath`
//     helpers (notably firecracker, which schedd warns about but does
//     not require for the meterd quota gate).
//   - FAAS_HOST_HMAC_KEY_PATH=<per-test 0o400 file> — see Harness
//     .HostHMACKeyPath. ADR-117 PR-C widens the sealed envelope with
//     a 16-hex value_hash (HMAC-SHA256 over plaintext, keyed by a
//     per-host 32-byte key). apid refuses to start without this file
//     present (cmd/apid/main.go::loadHostHMACKey); the harness writes
//     a fresh crypto/rand-32-byte file at 0o400 in the per-test
//     TmpDir so the e2e path exercises the production posture
//     (missing/mode-wrong → refuse-to-start). Parallel tests get
//     independent keys.
func testEnvCommon(dbURL string) []string {
	env := []string{
		"DATABASE_URL=" + dbURL,
		"FAAS_SKIP_SOCKET_GROUP=1",
		// ADR-20261023115741: e2e suites exercise preview capabilities, and
		// apid, schedd, githubd and gatewayd-internal all decide the flags.
		"FAAS_CAPABILITY_FLAGS_RELEASE_ALL=1",
		"FAAS_APP_ERRORS_ENABLED=false",
		// The retained spans writer is production-default-on, but ordinary
		// E2E daemons run unprivileged and do not need its /run/faas socket.
		// Tests for the writer opt in with a per-test socket path.
		"FAAS_OTEL_SPANS_WRITER_ENABLED=false",
		"FAAS_REQUEST_TELEMETRY_ENABLED=false",
		// apid's domain doctor (on by default) probes real DNS every 30 s
		// and revokes a verified custom domain as dns_drifted after two
		// mismatches. Tests seed verified domains with no DNS
		// (seedRouteSubstitute), so a test running past about a minute had
		// its hosts turn into 404s mid-run. A test of the doctor passes
		// FAAS_DOMAIN_DOCTOR_ENABLED=true in its extra env; the last value
		// wins (os/exec keeps the last duplicate).
		"FAAS_DOMAIN_DOCTOR_ENABLED=false",
		// ADR-115 D5 / PR #1191 C2: pkg/mail/factory refuses to boot
		// when FAAS_MAIL_TRANSPORT is unset on a non-dev box. Every
		// e2e boot is a dev box for this purpose; without the
		// override the daemon exits with ErrMailUnsetInProd before
		// the listener binds. Explicit FAAS_DEV=1 is the same
		// escape hatch the spec's CI box uses, and keeps the
		// contract visible in the harness (rather than papering
		// over it by setting FAAS_MAIL_TRANSPORT=log here).
		"FAAS_DEV=1",
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		// E2E daemons use the Paddle placeholder credentials below and
		// must opt out of the production Polar default explicitly.
		"FAAS_BILLING_PROVIDER=paddle",
		// PR #962 CRIT-2: paddle.NewProvider rejects empty / whitespace
		// apiKey at construction. The e2e harness boots apid + meterd
		// via startProc; the boot path is daemon-real (exec.Cmd, not
		// deps injection). Without a sandbox-shaped key here, every
		// boot fatals with "cannot push usage without apiKey" and
		// every test that waits for a listener bound reports a
		// misleading "port not bound" timeout. The pdl_* placeholder
		// is what FAAS_PADDLE_SANDBOX=1 expects; the SDK accepts it
		// and only rejects on auth at runtime, which is fine because
		// no e2e test reaches a real Paddle call. The dedicated
		// paddle_sandbox_e2e tests under cmd/e2e/billing_paddle_sandbox
		// override these via secrets/.env.sandbox (PR-D workflow +
		// `make e2e-sandbox`) and are unaffected.
		"FAAS_PADDLE_SANDBOX=1",
		"FAAS_PADDLE_API_KEY=pdl_test_e2e_placeholder",
		"FAAS_PADDLE_WEBHOOK_SECRET=whk_test_e2e_placeholder",
	}
	env = append(env, forwardedStorageEnv()...)
	if currentHarness != nil && currentHarness.grants != nil {
		env = append(env, currentHarness.grants.controlEnv...)
	}
	env = append(env, forwardedLogArchiveEnv()...)
	// Every artifact consumer, including schedd's layer verifier, must read
	// the same per-test app store that imaged publishes into.
	if currentHarness != nil && currentHarness.ImagedTmp != "" {
		env = append(env, "FAAS_APPS_ROOT="+currentHarness.ImagedTmp)
	}
	if currentHarness != nil && currentHarness.RecoveryHMACKeyHex != "" {
		env = append(env, "FAAS_MFA_RECOVERY_HMAC_KEY="+currentHarness.RecoveryHMACKeyHex)
	}
	// apid refuses to boot without an audit HMAC key it can keep; it
	// mints one into this per-test file on first boot.
	if currentHarness != nil && currentHarness.TmpDir != "" {
		env = append(env, "FAAS_AUDIT_HMAC_KEY_FILE="+filepath.Join(currentHarness.TmpDir, "audit-hmac.key"))
	}
	if currentHarness != nil && currentHarness.HostHMACKeyPath != "" {
		env = append(env, "FAAS_HOST_HMAC_KEY_PATH="+currentHarness.HostHMACKeyPath)
	}
	return env
}

// vmmdEnv builds the environment for the harness's vmmd.
//
// scheddSock is the harness's schedd socket, or "" when this configuration
// runs no schedd. When present it overrides vmmd's schedd target, which
// cmd/vmmd otherwise defaults to the PRODUCTION socket
// (unix:///run/faas/schedd.sock). That path is guaranteed absent here: the
// native gate stops the production daemons for the duration of the run, and
// every harness daemon listens on a per-test socket. Leaving the default in
// place made vmmd's liveness loop fail with
//
//	liveness_conn_err: dial unix /run/faas/schedd.sock:
//	  connect: no such file or directory
//
// and tear down builder microVMs that had cold-booted correctly
// (cold_boot_ms=40, total_ms=107) with exit_code=-1. Downstream that reads as
// "build exited -1" with a zero-byte build log — a broken build rather than a
// health probe dialling the wrong address.
//
// An empty scheddSock deliberately leaves the variable unset rather than
// injecting an empty target, which would dial nothing at all.
func vmmdEnv(dbURL, cfgPath, scheddSock string) []string {
	env := append(testEnvCommon(dbURL),
		"FAAS_VMMD_CONFIG="+cfgPath,
		// vmmd reads its own DSN variable, not DATABASE_URL. Without a store
		// it cannot resolve the default-local node, and since ADR-471's
		// durable failure reporting (#4127) a vmmd with a scheduler target
		// but no node ID refuses to start.
		"FAAS_VMMD_DBURL="+dbURL,
	)
	if currentHarness != nil {
		env = append(env, "FAAS_VMMD_STREAM_BRIDGE_PATH="+filepath.Join(currentHarness.BinDir, "vmmd-stream-bridge"))
		env = append(env, "FAAS_VMMD_RAW_BRIDGE_PATH="+filepath.Join(currentHarness.BinDir, "vmmd-raw-bridge"))
		env = append(env, "FAAS_VMMD_TCP_BRIDGE_PATH="+filepath.Join(currentHarness.BinDir, "vmmd-tcp-bridge"))
		env = append(env, "FAAS_VMMD_UDP_BRIDGE_PATH="+filepath.Join(currentHarness.BinDir, "vmmd-udp-bridge"))
	}
	if scheddSock != "" {
		env = append(env, "FAAS_VMMD_SCHEDD_TARGET=unix://"+scheddSock)
	}
	if currentHarness != nil && currentHarness.grants != nil {
		env = append(env, currentHarness.grants.computeEnv...)
	}
	// Outward NIC for tenant egress NAT. vmmd defaults to "eth0"
	// (pkg/netns.DefaultHostPolicy.PublicIface) and production overrides it
	// per host via a systemd drop-in, because the name is provider-specific.
	// The gate's node has no eth0 — its NIC is ens4 — so without this the
	// masquerade rule targets a missing interface and every builder microVM
	// boots fine and then has no egress, dying at guest-init's 5s DNS
	// preflight with "registry DNS preflight: signal: killed" and a 0-byte
	// build log. The runner resolves the value from the host and exports it;
	// unset (ordinary CI, where no VM does egress) keeps vmmd's default.
	if iface := os.Getenv("FAAS_PUBLIC_IFACE"); iface != "" {
		env = append(env, "FAAS_PUBLIC_IFACE="+iface)
	}
	// vmmd tuning knobs a benchmark or acceptance run may set explicitly
	// (prepared networks, restore concurrency/prefetch, a private resource
	// journal on a shared host). Unset keeps vmmd's own defaults.
	for _, name := range []string{
		"FAAS_BRIDGE_UNPRIVILEGED",
		"FAAS_PREPARED_NETWORKS",
		"FAAS_RESTORE_CONCURRENCY",
		"FAAS_RESTORE_PREFETCH",
		"FAAS_VMMD_RESOURCE_JOURNAL_DIR",
	} {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// forwardedStorageEnv passes the host's artifact-storage configuration
// through to the daemon subprocesses.
//
// startProc hands each daemon an explicit environment rather than
// os.Environ(), so anything the harness does not name is simply absent. For
// storage that default is not neutral: with no backend selected pkg/storage
// falls back to the local backend rooted at /srv/fc. On a CI box that is
// right — nothing else is there. On a real node backed by an OCI registry it
// is wrong in a way that only shows up deep in a cold boot, because imaged
// staged the runtime bases and their Grype scan sidecars into the registry
// while the harness's vmmd reads an empty /srv/fc/scans and refuses to boot
// with "scan sidecar missing" (issue #299). Measured on compute node 2,
// 2026-09-14: the builder base's sidecar was present and CRITICAL-clean in
// the node's OCI store the whole time.
//
// Only variables actually set in the harness process are forwarded, so a CI
// run — where the runner exports none of them — keeps the local default and
// behaves exactly as before. The names come from the env contract rather
// than string literals here: pkg/daemonunitspec is the single registry, and
// duplicating the names is how they drift.
// forwardedLogArchiveEnv passes a test's runtime-log archive configuration to
// the daemons: vmmd ships retired lines, gatewayd-internal serves ?archive=1
// reads. A test that runs the archive end to end sets these before Start;
// otherwise none is set and the archive stays off, as before.
func forwardedLogArchiveEnv() []string {
	var out []string
	for _, name := range []string{
		logarchive.EnvBucket, logarchive.EnvEndpoint, logarchive.EnvRegion, logarchive.EnvAuthMode,
		logarchive.EnvKeyID, logarchive.EnvSecret, logarchive.EnvCredentialsPath, logarchive.EnvInterval,
		logarchive.EnvRetentionDays, logarchive.EnvLocalBytesMax, logarchive.EnvSpoolRoot, logarchive.EnvVMMDSpoolRoot,
	} {
		if v, ok := os.LookupEnv(name); ok && v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}

func forwardedStorageEnv() []string {
	var out []string
	for _, name := range daemonunitspec.ArtifactStorageEnvNames() {
		if v, ok := os.LookupEnv(name); ok && v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}

// newRecoveryHMACKeyHex returns a fresh 64-char hex string (32 bytes
// when decoded) suitable for FAAS_MFA_RECOVERY_HMAC_KEY. Per-test
// uniqueness is the point — see the doc on Harness.RecoveryHMACKeyHex.
// On the astronomically unlikely chance that crypto/rand fails we
// Fatalf the test rather than return an empty key (which would let
// apid refuse-to-start and the harness report a misleading
// timeout-from-port-not-bound as the boot failure).
func newRecoveryHMACKeyHex(t *testing.T) string {
	t.Helper()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("e2etest: crypto/rand for recovery HMAC key: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// newHostHMACKeyFile writes a fresh 32-byte file (mode 0o400) into
// the harness's per-test TmpDir and returns the path. apid's
// loadHostHMACKey expects raw 32 bytes (NOT hex-encoded) at the
// FAAS_HOST_HMAC_KEY_PATH. The 0o400 perm matches the
// production posture so the e2e path exercises the same
// 503 / refuse-to-start branch. The file is fresh per test
// (crypto/rand) so two parallel tests don't share a key, and
// so a leaked key from one test's debug output is useless for
// the next test's value_hash discriminator.
// internalSvcKeyEnv gives this harness its own internal-service signing key:
// schedd mints workflow and exclusive-operation tokens with the private half
// and gatewayd-internal verifies them with the public half. Without it
// gatewayd-internal has no verifier and answers every workflow step with 500,
// and schedd falls back to whatever key the host has at
// /etc/faas/secrets/internal-svc. A caller that sets either variable keeps it.
func internalSvcKeyEnv(t *testing.T, dir string, extraEnv []string) []string {
	t.Helper()
	for _, entry := range extraEnv {
		if strings.HasPrefix(entry, "FAAS_INTERNAL_SVC_KEY_PATH=") || strings.HasPrefix(entry, "FAAS_INTERNAL_SVC_PUBKEYS=") {
			return nil
		}
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("e2etest: internal-svc key: %v", err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatalf("e2etest: internal-svc key: %v", err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatalf("e2etest: internal-svc key: %v", err)
	}
	keyPath := filepath.Join(dir, "internal-svc-schedd.ed25519")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}), 0o600); err != nil {
		t.Fatalf("e2etest: write internal-svc key: %v", err)
	}
	pubkeys, err := json.Marshal(map[string]string{"schedd": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))})
	if err != nil {
		t.Fatalf("e2etest: internal-svc pubkeys: %v", err)
	}
	return []string{"FAAS_INTERNAL_SVC_KEY_PATH=" + keyPath, "FAAS_INTERNAL_SVC_PUBKEYS=" + string(pubkeys)}
}

func newHostHMACKeyFile(t *testing.T, dir string) string {
	t.Helper()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("e2etest: crypto/rand for host HMAC key: %v", err)
	}
	path := filepath.Join(dir, "host.hmac.key")
	if err := os.WriteFile(path, b[:], 0o400); err != nil {
		t.Fatalf("e2etest: write host HMAC key file %s: %v", path, err)
	}
	return path
}

// writeScheddSignPub generates a fresh ECDSA P-256 keypair (the
// canonical cosign signer/verifier surface — see ADR-038 + the
// `faas sign-keys init` subcommand) and writes the public half into
// h.SockDir at the canonical path + 0444 mode so schedd's fail-loud
// load at cmd/schedd/main.go:232-239 doesn't reject the boot.
//
// Production deploys read /etc/faas/secrets/sign-pub.pem (the
// FAAS_SIGN_PUB env override defaults to that); the harness sets
// FAAS_SIGN_PUB to the temp-dir path so the test subprocess sees the
// test-generated pub key. Without this helper, schedd would exit
// immediately and every test that boots schedd would race the 30s
// startProc deadline (or — once started — silently skip the
// verification path the rest of the PR adds).
//
// Cleanup is automatic via h.TmpDir (t.TempDir).
func writeScheddSignPub(t *testing.T, h *Harness) string {
	t.Helper()
	privPEM, pubPEM, err := cosign.GenerateKeyPair()
	if err != nil {
		t.Fatalf("e2etest: generate cosign keypair: %v", err)
	}
	pubPath := filepath.Join(h.SockDir, "sign-pub.pem")
	if err := os.WriteFile(pubPath, pubPEM, 0o444); err != nil {
		t.Fatalf("e2etest: write sign-pub.pem: %v", err)
	}

	// Write the PRIVATE half too, and remember it for imagedEnv.
	//
	// This used to discard it, so imaged kept signing with the host's
	// /etc/faas/secrets/sign.key while schedd verified against this freshly
	// generated public key — a different keypair. Every snapshot prime then
	// failed with
	//
	//	snapshot prime failed: sig_invalid: signature does not match ext4:
	//	ECDSA P-256 verification failed for layer
	//
	// and the deployment went to `failed`, so no build test could ever reach
	// `live`. Signer and verifier must come from ONE keypair; generating one
	// and using half of it is what made this look like a signing bug rather
	// than a wiring bug.
	privPath := filepath.Join(h.SockDir, "sign.key")
	if err := os.WriteFile(privPath, privPEM, 0o400); err != nil {
		t.Fatalf("e2etest: write sign.key: %v", err)
	}
	h.SignKeyPath = privPath
	return pubPath
}

// ensureSignPub writes the harness keypair once and returns the public half.
func (h *Harness) ensureSignPub(t *testing.T) string {
	t.Helper()
	if h.signPubPath == "" {
		h.signPubPath = writeScheddSignPub(t, h)
	}
	return h.signPubPath
}

// startMeterd boots meterd against the test's schedd unix socket. The
// Stripe push is intentionally disabled — STRIPE_API_KEY is left blank,
// which the meterd wire-up warns about and the stripex SDK call skips
// (issue #52 acceptance path uses an empty apiKey surface anyway).
//
// extraEnv is appended last so a test can inject FAAS_QUOTA_INTERVAL for
// the "parked within one tick" gate (60s default would make the test
// take a minute). Pass nil from the no-extras path inside Start.
//
// meterd does NOT expose a listener socket (issue #52 surface) — no
// waitTCP / waitUnix after startProc.
func startMeterd(t *testing.T, h *Harness, bin, dbURL string, extraEnv ...[]string) {
	t.Helper()
	env := append(testEnvCommon(dbURL),
		"FAAS_SCHEDD_ADDR="+h.ScheddSock,
	)
	for _, e := range extraEnv {
		env = append(env, e...)
	}
	h.meterdBin, h.meterdEnv = bin, append([]string(nil), env...)
	h.procs = append(h.procs, startProc(t, bin, "meterd", env))
}

// RestartMeterd launches a fresh meterd with the retained environment, so a
// test can prove that work meterd owns (canary progression, release notices)
// resumes from durable state after a meterd restart.
func (h *Harness) RestartMeterd() error {
	if h == nil || h.T == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	if h.meterdBin == "" || len(h.meterdEnv) == 0 {
		return fmt.Errorf("e2etest: meterd launch recipe unavailable")
	}
	if err := h.KillMeterd(); err != nil {
		return err
	}
	procs := h.procs[:0]
	for _, candidate := range h.procs {
		if candidate != nil && filepath.Base(candidate.Path) == "meterd" && candidate.ProcessState != nil {
			continue
		}
		procs = append(procs, candidate)
	}
	h.procs = procs
	h.procs = append(h.procs, startProc(h.T, h.meterdBin, "meterd", append([]string(nil), h.meterdEnv...)))
	h.requireDaemonsAlive(h.T)
	return nil
}

// stop SIGTERMs every daemon, waits up to 5s, then SIGKILL stragglers. Owns
// the single cmd.Wait per process — startProc must not call it (would race).
//
// Every daemon's stdout/stderr is dumped to the test log on teardown —
// including a clean exit — so a quota-not-flipping e2e failure has the
// meterd loop's last words to bisect with. The buffer is otherwise lost
// when startProc's bytes.Buffer is GC'd; surfacing it always is cheaper
// than re-running with -v on a CI flake (issue #52 PR #59 follow-up).
func (h *Harness) stop() {
	h.releaseGatewayAddressReservations()
	// Builders, snapshot workers, and the scheduler need VMMD and the gateway
	// while draining. Stopping their RPC dependencies at the same time can
	// strand a microVM during a final capture or cancelled build.
	var draining, remaining []*exec.Cmd
	for _, p := range h.procs {
		needsRuntime := false
		for _, arg := range p.Args {
			if isVMMDProc(p) {
				break
			}
			switch filepath.Base(arg) {
			case "builderd", "imaged", "schedd":
				needsRuntime = true
			}
		}
		if needsRuntime {
			draining = append(draining, p)
		} else {
			remaining = append(remaining, p)
		}
	}
	h.stopProcs(draining)
	h.destroyLiveVMs(remaining)
	h.stopProcs(remaining)
}

func (h *Harness) stopProcs(procs []*exec.Cmd) {
	for _, p := range procs {
		if p.Process == nil {
			continue
		}
		if isVMMDProc(p) {
			_ = stopVMMD(p)
			continue
		}
		_ = p.Process.Signal(syscall.SIGTERM)
	}
	for _, proc := range procs {
		if proc.Process == nil || proc.ProcessState != nil {
			continue
		}
		done := make(chan struct{})
		go func(p *exec.Cmd) {
			_ = p.Wait()
			close(done)
		}(proc)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if vmmdUnitOf(proc) != "" {
				_ = killVMMD(proc)
			}
			_ = proc.Process.Kill()
			<-done
		}
		// Always dump the daemon's last words so an e2e t.Fatalf has
		// meterd's quota-tick output to reason about.
		if buf, ok := proc.Stdout.(*safeBuffer); ok {
			h.T.Logf("e2etest: %s final state=%v\n%s",
				filepath.Base(proc.Path), proc.ProcessState, buf.String())
		}
	}
}

// Stop terminates every daemon subprocess owned by this Harness
// immediately, without waiting for the test's t.Cleanup. Used by
// e2e tests that need to release shared resources (Postgres
// connections held by an apid pool, in-flight LISTEN goroutines,
// etc.) between two boot phases — see
// cmd/e2e/secrets_rotate_box_e2e_test.go::TestRekeyRunnerPg.
//
// Calls unexported stop() once. Idempotent: a second call after
// the daemons are already reaped is a no-op (the inner loop
// short-circuits on p.ProcessState != nil). The shared test pool
// (h.Pool) is NOT closed here — that's owned by pgtest.Open's
// t.Cleanup. Closing the pool mid-test would deadlock the next
// StartWithEnv call.
//
// ADR-094: the L2 fix for PR-823's TestRekeyRunnerPg flake. The
// listener-bind timeout (`127.0.0.1:<port> did not accept within
// 10s`) was caused by phase 2's apid racing phase 1's
// already-running bgBefore goroutines for the shared Postgres
// max_connections=100 budget. Calling Stop between phases
// removes phase 1 from contention so phase 2 boots cleanly.
func (h *Harness) Stop() {
	if h == nil {
		return
	}
	h.stop()
}

// SetScheddEnv updates one environment entry in the retained schedd launch
// recipe. It is intentionally separate from os.Setenv: daemon children get a
// snapshot of the environment at exec time, so callers should follow this
// with RestartSchedd when they need the value to take effect.
func (h *Harness) SetScheddEnv(key, value string) error {
	if h == nil || h.T == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	if key == "" || strings.ContainsAny(key, "=\x00") {
		return fmt.Errorf("e2etest: invalid schedd env key %q", key)
	}
	entry := key + "=" + value
	found := false
	for i, existing := range h.scheddEnv {
		if strings.HasPrefix(existing, key+"=") {
			h.scheddEnv[i] = entry
			found = true
		}
	}
	if !found {
		h.scheddEnv = append(h.scheddEnv, entry)
	}
	return nil
}

// ScheddEnvValue reads the retained launch environment, honoring the final
// occurrence just as exec.Cmd does when its environment contains duplicates.
func (h *Harness) ScheddEnvValue(key string) string {
	if h == nil {
		return ""
	}
	for i := len(h.scheddEnv) - 1; i >= 0; i-- {
		if strings.HasPrefix(h.scheddEnv[i], key+"=") {
			return strings.TrimPrefix(h.scheddEnv[i], key+"=")
		}
	}
	return ""
}

// KillSchedd terminates and reaps the schedd child, leaving the rest of the
// harness alive. Reaping here is important because Harness.stop owns the
// single Wait call for every process it starts.
func (h *Harness) KillSchedd() error {
	return h.killChild("schedd")
}

// KillMeterd terminates and reaps meterd, the canary progression worker.
// The safe-release drill uses it to prove a defaulted canary falls back to
// an immediate cutover once the worker lease expires (ADR-1446).
func (h *Harness) KillMeterd() error {
	return h.killChild("meterd")
}

// DumpStacks asks the named daemon for its goroutine stacks with SIGQUIT,
// which the Go runtime prints to the captured output before exiting, so a
// failing test's DumpLogs shows where a stuck daemon waits.
func (h *Harness) DumpStacks(name string) error {
	if h == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	for _, proc := range h.procs {
		if proc == nil || proc.Process == nil || filepath.Base(proc.Path) != name || proc.ProcessState != nil {
			continue
		}
		if err := proc.Process.Signal(syscall.SIGQUIT); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("e2etest: SIGQUIT %s: %w", name, err)
		}
		// The runtime exits after printing; reap it so the buffer is complete.
		_ = proc.Wait()
		return nil
	}
	return fmt.Errorf("e2etest: %s process not found", name)
}

// KillImaged terminates and reaps imaged, for a test that needs only what
// imaged staged at startup and no builds of the deployments it then writes.
func (h *Harness) KillImaged() error {
	return h.killChild("imaged")
}

func (h *Harness) killChild(name string) error {
	if h == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	for _, proc := range h.procs {
		if proc == nil || proc.Process == nil || childName(proc) != name {
			continue
		}
		if proc.ProcessState == nil {
			if err := proc.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return fmt.Errorf("e2etest: kill %s: %w", name, err)
			}
			if err := proc.Wait(); err != nil {
				// A signal exit is the expected result of this fault injection.
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					return fmt.Errorf("e2etest: reap %s: %w", name, err)
				}
			}
			h.markKilled(proc)
		}
		h.markDaemonStopped(proc)
		return nil
	}
	return fmt.Errorf("e2etest: %s process not found", name)
}

// childName is the daemon a harness child runs: its binary, or, for a daemon
// started under setpriv (imaged, see imagedCommandPrefix), the binary after "--".
func childName(cmd *exec.Cmd) string {
	name := filepath.Base(cmd.Path)
	if name != "setpriv" && name != "sudo" {
		return name
	}
	for i, arg := range cmd.Args {
		if arg != "--" {
			continue
		}
		for _, next := range cmd.Args[i+1:] {
			if next != "env" && !strings.Contains(next, "=") {
				return filepath.Base(next)
			}
		}
	}
	return name
}

// RestartSchedd launches a fresh schedd with the retained config and env.
// The method is a small, test-only fault-injection seam; production code
// continues to supervise schedd through its service manager.
func (h *Harness) RestartSchedd() error {
	return h.RestartScheddContext(context.Background())
}

// RestartScheddContext propagates the caller's context to the database update.
func (h *Harness) RestartScheddContext(ctx context.Context) error {
	if h == nil || h.T == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	if h.scheddConfigPath == "" || h.ScheddSock == "" {
		return fmt.Errorf("e2etest: schedd launch recipe unavailable")
	}
	if err := h.KillSchedd(); err != nil {
		return err
	}
	// KillSchedd has reaped the prior process. It is no longer owned by
	// Stop and must not be treated as a failed daemon when checking the
	// replacement's startup health.
	procs := h.procs[:0]
	for _, candidate := range h.procs {
		if candidate != nil && filepath.Base(candidate.Path) == "schedd" && candidate.ProcessState != nil {
			continue
		}
		procs = append(procs, candidate)
	}
	h.procs = procs
	_ = os.Remove(h.ScheddSock)
	proc := startProc(h.T, h.BinDir, "schedd", append([]string(nil), h.scheddEnv...))
	h.procs = append(h.procs, proc)
	waitUnix(h.T, h.ScheddSock, 30*time.Second)
	setDefaultLocalScheddTargetContext(h.T, ctx, h.Pool, h.ScheddSock, h.VMMDSock)
	h.requireDaemonsAlive(h.T)
	return nil
}

// StartScheddPeer starts a second scheduler in the same disposable harness.
// It uses the same database and VMMD, with separate listener addresses.
func (h *Harness) StartScheddPeer(t *testing.T) string {
	t.Helper()
	config, err := os.ReadFile(h.scheddConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(h.SockDir, "schedd-peer.sock")
	metrics := freeTCPAddr(t)
	primaryMetrics := strings.TrimSuffix(strings.TrimPrefix(h.ScheddMetricsURL, "http://"), "/metrics")
	oldSocket := fmt.Sprintf("socket_path = %q", h.ScheddSock)
	oldMetrics := fmt.Sprintf("metrics_addr = %q", primaryMetrics)
	if !strings.Contains(string(config), oldSocket) || !strings.Contains(string(config), oldMetrics) {
		t.Fatal("scheduler peer could not isolate its listeners")
	}
	peerConfig := strings.NewReplacer(oldSocket, fmt.Sprintf("socket_path = %q", socket),
		oldMetrics, fmt.Sprintf("metrics_addr = %q", metrics)).Replace(string(config))
	path := filepath.Join(t.TempDir(), "schedd-peer.toml")
	if err := os.WriteFile(path, []byte(peerConfig), 0600); err != nil {
		t.Fatal(err)
	}
	env := append(append([]string(nil), h.scheddEnv...), "FAAS_SCHEDD_CONFIG="+path)
	h.procs = append(h.procs, startProc(t, h.BinDir, "schedd", env))
	waitUnix(t, socket, 30*time.Second)
	h.requireDaemonsAlive(t)
	return "http://" + metrics + "/metrics"
}

// vmmdExtraConfigEnv carries extra vmmd.toml lines from OverrideVMMDConfig.
const vmmdExtraConfigEnv = "FAAS_E2E_VMMD_EXTRA_TOML"

// OverrideVMMDConfig appends lines to the harness's vmmd.toml for one test,
// e.g. the vmmd restart adoption switches.
func OverrideVMMDConfig(t *testing.T, lines string) {
	t.Helper()
	t.Setenv(vmmdExtraConfigEnv, lines)
}

// PlannedRestartVMMD stops vmmd as its service manager does on a release
// (SIGTERM, a planned stop) and starts a fresh one with the retained config
// and env. With adoption configured, the guests outlive the first process
// and the second adopts them (vmmd restart adoption ADR). RestartVMMD is the
// crash form.
func (h *Harness) PlannedRestartVMMD(stopTimeout time.Duration) error {
	if h == nil || h.T == nil || h.VMMDSock == "" || len(h.vmmdLaunchEnv) == 0 {
		return fmt.Errorf("e2etest: vmmd launch recipe unavailable")
	}
	var old *exec.Cmd
	for _, proc := range h.procs {
		if proc != nil && proc.Process != nil && isVMMDProc(proc) && proc.ProcessState == nil {
			old = proc
		}
	}
	if old == nil {
		return fmt.Errorf("e2etest: vmmd process not found")
	}
	if err := stopVMMD(old); err != nil {
		return fmt.Errorf("e2etest: stop vmmd: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- old.Wait() }()
	select {
	case err := <-exited:
		var exitErr *exec.ExitError
		if err != nil && !errors.As(err, &exitErr) {
			return fmt.Errorf("e2etest: reap vmmd: %w", err)
		}
	case <-time.After(stopTimeout):
		return fmt.Errorf("e2etest: vmmd did not stop within %s", stopTimeout)
	}
	procs := h.procs[:0]
	for _, candidate := range h.procs {
		if candidate != old {
			procs = append(procs, candidate)
		}
	}
	h.procs = procs
	h.retired = append(h.retired, old)
	_ = os.Remove(h.VMMDSock)
	h.procs = append(h.procs, startProc(h.T, h.BinDir, "vmmd", append([]string(nil), h.vmmdLaunchEnv...)))
	waitUnix(h.T, h.VMMDSock, 30*time.Second)
	h.requireDaemonsAlive(h.T)
	return nil
}

// VMMDResourceJournalDir is the directory vmmd keeps its resource journal in.
func (h *Harness) VMMDResourceJournalDir() string { return h.vmmdJournalDir }

// VMMDConfigPath is the vmmd.toml the harness's vmmd runs with.
func (h *Harness) VMMDConfigPath() string { return h.vmmdConfigPath }

// VMMDPID is the live vmmd child's process ID, as a service manager reports
// its MainPID (the unit lane's adoption proof reads its environment).
func (h *Harness) VMMDPID() (int, error) {
	if h != nil {
		for _, proc := range h.procs {
			if proc != nil && proc.Process != nil && proc.ProcessState == nil && isVMMDProc(proc) {
				return proc.Process.Pid, nil
			}
		}
	}
	return 0, fmt.Errorf("e2etest: live vmmd process not found")
}

// SetVMMDEnv changes one variable of the retained vmmd launch recipe; the
// next PlannedRestartVMMD starts the successor with it. Launch entries come
// after the inherited environment, so this overrides the test's own.
func (h *Harness) SetVMMDEnv(key, value string) error {
	if h == nil || len(h.vmmdLaunchEnv) == 0 {
		return fmt.Errorf("e2etest: vmmd launch recipe unavailable")
	}
	if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, '\x00') {
		return fmt.Errorf("e2etest: invalid vmmd environment entry")
	}
	env := h.vmmdLaunchEnv[:0]
	for _, existing := range h.vmmdLaunchEnv {
		if !strings.HasPrefix(existing, key+"=") {
			env = append(env, existing)
		}
	}
	h.vmmdLaunchEnv = append(env, key+"="+value)
	return nil
}

// SetAPIDEnv updates the retained apid launch recipe without exposing private
// runtime settings to other daemons or guests. RestartAPID applies the change.
func (h *Harness) SetAPIDEnv(key, value string) error {
	if h == nil || h.T == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, '\x00') {
		return fmt.Errorf("e2etest: invalid apid environment entry")
	}
	entry := key + "=" + value
	found := false
	for i, existing := range h.apidEnv {
		if strings.HasPrefix(existing, key+"=") {
			h.apidEnv[i] = entry
			found = true
		}
	}
	if !found {
		h.apidEnv = append(h.apidEnv, entry)
	}
	return nil
}

// APIDPID identifies the live child for peer-credential checks in fault tests.
func (h *Harness) APIDPID() (int, error) {
	if h != nil {
		for _, proc := range h.procs {
			if proc != nil && proc.Process != nil && proc.ProcessState == nil && filepath.Base(proc.Path) == "apid" {
				return proc.Process.Pid, nil
			}
		}
	}
	return 0, fmt.Errorf("e2etest: live apid process not found")
}

// KillAPID terminates and reaps the apid child while leaving the rest of the
// harness alive. Reaping here is important because Harness.stop owns the
// single Wait call for every process it starts.
func (h *Harness) KillAPID() error {
	if h == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	for _, proc := range h.procs {
		if proc == nil || proc.Process == nil || filepath.Base(proc.Path) != "apid" {
			continue
		}
		if proc.ProcessState == nil {
			if err := proc.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return fmt.Errorf("e2etest: kill apid: %w", err)
			}
			if err := proc.Wait(); err != nil {
				// A signal exit is the expected result of this fault injection.
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					return fmt.Errorf("e2etest: reap apid: %w", err)
				}
			}
			h.markKilled(proc)
		}
		h.markDaemonStopped(proc)
		return nil
	}
	return fmt.Errorf("e2etest: apid process not found")
}

// RestartAPID launches a fresh apid with the retained config and environment.
// The database and all other harness daemons remain live, allowing acceptance
// tests to prove durable state survives an apid process restart.
func (h *Harness) RestartAPID() error {
	if h == nil || h.T == nil {
		return fmt.Errorf("e2etest: nil harness")
	}
	if h.apidListen == "" || len(h.apidEnv) == 0 {
		return fmt.Errorf("e2etest: apid launch recipe unavailable")
	}
	if err := h.KillAPID(); err != nil {
		return err
	}
	// KillAPID has reaped the prior process. It is no longer owned by Stop
	// and must not be treated as a failed daemon when checking the replacement.
	procs := h.procs[:0]
	for _, candidate := range h.procs {
		if candidate != nil && filepath.Base(candidate.Path) == "apid" && candidate.ProcessState != nil {
			continue
		}
		procs = append(procs, candidate)
	}
	h.procs = procs
	if h.requestTelemetrySock != "" {
		if err := os.Remove(h.requestTelemetrySock); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("e2etest: remove stale apid request telemetry socket: %w", err)
		}
	}
	proc := startProc(h.T, h.BinDir, "apid", append([]string(nil), h.apidEnv...))
	h.procs = append(h.procs, proc)
	waitTCP(h.T, h.apidListen, 30*time.Second)
	h.requireDaemonsAlive(h.T)
	return nil
}

// DaemonBinaries is every daemon the harness can start. EnsureSharedBinaries
// builds all of them once per test process; individual Start variants pick
// the subset they launch via Which.
//
// Tier A7 (ADR-070) PR-A: the legacy 'gatewayd' binary is gone (its source
// moved into cmd/gatewayd-internal/). gatewayd-public and the TCP bridge are
// included so the raw-TCP metal acceptance can boot the production path.
var DaemonBinaries = []string{"apid", "schedd", "vmmd", "imaged", "gatewayd-internal", "gatewayd-public", "meterd", "builderd", "vmmd-stream-bridge", "vmmd-raw-bridge", "vmmd-tcp-bridge", "vmmd-udp-bridge"}

// StaticHelperBinaries are built alongside the daemons but with CGO_ENABLED=0,
// because they execute inside a jailer chroot that contains no dynamic loader
// and no libc.
//
// vmmd-jail-helper is the one that matters. JailerVMM copies it into each
// instance root as /faas-mount-helper and runs it under nsenter to set up the
// jail's private device tree (resolveMountHelper in pkg/fcvm/mount_helper.go
// looks for it as a sibling of the running vmmd, falling back to the vmmd
// binary itself when absent). The harness never built it, so that fallback
// applied — and the fallback cannot work here: the metal suite runs under
// -race, which forces cgo, so the vmmd binary is dynamically linked. execve
// of a dynamic binary with no loader in the chroot fails with ENOENT, which
// surfaced on hardware as
//
//	prepare jail device tree: exit status 127
//	  (nsenter: failed to execute /faas-mount-helper: No such file or directory)
//
// and failed every builder cold boot. Production ships this binary
// (Makefile DAEMONS, deploy/packer/scripts/compile-daemons.sh,
// pkg/releaseinstall.Names), so building it here makes the harness match the
// node rather than depend on a fallback that only works for static builds.
var StaticHelperBinaries = []string{"vmmd-jail-helper", "vmmd-guestdisk"}

var (
	sharedBinOnce sync.Once
	sharedBinDir  string
	sharedBinErr  error
)

// EnsureSharedBinaries builds DaemonBinaries once per test process into a
// private temp directory and returns that directory. Every later call returns
// the same directory without touching `go build`.
//
// Why once per process and not per test: the Go build cache covers compiled
// packages but never the final link, so building into a fresh t.TempDir() on
// every Start re-linked all seven daemons per test — about a minute of pure
// link time per e2e test on a CI runner, which was the entire wall clock of
// the e2e shards. Sharing the directory across tests is safe because nothing
// writes into it after the build; daemons only read their own binary.
//
// The directory outlives any single test, so t.TempDir cannot own it. Call
// RemoveSharedBinaries from the package's TestMain after m.Run; without a
// TestMain the directory is left under os.TempDir() for the OS to reap.
//
// Uses the full module import path (not the ./cmd/<d> form) so the build
// doesn't depend on the test's CWD — `go test` runs with the package
// directory as CWD, which breaks the relative-path form.
// FAAS_E2E_BIN_DIR overrides the temp directory with a caller-owned one and
// makes the build incremental: a binary already present there is not rebuilt.
//
// The link cost is per PROCESS, and the native gate now runs the suite as
// several phases — separate `go test` invocations — so an unshared directory
// would pay the full link for all eight binaries once per phase. The Go build
// cache does not help: it caches compiled packages, never the final link. The
// gate builds them once into a stage directory and points every phase at it.
//
// Unset keeps the previous behaviour exactly (fresh temp dir per process),
// which is what ordinary CI and local runs want.
func EnsureSharedBinaries() (string, error) {
	sharedBinOnce.Do(func() {
		mod, err := moduleImportPath()
		if err != nil {
			sharedBinErr = err
			return
		}
		dir := strings.TrimSpace(os.Getenv("FAAS_E2E_BIN_DIR"))
		if dir != "" {
			if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
				sharedBinErr = fmt.Errorf("e2etest: mkdir FAAS_E2E_BIN_DIR %q: %w", dir, mkErr)
				return
			}
		} else {
			dir, err = os.MkdirTemp("", "faas-e2e-bin-*")
			if err != nil {
				sharedBinErr = fmt.Errorf("e2etest: mkdir shared bin dir: %w", err)
				return
			}
			// MkdirTemp makes the directory 0700. Unprivileged bridges
			// (FAAS_BRIDGE_UNPRIVILEGED=1) exec their binary from here as a
			// bridge uid, as production bridges do from /opt/faas.
			if err = os.Chmod(dir, 0o755); err != nil {
				sharedBinErr = fmt.Errorf("e2etest: open shared bin dir to bridge uids: %w", err)
				return
			}
		}
		for _, d := range DaemonBinaries {
			// Already built by a previous phase into a shared FAAS_E2E_BIN_DIR.
			if binaryPresent(filepath.Join(dir, d)) {
				continue
			}
			var out bytes.Buffer
			args := []string{"build"}
			if daemonBuildTags != "" {
				args = append(args, "-tags", daemonBuildTags)
			}
			args = append(args, "-o", filepath.Join(dir, d), mod+"/cmd/"+d)
			cmd := exec.Command("go", args...)
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Run(); err != nil {
				_ = os.RemoveAll(dir)
				sharedBinErr = fmt.Errorf("e2etest: go build %s: %w\n%s", d, err, out.String())
				return
			}
		}
		for _, h := range StaticHelperBinaries {
			if binaryPresent(filepath.Join(dir, h)) {
				continue
			}
			var out bytes.Buffer
			cmd := exec.Command("go", "build",
				"-o", filepath.Join(dir, h), mod+"/cmd/"+h)
			// CGO_ENABLED=0 is the entire point — see StaticHelperBinaries.
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
			cmd.Stdout = &out
			cmd.Stderr = &out
			if err := cmd.Run(); err != nil {
				_ = os.RemoveAll(dir)
				sharedBinErr = fmt.Errorf("e2etest: go build %s: %w\n%s", h, err, out.String())
				return
			}
		}
		sharedBinDir = dir
	})
	return sharedBinDir, sharedBinErr
}

// realtimedBuild builds realtimed into the shared binary directory the first
// time a test starts it. It stays out of DaemonBinaries because the native
// acceptance gates stage exactly the binaries their contracts list, and only
// realtime tests need this one.
var realtimedBuild struct {
	once sync.Once
	err  error
}

func ensureRealtimed(dir string) error {
	realtimedBuild.once.Do(func() {
		if binaryPresent(filepath.Join(dir, "realtimed")) {
			return
		}
		mod, err := moduleImportPath()
		if err != nil {
			realtimedBuild.err = err
			return
		}
		args := []string{"build"}
		if daemonBuildTags != "" {
			args = append(args, "-tags", daemonBuildTags)
		}
		args = append(args, "-o", filepath.Join(dir, "realtimed"), mod+"/cmd/realtimed")
		var out bytes.Buffer
		cmd := exec.Command("go", args...)
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			realtimedBuild.err = fmt.Errorf("e2etest: go build realtimed: %w\n%s", err, out.String())
		}
	})
	return realtimedBuild.err
}

// binaryPresent reports whether path is a non-empty executable regular file.
// A zero-length or half-written file from an interrupted build must be
// rebuilt, not reused — exec would fail with a far less obvious error.
func binaryPresent(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() &&
		info.Size() > 0 && info.Mode().Perm()&0o111 != 0
}

// RemoveSharedBinaries deletes the directory EnsureSharedBinaries created.
// Intended for TestMain after m.Run; safe to call when nothing was built.
//
// A caller-supplied FAAS_E2E_BIN_DIR is NOT removed: it is shared by later
// phases, and the process that happens to finish first does not own it.
func RemoveSharedBinaries() {
	if sharedBinDir == "" {
		return
	}
	if strings.TrimSpace(os.Getenv("FAAS_E2E_BIN_DIR")) != "" {
		return
	}
	_ = os.RemoveAll(sharedBinDir)
}

// buildBinaries is the *testing.T-flavoured wrapper the Start variants use:
// it returns the shared binary directory or fails the test with the build
// output.
func buildBinaries(t *testing.T) string {
	t.Helper()
	dir, err := EnsureSharedBinaries()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// moduleImportPath reports the main module's import path via `go list -m`,
// falling back to parsing go.mod when go list fails (sandbox without network).
func moduleImportPath() (string, error) {
	out, err := exec.Command("go", "list", "-m").Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	// Last-resort: parse go.mod manually.
	data, rerr := os.ReadFile("go.mod")
	if rerr != nil {
		return "", fmt.Errorf("e2etest: cannot determine module path (go list: %w, go.mod: %w)", err, rerr)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("e2etest: go.mod has no module line")
}

// safeBuffer is a sync.Mutex-guarded *bytes.Buffer. The harness's
// cmd.Stdout is written by the daemon subprocess goroutine and read
// by the test goroutine via DumpLogs / MeterdLogs; a bare *bytes.Buffer
// is not safe for concurrent Read+Write and trips -race. *os.File (the
// real stdout) is safe; this mirrors that on the test side without
// changing the daemon. In-memory only — not used in production.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

// String returns a snapshot of the buffer's contents under the lock.
func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// startProc runs bin/<name> with env, returns the *exec.Cmd. stdout/stderr go
// to a buffer that stop() logs if the daemon exits unexpectedly. Note: this
// function does NOT call cmd.Wait — stop() owns that single Wait. Double-Wait
// trips the race detector.
func startProc(t *testing.T, bin, name string, env []string) *exec.Cmd {
	t.Helper()
	argv := append(boundingSetPrefix(t, name), filepath.Join(bin, name))
	argv = append(argv, daemonConfigArgs(name, env)...)
	if name == "vmmd" && VMMDUnderSystemd() {
		argv = vmmdSystemdArgv(t, argv[0], argv[1:], env)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = &safeBuffer{}
	cmd.Stderr = cmd.Stdout // share the same buffer (only one consumer: stop)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("e2etest: start %s: %v", name, err)
	}
	return cmd
}

// daemonConfigArgs is a harness-only launch selector. It supplies the real
// operator TOML flag on initial startup and restart; it grants no admission.
func daemonConfigArgs(name string, env []string) []string {
	key, ok := map[string]string{"apid": "FAAS_E2E_APID_CONFIG=", "githubd": "FAAS_E2E_GITHUBD_CONFIG=",
		"outboundd": "FAAS_E2E_OUTBOUNDD_CONFIG="}[name]
	if !ok {
		return nil
	}
	var path string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key); ok {
			path = value
		}
	}
	if path == "" {
		return nil
	}
	return []string{"--config", path}
}

// requireDaemonsAlive fails the test immediately if a daemon this harness
// started has already exited.
//
// startProc only reports whether fork/exec succeeded; it deliberately does not
// Wait (stop() owns the single Wait, and a double Wait trips the race
// detector). So a daemon that dies milliseconds after exec goes unnoticed, and
// its captured output only reaches the log at stop time — by which point it is
// buried under everything the test did in between.
//
// imaged is the reason this exists. It has no listening socket, so unlike
// apid/schedd/vmmd it gets no waitUnix/waitPort gate and nothing checked it at
// all. On the acceptance node it exited at boot with
//
//	imaged: sign key "/etc/faas/secrets/sign.key": ...
//
// and because nothing advances a deployment from `building` to `live` without
// imaged, every build test then burned its full 4-minute deployment deadline.
// Six subtests did that: roughly 24 minutes of a 30-minute phase spent waiting
// on a daemon that was never running, reported as a slow build rather than a
// dead daemon.
func (h *Harness) requireDaemonsAlive(t *testing.T) {
	t.Helper()
	// Daemons that fail their own boot checks do so within a few ms; the
	// settle keeps this from racing a healthy daemon that has not yet
	// scheduled. One sleep for the whole set, not one per daemon.
	time.Sleep(150 * time.Millisecond)
	h.RequireDaemonsAlive(t)
}

// RequireDaemonsAlive fails a waiter promptly when one of its daemons exits.
// Deliberate harness kills are excluded; teardown remains the sole reaper.
func (h *Harness) RequireDaemonsAlive(t *testing.T) {
	t.Helper()
	if name, out, dead := firstDeadDaemon(h.watchedDaemons()); dead {
		t.Fatalf("e2etest: %s exited; nothing it owns will happen, "+
			"and the failure would otherwise surface much later as an unrelated "+
			"timeout.\n%s", name, out)
	}
}

// firstDeadDaemon reports the first process that is no longer running, with
// whatever it managed to write. Split from requireDaemonsAlive so the decision
// is testable without a *testing.T to fail.
//
// Probe without reaping, so stop()'s Wait stays the only one. Signal(0) alone
// accepts an unreaped zombie on Linux, where WNOWAIT is also required.
func firstDeadDaemon(procs []*exec.Cmd) (name, output string, dead bool) {
	for _, p := range procs {
		if p == nil || p.Process == nil {
			continue
		}
		if !daemonProcessExited(p.Process) {
			continue
		}
		out := ""
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			out = buf.String()
		}
		return filepath.Base(p.Path), out, true
	}
	return "", "", false
}

// DumpLogs prints the captured stdout/stderr of every running daemon
// subprocess to the test log. Useful when a deploy/instance waiter
// stalls and you need the daemon's last words without waiting for the
// process to exit (the stop-time Logf only fires on non-zero exit).
// Intended for debugging — production tests don't call this.
func (h *Harness) DumpLogs(t *testing.T) {
	t.Helper()
	for _, p := range h.retired {
		if buf, ok := p.Stdout.(*safeBuffer); ok && buf.String() != "" {
			t.Logf("e2etest: replaced %s captured output:\n%s", filepath.Base(p.Path), buf.String())
		}
	}
	for _, p := range h.procs {
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			s := buf.String()
			if s == "" {
				continue
			}
			t.Logf("e2etest: %s captured output:\n%s", filepath.Base(p.Path), s)
		}
	}
	// The guests' own view. Only consoles written since this harness started,
	// so a shared node's earlier runs do not bleed into this report.
	tails, err := recentConsoleTails(GuestConsoleDir, h.startedAt)
	if err != nil {
		t.Logf("e2etest: guest consoles: %v", err)
		return
	}
	if r := renderConsoleTails(tails); r != "" {
		t.Logf("e2etest: guest serial consoles (%d, tails):\n%s", len(tails), r)
	}
}

// MeterdLogs returns the captured stdout/stderr of the meterd
// subprocess as a string. Returns "" if meterd wasn't started, has
// already exited, or no procs are tracked. The buffer is shared
// with stop()/DumpLogs (cmd.Stdout == cmd.Stderr per startProc at
// line 620-621), so a concurrent test that drives more pushes may
// see additional lines appended after the call returns — the
// caller is expected to re-call or poll.
//
// Used by the §14 M7 invoice-shadow e2e (cmd/e2e/billing_invoice_shadow_test.go)
// to scrape the per-push `mb_seconds` value from the meterd log,
// which is the unified oracle across both Stripe and Paddle
// (the provider-specific dedupe tables have different shapes;
// the log line is provider-neutral). See pkg/meter/pusher.go:155.
func (h *Harness) MeterdLogs() string {
	for _, p := range h.procs {
		if filepath.Base(p.Path) != "meterd" {
			continue
		}
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			return buf.String()
		}
	}
	return ""
}

// DaemonLogs returns the captured stdout/stderr of the named daemon
// subprocess (its binary's base name, such as "imaged"), or "" when it was
// not started. A daemon launched through a wrapper (imaged runs under
// setpriv) is found by its binary among the arguments, as stop() does. Like
// MeterdLogs, the buffer keeps growing: poll it.
func (h *Harness) DaemonLogs(name string) string {
	for _, p := range h.procs {
		if !procRuns(p, name) {
			continue
		}
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			return buf.String()
		}
	}
	return ""
}

func procRuns(p *exec.Cmd, name string) bool {
	if filepath.Base(p.Path) == name {
		return true
	}
	for _, arg := range p.Args {
		if filepath.Base(arg) == name {
			return true
		}
	}
	return false
}

// VmmdLogs returns the captured stdout/stderr of the vmmd subprocess.
// Mirrors MeterdLogs (the same shared-buffer pattern). The buffer is
// shared with stop()/DumpLogs (cmd.Stdout == cmd.Stderr per startProc
// at line 620-621), so a concurrent push may append more lines after
// this returns — the caller is expected to poll. Empty string means
// vmmd wasn't started (e.g. Harness wired with DeployWake mask) or
// has no captured output yet.
//
// Used by the §14 M6 source-deploy→wake e2e
// (cmd/e2e/source_deploy_wake_metal_test.go) to assert vmmd's
// "restore failed, falling back to cold boot" Warn at
// pkg/fcvm/manager.go:2368 fired during a vmmd-restore-fail wake
// — that log line is the load-bearing signal that the VMM-side
// fallback (vs the planner-side cold-boot rejection) actually ran.
func (h *Harness) VmmdLogs() string {
	for _, p := range h.procs {
		if !isVMMDProc(p) {
			continue
		}
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			return buf.String()
		}
	}
	return ""
}

// injectSearchPath adds (or replaces) the search_path query parameter on a
// pgx DSN. The test's pool uses <schema>,public — match that so the daemon
// subprocess reads the same tables the test wrote to.
// daemonDSN derives the DSN the daemon subprocesses must use so their
// reads and writes land where the test seeded rows. pgtest isolates each
// test one of two ways, and the daemons have to follow whichever is in use:
//
//   - pgtest.Open: a per-test schema on the shared database, selected via
//     search_path — inject that schema into the DSN.
//   - pgtest.OpenMigrated with FAAS_PGTEST_TEMPLATE_DATABASE=1: a per-test
//     database cloned from a once-migrated template — point the DSN at the
//     clone. This is what lets the e2e shards skip replaying every
//     migration inside apid on each test.
func daemonDSN(base string, pool *pgxpool.Pool) string {
	return isolatedDatabaseURL(base, pool)
}

// injectDatabase rewrites the database name in a DSN. URL-form DSNs
// (postgres://user@host/db?opts, including the socket form
// postgres:///db?host=/run/postgresql) carry it in the path; keyword-form
// DSNs carry it as dbname=.
func injectDatabase(dsn, db string) string {
	if strings.Contains(dsn, "://") {
		u, err := url.Parse(dsn)
		if err == nil {
			u.Path = "/" + db
			return u.String()
		}
	}
	const key = "dbname="
	if i := strings.Index(dsn, key); i >= 0 {
		end := strings.IndexByte(dsn[i+len(key):], ' ')
		if end < 0 {
			return dsn[:i] + key + db
		}
		return dsn[:i] + key + db + dsn[i+len(key)+end:]
	}
	return dsn + " " + key + db
}

func injectSearchPath(dsn, schema string) string {
	const key = "search_path="
	if i := strings.Index(dsn, key); i >= 0 {
		// Replace existing value up to the next & or end of string.
		end := strings.IndexByte(dsn[i+len(key):], '&')
		if end < 0 {
			return dsn[:i] + key + schema
		}
		return dsn[:i] + key + schema + dsn[i+len(key)+end:]
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "search_path=" + schema
}

// Slight race between close and the daemon re-listening, but acceptable in
// tests — the daemon retries on bind error.
// allocatedPorts records every address freeTCPAddr has handed out in this
// test binary. Entries are never released: a port reused by a later daemon
// is exactly the bug this prevents, and one e2e binary needs only a few
// hundred ports.
var (
	allocatedPortsMu sync.Mutex
	allocatedPorts   = map[string]struct{}{}
)

// claimAddr records addr as handed out and reports whether THIS caller won
// it. A second caller offered the same address gets false and must keep
// probing.
//
// This is the whole collision guard, factored out because the end-to-end
// behaviour cannot be tested through freeTCPAddr: the kernel cycles the
// ephemeral range, so it will not hand the same port to two sequential draws
// on demand. A test that merely drew N addresses and found them distinct
// passed just as happily with this guard disabled — it proved nothing.
// Testing the decision directly is the part that can actually fail.
func claimAddr(addr string) bool {
	allocatedPortsMu.Lock()
	defer allocatedPortsMu.Unlock()
	if _, taken := allocatedPorts[addr]; taken {
		return false
	}
	allocatedPorts[addr] = struct{}{}
	return true
}

// freeTCPAddr returns a loopback address no other daemon in this test binary
// has been given.
//
// Binding :0 and closing the listener is inherently TOCTOU — the port is free
// at that instant and nothing holds it until the daemon execs. Two calls can
// therefore return the SAME port, and the loser dies on bind with "address
// already in use". For gatewayd-internal that means run() returns, its
// `defer pool.Close()` fires, and every later route lookup fails with
// "closed pool" — surfacing as a 404 routing timeout in a test that looks
// nothing like a port conflict. That is the TestE2E_NormalPath_* flake: a CI
// failure showed apid's loopback target and the gateway's control listener
// both on 127.0.0.1:32997.
//
// Callers used to de-duplicate PAIRWISE ("keep probing until the public and
// control listeners differ"), which cannot see a collision with a port
// already handed to a different daemon. This registry is global to the
// process, so it covers every pair.
//
// Rejected probes are held OPEN until the end: closing one would let the
// kernel hand the same port straight back on the next iteration.
func freeTCPAddr(t *testing.T) string {
	t.Helper()
	var held []net.Listener
	defer func() {
		for _, l := range held {
			_ = l.Close()
		}
	}()
	for attempt := 0; attempt < 64; attempt++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("e2etest: freeTCPAddr: %v", err)
		}
		addr := l.Addr().String()
		if claimAddr(addr) {
			_ = l.Close()
			return addr
		}
		held = append(held, l)
	}
	t.Fatalf("e2etest: freeTCPAddr: no unallocated loopback port after 64 attempts")
	return ""
}

// waitTCP dials addr every 50ms until it accepts or deadline. On timeout
// it dumps the live daemon stdout/stderr so a CI flake has the daemon's
// last words to bisect with (mirrors waitUnix's dumpProcs).
// waitReadyz blocks until the daemon's control /readyz returns 200.
//
// waitTCP is not a sufficient gate for a routing daemon. It proves only that
// the control port is bound, which for gatewayd-internal happens roughly
// 300us before its Postgres pool is known to be usable and before its
// pg_notify LISTEN for route invalidations exists. A harness that proceeds on
// the bind alone can drive a whole test against a daemon that is already
// dying, and the failure surfaces as an unrelated 404 routing timeout ten
// seconds later.
//
// /readyz is the daemon's own answer to "may I receive traffic", so gating on
// it means the harness asks the same question a load balancer does.
func waitReadyz(t *testing.T, controlAddr string, d time.Duration) {
	t.Helper()
	waitTCP(t, controlAddr, d)
	url := "http://" + controlAddr + "/readyz"
	client := &http.Client{Timeout: time.Second}
	d = readyTimeout(d)
	deadline := time.Now().Add(d)
	lastStatus := 0
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			lastStatus = resp.StatusCode
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if lastStatus == http.StatusOK {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	dumpProcs(t)
	t.Fatalf("e2etest: %s/readyz did not return 200 within %s (last status=%d)", controlAddr, d, lastStatus)
}

func waitTCP(t *testing.T, addr string, d time.Duration) {
	t.Helper()
	d = readyTimeout(d)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	dumpProcs(t)
	t.Fatalf("e2etest: %s did not accept within %s", addr, d)
}

// setDefaultLocalScheddTarget points the synthetic default-local
// compute_nodes row's schedd_target_url at the per-test schedd
// unix socket. Migration 00090 seeds the canonical production
// socket (/run/faas/schedd.sock), but the e2e harness boots schedd
// on a per-test temp dir. Without this UPDATE, the
// gatewayd-internal scheddrouter dials the canonical socket and
// every dispatch fails with "sched: invocation: gateway returned
// 502" (the legacy FAAS_SCHEDD_SOCKET fallback that masked this was
// removed in multi-host safety cluster PR-7 / audit F5 —
// pkg/gateway/pgbackend.go:1286 deletes the resolveSched branch
// that previously returned b.sched on transient triggers).
//
// target_url is repointed for the same reason, and it is the one that was
// missing. That column is the VMMD endpoint: schedd's heartbeat dials it to
// prove the node is alive. Left at the seeded /run/faas/vmmd.sock — a path the
// gate guarantees is absent, because it stops the production daemons — every
// heartbeat failed with
//
//	rpc error: code = Unavailable desc = connection error
//
// the heartbeat gate flipped default-local to lifecycle='unavailable',
// active=false, and schedd then refused every placement with
//
//	claim unplaced: choose: capacity_unavailable: placement:
//	no active compute_node fits 264 MB billable
//
// Builds succeeded and the deployment sat in `building` until the test gave
// up, so it read as a slow build rather than a node marked dead. Capacity was
// never the issue: the row carries a 47,600 MB ceiling.
//
// Idempotent: the UPDATE re-applies on every Start/StartWithEnv
// call so two schedd boots in the same process (e.g. back-to-back
// subtests) both converge on the active socket.
func setDefaultLocalScheddTarget(t *testing.T, pool *pgxpool.Pool, sockPath, vmmdSockPath string) {
	t.Helper()
	setDefaultLocalScheddTargetContext(t, context.Background(), pool, sockPath, vmmdSockPath)
}

func setDefaultLocalScheddTargetContext(t *testing.T, ctx context.Context, pool *pgxpool.Pool, sockPath, vmmdSockPath string) {
	t.Helper()
	target := "unix://" + sockPath
	if _, err := pool.Exec(ctx,
		`update compute_nodes set schedd_target_url = $1 where name = 'default-local'`,
		target); err != nil {
		t.Fatalf("e2etest: set default-local schedd_target_url: %v", err)
	}
	if strings.TrimSpace(vmmdSockPath) == "" {
		return
	}
	if _, err := pool.Exec(ctx,
		`update compute_nodes set target_url = $1 where name = 'default-local'`,
		"unix://"+vmmdSockPath); err != nil {
		t.Fatalf("e2etest: set default-local target_url: %v", err)
	}
}

// waitUnix polls for a unix socket file to exist and accept. The daemon
// creates the file before binding, so file-existence is a strong signal.
func waitUnix(t *testing.T, path string, d time.Duration) {
	t.Helper()
	d = readyTimeout(d)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("unix", path, 100*time.Millisecond); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Surface the daemon's last words on a wait-timeout so a CI flake has
	// something to bisect with — cmd/e2e schedd boot is the hottest failure
	// surface and the buffer is otherwise discarded when stop() runs after
	// t.Fatalf (issue #52 PR #59 follow-up).
	dumpProcs(t)
	t.Fatalf("e2etest: %s not listening within %s", path, d)
}

// dumpProcs flushes every still-running proc's stdout/stderr buffer to the
// test log. Called from waitUnix on timeout so the failing test prints the
// daemon's last words before the harness tears down via t.Cleanup.
func dumpProcs(t *testing.T) {
	t.Helper()
	for _, p := range snapshotProcs() {
		if p == nil || p.Process == nil {
			continue
		}
		if p.ProcessState != nil {
			continue
		}
		if buf, ok := p.Stdout.(*safeBuffer); ok {
			t.Logf("e2etest: %s still running, output:\n%s", filepath.Base(p.Path), buf.String())
		}
	}
}

// envBuilderBase returns FAAS_BUILDER_BASE_PATH if set (lets the harness
// point builderd at the Lima-staged arm64 rootfs), otherwise the EX44 default.
// Mirrors cmd/imaged/main.go's envOr pattern.
func envBuilderBase(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("FAAS_BUILDER_BASE_PATH"); v != "" {
		return v
	}
	return "/srv/fc/base/builder-base.ext4"
}

// waitBuilderdListens polls the test's pgxpool for a backend session tagged
// application_name='faas-builderd'. cmd/builderd/main.go's OpenWithAppName
// sets this on every connection (including the long-lived LISTEN one), so
// seeing the tag proves the daemon is past db.Open + MigrateUp + db.Subscribe
// and is ready to receive the harness's first build_queued notification.
//
// Filtering on application_name rather than `query ILIKE '%LISTEN%build_queued%'`
// eliminates two races: (a) pg_stat_activity reports `query` as the last
// query, which on a fast-rebooted daemon can be a stale `LISTEN` from the
// previous session; (b) apid or schedd's pg_stat_activity rows never collide
// because they don't tag themselves 'faas-builderd'. Avoids the stderr-polling
// race against startProc's bytes.Buffer (which the stop() path owns
// exclusively).
//
// pg_stat_activity spans the whole cluster, and every e2e test shares it, so
// the probe counts only sessions on the harness's own database (see
// sessionListens).
func (h *Harness) waitBuilderdListens(d time.Duration) error {
	h.T.Helper()
	d = readyTimeout(d)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ready, err := sessionConnected(context.Background(), h.Pool, "faas-builderd"); err == nil && ready {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("no application_name='faas-builderd' in pg_stat_activity within %s", d)
}

// SeedAccount creates a fresh account on `plan` with one API key, returns the
// plaintext token (Bearer header). Returns the existing account on a duplicate
// email so reruns against the same schema pick up where they left off.
//
// Pass a non-empty label to disambiguate when the test needs more than one
// account on the same plan (cross-account isolation, multi-tenant tests).
// Without a label, the email is "e2e+<plan>@test.example" — one account per
// plan per run. With a label, the email is "e2e+<plan>+<label>@test.example"
// so each call produces a distinct account.
// waitImagedListens waits until imaged holds a LISTEN session. Its process
// being up is not enough: it stages bases before it subscribes, and a notify
// sent before the subscription is lost — imaged's sweep only revisits
// deployments older than staleDeploymentThreshold (2h). A session named
// faas-imaged-direct whose last statement is a LISTEN proves imaged keeps
// that session off its ordinary query pool.
//
// That session is the notify hub's one LISTEN connection (ADR-190), which an
// earlier subscriber can open while imaged is still staging and scanning
// bases. A LISTEN alone therefore passed 208 ms after start while imaged
// subscribed to deployment_changed four minutes later, and the deployment the
// test created in between stayed pending (financial-system run, 2026-11-17).
// imaged logs "imaged ready" just before its loop subscribes, so the wait also
// needs that line and a LISTEN issued at or after it.
func (h *Harness) waitImagedListens(d time.Duration, imaged *exec.Cmd) error {
	h.T.Helper()
	d = readyTimeout(d)
	deadline := time.Now().Add(d)
	var readyAt time.Time
	var readySeen time.Time
	for time.Now().Before(deadline) {
		if readyAt.IsZero() {
			if at, ok := imagedReadyLogged(imaged); ok {
				readyAt, readySeen = at, time.Now()
			}
		}
		if !readyAt.IsZero() {
			// The loop subscribes within milliseconds of the ready line. If
			// every channel was already LISTENed by an earlier subscriber, no
			// new LISTEN follows it; any LISTEN then suffices after a grace.
			since := readyAt
			if time.Since(readySeen) > 5*time.Second {
				since = time.Time{}
			}
			ok, err := sessionListensSince(context.Background(), h.Pool, "faas-imaged-direct", since)
			if err == nil && ok {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if readyAt.IsZero() {
		return fmt.Errorf("imaged did not log %q within %s", imagedReadyMsg, d)
	}
	return fmt.Errorf("no application_name='faas-imaged-direct' session holding a LISTEN in pg_stat_activity within %s", d)
}

const imagedReadyMsg = "imaged ready"

// imagedReadyLogged returns the time of imaged's ready line, if logged.
func imagedReadyLogged(cmd *exec.Cmd) (time.Time, bool) {
	if cmd == nil {
		return time.Time{}, false
	}
	out, ok := cmd.Stdout.(*safeBuffer)
	if !ok {
		return time.Time{}, false
	}
	for line := range strings.SplitSeq(out.String(), "\n") {
		var entry struct {
			Time time.Time `json:"time"`
			Msg  string    `json:"msg"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Msg == imagedReadyMsg {
			return entry.Time, true
		}
	}
	return time.Time{}, false
}

// sessionListensSince is sessionListens limited to a LISTEN that started at
// or after since; a zero since accepts any.
func sessionListensSince(ctx context.Context, pool *pgxpool.Pool, appName string, since time.Time) (bool, error) {
	if since.IsZero() {
		return sessionListens(ctx, pool, appName)
	}
	var ok bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (
		   SELECT 1 FROM pg_stat_activity
		    WHERE application_name = $1 AND datname = current_database()
		      AND query ILIKE 'LISTEN %' AND query_start >= $2
		 )`, appName, since).Scan(&ok)
	return ok, err
}

// sessionConnected reports whether a session with the given application_name
// is connected to pool's database; sessionListens says why the database.
func sessionConnected(ctx context.Context, pool *pgxpool.Pool, appName string) (bool, error) {
	var ok bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (
		   SELECT 1 FROM pg_stat_activity
		    WHERE application_name = $1 AND datname = current_database()
		 )`, appName).Scan(&ok)
	return ok, err
}

// sessionListens reports whether a session with the given application_name
// has issued a LISTEN on pool's database — the shape of a daemon's notify
// subscription.
//
// pg_stat_activity lists every session in the cluster, and all e2e tests share
// one cluster, each on its own database cloned from the migrated template.
// Without the datname filter, another test's imaged, or one a killed run left
// behind, satisfied the wait: TestBuildKitSeedMetal (gregale-internal-test-1,
// 2026-11-17 22:31Z) saw "imaged subscribed after 1.929s" while its own imaged
// staged the builder base for another ~40 s, and the first deploy failed on the
// stale base's scan placeholder. In schema mode (pgtest.Open without
// FAAS_PGTEST_TEMPLATE_DATABASE) tests share a database and this filter cannot
// tell them apart.
func sessionListens(ctx context.Context, pool *pgxpool.Pool, appName string) (bool, error) {
	var ok bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (
		   SELECT 1 FROM pg_stat_activity
		    WHERE application_name = $1 AND datname = current_database()
		      AND query ILIKE 'LISTEN %'
		 )`, appName).Scan(&ok)
	return ok, err
}

func (h *Harness) SeedAccount(ctx context.Context, plan api.Plan, label ...string) string {
	h.T.Helper()
	store := state.NewPgStore(h.Pool)
	email := "e2e+" + string(plan)
	if len(label) > 0 && label[0] != "" {
		email += "+" + label[0]
	}
	email += "@test.example"
	res, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{
		Email: email,
		Plan:  plan,
	})
	if err != nil {
		// "duplicate key" / "unique_violation" — another subtest already
		// seeded this plan+label; fetch and reuse.
		acct, lerr := store.AccountByEmail(ctx, email)
		if lerr != nil {
			h.T.Fatalf("e2etest: seed account %s (initial=%v, lookup=%v)", plan, err, lerr)
		}
		pt, hash, gerr := api.GenerateAPIKey()
		if gerr != nil {
			h.T.Fatalf("e2etest: generate API key: %v", gerr)
		}
		if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "e2e", api.ScopesAdminOnly); err != nil {
			h.T.Logf("e2etest: store API key (already exists, ignoring): %v", err)
		}
		return pt
	}
	acct := res.Account
	pt, hash, err := api.GenerateAPIKey()
	if err != nil {
		h.T.Fatalf("e2etest: generate API key: %v", err)
	}
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "e2e", api.ScopesAdminOnly); err != nil {
		h.T.Fatalf("e2etest: store API key: %v", err)
	}
	return pt
}

// SeedOrg creates a non-personal organization with the given name +
// slug, adds accountID with role, and returns the org. Used by the
// PR-4 LoadOrg e2e tests (cmd/e2e/load_org_e2e_test.go) to set up
// the multi-org matrix; PR-5+ tests will reuse it for member +
// invitation assertions.
//
// On slug collision (another subtest already used this slug) the
// helper does NOT look up the existing org — that's the caller's
// job via store.OrgBySlug. The h.Fatal on conflict keeps the
// intent obvious in failing tests.
//
// Personal org (Personal: true) is rejected here — e2e tests that
// need a personal org should call SeedAccount (which wraps
// CreateAccountWithPersonalOrg) and read the slug off the result.
func (h *Harness) SeedOrg(ctx context.Context, accountID, slug, name string, role state.OrgRole) state.Org {
	h.T.Helper()
	store := state.NewPgStore(h.Pool)
	org, err := store.CreateOrg(ctx, state.Org{
		Slug:     slug,
		Name:     name,
		Plan:     api.PlanFree,
		Personal: false,
		Status:   state.OrgStatusActive,
	})
	if err != nil {
		h.T.Fatalf("e2etest: seed org %s: %v", slug, err)
	}
	if err := store.AddOrgMember(ctx, org.ID, accountID, role, nil); err != nil {
		h.T.Fatalf("e2etest: add %s to org %s: %v", role, slug, err)
	}
	return org
}

// HTTPClient returns a client with a generous timeout. The e2e test's longest
// single request is the deploy (imaged pull → rootfs build → snapshot), which
// can take several seconds in CI; 30s leaves room.
func (h *Harness) HTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second}
}

// silence unused-import when callers drop the io helpers.
var _ = io.Discard

// functionRunnerEnv stages a placeholder function-runner shim per runtime and
// returns the FAAS_FUNCTION_RUNNER_* assignments imaged requires at boot.
//
// The contract (pkg/daemonunitspec/envcontract.go) marks all six Required with
// Validate: path-exists, so the value must name a file that is actually there;
// an empty or dangling path makes imaged exit 2 before doing any work.
//
// A placeholder is the right default here: the metal e2e tests deploy OCI
// images and source tarballs, not function runtimes, so the shim is never
// executed — it only has to exist. A test that genuinely needs a real shim can
// export FAAS_FUNCTION_RUNNER_<RUNTIME> itself and that value is used as-is.
//
// The layout matches production and cmd/e2e/boot_contract_test.go:
// <root>/runners/<runtime>/faas-runner, with GO124_ALPINE spelled go124-alpine.
func functionRunnerEnv(t *testing.T, tmp string) []string {
	t.Helper()
	// The names are DERIVED FROM THE CONTRACT, never written here as literals.
	//
	// Two constraints force this, and they pull in opposite directions:
	//
	//   - TestEnvContract_EveryReadIsDeclared scans every non-_test.go file
	//     under pkg/ for FAAS_* string literals and calls each one a "read",
	//     requiring the reading package to appear in that row's Owners. Spelling
	//     the names here would demand adding "shared" as an owner.
	//   - Owners is not "who reads this": it is the set of daemons the Required
	//     rule is ENFORCED for. Adding "shared" made imaged's runner paths
	//     mandatory for apid, which then refused to boot:
	//       LoadFrom: apid: missing required environment variables: ...
	//
	// Reading the contract satisfies both, and a seventh runtime is picked up
	// with no edit here. "RUNNER_" carries no FAAS_ prefix, so it is not itself
	// a scanned literal.
	var runners []string
	for _, row := range daemonunitspec.EnvContractForDaemon("imaged") {
		if !row.Required || row.Validate != daemonunitspec.EnvValidationPathExists {
			continue
		}
		if !strings.Contains(row.Name, "RUNNER_") {
			continue
		}
		runners = append(runners, row.Name)
	}
	if len(runners) == 0 {
		t.Fatal("e2etest: no function-runner rows found in the env contract; imaged will not boot")
	}
	sort.Strings(runners)

	out := make([]string, 0, len(runners))
	for _, name := range runners {
		// FAAS_FUNCTION_RUNNER_GO124_ALPINE -> runners/go124-alpine/faas-runner,
		// matching production and cmd/e2e/boot_contract_test.go.
		suffix := name[strings.Index(name, "RUNNER_")+len("RUNNER_"):]
		dir := strings.ReplaceAll(strings.ToLower(suffix), "_", "-")
		path := filepath.Join(tmp, "runners", dir, "faas-runner")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("e2etest: mkdir runner dir for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("e2etest: write placeholder runner for %s: %v", name, err)
		}
		out = append(out, name+"="+path)
	}
	return out
}

// imagedEnv builds imaged's environment. It exists as a named function so the
// contract test can assert on it directly: when this was inline, a test could
// only exercise functionRunnerEnv, and deleting the call from the harness left
// every check green while imaged went back to exiting 2 at boot.
func imagedEnv(t *testing.T, dbURL, guestInit, appsRoot, tmp string) []string {
	t.Helper()
	env := append(testEnvCommon(dbURL),
		"FAAS_GUEST_INIT="+guestInit,
		"FAAS_APPS_ROOT="+appsRoot,
		"FAAS_OCI_INSECURE=1",
		"FAAS_IMAGED_METRICS_ADDR="+metricsAddrFor(t, "imaged"),
		"DATABASE_URL="+dbURL,
		"PATH="+os.Getenv("PATH"),
		"HOME="+os.Getenv("HOME"),
	)
	// imaged's env contract marks every FAAS_FUNCTION_RUNNER_* path Required
	// with Validate: path-exists (pkg/daemonunitspec/envcontract.go). Unset,
	// imaged exits 2 at boot with "missing required environment variables"
	// before it handles a single app_changed — so every harness test that
	// starts imaged failed, deployments sat at status=pending, and wakes
	// returned 503. First seen on the 2026-09-13 native e2e run; invisible in
	// CI because only the metal-tagged tests start imaged.
	env = append(env, functionRunnerEnv(t, tmp)...)
	// Runtime bases built on the Debian parent (node, python) are staged in a
	// tree vmmd fills, and vmmd writes only under the tmpfs staging root
	// faas-imaged.service names. The default TMPDIR is outside it, so every
	// such base failed with "target_dir outside staging root".
	env = append(env, "FAAS_BASE_STAGING_ROOT="+imagedUnitEnv(t, "FAAS_BASE_STAGING_ROOT"))
	if currentHarness != nil && currentHarness.grants != nil {
		env = append(env, currentHarness.grants.computeEnv...)
	}
	return env
}

// imagedUnitEnv returns the value faas-imaged.service sets for key.
func imagedUnitEnv(t *testing.T, key string) string {
	t.Helper()
	unit, err := daemonunitspec.UnitByName("imaged")
	if err != nil {
		t.Fatalf("e2etest: look up imaged unit spec: %v", err)
	}
	for _, kv := range unit.Environment {
		if kv.Key == key {
			return kv.Value
		}
	}
	t.Fatalf("e2etest: the imaged unit spec does not set %s", key)
	return ""
}

// boundingSetPrefix returns an argv prefix that runs a daemon with the same
// capability bounding set its production systemd unit gives it, or nil when no
// adjustment is needed.
//
// imaged calls capdecl at boot and REFUSES TO START when a capability its
// declaration denies is still reachable:
//
//	capdecl: boot check failed; refusing to start
//	capdecl: declaration denies caps present in live Bnd set: cap_sys_admin
//
// That is the ADR-075 boundary working correctly. faas-imaged.service removes
// cap_sys_admin from CapabilityBoundingSet, but the native e2e gate runs the
// suite as root — jailer, netns and KVM require it — so root's bounding set
// still contains cap_sys_admin and imaged declines. ci.yml already does this
// for the boot-contract job with the same setpriv invocation.
//
// Scoped to imaged deliberately: it is the daemon that enforces this at boot,
// and vmmd genuinely needs cap_sys_admin for mounts and namespaces, so the
// suite as a whole cannot drop it. The allowed list is read from the unit spec
// rather than restated here, so a capability added to the unit is honoured
// without touching this file.
func boundingSetPrefix(t *testing.T, name string) []string {
	t.Helper()
	if name != "imaged" || runtime.GOOS != "linux" {
		return nil
	}
	unit, err := daemonunitspec.UnitByName("imaged")
	if err != nil {
		t.Fatalf("e2etest: look up imaged unit spec: %v", err)
	}
	if len(unit.CapabilityBoundingSet) == 0 {
		return nil
	}
	setpriv, err := exec.LookPath("setpriv")
	if err != nil {
		// Failing here beats letting imaged exit with a capdecl error that
		// reads like a product bug.
		t.Fatalf("e2etest: setpriv is required to run imaged with a "+
			"restricted bounding set (capdecl refuses cap_sys_admin): %v", err)
	}
	set := "-all"
	for _, c := range unit.CapabilityBoundingSet {
		set += ",+" + strings.TrimPrefix(strings.ToLower(c), "cap_")
	}
	if os.Geteuid() == 0 {
		return []string{setpriv, "--bounding-set=" + set, "--"}
	}
	// Unprivileged path — a GitHub-hosted runner.
	//
	// The runner user still carries cap_sys_admin in CapBnd, and imaged
	// refuses to boot while it is reachable (ADR-075). Dropping a bounding-set
	// capability needs CAP_SETPCAP in the EFFECTIVE set, which that user does
	// not have, so this cannot be done from inside the test process.
	//
	// Escalate for exactly one execve and come straight back down: sudo to get
	// CAP_SETPCAP, drop the bounding set, then --reuid/--regid to the original
	// uid. imaged ends up unprivileged with production's capability boundary.
	//
	// Scoped to imaged's argv on purpose. Wrapping the whole test binary
	// instead ALSO narrows vmmd's bounding set, and vmmd needs cap_sys_admin
	// to do its job — that broke TestSec11_HostKey0400_Required, where vmmd
	// then produced no output at all.
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		t.Skipf("e2etest: imaged needs a restricted bounding set and neither root nor sudo is available: %v", err)
	}
	// -E preserves the environment the harness built. Without it sudo resets
	// it and imaged exits with "missing required environment variables:
	// FAAS_DATABASE_URL, FAAS_FUNCTION_RUNNER_*" — its env contract doing its
	// job against an env that sudo had already emptied.
	//
	// PATH is re-applied separately because sudoers' secure_path overrides it
	// even under -E, and imaged resolves debugfs (and mkfs) from PATH.
	return []string{
		sudo, "-n", "-E", setpriv,
		"--bounding-set=" + set,
		"--reuid", strconv.Itoa(os.Getuid()),
		"--regid", strconv.Itoa(os.Getgid()),
		"--init-groups",
		"--no-new-privs",
		"--", "env", "PATH=" + os.Getenv("PATH"),
	}
}

// spoolRootFor is the per-test source spool root.
//
// apid writes uploaded source tarballs here (FAAS_SPOOL_ROOT) and builderd
// validates every source path against its OWN configured root before reading
// it. The two MUST agree, which is why both now derive it from here instead of
// each joining "spool" themselves.
func spoolRootFor(tmpDir string) string { return filepath.Join(tmpDir, "spool") }

// builderdConfig renders the per-test builderd.toml.
//
// source_spool_dir is the reason this is a function rather than an inline
// Sprintf: it was missing, so builderd kept the production default
// /var/spool/faas/builds while apid spooled into the test's temp dir, and
// builderd's path-traversal guard rejected every upload:
//
//	builderd: source boundary violation: path "/tmp/TestBuildMetal.../spool/x.tar.gz"
//	  is outside spool root "/var/spool/faas/builds"
//
// That failed every build-path test on the native gate (2026-09-14) with
// failure_class=infra, leaving deployments stuck at status=pending and wakes
// returning 503. The guard was right; the harness was inconsistent.
func builderdConfig(tmp, vmmdSock, builderBase, metricsAddr string) string {
	return fmt.Sprintf(
		`vmmd_socket = %q
cache_dir = %q
builder_base = %q
build_drive_dir = %q
build_export_dir = %q
source_spool_dir = %q
metrics_addr = %q
`,
		vmmdSock,
		filepath.Join(tmp, "cache"),
		builderBase,
		filepath.Join(tmp, "drive"),
		filepath.Join(tmp, "out"),
		spoolRootFor(tmp),
		metricsAddr,
	)
}

// metricsAddrFor returns an ephemeral loopback address for a daemon's
// /metrics listener.
//
// apid, imaged and builderd each default their metrics listener to a fixed
// loopback port (9101, 9102, 9105). Nothing in a test scrapes it, but the
// bind is not optional: a daemon that cannot bind its metrics port exits
// before serving anything. Reserving a concrete port by listening and then
// closing it still leaves a race before the daemon binds it; asking the
// daemon to bind port 0 lets the kernel choose the port atomically instead.
func metricsAddrFor(t *testing.T, daemon string) string {
	t.Helper()
	addr := "127.0.0.1:0"
	t.Logf("e2etest: %s metrics on %s", daemon, addr)
	return addr
}

// EdgeURL is the customer-facing entry point: gatewayd-public when the test
// booted it, and gatewayd-internal directly otherwise.
//
// Production has no path that reaches gatewayd-internal from outside — every
// customer request arrives at gatewayd-public and is handed over the unix
// socket (ADR-070). A test that talks to gatewayd-internal directly therefore
// cannot observe anything that happens in the handover, which is where the
// two-hop bugs live: PR #1284's `kind=budget` rules were silently capped
// because gatewayd-public stamped its own 3s parent budget first, and unit
// tests on either side of that boundary passed.
//
// Selecting by what the harness booted keeps this opt-in. Adding
// e2etest.GatewaydPublic to a Which mask is all it takes to move that family
// onto the production-shaped path; every other family is untouched.
func (h *Harness) EdgeURL() string {
	if h.GatewayPublicURL != "" {
		return h.GatewayPublicURL
	}
	return h.GatewayURL
}

// startImaged boots imaged and waits for it to SUBSCRIBE, not merely to be
// running: it stages the builder base first and only then listens, so a test
// that posts a deployment before that point lands in a LISTEN that does not
// exist yet and its row sits in `pending` until the test gives up.
//
// Extracted so Start and StartWithEnv share one implementation. They did not,
// and StartWithEnv simply ignored the Imaged bit — a test could ask for imaged,
// get no imaged, no error, and a deployment that never moved.
func startImaged(t *testing.T, h *Harness, bin, dbURL, tmp, appsRoot string, extraEnv []string) {
	t.Helper()
	// imaged signs every layer it publishes, and the signing key is minted by
	// writeScheddSignPub — inside the SCHEDD block. A harness that starts
	// imaged without schedd therefore left SignKeyPath empty, imaged fell back
	// to the host's /etc/faas/secrets/sign.key, and on a machine without one
	// every publish failed. imaged's need for a key does not depend on schedd
	// being present, so mint one here when nothing else has.
	if h.SignKeyPath == "" {
		_ = writeScheddSignPub(t, h)
	}
	guestInit, err := harnessGuestInit(tmp, os.Getenv("FAAS_GUEST_INIT"), os.Getenv("FAAS_TEST_KERNEL"))
	if err != nil {
		t.Fatalf("e2etest: guest init prerequisite: %v", err)
	}
	env := imagedEnv(t, dbURL, guestInit, appsRoot, tmp)
	// imaged must sign with the same keypair schedd verifies against
	// (FAAS_SIGN_PUB). Without this it falls back to the host's
	// /etc/faas/secrets/sign.key and every snapshot prime fails with
	// sig_invalid.
	if h.SignKeyPath != "" {
		env = append(env, "FAAS_SIGN_KEY="+h.SignKeyPath)
	}
	// imaged asks vmmd to materialize the parent base. Without this it dials
	// /run/faas/vmmd.sock, which the harness's vmmd does not listen on.
	if h.VMMDSock != "" {
		env = append(env, "FAAS_VMM_SOCK=unix://"+h.VMMDSock)
	}
	// Optional builder-base override (Lima / CI without ghcr creds). When
	// FAAS_TEST_BUILDER_BASE_REF is set, imaged pulls the base from there
	// instead of the production ghcr.io/poyrazk/builder-base:latest
	// (which 403s anonymously). FAAS_TEST_DEPLOY_BASE_REF, if set,
	// overrides the per-runtime base ref used by aboveBaseLayers at
	// deploy time so it also dials the stub registry. Default behavior
	// is unchanged.
	if ref := os.Getenv("FAAS_TEST_BUILDER_BASE_REF"); ref != "" {
		env = append(env, "FAAS_BUILDER_BASE_REF="+ref)
		if path := os.Getenv("FAAS_TEST_BUILDER_BASE_PATH"); path != "" {
			env = append(env, "FAAS_BUILDER_BASE_PATH="+path)
		}
	}
	if dbr := os.Getenv("FAAS_TEST_DEPLOY_BASE_REF"); dbr != "" {
		env = append(env, "FAAS_TEST_DEPLOY_BASE_REF="+dbr)
	}
	if os.Getenv("FAAS_E2E_API_HOSTING_SMOKE") == "1" && h.GatewayURL != "" {
		env = append(env, "FAAS_API_HOSTING_SMOKE_URL="+h.GatewayURL)
		env = append(env, "FAAS_APPS_DOMAIN="+testDomain)
	}
	env = append(env, h.nativeRuntimeSnapshotEnv(tmp))
	if grype := grypeReplayBin(t); grype != "" {
		env = append(env, "FAAS_GRYPE_BIN="+grype)
	}
	// extraEnv last so a caller can override a harness default — a test
	// that needs FAAS_STORAGE_ROOT somewhere writable, for instance.
	env = append(env, extraEnv...)
	// Like FAAS_E2E_APID_NODE_NAME: name imaged alone, as a compute node's
	// imaged is named, without renaming schedd (which refuses an explicit
	// default-local) or the gateway.
	for _, entry := range extraEnv {
		if nodeName, ok := strings.CutPrefix(entry, "FAAS_E2E_IMAGED_NODE_NAME="); ok && nodeName != "" {
			env = append(env, "FAAS_NODE_NAME="+nodeName)
		}
	}
	imagedStart := time.Now()
	imagedCmd := startProc(t, bin, "imaged", env)
	h.procs = append(h.procs, imagedCmd)
	// imaged is not ready when its process is up. It stages the builder
	// base first — 70s on faas-acceptance-1 in smoke run 35157946150 —
	// and only then subscribes to deployment_changed. Start used to return
	// here immediately, the test POSTed a deployment into a LISTEN that
	// did not exist yet, and imaged's catch-up sweep only looks at
	// deployments older than two hours: the image deploy sat in `pending`
	// until the test gave up, in every image-deploy test. Wait for the
	// subscription itself, not the process. Restaging a base whose guest init
	// changed takes close to three minutes on a two-vCPU shared host, so the
	// wait leaves headroom beyond that.
	// A test that stages a large base at startup (the agent base is about
	// 1 GB, scanned by Grype) can allow imaged longer.
	ready := 10 * time.Minute
	if v, err := time.ParseDuration(os.Getenv("FAAS_E2E_IMAGED_READY_TIMEOUT")); err == nil && v > ready {
		ready = v
	}
	if err := h.waitImagedListens(ready, imagedCmd); err != nil {
		// Say why: an imaged that exited (metrics port taken, base
		// staging failed) is otherwise reported only as "never
		// subscribed", with its last words lost — smoke run
		// 35217250297.
		dumpProcs(t)
		t.Fatalf("e2etest: imaged did not subscribe to its notify channels: %v", err)
	}
	t.Logf("e2etest: imaged subscribed after %s", time.Since(imagedStart).Round(time.Millisecond))
}

// A placeholder is safe only when no guest kernel is configured. Otherwise
// imaged can replace a real base's PID 1 with a script that immediately exits.
func harnessGuestInit(tmp, configured, kernel string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if kernel != "" {
		return "", fmt.Errorf("FAAS_TEST_KERNEL requires an explicit FAAS_GUEST_INIT; refusing placeholder PID 1")
	}
	path := filepath.Join(tmp, "init")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		return "", err
	}
	return path, nil
}

// nativeRuntimeSnapshotEnv points imaged and schedd at this run's native
// runtime snapshot tree. Runs without one get a path that never exists, so a
// host's own /srv/fc/native-snap never enters a test.
func (h *Harness) nativeRuntimeSnapshotEnv(tmp string) string {
	root := h.nativeRuntimeSnapshotRoot
	if root == "" {
		root = filepath.Join(tmp, "native-snap")
	}
	return "FAAS_NATIVE_RUNTIME_SNAPSHOT_ROOT=" + root
}
