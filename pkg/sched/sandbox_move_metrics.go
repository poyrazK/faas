package sched

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// SandboxMoveMetrics counts live moves (ADR-20270101150000).
type SandboxMoveMetrics struct {
	moves    *prometheus.CounterVec
	sent     *prometheus.CounterVec
	handOver prometheus.Histogram
}

// NewSandboxMoveMetrics registers the metrics on reg.
func NewSandboxMoveMetrics(reg prometheus.Registerer) *SandboxMoveMetrics {
	m := &SandboxMoveMetrics{
		moves: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "schedd_sandbox_moves_total",
			Help: "Sandbox sessions leaving a draining node by outcome: moved live, or evacuated through the shared store because no node had room (no_target), a node refused (refused) or the hand-over failed (failed)."}, []string{"outcome"}),
		sent: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "schedd_sandbox_move_sent_bytes_total",
			Help: "Bytes live moves sent between nodes, while the session ran (round) and while it was paused (hand_over)."}, []string{"phase"}),
		handOver: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "schedd_sandbox_move_hand_over_seconds",
			Help:    "Time from a moving session's pause to the next node holding its capture.",
			Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 4, 8, 15, 30, 60}}),
	}
	for _, outcome := range []string{SandboxMoveDone, SandboxMoveNoTarget, SandboxMoveRefused, SandboxMoveFailed} {
		m.moves.WithLabelValues(outcome)
	}
	for _, phase := range []string{"round", "hand_over"} {
		m.sent.WithLabelValues(phase)
	}
	reg.MustRegister(m.moves, m.sent, m.handOver)
	return m
}

// ended counts one move; a nil receiver counts nothing.
func (m *SandboxMoveMetrics) ended(outcome string) {
	if m != nil {
		m.moves.WithLabelValues(outcome).Inc()
	}
}

func (m *SandboxMoveMetrics) round(sent int64) {
	if m != nil {
		m.sent.WithLabelValues("round").Add(float64(sent))
	}
}

func (m *SandboxMoveMetrics) handedOver(sent int64, took time.Duration) {
	if m != nil {
		m.sent.WithLabelValues("hand_over").Add(float64(sent))
		m.handOver.Observe(took.Seconds())
	}
}
