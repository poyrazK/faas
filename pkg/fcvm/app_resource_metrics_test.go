package fcvm

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appresourceproto"
	"github.com/prometheus/client_golang/prometheus"
)

func TestAppResourceMetricsFollowLiveWake(t *testing.T) {
	manager := &Manager{live: map[string]*Instance{
		"active": {AppID: "app", WakeID: "wake", NodeID: "node"},
		"stale":  {AppID: "app", WakeID: "stale-wake", NodeID: "node"},
	}}
	reg := prometheus.NewRegistry()
	RegisterAppResourceMetrics(reg, manager, "node")
	now := time.Now()
	active := GuestVsockStreamOrigin{AppID: "app", WakeID: "wake", NodeID: "node"}
	stale := GuestVsockStreamOrigin{AppID: "app", WakeID: "stale-wake", NodeID: "node"}
	zero := 0
	manager.ReportAppResources("active", active, appresourceproto.Sample{MemoryMB: 390, MemoryLimitMB: 512, CPUPeakMillicores: &zero}, now)
	manager.ReportAppResources("active", active, appresourceproto.Sample{MemoryMB: 499, MemoryLimitMB: 512}, now.Add(-time.Second))
	manager.ReportAppResources("stale", stale, appresourceproto.Sample{MemoryMB: 256, MemoryLimitMB: 512}, now.Add(-2*api.AppResourceSampleMaxAge))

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

func TestReportAppResourcesRejectsRetiredOrUnknownOrigin(t *testing.T) {
	old := GuestVsockStreamOrigin{AppID: "app", WakeID: "old", NodeID: "node"}
	current := GuestVsockStreamOrigin{AppID: "app", WakeID: "new", NodeID: "node"}
	manager := &Manager{live: map[string]*Instance{
		"replica": {AppID: old.AppID, WakeID: old.WakeID, NodeID: old.NodeID},
	}}
	now := time.Now()
	manager.ReportAppResources("replica", old, appresourceproto.Sample{MemoryMB: 490}, now)
	replacement := &Instance{AppID: current.AppID, WakeID: current.WakeID, NodeID: current.NodeID}
	manager.live["replica"] = replacement
	manager.ReportAppResources("replica", current, appresourceproto.Sample{MemoryMB: 100}, now.Add(time.Second))

	for _, origin := range []GuestVsockStreamOrigin{
		old,
		{AppID: "app", WakeID: "new", NodeID: "other-node"},
		{AppID: "other-app", WakeID: "new", NodeID: "node"},
		{},
	} {
		manager.ReportAppResources("replica", origin, appresourceproto.Sample{MemoryMB: 490}, now.Add(2*time.Second))
	}
	if got := replacement.appResources; got.memoryMB != 100 || !got.at.Equal(now.Add(time.Second)) {
		t.Fatalf("replacement's valid sample was overwritten: %+v", got)
	}
}
