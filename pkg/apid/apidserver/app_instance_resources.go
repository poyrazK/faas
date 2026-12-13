package apidserver

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/common/model"
	promlabels "github.com/prometheus/prometheus/model/labels"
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

	type targetSample struct {
		instanceID string
		metrics    map[string]float64
	}
	samples := make(map[string]targetSample, len(active))
	for _, point := range vector {
		labels := point.Labels
		instance, ok := active[labels["instance_id"]]
		// A migration can leave an old node's scrape visible while a
		// park/wake can reuse an instance ID.
		if !ok || labels["app_id"] != appID || instance.NodeID == "" || labels["compute_node_id"] != instance.NodeID ||
			instance.WakeID == "" || labels["wake_id"] != instance.WakeID {
			continue
		}
		// Prometheus can return both target label sets after an address or
		// metadata change. Keep all metrics for a sample on the same target.
		key := string(promlabels.FromMap(labels).BytesWithoutLabels(nil, model.MetricNameLabel))
		sample, ok := samples[key]
		if !ok {
			sample = targetSample{instance.ID, make(map[string]float64, len(metrics))}
			samples[key] = sample
		}
		sample.metrics[labels[model.MetricNameLabel]] = point.Value
	}

	now := time.Now()
	out := make(map[string]*api.AppInstanceResources, len(samples))
	for _, target := range samples {
		id, sample := target.instanceID, target.metrics
		at := time.UnixMilli(int64(math.Round(sample[api.AppResourceSampleTimeMetric] * 1000))).UTC()
		bytes, ok := sample[api.AppResourceMemoryMetric]
		if !ok || bytes < 0 || at.Before(now.Add(-api.AppResourceSampleMaxAge)) || at.After(now.Add(api.AppResourceSampleFutureTolerance)) {
			continue
		}
		if current := out[id]; current != nil && !at.After(current.SampledAt) {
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
