package apidserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

type appResourceTestDoer func(*http.Request) (*http.Response, error)

func (f appResourceTestDoer) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestListInstancesResourceSamples(t *testing.T) {
	e := setup(t, api.PlanPro)
	dep := mustSeedDeployment(t, e, "inst-resources")
	now := time.Now().Unix()
	type vectorPoint struct {
		Metric map[string]string `json:"metric"`
		Value  [2]any            `json:"value"`
	}
	var points []vectorPoint
	var reportingID, changedTargetID string
	for _, name := range []string{"reporting", "changed target", "stale", "old wake", "old node", "other app", "frozen"} {
		row, err := e.store.CreateInstance(t.Context(), dep.AppID, dep.ID, string(state.StateRunning), 512, "node-1", "")
		if err != nil {
			t.Fatal(err)
		}
		app, node, wake, sampledAt := dep.AppID, row.NodeID, row.WakeID, now
		switch name {
		case "reporting":
			reportingID = row.ID
		case "changed target":
			changedTargetID = row.ID
			addScrape := func(target, zone string, reading map[string]int64) {
				for metric, val := range reading {
					points = append(points, vectorPoint{
						Metric: map[string]string{
							"__name__": metric, "app_id": app, "compute_node_id": node, "instance_id": row.ID, "wake_id": wake,
							"instance": target, "zone": zone,
						},
						Value: [2]any{now, strconv.FormatInt(val, 10)},
					})
				}
			}
			// The fresh target omitted CPU and the memory limit. An older
			// address and older zone labels can still appear in the query.
			addScrape("new:9104", "new-zone", map[string]int64{
				api.AppResourceMemoryMetric: 100 << 20, api.AppResourceSampleTimeMetric: now - 1,
			})
			addScrape("new:9104", "old-zone", map[string]int64{
				api.AppResourceMemoryMetric: 290 << 20, api.AppResourceSampleTimeMetric: now - 10, api.AppResourceCPUMetric: 1,
			})
			addScrape("old:9104", "old-zone", map[string]int64{
				api.AppResourceMemoryMetric: 450 << 20, api.AppResourceSampleTimeMetric: now - 25,
				api.AppResourceCPUMetric: 2, api.AppResourceLimitMetric: 512 << 20,
			})
			addScrape("partial:9104", "new-zone", map[string]int64{api.AppResourceSampleTimeMetric: now})
			continue
		case "stale":
			sampledAt -= int64(api.AppResourceSampleMaxAge.Seconds()) + 1
		case "old wake":
			wake = "old-wake"
		case "old node":
			node = "node-2"
		case "other app":
			app = "other-app"
		case "frozen":
			if err := e.store.UpdateInstanceState(t.Context(), row.ID, string(state.StateFrozen)); err != nil {
				t.Fatal(err)
			}
		}
		for metric, val := range map[string]int64{
			api.AppResourceMemoryMetric:     390 << 20,
			api.AppResourceLimitMetric:      512 << 20,
			api.AppResourceCPUMetric:        0,
			api.AppResourceSampleTimeMetric: sampledAt,
		} {
			points = append(points, vectorPoint{
				Metric: map[string]string{"__name__": metric, "app_id": app, "compute_node_id": node, "instance_id": row.ID, "wake_id": wake},
				Value:  [2]any{now, strconv.FormatInt(val, 10)},
			})
		}
	}
	calls := 0
	e.s.promqlClient = promql.NewClient("http://prometheus.invalid", appResourceTestDoer(func(r *http.Request) (*http.Response, error) {
		calls++
		if !strings.Contains(r.URL.Query().Get("query"), `app_id=`+strconv.Quote(dep.AppID)) {
			t.Fatalf("expected an app-scoped query, got %s", r.URL)
		}
		var body bytes.Buffer
		if err := json.NewEncoder(&body).Encode(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": "vector", "result": points},
		}); err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(&body)}, nil
	}))

	const path = "/v1/apps/inst-resources/instances"
	e.do(t, http.MethodGet, path, nil, nil)
	if calls != 0 {
		t.Fatal("a normal instance listing should not query resource metrics")
	}
	rec := e.do(t, http.MethodGet, path+"?resources=true", nil, nil)
	if rec.Code != http.StatusOK || calls != 1 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected resource read: HTTP %d, %d Prometheus calls, %s", rec.Code, calls, rec.Body)
	}
	var rows []api.InstanceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 7 {
		t.Fatalf("got %d instance rows, want 7", len(rows))
	}
	for _, row := range rows {
		sample := row.Resources
		if row.ID == changedTargetID {
			if sample == nil || sample.MemoryMB != 100 || sample.SampledAt.Unix() != now-1 || sample.MemoryLimitMB != nil || sample.CPUPeakCores != nil {
				t.Errorf("expected only the latest complete target sample, got %+v", sample)
			}
			continue
		}
		if row.ID != reportingID {
			if sample != nil {
				t.Errorf("unexpected sample for %s: %+v", row.ID, sample)
			}
			continue
		}
		if sample == nil || sample.MemoryMB != 390 || sample.MemoryLimitMB == nil || *sample.MemoryLimitMB != 512 ||
			sample.CPUPeakCores == nil || *sample.CPUPeakCores != 0 || sample.SampledAt.Unix() != now {
			t.Errorf("unexpected fresh resource sample: %+v", sample)
		}
	}
}
