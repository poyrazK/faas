// schedd config — parsed from /etc/faas/schedd.toml. Every field has a working
// default so a missing or partial file still yields a runnable daemon.

package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Config is the on-disk representation of schedd's TOML config.
type Config struct {
	// DatabaseScheduler enables the database scheduler (ADR-1027).
	DatabaseScheduler *DatabaseSchedulerConfig `toml:"database_scheduler"`

	// AppsDomain matches public routing for deployment alias activation checks.
	AppsDomain                      string `toml:"apps_domain"`
	EventAcknowledgmentWriterSlot   string `toml:"event_acknowledgment_writer_slot"`
	EventAcknowledgmentWriterRoster string `toml:"event_acknowledgment_writer_roster"`
	// SocketPath is the unix-domain socket schedd's gRPC server binds when
	// ListenAddr is empty (ADR-018, mode 0660 group `faas`). Defaults to
	// /run/faas/schedd.sock.
	SocketPath string `toml:"socket_path"`

	// ListenAddr is the location-transparent gRPC listen target
	// (issue #95, ADR-025). Accepts unix:///path or tcp://host:port.
	// When empty, falls back to unix://+SocketPath for backwards
	// compatibility. tcp targets require all server TLS paths to be set.
	ListenAddr string `toml:"listen_addr"`

	// VMMDSocket is the vmmd gRPC socket schedd dials when VMMTarget is
	// empty. Defaults to /run/faas/vmmd.sock. (ADR-014)
	VMMDSocket string `toml:"vmmd_socket"`

	// VMMTarget is the location-transparent gRPC dial target for vmmd
	// (issue #95, ADR-025). When non-empty, takes precedence over
	// VMMDSocket and supports the unix|tcp|dns schemes.
	VMMTarget string `toml:"vmmd_target"`

	// VMMTLS* configure the mTLS material schedd uses to dial vmmd
	// (issue #95). All three paths empty => no TLS; all three set =>
	// RequireAndVerifyClientCert. Partial cluster => startup error.
	VMMTLSCertPath string `toml:"vmmd_tls_cert_path"`
	VMMTLSKeyPath  string `toml:"vmmd_tls_key_path"`
	VMMTLSCAPath   string `toml:"vmmd_tls_ca_path"`

	// Server-mTLS material for the gatewayd-internal-facing gRPC surface (issue
	// #95). All three paths empty => no TLS; all three set =>
	// RequireAndVerifyClientCert. Partial cluster => startup error.
	TLSCertPath string `toml:"tls_cert_path"`
	TLSKeyPath  string `toml:"tls_key_path"`
	TLSCAPath   string `toml:"tls_ca_path"`

	// GatewaySynthSocket is the legacy unix-domain socket schedd dials
	// to fire synthetic cron requests through gatewayd-internal (spec §4.4, M7).
	// Mode 0660 group `faas` (ADR-015). Defaults to
	// /run/faas/gatewayd-internal.sock. Deprecated: multi-box schedd
	// uses GatewaySynthTarget (a wire.ParseTarget-style URL). Setting
	// GatewaySynthSocket alone keeps the legacy one-box behaviour;
	// setting GatewaySynthTarget takes precedence.
	GatewaySynthSocket string `toml:"gateway_synth_socket"`

	// GatewaySynthTarget is the wire.ParseTarget-style URL schedd
	// uses to dial gatewayd-internal's listener (placement scheduler
	// PR, ADR-025 axis 3, Q8). Accepts unix://|tcp://|dns://.
	// Multi-box operators set this to
	// tcp://<gatewayd-internal-overlay-ip>:9090 (or https://... when the
	// tailnet ACL isn't enough on its own). Empty GatewaySynthTarget
	// falls back to the legacy GatewaySynthSocket for backwards
	// compatibility — existing tests + the e2e harness rely on the
	// legacy field name. The fallback lives in cmd/schedd/main.go
	// so LoadConfig stays a thin TOML-to-struct mapping.
	GatewaySynthTarget string `toml:"gateway_synth_target"`

	// OwnerUser owns the socket file (looked up by name). Defaults to
	// faas-schedd. Only consulted when the resolved listen target is
	// a unix socket.
	OwnerUser string `toml:"owner_user"`

	// HostAgeIdentityPath is the path to the age X25519 identity
	// schedd uses to open sealed webhook secrets (issue #476 /
	// ADR-076). When non-empty, the dispatcher unseals the row's
	// SecretSealed with this identity before signing the HMAC. When
	// empty, the dispatcher falls back to pkg/secretbox.DefaultHostKeyPath
	// (the same path githubd + apid use). Mirrors cmd/meterd/main.go:939
	// where this pattern first landed.
	HostAgeIdentityPath string `toml:"host_age_identity_path"`

	// MetricsAddr is the optional bind address for /metrics. Empty disables it.
	MetricsAddr string `toml:"metrics_addr"`
	// Metrics listener timeouts (ADR-122). Each knob falls back to
	// the corresponding api.Metrics*SecondsDefault when zero. MaxHeaderBytes
	// is int64 to mirror api.DefaultMaxHeaderBytes (cast at the
	// http.Server field which is int).
	MetricsReadTimeout    time.Duration `toml:"metrics_read_timeout"`
	MetricsWriteTimeout   time.Duration `toml:"metrics_write_timeout"`
	MetricsIdleTimeout    time.Duration `toml:"metrics_idle_timeout"`
	MetricsMaxHeaderBytes int64         `toml:"metrics_max_header_bytes"`

	// DBURL is the Postgres DSN; empty falls back to $DATABASE_URL (db.Open).
	DBURL string `toml:"db_url"`

	// RetentionDuration is the §17 retention sweep window (PR #74,
	// issue #2415). STOPPED/FAILED instances are deleted from terminal_at;
	// PARKED wake-history rows are deleted from parked_at. Zero or negative reverts to
	// api.DefaultInstanceRetention (30d). The sweep itself runs at the
	// api.DefaultRetentionInterval cadence (1h) regardless.
	RetentionDuration int64 `toml:"retention_duration_ns"`

	// DeadLetterRetentionDuration is the unified Failed Events projection
	// retention window. Only dead_letter_events rows are removed; source rows
	// and audit events are retained. Zero or negative uses
	// api.DefaultDeadLetterRetention (30d).
	DeadLetterRetentionDuration int64 `toml:"dead_letter_retention_duration_ns"`

	// HeartbeatInterval is the per-node liveness sweep cadence
	// (issue #97 / ADR-025 axis 3, PR #114). Zero or negative reverts
	// to sched.DefaultHeartbeatInterval (30s). Shorter is fine for
	// dev boxes but raises Postgres write traffic — production
	// should leave it at the default unless ops have a reason.
	HeartbeatInterval time.Duration `toml:"heartbeat_interval"`

	// HeartbeatStaleness is the age threshold at which a stale
	// last_heartbeat_at flips active=false (issue #98 / ADR-028
	// acceptance: "Watchdog marks a node active=false after 90s of
	// missed pings"). Zero or negative reverts to
	// sched.DefaultHeartbeatStaleness (90s). The invariant
	// HeartbeatInterval < HeartbeatStaleness prevents a single
	// missed tick from deactivating a healthy node — keep at
	// least 2 × Interval.
	HeartbeatStaleness time.Duration `toml:"heartbeat_staleness"`

	// GatewayMetricsURL is the absolute URL of gatewayd-internal's bounded
	// request-counter metrics endpoint (issue #169 / #172). The scale-up trigger
	// scrapes this URL every cfg.ScaleUpInterval for
	// `gateway_requests_total{app=...}` so it can compute per-app
	// RPS. Empty disables only this optional scrape; the trigger
	// can still use the provider-independent VMMD activity-counter
	// signal from the instancestats reader. Defaults to
	// http://127.0.0.1:9090/metrics/gateway-requests, matching
	// gatewayd-internal's ControlAddr default.
	GatewayMetricsURL string `toml:"gateway_metrics_url"`

	// ScaleUpInterval is the per-app reactive scale-up trigger
	// cadence. Zero or negative reverts to
	// api.ScaleUpDecisionIntervalSeconds (1s). 1s is the right
	// balance between "admit Nth instance before the gateway
	// queue builds" and "don't hammer Postgres with a full app
	// list on every tick" — the trigger reads from apps +
	// instances per tick.
	ScaleUpInterval time.Duration `toml:"scaleup_interval"`

	// ReaperAggressive (issue #171) toggles the aggressive-reaper
	// scale-down path. Default ON (true) — schedd parks surplus
	// instances above max(min_instances, desired + 1) on the next
	// 10 s reaper tick when recent-window RPS is below target.
	// Set false via FAAS_REAPER_AGGRESSIVE=false to disable
	// in-place if a regression surfaces; the signal mirror still
	// runs so the metric and the audit row surface for diagnosis.
	// The flag does NOT disable the existing ReapIdle timeout
	// reaper — only the new path.
	ReaperAggressive bool `toml:"reaper_aggressive"`

	// ReaperAggressiveParkCap (issue #171) caps the number of
	// aggressive-path parks per app per 10 s tick. Zero reverts
	// to sched.MaxParksPerTickPerApp (= 8). The cap prevents a
	// single tick from blocking the reaper for `cap × ~150 ms`
	// during a sudden-scale-down storm. The existing
	// ReapIdle / SelectEvictions paths are NOT capped — they
	// already drain at their own cadences.
	ReaperAggressiveParkCap int `toml:"reaper_aggressive_park_cap"`

	// MeasuredAdmission (ADR-909) admits RAM by each node's measured
	// memory instead of Σ(ram_mb + 8). Reservations may then overcommit up
	// to api.MeasuredAdmissionMaxOvercommitPercent of the ceiling, and the
	// reaper evicts when measured memory crosses it. Default on (ADR-909
	// accepted 2026-10-12); measured_admission = false restores reservation
	// admission. A node without a fresh measurement keeps the reservation
	// check either way.
	MeasuredAdmission bool `toml:"measured_admission"`

	// QuietPauseAdmission (ADR-1151) makes the vCPU and CPU gates count only
	// active instances: bookings less those vmmd reports quiet-paused, with
	// all bookings capped at api.QuietPauseMaxVCPUOvercommitPercent of the
	// budget. On by default (ADR-1151 amendment 2026-10-31), as vmmd's
	// quiet_pause is; quiet_pause_admission = false turns it off, and
	// FAAS_QUIET_PAUSE_ADMISSION overrides it either way. A node without a
	// fresh sample counts every booking.
	QuietPauseAdmission bool `toml:"quiet_pause_admission"`

	// CPUAbuseMode (ADR-20261112120603) is the sustained CPU abuse switch:
	// off, shadow (audit and count only; the default) or enforce (recycle
	// Free instances pinned at their CPU quota for 15 minutes and escalate
	// repeats to the account abuse hold). FAAS_CPU_ABUSE_MODE overrides it.
	CPUAbuseMode string `toml:"cpu_abuse_mode"`

	// MeasuredCPUAdmission (ADR 20261029151111) makes the vCPU and CPU gates
	// charge an instance the latest instance stats sample measured its
	// measured host CPU instead of its booking, never less than
	// api.MeasuredCPUMinChargePercent of the booking, and stops counting its
	// guest vCPUs; all bookings stay capped at
	// api.MeasuredCPUMaxOvercommitPercent of the budget. On by default
	// (amendment 2026-10-31); measured_cpu_admission = false turns it off,
	// and FAAS_MEASURED_CPU_ADMISSION overrides it either way. A node
	// without a fresh sample counts every booking.
	MeasuredCPUAdmission bool `toml:"measured_cpu_admission"`

	// CPUPressureBackstop (ADR 20261030100950) makes this schedd hold the
	// nodes whose readings it receives under CPU pressure while their tenant
	// tasks wait for CPU (api.NodeCPUPressureStallPercent) and their CPUs
	// are nearly all busy (api.NodeCPUPressureBusyPercent). Every schedd
	// honours a hold: placement prefers other nodes and admission counts the
	// node's bookings in full. On by default (amendment 2026-10-31);
	// cpu_pressure_backstop = false turns it off, and
	// FAAS_CPU_PRESSURE_BACKSTOP overrides it either way. The readings'
	// gauges are published either way.
	CPUPressureBackstop bool `toml:"cpu_pressure_backstop"`

	// QuietPauseLedger (ADR-20261023171905) records the quiet pauses this
	// schedd's node reports in the pause ledger, for meterd to subtract from
	// billed seconds once its quiet_pause_unbilled switch is on. Off by
	// default; FAAS_QUIET_PAUSE_LEDGER overrides it.
	QuietPauseLedger bool `toml:"quiet_pause_ledger"`
	// IdleLadderIdleOut (ADR-20261107122928 §3) hands idle-out to vmmd's
	// idle ladder: an instance vmmd holds quiet-paused stays resident past
	// its idle timeout and parks IdleLadderSnapshotAfterSeconds after its
	// last request, or sooner under RAM pressure, instead of freezing. It
	// applies only to accounts the quiet_pause_unbilled platform flag
	// releases, since only the pause ledger leaves those seconds unbilled,
	// and is ignored unless quiet_pause_ledger is on. Turn it on only where
	// meterd's quiet_pause_unbilled mode is on. Off by default;
	// FAAS_IDLE_LADDER_IDLE_OUT overrides it.
	IdleLadderIdleOut bool `toml:"idle_ladder_idle_out"`

	// IdleInboundFlowsOnly (ADR-20261107122928 amendment 10) makes the
	// reaper's open-connection rule (G7) count only the flows a peer opened
	// toward an instance, so connections the guest holds open itself no
	// longer count as activity anywhere G7 is read (idle parking, early
	// freeze, scale-in, pressure park, eviction order, running reason). Nodes that do not report the split keep
	// counting every flow. On by default (amendment 11); FAAS_IDLE_INBOUND_FLOWS_ONLY
	// overrides it and runtime config idle_inbound_flows_only_enabled
	// overrides both while schedd runs.
	IdleInboundFlowsOnly bool `toml:"idle_inbound_flows_only"`

	// CronPrewake (ADR-20261107122928 §4, amendment 3) files a prewarm
	// intent for an app with no resident instance one minute before its
	// next HTTP cron fire, so the run finds the app awake instead of
	// waiting on a snapshot restore. Like the idle-out it applies only to
	// accounts the quiet_pause_unbilled platform flag releases, and it needs
	// the prewarm drain (FAAS_PREWARM_ENABLED=1). Off by default;
	// FAAS_CRON_PREWAKE overrides it.
	CronPrewake bool `toml:"cron_prewake"`

	// FrozenTier (ADR-1151) freezes an idle eligible function instance in
	// place at its idle timeout instead of parking it: vmmd keeps the VM
	// paused in memory, unbilled, and the next request thaws it. Off by
	// default. Thawing and parking frozen instances run either way, so
	// turning it off drains the tier within FrozenTTL. FAAS_FROZEN_TIER
	// overrides it.
	FrozenTier bool `toml:"frozen_tier"`
	// ReadinessProbeAppHost (ADR-20261119140000) makes vmmd's readiness and
	// prime GETs for a production deployment send the app's public host
	// (`<slug>.<apps_domain>`) and X-Forwarded-Proto: https instead of the
	// instance address, so apps that allow-list their host names pass
	// readiness. Off by default until prod-tested.
	// FAAS_READINESS_PROBE_APP_HOST overrides it.
	ReadinessProbeAppHost bool `toml:"readiness_probe_app_host"`
	// FrozenTierApps (ADR-1151 step 3) extends the frozen tier from
	// functions to request-mode apps whose declared pause is not never.
	// On by default (ADR-1151 amendment 2026-10-27) and ignored unless
	// frozen_tier is on. FAAS_FROZEN_TIER_APPS overrides it.
	FrozenTierApps bool `toml:"frozen_tier_apps"`
	// FrozenTierWorkers (ADR-20261019103000) lets a worker pool freeze a
	// surplus worker that holds no queue lease instead of stopping it, and
	// thaw it before booting a new one. Off by default and ignored unless
	// frozen_tier is on. FAAS_FROZEN_TIER_WORKERS overrides it.
	FrozenTierWorkers bool `toml:"frozen_tier_workers"`
	// FrozenProactiveCompress (ADR 20261031143521) compresses frozen VMs
	// into memory-only swap on nodes near their RAM ceiling, longest frozen
	// first, so the RAM they free goes back to admission. On by default; a
	// node without the zswap role answers unavailable and is left alone.
	// FAAS_FROZEN_PROACTIVE_COMPRESS overrides it either way.
	FrozenProactiveCompress bool `toml:"frozen_proactive_compress"`
	// FrozenTierEarlyFreezeAfterS (ADR-20261021215353) freezes a quiet
	// between_requests instance this many seconds after its last request
	// instead of at its idle timeout, so it stops accruing usage soon after
	// it last served. 0 is off; otherwise 2-300, by default
	// api.FrozenEarlyFreezeDefaultSeconds (ADR 20261102072403). Ignored unless
	// frozen_tier is on. FAAS_FROZEN_TIER_EARLY_FREEZE_AFTER_S overrides it.
	FrozenTierEarlyFreezeAfterS int `toml:"frozen_tier_early_freeze_after_s"`

	// FrozenFastPath (ADR-1740) thaws a frozen VM from a ticket recorded
	// when it froze: one runtime-values read beside the vmmd thaw and one
	// guarded update instead of the ordinary wake path's reads. Off by
	// default; tickets live in memory, so turning it off takes effect at
	// once. FAAS_FROZEN_FAST_PATH overrides it.
	FrozenFastPath bool `toml:"frozen_fast_path"`

	// OwnerCache (ADR-1741) serves a production wake's reads from an in-memory
	// entry per app, dropped when the app's runtime generation moves
	// (app_runtime_changed); the admission insert commits only while that
	// generation holds. Off by default. FAAS_OWNER_CACHE overrides it.
	OwnerCache bool `toml:"owner_cache"`

	// AsyncWakeFinalize (ADR-20261105090246) answers a booted wake as soon as
	// its RUNNING publication commits and records what the boot proved (the
	// observed workload class and the secret delivery) afterwards. Off by
	// default. FAAS_ASYNC_WAKE_FINALIZE overrides it.
	AsyncWakeFinalize bool `toml:"async_wake_finalize"`

	// MigratingWatchdogTickLimit (ADR-067) caps the per-tick
	// batch of state='migrating' rows the watchdog self-heals.
	// Zero reverts to api.MigratingWatchdogTickLimit (= 50).
	// The cap prevents a wedged-migration storm from monopolising
	// the schedd worker pool when many rows are stuck at once
	// (e.g. after a multi-node outage).
	MigratingWatchdogTickLimit int `toml:"migrating_watchdog_tick_limit"`

	// MigratingWatchdogIntervalSeconds (ADR-067) is the watchdog
	// tick cadence in seconds. Zero reverts to
	// api.MigratingWatchdogIntervalSeconds (= 1). The 1 s default
	// matches the §6.1 instance watchdog — operators that want
	// less aggressive reconciliation (e.g. to lower DB load)
	// can bump this; the conditional UPDATE on
	// state='migrating' keeps the per-row work idempotent.
	MigratingWatchdogIntervalSeconds int `toml:"migrating_watchdog_interval_seconds"`

	// DeadNodeReconcilerIntervalSeconds is the cadence of the
	// stale-RUNNING billing-leak self-healer in seconds. Zero
	// reverts to api.DeadNodeReconcilerIntervalSeconds (= 30).
	// Deliberately coarser than the §6.1 watchdog's 1 s tick:
	// the staleness window this sweeper enforces is 120 s
	// (api.DeadNodeReconcilerStalenessSeconds), so a 1 s tick
	// would issue ~120 no-op queries per node death before any
	// row is even eligible. Operators that want faster bill-stop
	// on a node death can lower this; doing so under 10 s is not
	// useful because the staleness threshold dominates the
	// earliest-possible reconciliation time.
	DeadNodeReconcilerIntervalSeconds int `toml:"dead_node_reconciler_interval_seconds"`

	// DeadNodeReconcilerStalenessSeconds is how stale a
	// compute_node's last_heartbeat_at must be (OR active=false)
	// before its RUNNING instances are eligible for the
	// failed-transition self-heal. Zero reverts to
	// api.DeadNodeReconcilerStalenessSeconds (= 120). The default
	// is the §6.1 heartbeat staleness (90 s) plus one 30 s
	// tick of slack — short enough that a customer sees the
	// bill stop within two reconciliation cycles after a vmmd
	// dies, long enough that a transient heartbeat hiccup (a
	// single missed 30 s ping) does not spuriously terminate
	// live instances.
	DeadNodeReconcilerStalenessSeconds int `toml:"dead_node_reconciler_staleness_seconds"`

	// NodeName is the multi-box gate (ADR-056, mirrored from vmmd's
	// [compute_node].name). When set, schedd constructs the
	// handshake-layer NodeVerifier and surfaces a populated
	// compute_nodes snapshot to every mTLS leg on listen. Empty
	// (one-box dev / pre-slice-3 schedd) keeps the verifier off
	// entirely — stdlib chain + RFC 6125 SAN + EKU alone run. The
	// synthetic `default-local` row seeded by migration 00024 is
	// always present, so the verifier, when wired, finds at least
	// one entry to bind against.
	//
	// The field is intentionally not backed by a [compute_node] TOML
	// subsection: the node identity is deployment-owned and is injected
	// through FAAS_NODE_NAME on each node-local schedd. The control-plane
	// schedd leaves it empty; compute schedds resolve their own durable
	// compute_nodes row before serving requests. The row may remain
	// drained during rollout until the full daemon set is healthy.
	NodeName string `toml:"node_name"`

	// Role is the box shape this schedd inhabits (Gate-B; env
	// override FAAS_SCHEDD_ROLE wins when set). M9 permits a
	// node-local schedd under RoleComputeOnly. RoleSingleBox is the default and lets
	// single-box dev boot unmoved. The host_vars setting
	// `faas_box_role: control-plane` propagates through ansible
	// to FAAS_SCHEDD_ROLE on the schedd unit; a missing env
	// keeps the field at RoleSingleBox.
	Role role.Role `toml:"role"`
}

// ResolveListenTarget returns the gRPC target schedd should bind.
// ListenAddr wins when set; otherwise unix://+SocketPath.
func (c *Config) ResolveListenTarget() string {
	if c.ListenAddr != "" {
		return c.ListenAddr
	}
	return "unix://" + c.SocketPath
}

// ResolveLocalNodeID translates cfg.NodeName → compute_nodes.id
// at startup, returning the durable Phase 2 / Gate A shard key
// this schedd owns. Phase 2 / Gate A, migration 00083. The
// empty-NodeName legacy posture returns ("", nil): the schedd
// is the implicit owner of every app on the box, the ownership
// guard short-circuits, and the single-box install preserves
// bit-for-bit behaviour.
//
// Failures (DB outage, NodeName set but no matching compute_nodes
// row, NodeName resolves to default-local while
// any non-default-local is active) return a non-nil error so
// cmd/schedd's main exits fast — a misconfigured schedd
// silently falling back to in-process ownership would mask
// the multi-box wiring and route every wake to the local
// schedd instead of the owner.
func (c *Config) ResolveLocalNodeID(ctx context.Context, store state.Store) (string, error) {
	if c.NodeName == "" {
		return "", nil
	}
	// Look up the durable compute_nodes row by name. A compute-only
	// schedd is allowed to resolve its owner while the row is drained:
	// the release rollout intentionally keeps placement disabled until
	// every daemon is healthy, then activates the row. Other roles retain
	// the fail-closed active-row requirement.
	cn, err := store.ComputeNodeByName(ctx, c.NodeName)
	if err != nil {
		return "", fmt.Errorf("schedd: resolve %s: %w", c.NodeName, err)
	}
	if !cn.Active && c.Role != role.RoleComputeOnly {
		return "", fmt.Errorf("schedd: compute_node %s is inactive", c.NodeName)
	}
	if cn.Name == "default-local" {
		// Multi-box guard: refuse to start schedd as the
		// legacy default-local row while any non-default-local
		// is also active. The synthetic default-local is
		// only meant to carry single-box apps; an operator
		// who set NodeName=default-local on a multi-box
		// install has a config bug that the runbook would
		// silently mask.
		return "", fmt.Errorf("schedd: refusing to start as default-local on a multi-node fleet (NodeName=%q must match a non-default-local active row)", c.NodeName)
	}
	return cn.ID, nil
}

// ResolveVMMTarget returns the gRPC dial target for vmmd. VMMTarget
// wins when set; otherwise unix://+VMMDSocket.
func (c *Config) ResolveVMMTarget() string {
	if c.VMMTarget != "" {
		return c.VMMTarget
	}
	return "unix://" + c.VMMDSocket
}

func (c *Config) GetAppsDomain(env func(string) string) string {
	if value := env("FAAS_APPS_DOMAIN"); value != "" {
		return value
	}
	return c.AppsDomain
}

// LoadServerTLS returns the server's mTLS config when all three TLS
// paths are set, or (nil, nil) when none are set. Partial cluster is
// rejected — wire.LoadServerTLSConfig names the missing fields.
func (c *Config) LoadServerTLS() (*tls.Config, error) {
	return wire.LoadServerTLSConfig(c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath)
}

// LoadServerTLSWithVerifier is the ADR-056 variant of LoadServerTLS.
// Schedd is the control-plane trust anchor, so it wires the
// verifier unconditionally when the multi-box gate is open.
func (c *Config) LoadServerTLSWithVerifier(v wire.NodeVerifier) (*tls.Config, error) {
	return wire.LoadServerTLSConfigWithVerifier(c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath, v)
}

// LoadServerTLSWithPrefixAndVerifierAndReload is the ADR-052 §5
// / PR-E variant: per-handshake verifier + SIGHUP-driven cert
// rotation. nil v and nil reload are tolerated and degrade to
// LoadServerTLS (no hook, no callback) — same shape as the
// LoadServerTLSWithVerifier back-compat path. The reload closure
// is consulted by stdlib on every server-side handshake via
// tls.Config.GetConfigForClient (the canonical stdlib server
// callback — confusingly named; see pkg/wire/grpc.go:639-647).
func (c *Config) LoadServerTLSWithPrefixAndVerifierAndReload(v wire.NodeVerifier, reload wire.ReloadFunc) (*tls.Config, error) {
	return wire.LoadServerTLSConfigWithPrefixAndVerifierAndReload("", c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath, v, reload)
}

// LoadVMMTLS returns the client mTLS config schedd uses to dial vmmd.
// Empty cluster returns (nil, nil) — single-box default. Partial
// cluster is rejected with the vmmd_tls_* field names (not the
// generic tls_*) so an operator can map the error straight to a TOML
// key.
func (c *Config) LoadVMMTLS() (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefix("vmmd_", c.VMMTLSCertPath, c.VMMTLSKeyPath, c.VMMTLSCAPath)
}

// LoadVMMTLSWithVerifier is the ADR-056 variant of LoadVMMTLS.
// Mirrors the prefix semantics (vmmd_ for error naming).
func (c *Config) LoadVMMTLSWithVerifier(v wire.NodeVerifier) (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefixAndVerifier("vmmd_", c.VMMTLSCertPath, c.VMMTLSKeyPath, c.VMMTLSCAPath, v)
}

// LoadVMMTLSWithPrefixAndVerifierAndReload is the ADR-052 §5
// / PR-E variant of LoadVMMTLSWithVerifier. Same back-compat
// contract as LoadServerTLSWithPrefixAndVerifierAndReload:
// nil v / nil reload tolerate the single-box / pre-rotation
// paths. The reload closure re-issues the client leaf on every
// handshake via tls.Config.GetClientCertificate; the trust root
// is fixed at config-build time per ADR-052 §Risks "CA rotation
// pain" (stdlib has no per-handshake client RootCAs callback).
func (c *Config) LoadVMMTLSWithPrefixAndVerifierAndReload(v wire.NodeVerifier, reload wire.ReloadFunc) (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefixAndVerifierAndReload("vmmd_", c.VMMTLSCertPath, c.VMMTLSKeyPath, c.VMMTLSCAPath, v, reload)
}

// MetricsListener returns the *http.Server timeouts + MaxHeaderBytes
// for schedd's metrics listener (ADR-122). Each knob falls back to
// the corresponding api.Metrics*SecondsDefault when the TOML field
// is zero. Same shape as cmd/meterd/config.go::MetricsListener;
// the listener builds a single struct at one call site
// (cmd/schedd/main.go:metricsListenAndServe factory).
func (c *Config) MetricsListener() (read, write, idle time.Duration, maxHeaderBytes int64) {
	read = c.MetricsReadTimeout
	if read == 0 {
		read = time.Duration(api.MetricsReadTimeoutSecondsDefault) * time.Second
	}
	write = c.MetricsWriteTimeout
	if write == 0 {
		write = time.Duration(api.MetricsWriteTimeoutSecondsDefault) * time.Second
	}
	idle = c.MetricsIdleTimeout
	if idle == 0 {
		idle = time.Duration(api.MetricsIdleTimeoutSecondsDefault) * time.Second
	}
	maxHeaderBytes = c.MetricsMaxHeaderBytes
	if maxHeaderBytes == 0 {
		maxHeaderBytes = api.DefaultMaxHeaderBytes
	}
	return
}

// LoadConfig reads a TOML file at path with defaults filled in. A missing file
// is not an error — the defaults produce a working daemon.
func LoadConfig(path string) (*Config, error) {
	c := &Config{
		AppsDomain:         hostidentity.DefaultAppsDomain,
		SocketPath:         "/run/faas/schedd.sock",
		VMMDSocket:         "/run/faas/vmmd.sock",
		GatewaySynthSocket: "/run/faas/gatewayd-internal.sock",
		// GatewaySynthTarget stays empty by default so the fallback
		// in cmd/schedd/main.go (synthTarget == "" → "unix://"+
		// GatewaySynthSocket) owns the default-target resolution.
		// That preserves the one-box path (synthTarget resolves to
		// "unix:///run/faas/gatewayd-internal.sock") AND lets the
		// e2e harness's gateway_synth_socket TOML entry actually
		// override the dial — a previous PR landed a non-empty
		// default here, which silently shadowed the legacy socket
		// and broke the drain goroutine in
		// TestE2E_AsyncInvoke_PostEnqueuesRowAndDrainCompletesIt
		// and TestE2E_QueueSend_DrainLongPoll (e2e harness points
		// gateway_synth_socket at /tmp/.../gatewayd-internal.sock).
		// Multi-box operators set gateway_synth_target TOML or
		// FAAS_GATEWAY_SYNTH_TARGET env to take precedence.
		GatewaySynthTarget: "",
		OwnerUser:          "faas-schedd",
		// Issue #169 / #172: default to gatewayd-internal's loopback
		// control listener. Empty disables the trigger (the
		// loop with WithScaleUp(nil) skips the ticker arm).
		GatewayMetricsURL: "http://127.0.0.1:9090/metrics/gateway-requests",
		// issue #171: aggressive reaper defaults to ON. Operators
		// can flip FAAS_REAPER_AGGRESSIVE=false to disable in-place
		// without redeploying.
		ReaperAggressive: true,
		// ADR-909 (accepted 2026-10-12): admit by measured memory.
		MeasuredAdmission: true,
		// ADR-1151 amendment 2026-10-27: request-mode apps join the frozen
		// tier whenever frozen_tier is on. FAAS_FROZEN_TIER_APPS=false or
		// frozen_tier_apps = false keeps the tier to functions.
		FrozenTierApps: true,
		// Amendments of 2026-10-31 to ADR-1151, ADR 20261029151111 and
		// ADR 20261030100950: admit CPU by what instances use, with the
		// pressure backstop. Release rollouts re-render schedd.toml from the
		// manifest, so only a binary default keeps them on; each stays an
		// opt-out (= false in schedd.toml).
		QuietPauseAdmission: true,
		// ADR-20261112120603: shadow until production signals are reviewed.
		CPUAbuseMode: string(sched.DefaultCPUAbuseMode),
		// ADR 20261031143521: zswap (the role's canary list) gates it per
		// node.
		FrozenProactiveCompress: true,
		MeasuredCPUAdmission:    true,
		CPUPressureBackstop:     true,
		// ADR 20261102072403: early freeze on by default for density; 0 in
		// schedd.toml or FAAS_FROZEN_TIER_EARLY_FREEZE_AFTER_S turns it off.
		FrozenTierEarlyFreezeAfterS: api.FrozenEarlyFreezeDefaultSeconds,
		// ADR-067: 0 means "use the api.* default"
		// (api.MigratingWatchdogTickLimit = 50,
		// api.MigratingWatchdogIntervalSeconds = 1). cmd/schedd/main.go
		// fills them in at loop-construction time so an unset TOML
		// and an unset env var both resolve to the spec defaults.
		MigratingWatchdogTickLimit:       0,
		MigratingWatchdogIntervalSeconds: 0,
		// Stale-RUNNING billing-leak self-healer. 0 means "use the
		// api.* default" (api.DeadNodeReconcilerIntervalSeconds = 30,
		// api.DeadNodeReconcilerStalenessSeconds = 120).
		// cmd/schedd/main.go fills them in at loop-construction
		// time so an unset TOML and an unset env var both resolve
		// to the spec defaults.
		DeadNodeReconcilerIntervalSeconds:  0,
		DeadNodeReconcilerStalenessSeconds: 0,
		// ADR-20261107122928 amendment 11: on by default.
		IdleInboundFlowsOnly: true,
	}
	applyRoutingEnv := func() {
		// These overlays are the deployment-safe path for split-box
		// routing: the endpoint is host-specific, while the TOML stays
		// portable across control-plane nodes. LookupEnv is intentional
		// for metrics so an operator can explicitly disable the scrape.
		if v := os.Getenv("FAAS_GATEWAY_SYNTH_TARGET"); v != "" {
			c.GatewaySynthTarget = v
		}
		if v, ok := os.LookupEnv("FAAS_GATEWAY_METRICS_URL"); ok {
			c.GatewayMetricsURL = v
		}
		// Production delivers the root-owned host.age identity through
		// systemd LoadCredential. The credential path is host-specific and
		// therefore overrides the portable TOML value when present.
		if v := os.Getenv("FAAS_HOST_AGE_IDENTITY_PATH"); v != "" {
			c.HostAgeIdentityPath = v
		}
		// The control-plane role renders this and faas-schedd.socket's
		// ListenStream from one variable, so the durable socket always
		// carries the address schedd serves (ADR-1736).
		if v := os.Getenv("FAAS_SCHEDD_LISTEN_ADDR"); v != "" {
			c.ListenAddr = v
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Gate-B: even on the missing-file path, resolve Role
			// against FAAS_SCHEDD_ROLE so env wins over the empty
			// TOML default. role.FromConfig falls back to
			// RoleSingleBox when the env is unset.
			c.Role = role.FromConfig(string(c.Role), "FAAS_SCHEDD_ROLE")
			applyRoutingEnv()
			c.overlayEventAcknowledgmentWriterEnv()
			return c, loadDatabaseSchedulerFile(c)
		}
		return nil, fmt.Errorf("schedd: read %q: %w", path, err)
	}
	if err := toml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("schedd: parse %q: %w", path, err)
	}
	// Gate-B: resolve Role AFTER toml.Unmarshal so the post-decode
	// c.Role is consulted against FAAS_SCHEDD_ROLE. Setting Role in
	// the defaults-struct literal lets toml.Unmarshal overwrite it,
	// which would silently make the env override dead. The role
	// gate at boot calls role.Require to refuse to start under the
	// wrong box shape.
	c.Role = role.FromConfig(string(c.Role), "FAAS_SCHEDD_ROLE")
	// Mega-PR-A (issue #911 / ADR-110 PR-1): env-var overlay for
	// NodeName so the systemd drop-in (deploy/ansible/roles/
	// control_plane_service/files/faas-schedd.service.d/
	// 99-faas-node-name.conf) can override the TOML node_name on
	// every control-plane box. Empty keeps the TOML value
	// (single-box dev back-compat).
	c.overlayEventAcknowledgmentWriterEnv()
	if v := os.Getenv("FAAS_NODE_NAME"); v != "" {
		c.NodeName = v
	}
	// ADR-20261023171905: FAAS_QUIET_PAUSE_LEDGER overrides quiet_pause_ledger.
	if v := os.Getenv("FAAS_QUIET_PAUSE_LEDGER"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_QUIET_PAUSE_LEDGER must be a boolean (got %q)", v)
		}
		c.QuietPauseLedger = enabled
	}
	// ADR-20261107122928: FAAS_IDLE_LADDER_IDLE_OUT overrides idle_ladder_idle_out.
	if v := os.Getenv("FAAS_IDLE_LADDER_IDLE_OUT"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_IDLE_LADDER_IDLE_OUT must be a boolean (got %q)", v)
		}
		c.IdleLadderIdleOut = enabled
	}
	// ADR-20261107122928 amendment 10: FAAS_IDLE_INBOUND_FLOWS_ONLY overrides
	// idle_inbound_flows_only.
	if v := os.Getenv("FAAS_IDLE_INBOUND_FLOWS_ONLY"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_IDLE_INBOUND_FLOWS_ONLY must be a boolean (got %q)", v)
		}
		c.IdleInboundFlowsOnly = enabled
	}
	// ADR-20261107122928 amendment 3: FAAS_CRON_PREWAKE overrides cron_prewake.
	if v := os.Getenv("FAAS_CRON_PREWAKE"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_CRON_PREWAKE must be a boolean (got %q)", v)
		}
		c.CronPrewake = enabled
	}
	// ADR-20261119140000: FAAS_READINESS_PROBE_APP_HOST overrides
	// readiness_probe_app_host.
	if v := os.Getenv("FAAS_READINESS_PROBE_APP_HOST"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_READINESS_PROBE_APP_HOST must be a boolean (got %q)", v)
		}
		c.ReadinessProbeAppHost = enabled
	}
	// ADR-1151: FAAS_FROZEN_TIER overrides frozen_tier.
	if v := os.Getenv("FAAS_FROZEN_TIER"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_FROZEN_TIER must be a boolean (got %q)", v)
		}
		c.FrozenTier = enabled
	}
	// ADR-1740: FAAS_FROZEN_FAST_PATH overrides frozen_fast_path.
	if v := os.Getenv("FAAS_FROZEN_FAST_PATH"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_FROZEN_FAST_PATH must be a boolean (got %q)", v)
		}
		c.FrozenFastPath = enabled
	}
	// ADR-1741: FAAS_OWNER_CACHE overrides owner_cache.
	if v := os.Getenv("FAAS_OWNER_CACHE"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_OWNER_CACHE must be a boolean (got %q)", v)
		}
		c.OwnerCache = enabled
	}
	// ADR-20261105090246: FAAS_ASYNC_WAKE_FINALIZE overrides async_wake_finalize.
	if v := os.Getenv("FAAS_ASYNC_WAKE_FINALIZE"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_ASYNC_WAKE_FINALIZE must be a boolean (got %q)", v)
		}
		c.AsyncWakeFinalize = enabled
	}
	if v := os.Getenv("FAAS_FROZEN_TIER_APPS"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_FROZEN_TIER_APPS must be a boolean (got %q)", v)
		}
		c.FrozenTierApps = enabled
	}
	// The density switches default on (amendments of 2026-10-31). A manifest
	// render rewrites schedd.toml at every rollout, so a node's opt-out set
	// there does not last; an environment drop-in does.
	for _, sw := range []struct {
		env string
		dst *bool
	}{
		{"FAAS_QUIET_PAUSE_ADMISSION", &c.QuietPauseAdmission},
		{"FAAS_MEASURED_CPU_ADMISSION", &c.MeasuredCPUAdmission},
		{"FAAS_CPU_PRESSURE_BACKSTOP", &c.CPUPressureBackstop},
		{"FAAS_FROZEN_PROACTIVE_COMPRESS", &c.FrozenProactiveCompress},
	} {
		if v := os.Getenv(sw.env); v != "" {
			enabled, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("schedd: %s must be a boolean (got %q)", sw.env, v)
			}
			*sw.dst = enabled
		}
	}
	if v := os.Getenv("FAAS_FROZEN_TIER_WORKERS"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_FROZEN_TIER_WORKERS must be a boolean (got %q)", v)
		}
		c.FrozenTierWorkers = enabled
	}
	// ADR-20261021215353: FAAS_FROZEN_TIER_EARLY_FREEZE_AFTER_S overrides
	// frozen_tier_early_freeze_after_s.
	if v := os.Getenv("FAAS_FROZEN_TIER_EARLY_FREEZE_AFTER_S"); v != "" {
		seconds, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("schedd: FAAS_FROZEN_TIER_EARLY_FREEZE_AFTER_S must be an integer (got %q)", v)
		}
		c.FrozenTierEarlyFreezeAfterS = seconds
	}
	if s := c.FrozenTierEarlyFreezeAfterS; s != 0 && (s < api.FrozenEarlyFreezeMinSeconds || s > api.FrozenEarlyFreezeMaxSeconds) {
		return nil, fmt.Errorf("schedd: frozen_tier_early_freeze_after_s must be 0 or %d-%d (got %d)", api.FrozenEarlyFreezeMinSeconds, api.FrozenEarlyFreezeMaxSeconds, s)
	}
	// ADR-20261112120603: an environment drop-in survives the manifest
	// render that rewrites schedd.toml at every rollout.
	if v := os.Getenv("FAAS_CPU_ABUSE_MODE"); v != "" {
		c.CPUAbuseMode = v
	}
	if _, err := sched.ParseCPUAbuseMode(c.CPUAbuseMode); err != nil {
		return nil, fmt.Errorf("schedd: cpu_abuse_mode: %w", err)
	}
	applyRoutingEnv()
	return c, loadDatabaseSchedulerFile(c)
}

// loadDatabaseSchedulerFile reads [database_scheduler] from the file
// FAAS_SCHEDD_DATABASE_CONFIG names (ADR-1027). Ansible renders that file
// from the deployment manifest's database hosts, beside the operator's
// schedd.toml; the table may live in only one of them.
func loadDatabaseSchedulerFile(c *Config) error {
	path := os.Getenv("FAAS_SCHEDD_DATABASE_CONFIG")
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path) //nolint:gosec // operator-configured path
	if err != nil {
		return fmt.Errorf("schedd: read FAAS_SCHEDD_DATABASE_CONFIG: %w", err)
	}
	var file struct {
		DatabaseScheduler *DatabaseSchedulerConfig `toml:"database_scheduler"`
	}
	if err := toml.Unmarshal(b, &file); err != nil {
		return fmt.Errorf("schedd: parse %q: %w", path, err)
	}
	if file.DatabaseScheduler == nil {
		return fmt.Errorf("schedd: %q has no [database_scheduler]", path)
	}
	if c.DatabaseScheduler != nil {
		return fmt.Errorf("schedd: [database_scheduler] is in both the config and %q", path)
	}
	c.DatabaseScheduler = file.DatabaseScheduler
	return nil
}

func (c *Config) overlayEventAcknowledgmentWriterEnv() {
	if v := os.Getenv("FAAS_EVENT_ACK_WRITER_SLOT"); v != "" {
		c.EventAcknowledgmentWriterSlot = v
	}
	if v := os.Getenv("FAAS_EVENT_ACK_WRITER_ROSTER"); v != "" {
		c.EventAcknowledgmentWriterRoster = v
	}
}
