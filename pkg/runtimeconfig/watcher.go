// Package runtimeconfig provides the small daemon-side consumer used by
// settings that are safe to change while a process is serving traffic.
//
// The control plane owns the durable runtime_config_entries row.  A watcher
// keeps a local version watermark, applies only acknowledged rows, and
// re-reads the table after notifications, reconnects, and a repair interval.
// Notifications are deliberately treated as wake-ups rather than durable
// delivery.
package runtimeconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	KeyTenantSurfaces = "tenant_surfaces_enabled"
	// KeyProductControlCustomerMCP releases the Product Control customer MCP
	// server (ADR-20261223083954); the public edge takes an app's MCP path
	// only while it is on.
	KeyProductControlCustomerMCP = "product_control_customer_mcp_enabled"
	KeyHSTS                      = "hsts_enabled"
	KeyDataPlacement             = "data_placement_enabled"
	KeyS3                        = "s3_enabled"
	// KeyAPIMonetization releases API monetization (ADR-20261018090210).
	KeyAPIMonetization = "api_monetization_enabled"
	// KeyPlatformReleasePause is the break-glass release pause (ADR
	// 20261022140000): while true, apid refuses new deployments and starts no
	// scheduled release, and builderd claims no queued build. Rollbacks and
	// running workloads are unaffected.
	KeyPlatformReleasePause = "platform_release_pause_enabled"
	// KeyFullEnvironmentClones turns on the machinery only full environment
	// clones use (ADR-590): schedd's wake and migration ownership recorders,
	// gatewayd's clone readiness read for stage URLs and apid's clone
	// coordinator. Daemons start with it on and apply the durable value at
	// their first reconcile; turn it on fleet-wide before admitting clones.
	KeyFullEnvironmentClones = "full_environment_clones_enabled"
	// KeyOperationsGeneralAdmission opens Operations admission to every
	// account whose operations capability flag is on, without a preview
	// cohort (ADR-20261017102231 amendment 2). apid and gatewayd-internal
	// read it; off falls back to each node's cohort file.
	KeyOperationsGeneralAdmission = "operations_general_admission"
	// KeyOperationsGeneralAdmissionKinds lists the execution families general
	// admission opens ("http,workflow,job" by default), so one family can be
	// closed in beta without closing the others.
	KeyOperationsGeneralAdmissionKinds = "operations_general_admission_kinds"

	// Retired CPU shape keys (ADR-20261109172421): every app's CPU follows
	// its instance size, so no daemon reads them. apid keeps them as
	// read-only catalog entries for the rows already stored.
	KeyAppCPUBaselineMillicoresPerGB = "app_cpu_baseline_millicores_per_gb"
	KeyAppCPUCeilingFloorMillicores  = "app_cpu_ceiling_floor_millicores"
	KeyGuestVCPUMillicores           = "guest_vcpu_millicores"
	KeyGuestVCPUFromCPUApps          = "guest_vcpu_from_cpu_apps"
	KeyCPUSizeApps                   = "cpu_size_apps"
	// KeyCPUAdmission (enforce or observe) is retired too: CPU never
	// refuses work.
	KeyCPUAdmission = "cpu_admission"

	// KeyDevPrimeServes lets schedd promote a `gregale dev` deployment's
	// healthy prime instead of capturing and parking it first
	// (ADR-20261122200000).
	KeyDevPrimeServes = "dev_prime_serves_enabled"
	// KeyDevLayerUploadAsync lets imaged hand a `gregale dev` deployment
	// off before its app layer reaches the shared store, uploading it in the
	// background (ADR-20261204195146).
	KeyDevLayerUploadAsync = "dev_layer_upload_async_enabled"
	// KeySnapshotRefresh is schedd's snapshot refresh after a release:
	// off, shadow or on (ADR-20261106214916). KeySnapshotRefreshWindowHours
	// is how recently an app must have parked on a node to be refreshed
	// there. Defaults and bounds are in pkg/api/limits.go.
	KeySnapshotRefresh            = "snapshot_refresh"
	KeySnapshotRefreshWindowHours = "snapshot_refresh_window_hours"
	// KeySnapshotCleanRecapture is schedd's clean init snapshot recapture:
	// on or off (ADR-20261115113000). The default is in pkg/api/limits.go.
	KeySnapshotCleanRecapture = "snapshot_clean_recapture"
	// The idle ladder's schedd switches (ADR-20261107122928 amendment 6).
	// KeyIdleLadderIdleOut and KeyCronPrewake override schedd's
	// idle_ladder_idle_out and cron_prewake (FAAS_IDLE_LADDER_IDLE_OUT,
	// FAAS_CRON_PREWAKE), which stay the values a schedd starts with.
	// KeyQuietPauseAfterMillis is the quiet pause delay schedd asks vmmd for
	// on functions and between_requests apps; the bounds and default are in
	// pkg/api/limits.go.
	KeyIdleLadderIdleOut     = "idle_ladder_idle_out_enabled"
	KeyCronPrewake           = "cron_prewake_enabled"
	KeyQuietPauseAfterMillis = "quiet_pause_after_ms"
	// KeyIdleInboundFlowsOnly overrides schedd's idle_inbound_flows_only
	// (FAAS_IDLE_INBOUND_FLOWS_ONLY): G7 counts only the open flows a peer
	// opened toward an instance (ADR-20261107122928 amendment 10).
	KeyIdleInboundFlowsOnly = "idle_inbound_flows_only_enabled"
	// KeyBuilderElasticSlots (off or on) and KeyBuilderSlots (each node's
	// reserved and total builder slots) are elastic builder slots
	// (ADR-20261118154632). builderd and vmmd read them; the default and
	// bounds are in pkg/api/limits.go and the value's shape in
	// pkg/builderslots.
	KeyBuilderElasticSlots = "builder_elastic_slots"
	KeyBuilderSlots        = "builder_slots"
	// KeySandboxNodeMinFreeDiskGB is the free disk, in GB, below which vmmd
	// refuses a new ephemeral sandbox session for capacity; 0 turns it off.
	// The default and bounds are api.SandboxNodeMinFreeDiskGB*.
	KeySandboxNodeMinFreeDiskGB = "sandbox_node_min_free_disk_gb"
	// KeySandboxVolumeNodeBudgetGB is the volume disk, in GB, a compute node
	// promises to live sandbox sessions (ADR-20261230101742); 0 lifts it.
	// The default and bounds are api.SandboxVolumeNodeBudgetGB*.
	KeySandboxVolumeNodeBudgetGB = "sandbox_volume_node_budget_gb"
	// KeyObjectInventoryQuiet is object_inventory_quiet: off, shadow or on
	// (ADR-20261110151628 §2). apid validates and applies it; Postgres reads
	// the applied value (object_inventory_quiet_mode()), so every daemon that
	// admits object storage requests sees the same mode without a watcher.
	KeyObjectInventoryQuiet = api.ObjectInventoryQuietConfigKey
)

// ApplyFunc installs one durable value into a daemon's local runtime state.
// It must be idempotent: a reconnect or a second notification may replay the
// same version.
type ApplyFunc func(ctx context.Context, key string, value json.RawMessage, version int64) error

// Store is what a Watcher reads and records. It is not state.Store, so an
// edge daemon's watcher does not bring the whole store type into its binary
// (docs/adr/20261021092138-edge-store-blast-radius.md).
type Store interface {
	ListRuntimeConfigs(ctx context.Context, scope state.RuntimeConfigScope, scopeID string) ([]state.RuntimeConfig, error)
	RecordRuntimeConfigApplyReceipt(ctx context.Context, receipt state.RuntimeConfigApplyReceipt) error
}

// Watcher consumes global runtime configuration rows for one daemon. Keys not
// listed in Keys are ignored, which lets each daemon subscribe to the same
// channel without accidentally applying settings it does not understand.
type Watcher struct {
	Store Store
	Pool  *pgxpool.Pool
	Keys  map[string]struct{}
	Apply ApplyFunc
	Log   *slog.Logger

	// Interval is the repair cadence. Zero uses five seconds, matching the
	// apid control-plane subscriber.
	Interval time.Duration

	// Daemon and Instance identify this consumer in apply receipts
	// (ADR-1700). An empty Daemon disables receipts. New fills Instance
	// from FAAS_NODE_NAME, falling back to the hostname.
	Daemon   string
	Instance string

	mu       sync.Mutex
	versions map[string]int64
	// fingerprint is the global rows' fingerprint as of the last repair
	// that applied every row it read; "" until one has.
	fingerprint string
	// failed is the last version whose apply failure was reported, and
	// failedErr its error text, so a value that keeps failing the same way
	// is recorded once rather than every repair; a new error for the same
	// version (a WAF emergency gateway that fell back on a retry,
	// ADR-20261202210153) is recorded again.
	failed    map[string]int64
	failedErr map[string]string
}

// New builds a watcher for the supplied keys. A nil logger is replaced with
// slog.Default; a nil store/pool is accepted so test and degraded daemon
// wiring can leave the watcher disabled without a panic.
func New(store Store, pool *pgxpool.Pool, keys []string, apply ApplyFunc, log *slog.Logger) *Watcher {
	if log == nil {
		log = slog.Default()
	}
	keySet := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if key != "" {
			keySet[key] = struct{}{}
		}
	}
	return &Watcher{
		Store:    store,
		Pool:     pool,
		Keys:     keySet,
		Apply:    apply,
		Log:      log,
		Interval: 5 * time.Second,
		Instance: DefaultInstance(),
		versions: make(map[string]int64),
		failed:   make(map[string]int64),
	}
}

// DefaultInstance names this host in apply receipts: FAAS_NODE_NAME, else the
// hostname.
func DefaultInstance() string {
	if name := strings.TrimSpace(os.Getenv("FAAS_NODE_NAME")); name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return "unknown"
}

// WithPlatformFlags extends a daemon's watched keys and apply function so the
// same watcher keeps a platform-flag set current (ADR-1700). Platform-flag
// rows go to set; every other key goes to apply, which may be nil when the
// daemon consumes only platform flags.
func WithPlatformFlags(keys []string, apply ApplyFunc, set *platformflags.Set) ([]string, ApplyFunc) {
	keys = append(append([]string(nil), keys...), platformflags.ConfigKeys()...)
	return keys, func(ctx context.Context, key string, value json.RawMessage, version int64) error {
		if platformflags.IsConfigKey(key) {
			return set.Apply(key, value, version)
		}
		if apply == nil {
			return nil
		}
		return apply(ctx, key, value, version)
	}
}

// Run keeps the daemon's local snapshot converged until ctx is cancelled.
// Initial LISTEN failures are retried with bounded backoff so a transient
// database restart does not leave an edge daemon permanently stale.
func (w *Watcher) Run(ctx context.Context) error {
	if w == nil || w.Store == nil || w.Pool == nil || w.Apply == nil || len(w.Keys) == 0 {
		return nil
	}
	if w.Log == nil {
		w.Log = slog.Default()
	}
	interval := w.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}

	backoff := 250 * time.Millisecond
	for {
		notifications, err := db.SubscribeWithReconnect(ctx, w.Pool, []string{db.NotifyRuntimeConfigChanged}, w.Log)
		if err == nil {
			if reconcileErr := w.Reconcile(ctx); reconcileErr != nil {
				w.Log.Warn("runtime_config initial reconcile failed", "err", reconcileErr)
			}
			return w.runSubscription(ctx, notifications, interval)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.Log.Warn("runtime_config subscriber setup failed; retrying", "err", err, "backoff", backoff)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 5*time.Second {
			backoff = 5 * time.Second
		}
	}
}

func (w *Watcher) runSubscription(ctx context.Context, notifications <-chan db.Notification, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := w.Repair(ctx); err != nil {
				w.Log.Warn("runtime_config reconcile failed", "err", err)
			}
		case _, ok := <-notifications:
			if !ok {
				return nil
			}
			if err := w.Reconcile(ctx); err != nil {
				w.Log.Warn("runtime_config reconcile failed", "err", err)
			}
		}
	}
}

// Repair is the periodic reconcile. A store that fingerprints its rows lets
// it skip the full read while nothing changed since a reconcile that applied
// everything it read; a notification, a failed apply or a fingerprint error
// always reads the rows. The fingerprint is taken before the rows are listed,
// so a write between the two only costs one more read.
func (w *Watcher) Repair(ctx context.Context) error {
	if w == nil || w.Store == nil || w.Apply == nil || len(w.Keys) == 0 {
		return nil
	}
	fingerprinter, ok := w.Store.(state.RuntimeConfigFingerprinter)
	if !ok {
		return w.Reconcile(ctx)
	}
	fingerprint, err := fingerprinter.RuntimeConfigFingerprint(ctx, state.RuntimeConfigScopeGlobal)
	if err != nil {
		return w.Reconcile(ctx)
	}
	w.mu.Lock()
	unchanged := fingerprint == w.fingerprint && len(w.failed) == 0
	w.mu.Unlock()
	if unchanged {
		return nil
	}
	if err := w.Reconcile(ctx); err != nil {
		return err
	}
	w.mu.Lock()
	if len(w.failed) == 0 {
		w.fingerprint = fingerprint
	}
	w.mu.Unlock()
	return nil
}

// Reconcile applies every acknowledged row for this daemon. Rows with a
// pending/failed/blocked status are intentionally ignored; desired state is
// not effective state.
func (w *Watcher) Reconcile(ctx context.Context) error {
	if w == nil || w.Store == nil || w.Apply == nil || len(w.Keys) == 0 {
		return nil
	}
	rows, err := w.Store.ListRuntimeConfigs(ctx, state.RuntimeConfigScopeGlobal, "")
	if err != nil {
		return fmt.Errorf("list runtime config: %w", err)
	}
	var firstErr error
	for _, row := range rows {
		if _, ok := w.Keys[row.Key]; !ok || row.Status != state.RuntimeConfigApplied {
			continue
		}
		w.mu.Lock()
		lastVersion := w.versions[row.Key]
		w.mu.Unlock()
		if row.Version <= lastVersion {
			continue
		}
		if err := w.Apply(ctx, row.Key, append(json.RawMessage(nil), row.EffectiveValue...), row.Version); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("apply %s v%d: %w", row.Key, row.Version, err)
			}
			w.mu.Lock()
			if w.failed == nil {
				w.failed = make(map[string]int64)
			}
			if w.failedErr == nil {
				w.failedErr = make(map[string]string)
			}
			report := w.failed[row.Key] != row.Version || w.failedErr[row.Key] != err.Error()
			w.failed[row.Key] = row.Version
			w.failedErr[row.Key] = err.Error()
			w.mu.Unlock()
			if report {
				w.recordReceipt(ctx, row, state.RuntimeConfigReceiptFailed, err.Error())
			}
			continue
		}
		w.mu.Lock()
		if row.Version > w.versions[row.Key] {
			w.versions[row.Key] = row.Version
		}
		delete(w.failed, row.Key)
		delete(w.failedErr, row.Key)
		w.mu.Unlock()
		w.recordReceipt(ctx, row, state.RuntimeConfigReceiptApplied, "")
	}
	return firstErr
}

// recordReceipt reports an apply outcome. A failed write only logs: the
// receipt is evidence for the operator, never a condition for serving.
func (w *Watcher) recordReceipt(ctx context.Context, row state.RuntimeConfig, status state.RuntimeConfigApplyReceiptStatus, errText string) {
	if w.Daemon == "" || w.Store == nil {
		return
	}
	instance := w.Instance
	if instance == "" {
		instance = DefaultInstance()
	}
	err := w.Store.RecordRuntimeConfigApplyReceipt(ctx, state.RuntimeConfigApplyReceipt{
		Key: row.Key, Scope: row.Scope, ScopeID: row.ScopeID, Daemon: w.Daemon, Instance: instance,
		Version: row.Version, Status: status, Error: errText,
	})
	if err != nil && w.Log != nil {
		w.Log.Warn("runtime_config receipt write failed", "key", row.Key, "version", row.Version, "err", err)
	}
}

// Bool decodes the JSON boolean shape used by feature flags. It is kept here
// so every daemon rejects malformed durable values consistently.
func Bool(value json.RawMessage) (bool, error) {
	var enabled bool
	if err := json.Unmarshal(value, &enabled); err != nil {
		return false, err
	}
	return enabled, nil
}

// Int decodes the JSON integer shape of an integer setting.
func Int(value json.RawMessage) (int, error) {
	var v int
	if err := json.Unmarshal(value, &v); err != nil {
		return 0, err
	}
	return v, nil
}

// String decodes the JSON string shape of a string setting.
func String(value json.RawMessage) (string, error) {
	var v string
	if err := json.Unmarshal(value, &v); err != nil {
		return "", err
	}
	return v, nil
}

// IsContextDone identifies normal shutdown so callers can avoid logging a
// cancellation as a failed subscriber.
func IsContextDone(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
