package object

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type multipartBacklogObservationStore struct {
	state.ObjectMultipartRecoveryStore
	backlog state.ObjectMultipartRecoveryBacklog
	err     error
}

func (s *multipartBacklogObservationStore) ObjectMultipartRecoveryBacklog(context.Context, bool) (state.ObjectMultipartRecoveryBacklog, error) {
	return s.backlog, s.err
}

func TestMultipartRecoveryMetricsTrackBackendsAndKeepLastSuccess(t *testing.T) {
	metrics := newMultipartRecoveryMetrics([]objectstorage.Backend{{ID: "slow"}, {ID: "healthy"}})
	registry := prometheus.NewRegistry()
	registry.MustRegister(metrics)
	service := Service{Host: &storageControlHost{registry: &objectstorage.Registry{}, enabled: true}}
	store := &multipartBacklogObservationStore{err: errors.New("unavailable")}

	type metricKey struct{ name, backend string }
	gather := func() map[metricKey]float64 {
		t.Helper()
		families, err := registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		values := map[metricKey]float64{}
		for _, family := range families {
			for _, metric := range family.Metric {
				key := metricKey{name: family.GetName()}
				for _, label := range metric.Label {
					if label.GetName() == "backend" {
						key.backend = label.GetValue()
					}
				}
				values[key] = metric.GetGauge().GetValue()
			}
		}
		return values
	}
	const prefix = "faas_object_storage_multipart_recovery_backend_"
	timestamp := metricKey{prefix + "last_success_timestamp_seconds", "slow"}
	slowDue := metricKey{prefix + "due_uploads", "slow"}
	service.observeMultipartRecoveryBacklog(t.Context(), store, metrics)
	initial := gather()
	if value, ok := initial[timestamp]; !ok || value != 0 {
		t.Fatal("expected a zero timestamp before the first successful observation", initial)
	}
	if _, ok := initial[slowDue]; ok {
		t.Fatal("a failed initial observation published a due count", initial)
	}

	now := time.Now()
	store.err = nil
	store.backlog = state.ObjectMultipartRecoveryBacklog{
		"slow":    {DueUploads: 3, SlotBusy: true, OldestDueAt: now.Add(-6 * time.Minute)},
		"healthy": {DueUploads: 1, OldestDueAt: now.Add(-time.Second)},
		"retired": {DueUploads: 4, OldestDueAt: now.Add(-10 * time.Minute)},
	}
	service.observeMultipartRecoveryBacklog(t.Context(), store, metrics)
	observed := gather()
	slowWaiting := metricKey{prefix + "waiting_for_slot_uploads", "slow"}
	slowBusy := metricKey{prefix + "slot_busy", "slow"}
	slowAge := metricKey{prefix + "oldest_due_seconds", "slow"}
	if observed[slowDue] != 3 || observed[slowWaiting] != 3 || observed[slowBusy] != 1 ||
		observed[slowAge] < 360 || observed[timestamp] <= 0 ||
		observed[metricKey{prefix + "due_uploads", "healthy"}] != 1 ||
		observed[metricKey{prefix + "waiting_for_slot_uploads", "healthy"}] != 0 ||
		observed[metricKey{"faas_object_storage_multipart_recovery_oldest_due_seconds", ""}] < 600 {
		t.Fatal("metrics did not report the backlog and live slot", observed)
	}
	for key := range observed {
		if key.backend == "retired" {
			t.Fatal("emitted a label for an unconfigured backend", key)
		}
	}
	store.err = errors.New("database unavailable")
	service.observeMultipartRecoveryBacklog(t.Context(), store, metrics)
	if got := gather(); !maps.Equal(got, observed) {
		t.Fatal("a failed observation replaced the last successful snapshot", got)
	}
	store.err, store.backlog = nil, nil
	service.observeMultipartRecoveryBacklog(t.Context(), store, metrics)
	drained := gather()
	if value, ok := drained[slowDue]; !ok || value != 0 || drained[slowWaiting] != 0 || drained[slowAge] != 0 ||
		drained[slowBusy] != 0 || drained[timestamp] < observed[timestamp] {
		t.Fatal("draining the backlog did not clear the gauges", drained)
	}
}

func TestMultipartRecoveryMetricsPublishOldestFailure(t *testing.T) {
	metrics := newMultipartRecoveryMetrics([]objectstorage.Backend{{ID: "slow"}, {ID: "healthy"}})
	registry := prometheus.NewRegistry()
	registry.MustRegister(metrics)
	at := time.Now()
	metrics.last.Store(&multipartRecoveryObservation{at: at, backlog: state.ObjectMultipartRecoveryBacklog{
		"slow": {OldestFailure: state.ObjectMultipartRecoveryFailure{
			FirstFailedAt: at.Add(-17 * time.Minute), Operation: state.ObjectMultipartInitiating, ErrorCode: "provider-specific",
		}},
	}})

	const metricName = "faas_object_storage_multipart_recovery_backend_oldest_failure_seconds"
	want := `
# HELP faas_object_storage_multipart_recovery_backend_oldest_failure_seconds Age of the oldest unresolved multipart recovery failure, including work in retry backoff or under lease.
# TYPE faas_object_storage_multipart_recovery_backend_oldest_failure_seconds gauge
faas_object_storage_multipart_recovery_backend_oldest_failure_seconds{backend="slow",error_code="other",operation="initiating"} 1020
`
	if err := testutil.GatherAndCompare(registry, strings.NewReader(want), metricName); err != nil {
		t.Fatal(err)
	}
	metrics.last.Store(&multipartRecoveryObservation{at: at})
	if err := testutil.GatherAndCompare(registry, strings.NewReader(""), metricName); err != nil {
		t.Fatal(err)
	}
}
