package outcomechecks

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics counts the tries of outcome checks. Its methods are safe on nil.
type Metrics struct {
	tries   *prometheus.CounterVec
	seconds prometheus.Histogram
}

// NewMetrics registers the outcome check metrics on registry.
func NewMetrics(registry prometheus.Registerer) *Metrics {
	m := &Metrics{
		tries: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_outcome_check_tries_total",
			Help: "Tries of agent outcome checks by result: passed, not_met, refused, busy or unavailable (ADR-20261225110748)."}, []string{"result"}),
		seconds: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "agent_outcome_check_try_seconds",
			Help:    "Seconds one try of an agent outcome check took, waking its database included (ADR-20261225110748).",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30}}),
	}
	registry.MustRegister(m.tries, m.seconds)
	for _, result := range []string{resultPassed, resultNotMet, resultRefused, resultBusy, resultUnavailable} {
		m.tries.WithLabelValues(result)
	}
	return m
}

func (m *Metrics) tried(result string, took time.Duration) {
	if m == nil {
		return
	}
	m.tries.WithLabelValues(result).Inc()
	m.seconds.Observe(took.Seconds())
}
