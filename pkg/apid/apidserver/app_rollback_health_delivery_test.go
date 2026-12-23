package apidserver

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type retryRollbackHealthDelivery struct {
	delivery state.AppRollbackHealthDelivery
	attempts int
	acked    bool
}

func (s *retryRollbackHealthDelivery) ClaimAppRollbackHealth(_ context.Context, now time.Time) (state.AppRollbackHealthDelivery, error) {
	if s.acked || s.delivery.LeaseUntil.After(now) {
		return state.AppRollbackHealthDelivery{}, state.ErrNotFound
	}
	s.delivery.LeaseUntil = now.Add(30 * time.Second)
	return s.delivery, nil
}

func (s *retryRollbackHealthDelivery) ApplyAppRollbackHealthDelivery(_ context.Context, _ state.AppRollbackHealthDelivery) error {
	s.attempts++
	if s.attempts == 1 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (s *retryRollbackHealthDelivery) AcknowledgeAppRollbackHealth(_ context.Context, d state.AppRollbackHealthDelivery) error {
	s.acked = d.ID == s.delivery.ID && d.LeaseUntil.Equal(s.delivery.LeaseUntil)
	return nil
}

func TestRollbackHealthDeliveryRetriesTransientFailure(t *testing.T) {
	now := time.Now().UTC()
	store := &retryRollbackHealthDelivery{delivery: state.AppRollbackHealthDelivery{ID: "delivery", ObservedAt: now}}
	if err := deliverAppRollbackHealth(t.Context(), store, now); !errors.Is(err, io.ErrUnexpectedEOF) || store.acked {
		t.Fatalf("transient failure was acknowledged: %v", err)
	}
	if err := deliverAppRollbackHealth(t.Context(), store, store.delivery.LeaseUntil); err != nil || !store.acked || store.attempts != 2 {
		t.Fatalf("delivery was not retried: %v (%+v)", err, store)
	}
}

func TestRollbackTrafficFailureUsesSettledWindowEnd(t *testing.T) {
	end := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	start := end.Add(-api.RouteHealthWindows * api.RouteHealthWindow)
	checked := end.Add(api.RouteHealthIngestionLag)
	deadline := checked.Add(time.Minute)
	op := api.RollbackOperation{
		Verification: &api.DatabaseSwitchVerification{Current: &api.DatabaseSwitchVerificationRun{Status: "failed", FinishedAt: &checked}},
		LiveTraffic: &api.RollbackLiveTraffic{Status: "failed", MonitorRevision: 1, RouteGeneration: 1,
			ObserveAfter: &start, WindowStart: &start, WindowEnd: &end, CheckedAt: &checked, Deadline: &deadline},
	}
	for _, code := range []string{"live_traffic_violated", "live_latency_violated"} {
		op.Verification.Current.Code = code
		if healthy, observed := state.CheckedRollbackRetentionEvidence(op); healthy || !observed.Equal(end) {
			t.Fatalf("%s dated its observation at %v, want the end of the traffic window %v", code, observed, end)
		}
	}
}
