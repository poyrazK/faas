package registrycache

import "github.com/prometheus/client_golang/prometheus"

// Metrics are the cache's series (ADR-20261207161113 §6). A nil *Metrics
// records nothing.
type Metrics struct {
	requests  *prometheus.CounterVec
	bytes     prometheus.Gauge
	evictions prometheus.Counter
}

// NewMetrics registers the cache's series on reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "vmmd_sandbox_registry_cache_requests_total",
			Help: "Docker Hub cache requests from sandbox sessions, by result, one per request: hit, miss, head (a blob HEAD answered from upstream), stale (served while upstreams were unreachable), not_found, passthrough (served, not kept), digest_mismatch or error.",
		}, []string{"result"}),
		bytes: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "vmmd_sandbox_registry_cache_bytes",
			Help: "Bytes the Docker Hub cache keeps on disk.",
		}),
		evictions: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "vmmd_sandbox_registry_cache_evictions_total",
			Help: "Objects the Docker Hub cache removed to stay under its cap.",
		}),
	}
	if reg != nil {
		reg.MustRegister(m.requests, m.bytes, m.evictions)
	}
	return m
}

func (m *Metrics) request(result string) {
	if m != nil {
		m.requests.WithLabelValues(result).Inc()
	}
}

func (m *Metrics) setBytes(n int64) {
	if m != nil {
		m.bytes.Set(float64(n))
	}
}

func (m *Metrics) evicted() {
	if m != nil {
		m.evictions.Inc()
	}
}
