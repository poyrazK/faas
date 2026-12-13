package fcvm

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/prometheus/client_golang/prometheus"
)

func TestAppResourceMetricsFollowLiveWake(t *testing.T) {
	manager := &Manager{live: map[string]*Instance{
		"active": {AppID: "app", WakeID: "wake"},
		"stale":  {AppID: "app", WakeID: "stale-wake"},
	}}
	reg := prometheus.NewRegistry()
	RegisterAppResourceMetrics(reg, manager, "node")
	now := time.Now()
	manager.ReportAppResources("active", 390, 512, 0, true, now)
	manager.ReportAppResources("active", 499, 512, 0, true, now.Add(-time.Second))
	manager.ReportAppResources("stale", 256, 512, 0, true, now.Add(-2*api.AppResourceSampleMaxAge))

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	values := make(map[string]float64)
	for _, family := range families {
		if len(family.Metric) != 1 {
			t.Fatalf("%s reports %d samples, want one", family.GetName(), len(family.Metric))
		}
		metric := family.Metric[0]
		labels := make(map[string]string)
		for _, label := range metric.Label {
			labels[label.GetName()] = label.GetValue()
		}
		if labels["instance_id"] != "active" || labels["wake_id"] != "wake" || labels["compute_node_id"] != "node" {
			t.Errorf("unexpected sample labels: %v", labels)
		}
		values[family.GetName()] = metric.GetGauge().GetValue()
	}
	cpu, hasCPU := values[api.AppResourceCPUMetric]
	if len(values) != 4 || values[api.AppResourceMemoryMetric] != 390<<20 || values[api.AppResourceLimitMetric] != 512<<20 || !hasCPU || cpu != 0 {
		t.Fatalf("unexpected fresh sample values: %v", values)
	}

	delete(manager.live, "active")
	families, err = reg.Gather()
	if err != nil || len(families) != 0 {
		t.Fatalf("gather after removal: %v, %v", families, err)
	}
}
