package apidserver

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) appInstanceResources(ctx context.Context, appID string, instances []state.Instance) map[string]*api.AppInstanceResources {
	if s.promqlClient == nil {
		return nil
	}
	active := make(map[string]state.Instance, len(instances))
	for _, instance := range instances {
		if instance.State == string(state.StateRunning) || instance.State == string(state.StateDraining) {
			active[instance.ID] = instance
		}
	}
	if len(active) == 0 {
		return nil
	}

	metrics := []string{api.AppResourceMemoryMetric, api.AppResourceLimitMetric, api.AppResourceCPUMetric, api.AppResourceSampleTimeMetric}
	query := `{job="vmmd",app_id=` + strconv.Quote(appID) + `,__name__=~"` + strings.Join(metrics, "|") + `"}`
	vector, err := s.promqlClient.QueryVector(ctx, query)
	if err != nil {
		s.log.Debug("app instance resource samples unavailable", "app_id", appID, "err", err)
		return nil
	}

	samples := make(map[string]map[string]float64, len(active))
	for _, point := range vector {
		labels := point.Labels
		instance, ok := active[labels["instance_id"]]
		// A migration can leave an old node's scrape visible while a
		// park/wake can reuse an instance ID.
		if !ok || labels["app_id"] != appID || instance.NodeID == "" || labels["compute_node_id"] != instance.NodeID ||
			instance.WakeID == "" || labels["wake_id"] != instance.WakeID {
			continue
		}
		if samples[instance.ID] == nil {
			samples[instance.ID] = make(map[string]float64, len(metrics))
		}
		samples[instance.ID][labels["__name__"]] = point.Value
	}

	now := time.Now()
	out := make(map[string]*api.AppInstanceResources, len(samples))
	for id, sample := range samples {
		at := time.UnixMilli(int64(sample[api.AppResourceSampleTimeMetric] * 1000)).UTC()
		bytes, ok := sample[api.AppResourceMemoryMetric]
		if !ok || bytes < 0 || at.Before(now.Add(-api.AppResourceSampleMaxAge)) || at.After(now.Add(5*time.Second)) {
			continue
		}
		r := &api.AppInstanceResources{SampledAt: at, MemoryMB: int(bytes / (1 << 20))}
		if limit := int(sample[api.AppResourceLimitMetric] / (1 << 20)); limit > 0 {
			r.MemoryLimitMB = &limit
		}
		if cpu, ok := sample[api.AppResourceCPUMetric]; ok && cpu >= 0 {
			r.CPUPeakCores = &cpu
		}
		out[id] = r
	}
	return out
}
