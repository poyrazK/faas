package wire

import (
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type eventDeliveryMetrics struct {
	deferrals                    *prometheus.CounterVec
	waiting                      prometheus.Gauge
	oldest                       prometheus.Gauge
	outcomes                     *prometheus.CounterVec
	handlerRetryCapacityAttempts *prometheus.CounterVec
	handlerRetryCapacityOutcomes *prometheus.CounterVec
	handlerRetryWakeToClaim      *prometheus.HistogramVec

	handlerRetryScheduledWithPendingSlotRelease prometheus.Counter
}

var handlerRetryCapacityOutcomes = []string{"queued", "capacity_blocked", "retry_backoff", "lock_contended", "already_linked", "skipped"}

// EventRoutingOutcome labels schedd_event_routing_outcomes_total. A routing
// pass that fails every claim still completes, so the sweep counter alone
// cannot tell routing that runs from routing that delivers.
const (
	EventRoutingRouted     = "routed"      // recipient delivered, admitted or matched nothing
	EventRoutingWaiting    = "waiting"     // recipient waits for delivery capacity
	EventRoutingRetry      = "retry"       // recipient failed and will be routed again
	EventRoutingFailed     = "failed"      // recipient failed for good
	EventRoutingClaimError = "claim_error" // the pass could not claim routing work
)

func newEventDeliveryMetrics(prefix string) *eventDeliveryMetrics {
	m := &eventDeliveryMetrics{
		deferrals: prometheus.NewCounterVec(prometheus.CounterOpts{Name: prefix + "_event_delivery_capacity_deferrals_total", Help: "Committed routing deferrals due to live delivery capacity."}, []string{"scope"}),
		waiting:   prometheus.NewGauge(prometheus.GaugeOpts{Name: prefix + "_event_delivery_capacity_waiting", Help: "Captured event recipients currently waiting for delivery capacity."}),
		oldest:    prometheus.NewGauge(prometheus.GaugeOpts{Name: prefix + "_event_routing_oldest_pending_seconds", Help: "Age since acceptance of the oldest unsettled captured event recipient; zero when empty."}),
		outcomes:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: prefix + "_event_routing_outcomes_total", Help: "Event routing results: each recipient routed, waiting for capacity, retried or failed, and each claim the pass could not make."}, []string{"outcome"}),
		handlerRetryCapacityAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: prefix + "_event_handler_retry_capacity_attempts_total",
			Help: "Committed release event handler retry attempts that started in a delivery capacity wait.",
		}, []string{"trigger"}),
		handlerRetryCapacityOutcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: prefix + "_event_handler_retry_capacity_outcomes_total",
			Help: "Outcomes of committed release event handler retry attempts that started in a delivery capacity wait.",
		}, []string{"trigger", "outcome"}),
		handlerRetryWakeToClaim: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    prefix + "_event_handler_retry_wake_to_claim_seconds",
			Help:    "Time from a recorded capacity wake to the claim of a committed release event handler retry attempt.",
			Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300},
		}, []string{"trigger"}),
		handlerRetryScheduledWithPendingSlotRelease: prometheus.NewCounter(prometheus.CounterOpts{
			Name: prefix + "_event_handler_retry_scheduled_with_pending_slot_release_total",
			Help: "Committed scheduled capacity retry attempts that found a matching unexpired slot release at claim time.",
		}),
	}
	for _, scope := range []string{"consumer", "app", "account"} {
		m.deferrals.WithLabelValues(scope).Add(0)
	}
	for _, outcome := range []string{EventRoutingRouted, EventRoutingWaiting, EventRoutingRetry, EventRoutingFailed, EventRoutingClaimError} {
		m.outcomes.WithLabelValues(outcome).Add(0)
	}
	for _, trigger := range []string{"slot_release", "consumer_limit_increase", "account_plan_upgrade", "scheduled_check"} {
		m.handlerRetryCapacityAttempts.WithLabelValues(trigger)
		for _, outcome := range handlerRetryCapacityOutcomes {
			m.handlerRetryCapacityOutcomes.WithLabelValues(trigger, outcome)
		}
		if trigger != "scheduled_check" {
			m.handlerRetryWakeToClaim.WithLabelValues(trigger)
		}
	}
	return m
}

// ObserveEventHandlerRetryCapacityAttempt records a committed capacity recheck.
// Only event-triggered attempts have a wake timestamp.
func (m *OpsMetrics) ObserveEventHandlerRetryCapacityAttempt(trigger, outcome string, wakeToClaim time.Duration, pendingSlotRelease bool) {
	if m == nil || m.eventDelivery == nil {
		return
	}
	switch trigger {
	case "slot_release", "consumer_limit_increase", "account_plan_upgrade":
		m.eventDelivery.handlerRetryWakeToClaim.WithLabelValues(trigger).Observe(max(0, wakeToClaim.Seconds()))
	case "scheduled_check":
		if pendingSlotRelease {
			m.eventDelivery.handlerRetryScheduledWithPendingSlotRelease.Inc()
		}
	default:
		return
	}
	m.eventDelivery.handlerRetryCapacityAttempts.WithLabelValues(trigger).Inc()
	if slices.Contains(handlerRetryCapacityOutcomes, outcome) {
		m.eventDelivery.handlerRetryCapacityOutcomes.WithLabelValues(trigger, outcome).Inc()
	}
}

// ObserveEventRoutingOutcome counts one routing result; unknown outcomes are
// dropped so the label set stays closed.
func (m *OpsMetrics) ObserveEventRoutingOutcome(outcome string) {
	if m == nil || m.eventDelivery == nil {
		return
	}
	switch outcome {
	case EventRoutingRouted, EventRoutingWaiting, EventRoutingRetry, EventRoutingFailed, EventRoutingClaimError:
		m.eventDelivery.outcomes.WithLabelValues(outcome).Inc()
	}
}
func (m *OpsMetrics) ObserveEventDeliveryCapacityDeferral(scope string) {
	if m == nil || m.eventDelivery == nil {
		return
	}
	switch scope {
	case "consumer", "app", "account":
		m.eventDelivery.deferrals.WithLabelValues(scope).Inc()
	}
}
func (m *OpsMetrics) SetEventRoutingHealth(waiting int64, oldest float64) {
	if m == nil || m.eventDelivery == nil {
		return
	}
	m.eventDelivery.waiting.Set(float64(max(0, waiting)))
	m.eventDelivery.oldest.Set(max(0, oldest))
}
