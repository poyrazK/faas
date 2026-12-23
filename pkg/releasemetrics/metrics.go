// Package releasemetrics instruments the release guards: deploy freezes
// (ADR-20261019071733), release approvals (ADR-20261020085706), scheduled
// releases (ADR-20261021152201), database switches (ADR-20261023181931) and
// the post-release watch (ADR-1445). Workers report each pass and each
// failed one; guards report their decisions. One family per kind keeps the
// alert rules and dashboards uniform across guards and daemons.
package releasemetrics

import (
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
)

// Workers that report passes.
const (
	WorkerScheduledReleases = "scheduled_releases"
	WorkerDatabaseSwitches  = "database_switches"
	WorkerPostReleaseWatch  = "post_release_watch"
	WorkerApprovalNotices   = "approval_notices"
)

// Guards and their decision outcomes.
const (
	GuardFreeze                  = "freeze"
	GuardApproval                = "approval"
	GuardSchedule                = "schedule"
	GuardScheduledCacheCandidate = "scheduled_cache_candidate"
	GuardDatabaseSwitch          = "database_switch"
	GuardPostRelease             = "post_release"
	GuardApprovalNotice          = "approval_notice"
)

var outcomes = map[string][]string{
	// A freeze refused a release, or an audited override released anyway.
	GuardFreeze: {"refused", "overridden"},
	// A release waited for people, was approved, rejected or timed out, or
	// was refused because it had no canary to wait in.
	GuardApproval: {"held", "approved", "rejected", "expired", "canary_required"},
	// A due schedule started, was blocked (or expired before it could
	// start), or ended without starting. A start that will be retried
	// counts as a worker error.
	GuardSchedule:                {"started", "blocked", "ended"},
	GuardScheduledCacheCandidate: {"already_running", "started", "failed"},
	// A database switch completed, was cancelled, began aborting or failed.
	GuardDatabaseSwitch: {"completed", "cancelled", "aborting", "failed", "health_failed", "recheck_passed", "recheck_failed"},
	// The post-release watch rolled a regressed release back, or kept it
	// serving because the rollback would cross release commands (ADR-1448).
	GuardPostRelease: {"rolled_back", "kept"},
	// An approval notice was delivered, will be retried, or was given up.
	GuardApprovalNotice: {"sent", "retried", "dropped"},
}

var workers = []string{WorkerScheduledReleases, WorkerDatabaseSwitches, WorkerPostReleaseWatch, WorkerApprovalNotices}

// Metrics counts what the release guards did. Its methods are nil-receiver
// safe, so code built without a registry records nothing.
type Metrics struct {
	registry                   *prometheus.Registry
	lastPass                   *prometheus.GaugeVec
	errors                     *prometheus.CounterVec
	decisions                  *prometheus.CounterVec
	cacheCutover               *prometheus.HistogramVec
	canaryCacheCutover         *prometheus.HistogramVec
	canaryCachePostCheckWait   *prometheus.HistogramVec
	canaryCacheRecoveryChoices *prometheus.CounterVec
	canaryCacheHoldRecovery    *prometheus.HistogramVec
	canaryCacheFinalSteps      *prometheus.GaugeVec
	rollbackCacheOutcomes      *prometheus.GaugeVec
}

// New registers the release guard metrics on registry. Registering twice on
// one registry returns metrics sharing the first collectors.
func New(registry *prometheus.Registry) *Metrics {
	m := &Metrics{registry: registry}
	m.lastPass = register(registry, prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "faas_release_worker_last_pass_timestamp_seconds",
		Help: "Unix time a release guard worker last finished a pass that could read its queue, by worker.",
	}, []string{"worker"}))
	m.errors = register(registry, prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "faas_release_worker_errors_total",
		Help: "Release guard worker passes or items that failed and will be retried, by worker.",
	}, []string{"worker"}))
	m.decisions = register(registry, prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "faas_release_guard_decisions_total",
		Help: "Release guard decisions by guard and outcome (see pkg/releasemetrics for each guard's outcomes).",
	}, []string{"guard", "outcome"}))
	m.cacheCutover = register(registry, prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "faas_scheduled_cache_cutover_delay_seconds",
		Help:    "Time between the scheduled release and the committed cutover, by cache preparation outcome.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 900, 3600},
	}, []string{"cache_outcome"}))
	m.canaryCacheCutover = register(registry, prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "faas_canary_cache_cutover_wait_seconds",
		Help:    "Time from requesting final-step cache preparation to moving the canary to full traffic.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 900, 3600},
	}, []string{"cache_outcome"}))
	m.canaryCachePostCheckWait = register(registry, prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "faas_canary_cache_post_check_wait_seconds",
		Help:    "Time from the first accepted final rollout checks to 100% traffic for canaries with cache preparation enabled.",
		Buckets: []float64{0.1, 0.5, 1, 2, 5, 15, 30, 60, 120, 300, 900, 3600},
	}, []string{"cache_outcome"}))
	m.canaryCacheRecoveryChoices = register(registry, prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "faas_canary_cache_recovery_choices_total",
		Help: "Operator choices recorded for final-step canary cache holds.",
	}, []string{"action"}))
	m.canaryCacheHoldRecovery = register(registry, prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "faas_canary_cache_hold_to_cutover_seconds",
		Help:    "Time from the first final-step cache hold to a successful canary cutover.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 900, 3600},
	}, []string{"recovery"}))

	m.canaryCacheFinalSteps = register(registry, prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "faas_canary_cache_final_step_releases",
		Help: "Releases that passed final rollout checks with cache preparation enabled in the last seven days, by whether they hit a cache hold. This is the same fleet count on each APID replica.",
	}, []string{"outcome"}))
	m.rollbackCacheOutcomes = register(registry, prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "faas_rollback_cache_outcomes",
		Help: "Latest terminal cache outcome for each production rollback in the last two days. This is the same fleet count on each APID replica.",
	}, []string{"outcome"}))
	for _, worker := range workers {
		m.errors.WithLabelValues(worker)
	}
	for guard, list := range outcomes {
		for _, outcome := range list {
			m.decisions.WithLabelValues(guard, outcome)
		}
	}
	return m
}

// Registry reports the registry the metrics live in.
func (m *Metrics) Registry() *prometheus.Registry {
	if m == nil {
		return nil
	}
	return m.registry
}

// Pass records a worker pass that could read its queue at at.
func (m *Metrics) Pass(worker string, at time.Time) {
	if m == nil || !known(workers, worker) {
		return
	}
	m.lastPass.WithLabelValues(worker).Set(float64(at.Unix()))
}

// Error records a failed worker pass or item.
func (m *Metrics) Error(worker string) {
	if m == nil || !known(workers, worker) {
		return
	}
	m.errors.WithLabelValues(worker).Inc()
}

// Decision records one guard decision; unknown pairs are ignored so a label
// set never grows past the documented outcomes.
func (m *Metrics) Decision(guard, outcome string) {
	if m == nil || !known(outcomes[guard], outcome) {
		return
	}
	m.decisions.WithLabelValues(guard, outcome).Inc()
}

func (m *Metrics) ScheduledCacheCutover(delay time.Duration, prestaged, prepared bool) {
	if m == nil {
		return
	}
	outcome := "regular_refresh"
	if prestaged {
		outcome = "prestaged"
	} else if prepared {
		outcome = "prepared_at_cutover"
	}
	m.cacheCutover.WithLabelValues(outcome).Observe(max(delay.Seconds(), 0))
}

func (m *Metrics) CanaryCacheCutover(wait time.Duration, prepared bool) {
	if m == nil {
		return
	}
	outcome := "regular_refresh"
	if prepared {
		outcome = "prepared"
	}
	m.canaryCacheCutover.WithLabelValues(outcome).Observe(max(wait.Seconds(), 0))
}

func (m *Metrics) CanaryCachePostCheckWait(wait time.Duration, prepared, prestaged bool) {
	if m == nil {
		return
	}
	outcome := "regular_refresh"
	if prestaged && prepared {
		outcome = "prestaged"
	} else if prepared {
		outcome = "prepared"
	}
	m.canaryCachePostCheckWait.WithLabelValues(outcome).Observe(max(wait.Seconds(), 0))
}

func (m *Metrics) CanaryCacheRecoveryChoice(action string) {
	if m != nil && (action == api.CanaryCacheRecoveryRetry || action == api.CanaryCacheRecoveryRefresh) {
		m.canaryCacheRecoveryChoices.WithLabelValues(action).Inc()
	}
}

func (m *Metrics) CanaryCacheHoldRecovery(wait time.Duration, action string) {
	if m != nil && (action == api.CanaryCacheRecoveryRetry || action == api.CanaryCacheRecoveryRefresh) {
		m.canaryCacheHoldRecovery.WithLabelValues(action).Observe(max(wait.Seconds(), 0))
	}
}

func (m *Metrics) CanaryCacheFinalSteps(total, held int64) {
	if m == nil {
		return
	}
	m.canaryCacheFinalSteps.WithLabelValues("held").Set(float64(held))
	m.canaryCacheFinalSteps.WithLabelValues("no_hold").Set(float64(total - held))
}

func (m *Metrics) RollbackCacheOutcomes(restored, refreshed, failed int64) {
	if m == nil {
		return
	}
	m.rollbackCacheOutcomes.WithLabelValues("restored").Set(float64(restored))
	m.rollbackCacheOutcomes.WithLabelValues("refreshed").Set(float64(refreshed))
	m.rollbackCacheOutcomes.WithLabelValues("failed").Set(float64(failed))
}

func known(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func register[T prometheus.Collector](registry *prometheus.Registry, c T) T {
	err := registry.Register(c)
	if err == nil {
		return c
	}
	var already prometheus.AlreadyRegisteredError
	if errors.As(err, &already) {
		if existing, ok := already.ExistingCollector.(T); ok {
			return existing
		}
	}
	panic(err)
}
