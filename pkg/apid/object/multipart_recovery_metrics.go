package object

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

type multipartRecoveryObservation struct {
	at      time.Time
	backlog state.ObjectMultipartRecoveryBacklog
}

type multipartRecoveryMetrics struct {
	backends          []string
	last              atomic.Pointer[multipartRecoveryObservation]
	oldestDue         *prometheus.Desc
	backendDue        *prometheus.Desc
	backendWaiting    *prometheus.Desc
	backendOldestDue  *prometheus.Desc
	backendFailureAge *prometheus.Desc
	backendBusy       *prometheus.Desc
	backendObservedAt *prometheus.Desc
}

func newMultipartRecoveryMetrics(backends []objectstorage.Backend) *multipartRecoveryMetrics {
	backendMetric := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc(name, help, []string{"backend"}, nil)
	}
	m := &multipartRecoveryMetrics{
		oldestDue:         prometheus.NewDesc("faas_object_storage_multipart_recovery_oldest_due_seconds", "Time since the oldest eligible multipart recovery became due. Zero when no work is due.", nil, nil),
		backendDue:        backendMetric("faas_object_storage_multipart_recovery_backend_due_uploads", "Multipart uploads eligible for recovery, including uploads waiting for the shared slot."),
		backendWaiting:    backendMetric("faas_object_storage_multipart_recovery_backend_waiting_for_slot_uploads", "Due multipart uploads waiting for a live shared backend slot."),
		backendOldestDue:  backendMetric("faas_object_storage_multipart_recovery_backend_oldest_due_seconds", "Time since the oldest eligible multipart recovery became due for this backend."),
		backendFailureAge: prometheus.NewDesc("faas_object_storage_multipart_recovery_backend_oldest_failure_seconds", "Age of the oldest unresolved multipart recovery failure, including work in retry backoff or under lease.", []string{"backend", "operation", "error_code"}, nil),
		backendBusy:       backendMetric("faas_object_storage_multipart_recovery_backend_slot_busy", "1 while the backend's shared multipart recovery slot has an unexpired lease."),
		backendObservedAt: backendMetric("faas_object_storage_multipart_recovery_backend_last_success_timestamp_seconds", "Timestamp of the latest successful multipart recovery backlog observation. Zero before the first success."),
	}
	for _, backend := range backends {
		m.backends = append(m.backends, backend.ID)
	}
	return m
}

func (m *multipartRecoveryMetrics) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range []*prometheus.Desc{m.oldestDue, m.backendDue, m.backendWaiting, m.backendOldestDue, m.backendFailureAge, m.backendBusy, m.backendObservedAt} {
		ch <- desc
	}
}

func (m *multipartRecoveryMetrics) Collect(ch chan<- prometheus.Metric) {
	// Counts, age, and timestamp must come from the same database observation.
	observation := m.last.Load()
	oldest, observedAt := 0.0, 0.0
	if observation != nil {
		oldest = multipartRecoveryAge(observation.at, observation.backlog.OldestDueAt())
		observedAt = float64(observation.at.UnixMilli()) / 1000
	}
	ch <- prometheus.MustNewConstMetric(m.oldestDue, prometheus.GaugeValue, oldest)
	for _, backendID := range m.backends {
		ch <- prometheus.MustNewConstMetric(m.backendObservedAt, prometheus.GaugeValue, observedAt, backendID)
		if observation == nil {
			continue
		}
		stats := observation.backlog[backendID]
		waiting, busy := 0.0, 0.0
		if stats.SlotBusy {
			waiting, busy = float64(stats.DueUploads), 1
		}
		ch <- prometheus.MustNewConstMetric(m.backendDue, prometheus.GaugeValue, float64(stats.DueUploads), backendID)
		ch <- prometheus.MustNewConstMetric(m.backendWaiting, prometheus.GaugeValue, waiting, backendID)
		ch <- prometheus.MustNewConstMetric(m.backendOldestDue, prometheus.GaugeValue, multipartRecoveryAge(observation.at, stats.OldestDueAt), backendID)
		ch <- prometheus.MustNewConstMetric(m.backendBusy, prometheus.GaugeValue, busy, backendID)
		if failure := stats.OldestFailure; !failure.FirstFailedAt.IsZero() {
			ch <- prometheus.MustNewConstMetric(m.backendFailureAge, prometheus.GaugeValue,
				multipartRecoveryAge(observation.at, failure.FirstFailedAt), backendID, failure.Operation, api.MultipartRecoveryErrorCode(failure.ErrorCode))
		}
	}
}

func multipartRecoveryAge(at, oldest time.Time) float64 {
	if oldest.IsZero() {
		return 0
	}
	return max(0, at.Sub(oldest).Seconds())
}

func (s *Service) observeMultipartRecoveryBacklog(parent context.Context, store state.ObjectMultipartRecoveryStore, metrics *multipartRecoveryMetrics) {
	if metrics == nil || parent.Err() != nil || s.Host.ObjectStorage() == nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, api.ObjectUploadSettlementTimeout)
	defer cancel()
	at := time.Now()
	backlog, err := store.ObjectMultipartRecoveryBacklog(ctx, !s.ObjectStorageEnabled())
	if err != nil {
		if parent.Err() == nil {
			s.Host.Logger().Warn("multipart recovery backlog observation failed", "err", logErr(err))
		}
		return
	}
	metrics.last.Store(&multipartRecoveryObservation{at: at, backlog: backlog})
}
