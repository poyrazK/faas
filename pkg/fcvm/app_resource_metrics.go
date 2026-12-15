package fcvm

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appresourceproto"
	"github.com/prometheus/client_golang/prometheus"
)

type appResourceSample struct {
	memoryMB, limitMB, peakMillicores int
	hasCPU                            bool
	at                                time.Time
}

// ReportAppResources records the latest bounded workload sample on the live VM.
// The listener supplies the origin it captured when the VM was started.
func (m *Manager) ReportAppResources(instance string, origin GuestVsockStreamOrigin, sample appresourceproto.Sample, receivedAt time.Time) {
	at := time.UnixMilli(sample.SampledAtUnixMS)
	if at.Before(receivedAt.Add(-api.AppResourceSampleMaxAge)) || at.After(receivedAt.Add(api.AppResourceSampleFutureTolerance)) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	vm := m.live[instance]
	if vm == nil || origin.AppID == "" || origin.WakeID == "" || origin.NodeID == "" ||
		origin.AppID != vm.AppID || origin.WakeID != vm.WakeID || origin.NodeID != vm.NodeID ||
		!at.After(vm.appResources.at) {
		return
	}
	next := appResourceSample{memoryMB: sample.MemoryMB, limitMB: sample.MemoryLimitMB, at: at}
	if sample.CPUPeakMillicores != nil {
		next.peakMillicores, next.hasCPU = *sample.CPUPeakMillicores, true
	}
	vm.appResources = next
}

type appResourceMetrics struct {
	manager *Manager
	memory  *prometheus.Desc
	limit   *prometheus.Desc
	peakCPU *prometheus.Desc
	at      *prometheus.Desc
}

// RegisterAppResourceMetrics exposes fresh samples from the live instance map.
func RegisterAppResourceMetrics(reg prometheus.Registerer, manager *Manager, nodeID string) {
	if nodeID == "" {
		return
	}
	labels := []string{"app_id", "instance_id", "wake_id"}
	node := prometheus.Labels{"compute_node_id": nodeID}
	reg.MustRegister(&appResourceMetrics{
		manager: manager,
		memory:  prometheus.NewDesc(api.AppResourceMemoryMetric, "App cgroup or guest memory in use, measured in bytes.", labels, node),
		limit:   prometheus.NewDesc(api.AppResourceLimitMetric, "App cgroup memory limit or guest usable memory in bytes.", labels, node),
		peakCPU: prometheus.NewDesc(api.AppResourceCPUMetric, "Recent app cgroup peak CPU usage in cores.", labels, node),
		at:      prometheus.NewDesc(api.AppResourceSampleTimeMetric, "Unix timestamp at which the guest measured a live app resource sample.", labels, node),
	})
}

func (c *appResourceMetrics) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.memory
	ch <- c.limit
	ch <- c.peakCPU
	ch <- c.at
}

func (c *appResourceMetrics) Collect(ch chan<- prometheus.Metric) {
	type liveSample struct {
		instance, app, wake string
		appResourceSample
	}
	cutoff := time.Now().Add(-api.AppResourceSampleMaxAge)
	var live []liveSample
	c.manager.mu.Lock()
	for id, vm := range c.manager.live {
		if vm.appResources.at.After(cutoff) {
			live = append(live, liveSample{id, vm.AppID, vm.WakeID, vm.appResources})
		}
	}
	c.manager.mu.Unlock()
	for _, s := range live {
		labels := []string{s.app, s.instance, s.wake}
		ch <- prometheus.MustNewConstMetric(c.memory, prometheus.GaugeValue, float64(int64(s.memoryMB)<<20), labels...)
		if s.limitMB > 0 {
			ch <- prometheus.MustNewConstMetric(c.limit, prometheus.GaugeValue, float64(int64(s.limitMB)<<20), labels...)
		}
		if s.hasCPU {
			ch <- prometheus.MustNewConstMetric(c.peakCPU, prometheus.GaugeValue, float64(s.peakMillicores)/1000, labels...)
		}
		ch <- prometheus.MustNewConstMetric(c.at, prometheus.GaugeValue, float64(s.at.UnixMilli())/1000, labels...)
	}
}
