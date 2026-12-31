package sandboxbucket

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Metrics counts the node's bucket folder requests.
type Metrics struct {
	requests  *prometheus.CounterVec
	seconds   *prometheus.HistogramVec
	bytes     prometheus.Counter
	throttled prometheus.Counter
}

// NewMetrics registers the metrics with reg, or with nothing when it is nil.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gateway_sandbox_bucket_requests_total",
			Help: "Bucket folder requests from sandboxes, by operation (object, list) and result."}, []string{"op", "result"}),
		seconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "gateway_sandbox_bucket_request_seconds",
			Help:    "Time to answer a bucket folder request in full, waiting for its turn included.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 60}}, []string{"op"}),
		bytes: prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_sandbox_bucket_bytes_total",
			Help: "Bytes of bucket objects and listings sent to sandboxes."}),
		throttled: prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_sandbox_bucket_throttled_total",
			Help: "Bucket folder requests that waited for the session's or the account's rate."}),
	}
	if reg != nil {
		reg.MustRegister(m.requests, m.seconds, m.bytes, m.throttled)
	}
	return m
}

func (m *Metrics) observe(op, result string, n int64, took time.Duration) {
	m.requests.WithLabelValues(op, result).Inc()
	m.seconds.WithLabelValues(op).Observe(took.Seconds())
	m.bytes.Add(float64(n))
}
