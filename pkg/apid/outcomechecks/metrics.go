package outcomechecks

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
)

// Metrics counts the tries of outcome checks. Its methods are safe on nil.
type Metrics struct {
	tries   *prometheus.CounterVec
	seconds *prometheus.HistogramVec
}

// NewMetrics registers the outcome check metrics on registry.
func NewMetrics(registry prometheus.Registerer) *Metrics {
	m := &Metrics{
		tries: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_outcome_check_tries_total",
			Help: "Tries of agent outcome checks by kind (sql, object, http) and result: passed, not_met, refused, busy or unavailable (ADR-20261225110748)."}, []string{"kind", "result"}),
		seconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "agent_outcome_check_try_seconds",
			Help:    "Seconds one try of an agent outcome check took, waking its database or app included (ADR-20261225110748).",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30}}, []string{"kind"}),
	}
	registry.MustRegister(m.tries, m.seconds)
	for _, kind := range []string{api.AgentOutcomeCheckSQL, api.AgentOutcomeCheckObject, api.AgentOutcomeCheckHTTP} {
		for _, result := range []string{resultPassed, resultNotMet, resultRefused, resultBusy, resultUnavailable} {
			m.tries.WithLabelValues(kind, result)
		}
	}
	return m
}

func (m *Metrics) tried(kind, result string, took time.Duration) {
	if m == nil {
		return
	}
	m.tries.WithLabelValues(kind, result).Inc()
	m.seconds.WithLabelValues(kind).Observe(took.Seconds())
}
