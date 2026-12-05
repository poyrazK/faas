package wire

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestHandlerRetryCapacityAttemptMetrics(t *testing.T) {
	m := NewOpsMetrics("apid")
	m.ObserveEventHandlerRetryCapacityAttempt("slot_release", "queued", 2*time.Second, true)
	m.ObserveEventHandlerRetryCapacityAttempt("scheduled_check", "capacity_blocked", 0, false)
	m.ObserveEventHandlerRetryCapacityAttempt("unknown", "queued", time.Second, true)
	m.ObserveEventHandlerRetryCapacityAttempt("scheduled_check", "unknown", 0, false)
	m.ObserveEventHandlerRetryCapacityAttempt("scheduled_check", "queued", 0, true)
	if got := testutil.CollectAndCount(m.eventDelivery.handlerRetryCapacityAttempts); got != 4 {
		t.Fatalf("capacity attempt trigger cardinality = %d, want 4", got)
	}
	if got := testutil.CollectAndCount(m.eventDelivery.handlerRetryWakeToClaim); got != 3 {
		t.Fatalf("wake latency trigger cardinality = %d, want 3", got)
	}
	if got := testutil.CollectAndCount(m.eventDelivery.handlerRetryCapacityOutcomes); got != 24 {
		t.Fatalf("capacity outcome cardinality = %d, want 24", got)
	}
	if got := testutil.ToFloat64(m.eventDelivery.handlerRetryCapacityOutcomes.WithLabelValues("slot_release", "queued")); got != 1 {
		t.Fatalf("queued slot-release outcomes = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.eventDelivery.handlerRetryCapacityOutcomes.WithLabelValues("scheduled_check", "capacity_blocked")); got != 1 {
		t.Fatalf("blocked scheduled outcomes = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.eventDelivery.handlerRetryScheduledWithPendingSlotRelease); got != 1 {
		t.Fatalf("scheduled attempts with a pending slot release = %v, want 1", got)
	}
	if got := testutil.CollectAndCount(NewOpsMetrics("schedd").Registry(),
		"schedd_event_handler_retry_capacity_attempts_total", "schedd_event_handler_retry_capacity_outcomes_total",
		"schedd_event_handler_retry_wake_to_claim_seconds", "schedd_event_handler_retry_scheduled_with_pending_slot_release_total"); got != 0 {
		t.Fatalf("schedd exported %d handler retry metrics, want 0", got)
	}
}

func TestEventDeliveryMetricsScopesAndRecovery(t *testing.T) {
	m := NewOpsMetrics("sched")
	m.ObserveEventDeliveryCapacityDeferral("consumer")
	m.ObserveEventDeliveryCapacityDeferral("consumer")
	m.ObserveEventDeliveryCapacityDeferral("arbitrary-account-label")
	m.SetEventRoutingHealth(3, 40)
	if got := testutil.ToFloat64(m.eventDelivery.deferrals.WithLabelValues("consumer")); got != 2 {
		t.Fatalf("deferrals=%v", got)
	}
	if got := testutil.CollectAndCount(m.eventDelivery.deferrals); got != 3 {
		t.Fatalf("scope cardinality=%d", got)
	}
	if got := testutil.ToFloat64(m.eventDelivery.waiting); got != 3 {
		t.Fatalf("waiting=%v", got)
	}
	if got := testutil.ToFloat64(m.eventDelivery.oldest); got != 40 {
		t.Fatalf("age=%v", got)
	}
	m.SetEventRoutingHealth(0, 0)
	if testutil.ToFloat64(m.eventDelivery.waiting) != 0 || testutil.ToFloat64(m.eventDelivery.oldest) != 0 {
		t.Fatal("recovery left stale gauges")
	}
	var absent *OpsMetrics
	absent.ObserveEventDeliveryCapacityDeferral("consumer")
	absent.SetEventRoutingHealth(0, 0)
}

// A routing pass that fails every claim still completes, so routing results
// are counted on their own; the label set stays closed.
func TestEventRoutingOutcomesStayClosed(t *testing.T) {
	m := NewOpsMetrics("schedd")
	m.ObserveEventRoutingOutcome(EventRoutingClaimError)
	m.ObserveEventRoutingOutcome(EventRoutingClaimError)
	m.ObserveEventRoutingOutcome(EventRoutingRouted)
	m.ObserveEventRoutingOutcome("arbitrary-outcome")
	if got := testutil.ToFloat64(m.eventDelivery.outcomes.WithLabelValues(EventRoutingClaimError)); got != 2 {
		t.Fatalf("claim errors=%v", got)
	}
	if got := testutil.CollectAndCount(m.eventDelivery.outcomes); got != 5 {
		t.Fatalf("outcome cardinality=%d, want the five closed outcomes", got)
	}
	var absent *OpsMetrics
	absent.ObserveEventRoutingOutcome(EventRoutingRouted)
}
