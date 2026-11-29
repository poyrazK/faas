package s3gateway

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type gatewayAdmissionMetrics struct {
	rejections *prometheus.CounterVec
	slotWait   *prometheus.HistogramVec
}

func newGatewayAdmissionMetrics(reg prometheus.Registerer) *gatewayAdmissionMetrics {
	if reg == nil {
		return nil
	}
	m := &gatewayAdmissionMetrics{
		rejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "s3_gateway_slow_down_total",
			Help: "Gateway-issued SlowDown responses by admission reason.",
		}, []string{"reason"}),
		slotWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "s3_gateway_upload_slot_wait_seconds",
			Help:    "Time spent waiting for a staged transfer slot, by outcome.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 15, 20},
		}, []string{"outcome"}),
	}
	for _, reason := range []string{"request_rate", "bucket_transition", "bucket_busy", "spool_capacity", "upload_slots"} {
		m.rejections.WithLabelValues(reason)
	}
	for _, outcome := range []string{"acquired", "timed_out", "canceled"} {
		m.slotWait.WithLabelValues(outcome)
	}
	reg.MustRegister(m.rejections, m.slotWait)
	return m
}

func (m *gatewayAdmissionMetrics) slowDown(reason string) {
	if m != nil {
		m.rejections.WithLabelValues(reason).Inc()
	}
}

func (m *gatewayAdmissionMetrics) observeSlotWait(started time.Time, outcome string) {
	if m != nil {
		m.slotWait.WithLabelValues(outcome).Observe(time.Since(started).Seconds())
	}
}
