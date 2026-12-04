package apidserver

import (
	"errors"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var metricsDiscoveryJobs = []string{
	"gatewayd-internal",
	"vmmd",
	"imaged",
	"builderd",
	"promtail-compute",
}

var metricsDiscoveryOutcomes = []string{
	"success",
	"forbidden",
	"unavailable",
	"error",
}

// metricsDiscoveryMetrics records the health of the producer side of the
// Prometheus HTTP-SD contract. The target count is intentionally a gauge: it
// describes the last successful registry snapshot, while last_success keeps
// a failed refresh from looking healthy merely because the /metrics scrape is
// still succeeding.
type metricsDiscoveryMetrics struct {
	registry *prometheus.Registry

	requests       *prometheus.CounterVec
	registryNodes  *prometheus.GaugeVec
	targets        *prometheus.GaugeVec
	invalidTargets *prometheus.GaugeVec
	lastSuccess    *prometheus.GaugeVec
	gatewayTargets *gatewayDiscoveryTargetCollector
}

type gatewayDiscoveryTarget struct {
	nodeID  string
	address string
}

// A scrape must see the complete identity set from one HTTP-SD response.
type gatewayDiscoveryTargetCollector struct {
	desc *prometheus.Desc
	mu   sync.RWMutex
	rows []gatewayDiscoveryTarget
}

func (c *gatewayDiscoveryTargetCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

func (c *gatewayDiscoveryTargetCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.RLock()
	rows := c.rows
	c.mu.RUnlock()
	for _, row := range rows {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, 1, row.nodeID, row.address)
	}
}

func (c *gatewayDiscoveryTargetCollector) snapshot(groups []prometheusTargetGroup) {
	rows := make([]gatewayDiscoveryTarget, 0, len(groups))
	for _, group := range groups {
		rows = append(rows, gatewayDiscoveryTarget{nodeID: group.Labels["node_id"], address: group.Targets[0]})
	}
	c.mu.Lock()
	c.rows = rows
	c.mu.Unlock()
}

func newMetricsDiscoveryMetrics(registry *prometheus.Registry, prefix string) *metricsDiscoveryMetrics {
	m := &metricsDiscoveryMetrics{
		registry: registry,
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: prefix + "_metrics_discovery_requests_total",
			Help: "HTTP-SD discovery requests by job and outcome. Outcomes are success, forbidden, unavailable, and error.",
		}, []string{"job", "outcome"}),
		registryNodes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: prefix + "_metrics_discovery_registry_nodes",
			Help: "Active compute registry rows with a configured gateway endpoint in the last successful HTTP-SD snapshot.",
		}, []string{"job"}),
		targets: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: prefix + "_metrics_discovery_targets",
			Help: "Prometheus scrape targets returned by the last successful HTTP-SD snapshot.",
		}, []string{"job"}),
		invalidTargets: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: prefix + "_metrics_discovery_invalid_targets",
			Help: "Active compute registry rows omitted from the last successful HTTP-SD snapshot because their target or stable name was invalid.",
		}, []string{"job"}),
		lastSuccess: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: prefix + "_metrics_discovery_last_success_timestamp_seconds",
			Help: "Unix timestamp of the most recent successful compute metrics HTTP-SD registry snapshot.",
		}, []string{"job"}),
	}

	m.requests = registerMetricsDiscoveryCounterVec(registry, m.requests)
	m.registryNodes = registerMetricsDiscoveryGaugeVec(registry, m.registryNodes)
	m.targets = registerMetricsDiscoveryGaugeVec(registry, m.targets)
	m.invalidTargets = registerMetricsDiscoveryGaugeVec(registry, m.invalidTargets)
	m.lastSuccess = registerMetricsDiscoveryGaugeVec(registry, m.lastSuccess)
	m.gatewayTargets = &gatewayDiscoveryTargetCollector{desc: prometheus.NewDesc(
		prefix+"_metrics_discovery_gateway_target",
		"Node ID and private scrape address of a gateway in the last successful gateway HTTP-SD response.",
		[]string{"node_id", "target"}, nil,
	)}
	if err := registry.Register(m.gatewayTargets); err != nil {
		var duplicate prometheus.AlreadyRegisteredError
		if !errors.As(err, &duplicate) {
			panic(err)
		}
		existing, ok := duplicate.ExistingCollector.(*gatewayDiscoveryTargetCollector)
		if !ok {
			panic(err)
		}
		m.gatewayTargets = existing
	}
	for _, job := range metricsDiscoveryJobs {
		for _, outcome := range metricsDiscoveryOutcomes {
			m.requests.WithLabelValues(job, outcome)
		}
		m.registryNodes.WithLabelValues(job)
		m.targets.WithLabelValues(job)
		m.invalidTargets.WithLabelValues(job)
		m.lastSuccess.WithLabelValues(job)
	}
	return m
}

func registerMetricsDiscoveryCounterVec(registry *prometheus.Registry, candidate *prometheus.CounterVec) *prometheus.CounterVec {
	if err := registry.Register(candidate); err == nil {
		return candidate
	} else {
		var alreadyRegistered prometheus.AlreadyRegisteredError
		if errors.As(err, &alreadyRegistered) {
			if existing, ok := alreadyRegistered.ExistingCollector.(*prometheus.CounterVec); ok {
				return existing
			}
		}
		panic(err)
	}
}

func registerMetricsDiscoveryGaugeVec(registry *prometheus.Registry, candidate *prometheus.GaugeVec) *prometheus.GaugeVec {
	if err := registry.Register(candidate); err == nil {
		return candidate
	} else {
		var alreadyRegistered prometheus.AlreadyRegisteredError
		if errors.As(err, &alreadyRegistered) {
			if existing, ok := alreadyRegistered.ExistingCollector.(*prometheus.GaugeVec); ok {
				return existing
			}
		}
		panic(err)
	}
}

func (m *metricsDiscoveryMetrics) request(job, outcome string) {
	if m == nil {
		return
	}
	m.requests.WithLabelValues(job, outcome).Inc()
}

func (m *metricsDiscoveryMetrics) snapshot(job string, registryNodes int, groups []prometheusTargetGroup, invalidTargets int) {
	if m == nil {
		return
	}
	m.registryNodes.WithLabelValues(job).Set(float64(registryNodes))
	if job == "gatewayd-internal" {
		m.gatewayTargets.snapshot(groups)
	}
	m.targets.WithLabelValues(job).Set(float64(len(groups)))
	m.invalidTargets.WithLabelValues(job).Set(float64(invalidTargets))
	m.lastSuccess.WithLabelValues(job).Set(float64(time.Now().Unix()))
}
