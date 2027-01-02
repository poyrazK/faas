package apidserver

import (
	"errors"

	"github.com/prometheus/client_golang/prometheus"
)

// analyticsBrowserMetrics counts events sent with browser ingest keys, by
// whether the visitor says it is automated (ADR 20261205221000 §2).
type analyticsBrowserMetrics struct {
	registry prometheus.Registerer
	events   *prometheus.CounterVec
}

func newAnalyticsBrowserMetrics(reg prometheus.Registerer) *analyticsBrowserMetrics {
	m := &analyticsBrowserMetrics{registry: reg, events: prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "faas_analytics_browser_events_total",
		Help: "Product analytics events received with a browser key. visitor=bot events are dropped.",
	}, []string{"visitor"})}
	if err := reg.Register(m.events); err != nil {
		var already prometheus.AlreadyRegisteredError
		if !errors.As(err, &already) {
			panic(err)
		}
		m.events = already.ExistingCollector.(*prometheus.CounterVec)
	}
	return m
}

func (m *analyticsBrowserMetrics) received(events int, bot bool) {
	if m == nil {
		return
	}
	visitor := "other"
	if bot {
		visitor = "bot"
	}
	m.events.WithLabelValues(visitor).Add(float64(events))
}
