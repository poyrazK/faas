package dataapievents

import (
	"errors"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics counts data-change webhook deliveries a publication skipped. It has
// no account, app or webhook labels.
type Metrics struct {
	registry *prometheus.Registry
	dropped  *prometheus.CounterVec
}

// NewMetrics registers the counters on registry; nil gives nil.
func NewMetrics(registry *prometheus.Registry, prefix string) *Metrics {
	if registry == nil {
		return nil
	}
	dropped := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: prefix + "_data_api_change_webhook_deliveries_dropped_total",
		Help: "Data API change webhook deliveries not queued because the account's webhook outbox was full; the change still published.",
	}, []string{"reason"})
	if err := registry.Register(dropped); err != nil {
		var existing prometheus.AlreadyRegisteredError
		if !errors.As(err, &existing) {
			panic(err)
		}
		dropped = existing.ExistingCollector.(*prometheus.CounterVec)
	}
	return &Metrics{registry: registry, dropped: dropped}
}

// Registry is the registry the counters live on.
func (m *Metrics) Registry() *prometheus.Registry {
	if m == nil {
		return nil
	}
	return m.registry
}

func (m *Metrics) droppedDelivery(reason string) {
	if m != nil {
		m.dropped.WithLabelValues(reason).Inc()
	}
}
