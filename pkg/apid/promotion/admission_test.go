package promotion

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type queuedHealthStore struct {
	healthControlStore
	calls          int
	err            error
	canDispatch    bool
	capacityChecks int
}

func (s *queuedHealthStore) ProjectEnvironmentPromotionAdmissionAvailable(_ context.Context, account, id string) (bool, error) {
	if account != "account" || id != "promotion" {
		panic("lost admission identity")
	}
	s.capacityChecks++
	return s.canDispatch, nil
}

func (s *queuedHealthStore) DispatchProjectEnvironmentPromotion(_ context.Context, account, id, token string, generation int64) (*api.ProjectPromotionHealth, error) {
	if account != "account" || id != "promotion" || token == "" || generation != s.h.Generation {
		panic("lost dispatch identity")
	}
	s.calls++
	return s.h, s.err
}
func TestQueuedReconcileNeverPreparesOrProbes(t *testing.T) {
	for _, dispatchErr := range []error{nil, state.ErrConflict, context.DeadlineExceeded} {
		s := &queuedHealthStore{healthControlStore: healthControlStore{p: state.ProjectEnvironmentPromotion{ID: "promotion", AccountID: "account", Status: "running"}, h: &api.ProjectPromotionHealth{Phase: "queued", Generation: 1}}, err: dispatchErr}
		unexpected := func() { t.Fatal("queued promotion performed external work") }
		actions := HealthActions{Prepare: func(context.Context, state.ProjectEnvironmentPromotion, []state.ProjectEnvironmentPromotionWorkload) error {
			unexpected()
			return nil
		}, Probe: func(context.Context, state.ProjectEnvironmentPromotion, []state.ProjectEnvironmentPromotionWorkload, api.ProjectPromotionHealthPolicy) ([]api.ProjectReleaseProbeEvidence, error) {
			unexpected()
			return nil, nil
		}}
		err := ReconcileHealth(t.Context(), s, state.PromotionHealthJob{}, actions)
		if s.calls != 1 || !errors.Is(dispatchErr, state.ErrConflict) && !errors.Is(err, dispatchErr) || errors.Is(dispatchErr, state.ErrConflict) && err != nil {
			t.Fatal("dispatch failed", s.calls, err)
		}
	}
}
func TestQueuedReconcileChecksPostgresEvidenceOnlyWhenAdmissionAvailable(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name           string
		available      bool
		writerCheckAge time.Duration
		wait           time.Duration
		capacityChecks int
		evidenceChecks int
		dispatches     int
	}{
		{name: "waiting for capacity", wait: time.Minute, capacityChecks: 1},
		{name: "ready to dispatch", available: true, wait: time.Minute, capacityChecks: 1, evidenceChecks: 2, dispatches: 1},
		{name: "writer waiting to retry", available: true, wait: time.Minute, writerCheckAge: time.Second, capacityChecks: 1},
		{name: "writer retry is due", available: true, wait: time.Minute, writerCheckAge: api.ProjectReleaseVerificationInterval, capacityChecks: 1, evidenceChecks: 2, dispatches: 1},
		{name: "expired while waiting", wait: -time.Second, dispatches: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &queuedHealthStore{
				healthControlStore: healthControlStore{
					p: state.ProjectEnvironmentPromotion{
						ID: "promotion", AccountID: "account", Status: "running",
						SchemaEvidence: &state.ProjectPromotionSchemaEvidence{},
						WriterEvidence: &state.ProjectPromotionWriterEvidence{},
					},
					h: &api.ProjectPromotionHealth{
						Phase: "queued", Generation: 1,
						Admission: &api.ProjectPromotionAdmission{WaitDeadline: now.Add(tc.wait)},
					},
				},
				canDispatch: tc.available,
			}
			if tc.writerCheckAge > 0 {
				s.p.WriterEvidence.Receipt.Dispatch = &api.ProjectPromotionPostgresWriterObservation{
					CheckedAt: now.Add(-tc.writerCheckAge),
					Verdict:   api.ProjectPromotionPostgresWriterGate{Status: "pending"},
				}
			}
			evidenceChecks := 0
			actions := HealthActions{
				Now: func() time.Time { return now },
				CheckQueuedSchema: func(context.Context, state.ProjectEnvironmentPromotion, []state.ProjectEnvironmentPromotionWorkload) api.ProjectPromotionPostgresSchemaObservation {
					evidenceChecks++
					return api.ProjectPromotionPostgresSchemaObservation{}
				},
				CheckQueuedWriter: func(context.Context, state.ProjectEnvironmentPromotion) api.ProjectPromotionPostgresWriterObservation {
					evidenceChecks++
					return api.ProjectPromotionPostgresWriterObservation{}
				},
			}
			if err := ReconcileHealth(t.Context(), s, state.PromotionHealthJob{}, actions); err != nil {
				t.Fatal(err)
			}
			if s.capacityChecks != tc.capacityChecks || evidenceChecks != tc.evidenceChecks || s.calls != tc.dispatches {
				t.Fatalf("got %d capacity checks, %d evidence checks, and %d dispatches", s.capacityChecks, evidenceChecks, s.calls)
			}
		})
	}
}

func TestAdmissionErrorHTTP(t *testing.T) {
	for _, scope := range []string{"account", "fleet"} {
		w := httptest.NewRecorder()
		if !WriteAdmissionError(w, &state.PromotionAdmissionFullError{Scope: scope, Limit: 32, Observed: 32}) || w.Code != 429 || w.Header().Get("Retry-After") != "5" {
			t.Fatal("queue overload response", w)
		}
		for _, part := range []string{api.CodeProjectPromotionQueueFull, `"limit":32`, `"observed":32`} {
			if !strings.Contains(w.Body.String(), part) {
				t.Fatal("missing rejection evidence", w.Body)
			}
		}
	}
	if WriteAdmissionError(httptest.NewRecorder(), errors.New("offline")) {
		t.Fatal("infra error classified as admission rejection")
	}
}
func TestQueuedMigrationCanAbort(t *testing.T) {
	h := &api.ProjectPromotionHealth{Phase: "queued", Generation: 1, Admission: &api.ProjectPromotionAdmission{WaitDeadline: time.Now().Add(time.Minute)}, Policy: api.ProjectPromotionHealthPolicy{Migration: &api.ProjectPromotionMigrationPolicy{}}}
	if a := api.ProjectPromotionControlActions(h); len(a) != 1 || a[0] != "abort" {
		t.Fatal("queued migration cannot be cancelled", a)
	}
	h.Phase = "migrating"
	if a := api.ProjectPromotionControlActions(h); len(a) != 0 {
		t.Fatal("active migration unexpectedly cancellable", a)
	}
}
